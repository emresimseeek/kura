package service

import (
	"context"

	"github.com/emresimseeek/kura/internal/store"
)

// The box for what strangers wrote on a public repository. Only signed-in people who may
// write to the project see it, never an API key, so no agent reads such a text before a
// person did.

// GitBox is what waits for a look, or was declined.
type GitBox struct {
	Issues []GitBoxIssue `json:"issues" doc:"The newest first"`
	Total  int           `json:"total"`
	// Later is not cut into pages: it is about issues that people let in themselves.
	Later []GitBoxLater `json:"later" doc:"Issues of the project where a comment or a later text waits. At most 100"`
}

type GitBoxIssue struct {
	ID        string       `json:"id"`
	Repo      string       `json:"repo"`
	Number    int64        `json:"number"`
	URL       string       `json:"url"`
	Title     string       `json:"title"`
	Body      string       `json:"body" doc:"Markdown by a stranger"`
	Revision  int64        `json:"revision" doc:"Goes back with accept, so that nobody lets in a text that they did not see"`
	Author    string       `json:"author"`
	Bot       bool         `json:"bot"`
	Labels    []string     `json:"labels" doc:"The names at GitHub"`
	State     string       `json:"state" enum:"open,closed"`
	Place     string       `json:"place" enum:"waiting,declined"`
	Comments  []GitComment `json:"comments" doc:"The oldest first"`
	DecidedBy *string      `json:"decided_by"`
	DecidedAt *int64       `json:"decided_at"`
	CreatedAt int64        `json:"created_at" doc:"When it was opened at GitHub"`
	ChangedAt int64        `json:"changed_at"`
}

// GitComment is a comment of GitHub that is not here, or has another text here.
type GitComment struct {
	ID        string  `json:"id"`
	URL       string  `json:"url"`
	Body      string  `json:"body"`
	Revision  int64   `json:"revision"`
	Author    string  `json:"author"`
	Bot       bool    `json:"bot"`
	Place     string  `json:"place" enum:"waiting,declined"`
	CommentID *string `json:"comment_id" doc:"The comment here, when this is a later text of it"`
	CreatedAt int64   `json:"created_at"`
	ChangedAt int64   `json:"changed_at"`
}

type GitBoxLater struct {
	IssueID  string `json:"issue_id"`
	Key      string `json:"key"`
	Title    string `json:"title"`
	Text     bool   `json:"text" doc:"A later title or text waits"`
	Comments int    `json:"comments"`
}

// GitAccepted names one text that a person saw.
type GitAccepted struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

type GitAcceptInput struct {
	Revision int64         `json:"revision" doc:"The one that was shown. Another one is refused with 409 stale"`
	Comments []GitAccepted `json:"comments,omitempty" doc:"Which comments come along. The others go on waiting at the issue"`
	TypeID   *string       `json:"type_id,omitempty"`
}

type GitDuplicateInput struct {
	Issue string `json:"issue" doc:"The ID or key of the issue that says the same"`
}

// decidesGit is for whoever may decide about texts of strangers in a project.
func (s *Service) decidesGit(ctx context.Context, q *store.Q, a Actor, projectID string) (projectAccess, error) {
	if err := a.Person(); err != nil {
		return projectAccess{}, err
	}
	return s.project(ctx, q, a, projectID, canWrite)
}

// boxed loads an issue of the box for somebody who may decide about it.
func (s *Service) boxed(ctx context.Context, q *store.Q, a Actor, id string) (gi gitIssue, acc projectAccess, err error) {
	if err := a.Person(); err != nil {
		return gi, acc, err
	}
	if err := q.Get(ctx, &gi, `SELECT * FROM git_issues WHERE id = ?`, id); err != nil {
		return gi, acc, orNotFound(err)
	}
	var projectID string
	if err := q.Get(ctx, &projectID, `SELECT project_id FROM project_repos WHERE id = ?`, gi.ProjectRepoID); err != nil {
		return gi, acc, orNotFound(err)
	}
	acc, err = s.decidesGit(ctx, q, a, projectID)
	return gi, acc, err
}

// boxedComment does the same for a comment. It belongs to the project where the issue is.
func (s *Service) boxedComment(ctx context.Context, q *store.Q, a Actor, id string) (gc gitComment, gi gitIssue, acc projectAccess, err error) {
	if err := a.Person(); err != nil {
		return gc, gi, acc, err
	}
	if err := q.Get(ctx, &gc, `SELECT * FROM git_comments WHERE id = ?`, id); err != nil {
		return gc, gi, acc, orNotFound(err)
	}
	gi, acc, err = s.boxed(ctx, q, a, gc.GitIssueID)
	return gc, gi, acc, err
}

