package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/store"
)

// Only what was merged and is done may go without a person. Everything else on a runner exists nowhere else.
func TestLeftoversOfMergedWorkAreRemovedAfterTheirDays(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := t.Context()
		f := e.runnerSetup("Box", worksForOwner)
		repoID := store.NewID()
		start := f.now.UnixMilli()
		e.sql(`INSERT INTO git_repos (id, workspace_id, external_id, name, private, default_branch, next_read_at, created_at)
			VALUES (?, ?, 99, 'nova-works/rocket', TRUE, 'main', 0, ?)`, repoID, e.ws.ID, start)

		number := 0
		pull := func(issueID, branch, state string) {
			number++
			e.sql(`INSERT INTO git_changes (id, repo_id, number, title, url, state, branch, merged_at, changed_at, created_at)
				VALUES (?, ?, ?, 'Change', ?, ?, ?, ?, ?, ?)`, store.NewID(), repoID, number,
				fmt.Sprintf("https://github.com/nova-works/rocket/pull/%d", number), state, branch, start, start, start)
			e.sql(`INSERT INTO agent_pulls (repo_id, pr_number, issue_id, branch, opened_by_kura, head_sha, created_at)
				VALUES (?, ?, ?, ?, TRUE, 'abc1234', ?)`, repoID, number, issueID, branch, start)
		}
		var kept []UnpushedWorktree
		work := func(name string, done bool, jobState string, states ...string) string {
			is := e.issue(name, IssueInput{})
			if done {
				must(e.UpdateIssue(ctx, e.owner, is.ID, IssueInput{StatusID: ptr(e.p.status("Done"))}))(t)
				// Issues are finished by the clock of the machine, not by that of the test.
				e.sql(`UPDATE issues SET resolved_at = ? WHERE id = ?`, start, is.ID)
			}
			branch := "kura/" + name
			e.sql(`INSERT INTO agent_jobs (id, agent_id, issue_id, project_id, runner_id, program, reason, state, branch, created_at, ended_at)
				VALUES (?, ?, ?, ?, ?, 'codex', 'assigned', ?, ?, ?, ?)`,
				store.NewID(), f.bot.UserID, is.ID, e.p.ID, f.runner.ID, jobState, branch, start, start)
			for _, st := range states {
				pull(is.ID, branch, st)
			}
			kept = append(kept, UnpushedWorktree{IssueKey: is.Key, Branch: branch, Reason: "unpushed commits", Commits: 2})
			return branch
		}
		merged := work("merged", true, "done", "merged")
		work("not-done", false, "done", "merged")
		work("not-merged", true, "done", "closed")
		work("open-again", true, "done", "merged", "open")
		work("no-pull", true, "done")
		work("still-working", true, "waiting", "merged")
		kept = append(kept, UnpushedWorktree{IssueKey: "NOVA-999", Branch: "kura/unknown", Reason: "unpushed commits", Commits: 1})

		poll := func() []RunnerWorktreeActionRef {
			return must(e.PollRunner(ctx, f.ra, RunnerPollInput{
				Instance: "i", Version: "2.4.9", Platform: "linux/amd64", Free: 0, UnpushedWorktrees: kept,
				Programs: map[string]RunnerProgram{"codex": {Version: "1.0", SignedIn: true}},
			}))(t).WorktreeActions
		}
		if got := poll(); len(got) != 0 {
			t.Fatalf("removed before its days are over: %+v", got)
		}
		if n := e.count(`SELECT COUNT(*) FROM system_notices WHERE kind = ?`, noticeRunnerUnpushed); n != len(kept)-1 {
			t.Fatalf("%d notices for %d copies, of which one is a leftover", n, len(kept))
		}
		for _, u := range must(e.Runners(ctx, e.owner))(t)[0].UnpushedWorktrees {
			if (u.RemovesAt != nil) != (u.Branch == merged) {
				t.Fatalf("wrong day of removal on %+v", u)
			}
		}
		for _, n := range must(e.NeedsYou(ctx, e.owner, e.ws.ID))(t).Agents {
			if n.Kind == "unpushed" && n.Title == merged {
				t.Fatalf("a leftover asks for a person: %+v", n)
			}
		}

		f.now = f.now.Add(3*24*time.Hour + time.Second)
		got := poll()
		if len(got) != 1 || got[0].Branch != merged || got[0].Action != "discard" || got[0].Commits != 2 {
			t.Fatalf("only the merged and finished work goes: %+v", got)
		}
		e.ok(e.RunnerWorktreeActionResult(ctx, f.ra, got[0].ID, RunnerWorktreeActionResultInput{Detail: "busy"}))
		if again := poll(); len(again) != 0 {
			t.Fatalf("a failed removal is ordered again at once: %+v", again)
		}
		f.now = f.now.Add(25 * time.Hour)
		if again := poll(); len(again) != 1 || again[0].Branch != merged {
			t.Fatalf("a failed removal is not tried again: %+v", again)
		}
	})
}
