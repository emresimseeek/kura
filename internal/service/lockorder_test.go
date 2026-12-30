package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/github/githubtest"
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

// The reader waits for a workspace without having anything in it, because whoever deletes
// that takes the repository and its code along.
func TestReaderWaitsForTheWorkspace(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		is := e.issue("One", IssueInput{})
		for name, step := range map[string]func(repo *githubtest.Repo){
			"a pull request": func(repo *githubtest.Repo) { repo.Open(githubtest.Pull{Title: is.Key + " Lists", Branch: "lists"}) },
			"a commit":       func(repo *githubtest.Repo) { repo.Commit("main", "ada", is.Key+" Repair") },
		} {
			fake, app, repo := newLife()
			r := e.follow(fake, app, repo, fake.Now(), "off")
			r.look()
			step(repo)
			e.sql(`UPDATE git_repos SET next_read_at = 0`)
			result := make(chan error, 1)
			err := e.DB.Tx(ctx, func(q *store.Q) error {
				if err := q.Lock(ctx, "workspaces", e.ws.ID); err != nil {
					return err
				}
				go func() { result <- e.ReadGitRepos(ctx) }()
				if err := e.someoneWaits(ctx, result); err != nil {
					return err
				}
				return q.Exec(ctx, `SELECT 1 FROM git_repos WHERE id = ? FOR UPDATE NOWAIT`, r.id)
			})
			if err != nil {
				t.Errorf("%s: whoever has the workspace: %v", name, err)
			}
			if err := <-result; err != nil || len(r.load(is.ID).Code) != 1 {
				t.Errorf("%s: the reader: %v", name, err)
			}
		}
	})
}

// A message about an issue that is gone waits for whoever decides about it, without having
// the repository, because that one asks for a look at it.
func TestMessageWaitsForTheIssue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		r, repo := e.newTracks(false)
		n := repo.OpenIssue(githubtest.Issue{Title: "A wish", Author: "sam"})
		r.settle()
		r.fake.Messages()
		repo.DeleteIssue(n)
		var account string
		e.ok(e.DB.Q().Get(ctx, &account, `SELECT id FROM git_accounts`))
		m := r.fake.Messages()[0]
		result := make(chan error, 1)
		if err := e.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Lock(ctx, "git_issues", r.row(n).ID); err != nil {
				return err
			}
			go func() {
				_, err := e.ReceiveGitMessage(ctx, "192.0.2.7", account, m.Event, m.Signature, m.Body)
				result <- err
			}()
			if err := e.someoneWaits(ctx, result); err != nil {
				return err
			}
			return q.Exec(ctx, `SELECT 1 FROM git_repos WHERE id = ? FOR UPDATE NOWAIT`, r.id)
		}); err != nil {
			t.Errorf("whoever decides: %v", err)
		}
		if err := <-result; err != nil || !r.row(n).Look {
			t.Errorf("the message: %v", err)
		}
	})
}

// The reader waits for the issue without holding git_changes, so another writer that
// locked the issue first can update the same pull request row without deadlocking.
func TestReaderWaitsForTheIssue(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		is := e.issue("One", IssueInput{})

		n := repo.Open(githubtest.Pull{Title: is.Key + " Lists", Branch: "lists"})
		r.look()
		changeID := r.change(is.Key + " Lists")
		fake.Pass(time.Minute)
		repo.Merge(n, "squash")
		r.meanwhile(func(q *store.Q) error {
			if err := q.Share(ctx, "workspaces", e.ws.ID); err != nil {
				return err
			}
			return q.Lock(ctx, "issues", is.ID)
		}, func(q *store.Q) error {
			return q.Exec(ctx, `UPDATE git_changes SET head = ? WHERE id = ?`, strings.Repeat("b", 40), changeID)
		})
		var state string
		r.ok(r.DB.Q().Get(ctx, &state, `SELECT state FROM git_changes WHERE id = ?`, changeID))
		if state != github.Merged {
			t.Fatalf("merged pull request state is %q, want %q", state, github.Merged)
		}

		// A newer row written while the reader waits for the issue is not overwritten.
		n2 := repo.Open(githubtest.Pull{Title: is.Key + " More", Branch: "more"})
		r.look()
		changeID2 := r.change(is.Key + " More")
		fake.Pass(time.Minute)
		repo.EditPull(n2, is.Key+" From GitHub", "", false)
		newerAt := fake.Now().Add(time.Minute).UnixMilli()
		r.meanwhile(func(q *store.Q) error {
			if err := q.Share(ctx, "workspaces", e.ws.ID); err != nil {
				return err
			}
			return q.Lock(ctx, "issues", is.ID)
		}, func(q *store.Q) error {
			return q.Exec(ctx, `UPDATE git_changes SET title = ?, changed_at = ? WHERE id = ?`, "Newer title", newerAt, changeID2)
		})
		var title string
		r.ok(r.DB.Q().Get(ctx, &title, `SELECT title FROM git_changes WHERE id = ?`, changeID2))
		if title != "Newer title" {
			t.Fatalf("newer title was overwritten: got %q, want %q", title, "Newer title")
		}
	})
}

