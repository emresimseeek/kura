package service

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/live"
	"github.com/emresimseeek/kura/internal/store"
)

// Connecting accounts and repositories. A person needs manage on the workspace and a
// session to connect an account or to choose a repository, because the list names
// private ones. Changing a connection and ending it needs manage on the project.

// GitAppInput begins the creation of an app.
type GitAppInput struct {
	Organization string `json:"organization,omitempty" doc:"Its name at GitHub. Empty for the own account"`
}

// GitAppForm is the form that the browser posts to GitHub.
type GitAppForm struct {
	Action   string `json:"action" doc:"Where the form goes"`
	Manifest string `json:"manifest" doc:"The value of its only field, which has the same name"`
}

// GitTokenForm is where a token is made.
type GitTokenForm struct {
	URL string `json:"url" doc:"The form at GitHub, with the rights filled in"`
}

// GitTokenInput is the token of a person.
type GitTokenInput struct {
	Token string `json:"token"`
}

// ProjectRepoInput chooses a repository for a project.
type ProjectRepoInput struct {
	AccountID       string  `json:"account_id"`
	ExternalID      int64   `json:"external_id"`
	Branch          *string `json:"branch,omitempty"`
	FollowsReleases bool    `json:"follows_releases,omitempty"`
	ReleaseSource   string  `json:"release_source,omitempty" enum:"releases,tags" doc:"By what the repository has when absent"`
	TakePast        bool    `json:"take_past,omitempty" doc:"Also take over the releases from before"`
	OpenedStatusID  *string `json:"opened_status_id,omitempty"`
	MergedStatusID  *string `json:"merged_status_id,omitempty"`
}

// ProjectRepoChange changes a connection. An empty text takes a value away.
type ProjectRepoChange struct {
	Branch          *string `json:"branch,omitempty"`
	FollowsReleases *bool   `json:"follows_releases,omitempty"`
	ReleaseSource   *string `json:"release_source,omitempty" enum:"releases,tags"`
	FollowsIssues   *bool   `json:"follows_issues,omitempty" doc:"true follows only issues that are opened from now on. POST /project-repos/{id}/issues also takes over those from before"`
	TakePast        *bool   `json:"take_past,omitempty" doc:"Take over the releases from before again, also those that were deleted here"`
	OpenedStatusID  *string `json:"opened_status_id,omitempty"`
	MergedStatusID  *string `json:"merged_status_id,omitempty"`
}

// Accounts

// errGitAccount is for a repository whose account was disconnected.
var errGitAccount = fail(409, "git_account_gone", "The GitHub account of this repository was disconnected. Choose the repository again")

// gitProblem tells a person who waits for GitHub what went wrong there.
func gitProblem(err error) error {
	switch github.KindOf(err) {
	case 0:
		return err
	case github.SignIn:
		return fail(409, "git_sign_in", "GitHub does not accept this account any more. Connect it again")
	case github.NoAccess:
		return fail(409, "git_no_access", "GitHub gives this account no access")
	case github.Limited:
		return fail(503, "git_limited", "GitHub asks for a pause. Try again in a few minutes")
	case github.Gone:
		return fail(409, "git_missing", "GitHub does not have this, or does not show it to this account")
	}
	return fail(502, "git_down", "GitHub did not answer. Try again in a moment")
}

// asked is gitProblem for a call as an account, whose state may have to change.
func (s *Service) asked(ctx context.Context, accountID string, err error) error {
	if kind := github.KindOf(err); kind == github.SignIn || kind == github.NoAccess {
		if err := s.gitAccountFailed(ctx, accountID, err); err != nil {
			s.Log.Warn("checking a GitHub account failed", "account", accountID, "err", err)
		}
	}
	return gitProblem(err)
}

func gitAccount(ctx context.Context, q *store.Q, id string) (GitAccount, error) {
	rows, err := selectGitAccounts(ctx, q, `WHERE ga.id = ?`, id)
	if err != nil {
		return GitAccount{}, err
	}
	if len(rows) == 0 {
		return GitAccount{}, errNotFound
	}
	return rows[0], nil
}

// managedGitAccount loads an account for somebody who manages its workspace. For
// everybody else there is none.
func (s *Service) managedGitAccount(ctx context.Context, q *store.Q, a Actor, id string) (GitAccount, error) {
	account, err := gitAccount(ctx, q, id)
	if err != nil {
		return account, err
	}
	_, err = s.workspaceRole(ctx, q, a, account.WorkspaceID, canManage)
	return account, err
}

// GitAccounts lists the accounts of a workspace.
func (s *Service) GitAccounts(ctx context.Context, a Actor, workspaceID string) ([]GitAccount, error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
		return nil, err
	}
	return selectGitAccounts(ctx, q, `WHERE ga.workspace_id = ? ORDER BY ga.id`, workspaceID)
}

// DeleteGitAccount deletes the secrets of an account at once. What was read stays.
func (s *Service) DeleteGitAccount(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		account, err := s.managedGitAccount(ctx, q, a, id)
		if err != nil {
			return err
		}
		// Whoever connects one of its repositories shares the workspace.
		if err := q.Lock(ctx, "workspaces", account.WorkspaceID); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "git.account_removed", "git_account", id, map[string]any{"name": account.Name, "kind": account.Kind, "workspace_id": account.WorkspaceID}); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM git_accounts WHERE id = ?`, id); err != nil {
			return err
		}
		q.AfterCommit(func() { s.dropGitClient(id) })
		return s.gitChanged(ctx, q, account.WorkspaceID, "")
	})
}

// gitChanged tells open windows that a connection has changed: that of a project, or
// an account of the workspace.
func (s *Service) gitChanged(ctx context.Context, q *store.Q, workspaceID, projectID string) error {
	to, err := s.audience(ctx, q, workspaceID, projectID)
	if err == nil {
		s.publish(q, live.Message{Kind: "git.updated", WorkspaceID: workspaceID, ProjectID: projectID}, to)
	}
	return err
}

// An app of one's own

const gitAppTime = time.Hour

// gitAppState is what the browser keeps while somebody creates an app.
type gitAppState struct {
	State, Account, Workspace, Session string
	Expires                            int64
}

// gitPage is the page of the web app about the accounts of a workspace.
func gitPage(slug string) string { return "/settings/w/" + slug + "/github" }

var slugInState = regexp.MustCompile(`^([a-z0-9-]{1,40})\.`)

// StartGitApp prepares the form for a new app. cookie is a sealed state for the
// browser, as in StartOAuth. It has the ID of the account that will be, because the
// address for messages is part of the form.
func (s *Service) StartGitApp(ctx context.Context, a Actor, workspaceID string, in GitAppInput) (form GitAppForm, cookie string, err error) {
	q := s.DB.Q()
	if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
		return form, "", err
	}
	organization := strings.TrimPrefix(strings.TrimSpace(in.Organization), "@")
	if organization != "" {
		var n int
		if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM git_accounts WHERE workspace_id = ? AND kind = 'app' AND state = 'ok' AND LOWER(name) = ?`, workspaceID, strings.ToLower(organization)); err != nil {
			return form, "", err
		}
		if n > 0 {
			return form, "", errGitConnected
		}
	}
	var slug string
	if err := q.Get(ctx, &slug, `SELECT slug FROM workspaces WHERE id = ?`, workspaceID); err != nil {
		return form, "", orNotFound(err)
	}
	st := gitAppState{State: randomToken(slug + "."), Account: store.NewID(), Workspace: workspaceID, Session: a.SessionID,
		Expires: s.clock().Add(gitAppTime).UnixMilli()}
	if form.Action, err = github.AppFormURL(organization, st.State); err != nil {
		return form, "", invalid("This is not the name of an organization at GitHub")
	}
	receive := s.Cfg.BaseURL + "/api/v1/git/github/"
	form.Manifest = github.Manifest(github.ManifestInput{
		Name: gitAppName(cmp.Or(organization, slug)), URL: s.Cfg.BaseURL, EventsURL: receive + st.Account + "/events", Quiet: !s.reachable(),
		CreatedURL: receive + "created", InstalledURL: receive + "installed",
	})
	return form, s.seal("git-app", toJSON(st)), nil
}

