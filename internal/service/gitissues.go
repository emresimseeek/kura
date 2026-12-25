package service

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// Issues of a repository. A project takes them over once and follows them from then on.
// People work on them here, and nothing is written back.
//
// What somebody without write rights wrote on a public repository waits in git_issues and
// git_comments until a person lets it in, see gitbox.go. Only then is there a row in
// issues or comments, so nothing else has to know about texts that wait.

var (
	errGitIssuesTaken   = fail(409, "git_issues_taken", "Another project already gets the issues of this repository")
	errGitIssuesOff     = fail(409, "git_issues_off", "This repository has no issues at GitHub")
	errGitIssuesRunning = fail(409, "git_issues_running", "The issues are being taken over. Wait until that is done")
)

// gitIssue is a row of git_issues: an issue at GitHub as it was read last.
type gitIssue struct {
	ID            string  `db:"id"`
	ProjectRepoID string  `db:"project_repo_id"`
	ExternalID    int64   `db:"external_id"`
	Number        int64   `db:"number"`
	URL           string  `db:"url"`
	Place         string  `db:"place"`
	IssueID       *string `db:"issue_id"`
	DuplicateOf   *string `db:"duplicate_of"`
	Follows       bool    `db:"follows"`

	Title            string `db:"title"`
	Body             string `db:"body"`
	Revision         int64  `db:"revision"`
	AcceptedRevision *int64 `db:"accepted_revision"`
	TitleFrom        string `db:"title_from"`
	TextFrom         string `db:"text_from"`

	Author           string  `db:"author"`
	AuthorExternalID *int64  `db:"author_external_id"`
	Bot              bool    `db:"bot"`
	Outside          bool    `db:"outside"`
	LabelsRaw        string  `db:"labels"`
	Milestone        string  `db:"milestone"`
	TypeName         string  `db:"type_name"`
	AssigneesRaw     string  `db:"assignees"`
	ParentNumber     *int64  `db:"parent_number"`
	ParentUsed       bool    `db:"parent_used"`
	State            string  `db:"state"`
	StateReason      string  `db:"state_reason"`
	ClosedAt         *int64  `db:"closed_at"`
	StateUsed        *string `db:"state_used"`
	Refused          *string `db:"refused"`
	Gone             *string `db:"gone"`
	GoneAt           *int64  `db:"gone_at"`
	Look             bool    `db:"look"`
	CommentsReadAt   *int64  `db:"comments_read_at"`
	CommentsMore     bool    `db:"comments_more"`
	DecidedBy        *string `db:"decided_by"`
	DecidedAt        *int64  `db:"decided_at"`
	ChangedAt        int64   `db:"changed_at"`
	CreatedAt        int64   `db:"created_at"`
}

// gitComment is a row of git_comments.
type gitComment struct {
	ID               string  `db:"id"`
	GitIssueID       string  `db:"git_issue_id"`
	ExternalID       int64   `db:"external_id"`
	URL              string  `db:"url"`
	Place            string  `db:"place"`
	CommentID        *string `db:"comment_id"`
	WaitingBody      *string `db:"waiting_body"`
	Digest           string  `db:"digest"`
	Revision         int64   `db:"revision"`
	Author           string  `db:"author"`
	AuthorExternalID *int64  `db:"author_external_id"`
	Bot              bool    `db:"bot"`
	Outside          bool    `db:"outside"`
	DecidedBy        *string `db:"decided_by"`
	DecidedAt        *int64  `db:"decided_at"`
	ChangedAt        int64   `db:"changed_at"`
	CreatedAt        int64   `db:"created_at"`
}

// Taking over

// GitIssueChoice says which issues from before are taken over. New ones follow anyway.
type GitIssueChoice struct {
	State  string   `json:"state" enum:"none,open,all" doc:"none takes only the issues that are opened from now on"`
	Labels []string `json:"labels,omitempty" doc:"Only issues with one of these labels of GitHub"`
	Since  *int64   `json:"since,omitempty" doc:"Only issues opened from this time on"`
	// MakeLabels are named and not simply all, because the workspace shares its labels.
	MakeLabels []string `json:"make_labels,omitempty" doc:"Labels of GitHub that are created in the workspace. Others that it lacks are left out"`
}

// GitIssuePreview is what taking over the issues would do. Nothing is saved for it.
type GitIssuePreview struct {
	Issues   int `json:"issues" doc:"How many the choice has, without those that are known"`
	Open     int `json:"open"`
	Closed   int `json:"closed"`
	Known    int `json:"known" doc:"Taken over, declined or deleted here before. They do not come again"`
	Comments int `json:"comments"`
	// Outside counts issues, and those of the ones who could not be asked for.
	Outside    int                 `json:"outside" doc:"Of the issues, those by people who may not write to the repository. They wait for a look. 0 in a private repository"`
	Labels     []GitLabelPreview   `json:"labels" doc:"Of the chosen issues, the most frequent first"`
	People     []GitPersonPreview  `json:"people" doc:"Who is assigned to the chosen issues at GitHub"`
	Milestones []GitMilestoneMatch `json:"milestones"`
	// WiderReaders warns before issues of a private repository are shown to more people.
	WiderReaders bool `json:"wider_readers" doc:"The repository is private, and everybody who can read the project will see its issues, in a public one without a sign-in"`
}

type GitLabelPreview struct {
	Name    string  `json:"name"`
	Color   string  `json:"color"`
	Issues  int     `json:"issues"`
	LabelID *string `json:"label_id" doc:"The label of the workspace with the same name"`
}

type GitPersonPreview struct {
	Login  string  `json:"login"`
	Issues int     `json:"issues"`
	UserID *string `json:"user_id" doc:"The member who signs in with this GitHub account"`
}

