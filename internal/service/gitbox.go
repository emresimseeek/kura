package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/emresimseeek/kura/internal/store"
)

// The box for what strangers wrote on a public repository. Only signed-in people who may
// write to the project see it, never an API key, so no agent reads such a text before a
// person did.

// GitBox is what waits for a look, or was declined.
type GitBox struct {
	Issues []GitBoxIssue `json:"issues" doc:"The newest first"`
	Total  int           `json:"total"`
	// More are only counted: their texts are not even stored.
	More int `json:"more" doc:"Further issues that are only at GitHub, because 200 wait already. They come when there is room"`
	// Later is not cut into pages: it is about issues that people let in themselves.
	Later []GitBoxLater `json:"later" doc:"Issues of the project where a comment or a later text waits. At most 100"`
}

type GitBoxIssue struct {
	ID       string       `json:"id"`
	Repo     string       `json:"repo"`
	Number   int64        `json:"number"`
	URL      string       `json:"url"`
	Title    string       `json:"title"`
	Body     string       `json:"body" doc:"Markdown by a stranger"`
	Revision int64        `json:"revision" doc:"Goes back with accept, so that nobody lets in a text that they did not see"`
	Author   string       `json:"author"`
	Bot      bool         `json:"bot"`
	Labels   []string     `json:"labels" doc:"The names at GitHub"`
	State    string       `json:"state" enum:"open,closed"`
	Place    string       `json:"place" enum:"waiting,declined"`
	Comments []GitComment `json:"comments" doc:"The oldest first. At most 50, with 200,000 characters in all"`
	// More is only said, because nobody counts what is at GitHub.
	More      bool    `json:"more_comments" doc:"There are more comments at GitHub. They come after the issue was accepted, or when some of these are decided"`
	DecidedBy *string `json:"decided_by"`
	DecidedAt *int64  `json:"decided_at"`
	CreatedAt int64   `json:"created_at" doc:"When it was opened at GitHub"`
	ChangedAt int64   `json:"changed_at"`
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
	IssueID  string `db:"issue_id" json:"issue_id"`
	Key      string `db:"key" json:"key"`
	Title    string `db:"title" json:"title"`
	Text     bool   `db:"text_waits" json:"text" doc:"A later title or text waits"`
	Comments int    `db:"comments" json:"comments"`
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
	// An issue that is here can have gone on to another project. Nobody decides there.
	var projectID string
	if err := q.Get(ctx, &projectID, `SELECT pr.project_id FROM project_repos pr LEFT JOIN issues i ON i.id = ? WHERE pr.id = ? AND pr.enabled AND (i.id IS NULL OR i.project_id = pr.project_id)`, gi.IssueID, gi.ProjectRepoID); err != nil {
		return gi, acc, orNotFound(err)
	}
	if acc, err = s.decidesGit(ctx, q, a, projectID); err == nil && gi.Place == "coming" {
		err = errNotFound
	}
	return gi, acc, err
}

// boxedComment does the same for a comment.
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

// maxBoxText ends a page of the box early when strangers wrote very much.
const maxBoxText = 2_000_000

