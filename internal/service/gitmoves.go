package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/store"
)

// How pull requests move issues. linkChange notes what is due in the transaction that
// stores a pull request, movementOf decides that, and moveIssues does it afterwards, each
// issue in a transaction of its own. So one that is refused holds up no other, and a round
// that breaks off goes on in the next one.

// movesAtOnce is how many issues are moved with a message for each. More of them, as after
// a long time without a look, give one for the project.
const movesAtOnce = 20

// restoredSQL has the conditions of the index events_restored, because the history grows
// without an end.
const restoredSQL = `SELECT MAX(created_at) FROM events WHERE project_id = ? AND kind = 'project.updated' AND field = 'archived_at' AND new_value IS NULL`

// movesSince is from when on pull requests move the issues of a project. What happened
// while it was archived moves nothing either.
func movesSince(ctx context.Context, q *store.Q, pr ProjectRepo) (int64, error) {
	var back *int64
	err := q.Get(ctx, &back, restoredSQL, pr.ProjectID)
	if err != nil || back == nil {
		return pr.EnabledAt, err
	}
	return max(pr.EnabledAt, *back), nil
}

func (v *gitVisit) movesSince(ctx context.Context, q *store.Q, pr ProjectRepo) (int64, error) {
	if at, ok := v.since[pr.ProjectID]; ok {
		return at, nil
	}
	at, err := movesSince(ctx, q, pr)
	if err == nil {
		v.since[pr.ProjectID] = at
	}
	return at, err
}

// dueMove is a movement of one issue that a pull request causes.
type dueMove struct {
	ChangeID  string  `db:"change_id"`
	IssueID   string  `db:"issue_id"`
	ProjectID string  `db:"project_id"`
	Due       string  `db:"due"`
	Moved     *string `db:"moved"`
	State     string  `db:"state"`
	URL       string  `db:"url"`
	OpenedAt  int64   `db:"created_at"`
	MergedAt  *int64  `db:"merged_at"`
	// Waits says that another pull request or an open question keeps the issue open.
	Waits bool `db:"waits"`
}

// steps are the movements to make now, and over tells whether nothing is left then. One
// that was opened and merged since the last look makes both, as if it had been seen in
// between, because the rules of a project can ask for the way.
func (m dueMove) steps(since int64) (steps []string, over bool) {
	if m.Due == moveOpened {
		// It can have been closed or made a draft again.
		if m.State == github.Open {
			steps = append(steps, moveOpened)
		}
		return steps, true
	}
	if m.MergedAt == nil || *m.MergedAt < since {
		return nil, true
	}
	if m.Moved == nil && m.OpenedAt >= since {
		steps = append(steps, moveOpened)
	}
	if m.Waits {
		return steps, false
	}
	return append(steps, moveMerged), true
}

func (pr ProjectRepo) target(step string) *string {
	switch {
	case step == moveOpened && !pr.OpenedStatusGone:
		return pr.OpenedStatusID
	case step == moveMerged && !pr.MergedStatusGone:
		return pr.MergedStatusID
	}
	return nil
}