type GitMilestoneMatch struct {
	Title     string  `json:"title"`
	Issues    int     `json:"issues"`
	ReleaseID *string `json:"release_id" doc:"The release of the project with this name or version. Without one the milestone is left out"`
}

// issueClient reads the repository of a connection for a person who waits.
func (s *Service) issueClient(ctx context.Context, pr ProjectRepo) (client *github.Client, accountID string, err error) {
	var account *string
	if err := s.DB.Q().Get(ctx, &account, `SELECT account_id FROM git_repos WHERE id = ?`, pr.RepoID); err != nil {
		return nil, "", orNotFound(err)
	}
	if account == nil {
		return nil, "", errGitAccount
	}
	client, err = s.gitClient(ctx, *account)
	return client, *account, gitProblem(err)
}

// askedIssues is asked for a call about issues, which a repository can have switched off.
func (s *Service) askedIssues(ctx context.Context, accountID string, err error) error {
	if github.KindOf(err) == github.Gone {
		return errGitIssuesOff
	}
	return s.asked(ctx, accountID, err)
}

// maxAskedPeople is for how many people a preview asks whether they may write.
const maxAskedPeople = 100

// PreviewGitIssues asks GitHub what a choice of issues has.
func (s *Service) PreviewGitIssues(ctx context.Context, a Actor, id string, in GitIssueChoice) (GitIssuePreview, error) {
	out := GitIssuePreview{Labels: []GitLabelPreview{}, People: []GitPersonPreview{}, Milestones: []GitMilestoneMatch{}}
	q := s.DB.Q()
	pr, workspaceID, err := s.managedRepo(ctx, q, a, id, true)
	if err != nil {
		return out, err
	}
	if err := in.check(); err != nil {
		return out, err
	}
	client, account, err := s.issueClient(ctx, pr)
	if err != nil {
		return out, err
	}
	var known []int64
	if err := q.Select(ctx, &known, `SELECT external_id FROM git_issues WHERE project_repo_id = ? AND place <> 'coming'`, id); err != nil {
		return out, err
	}
	here := map[int64]bool{}
	for _, id := range known {
		here[id] = true
	}
	labels, milestones, people, authors := map[string]int{}, map[string]int{}, map[github.User]int{}, map[github.User]int{}
	if _, err := client.Issues(ctx, pr.Name, func(i github.Issue) {
		if !in.has(i) {
			return
		}
		if here[i.ID] {
			out.Known++
			return
		}
		out.Issues++
		out.Comments += i.Comments
		if i.State == github.Open {
			out.Open++
		} else {
			out.Closed++
		}
		authors[i.Author]++
		for _, name := range i.Labels {
			labels[name]++
		}
		for _, who := range i.Assignees {
			people[who]++
		}
		if i.Milestone != "" {
			milestones[i.Milestone]++
		}
	}); err != nil {
		return out, s.askedIssues(ctx, account, err)
	}
	if pr.Private {
		readers, err := s.audience(ctx, q, workspaceID, pr.ProjectID)
		if err != nil {
			return out, err
		}
		var public bool
		if err := q.Get(ctx, &public, `SELECT visibility = 'public' FROM projects WHERE id = ?`, pr.ProjectID); err != nil {
			return out, err
		}
		// A public project shows its issues without a sign-in.
		out.WiderReaders = len(readers) > 1 || public
	} else if out.Outside, err = s.countOutside(ctx, client, pr, authors); err != nil {
		return out, s.asked(ctx, account, err)
	}

	if len(labels) > 0 {
		all, err := client.Labels(ctx, pr.Name)
		if err != nil {
			return out, s.asked(ctx, account, err)
		}
		own, err := labelIDs(ctx, q, workspaceID)
		if err != nil {
			return out, err
		}
		for _, name := range byNumber(labels) {
			l := GitLabelPreview{Name: name, Color: "gray", Issues: labels[name], LabelID: optional(own[strings.ToLower(name)])}
			if i := slices.IndexFunc(all, func(l github.Label) bool { return l.Name == name }); i >= 0 {
				l.Color = labelColor(all[i].Color)
			}
			out.Labels = append(out.Labels, l)
		}
	}
	var numbers []int64
	for who := range people {
		numbers = append(numbers, who.ID)
	}
	members, err := s.recognized(ctx, q, Project{ID: pr.ProjectID, WorkspaceID: workspaceID}, numbers)
	if err != nil {
		return out, err
	}
	for who, n := range people {
		out.People = append(out.People, GitPersonPreview{Login: who.Login, Issues: n, UserID: optional(members[who.ID])})
	}
	slices.SortFunc(out.People, func(a, b GitPersonPreview) int {
		return cmp.Or(cmp.Compare(b.Issues, a.Issues), strings.Compare(a.Login, b.Login))
	})
	own, err := releaseNames(ctx, q, pr.ProjectID)
	if err != nil {
		return out, err
	}
	for _, title := range byNumber(milestones) {
		out.Milestones = append(out.Milestones, GitMilestoneMatch{title, milestones[title], optional(matchRelease(title, title, false, own))})
	}
	return out, nil
}

// byNumber lists names, the most frequent first.
func byNumber(names map[string]int) []string {
	return slices.SortedFunc(maps.Keys(names), func(a, b string) int {
		return cmp.Or(cmp.Compare(names[b], names[a]), strings.Compare(a, b))
	})
}

