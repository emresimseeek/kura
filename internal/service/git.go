package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// This file has what all work with repositories shares. gitrules.go decides,
// gitaccounts.go connects, gitread.go reads: releases with gitreleases.go, pull
// requests and commits with gitchanges.go. gitcode.go finds the
// issues of code, gitmoves.go moves them, and gitview.go shows both.
//
// GitHub is never called inside a transaction, and nothing is written there.

// Accounts

// GitAccount is how a workspace signs in at GitHub. It never has a secret.
type GitAccount struct {
	ID          string `db:"id" json:"id"`
	WorkspaceID string `db:"workspace_id" json:"workspace_id"`
	Kind        string `db:"kind" json:"kind" enum:"app,token"`
	Name        string `db:"name" json:"name" doc:"The person or organization at GitHub"`
	State       string `db:"state" json:"state" enum:"pending,ok,expired,no_access,paused" doc:"pending is an app that is not installed yet"`
	StateAt     int64  `db:"state_at" json:"state_at"`
	ExpiresAt   *int64 `db:"expires_at" json:"expires_at" doc:"When a token ends. null is never or unknown"`
	// Messages says whether GitHub was told to send messages.
	Messages           bool     `db:"messages" json:"messages" doc:"False when GitHub cannot reach this server or it is a token. Kura then looks every 5 minutes"`
	LastMessageAt      *int64   `db:"last_message_at" json:"last_message_at"`
	RepoCount          int      `db:"repo_count" json:"repo_count" doc:"Connected repositories"`
	URL                *string  `db:"-" json:"url" doc:"The page of the app, where it can be removed. null for a token"`
	InstallURL         *string  `db:"-" json:"install_url" doc:"Where repositories are chosen for the app. null for a token"`
	MissingPermissions []string `db:"-" json:"missing_permissions" doc:"Permissions the GitHub App installation has not approved yet"`
	MissingEvents      []string `db:"-" json:"missing_events" doc:"Webhook events the GitHub App installation is not subscribed to yet"`
	PermissionsURL     *string  `db:"permissions_url" json:"permissions_url" doc:"Where the owner approves requested permissions at GitHub. null when none are missing"`
	CreatedBy          *string  `db:"created_by" json:"created_by"`
	CreatedAt          int64    `db:"created_at" json:"created_at"`

	MissingPermissionsRaw string  `db:"missing_permissions" json:"-"`
	MissingEventsRaw      string  `db:"missing_events" json:"-"`
	ExternalID            int64   `db:"external_id" json:"-"`
	AppID                 *int64  `db:"app_id" json:"-"`
	AppClientID           *string `db:"app_client_id" json:"-"`
	AppSlug               *string `db:"app_slug" json:"-"`
	BotUserID             *int64  `db:"bot_user_id" json:"-"`
	InstallationID        *int64  `db:"installation_id" json:"-"`
	WarnedAt              *int64  `db:"warned_at" json:"-"`
}

// gitAccountSelect leaves the secrets in the database. Only gitClient and
// gitMessageSecret read them.
const gitAccountSelect = `SELECT ga.id, ga.workspace_id, ga.kind, ga.external_id, ga.name, ga.app_id, ga.app_client_id, ga.app_slug, ga.bot_user_id, ga.installation_id,
	ga.messages, ga.state, ga.state_at, ga.expires_at, ga.warned_at, ga.last_message_at, ga.missing_permissions, ga.missing_events, ga.permissions_url, ga.created_by, ga.created_at,
	(SELECT COUNT(*) FROM git_repos gr WHERE gr.account_id = ga.id AND EXISTS (SELECT 1 FROM project_repos pr WHERE pr.repo_id = gr.id AND pr.enabled)) AS repo_count
	FROM git_accounts ga `

func selectGitAccounts(ctx context.Context, q *store.Q, rest string, args ...any) ([]GitAccount, error) {
	out := []GitAccount{}
	err := q.Select(ctx, &out, gitAccountSelect+rest, args...)
	for i := range out {
		out[i].MissingPermissions = orEmpty(fromJSON[[]string](out[i].MissingPermissionsRaw))
		out[i].MissingEvents = orEmpty(fromJSON[[]string](out[i].MissingEventsRaw))
		if slug := deref(out[i].AppSlug); slug != "" {
			out[i].URL, out[i].InstallURL = new(github.AppURL(slug)), new(github.InstallURL(slug, out[i].ID))
		}
	}
	return out, err
}