// Draft promotion, follow merge results, and pull request merges all update git_changes
// before agent_pulls so concurrent writers never wait in a circle on those two tables.
func TestAgentPullWaitsForGitChanges(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		fake := githubtest.New()
		e.HTTP = fake.Client()
		f := e.runnerSetup("Box", worksForOwner)
		e.clock = fake.Now
		must(e.UpdateProject(ctx, e.owner, e.p.ID, ProjectInput{
			AgentsRights: ptr(rightsFull),
			AgentsMerge:  ptr(mergeAuto),
			AgentsFollow: ptr(followNeeded),
		}))(t)

		repo := fake.NewRepo("nova-works/rocket", true)
		repo.SetMergeMethods(false, true, true)
		app := fake.NewApp("nova-works")
		instID := app.Install(repo)
		_, repoID, _ := e.connected(app, instID, repo)
		r := &reading{env: e, fake: fake, app: app, repo: repo, id: repoID}

		waitOnChange := func(label string, prNum int64, run func() error, during func(q *store.Q) error) {
			t.Helper()
			result := make(chan error, 1)
			r.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				if err := q.Exec(ctx, `SELECT 1 FROM git_changes WHERE repo_id = ? AND number = ? FOR NO KEY UPDATE`, repoID, prNum); err != nil {
					return err
				}
				go func() { result <- run() }()
				if err := e.someoneWaits(ctx, result); err != nil {
					return err
				}
				return during(q)
			}))
			if err := <-result; err != nil {
				t.Fatalf("%s: %v", label, err)
			}
		}
		touchAgentPull := func(prNum int64) func(q *store.Q) error {
			return func(q *store.Q) error {
				return q.Exec(ctx, `UPDATE agent_pulls SET merge_claimed_head = '' WHERE repo_id = ? AND pr_number = ?`, repoID, prNum)
			}
		}

		// 1. promoteDraftIfReady updates git_changes before agent_pulls.
		is1 := e.issue("Draft PR", IssueInput{AssigneeID: &f.bot.UserID})
		rj1 := f.handoffOne("inst-1")
		repo.Branch(rj1.Repo.Branch, "main")
		head1 := repo.Commit(rj1.Repo.Branch, "bot", "Draft change")
		pr1 := must(e.RunnerPullRequest(ctx, f.ra, rj1.ID, RunnerPullRequestInput{
			Attempt: rj1.Attempt, Branch: rj1.Repo.Branch, Head: head1, Title: is1.Key + " Draft PR", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj1.ID, RunnerEndInput{Attempt: rj1.Attempt, Outcome: "done"}))
		r.look()
		fake.Pass(noChecksGrace + time.Second)
		e.sql(`UPDATE git_repos SET next_read_at = 0`)
		waitOnChange("promoteDraftIfReady", pr1.Number, func() error {
			return e.ReadGitRepos(ctx)
		}, func(q *store.Q) error {
			if repo.IsPullDraft(pr1.Number) {
				return errors.New("reader did not wait inside promoteDraftIfReady after marking PR ready")
			}
			return touchAgentPull(pr1.Number)(q)
		})
		if n := e.count(`SELECT COUNT(*) FROM git_repos WHERE failures > 0`); n != 0 {
			t.Fatal("the round failed")
		}
		var state1, readyHead string
		e.ok(e.DB.Q().Get(ctx, &state1, `SELECT state FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, pr1.Number))
		e.ok(e.DB.Q().Get(ctx, &readyHead, `SELECT ready_tried_head FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, pr1.Number))
		if state1 != github.Open || readyHead != head1 {
			t.Fatalf("after promote: state=%q ready_tried_head=%q, want open and %q", state1, readyHead, head1)
		}

		// 2. RunnerGitActionResult updates git_changes before agent_pulls.
		main2 := repo.Commit("main", "alice", "Move main")
		suite1 := repo.AddCheckSuite(head1, "completed", "failure")
		repo.AddCheckRun(suite1, "unit", "completed", "failure", "https://github.com/check/1")
		r.look()
		fake.Pass(followDebounce + time.Second)
		polled := f.poll("inst-1", nil, 1)
		if len(polled.GitActions) != 1 {
			t.Fatalf("expected 1 queued follow action, got %+v", polled.GitActions)
		}
		act := polled.GitActions[0]
		mergedHead := repo.Commit(rj1.Repo.Branch, "bot", "Merge main")
		repo.SetPullHead(pr1.Number, mergedHead)
		waitOnChange("RunnerGitActionResult", pr1.Number, func() error {
			return e.RunnerGitActionResult(ctx, f.ra, act.ID, RunnerGitActionResultInput{
				Status: "merged", HeadOID: mergedHead, TargetOID: main2,
			})
		}, touchAgentPull(pr1.Number))
		var gcHead, apHead string
		e.ok(e.DB.Q().Get(ctx, &gcHead, `SELECT head FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, pr1.Number))
		e.ok(e.DB.Q().Get(ctx, &apHead, `SELECT head_sha FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, pr1.Number))
		if gcHead != mergedHead || apHead != mergedHead {
			t.Fatalf("after follow merge: git_changes.head=%q agent_pulls.head_sha=%q, want %q", gcHead, apHead, mergedHead)
		}

		// 3. claimAndMergePull updates git_changes before agent_pulls.
		is2 := e.issue("Merge PR", IssueInput{AssigneeID: &f.bot.UserID})
		rj2 := f.handoffOne("inst-1")
		repo.Branch(rj2.Repo.Branch, "main")
		head2 := repo.Commit(rj2.Repo.Branch, "bot", "Merge change")
		pr2 := must(e.RunnerPullRequest(ctx, f.ra, rj2.ID, RunnerPullRequestInput{
			Attempt: rj2.Attempt, Branch: rj2.Repo.Branch, Head: head2, Title: is2.Key + " Merge PR", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj2.ID, RunnerEndInput{Attempt: rj2.Attempt, Outcome: "done"}))
		repo.EditPull(pr2.Number, is2.Key+" Merge PR", "", false)
		var p Project
		var gr gitRepo
		e.ok(e.DB.Q().Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, e.p.ID))
		is2Row, err := loadIssue(ctx, e.DB.Q(), is2.ID)
		e.ok(err)
		e.ok(e.DB.Q().Get(ctx, &gr, `SELECT * FROM git_repos WHERE id = ?`, repoID))
		pd := github.PullDetail{
			Number: pr2.Number, Head: head2, Branch: rj2.Repo.Branch, Base: "main",
			Title: is2.Key + " Merge PR", State: github.Open, NodeID: repo.PullNodeID(pr2.Number),
		}
		waitOnChange("claimAndMergePull", pr2.Number, func() error {
			_, _, err := e.claimAndMergePull(ctx, systemActor, mergeAuto, p, is2Row, gr, pd)
			return err
		}, func(q *store.Q) error {
			if repo.MergedMethod(pr2.Number) == "" {
				return errors.New("claimAndMergePull did not wait after merging on GitHub")
			}
			return touchAgentPull(pr2.Number)(q)
		})
		var state2, mergedRule string
		e.ok(e.DB.Q().Get(ctx, &state2, `SELECT state FROM git_changes WHERE repo_id = ? AND number = ?`, repoID, pr2.Number))
		e.ok(e.DB.Q().Get(ctx, &mergedRule, `SELECT merged_by_rule FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, pr2.Number))
		if state2 != github.Merged || mergedRule != mergeAuto {
			t.Fatalf("after merge: state=%q merged_by_rule=%q, want merged and %q", state2, mergedRule, mergeAuto)
		}

		// 4. recordAgentPull (via syncAgentPullHead) updates agent_pulls before clearing agent_merge_wakes.
		is3 := e.issue("Hold PR", IssueInput{AssigneeID: &f.bot.UserID})
		rj3 := f.handoffOne("inst-1")
		repo.Branch(rj3.Repo.Branch, "main")
		head3a := repo.Commit(rj3.Repo.Branch, "bot", "Hold change")
		pr3 := must(e.RunnerPullRequest(ctx, f.ra, rj3.ID, RunnerPullRequestInput{
			Attempt: rj3.Attempt, Branch: rj3.Repo.Branch, Head: head3a, Title: is3.Key + " Hold PR", Body: "",
		}))(t)
		e.ok(e.RunnerEnd(ctx, f.ra, rj3.ID, RunnerEndInput{Attempt: rj3.Attempt, Outcome: "done"}))
		now3 := fake.Now().UnixMilli()
		e.sql(`INSERT INTO agent_merge_wakes (repo_id, pr_number, head_sha, issue_id, attempts, hold_kind, hold_reason, created_at, updated_at)
			VALUES (?, ?, ?, ?, 1, 'reason', 'wait', ?, ?)`, repoID, pr3.Number, head3a, is3.ID, now3, now3)
		head3b := repo.Commit(rj3.Repo.Branch, "bot", "New head")
		repo.SetPullHead(pr3.Number, head3b)
		result4 := make(chan error, 1)
		r.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Exec(ctx, `SELECT 1 FROM agent_pulls WHERE repo_id = ? AND pr_number = ? FOR NO KEY UPDATE`, repoID, pr3.Number); err != nil {
				return err
			}
			go func() {
				_, _, err := e.syncAgentPullHead(ctx, repoID, pr3.Number, is3.ID, rj3.Repo.Branch, repo.PullNodeID(pr3.Number), head3b, now3)
				result4 <- err
			}()
			if err := e.someoneWaits(ctx, result4); err != nil {
				return err
			}
			return q.Exec(ctx, `UPDATE agent_merge_wakes SET hold_reason = 'updated' WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr3.Number, head3a)
		}))
		if err := <-result4; err != nil {
			t.Fatalf("syncAgentPullHead: %v", err)
		}
		var apHead3 string
		e.ok(e.DB.Q().Get(ctx, &apHead3, `SELECT head_sha FROM agent_pulls WHERE repo_id = ? AND pr_number = ?`, repoID, pr3.Number))
		if apHead3 != head3b {
			t.Fatalf("after syncAgentPullHead: agent_pulls.head_sha=%q, want %q", apHead3, head3b)
		}
		if n := e.count(`SELECT COUNT(*) FROM agent_merge_wakes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`, repoID, pr3.Number, head3a); n != 0 {
			t.Fatalf("expected active merge hold on old head to be cleared, got %d row(s)", n)
		}
	})
}