// reachable is a guess: GitHub sends messages to https only, as we ask it to.
func (s *Service) reachable() bool { return strings.HasPrefix(s.Cfg.BaseURL, "https://") }

// gitAppName suggests how the app is called. Commits and pull requests of agents
// appear under this name, so it says what works there and for whom. It can be changed
// on the page of GitHub, which also says when it is taken. Names end at 34 characters.
func gitAppName(owner string) string {
	return "Kura Agent " + strings.Trim(owner[:min(len(owner), 23)], "-")
}

var errGitConnected = fail(409, "git_connected", "This GitHub account is connected already")

// FinishGitApp takes over the app that GitHub created and returns where the browser
// goes on, which is where repositories are chosen for it. redirect is the page to show
// also when it fails.
func (s *Service) FinishGitApp(ctx context.Context, a Actor, state, code, cookie string) (redirect string, err error) {
	redirect = "/settings"
	// The name in it only leads back to a page, which checks for itself who may see it.
	if slug := slugInState.FindStringSubmatch(state); slug != nil {
		redirect = gitPage(slug[1])
	}
	expired := fail(400, "git_expired", "Creating the app was interrupted or took too long. Try again")
	raw, err := s.unseal("git-app", cookie)
	if err != nil {
		return redirect, expired
	}
	st := fromJSON[gitAppState](raw)
	if st.State == "" || st.State != state || st.Expires < s.clock().UnixMilli() || code == "" || a.Person() != nil || st.Session != a.SessionID {
		return redirect, expired
	}
	if _, err := s.workspaceRole(ctx, s.DB.Q(), a, st.Workspace, canManage); err != nil {
		return redirect, err
	}
	app, err := s.github().Convert(ctx, code)
	if github.KindOf(err) == github.Gone {
		return redirect, expired
	}
	if err != nil {
		return redirect, gitProblem(err)
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error { return s.addGitApp(ctx, q, a, st, app) })
	if err != nil {
		return redirect, err
	}
	return github.InstallURL(app.Slug, st.Account), nil
}