// countOutside counts the issues of people who may not write. It asks for those with the
// most issues, and counts the ones that it could not ask for as well.
func (s *Service) countOutside(ctx context.Context, client *github.Client, pr ProjectRepo, authors map[github.User]int) (n int, err error) {
	may, err := s.knownWriters(ctx, pr.RepoID)
	if err != nil {
		return 0, err
	}
	asked := 0
	for _, who := range slices.SortedFunc(maps.Keys(authors), func(a, b github.User) int {
		return cmp.Or(cmp.Compare(authors[b], authors[a]), cmp.Compare(a.ID, b.ID))
	}) {
		writes, known := may[who.ID]
		if !known && who.ID != 0 && !who.Bot && asked < maxAskedPeople {
			asked++
			writes, err = client.MayWrite(ctx, pr.Name, who)
			if kind := github.KindOf(err); kind == github.NoAccess || kind == github.Refused {
				// GitHub says it of nobody.
				asked = maxAskedPeople
			} else if err != nil {
				return 0, err
			}
		}
		if !writes {
			n += authors[who]
		}
	}
	return n, nil
}

// writersTime is how long an answer about somebody's rights is believed.
const writersTime = time.Hour

// knownWriters is whom GitHub was asked about lately, by number, and what it said.
func (s *Service) knownWriters(ctx context.Context, repoID string) (map[int64]bool, error) {
	var rows []struct {
		ID     int64 `db:"external_id"`
		Writes bool  `db:"writes"`
	}
	err := s.DB.Q().Select(ctx, &rows, `SELECT external_id, writes FROM git_people WHERE repo_id = ? AND checked_at > ?`, repoID, s.clock().Add(-writersTime).UnixMilli())
	out := map[int64]bool{}
	for _, r := range rows {
		out[r.ID] = r.Writes
	}
	return out, err
}

// TakeGitIssues has the project follow the issues of a repository, and takes over the
// chosen ones from before in the rounds of the reader.
func (s *Service) TakeGitIssues(ctx context.Context, a Actor, id string, in GitIssueChoice) (out ProjectRepo, err error) {
	if a.outsideConfined() {
		return out, errOutsideScope
	}
	pr, _, err := s.managedRepo(ctx, s.DB.Q(), a, id, true)
	if err != nil {
		return out, err
	}
	if err := in.check(); err != nil {
		return out, err
	}
	client, account, err := s.issueClient(ctx, pr)
	if err != nil {
		return out, err
	}
	if _, _, _, err := client.ChangedIssues(ctx, pr.Name, s.clock(), ""); err != nil {
		return out, s.askedIssues(ctx, account, err)
	}
	var make []github.Label
	if len(in.MakeLabels) > 0 {
		if make, err = client.Labels(ctx, pr.Name); err != nil {
			return out, s.asked(ctx, account, err)
		}
		make = slices.DeleteFunc(make, func(l github.Label) bool { return !hasName(in.MakeLabels, l.Name) })
	}
	err = s.DB.Tx(ctx, func(q *store.Q) error {
		_, workspaceID, err := s.managedRepo(ctx, q, a, id, true)
		if err != nil {
			return err
		}
		if err := lockWork(ctx, q, workspaceID, pr.ProjectID); err != nil {
			return err
		}
		now, workspaceID, err := s.managedRepo(ctx, q, a, id, true)
		if err != nil {
			return err
		}
		if oneOf(now.IssuesPast, "waiting", "running") {
			return errGitIssuesRunning
		}
		if len(make) > 0 {
			if _, err := s.workspaceRole(ctx, q, a, workspaceID, canWrite); err != nil {
				return err
			}
			for _, l := range make {
				if _, err := s.labelNamed(ctx, q, workspaceID, l.Name, labelColor(l.Color)); err != nil {
					return err
				}
			}
		}
		if err := s.followIssues(ctx, q, &now, in); err != nil {
			return err
		}
		if out, err = s.projectRepo(ctx, q, id); err != nil {
			return err
		}
		return s.gitChanged(ctx, q, workspaceID, now.ProjectID)
	})
	return out, err
}

// followIssues has a project follow the issues of a repository from now on, and has the
// reader take over those that were chosen. The project is locked.
func (s *Service) followIssues(ctx context.Context, q *store.Q, pr *ProjectRepo, in GitIssueChoice) error {
	if !pr.FollowsIssues {
		var other int
		if err := q.Get(ctx, &other, `SELECT COUNT(*) FROM project_repos WHERE repo_id = ? AND enabled AND follows_issues AND id <> ?`, pr.RepoID, pr.ID); err != nil {
			return err
		}
		if other > 0 {
			return errGitIssuesTaken
		}
		// Issues that came with an earlier connection of the same repository are known.
		// What was said there meanwhile is in no list of changes, so all comments are read again.
		if err := q.Exec(ctx, `UPDATE git_issues SET project_repo_id = ?, comments_read_at = NULL WHERE project_repo_id IN (SELECT old.id FROM project_repos old JOIN git_repos theirs ON theirs.id = old.repo_id
				JOIN git_repos ours ON ours.external_id = theirs.external_id WHERE ours.id = ? AND old.project_id = ? AND old.id <> ?)
			AND external_id NOT IN (SELECT external_id FROM git_issues WHERE project_repo_id = ?)`, pr.ID, pr.RepoID, pr.ProjectID, pr.ID, pr.ID); err != nil {
			return err
		}
		// GitHub counts in seconds.
		pr.FollowsIssues, pr.IssuesFrom = true, new(s.clock().Truncate(time.Second).UnixMilli())
	}
	// What is left of a choice that was broken off is not wanted any more.
	if err := q.Exec(ctx, `DELETE FROM git_issues WHERE project_repo_id = ? AND place = 'coming' AND NOT outside`, pr.ID); err != nil {
		return err
	}
	past := pr.IssuesPast
	if in.State != "none" {
		past = "waiting"
	}
	in.MakeLabels = nil
	if err := q.Exec(ctx, `UPDATE project_repos SET follows_issues = TRUE, issues_from = ?, issues_until = COALESCE(issues_until, ?), comments_until = COALESCE(comments_until, ?),
			issues_choice = CASE WHEN ? THEN ? ELSE issues_choice END, issues_done = CASE WHEN ? THEN 0 ELSE issues_done END, issues_total = CASE WHEN ? THEN 0 ELSE issues_total END,
			issues_past = ? WHERE id = ?`,
		pr.IssuesFrom, pr.IssuesFrom, pr.IssuesFrom, past == "waiting", toJSON(in), past == "waiting", past == "waiting", past, pr.ID); err != nil {
		return orConflict(err, errGitIssuesTaken.Error())
	}
	return s.askGitRepo(ctx, q, pr.RepoID, true)
}

