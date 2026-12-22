package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

// Issues of a repository. A project takes them over once and follows them from then on.
// People work on them here, and nothing is written back.
//
// What somebody without write rights wrote on a public repository waits in git_issues and
// git_comments until a person lets it in, see gitbox.go. Only then is there a row in
// issues or comments, so nothing else has to know about texts that wait.

// errNotReady is for what has its place in the API but is not built yet.
var errNotReady = fail(501, "not_ready", "This is not ready yet")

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
	ParentNumber     *int64  `db:"parent_number"`
	State            string  `db:"state"`
	StateReason      string  `db:"state_reason"`
	ClosedAt         *int64  `db:"closed_at"`
	StateUsed        *string `db:"state_used"`
	Refused          *string `db:"refused"`
	Gone             *string `db:"gone"`
	GoneAt           *int64  `db:"gone_at"`
	Look             bool    `db:"look"`
	CommentsReadAt   *int64  `db:"comments_read_at"`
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
	WiderReaders bool `json:"wider_readers" doc:"The repository is private, and everybody who can read the project will see its issues"`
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

// PreviewGitIssues asks GitHub what a choice of issues has.
func (s *Service) PreviewGitIssues(ctx context.Context, a Actor, id string, in GitIssueChoice) (GitIssuePreview, error) {
	if _, _, err := s.managedRepo(ctx, s.DB.Q(), a, id, true); err != nil {
		return GitIssuePreview{}, err
	}
	return GitIssuePreview{}, errNotReady
}

// TakeGitIssues has the project follow the issues of a repository, and takes over the
// chosen ones from before in the rounds of the reader.
func (s *Service) TakeGitIssues(ctx context.Context, a Actor, id string, in GitIssueChoice) (ProjectRepo, error) {
	if _, _, err := s.managedRepo(ctx, s.DB.Q(), a, id, true); err != nil {
		return ProjectRepo{}, err
	}
	return ProjectRepo{}, errNotReady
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
	StateReason string  `db:"state_reason" json:"state_reason" doc:"completed, not_planned or duplicate, or empty"`
	ClosedAt    *int64  `db:"closed_at" json:"closed_at"`
	TitleFrom   string  `db:"title_from" json:"title_from" enum:"github,own" doc:"own once somebody changed the title here. It stays then"`
	TextFrom    string  `db:"text_from" json:"text_from" enum:"github,own"`
	Differs     bool    `db:"differs" json:"differs" doc:"GitHub has a later title or text, which was not taken because of a change here. false for who may not change the issue and for API keys"`
	Refused     *string `db:"refused" json:"refused" doc:"Why the issue was not finished here when it was closed at GitHub"`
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
		gi.revision > gi.accepted_revision AND NOT gi.outside AS differs,
		(SELECT COUNT(*) FROM git_comments gc WHERE gc.git_issue_id = gi.id AND gc.waiting_body IS NOT NULL AND gc.place <> 'declined')
			+ CASE WHEN gi.revision > gi.accepted_revision AND gi.outside THEN 1 ELSE 0 END AS waiting
		FROM git_issues gi JOIN issues i ON i.id = gi.issue_id JOIN project_repos pr ON pr.id = gi.project_repo_id JOIN git_repos gr ON gr.id = pr.repo_id WHERE gi.issue_id = ?`, issueID); err != nil || len(out) == 0 {
		return nil, err
	}
	if !decides {
		out[0].Differs, out[0].Waiting = false, 0
	}
	return &out[0], nil
}

// ownText keeps the title and text that somebody changed here from being replaced by
// those of GitHub.
func ownText(ctx context.Context, q *store.Q, before, is Issue) error {
	return q.Exec(ctx, `UPDATE git_issues SET title_from = CASE WHEN ? THEN 'own' ELSE title_from END, text_from = CASE WHEN ? THEN 'own' ELSE text_from END WHERE issue_id = ?`,
		is.Title != before.Title, is.Description != before.Description, is.ID)
}

// taking is what is known about an issue at GitHub when it becomes one here.
type taking struct {
	// Labels are IDs of labels of the workspace.
	Labels     []string
	TypeName   string
	AssigneeID *string
	ReleaseID  *string
	ParentID   *string
	// Past is for the take-over: nobody is told, and the times of GitHub are kept.
	Past bool
}

// takeIssue makes an issue here out of one at GitHub, for the reader and for a person who
// lets one in. It saves the issue and its row in git_issues. The project is locked.
func (s *Service) takeIssue(ctx context.Context, q *store.Q, a Actor, p Project, gi *gitIssue, how taking) (Issue, error) {
	return Issue{}, errNotReady
}

// takeComment does the same for a comment of an issue that is here, or changes the text
// of one that was taken before.
func (s *Service) takeComment(ctx context.Context, q *store.Q, a Actor, p Project, issueID string, gc *gitComment, body string, past bool) error {
	return errNotReady
}
