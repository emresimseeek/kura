package service

import (
	"context"
	"errors"
	"testing"

	"github.com/emresimseeek/kura/internal/store"
)

// Whoever changes a release or sprint has the project and then takes its issues.
// Somebody who changes one of these issues comes between the two here, and must wait
// for the project without having the issue. The same goes for changes that have the
// workspace, and for whoever publishes meanwhile.
func TestLockOrder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		done, other := e.p.status("Done"), e.project("Other", "OTHER")
		project := func(q *store.Q) error { return lockWork(ctx, q, e.ws.ID, e.p.ID) }
		workspace := func(q *store.Q) error { return q.Lock(ctx, "workspaces", e.ws.ID) }
		for _, c := range []struct {
			name  string
			first func(q *store.Q) error
			then  func(is IssueDetail, release string) error
		}{
			{"finish", project, func(is IssueDetail, _ string) error {
				return skip(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: &done}))
			}},
			{"finish on the board", project, func(is IssueDetail, _ string) error {
				return skip(e.MoveIssue(ctx, e.owner, is.ID, MoveInput{StatusID: &done}))
			}},
			{"finish all of a status", project, func(is IssueDetail, _ string) error {
				out, err := e.changeAll(ctx, e.owner, e.p.ID, nil, filter{parts: []string{"i.id = ?"}, args: []any{is.ID}}, IssueInput{StatusID: &done})
				if err == nil && len(out.Failed) > 0 {
					err = errors.New(out.Failed[0].Detail)
				}
				return err
			}},
			{"duplicate", project, func(is IssueDetail, _ string) error { return skip(e.DuplicateIssue(ctx, e.owner, is.ID, nil)) }},
			{"transfer", project, func(is IssueDetail, _ string) error {
				return skip(e.TransferIssue(ctx, e.owner, is.ID, TransferInput{ProjectID: other.ID}))
			}},
			{"delete", project, func(is IssueDetail, _ string) error { return e.DeleteIssue(ctx, e.owner, is.ID, false) }},
			{"publish", workspace, func(is IssueDetail, release string) error {
				return skip(e.PublishRelease(ctx, e.owner, e.p.ID, PublishInput{Name: release, IssueKeys: []string{is.Key}}))
			}},
		} {
			is := e.issue("Water the plants", IssueInput{DueDate: ptr("2031-05-31"), Recurrence: ptr("1d")})
			r := must(e.CreateFilledRelease(ctx, e.owner, e.p.ID, NewReleaseInput{ReleaseInput{Name: &c.name}, ReleaseIssuesInput{Add: []string{is.ID}}}))(t)
			result := make(chan error, 1)
			err := e.DB.Tx(ctx, func(q *store.Q) error {
				if err := c.first(q); err != nil {
					return err
				}
				go func() { result <- c.then(is, r.Name) }()
				if err := e.someoneWaits(ctx, result); err != nil {
					return err
				}
				var f filter
				f.add("i.id = ?", is.ID)
				_, err := lockIssues(ctx, q, e.p.Project, f)
				return err
			})
			if err != nil {
				t.Errorf("%s: whoever came first: %v", c.name, err)
				continue
			}
			if err := <-result; err != nil {
				t.Errorf("%s: whoever waited: %v", c.name, err)
			}
		}
	})
}

// someoneWaits returns when another transaction waits for a lock in the database of
// this test. It fails when the one that gives result ends without having waited.
func (e *env) someoneWaits(ctx context.Context, result <-chan error) error {
	for {
		var n int
		// On a connection of its own: inside of a transaction the answer stays the same.
		if err := e.DB.Q().Get(ctx, &n, `SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`); err != nil || n > 0 {
			return err
		}
		select {
		case err := <-result:
			return errors.Join(errors.New("it did not wait"), err)
		default:
		}
	}
}