// endIssues is what an UPDATE of project_repos sets when a project follows no issues any
// more. What came stays, and so do the rows, so that following again goes on with them.
const endIssues = `follows_issues = FALSE, issues_past = CASE WHEN issues_past = 'done' THEN 'done' ELSE 'off' END`

func stopIssues(ctx context.Context, q *store.Q, link string) error {
	if err := q.Exec(ctx, `DELETE FROM git_issues WHERE project_repo_id = ? AND place = 'coming'`, link); err != nil {
		return err
	}
	return q.Exec(ctx, `UPDATE project_repos SET `+endIssues+` WHERE id = ?`, link)
}

// The issue here

// IssueGitHub is the issue at GitHub that an issue came from.
type IssueGitHub struct {
	Repo        string  `db:"repo" json:"repo" doc:"With its owner, such as nova-works/rocket"`
	Number      int64   `db:"number" json:"number"`
	URL         string  `db:"url" json:"url"`
	Author      string  `db:"author" json:"author" doc:"The name at GitHub. Empty when the account was deleted"`
	Follows     bool    `db:"follows" json:"follows" doc:"false after somebody ended it, the repository was disconnected or the issue moved to another project"`
	State       string  `db:"state" json:"state" enum:"open,closed" doc:"At GitHub. The status here can be another one"`
	StateReason string  `db:"state_reason" json:"state_reason" doc:"completed, not_planned or duplicate for a closed one, reopened for an open one, or empty"`
	ClosedAt    *int64  `db:"closed_at" json:"closed_at"`
	TitleFrom   string  `db:"title_from" json:"title_from" enum:"github,own" doc:"own once somebody changed the title here. It stays then"`
	TextFrom    string  `db:"text_from" json:"text_from" enum:"github,own"`
	Differs     bool    `db:"differs" json:"differs" doc:"GitHub has a later title or text, which was not taken because of a change here. false for who may not change the issue and for API keys"`
	Refused     *string `db:"refused" json:"refused" doc:"Why the issue was not finished here when it was closed at GitHub. It can be settled since"`
	Gone        *string `db:"gone" json:"gone" enum:"deleted,moved,hidden" doc:"What became of the issue at GitHub. hidden is deleted, moved or no longer shown to Kura"`
	GoneAt      *int64  `db:"gone_at" json:"gone_at"`
	Waiting     int     `db:"waiting" json:"waiting" doc:"Comments and a later text by people without write rights that wait for a look. 0 for who may not decide about them"`
}

// issueGitHub returns nil for an issue that is not from GitHub. decides is for a person
// who may change the issue: nobody else learns that something waits.
func issueGitHub(ctx context.Context, q *store.Q, issueID string, decides bool) (*IssueGitHub, error) {
	var out []IssueGitHub
	if err := q.Select(ctx, &out, `SELECT gr.name AS repo, gi.number, gi.url, gi.author, gi.state, gi.state_reason, gi.closed_at, gi.title_from, gi.text_from, gi.refused, gi.gone, gi.gone_at,
		gi.follows AND pr.enabled AND pr.follows_issues AND pr.project_id = i.project_id AS follows,
		`+atHome+` AND gi.revision > COALESCE(gi.accepted_revision, gi.revision) AND NOT gi.outside AS differs,
		CASE WHEN `+atHome+` THEN (SELECT COUNT(*) FROM git_comments gc WHERE gc.git_issue_id = gi.id AND gc.waiting_body IS NOT NULL AND gc.place <> 'declined')
			+ CASE WHEN gi.revision > COALESCE(gi.accepted_revision, gi.revision) AND gi.outside THEN 1 ELSE 0 END ELSE 0 END AS waiting
		FROM git_issues gi JOIN issues i ON i.id = gi.issue_id JOIN project_repos pr ON pr.id = gi.project_repo_id JOIN git_repos gr ON gr.id = pr.repo_id WHERE gi.issue_id = ?`, issueID); err != nil || len(out) == 0 {
		return nil, err
	}
	if !decides {
		out[0].Differs, out[0].Waiting = false, 0
	}
	return &out[0], nil
}

// atHome is a condition on an issue i that came by a connection pr: it is in the project
// that has the repository. In another one, or once the connection ended, nothing that is
// only at GitHub is shown or decided about. Others read there, and may not know the
// repository.
const atHome = `(pr.enabled AND pr.project_id = i.project_id)`

// away tells whether an issue does not follow now, because somebody cut it off or it is
// in another project. Then nothing of what is new at GitHub is even stored. The project
// of the connection is locked, so the issue cannot come or go meanwhile.
func (gi *gitIssue) away(ctx context.Context, q *store.Q, h gitHome) (away bool, err error) {
	if gi.Place != "taken" || gi.IssueID == nil {
		return false, nil
	}
	if !gi.Follows {
		return true, nil
	}
	return away, q.Get(ctx, &away, `SELECT NOT EXISTS (SELECT 1 FROM issues WHERE id = ? AND project_id = ?)`, *gi.IssueID, h.ID)
}