// GitHubBox lists what waits in a project. state is waiting or declined.
func (s *Service) GitHubBox(ctx context.Context, a Actor, projectID, state string, limit, offset int) (GitBox, error) {
	if _, err := s.decidesGit(ctx, s.DB.Q(), a, projectID); err != nil {
		return GitBox{}, err
	}
	// Nothing is read yet, so nothing waits.
	return GitBox{Issues: []GitBoxIssue{}, Later: []GitBoxLater{}}, nil
}

// AcceptGitIssue makes an issue of the project out of one that waits or was declined.
func (s *Service) AcceptGitIssue(ctx context.Context, a Actor, id string, in GitAcceptInput) (IssueDetail, error) {
	if _, _, err := s.boxed(ctx, s.DB.Q(), a, id); err != nil {
		return IssueDetail{}, err
	}
	return IssueDetail{}, errNotReady
}

// DeclineGitIssue takes an issue out of the box. GitHub does not learn of it.
func (s *Service) DeclineGitIssue(ctx context.Context, a Actor, id string) error {
	if _, _, err := s.boxed(ctx, s.DB.Q(), a, id); err != nil {
		return err
	}
	return errNotReady
}

// DuplicateGitIssue takes an issue out of the box because another one here says the same.
// Its address is added to that one, its text is not.
func (s *Service) DuplicateGitIssue(ctx context.Context, a Actor, id string, in GitDuplicateInput) error {
	if _, _, err := s.boxed(ctx, s.DB.Q(), a, id); err != nil {
		return err
	}
	return errNotReady
}

func (s *Service) AcceptGitComment(ctx context.Context, a Actor, id string, revision int64) error {
	if _, _, _, err := s.boxedComment(ctx, s.DB.Q(), a, id); err != nil {
		return err
	}
	return errNotReady
}

func (s *Service) DeclineGitComment(ctx context.Context, a Actor, id string) error {
	if _, _, _, err := s.boxedComment(ctx, s.DB.Q(), a, id); err != nil {
		return err
	}
	return errNotReady
}

// GitHubText is what GitHub has for an issue that is here.
type GitHubText struct {
	Title    string       `json:"title"`
	Body     string       `json:"body"`
	Revision int64        `json:"revision"`
	Waits    bool         `json:"waits" doc:"The author has no write rights, and nobody let this text in yet"`
	Comments []GitComment `json:"comments" doc:"Comments that wait or were declined, the oldest first"`
}

// GitHubTextInput says what of it the issue takes. That part follows GitHub again from
// then on. With neither the issue keeps what it has, and the offer is gone until GitHub
// has another text.
type GitHubTextInput struct {
	Title    bool  `json:"title,omitempty"`
	Body     bool  `json:"body,omitempty"`
	Revision int64 `json:"revision"`
}

// issueOfGitHub loads an issue that came from GitHub, for a person who may change it.
func (s *Service) issueOfGitHub(ctx context.Context, q *store.Q, a Actor, ref string) (is Issue, gi gitIssue, acc projectAccess, err error) {
	if err := a.Person(); err != nil {
		return is, gi, acc, err
	}
	if is, acc, err = s.issue(ctx, q, a, ref, canWrite); err != nil {
		return is, gi, acc, err
	}
	return is, gi, acc, orNotFound(q.Get(ctx, &gi, `SELECT * FROM git_issues WHERE issue_id = ?`, is.ID))
}

func (s *Service) IssueGitHubText(ctx context.Context, a Actor, ref string) (out GitHubText, err error) {
	return out, s.DB.Tx(ctx, func(q *store.Q) error {
		if _, _, _, err := s.issueOfGitHub(ctx, q, a, ref); err != nil {
			return err
		}
		return errNotReady
	})
}

func (s *Service) UseGitHubText(ctx context.Context, a Actor, ref string, in GitHubTextInput) (IssueDetail, error) {
	return IssueDetail{}, s.DB.Tx(ctx, func(q *store.Q) error {
		if _, _, _, err := s.issueOfGitHub(ctx, q, a, ref); err != nil {
			return err
		}
		return errNotReady
	})
}

// UnfollowGitHub cuts an issue from the one at GitHub. What came from there stays.
func (s *Service) UnfollowGitHub(ctx context.Context, a Actor, ref string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		if _, _, _, err := s.issueOfGitHub(ctx, q, a, ref); err != nil {
			return err
		}
		return errNotReady
	})
}