// GitHubBox lists what waits in a project. state is waiting or declined.
func (s *Service) GitHubBox(ctx context.Context, a Actor, projectID, state string, limit, offset int) (GitBox, error) {
	out := GitBox{Issues: []GitBoxIssue{}, Later: []GitBoxLater{}}
	q := s.DB.Q()
	if _, err := s.decidesGit(ctx, q, a, projectID); err != nil {
		return out, err
	}
	if state = firstNonEmpty(state, "waiting"); !oneOf(state, "waiting", "declined") {
		return out, invalid("state is waiting or declined")
	}
	if limit <= 0 {
		limit = 50
	}
	const from = ` FROM git_issues gi JOIN project_repos pr ON pr.id = gi.project_repo_id JOIN git_repos gr ON gr.id = pr.repo_id WHERE pr.project_id = ? AND pr.enabled AND gi.gone IS NULL `
	if err := q.Get(ctx, &out.Total, `SELECT COUNT(*)`+from+`AND gi.place = ?`, projectID, state); err != nil {
		return out, err
	}
	if err := q.Get(ctx, &out.More, `SELECT COUNT(*)`+from+`AND gi.place = 'coming' AND gi.outside`, projectID); err != nil {
		return out, err
	}
	var rows []struct {
		gitIssue
		Repo string `db:"repo"`
	}
	if err := q.Select(ctx, &rows, `SELECT gi.*, gr.name AS repo`+from+`AND gi.place = ? ORDER BY gi.created_at DESC, gi.id DESC LIMIT ? OFFSET ?`, projectID, state, min(limit, maxWaiting), max(offset, 0)); err != nil {
		return out, err
	}
	ids := make([]string, len(rows))
	for i, gi := range rows {
		ids[i] = gi.ID
	}
	comments, err := waitingComments(ctx, q, ids)
	if err != nil {
		return out, err
	}
	size := 0
	for _, gi := range rows {
		one := GitBoxIssue{ID: gi.ID, Repo: gi.Repo, Number: gi.Number, URL: gi.URL, Title: gi.Title, Body: textHere(gi.Body, gi.Repo, nil), Revision: gi.Revision,
			Author: gi.Author, Bot: gi.Bot, Labels: orEmpty(fromJSON[[]string](gi.LabelsRaw)), State: gi.State, Place: gi.Place, Comments: comments(gi.ID, gi.Repo), More: gi.CommentsMore,
			DecidedBy: gi.DecidedBy, DecidedAt: gi.DecidedAt, CreatedAt: gi.CreatedAt, ChangedAt: gi.ChangedAt}
		size += len(one.Body)
		for _, c := range one.Comments {
			size += len(c.Body)
		}
		if size > maxBoxText && len(out.Issues) > 0 {
			break
		}
		out.Issues = append(out.Issues, one)
	}
	out.Later, err = laterTexts(ctx, q, `i.project_id = ?`, projectID)
	return out, err
}

// laterTexts lists the issues for which something of a stranger waits.
func laterTexts(ctx context.Context, q *store.Q, where string, args ...any) ([]GitBoxLater, error) {
	out := []GitBoxLater{}
	return out, q.Select(ctx, &out, `SELECT issue_id, key, title, text_waits, comments FROM (SELECT i.id AS issue_id, p.key || '-' || i.number AS key, i.title, (gi.outside AND gi.revision > COALESCE(gi.accepted_revision, gi.revision)) AS text_waits, gi.changed_at,
			(SELECT COUNT(*) FROM git_comments gc WHERE gc.git_issue_id = gi.id AND gc.waiting_body IS NOT NULL AND gc.place <> 'declined') AS comments
		FROM git_issues gi JOIN issues i ON i.id = gi.issue_id JOIN projects p ON p.id = i.project_id JOIN project_repos pr ON pr.id = gi.project_repo_id WHERE i.deleted_at IS NULL AND `+atHome+` AND `+where+`) later
		WHERE text_waits OR comments > 0 ORDER BY changed_at DESC, issue_id LIMIT 100`, args...)
}

// waitingComments loads the comments of rows of git_issues that are not here, as people
// see them.
func waitingComments(ctx context.Context, q *store.Q, ids []string) (func(id, repo string) []GitComment, error) {
	of := map[string][]gitComment{}
	for part := range slices.Chunk(ids, 500) {
		var rows []gitComment
		if err := q.SelectIn(ctx, &rows, `SELECT * FROM git_comments WHERE waiting_body IS NOT NULL AND git_issue_id IN (?) ORDER BY created_at, external_id`, part); err != nil {
			return nil, err
		}
		for _, gc := range rows {
			of[gc.GitIssueID] = append(of[gc.GitIssueID], gc)
		}
	}
	return func(id, repo string) []GitComment {
		out := []GitComment{}
		for _, gc := range of[id] {
			place := gc.Place
			if place == "taken" {
				place = "waiting"
			}
			out = append(out, GitComment{ID: gc.ID, URL: gc.URL, Body: textHere(deref(gc.WaitingBody), repo, nil), Revision: gc.Revision, Author: gc.Author, Bot: gc.Bot, Place: place,
				CommentID: gc.CommentID, CreatedAt: gc.CreatedAt, ChangedAt: gc.ChangedAt})
		}
		return out
	}, nil
}