// gitIssueToChange loads a row of git_issues to change it, or to do something here that
// depends on it. The project of the connection is locked before. Members change the title or
// text and end that an issue follows with the lock of the issue alone, and a message from
// GitHub needs only the row. So both are locked here, in this order, and the row is read then.
func gitIssueToChange(ctx context.Context, q *store.Q, where string, args ...any) (gi gitIssue, err error) {
	if err := q.Get(ctx, &gi, `SELECT id, issue_id FROM git_issues WHERE `+where, args...); err != nil {
		return gi, err
	}
	if gi.IssueID != nil {
		if err := q.Lock(ctx, "issues", *gi.IssueID); err != nil {
			return gi, err
		}
	}
	if err := q.Lock(ctx, "git_issues", gi.ID); err != nil {
		return gi, err
	}
	id := gi.ID
	gi = gitIssue{}
	return gi, q.Get(ctx, &gi, `SELECT * FROM git_issues WHERE id = ?`, id)
}

// fromOutside tells whether an issue, or the one that it was copied from, has a text by
// somebody who may not write to its repository. People let it in, but an agent does not
// choose it as work by itself.
func fromOutside(ctx context.Context, q *store.Q, issueID string) (outside bool, err error) {
	return outside, q.Get(ctx, &outside, `SELECT EXISTS (SELECT 1 FROM issues i WHERE i.id = ? AND NOT (`+notOutside+`))`, issueID)
}

// mayBegin keeps an agent from starting work on an issue with words of a stranger, unless a
// person gave it to an agent. before is the issue as it was, and category the one it enters.
func mayBegin(ctx context.Context, q *store.Q, a Actor, before Issue, category string) error {
	if a.Kind != "agent" || category != inProgress {
		return nil
	}
	if outside, err := fromOutside(ctx, q, before.ID); err != nil || !outside {
		return err
	}
	if was, err := statusCategory(ctx, q, before.StatusID); err != nil || was == inProgress {
		return err
	}
	given, err := isAgent(ctx, q, before.AssigneeID)
	if err == nil && (!given || deref(before.AgentState) == agentNeedsApproval) {
		err = errOutside
	}
	return err
}

// notOutside is the same as a condition on the issue i.
const notOutside = `NOT i.outside AND NOT EXISTS (SELECT 1 FROM git_issues gi WHERE gi.issue_id = i.id AND gi.outside)`

// lookAtGitHub has the next round bring an issue in line again that did not follow for a
// while, because it was in the trash or in another project.
func lookAtGitHub(ctx context.Context, q *store.Q, issueID string) error {
	return q.Exec(ctx, `UPDATE git_issues SET look = TRUE WHERE issue_id = ? AND follows`, issueID)
}

// ownText keeps the title and text that somebody changed here from being replaced by
// those of GitHub.
func ownText(ctx context.Context, q *store.Q, before, is Issue) error {
	return q.Exec(ctx, `UPDATE git_issues SET title_from = CASE WHEN ? THEN 'own' ELSE title_from END, text_from = CASE WHEN ? THEN 'own' ELSE text_from END WHERE issue_id = ?`,
		is.Title != before.Title, is.Description != before.Description, is.ID)
}

// gitHome is the project that has the issues of a repository.
type gitHome struct {
	Project
	// Link is the connection, and Repo the name of the repository.
	Link    string `db:"link"`
	Repo    string `db:"repo"`
	RepoID  string `db:"repo_id"`
	Follows bool   `db:"follows"`
	Enabled bool   `db:"enabled"`
	From    int64  `db:"issues_from"`
	// Zone is that of the person who connected the two, for the dates that Kura sets.
	Zone string `db:"zone"`
}

// gitHome locks the project of a connection and loads what is needed to take issues.
func (s *Service) gitHome(ctx context.Context, q *store.Q, link string) (h gitHome, err error) {
	var at struct {
		Project   string `db:"project_id"`
		Workspace string `db:"workspace_id"`
	}
	if err := q.Get(ctx, &at, `SELECT p.id AS project_id, p.workspace_id FROM project_repos pr JOIN projects p ON p.id = pr.project_id WHERE pr.id = ?`, link); err != nil {
		return h, orMissing(err)
	}
	if err := lockWork(ctx, q, at.Workspace, at.Project); err != nil {
		return h, err
	}
	err = q.Get(ctx, &h, `SELECT p.*, pr.id AS link, gr.name AS repo, gr.id AS repo_id, pr.enabled, pr.enabled AND pr.follows_issues AND p.archived_at IS NULL AS follows,
		COALESCE(pr.issues_from, 0) AS issues_from, COALESCE(o.time_zone, u.time_zone, 'UTC') AS zone
		FROM project_repos pr JOIN projects p ON p.id = pr.project_id JOIN git_repos gr ON gr.id = pr.repo_id
		LEFT JOIN users u ON u.id = pr.created_by LEFT JOIN users o ON o.id = u.owner_id WHERE pr.id = ?`, link)
	return h, orMissing(err)
}

// actor is Kura, who does what GitHub says. quiet is for many changes at once.
func (h gitHome) actor(quiet bool) Actor {
	a := systemActor
	a.Zone, a.Quiet = h.Zone, quiet
	return a
}

// textHere is a text of GitHub as it stands here.
func (s *Service) textHere(ctx context.Context, q *store.Q, h gitHome, text string) (string, error) {
	keys := map[int64]string{}
	numbers := namedNumbers(text, h.Repo)
	for part := range slices.Chunk(numbers, 500) {
		var rows []struct {
			At     int64 `db:"at"`
			Number int64 `db:"number"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT gi.number AS at, i.number FROM git_issues gi JOIN issues i ON i.id = gi.issue_id
			WHERE gi.project_repo_id = ? AND i.project_id = ? AND i.deleted_at IS NULL AND gi.number IN (?)`, h.Link, h.ID, part); err != nil {
			return "", err
		}
		for _, r := range rows {
			keys[r.At] = issueKey(h.Key, r.Number)
		}
	}
	return textHere(text, h.Repo, keys), nil
}