// moveIssues makes the movements that are due and wait for nothing.
func (s *Service) moveIssues(ctx context.Context, v *gitVisit) error {
	var due []dueMove
	if err := s.DB.Q().Select(ctx, &due, `SELECT ci.change_id, ci.issue_id, i.project_id, ci.due, ci.moved, c.state, c.url, c.created_at, c.merged_at,
			(EXISTS (SELECT 1 FROM git_change_issues oi JOIN git_changes o ON o.id = oi.change_id JOIN project_repos pr ON pr.repo_id = o.repo_id
				WHERE oi.issue_id = ci.issue_id AND oi.change_id <> ci.change_id AND NOT oi.removed AND o.state IN ('open', 'draft') AND o.created_at <= c.merged_at
				AND pr.project_id = i.project_id AND pr.enabled)
			 OR EXISTS (SELECT 1 FROM questions q WHERE q.issue_id = ci.issue_id AND q.state = 'open' AND `+nonPersonReportQuestionWhereSQL("q")+`)) AS waits
		FROM git_change_issues ci JOIN git_changes c ON c.id = ci.change_id JOIN issues i ON i.id = ci.issue_id
		WHERE c.repo_id = ? AND ci.due IS NOT NULL AND NOT ci.removed
		ORDER BY COALESCE(c.merged_at, c.created_at), c.id, ci.issue_id`, v.repo.ID); err != nil || len(due) == 0 {
		return err
	}
	type work struct {
		dueMove
		pr    ProjectRepo
		steps []string
		over  bool
	}
	var all []work
	touched := map[string]map[string]bool{}
	for _, m := range due {
		pr := v.connection(m.ProjectID)
		if pr == nil {
			// It waits for the project to come back, and then it is from before.
			continue
		}
		since, err := v.movesSince(ctx, s.DB.Q(), *pr)
		if err != nil {
			return err
		}
		w := work{dueMove: m, pr: *pr}
		w.steps, w.over = m.steps(since)
		if len(w.steps) == 0 && !w.over {
			continue
		}
		all = append(all, w)
		if slices.ContainsFunc(w.steps, func(step string) bool { return pr.target(step) != nil }) {
			if touched[m.ProjectID] == nil {
				touched[m.ProjectID] = map[string]bool{}
			}
			touched[m.ProjectID][m.IssueID] = true
		}
	}
	moved := map[string][]string{}
	for _, w := range all {
		quiet := len(touched[w.ProjectID]) > movesAtOnce
		if len(w.steps) == 0 {
			if err := s.DB.Q().Exec(ctx, `UPDATE git_change_issues SET due = NULL WHERE change_id = ? AND issue_id = ? AND due = ?`, w.ChangeID, w.IssueID, w.Due); err != nil {
				return err
			}
		}
		for i, step := range w.steps {
			did, err := s.moveByCode(ctx, v, w.pr, w.dueMove, step, w.over && i == len(w.steps)-1, quiet)
			if err != nil {
				return err
			}
			if did && quiet && !slices.Contains(moved[w.ProjectID], w.IssueID) {
				moved[w.ProjectID] = append(moved[w.ProjectID], w.IssueID)
			}
		}
	}
	for _, pr := range v.projects {
		if ids := moved[pr.ProjectID]; len(ids) > 0 {
			if err := s.DB.Tx(ctx, func(q *store.Q) error {
				p := Project{ID: pr.ProjectID, WorkspaceID: v.repo.WorkspaceID}
				e := projectEvent(p, "repository.moved").changed("", nil, new(fmt.Sprint(len(ids))))
				e.Issues = ids
				return s.record(ctx, q, systemActor, e)
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// refusal is why the rules of a project keep an issue where it is.
type refusal struct{ sentence string }

func (r refusal) Error() string { return r.sentence }

// moveByCode makes one movement and notes that it was tried, with the reason when it was
// refused. over ends what is due. It returns whether the issue moved.
func (s *Service) moveByCode(ctx context.Context, v *gitVisit, pr ProjectRepo, m dueMove, step string, over, quiet bool) (moved bool, err error) {
	try := func(refused *string) error {
		return s.DB.Tx(ctx, func(q *store.Q) error {
			at, err := lockNamed(ctx, q, v.repo.WorkspaceID, map[string]string{m.IssueID: m.ProjectID})
			if err != nil || len(at) == 0 {
				return err
			}
			l, err := loadLink(ctx, q, m.ChangeID, m.IssueID)
			if err != nil || l == nil || l.Removed || l.Due == nil {
				return err
			}
			if target := pr.target(step); target != nil && refused == nil {
				if moved, err = s.advance(ctx, q, pr, m, step, *target, quiet); err != nil {
					return err
				}
			}
			if refused != nil && step == moveMerged && deref(l.Refused) != *refused {
				var p Project
				if err := q.Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, m.ProjectID); err != nil {
					return err
				}
				managers, err := projectManagers(ctx, q, p.WorkspaceID, p.ID)
				if err != nil {
					return err
				}
				e := issueEvent(p, m.IssueID, "issue.merge_refused").changed("move", optional(m.URL), optional(cutRunes(*refused, 300)))
				e.Tell = managers
				if err := s.record(ctx, q, systemActor, e); err != nil {
					return err
				}
			}
			l.Moved, l.Refused = &step, refused
			if over {
				l.Due = nil
			}
			return l.save(ctx, q)
		})
	}
	err = try(nil)
	if no, ok := errors.AsType[refusal](err); ok {
		moved = false
		err = try(&no.sentence)
	}
	if err == nil {
		v.touch(m.ProjectID)
	}
	return moved, err
}

// advance moves an issue that is locked to a status that is further on. The rules hold as
// for a member. Kura does it, for a pull request, and not the person who merged that.
func (s *Service) advance(ctx context.Context, q *store.Q, pr ProjectRepo, m dueMove, step, target string, quiet bool) (bool, error) {
	is, err := loadIssue(ctx, q, m.IssueID)
	if err != nil {
		return false, err
	}
	var p Project
	if err := q.Get(ctx, &p, `SELECT p.* FROM projects p WHERE p.id = ?`, m.ProjectID); err != nil {
		return false, err
	}
	if is.DeletedAt != nil || is.ArchivedAt != nil || p.ArchivedAt != nil {
		return false, nil
	}
	from, err := loadStatus(ctx, q, p.ID, is.StatusID)
	if err != nil {
		return false, err
	}
	to, err := loadStatus(ctx, q, p.ID, target)
	if store.NotFound(err) {
		// It was deleted just now.
		return false, nil
	}
	if err != nil || !movesForward(from, to) {
		return false, err
	}
	a := systemActor
	a.Quiet = quiet
	if step == moveOpened {
		// Agents open pull requests, and nobody has looked at anything then, unlike at a merge.
		// Only where a person has the issue it is not the work of one.
		if a.forAgent, err = isAgent(ctx, q, is.AssigneeID); err != nil {
			return false, err
		}
		a.forAgent = a.forAgent || is.AssigneeID == nil
	}
	// The start date is a day where the person lives who connected the two.
	if a.Zone, err = connectorZone(ctx, q, pr.ID); err != nil {
		return false, err
	}
	if err := s.record(ctx, q, a, issueEvent(p, is.ID, "issue.updated").changed("pull_"+step, nil, &m.URL)); err != nil {
		return false, err
	}
	err = s.changeIssue(ctx, q, a, projectAccess{Project: p, Level: canWrite}, &is, IssueInput{StatusID: &target})
	if no, ok := errors.AsType[*Error](err); ok && no.Status < 500 {
		return false, refusal{refusedMove(step, from.Name, to.Name, no)}
	}
	return err == nil, err
}

func firstDoneStatusID(ctx context.Context, q *store.Q, projectID string) (string, error) {
	var id string
	if err := q.Get(ctx, &id, `SELECT id FROM statuses WHERE project_id = ? AND category = 'done' ORDER BY rank, id LIMIT 1`, projectID); store.NotFound(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return id, nil
}

func (s *Service) wakeMergedMoveRepos(ctx context.Context, q *store.Q, issueID string) error {
	var repos []string
	if err := q.Select(ctx, &repos, `SELECT DISTINCT c.repo_id FROM git_change_issues ci JOIN git_changes c ON c.id = ci.change_id
		WHERE ci.issue_id = ? AND ci.due = ? AND NOT ci.removed`, issueID, moveMerged); err != nil {
		return err
	}
	for _, repoID := range repos {
		if err := s.askGitRepo(ctx, q, repoID, true); err != nil {
			return err
		}
	}
	return nil
}

func loadStatus(ctx context.Context, q *store.Q, projectID, id string) (st Status, err error) {
	return st, q.Get(ctx, &st, `SELECT `+statusColumns+` FROM statuses WHERE id = ? AND project_id = ?`, id, projectID)
}

// refusedMove says beside the pull request why an issue stays where it is.
func refusedMove(step, from, to string, why *Error) string {
	begin := "Opened"
	if step == moveMerged {
		begin = "Merged"
	}
	if why.Code == "transition" {
		return fmt.Sprintf("%s, but the rules of the project do not allow %s from %s", begin, QuoteName(to), QuoteName(from))
	}
	return fmt.Sprintf("%s, but the issue could not go to %s. %s", begin, QuoteName(to), why.Message)
}