// decide locks the project of an issue of the box, so that nobody else decides about it at
// the same time and the reader waits, and loads it again.
func (s *Service) decide(ctx context.Context, a Actor, id string, fn func(q *store.Q, h gitHome, gi gitIssue) error) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		gi, _, err := s.boxed(ctx, q, a, id)
		if err != nil {
			return err
		}
		h, err := s.gitHome(ctx, q, gi.ProjectRepoID)
		if err != nil {
			return err
		}
		if _, err := gitIssueToChange(ctx, q, `id = ?`, id); err != nil {
			return orNotFound(err)
		}
		if gi, _, err = s.boxed(ctx, q, a, id); err != nil {
			return err
		}
		if !h.Enabled || h.ArchivedAt != nil {
			return errNotFound
		}
		return fn(q, h, gi)
	})
}

// decided tells open windows of the project, and has the reader look when there is room
// for one more issue, or for more comments of this one.
func (s *Service) decided(ctx context.Context, q *store.Q, h gitHome, id string) error {
	if err := s.announce(ctx, q, systemActor, projectEvent(h.Project, "repository.read")); err != nil {
		return err
	}
	if err := q.Exec(ctx, `UPDATE git_issues SET comments_read_at = NULL WHERE id = ? AND comments_more`, id); err != nil {
		return err
	}
	var more int
	if err := q.Get(ctx, &more, `SELECT COUNT(*) FROM git_issues gi WHERE gi.project_repo_id = ? AND (gi.place = 'coming' AND gi.outside OR gi.id = ? AND gi.comments_read_at IS NULL AND `+readsComments+`)`, h.Link, id); err != nil || more == 0 {
		return err
	}
	return s.askGitRepo(ctx, q, h.RepoID, false)
}

// AcceptGitIssue makes an issue of the project out of one that waits or was declined. When
// somebody else was faster it returns the issue that is there.
func (s *Service) AcceptGitIssue(ctx context.Context, a Actor, id string, in GitAcceptInput) (IssueDetail, error) {
	var issueID, link string
	var number int64
	err := s.decide(ctx, a, id, func(q *store.Q, h gitHome, gi gitIssue) error {
		if gi.Place == "taken" && gi.IssueID != nil {
			issueID = *gi.IssueID
			return nil
		}
		if !oneOf(gi.Place, "waiting", "declined") || gi.Revision != in.Revision {
			return errStale
		}
		// Comments come in the order in which they were written, whatever the order here.
		wanted := map[string]int64{}
		for _, c := range in.Comments {
			wanted[c.ID] = c.Revision
		}
		var all []gitComment
		if err := q.Select(ctx, &all, `SELECT * FROM git_comments WHERE git_issue_id = ? AND waiting_body IS NOT NULL ORDER BY created_at, external_id`, gi.ID); err != nil {
			return err
		}
		all = slices.DeleteFunc(all, func(gc gitComment) bool { _, ok := wanted[gc.ID]; return !ok })
		if len(all) != len(wanted) || slices.ContainsFunc(all, func(gc gitComment) bool { return gc.Revision != wanted[gc.ID] }) {
			return errStale
		}
		if gi.Place == "declined" {
			// Nobody read them since.
			gi.CommentsReadAt = nil
		}
		is, err := s.takeIssue(ctx, q, a, h, &gi, taking{TypeID: deref(in.TypeID)})
		if err != nil {
			return err
		}
		issueID, link, number = is.ID, gi.ProjectRepoID, gi.ExternalID
		now := s.clock().UnixMilli()
		gi.DecidedBy, gi.DecidedAt = &a.UserID, &now
		if err := gi.save(ctx, q); err != nil {
			return err
		}
		for _, gc := range all {
			if err := s.takeComment(ctx, q, a, h, is.ID, &gc, deref(gc.WaitingBody), false); err != nil {
				return err
			}
			gc.DecidedBy, gc.DecidedAt = &a.UserID, &now
			if err := gc.save(ctx, q); err != nil {
				return err
			}
		}
		return s.decided(ctx, q, h, gi.ID)
	})
	if err != nil {
		return IssueDetail{}, err
	}
	if link != "" {
		// One that was closed meanwhile is finished by the rules, like any other.
		if err := s.carryIssue(ctx, link, number, nil, true, false, s.clock(), func(string) {}); err != nil && !errors.Is(err, errNoIssuesNow) {
			// The reader does it in the next round.
			s.Log.Warn("finishing an issue that was closed at GitHub failed", "issue", issueID, "err", err)
			if err := s.DB.Q().Exec(context.WithoutCancel(ctx), `UPDATE git_issues SET look = TRUE WHERE id = ?`, id); err != nil {
				return IssueDetail{}, err
			}
		}
	}
	return s.Issue(ctx, a, issueID)
}