// recognized returns the members who sign in with these accounts of GitHub and can see
// the project. Only the number counts, because a name can go to somebody else.
func (s *Service) recognized(ctx context.Context, q *store.Q, p Project, numbers []int64) (map[int64]string, error) {
	out := map[int64]string{}
	var subjects []string
	for _, n := range numbers {
		if n != 0 {
			subjects = append(subjects, strconv.FormatInt(n, 10))
		}
	}
	if len(subjects) == 0 {
		return out, nil
	}
	people, err := s.audience(ctx, q, p.WorkspaceID, p.ID)
	if err != nil {
		return nil, err
	}
	for part := range slices.Chunk(subjects, 500) {
		var rows []struct {
			UserID  string `db:"user_id"`
			Subject string `db:"subject"`
		}
		if err := q.SelectIn(ctx, &rows, `SELECT i.user_id, i.subject FROM identities i JOIN users u ON u.id = i.user_id
			WHERE i.provider = 'github' AND u.kind = 'human' AND u.disabled_at IS NULL AND i.subject IN (?)`, part); err != nil {
			return nil, err
		}
		for _, r := range rows {
			if n, err := strconv.ParseInt(r.Subject, 10, 64); err == nil && people[r.UserID] {
				out[n] = r.UserID
			}
		}
	}
	return out, nil
}

// credit returns the member behind an account, or else the name that is shown.
func (s *Service) credit(ctx context.Context, q *store.Q, p Project, login string, number *int64) (userID, name *string, err error) {
	if number != nil {
		members, err := s.recognized(ctx, q, p, []int64{*number})
		if err != nil {
			return nil, nil, err
		}
		if id := members[*number]; id != "" {
			return &id, nil, nil
		}
	}
	// So GitHub calls an account that was deleted.
	return nil, new(firstNonEmpty(login, "ghost")), nil
}

// labelIDs returns the labels of a workspace by their name in lower case.
func labelIDs(ctx context.Context, q *store.Q, workspaceID string) (map[string]string, error) {
	var all []Label
	err := q.Select(ctx, &all, `SELECT * FROM labels WHERE workspace_id = ? ORDER BY id`, workspaceID)
	out := map[string]string{}
	for _, l := range all {
		if name := strings.ToLower(l.Name); out[name] == "" {
			out[name] = l.ID
		}
	}
	return out, err
}