// addGitApp saves a new app. It takes the place of one for the same account that no
// longer works or was never installed.
func (s *Service) addGitApp(ctx context.Context, q *store.Q, a Actor, st gitAppState, app github.NewApp) error {
	if _, err := s.workspaceRole(ctx, q, a, st.Workspace, canManage); err != nil {
		return err
	}
	if err := q.Lock(ctx, "workspaces", st.Workspace); err != nil {
		return err
	}
	var old []struct {
		ID    string `db:"id"`
		State string `db:"state"`
	}
	if err := q.Select(ctx, &old, `SELECT id, state FROM git_accounts WHERE workspace_id = ? AND external_id = ? AND kind = 'app'`, st.Workspace, app.Owner.ID); err != nil {
		return err
	}
	var repos []string
	for _, o := range old {
		if o.State == "ok" {
			return errGitConnected
		}
		if err := q.Select(ctx, &repos, `SELECT id FROM git_repos WHERE account_id = ?`, o.ID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM git_accounts WHERE id = ?`, o.ID); err != nil {
			return err
		}
		q.AfterCommit(func() { s.dropGitClient(o.ID) })
	}
	var secret *string
	if app.Secret != "" {
		secret = new(s.sealGitMessageSecret(st.Account, app.Secret))
	}
	now := s.clock().UnixMilli()
	if err := q.Insert(ctx, "git_accounts", "id, workspace_id, kind, external_id, name, app_id, app_client_id, app_slug, secret, message_secret, messages, state, state_at, created_by, created_at",
		st.Account, st.Workspace, "app", app.Owner.ID, app.Owner.Login, app.ID, optional(app.ClientID), app.Slug, s.sealGitKey(st.Account, app.Key), secret,
		s.reachable() && secret != nil, "pending", now, a.UserID, now); err != nil {
		return orConflict(err, "This GitHub account is connected already")
	}
	for _, id := range repos {
		if err := q.Exec(ctx, `UPDATE git_repos SET account_id = ? WHERE id = ?`, st.Account, id); err != nil {
			return err
		}
	}
	if err := s.audit(ctx, q, a, "git.account_connected", "git_account", st.Account, map[string]any{"name": app.Owner.Login, "kind": "app", "workspace_id": st.Workspace}); err != nil {
		return err
	}
	return s.gitChanged(ctx, q, st.Workspace, "")
}

// GitAppInstalled is where somebody comes back to who chose repositories. state is the
// ID of the account when they came from Kura. The number of the installation is only
// used to find out which of our accounts it could be about: GitHub is asked where the
// app is installed.
func (s *Service) GitAppInstalled(ctx context.Context, a Actor, state string, installation int64) (redirect string, err error) {
	redirect = "/settings"
	if err := a.Person(); err != nil {
		return redirect, err
	}
	q := s.DB.Q()
	accounts, err := selectGitAccounts(ctx, q, `WHERE ga.kind = 'app' AND ga.id = ?`, state)
	if err == nil && len(accounts) == 0 {
		// Somebody began at GitHub, which then sends no state.
		accounts, err = selectGitAccounts(ctx, q, `WHERE ga.kind = 'app' AND (ga.state = 'pending' OR ga.installation_id = ?)
			AND ga.workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id = ? AND role IN ('owner', 'admin'))
			ORDER BY CASE WHEN ga.installation_id = ? THEN 0 ELSE 1 END, ga.id DESC LIMIT 5`, installation, a.UserID, installation)
	}
	if err != nil {
		return redirect, err
	}
	for i, account := range accounts {
		if _, err := s.workspaceRole(ctx, q, a, account.WorkspaceID, canManage); err != nil {
			return redirect, err
		}
		var slug string
		if err := q.Get(ctx, &slug, `SELECT slug FROM workspaces WHERE id = ?`, account.WorkspaceID); err != nil {
			return redirect, orNotFound(err)
		}
		now, err := s.checkGitAccount(ctx, account.ID, true)
		if err != nil || now == "ok" || i == len(accounts)-1 {
			return gitPage(slug) + "?account=" + account.ID, gitProblem(err)
		}
	}
	return redirect, nil
}

// Tokens

// GitTokenForm tells where somebody makes a token. Whose repositories it is for is
// chosen there.
func (s *Service) GitTokenForm(ctx context.Context, a Actor, workspaceID string) (GitTokenForm, error) {
	if _, err := s.workspaceRole(ctx, s.DB.Q(), a, workspaceID, canManage); err != nil {
		return GitTokenForm{}, err
	}
	return GitTokenForm{URL: github.TokenFormURL("")}, nil
}

// Only fine-grained tokens can be made for reading alone. Classic ones, those of other
// programs and the oldest, which have no prefix, bring the rights to write along.
var (
	readToken  = regexp.MustCompile(`^github_pat_[A-Za-z0-9_]{1,500}$`)
	writeToken = regexp.MustCompile(`^(?:gh[a-z]_[A-Za-z0-9_.-]+|[0-9a-f]{40})$`)
)

// AddGitToken tries a token and saves it. A new token of the same person takes over
// the repositories of the old one.
func (s *Service) AddGitToken(ctx context.Context, a Actor, workspaceID string, in GitTokenInput) (GitAccount, error) {
	var out GitAccount
	if _, err := s.workspaceRole(ctx, s.DB.Q(), a, workspaceID, canManage); err != nil {
		return out, err
	}
	token := strings.TrimSpace(in.Token)
	if writeToken.MatchString(token) {
		return out, fail(422, "git_token_classic", "A classic token could also write. Create a fine-grained one, which can only read")
	}
	if !readToken.MatchString(token) {
		return out, fail(422, "git_token", "This is not a token of GitHub")
	}
	client := s.github().Token(token)
	me, err := client.Me(ctx)
	if github.KindOf(err) == github.SignIn {
		return out, fail(422, "git_token", "GitHub does not accept this token")
	}
	if err != nil {
		return out, gitProblem(err)
	}
	repos, err := client.Repos(ctx)
	if err != nil {
		return out, gitProblem(err)
	}
	if len(repos) == 0 {
		return out, fail(422, "git_no_repos", "This token can read no repository. Choose some when you create it")
	}
	var expires *int64
	if at := client.Expires(); !at.IsZero() {
		expires = new(at.UnixMilli())
	}
	id, now := store.NewID(), s.clock().UnixMilli()
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
			return err
		}
		if err := q.Lock(ctx, "workspaces", workspaceID); err != nil {
			return err
		}
		if err := q.Insert(ctx, "git_accounts", "id, workspace_id, kind, external_id, name, secret, state, state_at, expires_at, created_by, created_at",
			id, workspaceID, "token", me.ID, ownerOf(me.Login, repos), s.sealGitKey(id, token), "ok", now, expires, a.UserID, now); err != nil {
			return err
		}
		if out, err = gitAccount(ctx, q, id); err != nil {
			return err
		}
		if err := s.adoptRepos(ctx, q, out, repos); err != nil {
			return err
		}
		if out, err = gitAccount(ctx, q, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "git.account_connected", "git_account", id, map[string]any{"name": out.Name, "kind": "token", "workspace_id": workspaceID}); err != nil {
			return err
		}
		return s.gitChanged(ctx, q, workspaceID, "")
	})
	return out, err
}

// ownerOf names a token by the owner of its repositories. A token has only one owner,
// and a person can have a token for each organization.
func ownerOf(person string, repos []github.Repo) string {
	var name string
	for _, r := range repos {
		owner, _, _ := strings.Cut(r.Name, "/")
		if name != "" && owner != name {
			return person
		}
		name = owner
	}
	return firstNonEmpty(name, person)
}

// adoptRepos gives an account the repositories it can read that nobody reads well any
// more: those without an account, with one that does not work, or with an older token of
// the same person. An app also takes over from a token, because it hears of news at once.
func (s *Service) adoptRepos(ctx context.Context, q *store.Q, account GitAccount, repos []github.Repo) error {
	var known []struct {
		ID         string  `db:"id"`
		ExternalID int64   `db:"external_id"`
		AccountID  *string `db:"account_id"`
		Kind       *string `db:"kind"`
		State      *string `db:"state"`
		Person     *int64  `db:"person"`
	}
	if err := q.Select(ctx, &known, `SELECT gr.id, gr.external_id, gr.account_id, ga.kind, ga.state, ga.external_id AS person
		FROM git_repos gr LEFT JOIN git_accounts ga ON ga.id = gr.account_id WHERE gr.workspace_id = ?`, account.WorkspaceID); err != nil {
		return err
	}
	now := s.clock().UnixMilli()
	var left []string
	for _, k := range known {
		i := slices.IndexFunc(repos, func(r github.Repo) bool { return r.ID == k.ExternalID })
		if i < 0 || deref(k.AccountID) == account.ID {
			continue
		}
		older := deref(k.Kind) == "token" && (account.Kind == "app" || *k.Person == account.ExternalID)
		if k.AccountID != nil && deref(k.State) == "ok" && !older {
			continue
		}
		if err := s.giveRepo(ctx, q, k.ID, account.ID, repos[i], now); err != nil {
			return err
		}
		if err := s.askGitRepo(ctx, q, k.ID, true); err != nil {
			return err
		}
		if older && account.Kind == "token" && !slices.Contains(left, *k.AccountID) {
			left = append(left, *k.AccountID)
		}
	}
	// The old token is of no use once the new one has all it read.
	for _, id := range left {
		n, err := q.ExecN(ctx, `DELETE FROM git_accounts WHERE id = ? AND NOT EXISTS (SELECT 1 FROM git_repos gr WHERE gr.account_id = git_accounts.id)`, id)
		if err != nil {
			return err
		}
		if n > 0 {
			q.AfterCommit(func() { s.dropGitClient(id) })
		}
	}
	return nil
}

// giveRepo has an account read a repository from now on.
func (s *Service) giveRepo(ctx context.Context, q *store.Q, id, accountID string, r github.Repo, now int64) error {
	var was gitRepo
	if err := q.Get(ctx, &was, `SELECT * FROM git_repos WHERE id = ?`, id); err != nil {
		return err
	}
	if err := renameGitRepo(ctx, q, was, r.Name); err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE git_repos SET account_id = ?, private = ?, default_branch = ?, state = 'ok',
		failures = 0, failing_since = NULL, last_error = '', next_read_at = ? WHERE id = ?`, accountID, r.Private, r.DefaultBranch, now, id)
}