// DeclineGitIssue takes an issue out of the box. GitHub does not learn of it.
func (s *Service) DeclineGitIssue(ctx context.Context, a Actor, id string) error {
	return s.decide(ctx, a, id, func(q *store.Q, h gitHome, gi gitIssue) error {
		switch gi.Place {
		case "declined":
			return nil
		case "waiting":
			gi.Place, gi.DecidedBy, gi.DecidedAt = "declined", &a.UserID, new(s.clock().UnixMilli())
			if err := gi.save(ctx, q); err != nil {
				return err
			}
			return s.decided(ctx, q, h, gi.ID)
		}
		return errStale
	})
}

// DuplicateGitIssue takes an issue out of the box because another one here says the same.
// Its address is added to that one, its text is not.
func (s *Service) DuplicateGitIssue(ctx context.Context, a Actor, id string, in GitDuplicateInput) error {
	return s.decide(ctx, a, id, func(q *store.Q, h gitHome, gi gitIssue) error {
		ref, err := s.issueID(ctx, q, a, h.WorkspaceID, in.Issue)
		if err != nil {
			return err
		}
		is, acc, err := s.issue(ctx, q, a, ref, canWrite)
		if err != nil {
			return err
		}
		if acc.Project.WorkspaceID != h.WorkspaceID {
			return errNotFound
		}
		if gi.Place == "duplicate" && deref(gi.DuplicateOf) == is.ID {
			return nil
		}
		if !oneOf(gi.Place, "waiting", "declined") {
			return errStale
		}
		gi.Place, gi.DuplicateOf, gi.DecidedBy, gi.DecidedAt = "duplicate", &is.ID, &a.UserID, new(s.clock().UnixMilli())
		// Nobody needs them any more.
		gi.Title, gi.Body = "", ""
		if err := gi.save(ctx, q); err != nil {
			return err
		}
		if err := q.Exec(ctx, `DELETE FROM git_comments WHERE git_issue_id = ?`, gi.ID); err != nil {
			return err
		}
		if err := s.decided(ctx, q, h, gi.ID); err != nil {
			return err
		}
		urls, err := issueURLs(ctx, q, is.ID)
		if err != nil {
			return err
		}
		in := IssueURLInput{URL: gi.URL, Title: fmt.Sprintf("%s #%d", h.Repo, gi.Number)}
		u, err := newIssueURL(in)
		if err != nil {
			return err
		}
		u.IssueID, u.CreatedBy = is.ID, &a.UserID
		if matches := matchingIssueURLs(urls, u.URL, nil, nil); len(matches) > 0 {
			if slices.ContainsFunc(matches, func(m IssueURL) bool { return m.Title != "" }) {
				u.Title = ""
			}
			winner, changed, err := mergeAndSaveIssueURL(ctx, q, matches, in, u, nil)
			if err != nil || !changed {
				return err
			}
			return s.urlsChanged(ctx, q, a, acc.Project, &is, &winner.URL, &winner.URL)
		}
		if err := insertIssueURL(ctx, q, u); err != nil {
			return err
		}
		return s.urlsChanged(ctx, q, a, acc.Project, &is, nil, &u.URL)
	})
}