// labelsNamed leaves out the names that the workspace does not have.
func labelsNamed(own map[string]string, names []string) []string {
	out := []string{}
	for _, name := range names {
		if id := own[strings.ToLower(name)]; id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// labelNamed returns the label with a name, and makes it when there is none.
func (s *Service) labelNamed(ctx context.Context, q *store.Q, workspaceID, name, color string) (string, error) {
	name = strings.TrimSpace(gitLine(name, 80))
	if name == "" {
		return "", nil
	}
	own, err := labelIDs(ctx, q, workspaceID)
	if err != nil || own[strings.ToLower(name)] != "" {
		return own[strings.ToLower(name)], err
	}
	if err := q.Exec(ctx, `INSERT INTO labels (id, workspace_id, name, color) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, store.NewID(), workspaceID, name, color); err != nil {
		return "", err
	}
	if err := s.announce(ctx, q, systemActor, Event{WorkspaceID: workspaceID, Kind: "label.updated"}); err != nil {
		return "", err
	}
	if own, err = labelIDs(ctx, q, workspaceID); err != nil {
		return "", err
	}
	return own[strings.ToLower(name)], nil
}

func releaseNames(ctx context.Context, q *store.Q, projectID string) (out []releaseName, err error) {
	return out, q.Select(ctx, &out, `SELECT id, name FROM releases WHERE project_id = ? ORDER BY id`, projectID)
}

// notPlanned is the label of an issue that was closed without being done.
const notPlanned = "Not planned"

// taking is how an issue at GitHub becomes one here.
type taking struct {
	// TypeID is the one that a person chose.
	TypeID string
	// Past is for the take-over: nobody is told, and the times of GitHub are kept.
	Past bool
}

// takeIssue makes an issue here out of one at GitHub, for the reader and for a person who
// lets one in. It fills in what gi has to remember, which the caller saves. The project
// is locked.
//
// One that is incomplete goes to the backlog, or where there is none stays marked, as with
// an import. One that was closed is finished here only when it is from the past. For any
// other carryState does that by the rules.
func (s *Service) takeIssue(ctx context.Context, q *store.Q, a Actor, h gitHome, gi *gitIssue, how taking) (is Issue, err error) {
	is = Issue{ID: store.NewID(), Title: gi.Title, Priority: "none"}
	if is.Description, err = s.textHere(ctx, q, h, gi.Body); err != nil {
		return is, err
	}
	reporter, imported, err := s.credit(ctx, q, h.Project, gi.Author, gi.AuthorExternalID)
	if err != nil {
		return is, err
	}
	is.ReporterID, is.Imported = reporter, imported
	assigned := fromJSON[[]int64](gi.AssigneesRaw)
	members, err := s.recognized(ctx, q, h.Project, assigned)
	if err != nil {
		return is, err
	}
	for _, n := range assigned {
		if id := members[n]; id != "" {
			is.AssigneeID = &id
			break
		}
	}
	if is.TypeID, err = typeFor(ctx, q, h.ID, how.TypeID, gi.TypeName); err != nil {
		return is, err
	}
	if is.StatusID, err = openStatus(ctx, q, h.ID); err != nil {
		return is, err
	}
	closed := how.Past && gi.State == github.Closed
	if closed {
		if err := q.Get(ctx, &is.StatusID, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank, id LIMIT 1`, h.ID); err != nil {
			return is, err
		}
		is.ResolvedAt = new(firstTime(gi.ClosedAt, gi.ChangedAt))
	}
	if err := insertIssue(ctx, q, Actor{}, h.Project, &is); err != nil {
		return is, err
	}
	// What a project asks for since a day does not hold for one that is older.
	is.CreatedAt = gi.CreatedAt
	if how.Past {
		is.UpdatedAt = gi.ChangedAt
	}
	if err := q.Exec(ctx, `UPDATE issues SET imported_name = ?, created_at = ?, updated_at = ? WHERE id = ?`, is.Imported, is.CreatedAt, is.UpdatedAt, is.ID); err != nil {
		return is, err
	}
	own, err := labelIDs(ctx, q, h.WorkspaceID)
	if err != nil {
		return is, err
	}
	labels := labelsNamed(own, fromJSON[[]string](gi.LabelsRaw))
	if closed && gi.StateReason == github.NotPlanned {
		id, err := s.labelNamed(ctx, q, h.WorkspaceID, notPlanned, "gray")
		if err != nil {
			return is, err
		}
		if !slices.Contains(labels, id) {
			labels = append(labels, id)
		}
	}
	for _, id := range labels {
		if err := q.Insert(ctx, "issue_labels", "issue_id, label_id", is.ID, id); err != nil {
			return is, err
		}
	}
	fields, err := projectFields(ctx, q, h.ID)
	if err != nil {
		return is, err
	}
	for _, f := range fields {
		if f.DefaultRaw == nil {
			continue
		}
		if err := q.Insert(ctx, "custom_field_values", "issue_id, field_id, value", is.ID, f.ID, toJSON(f.DefaultValue)); err != nil {
			return is, err
		}
	}
	if gi.Milestone != "" {
		releases, err := releaseNames(ctx, q, h.ID)
		if err != nil {
			return is, err
		}
		if id := matchRelease(gi.Milestone, gi.Milestone, false, releases); id != "" {
			if err := q.Insert(ctx, "issue_releases", "issue_id, release_id, kind", is.ID, id, "fixes"); err != nil {
				return is, err
			}
		}
	}
	gaps, err := issueGaps(ctx, q, &is)
	if err != nil {
		return is, err
	}
	if len(gaps) > 0 && !closed {
		backlog, err := firstBacklog(ctx, q, h.ID)
		if err != nil {
			return is, err
		}
		if backlog != "" {
			if gaps, err = sendBack(ctx, q, &is, backlog); err != nil {
				return is, err
			}
		}
	}
	if len(gaps) > 0 {
		if err := q.Exec(ctx, `UPDATE issues SET status_id = ?, standard_missing = ? WHERE id = ?`, is.StatusID, gaps, is.ID); err != nil {
			return is, err
		}
	}
	if err := indexIssue(ctx, q, h.Project, is); err != nil {
		return is, err
	}
	for _, userID := range []*string{is.ReporterID, is.AssigneeID} {
		if userID != nil {
			if err := s.watch(ctx, q, *userID, &is.ID, nil); err != nil {
				return is, err
			}
		}
	}

	gi.Place, gi.IssueID, gi.AcceptedRevision = "taken", &is.ID, new(gi.Revision)
	gi.TitleFrom, gi.TextFrom, gi.StateUsed, gi.Refused = "github", "github", new(github.Open), nil
	created := issueEvent(h.Project, is.ID, "issue.created")
	if how.Past {
		if closed {
			gi.StateUsed = new(github.Closed)
		}
		_, err := insertEvent(ctx, q, a, created)
		return is, err
	}
	events := []Event{created}
	if is.AssigneeID != nil {
		events = append(events, issueEvent(h.Project, is.ID, "issue.updated").changed("assignee_id", nil, is.AssigneeID))
	}
	return is, s.record(ctx, q, a, events...)
}

func firstTime(at *int64, other int64) int64 {
	if at != nil {
		return *at
	}
	return other
}

// typeFor is the type that a person chose, or the one with the name of GitHub's, or else
// the first standard one. A subtask needs a parent, which comes later if at all.
func typeFor(ctx context.Context, q *store.Q, projectID, chosen, name string) (string, error) {
	var all []IssueType
	if err := q.Select(ctx, &all, `SELECT * FROM issue_types WHERE project_id = ? AND level <> 'subtask' ORDER BY rank, id`, projectID); err != nil {
		return "", err
	}
	it, ok := firstOf(all,
		func(it IssueType) bool { return chosen != "" && it.ID == chosen },
		func(it IssueType) bool { return chosen == "" && name != "" && strings.EqualFold(it.Name, name) },
		func(it IssueType) bool { return chosen == "" && it.Level == "standard" })
	if !ok {
		return "", invalid("The issue type is not in this project, or needs a parent")
	}
	return it.ID, nil
}

// takeComment does the same for a comment of an issue that is here, or changes the text
// of one that was taken before. The caller saves gc.
func (s *Service) takeComment(ctx context.Context, q *store.Q, a Actor, h gitHome, issueID string, gc *gitComment, text string, past bool) error {
	text, err := s.textHere(ctx, q, h, text)
	if err != nil {
		return err
	}
	c := container{WorkspaceID: h.WorkspaceID, ProjectID: h.ID, IssueID: &issueID}
	author, imported, err := s.credit(ctx, q, h.Project, gc.Author, gc.AuthorExternalID)
	if err != nil {
		return err
	}
	if author != nil && a.UserID == "" {
		// Nobody is told of what they wrote themselves.
		a.UserID, a.Kind = *author, "human"
	}
	before := ""
	event := c.event("comment.created")
	cm := Comment{ID: store.NewID(), IssueID: &issueID, AuthorID: author, Imported: imported, Body: text, CreatedAt: gc.CreatedAt}
	if gc.CommentID == nil {
		if err := q.Insert(ctx, "comments", "id, issue_id, author_id, imported_name, body, created_at", cm.ID, cm.IssueID, cm.AuthorID, cm.Imported, cm.Body, cm.CreatedAt); err != nil {
			return err
		}
		if author != nil && !past {
			if err := s.watch(ctx, q, *author, &issueID, nil); err != nil {
				return err
			}
		}
		event = event.changed("", nil, &cm.ID)
	} else {
		if err := q.Get(ctx, &cm, `SELECT * FROM comments WHERE id = ?`, *gc.CommentID); err != nil {
			return err
		}
		before = cm.Body
		if before != "" {
			cm.Body = text
		}
		event = c.event("comment.updated").changed("body", nil, nil)
	}
	event.Ref = cm.ID
	gc.Place, gc.CommentID, gc.WaitingBody = "taken", &cm.ID, nil
	if cm.Body == before {
		return nil
	}
	if before != "" {
		if err := q.Exec(ctx, `UPDATE comments SET body = ?, edited_at = ? WHERE id = ?`, cm.Body, gc.ChangedAt, cm.ID); err != nil {
			return err
		}
	}
	if err := s.commentSaved(ctx, q, a, c, cm, before); err != nil || past {
		return err
	}
	return s.record(ctx, q, a, event)
}

// Saving

func (gi *gitIssue) insert(ctx context.Context, q *store.Q) error {
	return q.Insert(ctx, "git_issues", `id, project_repo_id, external_id, number, url, place, issue_id, duplicate_of, follows, title, body, revision, accepted_revision, title_from, text_from,
		author, author_external_id, bot, outside, labels, milestone, type_name, assignees, parent_number, parent_used, state, state_reason, closed_at, state_used, refused, gone, gone_at, look,
		comments_read_at, comments_more, decided_by, decided_at, changed_at, created_at`,
		gi.ID, gi.ProjectRepoID, gi.ExternalID, gi.Number, gi.URL, gi.Place, gi.IssueID, gi.DuplicateOf, gi.Follows, gi.Title, gi.Body, gi.Revision, gi.AcceptedRevision, gi.TitleFrom, gi.TextFrom,
		gi.Author, gi.AuthorExternalID, gi.Bot, gi.Outside, gi.LabelsRaw, gi.Milestone, gi.TypeName, gi.AssigneesRaw, gi.ParentNumber, gi.ParentUsed, gi.State, gi.StateReason, gi.ClosedAt, gi.StateUsed,
		gi.Refused, gi.Gone, gi.GoneAt, gi.Look, gi.CommentsReadAt, gi.CommentsMore, gi.DecidedBy, gi.DecidedAt, gi.ChangedAt, gi.CreatedAt)
}

func (gi *gitIssue) save(ctx context.Context, q *store.Q) error {
	return q.Exec(ctx, `UPDATE git_issues SET url = ?, place = ?, issue_id = ?, duplicate_of = ?, follows = ?, title = ?, body = ?, revision = ?, accepted_revision = ?, title_from = ?, text_from = ?,
		author = ?, bot = ?, outside = ?, labels = ?, milestone = ?, type_name = ?, assignees = ?, parent_number = ?, parent_used = ?, state = ?, state_reason = ?, closed_at = ?, state_used = ?, refused = ?,
		gone = ?, gone_at = ?, look = ?, comments_read_at = ?, comments_more = ?, decided_by = ?, decided_at = ?, changed_at = ? WHERE id = ?`,
		gi.URL, gi.Place, gi.IssueID, gi.DuplicateOf, gi.Follows, gi.Title, gi.Body, gi.Revision, gi.AcceptedRevision, gi.TitleFrom, gi.TextFrom,
		gi.Author, gi.Bot, gi.Outside, gi.LabelsRaw, gi.Milestone, gi.TypeName, gi.AssigneesRaw, gi.ParentNumber, gi.ParentUsed, gi.State, gi.StateReason, gi.ClosedAt, gi.StateUsed, gi.Refused,
		gi.Gone, gi.GoneAt, gi.Look, gi.CommentsReadAt, gi.CommentsMore, gi.DecidedBy, gi.DecidedAt, gi.ChangedAt, gi.ID)
}

func (gc *gitComment) insert(ctx context.Context, q *store.Q) error {
	return q.Insert(ctx, "git_comments", "id, git_issue_id, external_id, url, place, comment_id, waiting_body, digest, revision, author, author_external_id, bot, outside, decided_by, decided_at, changed_at, created_at",
		gc.ID, gc.GitIssueID, gc.ExternalID, gc.URL, gc.Place, gc.CommentID, gc.WaitingBody, gc.Digest, gc.Revision, gc.Author, gc.AuthorExternalID, gc.Bot, gc.Outside, gc.DecidedBy, gc.DecidedAt, gc.ChangedAt, gc.CreatedAt)
}

func (gc *gitComment) save(ctx context.Context, q *store.Q) error {
	return q.Exec(ctx, `UPDATE git_comments SET place = ?, comment_id = ?, waiting_body = ?, digest = ?, revision = ?, outside = ?, decided_by = ?, decided_at = ?, changed_at = ? WHERE id = ?`,
		gc.Place, gc.CommentID, gc.WaitingBody, gc.Digest, gc.Revision, gc.Outside, gc.DecidedBy, gc.DecidedAt, gc.ChangedAt, gc.ID)
}