// storePull and storeCommit retry with errRelock when another transaction inserts the
// git_changes row or links another issue while the reader waits for the first issue lock.
func TestReaderRelock(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off").moving()
		is1 := e.issue("One", IssueInput{})
		lockIssue1 := func(q *store.Q) error {
			if err := q.Share(ctx, "workspaces", e.ws.ID); err != nil {
				return err
			}
			return q.Lock(ctx, "issues", is1.ID)
		}

		// 1. storePull sees a new pull request and waits while another tx inserts the row and link.
		n1 := repo.Open(githubtest.Pull{Title: is1.Key + " New race", Branch: "new-race"})
		head1 := repo.PullHead(n1)
		insertedID1 := store.NewID()
		at1 := fake.Now().Add(-time.Minute).UnixMilli()
		r.meanwhile(lockIssue1, func(q *store.Q) error {
			if err := q.Insert(ctx, "git_changes",
				"id, repo_id, number, title, url, author, bot, outside, fork, branch, base, head, state, changed_at, created_at",
				insertedID1, r.id, n1, is1.Key+" Concurrent PR", fmt.Sprintf("https://github.com/nova-works/rocket/pull/%d", n1),
				"alice", false, false, false, "new-race", "main", head1, github.Open, at1, at1); err != nil {
				return err
			}
			return q.Insert(ctx, "git_change_issues",
				"change_id, issue_id, found_in, moves, created_at, by_key",
				insertedID1, is1.ID, "hand", true, at1, false)
		})
		if n := e.count(`SELECT COUNT(*) FROM git_changes WHERE repo_id = ? AND number = ?`, r.id, n1); n != 1 {
			t.Fatalf("expected 1 git_changes row for PR #%d, got %d", n1, n)
		}
		var gotID1 string
		e.ok(e.DB.Q().Get(ctx, &gotID1, `SELECT id FROM git_changes WHERE repo_id = ? AND number = ?`, r.id, n1))
		if gotID1 != insertedID1 {
			t.Fatalf("git_changes id = %q, want concurrent row %q", gotID1, insertedID1)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, insertedID1, is1.ID); n != 1 {
			t.Fatalf("expected link on concurrent PR row, got %d", n)
		}

		// 2a. storePull on a known unlinked PR retries when another tx links a second issue in git_change_issues.
		is2 := e.issue("Unrelated hand", IssueInput{})
		n2 := repo.Open(githubtest.Pull{Title: "Unlinked PR", Branch: "unlinked-pr"})
		r.look()
		changeID2 := r.change("Unlinked PR")
		fake.Pass(time.Minute)
		repo.EditPull(n2, is1.Key+" Named now", "", false)
		r.meanwhile(lockIssue1, func(q *store.Q) error {
			return q.Insert(ctx, "git_change_issues",
				"change_id, issue_id, found_in, moves, created_at, by_key",
				changeID2, is2.ID, "hand", true, fake.Now().UnixMilli(), false)
		})
		if n := e.count(`SELECT COUNT(*) FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, changeID2, is1.ID); n != 1 {
			t.Fatalf("expected PR #%d linked to named issue, got %d", n2, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, changeID2, is2.ID); n != 1 {
			t.Fatalf("expected PR #%d to keep unrelated hand link, got %d", n2, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM issue_urls WHERE issue_id = ? AND change_id = ?`, is2.ID, changeID2); n != 1 {
			t.Fatalf("expected retry to apply links and create issue_urls row for unrelated issue, got %d", n)
		}

		// 2b. storePull on a known unlinked PR retries when another tx links a second issue in agent_pulls.
		is3 := e.issue("Unrelated agent pull", IssueInput{})
		n3 := repo.Open(githubtest.Pull{Title: "Unlinked agent PR", Branch: "unlinked-agent-pr"})
		r.look()
		changeID3 := r.change("Unlinked agent PR")
		fake.Pass(time.Minute)
		repo.EditPull(n3, is1.Key+" Agent named", "", false)
		r.meanwhile(lockIssue1, func(q *store.Q) error {
			return q.Insert(ctx, "agent_pulls",
				"repo_id, pr_number, issue_id, branch, opened_by_kura, created_at",
				r.id, n3, is3.ID, "unlinked-agent-pr", true, fake.Now().UnixMilli())
		})
		if n := e.count(`SELECT COUNT(*) FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, changeID3, is1.ID); n != 1 {
			t.Fatalf("expected PR #%d linked to named issue, got %d", n3, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, changeID3, is3.ID); n != 1 {
			t.Fatalf("expected retry to link PR #%d to agent_pulls issue, got %d", n3, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM issue_urls WHERE issue_id = ? AND change_id = ?`, is3.ID, changeID3); n != 1 {
			t.Fatalf("expected retry to create issue_urls row for agent_pulls issue, got %d", n)
		}

		// 3. storeCommit sees a new commit and waits while another tx inserts the row and link.
		sha1 := repo.Commit("main", "ada", is1.Key+" Commit race")
		fake.Pass(gitSettles)
		insertedCommitID := store.NewID()
		atC1 := fake.Now().Add(-time.Minute).UnixMilli()
		r.meanwhile(lockIssue1, func(q *store.Q) error {
			if err := q.Insert(ctx, "git_changes",
				"id, repo_id, sha, title, url, author, bot, outside, fork, branch, base, state, merged_at, changed_at, created_at",
				insertedCommitID, r.id, sha1, is1.Key+" Concurrent commit", "https://github.com/nova-works/rocket/commit/"+sha1,
				"ada", false, false, false, "", "", github.Merged, atC1, atC1, atC1); err != nil {
				return err
			}
			return q.Insert(ctx, "git_change_issues",
				"change_id, issue_id, found_in, moves, created_at, by_key",
				insertedCommitID, is1.ID, "hand", true, atC1, false)
		})
		if n := e.count(`SELECT COUNT(*) FROM git_changes WHERE repo_id = ? AND sha = ?`, r.id, sha1); n != 1 {
			t.Fatalf("expected 1 git_changes row for commit %s, got %d", sha1, n)
		}
		var gotCommitID string
		e.ok(e.DB.Q().Get(ctx, &gotCommitID, `SELECT id FROM git_changes WHERE repo_id = ? AND sha = ?`, r.id, sha1))
		if gotCommitID != insertedCommitID {
			t.Fatalf("git_changes id = %q, want concurrent commit row %q", gotCommitID, insertedCommitID)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, insertedCommitID, is1.ID); n != 1 {
			t.Fatalf("expected link on concurrent commit row, got %d", n)
		}

		// 4. storeCommit on a known commit (renewed round) retries when another tx links a second issue.
		fake2, app2, repo2 := newLife()
		r2 := e.follow(fake2, app2, repo2, fake2.Now(), "off").moving()
		is4 := e.issue("Commit one", IssueInput{})
		is5 := e.issue("Commit hand", IssueInput{})
		sha2 := repo2.Commit("main", "ada", is4.Key+" Known commit")
		fake2.Pass(gitSettles)
		r2.look()
		commitID2 := r2.change(is4.Key + " Known commit")
		e.sql(`UPDATE git_repos SET etags = '{}' WHERE id = ?`, r2.id)
		r2.meanwhile(func(q *store.Q) error {
			if err := q.Share(ctx, "workspaces", e.ws.ID); err != nil {
				return err
			}
			return q.Lock(ctx, "issues", is4.ID)
		}, func(q *store.Q) error {
			// Insert moves=false so retry normalizing the hand link proves applyChangeLinks ran for is5.
			return q.Insert(ctx, "git_change_issues",
				"change_id, issue_id, found_in, moves, created_at, by_key",
				commitID2, is5.ID, "hand", false, fake2.Now().UnixMilli(), false)
		})
		if n := e.count(`SELECT COUNT(*) FROM git_change_issues WHERE change_id = ? AND issue_id = ?`, commitID2, is4.ID); n != 1 {
			t.Fatalf("expected commit %s linked to named issue, got %d", sha2, n)
		}
		if n := e.count(`SELECT COUNT(*) FROM git_change_issues WHERE change_id = ? AND issue_id = ? AND moves = TRUE`, commitID2, is5.ID); n != 1 {
			t.Fatalf("expected retry to keep and normalize hand link on commit %s, got %d", sha2, n)
		}
	})
}