// decideComment is decide for a comment. Its issue is here, or still in the box.
func (s *Service) decideComment(ctx context.Context, a Actor, id string, fn func(q *store.Q, h gitHome, gi gitIssue, gc *gitComment) error) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		_, gi, _, err := s.boxedComment(ctx, q, a, id)
		if err != nil {
			return err
		}
		h, err := s.gitHome(ctx, q, gi.ProjectRepoID)
		if err != nil {
			return err
		}
		if gi.IssueID != nil {
			if _, _, err := s.issue(ctx, q, a, *gi.IssueID, canWrite); err != nil {
				return err
			}
		}
		gc, gi, _, err := s.boxedComment(ctx, q, a, id)
		if err != nil {
			return err
		}
		if err := fn(q, h, gi, &gc); err != nil {
			return err
		}
		if err := gc.save(ctx, q); err != nil {
			return err
		}
		return s.decided(ctx, q, h, gi.ID)
	})
}

// AcceptGitComment lets in a comment, or a later text of one that is here. revision is
// the one that was shown.
func (s *Service) AcceptGitComment(ctx context.Context, a Actor, id string, revision int64) error {
	return s.decideComment(ctx, a, id, func(q *store.Q, h gitHome, gi gitIssue, gc *gitComment) error {
		switch {
		case gi.Place != "taken" || gi.IssueID == nil:
			return fail(409, "wrong_state", "The issue of this comment is not here. Accept that first")
		case gc.WaitingBody == nil && gc.CommentID != nil && gc.Revision == revision:
			return nil
		case gc.WaitingBody == nil || gc.Revision != revision:
			return errStale
		}
		gc.DecidedBy, gc.DecidedAt = &a.UserID, new(s.clock().UnixMilli())
		return s.takeComment(ctx, q, a, h, *gi.IssueID, gc, *gc.WaitingBody, false)
	})
}

// DeclineGitComment leaves a comment out. Of one that is here the text stays as it is.
func (s *Service) DeclineGitComment(ctx context.Context, a Actor, id string) error {
	return s.decideComment(ctx, a, id, func(_ *store.Q, _ gitHome, _ gitIssue, gc *gitComment) error {
		if gc.WaitingBody == nil || gc.Place == "declined" {
			return nil
		}
		if gc.Place == "taken" {
			gc.WaitingBody = nil
		} else {
			gc.Place = "declined"
		}
		gc.DecidedBy, gc.DecidedAt = &a.UserID, new(s.clock().UnixMilli())
		return nil
	})
}