// The secrets of an account are sealed for one use and one account, so that a row
// cannot borrow those of another one.
func (s *Service) sealGitKey(accountID, key string) string { return s.seal("git:"+accountID, key) }

func (s *Service) sealGitMessageSecret(accountID, secret string) string {
	return s.seal("git-message:"+accountID, secret)
}

// gitMessageSecret is what the messages for an account are signed with. It is empty
// for an unknown account and for one without messages, and then no signature is right.
func (s *Service) gitMessageSecret(ctx context.Context, accountID string) (string, error) {
	var sealed *string
	err := s.DB.Q().Get(ctx, &sealed, `SELECT message_secret FROM git_accounts WHERE id = ?`, accountID)
	if store.NotFound(err) || err == nil && sealed == nil {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.unseal("git-message:"+accountID, *sealed)
}

// github is the way to GitHub. Tests replace HTTP and the clock.
func (s *Service) github() github.API { return github.API{HTTP: s.HTTP, Now: s.clock} }

// gitClients keeps a client for each account, because it remembers the token of an
// hour and how long GitHub wants to be left alone.
type gitClients struct {
	mu         sync.Mutex
	byID       map[string]gitClientEntry
	botRetryAt map[string]time.Time
}

type gitClientEntry struct {
	// sealed and installation are what the client was made of.
	sealed       string
	installation int64
	client       *github.Client
}

// gitClient reads as an account. An error of the kind SignIn means that nobody can
// for now, because the app is not installed.
func (s *Service) gitClient(ctx context.Context, accountID string) (*github.Client, error) {
	var row struct {
		Kind         string  `db:"kind"`
		Secret       string  `db:"secret"`
		AppID        *int64  `db:"app_id"`
		ClientID     *string `db:"app_client_id"`
		Installation *int64  `db:"installation_id"`
	}
	if err := s.DB.Q().Get(ctx, &row, `SELECT kind, secret, app_id, app_client_id, installation_id FROM git_accounts WHERE id = ?`, accountID); err != nil {
		s.dropGitClient(accountID)
		return nil, orNotFound(err)
	}
	var installation int64
	if row.Kind == "app" {
		if row.Installation == nil {
			return nil, &github.Error{Kind: github.SignIn, Message: "the app is not installed"}
		}
		installation = *row.Installation
	}
	s.git.mu.Lock()
	defer s.git.mu.Unlock()
	if have, ok := s.git.byID[accountID]; ok && have.sealed == row.Secret && have.installation == installation {
		return have.client, nil
	}
	client, err := s.newGitClient(accountID, row.Kind, row.Secret, row.AppID, deref(row.ClientID), installation)
	if err != nil {
		return nil, err
	}
	if s.git.byID == nil {
		s.git.byID = map[string]gitClientEntry{}
	}
	s.git.byID[accountID] = gitClientEntry{row.Secret, installation, client}
	return client, nil
}

func (s *Service) newGitClient(accountID, kind, sealed string, appID *int64, clientID string, installation int64) (*github.Client, error) {
	key, err := s.unseal("git:"+accountID, sealed)
	if err != nil {
		return nil, err
	}
	if kind == "token" {
		return s.github().Token(key), nil
	}
	var id int64
	if appID != nil {
		id = *appID
	}
	app, err := s.github().App(id, clientID, key)
	if err != nil {
		return nil, err
	}
	return app.Client(installation), nil
}

// gitApp signs in as the app of an account itself, to ask where it is installed.
func (s *Service) gitApp(ctx context.Context, accountID string) (*github.App, error) {
	var row struct {
		Secret   string  `db:"secret"`
		AppID    int64   `db:"app_id"`
		ClientID *string `db:"app_client_id"`
	}
	if err := s.DB.Q().Get(ctx, &row, `SELECT secret, app_id, app_client_id FROM git_accounts WHERE id = ? AND kind = 'app'`, accountID); err != nil {
		return nil, orNotFound(err)
	}
	key, err := s.unseal("git:"+accountID, row.Secret)
	if err != nil {
		return nil, err
	}
	return s.github().App(row.AppID, deref(row.ClientID), key)
}

// dropGitClient forgets the tokens of an account that is gone.
func (s *Service) dropGitClient(accountID string) {
	s.git.mu.Lock()
	defer s.git.mu.Unlock()
	delete(s.git.byID, accountID)
	delete(s.git.botRetryAt, accountID)
}

// Repositories

// gitRepo is a row of git_repos.
type gitRepo struct {
	ID            string  `db:"id"`
	WorkspaceID   string  `db:"workspace_id"`
	AccountID     *string `db:"account_id"`
	ExternalID    int64   `db:"external_id"`
	Name          string  `db:"name"`
	Private       bool    `db:"private"`
	DefaultBranch string  `db:"default_branch"`
	Branch        *string `db:"branch"`
	Head          *string `db:"head"`
	BuildState    *string `db:"build_state"`
	BuildURL      *string `db:"build_url"`
	State         string  `db:"state"`
	EtagsRaw      string  `db:"etags"`
	PullsUntil    *int64  `db:"pulls_until"`
	ReadAt        *int64  `db:"read_at"`
	ListedAt      *int64  `db:"listed_at"`
	NextReadAt    int64   `db:"next_read_at"`
	AskedAt       *int64  `db:"asked_at"`
	LockedUntil   *int64  `db:"locked_until"`
	Failures      int     `db:"failures"`
	FailingSince  *int64  `db:"failing_since"`
	LastError     string  `db:"last_error"`
	LastMessageAt *int64  `db:"last_message_at"`
	CreatedAt     int64   `db:"created_at"`

	// former are the names that it had before, once formerNames has looked.
	former []string
}

// named tells whether an address with this name leads to the repository.
func (r gitRepo) named(name string) bool {
	return strings.EqualFold(name, r.Name) || slices.Contains(r.former, strings.ToLower(name))
}

func formerNames(ctx context.Context, q *store.Q, repoID string) (out []string, err error) {
	return out, q.Select(ctx, &out, `SELECT name FROM git_repo_names WHERE repo_id = ? ORDER BY name`, repoID)
}

// renameGitRepo gives a repository the name that it has now, and keeps the former one for
// addresses, unless another repository of the workspace has that.
func renameGitRepo(ctx context.Context, q *store.Q, repo gitRepo, name string) error {
	if repo.Name == name {
		return nil
	}
	if err := takeRepoName(ctx, q, repo.WorkspaceID, name); err != nil {
		return err
	}
	if was := strings.ToLower(repo.Name); was != strings.ToLower(name) {
		if err := q.Exec(ctx, `INSERT INTO git_repo_names (workspace_id, name, repo_id) SELECT CAST(? AS TEXT), CAST(? AS TEXT), id FROM git_repos
			WHERE id = ? AND NOT EXISTS (SELECT 1 FROM git_repos o WHERE o.workspace_id = ? AND o.id <> ? AND lower(o.name) = ?)
			ON CONFLICT (workspace_id, name) DO UPDATE SET repo_id = excluded.repo_id`, repo.WorkspaceID, was, repo.ID, repo.WorkspaceID, repo.ID, was); err != nil {
			return err
		}
	}
	return q.Exec(ctx, `UPDATE git_repos SET name = ? WHERE id = ?`, name, repo.ID)
}

// takeRepoName ends that a name leads to the repository that had it before.
func takeRepoName(ctx context.Context, q *store.Q, workspaceID, name string) error {
	return q.Exec(ctx, `DELETE FROM git_repo_names WHERE workspace_id = ? AND name = ?`, workspaceID, strings.ToLower(name))
}

// branch is the one that is read.
func (r gitRepo) branch() string { return firstNonEmpty(deref(r.Branch), r.DefaultBranch) }

// gitEtags are what a repository was read with last, so that asking again costs
// nothing while nothing changed. They count only for the same question, so the
// reader drops them when that is another one.
type gitEtags struct {
	Repo     string `json:"repo,omitempty"`
	Releases string `json:"releases,omitempty"`
	Tags     string `json:"tags,omitempty"`
	Pulls    string `json:"pulls,omitempty"`
	Head     string `json:"head,omitempty"`
	// Asked, Branch and Since are the question: which connections there were, which
	// branch was read, and what its code was counted from, by connection.
	Asked  string                  `json:"asked,omitempty"`
	Branch string                  `json:"branch,omitempty"`
	Since  map[string]sinceRelease `json:"since,omitempty"`
	// Issues and Comments are for the first page of what changed there.
	Issues   string `json:"issues,omitempty"`
	Comments string `json:"comments,omitempty"`
	// IssuesOf is their question: whose issues, and since when.
	IssuesOf string `json:"issues_of,omitempty"`
}

// sinceRelease is how the code since the last release of a connection was counted.
type sinceRelease struct {
	// From is the tag with its commit, or empty for the beginning.
	From string `json:"from,omitempty"`
	// Code says how the list ended: listed, cut or unrelated. It is empty while there is
	// none.
	Code string `json:"code,omitempty"`
}

func (r gitRepo) etags() gitEtags { return fromJSON[gitEtags](r.EtagsRaw) }

// ProjectRepo is the connection of a project to a repository.
type ProjectRepo struct {
	ID        string `db:"id" json:"id"`
	ProjectID string `db:"project_id" json:"project_id"`
	RepoID    string `db:"repo_id" json:"repo_id"`
	Enabled   bool   `db:"enabled" json:"-"`
	// EnabledAt begins anew when it follows other releases than before.
	EnabledAt int64 `db:"enabled_at" json:"connected_at" doc:"What happened before moves no issue and tells nobody"`

	Name          string  `db:"name" json:"name" doc:"With its owner, such as nova-works/rocket"`
	URL           string  `db:"-" json:"url"`
	Private       bool    `db:"private" json:"private"`
	DefaultBranch string  `db:"default_branch" json:"default_branch"`
	Branch        *string `db:"branch" json:"branch" doc:"null follows the default branch. All projects of the repository share it"`

	FollowsReleases bool    `db:"follows_releases" json:"follows_releases" doc:"Only one repository of a project can"`
	ReleaseSource   string  `db:"release_source" json:"release_source" enum:"releases,tags"`
	OpenedStatusID  *string `db:"opened_status_id" json:"opened_status_id" doc:"Where an opened pull request moves its issues. null leaves them"`
	MergedStatusID  *string `db:"merged_status_id" json:"merged_status_id" doc:"Where a merged pull request moves its issues. null leaves them"`
	// The two below are for a status that was deleted.
	OpenedStatusGone bool `db:"opened_status_gone" json:"opened_status_gone"`
	MergedStatusGone bool `db:"merged_status_gone" json:"merged_status_gone"`

	Past      string `db:"past" json:"past" enum:"off,waiting,running,done" doc:"Taking over the releases from before"`
	PastDone  int    `db:"past_done" json:"past_done"`
	PastTotal int    `db:"past_total" json:"past_total"`

	FollowsIssues bool   `db:"follows_issues" json:"follows_issues" doc:"Issues of GitHub become issues of the project. Only one project of a repository can"`
	IssuesPast    string `db:"issues_past" json:"issues_past" enum:"off,waiting,running,done" doc:"Taking over the issues from before"`
	IssuesDone    int    `db:"issues_done" json:"issues_done"`
	IssuesTotal   int    `db:"issues_total" json:"issues_total"`
	// IssuesFrom is when it began to follow. Issues opened before come only when they were chosen.
	IssuesFrom      *int64 `db:"issues_from" json:"-"`
	IssuesChoiceRaw string `db:"issues_choice" json:"-"`
	IssuesUntil     *int64 `db:"issues_until" json:"-"`
	CommentsUntil   *int64 `db:"comments_until" json:"-"`
	IssuesListedAt  *int64 `db:"issues_listed_at" json:"-"`

	State                 string   `db:"state" json:"state" enum:"ok,no_access" doc:"no_access is also a deleted repository"`
	AccountState          *string  `db:"account_state" json:"account_state" enum:"pending,ok,expired,no_access,paused" doc:"null when the account is disconnected"`
	AccountKind           *string  `db:"account_kind" json:"account_kind" enum:"app,token" doc:"Only apps get build results"`
	MissingPermissionsRaw string   `db:"account_missing_permissions" json:"-"`
	MissingPermissions    []string `db:"-" json:"missing_permissions" doc:"Permissions the GitHub App installation has not approved yet"`
	MissingEventsRaw      string   `db:"account_missing_events" json:"-"`
	MissingEvents         []string `db:"-" json:"missing_events" doc:"Webhook events the GitHub App installation is not subscribed to yet"`
	PermissionsURL        *string  `db:"account_permissions_url" json:"permissions_url" doc:"Where the owner approves requested permissions at GitHub. null when none are missing"`
	Messages              bool     `db:"messages" json:"messages" doc:"Whether GitHub was told to send messages. Kura looks every 5 minutes with and without them"`
	// LastMessageAt stays null when a firewall keeps the messages away.
	LastMessageAt *int64  `db:"last_message_at" json:"last_message_at"`
	ReadAt        *int64  `db:"read_at" json:"read_at" doc:"The last round that worked"`
	FailingSince  *int64  `db:"failing_since" json:"failing_since"`
	LastError     string  `db:"last_error" json:"last_error"`
	BuildState    *string `db:"build_state" json:"build_state" enum:"running,passed,failed" doc:"Of the newest commit of the branch"`
	BuildURL      *string `db:"build_url" json:"build_url"`
}

const projectRepoSelect = `SELECT pr.id, pr.project_id, pr.repo_id, pr.enabled, pr.enabled_at, pr.follows_releases, pr.release_source,
	pr.opened_status_id, pr.merged_status_id, pr.past, pr.past_done, pr.past_total,
	pr.follows_issues, pr.issues_past, pr.issues_done, pr.issues_total, pr.issues_from, pr.issues_choice, pr.issues_until, pr.comments_until, pr.issues_listed_at,
	pr.opened_status_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM statuses st WHERE st.id = pr.opened_status_id AND st.project_id = pr.project_id) AS opened_status_gone,
	pr.merged_status_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM statuses st WHERE st.id = pr.merged_status_id AND st.project_id = pr.project_id) AS merged_status_gone,
	gr.name, gr.private, gr.default_branch, gr.branch, gr.state, gr.read_at, gr.failing_since, gr.last_error, gr.build_state, gr.build_url,
	gr.last_message_at, COALESCE(ga.messages, FALSE) AS messages, ga.state AS account_state, ga.kind AS account_kind,
	COALESCE(ga.missing_permissions, '[]') AS account_missing_permissions, COALESCE(ga.missing_events, '[]') AS account_missing_events, ga.permissions_url AS account_permissions_url
	FROM project_repos pr JOIN git_repos gr ON gr.id = pr.repo_id LEFT JOIN git_accounts ga ON ga.id = gr.account_id `

func selectProjectRepos(ctx context.Context, q *store.Q, rest string, args ...any) ([]ProjectRepo, error) {
	out := []ProjectRepo{}
	err := q.Select(ctx, &out, projectRepoSelect+rest, args...)
	for i := range out {
		out[i].URL = github.RepoURL(out[i].Name)
		out[i].MissingPermissions = orEmpty(fromJSON[[]string](out[i].MissingPermissionsRaw))
		out[i].MissingEvents = orEmpty(fromJSON[[]string](out[i].MissingEventsRaw))
	}
	return out, err
}

// GitRepoChoice is a repository that an account can read.
type GitRepoChoice struct {
	ExternalID    int64  `json:"external_id" doc:"Its number at GitHub"`
	Name          string `json:"name"`
	Private       bool   `json:"private"`
	Archived      bool   `json:"archived"`
	DefaultBranch string `json:"default_branch"`
}

// RepoPreview is what connecting a repository would do.
type RepoPreview struct {
	ReleaseSource string `json:"release_source" enum:"releases,tags"`
	Releases      int    `json:"releases"`
	Matched       int    `json:"matched" doc:"Of them, those that the project has already"`
	Added         int    `json:"added"`
	Drafts        int    `json:"drafts"`
	Prereleases   int    `json:"prereleases"`
	// WiderReaders warns before titles of a private repository are shown to more people.
	WiderReaders bool `json:"wider_readers" doc:"The repository is private, and everybody who can read the project will see titles of its pull requests and commits"`
	// OpenedStatusID is what is offered for an opened pull request.
	OpenedStatusID *string `json:"opened_status_id" doc:"The first status in progress"`
	// MergedStatusID is offered for a merged pull request when the project uses automated merging.
	MergedStatusID *string `json:"merged_status_id" doc:"The first done status when automated team merging is configured, otherwise null"`
}

// Asking for a look

// askGitRepo has a repository read soon, at most every 10 seconds. While reading
// fails, only somebody who asks with urgent brings the next try forward. The reader
// compares asked_at with the start of its round, so nothing is lost when a message
// comes while it reads.
func (s *Service) askGitRepo(ctx context.Context, q *store.Q, repoID string, urgent bool) error {
	now := s.clock().UnixMilli()
	err := q.Exec(ctx, `UPDATE git_repos SET asked_at = ?,
		next_read_at = CASE WHEN failures = 0 OR ? THEN CASE WHEN read_at + ? > ? THEN read_at + ? ELSE ? END ELSE next_read_at END WHERE id = ?`,
		now, urgent, gitPause.Milliseconds(), now, gitPause.Milliseconds(), now, repoID)
	if err != nil {
		return err
	}
	q.AfterCommit(func() {
		select {
		case s.WakeGit <- struct{}{}:
		default:
		}
	})
	return nil
}

// Releases

// gitRelease is a row of git_releases.
type gitRelease struct {
	ID            string  `db:"id"`
	ProjectRepoID string  `db:"project_repo_id"`
	ReleaseID     *string `db:"release_id"`
	ExternalID    *int64  `db:"external_id"`
	Tag           string  `db:"tag"`
	SHA           *string `db:"sha"`
	Title         string  `db:"title"`
	Notes         string  `db:"notes"`
	URL           string  `db:"url"`
	Draft         bool    `db:"draft"`
	Prerelease    bool    `db:"prerelease"`
	PublishedAt   *int64  `db:"published_at"`
	PublishedDay  *string `db:"published_day"`
	ChangedAt     int64   `db:"changed_at"`
	GoneAt        *int64  `db:"gone_at"`
	BuildState    *string `db:"build_state"`
	BuildURL      *string `db:"build_url"`
	SinceTag      *string `db:"since_tag"`
	Code          string  `db:"code"`
	CreatedAt     int64   `db:"created_at"`
}

// ReleaseGit is what GitHub says about a release.
type ReleaseGit struct {
	Tag         string  `json:"tag"`
	Title       string  `json:"title"`
	URL         string  `json:"url"`
	Draft       bool    `json:"draft"`
	Prerelease  bool    `json:"prerelease"`
	PublishedAt *int64  `json:"published_at"`
	Gone        bool    `json:"gone" doc:"No longer on GitHub. Here it stays"`
	OtherNotes  *string `json:"other_notes" doc:"The notes at GitHub, when somebody wrote others here"`
	BuildState  *string `json:"build_state" enum:"running,passed,failed"`
	BuildURL    *string `json:"build_url"`
	CompareURL  *string `json:"compare_url" doc:"What is new in it, at GitHub"`
}

// Code

// Change is a merged pull request, or a commit that came without one. The table has
// open pull requests as well.
type Change struct {
	ID         string  `db:"id" json:"id"`
	RepoID     string  `db:"repo_id" json:"repo_id"`
	Number     *int64  `db:"number" json:"number" doc:"Of the pull request. null for a commit"`
	SHA        *string `db:"sha" json:"sha" doc:"Of the commit. null for a pull request"`
	Title      string  `db:"title" json:"title"`
	URL        string  `db:"url" json:"url"`
	Author     string  `db:"author" json:"author" doc:"The name at GitHub"`
	Bot        bool    `db:"bot" json:"bot"`
	Outside    bool    `db:"outside" json:"-"`
	Fork       bool    `db:"fork" json:"-"`
	Branch     string  `db:"branch" json:"-"`
	Base       string  `db:"base" json:"-"`
	Head       *string `db:"head" json:"-"`
	PathsHead  string  `db:"paths_head" json:"-"`
	State      string  `db:"state" json:"state" enum:"open,draft,merged,closed"`
	BuildState *string `db:"build_state" json:"build_state" enum:"running,passed,failed"`
	BuildURL   *string `db:"build_url" json:"build_url"`
	MergedAt   *int64  `db:"merged_at" json:"merged_at"`
	ChangedAt  int64   `db:"changed_at" json:"-"`
	// CreatedAt is when it was opened, or made.
	CreatedAt int64 `db:"created_at" json:"-"`
}

// CodeChange is a change as people see it, with the issues that it is linked to.
type CodeChange struct {
	Change
	Repo   string      `db:"repo_name" json:"repo" doc:"The repository with its owner"`
	Issues []CodeIssue `db:"-" json:"issues"`
	// Hidden is only a number, so that nobody links it a second time.
	Hidden int `db:"-" json:"hidden_issues" doc:"Linked issues that you cannot read"`
}

// CodeIssue is an issue that a change is linked to.
type CodeIssue struct {
	ID         string   `db:"id" json:"id"`
	ProjectID  string   `db:"project_id" json:"project_id"`
	Key        string   `db:"key" json:"key"`
	Title      string   `db:"title" json:"title"`
	StatusID   string   `db:"status_id" json:"status_id"`
	ResolvedAt *int64   `db:"resolved_at" json:"resolved_at"`
	ReleaseIDs []string `db:"-" json:"release_ids"`
	FoundIn    string   `db:"found_in" json:"found_in" enum:"title,branch,text,address,hand"`
	Moves      bool     `db:"moves" json:"moves" doc:"False when the change only refers to the issue"`
	Refused    *string  `db:"refused" json:"refused" doc:"Why the change could not move the issue"`
	// Later says that the code goes out sooner than the issue was planned to.
	Later *ReleaseName `db:"-" json:"later" doc:"The planned release that the issue waits for, although its code is in this one"`
}

// ReleaseName is enough of a release to link to it.
type ReleaseName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Code is what was merged for a release, or since the last one.
type Code struct {
	ReleaseID *string `json:"release_id" doc:"The release that it belongs to. For the code since the last release it is the next planned one, or null when nobody planned any"`
	State     string  `json:"state" enum:"none,waiting,listed,cut,unrelated,later" doc:"none: nothing is known, because the project follows no releases, or the release is not at GitHub or from long before the connection. waiting: it was not read yet. cut: there is more at GitHub. unrelated: there is no common history to compare with. later: the code goes to a planned release that comes before this one"`
	Since     *string `json:"since" doc:"The tag that it is counted from. null is the beginning"`
	Until     *string `json:"until" doc:"The tag of the release, or the branch"`
	// CompareURL is there also when there is no list.
	CompareURL *string `json:"compare_url" doc:"The same at GitHub"`
	BuildState *string `json:"build_state" enum:"running,passed,failed" doc:"Of the tag, or of the branch"`
	BuildURL   *string `json:"build_url"`
	// Changes are all there are, linked or not.
	Changes []CodeChange `json:"changes" doc:"Merged pull requests, and commits that came without one, the newest first. At most 2,000"`
	Related []CodeChange `json:"related" doc:"Other code of the issues of the release: open pull requests, and what was merged elsewhere"`
	// The two below are about issues of the release.
	NoCode    []string    `json:"no_code" doc:"IDs of finished issues of the release that have no code in it. Empty when none of its issues has"`
	ComesWith []ComesWith `json:"comes_with" doc:"Issues of the release whose code already goes out with an earlier one"`
}

// ComesWith is an issue that goes out earlier than planned.
type ComesWith struct {
	IssueID string      `json:"issue_id"`
	Release ReleaseName `json:"release"`
}

// IssueCode is a pull request or commit as the issue shows it.
type IssueCode struct {
	Change
	Repo      string  `db:"repo_name" json:"repo" doc:"The repository with its owner"`
	FoundIn   string  `db:"found_in" json:"found_in" enum:"title,branch,text,address,hand"`
	Moves     bool    `db:"moves" json:"moves" doc:"False when the change only refers to the issue"`
	Refused   *string `db:"refused" json:"refused" doc:"Why the change could not move the issue"`
	URLID     *string `db:"url_id" json:"url_id" doc:"The entry in urls that is about the same"`
	ReleaseID *string `db:"release_id" json:"release_id" doc:"The first release of the project that came out with it, without pre-releases"`
	// TitleOutside says that the title is shown as data, as a comment of a job on text from
	// outside is.
	TitleOutside bool `db:"-" json:"title_outside,omitempty"`
}