// appReads tells whether an app reads a repository well that somebody chooses with a
// token. It stays with the app, or all other projects of the repository would lose their
// messages and build results.
func appReads(ctx context.Context, q *store.Q, r gitRepo, accountID string) (bool, error) {
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(*) FROM git_accounts app JOIN git_accounts chosen ON chosen.id = ? AND chosen.kind = 'token'
		WHERE app.id = ? AND app.kind = 'app' AND app.state = 'ok'`, accountID, deref(r.AccountID))
	return n > 0 && r.State == "ok", err
}

// The state of an account

// checkGitAccount asks GitHub whether an account still works, and returns its state.
// again has the repositories read at once that could not be read before.
func (s *Service) checkGitAccount(ctx context.Context, id string, again bool) (string, error) {
	account, err := gitAccount(ctx, s.DB.Q(), id)
	if err != nil {
		return "", err
	}
	if account.Kind == "token" {
		client, err := s.gitClient(ctx, id)
		if err != nil {
			return "", err
		}
		state := "ok"
		switch _, err := client.Me(ctx); github.KindOf(err) {
		case github.SignIn:
			state = "expired"
		case github.NoAccess:
			state = "no_access"
		default:
			if err != nil {
				return "", err
			}
		}
		return state, s.setGitAccount(ctx, account, state, nil)
	}
	app, err := s.gitApp(ctx, id)
	if err != nil {
		return "", err
	}
	list, err := app.Installations(ctx)
	if kind := github.KindOf(err); kind == github.SignIn || kind == github.Gone {
		// The app itself was deleted.
		return "no_access", s.setGitAccount(ctx, account, "no_access", nil)
	}
	if err != nil {
		return "", err
	}
	// It can only be installed on the account that it belongs to.
	i := slices.IndexFunc(list, func(at github.Installation) bool { return at.Account.ID == account.ExternalID })
	if i < 0 {
		state := "no_access"
		if account.State == "pending" {
			state = "pending"
		}
		return state, s.setGitAccount(ctx, account, state, nil)
	}
	state := "ok"
	if list[i].Paused() {
		state = "paused"
	}
	if len(list[i].Permissions) > 0 {
		if err := s.syncInstallationPermissions(ctx, account, list[i]); err != nil {
			return state, err
		}
	}
	if slug := list[i].AppSlug; slug != "" && slug != deref(account.AppSlug) {
		// The app got another name at GitHub, and with it other addresses and another name
		// of its bot account, which is asked for again.
		if err := s.DB.Q().Exec(ctx, `UPDATE git_accounts SET app_slug = ?, bot_user_id = NULL WHERE id = ?`, slug, account.ID); err != nil {
			return state, err
		}
	}
	if err := s.setGitAccount(ctx, account, state, &list[i]); err != nil || state != "ok" {
		return state, err
	}
	if !again && account.State == "ok" {
		return state, nil
	}
	client, err := s.gitClient(ctx, id)
	if err != nil {
		return state, err
	}
	repos, err := client.Repos(ctx)
	if err != nil {
		return state, err
	}
	return state, s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Lock(ctx, "workspaces", account.WorkspaceID); err != nil {
			return err
		}
		if err := s.adoptRepos(ctx, q, account, repos); err != nil {
			return err
		}
		var broken []string
		if err := q.Select(ctx, &broken, `SELECT id FROM git_repos WHERE account_id = ? AND (failures > 0 OR state <> 'ok')`, id); err != nil {
			return err
		}
		for _, repo := range broken {
			if err := s.askGitRepo(ctx, q, repo, true); err != nil {
				return err
			}
		}
		return nil
	})
}

// setGitAccount saves what GitHub said about an account. at is where an app is
// installed. Those who manage the workspace hear once that one stopped working.
func (s *Service) setGitAccount(ctx context.Context, account GitAccount, state string, at *github.Installation) error {
	installation, name := (*int64)(nil), account.Name
	if at != nil {
		installation, name = &at.ID, firstNonEmpty(at.Account.Login, name)
	}
	same := installation == nil && account.InstallationID == nil || installation != nil && account.InstallationID != nil && *installation == *account.InstallationID
	if state == account.State && name == account.Name && same {
		return nil
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Exec(ctx, `UPDATE git_accounts SET installation_id = ?, name = ? WHERE id = ?`, installation, name, account.ID); err != nil {
			return err
		}
		n, err := q.ExecN(ctx, `UPDATE git_accounts SET state = ?, state_at = ? WHERE id = ? AND state = ? AND state <> ?`,
			state, s.clock().UnixMilli(), account.ID, account.State, state)
		if err != nil || n == 0 {
			return err
		}
		if account.State == "ok" {
			account.Name = name
			if err := s.tellGitManagers(ctx, q, gitNotices[state], account); err != nil {
				return err
			}
		}
		return s.gitChanged(ctx, q, account.WorkspaceID, "")
	})
}

// gitAccountFailed is called by the reader when GitHub refused an account: err has the
// kind SignIn or NoAccess. It sets the state and tells those who manage the workspace
// once. gitAccountWorks is called after every round that worked and takes it back.
//
// A repository can be refused while its account works, so GitHub is asked first. Do not
// call it inside a transaction.
func (s *Service) gitAccountFailed(ctx context.Context, accountID string, err error) error {
	state, again := s.checkGitAccount(ctx, accountID, false)
	if again != nil && github.KindOf(again) == 0 {
		return again
	}
	if state != "" {
		s.Log.Info("GitHub refused an account", "account", accountID, "state", state, "err", err)
	}
	return nil
}

func (s *Service) gitAccountWorks(ctx context.Context, accountID string) error {
	q := s.DB.Q()
	var state string
	if err := q.Get(ctx, &state, `SELECT state FROM git_accounts WHERE id = ?`, accountID); err != nil || state == "ok" {
		// It may have been disconnected during the round.
		if store.NotFound(err) {
			return nil
		}
		return err
	}
	account, err := gitAccount(ctx, q, accountID)
	if err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if err := q.Exec(ctx, `UPDATE git_accounts SET state = 'ok', state_at = ? WHERE id = ? AND state <> 'ok'`, s.clock().UnixMilli(), accountID); err != nil {
			return err
		}
		return s.gitChanged(ctx, q, account.WorkspaceID, "")
	})
}

// What the inbox says about accounts.
const (
	noticeGitExpires  = "git.expires"
	noticeGitExpired  = "git.expired"
	noticeGitNoAccess = "git.no_access"
	noticeGitPaused   = "git.paused"
)

var gitNotices = map[string]string{"expired": noticeGitExpired, "no_access": noticeGitNoAccess, "paused": noticeGitPaused}

// tellGitManagers puts a notice about an account into the inbox of everybody who
// manages its workspace.
func (s *Service) tellGitManagers(ctx context.Context, q *store.Q, kind string, account GitAccount) error {
	if kind == "" {
		return nil
	}
	var workspace string
	if err := q.Get(ctx, &workspace, `SELECT name FROM workspaces WHERE id = ?`, account.WorkspaceID); err != nil {
		return orNotFound(err)
	}
	var people []string
	if err := q.Select(ctx, &people, `SELECT u.id FROM workspace_members wm JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = ? AND wm.role IN ('owner', 'admin') AND u.kind = 'human' AND u.disabled_at IS NULL ORDER BY u.id`, account.WorkspaceID); err != nil {
		return err
	}
	for _, id := range people {
		if err := s.addNotice(ctx, q, id, kind, map[string]any{"name": account.Name, "workspace_id": account.WorkspaceID, "workspace": workspace, "expires_at": account.ExpiresAt}); err != nil {
			return err
		}
	}
	return nil
}

// gitWarning is how long before its end a token is worth a notice.
const gitWarning = 14 * 24 * time.Hour

// WatchGitAccounts warns once, 14 days before a token ends, and says when one has
// ended. It also asks what became of each app: whether it is paused, removed or back,
// what it may do and how it is called, because not every server gets messages and
// GitHub sends none for a new name.
func (s *Service) WatchGitAccounts(ctx context.Context) error {
	now := s.clock()
	q := s.DB.Q()
	ending, err := selectGitAccounts(ctx, q, `WHERE ga.kind = 'token' AND ga.state = 'ok' AND ga.expires_at IS NOT NULL AND ga.expires_at <= ? ORDER BY ga.id`, now.Add(gitWarning).UnixMilli())
	if err != nil {
		return err
	}
	for _, account := range ending {
		if *account.ExpiresAt <= now.UnixMilli() {
			err = s.setGitAccount(ctx, account, "expired", nil)
		} else if account.WarnedAt == nil {
			err = s.DB.Tx(ctx, func(q *store.Q) error {
				n, err := q.ExecN(ctx, `UPDATE git_accounts SET warned_at = ? WHERE id = ? AND warned_at IS NULL`, now.UnixMilli(), account.ID)
				if err != nil || n == 0 {
					return err
				}
				return s.tellGitManagers(ctx, q, noticeGitExpires, account)
			})
		}
		if err != nil {
			return err
		}
	}
	apps, err := selectGitAccounts(ctx, q, `WHERE ga.kind = 'app' ORDER BY ga.id`)
	if err != nil {
		return err
	}
	for _, account := range apps {
		if _, err := s.checkGitAccount(ctx, account.ID, false); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// The next one can work, and an hour later this one is asked again.
			s.Log.Warn("checking a GitHub account failed", "account", account.ID, "err", err)
		}
	}
	return nil
}

// Repositories

// GitRepoChoices lists the repositories that an account can read.
func (s *Service) GitRepoChoices(ctx context.Context, a Actor, accountID string) ([]GitRepoChoice, error) {
	if _, err := s.managedGitAccount(ctx, s.DB.Q(), a, accountID); err != nil {
		return nil, err
	}
	_, repos, err := s.gitRepos(ctx, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]GitRepoChoice, len(repos))
	for i, r := range repos {
		out[i] = GitRepoChoice{ExternalID: r.ID, Name: r.Name, Private: r.Private, Archived: r.Archived, DefaultBranch: r.DefaultBranch}
	}
	slices.SortFunc(out, func(x, y GitRepoChoice) int { return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)) })
	return out, nil
}

// gitRepos asks GitHub what an account can read.
func (s *Service) gitRepos(ctx context.Context, accountID string) (*github.Client, []github.Repo, error) {
	client, err := s.gitClient(ctx, accountID)
	if err != nil {
		return nil, nil, gitProblem(err)
	}
	repos, err := client.Repos(ctx)
	if err != nil {
		return nil, nil, s.asked(ctx, accountID, err)
	}
	return client, repos, nil
}

// mayChooseRepo checks who chooses a repository. The list names private ones, so it
// takes somebody who manages the workspace, not only the project.
func (s *Service) mayChooseRepo(ctx context.Context, q *store.Q, a Actor, projectID, accountID string) (projectAccess, error) {
	acc, err := s.project(ctx, q, a, projectID, canManage)
	if err != nil {
		return acc, err
	}
	if _, err := s.workspaceRole(ctx, q, a, acc.Project.WorkspaceID, canManage); err != nil {
		return acc, err
	}
	account, err := gitAccount(ctx, q, accountID)
	if err == nil && account.WorkspaceID != acc.Project.WorkspaceID {
		err = errNotFound
	}
	return acc, err
}

func (s *Service) chosenRepo(ctx context.Context, in ProjectRepoInput) (*github.Client, github.Repo, error) {
	client, repos, err := s.gitRepos(ctx, in.AccountID)
	if err != nil {
		return nil, github.Repo{}, err
	}
	i := slices.IndexFunc(repos, func(r github.Repo) bool { return r.ID == in.ExternalID })
	if i < 0 {
		return nil, github.Repo{}, fail(409, "git_missing", "This account cannot read the repository. Choose it at GitHub first")
	}
	return client, repos[i], nil
}

// PreviewProjectRepo tells what connecting would do. It writes nothing.
func (s *Service) PreviewProjectRepo(ctx context.Context, a Actor, projectID string, in ProjectRepoInput) (RepoPreview, error) {
	q := s.DB.Q()
	acc, err := s.mayChooseRepo(ctx, q, a, projectID, in.AccountID)
	if err != nil {
		return RepoPreview{}, err
	}
	client, repo, err := s.chosenRepo(ctx, in)
	if err != nil {
		return RepoPreview{}, err
	}
	releases, _, _, err := client.Releases(ctx, repo.Name, "", true)
	if err != nil {
		return RepoPreview{}, s.asked(ctx, in.AccountID, err)
	}
	var tags []github.Tag
	if in.ReleaseSource == "tags" || in.ReleaseSource == "" && len(releases) == 0 {
		if tags, _, _, err = client.Tags(ctx, repo.Name, ""); err != nil {
			return RepoPreview{}, s.asked(ctx, in.AccountID, err)
		}
	}
	source := firstNonEmpty(in.ReleaseSource, releaseSource(releases, tags))

	// A repository that was connected before has releases that are linked already.
	var linked []gitRelease
	if err := q.Select(ctx, &linked, `SELECT rl.* FROM git_releases rl JOIN project_repos pr ON pr.id = rl.project_repo_id JOIN git_repos gr ON gr.id = pr.repo_id
		WHERE pr.project_id = ? AND gr.external_id = ? AND rl.release_id IS NOT NULL`, projectID, in.ExternalID); err != nil {
		return RepoPreview{}, err
	}
	var own []releaseName
	if err := q.Select(ctx, &own, `SELECT id, name FROM releases WHERE project_id = ? AND id NOT IN (SELECT rl.release_id FROM git_releases rl
		JOIN project_repos pr ON pr.id = rl.project_repo_id WHERE pr.project_id = ? AND rl.release_id IS NOT NULL) ORDER BY id`, projectID, projectID); err != nil {
		return RepoPreview{}, err
	}
	releases, tags, again := withoutLinked(source, releases, tags, linked)
	out := previewReleases(source, releases, tags, own)
	out.Releases, out.Matched = out.Releases+again.Releases, out.Matched+again.Releases
	out.Drafts, out.Prereleases = out.Drafts+again.Drafts, out.Prereleases+again.Prereleases

	if repo.Private {
		readers, err := s.audience(ctx, q, acc.Project.WorkspaceID, projectID)
		if err != nil {
			return out, err
		}
		out.WiderReaders = len(readers) > 1
	}
	var first []string
	if err := q.Select(ctx, &first, `SELECT id FROM statuses WHERE project_id = ? AND category = 'in_progress' ORDER BY rank LIMIT 1`, projectID); err != nil {
		return out, err
	}
	if len(first) > 0 {
		out.OpenedStatusID = &first[0]
	}
	return out, nil
}

// withoutLinked takes out what an earlier connection has linked, and counts it.
func withoutLinked(source string, releases []github.Release, tags []github.Tag, linked []gitRelease) ([]github.Release, []github.Tag, RepoPreview) {
	var again RepoPreview
	numbers, names := map[int64]bool{}, map[string]bool{}
	for _, l := range linked {
		if l.ExternalID != nil {
			numbers[*l.ExternalID] = true
		} else {
			names[l.Tag] = true
		}
	}
	if source == "tags" {
		tags = slices.DeleteFunc(slices.Clone(tags), func(t github.Tag) bool {
			if !names[t.Name] {
				return false
			}
			again.Releases++
			if isPreTag(t.Name) {
				again.Prereleases++
			}
			return true
		})
		return releases, tags, again
	}
	releases = slices.DeleteFunc(slices.Clone(releases), func(r github.Release) bool {
		if !numbers[r.ID] {
			return false
		}
		again.Releases++
		if r.Draft {
			again.Drafts++
		}
		if r.Prerelease {
			again.Prereleases++
		}
		return true
	})
	return releases, tags, again
}

// ProjectRepos lists the repositories of a project.
func (s *Service) ProjectRepos(ctx context.Context, a Actor, projectID string) ([]ProjectRepo, error) {
	q := s.DB.Q()
	acc, err := s.anyProject(ctx, q, a, projectID, canRead)
	if err != nil {
		return nil, err
	}
	out, err := selectProjectRepos(ctx, q, `WHERE pr.project_id = ? AND pr.enabled ORDER BY pr.enabled_at, pr.id`, projectID)
	if acc.Level < canManage {
		for i := range out {
			out[i].LastError = ""
			out[i].PermissionsURL = nil
		}
	}
	return out, err
}

func (s *Service) projectRepo(ctx context.Context, q *store.Q, id string) (ProjectRepo, error) {
	rows, err := selectProjectRepos(ctx, q, `WHERE pr.id = ? AND pr.enabled`, id)
	if err != nil {
		return ProjectRepo{}, err
	}
	if len(rows) == 0 {
		return ProjectRepo{}, errNotFound
	}
	return rows[0], nil
}

// repoStatus checks a status that was chosen for a movement. "" is none.
func repoStatus(ctx context.Context, q *store.Q, projectID, id string) (*string, error) {
	if id == "" {
		return nil, nil
	}
	var n int
	if err := q.Get(ctx, &n, `SELECT COUNT(*) FROM statuses WHERE id = ? AND project_id = ?`, id, projectID); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, invalid("The status is not in this project")
	}
	return &id, nil
}

// repoBranch checks the name of a branch at GitHub. It returns nil for the default one,
// which is then followed when it changes.
func (s *Service) repoBranch(ctx context.Context, client *github.Client, accountID, repo, standard, branch string) (*string, error) {
	branch = strings.TrimSpace(branch)
	if branch == "" || branch == standard {
		return nil, nil
	}
	if utf8.RuneCountInString(branch) > 255 {
		return nil, invalid("The name of the branch is too long")
	}
	_, _, err := client.Head(ctx, repo, branch, "")
	switch github.KindOf(err) {
	case github.Gone, github.Refused:
		return nil, fail(422, "git_branch", "The repository has no branch with this name")
	}
	if err != nil {
		return nil, s.asked(ctx, accountID, err)
	}
	return &branch, nil
}

var errReleasesTaken = fail(409, "git_releases_taken", "The releases of this project come from another repository")

// followsOther tells whether another connection of the project gives its releases.
func followsOther(ctx context.Context, q *store.Q, projectID, id string) error {
	var n int
	err := q.Get(ctx, &n, `SELECT COUNT(*) FROM project_repos WHERE project_id = ? AND enabled AND follows_releases AND id <> ?`, projectID, id)
	if err == nil && n > 0 {
		return errReleasesTaken
	}
	return err
}

// readAnew forgets what a repository was read with last, so that the next round reads
// everything also for a connection that is new or asks for something else.
func readAnew(ctx context.Context, q *store.Q, repoID string) error {
	return q.Exec(ctx, `UPDATE git_repos SET etags = '{}', listed_at = NULL WHERE id = ?`, repoID)
}

// forgetDeleted lets releases come back that were deleted here.
func forgetDeleted(ctx context.Context, q *store.Q, projectRepoID string) error {
	return q.Exec(ctx, `DELETE FROM git_releases WHERE project_repo_id = ? AND release_id IS NULL AND gone_at IS NULL`, projectRepoID)
}

func setGitBranch(ctx context.Context, q *store.Q, repoID string, before, branch *string) error {
	if deref(before) == deref(branch) {
		return nil
	}
	return q.Exec(ctx, `UPDATE git_repos SET branch = ?, head = NULL, build_state = NULL, build_url = NULL WHERE id = ?`, branch, repoID)
}

// ConnectProjectRepo connects a repository and has it read at once.
func (s *Service) ConnectProjectRepo(ctx context.Context, a Actor, projectID string, in ProjectRepoInput) (ProjectRepo, error) {
	var out ProjectRepo
	if _, err := s.mayChooseRepo(ctx, s.DB.Q(), a, projectID, in.AccountID); err != nil {
		return out, err
	}
	client, repo, err := s.chosenRepo(ctx, in)
	if err != nil {
		return out, err
	}
	var branch *string
	if in.Branch != nil {
		if branch, err = s.repoBranch(ctx, client, in.AccountID, repo.Name, repo.DefaultBranch, *in.Branch); err != nil {
			return out, err
		}
	}
	source := firstNonEmpty(in.ReleaseSource, "releases")
	if in.ReleaseSource == "" && in.FollowsReleases {
		releases, _, _, err := client.Releases(ctx, repo.Name, "", false)
		if err != nil {
			return out, s.asked(ctx, in.AccountID, err)
		}
		var tags []github.Tag
		if len(releases) == 0 {
			if tags, _, _, err = client.Tags(ctx, repo.Name, ""); err != nil {
				return out, s.asked(ctx, in.AccountID, err)
			}
		}
		source = releaseSource(releases, tags)
	}
	now := s.clock().UnixMilli()
	past := "off"
	if in.FollowsReleases && in.TakePast {
		past = "waiting"
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		acc, err := s.mayChooseRepo(ctx, q, a, projectID, in.AccountID)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, acc.Project.WorkspaceID, projectID); err != nil {
			return err
		}
		opened, err := repoStatus(ctx, q, projectID, deref(in.OpenedStatusID))
		if err != nil {
			return err
		}
		merged, err := repoStatus(ctx, q, projectID, deref(in.MergedStatusID))
		if err != nil {
			return err
		}
		workspaceID := acc.Project.WorkspaceID
		if err := q.Exec(ctx, `INSERT INTO git_repos (id, workspace_id, account_id, external_id, name, private, default_branch, next_read_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (workspace_id, external_id) DO NOTHING`,
			store.NewID(), workspaceID, in.AccountID, repo.ID, repo.Name, repo.Private, repo.DefaultBranch, now, now); err != nil {
			return err
		}
		if err := takeRepoName(ctx, q, workspaceID, repo.Name); err != nil {
			return err
		}
		var at gitRepo
		if err := q.Get(ctx, &at, `SELECT * FROM git_repos WHERE workspace_id = ? AND external_id = ?`, workspaceID, repo.ID); err != nil {
			return err
		}
		keeps, err := appReads(ctx, q, at, in.AccountID)
		if err != nil {
			return err
		}
		if !keeps {
			if err := s.giveRepo(ctx, q, at.ID, in.AccountID, repo, now); err != nil {
				return err
			}
		}
		if in.Branch != nil {
			if err := setGitBranch(ctx, q, at.ID, at.Branch, branch); err != nil {
				return err
			}
		}
		var priorRepos int64
		if err := q.Get(ctx, &priorRepos, `SELECT COUNT(*) FROM project_repos WHERE project_id = ?`, projectID); err != nil {
			return err
		}
		var known []struct {
			ID      string `db:"id"`
			Enabled bool   `db:"enabled"`
		}
		if err := q.Select(ctx, &known, `SELECT id, enabled FROM project_repos WHERE project_id = ? AND repo_id = ?`, projectID, at.ID); err != nil {
			return err
		}
		id := store.NewID()
		if len(known) > 0 {
			// Without an account it is only a memory, and choosing it again repairs it.
			if known[0].Enabled && at.AccountID != nil {
				return fail(409, "exists", "This repository is connected already")
			}
			id = known[0].ID
		}
		if in.FollowsReleases {
			if err := followsOther(ctx, q, projectID, id); err != nil {
				return err
			}
		}
		if len(known) == 0 {
			err = q.Insert(ctx, "project_repos", "id, project_id, repo_id, enabled_at, follows_releases, release_source, opened_status_id, merged_status_id, past, created_by, created_at",
				id, projectID, at.ID, now, in.FollowsReleases, source, opened, merged, past, a.UserID, now)
		} else {
			err = q.Exec(ctx, `UPDATE project_repos SET enabled = TRUE, enabled_at = ?, follows_releases = ?, release_source = ?, opened_status_id = ?, merged_status_id = ?,
				past = ?, past_done = 0, past_total = 0, created_by = ? WHERE id = ?`, now, in.FollowsReleases, source, opened, merged, past, a.UserID, id)
		}
		if err != nil {
			return orConflict(err, "Somebody else has just connected a repository")
		}
		// A new project defaults to 'docs' while its repository is unknown. When its very first
		// connected repository is public and nobody changed agents_internet yet, switch to 'read'.
		if priorRepos == 0 && !repo.Private && acc.Project.AgentsInternet == internetDocs {
			var touched int64
			if err := q.Get(ctx, &touched, `SELECT COUNT(*) FROM events WHERE project_id = ? AND kind = 'project.updated' AND field = 'agents_internet'`, projectID); err != nil {
				return err
			}
			if touched == 0 {
				if err := q.Exec(ctx, `UPDATE projects SET agents_internet = ? WHERE id = ?`, internetRead, projectID); err != nil {
					return err
				}
				if err := q.Insert(ctx, "events", "id, workspace_id, project_id, actor_id, via, kind, field, old_value, new_value, created_at",
					store.NewID(), workspaceID, projectID, nil, "system", "project.updated", "agents_internet", internetDocs, internetRead, now); err != nil {
					return err
				}
			}
		}
		if past == "waiting" {
			if err := forgetDeleted(ctx, q, id); err != nil {
				return err
			}
		}
		if err := readAnew(ctx, q, at.ID); err != nil {
			return err
		}
		if err := s.askGitRepo(ctx, q, at.ID, true); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "git.repo_connected", "project_repo", id, map[string]any{"name": repo.Name, "project_id": projectID, "private": repo.Private}); err != nil {
			return err
		}
		if out, err = s.projectRepo(ctx, q, id); err != nil {
			return err
		}
		return s.gitChanged(ctx, q, workspaceID, projectID)
	})
	return out, err
}

// UpdateProjectRepo changes a connection. The branch belongs to the repository and so
// to all its projects, and it decides whose commits are shown. Like the repository it is
// chosen by somebody who manages the workspace.
func (s *Service) UpdateProjectRepo(ctx context.Context, a Actor, id string, in ProjectRepoChange) (ProjectRepo, error) {
	var branch *string
	q := s.DB.Q()
	was, workspaceID, err := s.managedRepo(ctx, q, a, id, true)
	if err != nil {
		return was, err
	}
	if in.Branch != nil {
		if _, err := s.workspaceRole(ctx, q, a, workspaceID, canManage); err != nil {
			return was, err
		}
		var accountID *string
		if err := q.Get(ctx, &accountID, `SELECT account_id FROM git_repos WHERE id = ?`, was.RepoID); err != nil {
			return was, orNotFound(err)
		}
		if accountID == nil {
			return was, errGitAccount
		}
		client, err := s.gitClient(ctx, *accountID)
		if err != nil {
			return was, gitProblem(err)
		}
		if branch, err = s.repoBranch(ctx, client, *accountID, was.Name, was.DefaultBranch, *in.Branch); err != nil {
			return was, err
		}
	}
	var out ProjectRepo
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if err := lockWork(ctx, q, workspaceID, was.ProjectID); err != nil {
			return err
		}
		now, workspaceID, err := s.managedRepo(ctx, q, a, id, true)
		if err != nil {
			return err
		}
		if in.FollowsIssues != nil && *in.FollowsIssues != now.FollowsIssues {
			if *in.FollowsIssues {
				if err := s.followIssues(ctx, q, &now, GitIssueChoice{State: "none"}); err != nil {
					return err
				}
			} else if err := stopIssues(ctx, q, id); err != nil {
				return err
			}
		}
		if in.OpenedStatusID != nil {
			if now.OpenedStatusID, err = repoStatus(ctx, q, now.ProjectID, *in.OpenedStatusID); err != nil {
				return err
			}
		}
		if in.MergedStatusID != nil {
			if now.MergedStatusID, err = repoStatus(ctx, q, now.ProjectID, *in.MergedStatusID); err != nil {
				return err
			}
		}
		anew := false
		if in.FollowsReleases != nil && *in.FollowsReleases != now.FollowsReleases {
			if now.FollowsReleases = *in.FollowsReleases; now.FollowsReleases {
				if err := followsOther(ctx, q, now.ProjectID, id); err != nil {
					return err
				}
				anew = true
			} else if oneOf(now.Past, "waiting", "running") {
				now.Past = "off"
			}
		}
		if in.ReleaseSource != nil && *in.ReleaseSource != now.ReleaseSource {
			now.ReleaseSource, anew = *in.ReleaseSource, true
		}
		if anew {
			// What came out until now is the past of what it follows, and nobody is told.
			now.EnabledAt = s.clock().UnixMilli()
		}
		if in.TakePast != nil && *in.TakePast {
			if !now.FollowsReleases {
				return invalid("Only a repository that gives the releases can take over the past")
			}
			now.Past, now.PastDone, now.PastTotal, anew = "waiting", 0, 0, true
			if err := forgetDeleted(ctx, q, id); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `UPDATE project_repos SET enabled_at = ?, follows_releases = ?, release_source = ?, opened_status_id = ?, merged_status_id = ?, past = ?, past_done = ?, past_total = ? WHERE id = ?`,
			now.EnabledAt, now.FollowsReleases, now.ReleaseSource, now.OpenedStatusID, now.MergedStatusID, now.Past, now.PastDone, now.PastTotal, id); err != nil {
			return orConflict(err, errReleasesTaken.Error())
		}
		if in.Branch != nil && deref(branch) != deref(now.Branch) {
			if err := setGitBranch(ctx, q, now.RepoID, now.Branch, branch); err != nil {
				return err
			}
			anew = true
		}
		if anew {
			if err := readAnew(ctx, q, now.RepoID); err != nil {
				return err
			}
			if err := s.askGitRepo(ctx, q, now.RepoID, true); err != nil {
				return err
			}
		}
		if out, err = s.projectRepo(ctx, q, id); err != nil {
			return err
		}
		return s.gitChanged(ctx, q, workspaceID, now.ProjectID)
	})
	return out, err
}

// managedRepo loads a connection for somebody who manages its project. active refuses
// an archived project.
func (s *Service) managedRepo(ctx context.Context, q *store.Q, a Actor, id string, active bool) (out ProjectRepo, workspaceID string, err error) {
	if out, err = s.projectRepo(ctx, q, id); err != nil {
		return ProjectRepo{}, "", err
	}
	check := s.anyProject
	if active {
		check = s.project
	}
	acc, err := check(ctx, q, a, out.ProjectID, canManage)
	if err != nil {
		return ProjectRepo{}, "", err
	}
	return out, acc.Project.WorkspaceID, nil
}

// DisconnectProjectRepo ends a connection. Releases, links and code lists stay.
func (s *Service) DisconnectProjectRepo(ctx context.Context, a Actor, id string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		repo, workspaceID, err := s.managedRepo(ctx, q, a, id, false)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, workspaceID, repo.ProjectID); err != nil {
			return err
		}
		if err := q.Exec(ctx, `UPDATE project_repos SET `+endConnection+`, past = CASE WHEN past = 'done' THEN past ELSE 'off' END WHERE id = ? AND enabled`, id); err != nil {
			return err
		}
		if err := s.audit(ctx, q, a, "git.repo_removed", "project_repo", id, map[string]any{"name": repo.Name, "project_id": repo.ProjectID}); err != nil {
			return err
		}
		return s.gitChanged(ctx, q, workspaceID, repo.ProjectID)
	})
}

// ReadProjectRepo has a repository read now.
func (s *Service) ReadProjectRepo(ctx context.Context, a Actor, id string) (out ProjectRepo, err error) {
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		if out, _, err = s.managedRepo(ctx, q, a, id, true); err != nil {
			return err
		}
		if out.AccountState == nil {
			return errGitAccount
		}
		return s.askGitRepo(ctx, q, out.RepoID, true)
	})
	return out, err
}

// Messages

var errGitMessage = fail(401, "unauthenticated", "The signature of this message is not right")

// wrongGitMessages is how many messages with a wrong signature, or that did not arrive as
// a whole, an address may send in 15 minutes.
func wrongGitMessages(ip string) limit { return limit{"git-message:" + addressKey(ip), 30} }

// MayReceiveGit refuses an address that has sent too many wrong messages, before
// anything of the next one is read.
func (s *Service) MayReceiveGit(ip string) error {
	if s.limits.full(wrongGitMessages(ip)) {
		return fail(429, "rate_limited", "Too many attempts. Try again in a few minutes")
	}
	return nil
}

// GitMessageBroke counts a message that did not arrive as a whole like one with a wrong
// signature. Otherwise somebody could keep all others waiting with slow ones for ever.
func (s *Service) GitMessageBroke(ip string) {
	// At the limit there is nothing more to count.
	_, _ = s.limits.take(wrongGitMessages(ip))
}

// ReceiveGitMessage takes a message from GitHub. It checks the signature before it
// reads a byte of it, answers an unknown account in the same way as a wrong signature,
// notes that there is something to look at, and hands drafts to takeDraftMessage.
//
// after is work that calls GitHub and may be nil. It belongs after the answer, because
// GitHub waits only for a short time.
func (s *Service) ReceiveGitMessage(ctx context.Context, ip, accountID, event, signature string, body []byte) (after func(context.Context) error, err error) {
	undo, err := s.limits.take(wrongGitMessages(ip))
	if err != nil {
		return nil, err
	}
	secret, err := s.gitMessageSecret(ctx, accountID)
	if err != nil {
		// To the outside this account is like one that is not there.
		s.Log.Error("the secret for messages from GitHub cannot be read", "account", accountID, "err", err)
		secret = ""
	}
	if !github.Signed(secret, body, signature) {
		return nil, errGitMessage
	}
	undo()
	now := s.clock().UnixMilli()
	if err := s.DB.Q().Exec(ctx, `UPDATE git_accounts SET last_message_at = ? WHERE id = ?`, now, accountID); err != nil {
		return nil, err
	}
	if !github.Wanted(event) {
		return nil, nil
	}
	m, err := github.ParseMessage(event, body)
	if err != nil {
		return nil, invalid("The message cannot be read")
	}
	if m.AboutAccount() {
		return func(ctx context.Context) error {
			_, err := s.checkGitAccount(ctx, accountID, true)
			return err
		}, nil
	}
	var repoID string
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		err := q.Get(ctx, &repoID, `SELECT id FROM git_repos WHERE account_id = ? AND external_id = ?`, accountID, m.Repo)
		if store.NotFound(err) {
			// The app may read more than projects are connected to.
			return nil
		}
		if err != nil {
			return err
		}
		if m.Issue != 0 && oneOf(m.Action, "deleted", "transferred") {
			// No list names what is gone, so it is asked for alone. This comes first, because
			// those who have an issue ask for a look at the repository.
			if err := q.Exec(ctx, `UPDATE git_issues SET look = TRUE WHERE number = ? AND project_repo_id IN (SELECT id FROM project_repos WHERE repo_id = ?)`, m.Issue, repoID); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `UPDATE git_repos SET last_message_at = ? WHERE id = ?`, now, repoID); err != nil {
			return err
		}
		return s.askGitRepo(ctx, q, repoID, false)
	})
	if err != nil || repoID == "" {
		return nil, err
	}
	if m.PRComment != nil {
		return nil, s.handlePRCommentMessage(ctx, repoID, m)
	}
	if m.Release == nil {
		return nil, nil
	}
	return nil, s.takeDraftMessage(ctx, repoID, *m.Release, m.Action == "deleted")
}