// GitHubText is what GitHub has for an issue that is here.
type GitHubText struct {
	Title    string       `json:"title"`
	Body     string       `json:"body"`
	Revision int64        `json:"revision"`
	Waits    bool         `json:"waits" doc:"The author has no write rights, and nobody let this text in yet"`
	Comments []GitComment `json:"comments" doc:"Comments that wait or were declined, the oldest first"`
	More     bool         `json:"more_comments" doc:"There are more comments at GitHub. They come when some of these are decided"`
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

// issueHome is the repository of an issue that is here, with its project. There is none for
// an issue that is in another project than the repository.
func issueHome(ctx context.Context, q *store.Q, p Project, gi gitIssue) (h gitHome, err error) {
	err = q.Get(ctx, &h, `SELECT pr.id AS link, gr.name AS repo, gr.id AS repo_id FROM project_repos pr JOIN git_repos gr ON gr.id = pr.repo_id WHERE pr.id = ? AND pr.enabled AND pr.project_id = ?`, gi.ProjectRepoID, p.ID)
	h.Project = p
	return h, orNotFound(err)
}

// IssueGitHubText returns what GitHub has for an issue, so that people can compare.
func (s *Service) IssueGitHubText(ctx context.Context, a Actor, ref string) (out GitHubText, err error) {
	return out, s.DB.Tx(ctx, func(q *store.Q) error {
		_, gi, acc, err := s.issueOfGitHub(ctx, q, a, ref)
		if err != nil {
			return err
		}
		h, err := issueHome(ctx, q, acc.Project, gi)
		if err != nil {
			return err
		}
		comments, err := waitingComments(ctx, q, []string{gi.ID})
		if err != nil {
			return err
		}
		out = GitHubText{Title: gi.Title, Revision: gi.Revision, Waits: gi.Outside && gi.differs(), Comments: comments(gi.ID, h.Repo), More: gi.CommentsMore}
		out.Body, err = s.textHere(ctx, q, h, gi.Body)
		return err
	})
}

// UseGitHubText takes the title or text of GitHub for an issue, or neither, which keeps
// what is here.
func (s *Service) UseGitHubText(ctx context.Context, a Actor, ref string, in GitHubTextInput) (IssueDetail, error) {
	var id string
	err := s.DB.Tx(ctx, func(q *store.Q) error {
		is, gi, acc, err := s.issueOfGitHub(ctx, q, a, ref)
		if err != nil {
			return err
		}
		id = is.ID
		h, err := issueHome(ctx, q, acc.Project, gi)
		if err != nil {
			return err
		}
		if gi.Revision != in.Revision {
			return errStale
		}
		change := IssueInput{FromGitHub: true}
		if in.Title {
			change.Title, gi.TitleFrom = &gi.Title, "github"
		}
		if in.Body {
			text, err := s.textHere(ctx, q, h, gi.Body)
			if err != nil {
				return err
			}
			change.Description, gi.TextFrom = &text, "github"
		}
		if in.Title || in.Body {
			if err := s.changeIssue(ctx, q, a, acc, &is, change); err != nil {
				return err
			}
		}
		if err := q.Exec(ctx, `UPDATE git_issues SET title_from = ?, text_from = ?, accepted_revision = revision WHERE id = ?`, gi.TitleFrom, gi.TextFrom, gi.ID); err != nil {
			return err
		}
		return s.announce(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.updated"))
	})
	if err != nil {
		return IssueDetail{}, err
	}
	return s.Issue(ctx, a, id)
}

// UnfollowGitHub cuts an issue from the one at GitHub. What came from there stays, and
// what waits is dropped.
func (s *Service) UnfollowGitHub(ctx context.Context, a Actor, ref string) error {
	return s.DB.Tx(ctx, func(q *store.Q) error {
		is, gi, acc, err := s.issueOfGitHub(ctx, q, a, ref)
		if err != nil || !gi.Follows {
			return err
		}
		for _, query := range []string{
			`UPDATE git_issues SET follows = FALSE, accepted_revision = revision, refused = NULL WHERE id = ?`,
			`DELETE FROM git_comments WHERE git_issue_id = ? AND comment_id IS NULL`,
			`UPDATE git_comments SET waiting_body = NULL WHERE git_issue_id = ?`,
		} {
			if err := q.Exec(ctx, query, gi.ID); err != nil {
				return err
			}
		}
		return s.record(ctx, q, a, issueEvent(acc.Project, is.ID, "issue.updated").changed("github_follows", &gi.URL, nil))
	})
}