// readPullPaths locks git_changes before work_paths, and readBuilds locks git_changes
// before git_repos.
func TestReaderAuxiliaryLockOrder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		fake, app, repo := newLife()
		r := e.follow(fake, app, repo, fake.Now(), "off")
		repo.Branch("feat", "main")
		prNum := repo.Open(githubtest.Pull{Title: "Add file", Branch: "feat"})
		prHead := repo.PullHead(prNum)
		repo.SetPullFiles(prNum, []github.PullFile{{Filename: "a.go"}})
		r.look()
		changeID := r.change("Add file")

		// readPullPaths updates git_changes before replacing work_paths.
		e.sql(`UPDATE git_changes SET paths_head = '' WHERE id = ?`, changeID)
		e.sql(`INSERT INTO work_paths (id, project_id, repo_id, source_kind, source_id, path, updated_at) VALUES (?, ?, ?, 'pull', ?, 'old.go', 1)`,
			store.NewID(), e.p.ID, r.id, changeID)
		r.meanwhile(func(q *store.Q) error {
			return q.Exec(ctx, `SELECT 1 FROM git_changes WHERE id = ? FOR NO KEY UPDATE`, changeID)
		}, func(q *store.Q) error {
			return q.Exec(ctx, `DELETE FROM work_paths WHERE project_id = ? AND source_kind = 'pull' AND source_id = ?`, e.p.ID, changeID)
		})
		if n := e.count(`SELECT COUNT(*) FROM work_paths WHERE source_kind = 'pull' AND source_id = ? AND path = 'old.go'`, changeID); n != 0 {
			t.Fatalf("stale path remained: %d", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM work_paths WHERE source_kind = 'pull' AND source_id = ? AND path = 'a.go'`, changeID); n != 1 {
			t.Fatalf("expected pull path a.go once, got %d", n)
		}

		// readBuilds updates git_changes before git_repos.
		mainHead := repo.BranchHead("main")
		repo.Build(mainHead, "SUCCESS")
		repo.Build(prHead, "SUCCESS")
		r.meanwhile(func(q *store.Q) error {
			return q.Exec(ctx, `SELECT 1 FROM git_changes WHERE id = ? FOR NO KEY UPDATE`, changeID)
		}, func(q *store.Q) error {
			return q.Lock(ctx, "git_repos", r.id)
		})
		var repoBuild, changeBuild string
		e.ok(e.DB.Q().Get(ctx, &repoBuild, `SELECT COALESCE(build_state, '') FROM git_repos WHERE id = ?`, r.id))
		e.ok(e.DB.Q().Get(ctx, &changeBuild, `SELECT COALESCE(build_state, '') FROM git_changes WHERE id = ?`, changeID))
		if repoBuild != "passed" || changeBuild != "passed" {
			t.Fatalf("build states: repo=%q change=%q, want passed", repoBuild, changeBuild)
		}
	})
}

// ReviewIssue with verdict "changes" takes runners before updating git_repos, matching
// RunnerGitActionResult (issues -> runners -> git_repos), so concurrent verdicts and git
// results on two issues with the same runner and repository cannot deadlock.
func TestReviewChangesAndGitResultLockOrder(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.DB.Dialect != store.Postgres {
			t.Skip("SQLite has one writer at a time")
		}
		ctx := t.Context()
		f := setupBeforeMergeLine(t, e, mergeAuto)
		var p Project
		var gr gitRepo
		e.ok(e.DB.Q().Get(ctx, &p, `SELECT * FROM projects WHERE id = ?`, e.p.ID))
		e.ok(e.DB.Q().Get(ctx, &gr, `SELECT * FROM git_repos WHERE id = ?`, f.repoID))

		queueSent := func(isID string, prNum int64, branch, head, targetSHA string) string {
			t.Helper()
			isRow := e.load(isID).Issue
			var actID string
			e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
				id, queued, why, err := e.queueFollowActionWithID(ctx, q, p, isRow, gr, prNum, branch, "main", head, targetSHA, f.worker.AgentID, "before_merge", true)
				if err != nil {
					return err
				}
				if !queued {
					return errors.New("expected follow action queued: " + why)
				}
				actID = id
				return nil
			}))
			return actID
		}
		waitTwo := func(results ...<-chan error) error {
			for {
				var n int
				if err := e.DB.Q().Get(ctx, &n, `SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`); err != nil || n >= 2 {
					return err
				}
				for _, ch := range results {
					select {
					case err := <-ch:
						return errors.Join(errors.New("returned before both waited"), err)
					default:
					}
				}
			}
		}

		is1, pr1, br1, h1 := f.openPR("LockPR1")
		is2, pr2, br2, h2 := f.openPR("LockPR2")
		is3, pr3, br3, h3 := f.openPR("LockPR3")
		is4, pr4, br4, h4 := f.openPR("LockPR4")
		f.readRepos() // Sync git_changes.state from draft to open so askGitRepoIfBeforeMerge matches.
		f.approve(is1.ID)
		f.approve(is2.ID)
		f.approve(is3.ID)
		f.approve(is4.ID)
		main2 := f.moveMain("lock_main2")
		_ = queueSent(is1.ID, pr1, br1, h1, main2)
		act2ID := queueSent(is2.ID, pr2, br2, h2, main2)
		e.sql(`UPDATE runner_git_actions SET state = 'sent' WHERE id = ?`, act2ID)

		// 1. ReviewIssue("changes") waits on runners without holding git_repos.
		e.sql(`UPDATE git_repos SET asked_at = NULL WHERE id = ?`, f.repoID)
		res1 := make(chan error, 1)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Lock(ctx, "runners", f.ra.RunnerID); err != nil {
				return err
			}
			go func() {
				_, err := e.ReviewIssue(ctx, e.owner, is1.ID, ReviewInput{
					Verdict: "changes", Findings: []ReviewFinding{{Where: "a.go:1", Problem: "fix"}},
				})
				res1 <- err
			}()
			if err := e.someoneWaits(ctx, res1); err != nil {
				return err
			}
			return q.Exec(ctx, `SELECT 1 FROM git_repos WHERE id = ? FOR UPDATE NOWAIT`, f.repoID)
		}))
		if err := <-res1; err != nil {
			t.Fatalf("ReviewIssue(changes): %v", err)
		}
		if asked := e.count(`SELECT COUNT(*) FROM git_repos WHERE id = ? AND asked_at IS NOT NULL`, f.repoID); asked != 1 {
			t.Fatalf("expected git_repos.asked_at set after ReviewIssue(changes), got %d", asked)
		}
		if jobs := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ? AND state = 'queued'`, is1.ID, jobReasonReviewChanges); jobs != 1 {
			t.Fatalf("expected review_changes job queued for is1, got %d", jobs)
		}

		// 2. RunnerGitActionResult("merged") waits on runners without holding git_repos.
		m2 := f.repo.MergeBranch(br2, "main", "worker", "Merge lock_main2")
		f.repo.SetPullHead(pr2, m2)
		e.sql(`UPDATE git_repos SET asked_at = NULL WHERE id = ?`, f.repoID)
		res2 := make(chan error, 1)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Lock(ctx, "runners", f.ra.RunnerID); err != nil {
				return err
			}
			go func() {
				res2 <- e.RunnerGitActionResult(ctx, f.ra, act2ID, RunnerGitActionResultInput{
					Status: "merged", HeadOID: m2, TargetOID: main2,
				})
			}()
			if err := e.someoneWaits(ctx, res2); err != nil {
				return err
			}
			return q.Exec(ctx, `SELECT 1 FROM git_repos WHERE id = ? FOR UPDATE NOWAIT`, f.repoID)
		}))
		if err := <-res2; err != nil {
			t.Fatalf("RunnerGitActionResult(merged): %v", err)
		}
		if asked := e.count(`SELECT COUNT(*) FROM git_repos WHERE id = ? AND asked_at IS NOT NULL`, f.repoID); asked != 1 {
			t.Fatalf("expected git_repos.asked_at set after RunnerGitActionResult, got %d", asked)
		}

		// 3. Concurrent ReviewIssue("changes") and RunnerGitActionResult("merged") on two issues
		// with the same runner and repository serialize on runners before git_repos without deadlocking.
		main3 := f.moveMain("lock_main3")
		_ = queueSent(is3.ID, pr3, br3, h3, main3)
		act4ID := queueSent(is4.ID, pr4, br4, h4, main3)
		e.sql(`UPDATE runner_git_actions SET state = 'sent' WHERE id = ?`, act4ID)
		m4 := f.repo.MergeBranch(br4, "main", "worker", "Merge lock_main3")
		f.repo.SetPullHead(pr4, m4)

		res3, res4 := make(chan error, 1), make(chan error, 1)
		e.ok(e.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.Lock(ctx, "git_repos", f.repoID); err != nil {
				return err
			}
			go func() {
				_, err := e.ReviewIssue(ctx, e.owner, is3.ID, ReviewInput{
					Verdict: "changes", Findings: []ReviewFinding{{Where: "b.go:2", Problem: "fix"}},
				})
				res3 <- err
			}()
			if err := e.someoneWaits(ctx, res3); err != nil {
				return err
			}
			go func() {
				res4 <- e.RunnerGitActionResult(ctx, f.ra, act4ID, RunnerGitActionResultInput{
					Status: "merged", HeadOID: m4, TargetOID: main3,
				})
			}()
			return waitTwo(res3, res4)
		}))
		if err := <-res3; err != nil {
			t.Fatalf("concurrent ReviewIssue(changes): %v", err)
		}
		if err := <-res4; err != nil {
			t.Fatalf("concurrent RunnerGitActionResult(merged): %v", err)
		}
		if jobs := e.count(`SELECT COUNT(*) FROM agent_jobs WHERE issue_id = ? AND reason = ? AND state = 'queued'`, is3.ID, jobReasonReviewChanges); jobs != 1 {
			t.Fatalf("expected review_changes job queued for is3, got %d", jobs)
		}
		var pr4Head string
		e.ok(e.DB.Q().Get(ctx, &pr4Head, `SELECT head FROM git_changes WHERE repo_id = ? AND number = ?`, f.repoID, pr4))
		if pr4Head != m4 {
			t.Fatalf("pr4 head = %q, want %q", pr4Head, m4)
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
