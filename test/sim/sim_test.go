package main

import (
	"bytes"
	"context"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/service"
)

func TestMain(m *testing.M) {
	code := m.Run()
	cleanupPGTemplate()
	os.Exit(code)
}

func shortMergeScenario(seed int64, mergeMode, followMode string) Scenario {
	events := []Event{
		{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
		{Kind: EventJobTake},
		{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done"},
	}
	if followMode == "always" {
		events = append(events, Event{Kind: EventCommit, Mode: "main"})
	}
	events = append(events,
		Event{Kind: EventChecksGreen, Slot: 0},
		Event{Kind: EventReadGit},
		Event{Kind: EventJobTake},
		Event{Kind: EventVerdict, Slot: 0, Verdict: "ok"},
		Event{Kind: EventReadGit},
	)
	if mergeMode != "auto" {
		events = append(events,
			Event{Kind: EventJobTake},
			Event{Kind: EventMerge, Slot: 0},
		)
		if followMode == "always" {
			events = append(events,
				Event{Kind: EventJobTake}, // executes queued follow action and reports merged
				Event{Kind: EventChecksGreen, Slot: 0},
				Event{Kind: EventReadGit},
				Event{Kind: EventJobTake},
				Event{Kind: EventMerge, Slot: 0},
			)
		}
		events = append(events, Event{Kind: EventJobTake})
	}
	return Scenario{
		Config: Config{
			Seed:       seed,
			MergeMode:  mergeMode,
			FollowMode: followMode,
			Issues:     1,
			Workers:    1,
			Steps:      len(events),
		},
		Events: events,
	}
}

func assertIdenticalRuns(t *testing.T, first RunResult, firstTables map[string][]string, second RunResult, secondTables map[string][]string) {
	t.Helper()
	if !slices.Equal(first.Records, second.Records) {
		for i := range max(len(first.Records), len(second.Records)) {
			if i >= len(first.Records) || i >= len(second.Records) || first.Records[i] != second.Records[i] {
				t.Fatalf("record %d differs:\n  first:  %+v\n  second: %+v", i, first.Records[min(i, len(first.Records)-1)], second.Records[min(i, len(second.Records)-1)])
			}
		}
	}
	if first.FullHash != second.FullHash || first.PortableHash != second.PortableHash {
		for name, rows1 := range firstTables {
			rows2 := secondTables[name]
			if !slices.Equal(rows1, rows2) {
				t.Errorf("table %s differs (rows %d vs %d)", name, len(rows1), len(rows2))
				for i := range max(len(rows1), len(rows2)) {
					var r1, r2 string
					if i < len(rows1) {
						r1 = rows1[i]
					}
					if i < len(rows2) {
						r2 = rows2[i]
					}
					if r1 != r2 {
						t.Errorf("  row %d:\n    1: %s\n    2: %s", i, r1, r2)
						break
					}
				}
			}
		}
		t.Fatalf("db hash differs for same scenario:\n  first:  full=%s portable=%s\n  second: full=%s portable=%s",
			first.FullHash, first.PortableHash, second.FullHash, second.PortableHash)
	}
}

func TestFixedShortRun(t *testing.T) {
	ctx := t.Context()
	cases := []struct {
		name       string
		seed       int64
		mergeMode  string
		followMode string
		roundTrip  bool
		checkClean bool
	}{
		{name: "top_agent_never", seed: 7, mergeMode: "top_agent", followMode: "never", roundTrip: true, checkClean: true},
		{name: "auto_never", seed: 8, mergeMode: "auto", followMode: "never"},
		{name: "top_agent_always", seed: 9, mergeMode: "top_agent", followMode: "always", checkClean: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := shortMergeScenario(tc.seed, tc.mergeMode, tc.followMode)
			first, firstTables, err := runScenario(ctx, sc, true)
			if err != nil {
				t.Fatalf("first run: %v", err)
			}
			if first.Violation != nil {
				t.Fatalf("first run violated rule: %v", first.Violation)
			}
			if first.Merges == 0 {
				t.Fatalf("expected at least one merge, got 0 (records: %+v)", first.Records)
			}
			if tc.followMode == "always" {
				sawFollow := false
				for _, rec := range first.Records {
					if rec.Event.Kind == EventCommit && rec.Event.Mode == "merge_main" {
						t.Fatalf("unexpected merge_main event in follow always test")
					}
					if rec.Event.Kind == EventJobTake && strings.Contains(rec.Detail, "git=follow:merged") {
						sawFollow = true
					}
				}
				if !sawFollow {
					t.Fatalf("expected follow action to run and report merged, got records: %+v", first.Records)
				}
			}
			if tc.checkClean {
				last := first.Records[len(first.Records)-1]
				if last.Event.Kind != EventJobTake || last.Result != "skipped:no_job" {
					t.Fatalf("expected no merge job after merge and poll, got %+v", last)
				}
			}

			secondSC := sc
			if tc.roundTrip {
				path := filepath.Join(t.TempDir(), "scenario.json")
				if err := SaveScenario(path, first.Scenario); err != nil {
					t.Fatalf("save scenario: %v", err)
				}
				secondSC, err = LoadScenario(path)
				if err != nil {
					t.Fatalf("load scenario: %v", err)
				}
			}
			second, secondTables, err := runScenario(ctx, secondSC, true)
			if err != nil {
				t.Fatalf("second run: %v", err)
			}
			if second.Violation != nil {
				t.Fatalf("second run violated rule: %v", second.Violation)
			}
			assertIdenticalRuns(t, first, firstTables, second, secondTables)
			t.Logf("%s: events=%d merges=%d", tc.name, first.EventsRun, first.Merges)
		})
	}
}

func TestHoldRetryAndFollowUpPush(t *testing.T) {
	ctx := t.Context()

	t.Run("hold with reason wakes merge again after retry delay", func(t *testing.T) {
		simMu.Lock()
		defer simMu.Unlock()
		w, err := newWorld(ctx, normalizeConfig(Config{Seed: 41, MergeMode: "top_agent", FollowMode: "never", Issues: 1, Workers: 1}))
		if err != nil {
			t.Fatal(err)
		}
		defer w.close()

		steps := []Event{
			{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
			{Kind: EventJobTake},
			{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done"},
			{Kind: EventChecksGreen, Slot: 0},
			{Kind: EventReadGit},
			{Kind: EventJobTake},
			{Kind: EventVerdict, Slot: 0, Verdict: "ok"},
			{Kind: EventReadGit},
			{Kind: EventJobTake},
			{Kind: EventHold, Slot: 0, Mode: "reason"},
			{Kind: EventTimePasses, Minutes: 30},
			{Kind: EventJobTake},
		}
		var last Record
		for i, ev := range steps {
			last, err = w.step(ctx, i, ev)
			if err != nil {
				t.Fatalf("step %d (%s): %v", i, ev.Kind, err)
			}
			if last.Result != "ok" {
				t.Fatalf("step %d (%s): %s (%s)", i, ev.Kind, last.Result, last.Detail)
			}
		}
		if len(w.jobsWithReason("merge")) != 1 {
			t.Fatalf("expected merge job after hold retry delay and poll, got %+v (last=%+v)", w.running, last)
		}
		mergeRec, err := w.step(ctx, len(steps), Event{Kind: EventMerge, Slot: 0})
		if err != nil {
			t.Fatalf("merge: %v", err)
		}
		if mergeRec.Result != "ok" {
			t.Fatalf("expected merge ok, got %+v", mergeRec)
		}
		pollRec, err := w.step(ctx, len(steps)+1, Event{Kind: EventJobTake})
		if err != nil {
			t.Fatalf("post-merge job_take: %v", err)
		}
		if pollRec.Result != "skipped:no_job" {
			t.Fatalf("expected no job after merge and poll, got %+v", pollRec)
		}
		var openMergeJobs int
		if err := w.db.Q().Get(ctx, &openMergeJobs, `SELECT COUNT(*) FROM agent_jobs WHERE reason = 'merge' AND state IN ('queued', 'waiting', 'running')`); err != nil {
			t.Fatalf("count open merge jobs: %v", err)
		}
		if openMergeJobs != 0 || len(w.jobsWithReason("merge")) != 0 {
			t.Fatalf("expected 0 open merge jobs after merge and poll, got db=%d running=%+v", openMergeJobs, w.jobsWithReason("merge"))
		}
	})

	t.Run("follow-up push goes through RunnerPullRequest", func(t *testing.T) {
		simMu.Lock()
		defer simMu.Unlock()
		w, err := newWorld(ctx, normalizeConfig(Config{Seed: 42, MergeMode: "top_agent", FollowMode: "never", Issues: 1, Workers: 1}))
		if err != nil {
			t.Fatal(err)
		}
		defer w.close()

		steps := []Event{
			{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
			{Kind: EventJobTake},
			{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done"},
			{Kind: EventChecksRed, Slot: 0},
			{Kind: EventReadGit},
			{Kind: EventJobTake},
		}
		for i, ev := range steps {
			rec, err := w.step(ctx, i, ev)
			if err != nil {
				t.Fatalf("step %d (%s): %v", i, ev.Kind, err)
			}
			if rec.Result != "ok" {
				t.Fatalf("step %d (%s): %s (%s)", i, ev.Kind, rec.Result, rec.Detail)
			}
		}
		ciJobs := w.jobsWithReason("ci")
		if len(ciJobs) != 1 {
			t.Fatalf("expected 1 running ci job, got %+v", w.running)
		}
		ciJobID := ciJobs[0].ID
		rec, err := w.step(ctx, len(steps), Event{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done"})
		if err != nil {
			t.Fatalf("ci job_end: %v", err)
		}
		if rec.Result != "ok" || !strings.Contains(rec.Detail, "push=#1") {
			t.Fatalf("expected ok push=#1, got %+v", rec)
		}
		var jobHead string
		if err := w.db.Q().Get(ctx, &jobHead, `SELECT head_sha FROM agent_jobs WHERE id = ?`, ciJobID); err != nil {
			t.Fatalf("load ci job head_sha: %v", err)
		}
		if jobHead != w.prs[0].headSHA {
			t.Fatalf("expected RunnerPullRequest to update agent_jobs.head_sha to %s, got %q", w.prs[0].headSHA, jobHead)
		}
		var pushJobID string
		if err := w.db.Q().Get(ctx, &pushJobID, `SELECT COALESCE(job_id, '') FROM agent_job_pushes WHERE repo_id = ? AND pr_number = ? AND head_sha = ?`,
			w.repoID, w.prs[0].number, w.prs[0].headSHA); err != nil {
			t.Fatalf("load push row: %v", err)
		}
		if pushJobID != ciJobID {
			t.Fatalf("expected push job_id %s, got %q", ciJobID, pushJobID)
		}
	})
}

func TestReplayCommand(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "merge only", cfg: Config{Seed: 3, MergeMode: "auto", Issues: 3, Workers: 2, Steps: 25}},
		{name: "follow only", cfg: Config{Seed: 3, FollowMode: "always", Issues: 3, Workers: 2, Steps: 25}},
		{name: "both modes", cfg: Config{Seed: 4, MergeMode: "auto", FollowMode: "always", Issues: 2, Workers: 1, Steps: 20}},
		{name: "postgres", cfg: Config{Seed: 5, Dialect: dialectPostgres, MergeMode: "top_agent", FollowMode: "never", Issues: 2, Workers: 1, Steps: 15}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := Generate(tc.cfg)
			cmd := replayCommand(orig.Config)
			rawArgs := strings.Fields(strings.TrimPrefix(cmd, "go run ./test/sim "))
			var stderr bytes.Buffer
			o, err := parseOptions(rawArgs, &stderr)
			if err != nil {
				t.Fatalf("parseOptions(%q): %v (%s)", cmd, err, stderr.String())
			}
			rebuilt := Generate(Config{
				Seed:       o.seed,
				Dialect:    o.dialect,
				MergeMode:  o.mergeMode,
				FollowMode: o.followMode,
				Issues:     o.issues,
				Workers:    o.workers,
				Steps:      o.steps,
			})
			if rebuilt.Config.Dialect == dialectSQLite && orig.Config.Dialect == "" {
				rebuilt.Config.Dialect = ""
			}
			if rebuilt.Config != orig.Config {
				t.Fatalf("config mismatch:\n  orig:    %+v\n  rebuilt: %+v", orig.Config, rebuilt.Config)
			}
			if !slices.Equal(rebuilt.Events, orig.Events) {
				t.Fatalf("events differ for replay command %q", cmd)
			}
		})
	}

	// Changing or fixing MergeMode must not shift FollowMode's random draw.
	for seed := int64(1); seed <= 20; seed++ {
		base := normalizeConfig(Config{Seed: seed})
		withMerge := normalizeConfig(Config{Seed: seed, MergeMode: "auto"})
		if withMerge.FollowMode != base.FollowMode {
			t.Fatalf("seed %d: fixing MergeMode shifted FollowMode from %s to %s", seed, base.FollowMode, withMerge.FollowMode)
		}
		withFollow := normalizeConfig(Config{Seed: seed, FollowMode: "always"})
		if withFollow.MergeMode != base.MergeMode {
			t.Fatalf("seed %d: fixing FollowMode shifted MergeMode from %s to %s", seed, base.MergeMode, withFollow.MergeMode)
		}
	}
}

func TestRuleCatchesBrokenMerge(t *testing.T) {
	ctx := t.Context()

	openPR := func(t *testing.T, w *world, idx int) (*simPR, string) {
		t.Helper()
		res, det := w.doAssign(ctx, Event{Issue: 0, Agent: 1, From: -1})
		if res != "ok" {
			t.Fatalf("assign failed: %s (%s)", res, det)
		}
		res, det, err := w.doJobTake(ctx, "")
		if err != nil || res != "ok" {
			t.Fatalf("job_take failed: %s (%s) err=%v", res, det, err)
		}
		res, det = w.doJobEnd(ctx, idx, Event{Slot: 0, WithPR: true, Outcome: "done"})
		if res != "ok" {
			t.Fatalf("job_end failed: %s (%s)", res, det)
		}
		if len(w.prs) != 1 {
			t.Fatalf("expected 1 PR, got %d", len(w.prs))
		}
		return w.prs[0], w.prs[0].headSHA
	}

	cases := []struct {
		name    string
		setup   func(t *testing.T, w *world, pr *simPR, head string)
		wantSub string
	}{
		{
			name: "missing review with green checks",
			setup: func(t *testing.T, w *world, pr *simPR, head string) {
				suite := w.repo.AddCheckSuite(head, "completed", "success")
				w.repo.AddCheckRun(suite, "ci", "completed", "success", "")
				w.repo.Build(head, "SUCCESS")
				w.repo.Merge(pr.number, "squash")
			},
			wantSub: "no review",
		},
		{
			name: "red checks with approved review",
			setup: func(t *testing.T, w *world, pr *simPR, head string) {
				suite := w.repo.AddCheckSuite(head, "completed", "failure")
				w.repo.AddCheckRun(suite, "ci", "completed", "failure", "")
				w.repo.Build(head, "FAILURE")
				if err := w.db.Q().Exec(ctx, `INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
					VALUES ('r1', ?, ?, ?, ?, 'ok', '[]', ?)`, pr.issueID, w.agents[0].id, w.agents[1].id, head, w.fake.Now().UnixMilli()); err != nil {
					t.Fatal(err)
				}
				w.repo.Merge(pr.number, "squash")
			},
			wantSub: "failure",
		},
		{
			name: "stale review after new work commit",
			setup: func(t *testing.T, w *world, pr *simPR, head string) {
				if err := w.db.Q().Exec(ctx, `INSERT INTO issue_reviews (id, issue_id, reviewer_id, author_id, head_sha, verdict, findings, created_at)
					VALUES ('r1', ?, ?, ?, ?, 'ok', '[]', ?)`, pr.issueID, w.agents[0].id, w.agents[1].id, head, w.fake.Now().UnixMilli()); err != nil {
					t.Fatal(err)
				}
				newHead := w.repo.CommitWithFiles(pr.branch, "worker", "Unreviewed change", github.CommitFile{
					SHA: "extra", Filename: "extra.go", Status: "added", Additions: 1, Changes: 1, Patch: "@@ -0,0 +1 @@\n+x",
				})
				w.repo.SetPullHead(pr.number, newHead)
				pr.headSHA = newHead
				suite := w.repo.AddCheckSuite(newHead, "completed", "success")
				w.repo.AddCheckRun(suite, "ci", "completed", "success", "")
				w.repo.Build(newHead, "SUCCESS")
				w.repo.Merge(pr.number, "squash")
			},
			wantSub: "not merged head",
		},
		{
			name: "changes requested after ok review",
			setup: func(t *testing.T, w *world, pr *simPR, head string) {
				suite := w.repo.AddCheckSuite(head, "completed", "success")
				w.repo.AddCheckRun(suite, "ci", "completed", "success", "")
				w.repo.Build(head, "SUCCESS")
				if _, _, err := w.doReadGit(ctx, true); err != nil {
					t.Fatal(err)
				}
				inReview := ""
				if err := w.db.Q().Get(ctx, &inReview, `SELECT id FROM statuses WHERE project_id = ? AND name = 'In Review'`, w.projectID); err != nil {
					t.Fatal(err)
				}
				if _, err := w.svc.UpdateIssue(ctx, w.owner, pr.issueID, service.IssueInput{StatusID: &inReview}); err != nil {
					t.Fatal(err)
				}
				if _, err := w.svc.ReviewIssue(ctx, w.owner, pr.issueID, service.ReviewInput{Verdict: "ok"}); err != nil {
					t.Fatal(err)
				}
				if _, err := w.svc.ReviewIssue(ctx, w.owner, pr.issueID, service.ReviewInput{
					Verdict:  "changes",
					Findings: []service.ReviewFinding{{Where: "x.go:1", Problem: "Needs fix"}},
				}); err != nil {
					t.Fatal(err)
				}
				w.repo.Merge(pr.number, "squash")
			},
			wantSub: "verdict is \"changes\"",
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			simMu.Lock()
			defer simMu.Unlock()
			w, err := newWorld(ctx, normalizeConfig(Config{Seed: int64(100 + i), MergeMode: "top_agent", FollowMode: "never", Issues: 1, Workers: 1}))
			if err != nil {
				t.Fatal(err)
			}
			defer w.close()
			pr, head := openPR(t, w, 1)
			tc.setup(t, w, pr, head)
			viol, err := w.checkMergeRule(ctx, 2)
			if err != nil {
				t.Fatal(err)
			}
			if viol == nil {
				t.Fatalf("expected rule violation containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(viol.Reason, tc.wantSub) {
				t.Fatalf("expected violation reason containing %q, got %q", tc.wantSub, viol.Reason)
			}
		})
	}
}

func TestRulesBrokenAndShortened(t *testing.T) {
	ctx := t.Context()

	cases := []struct {
		name      string
		wantRule  string
		maxEvents int
		events    []Event
		afterStep func(context.Context, *world, int, Event) error
	}{
		{
			name:      "rule 1 no next event",
			wantRule:  ruleNoNextEvent,
			maxEvents: 5,
			events: []Event{
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
				{Kind: EventMessage, Issue: 0, Agent: 1, From: -1},
				{Kind: EventJobTake},
				{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done"},
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventChecksGreen, Slot: 0},
				{Kind: EventReadGit},
				{Kind: EventMessage, Issue: 0, Agent: 0, From: -1},
				{Kind: EventTimePasses, Minutes: 60},
			},
			afterStep: func(ctx context.Context, w *world, _ int, ev Event) error {
				if ev.Kind == EventReadGit && len(w.prs) > 0 {
					// Break Kura on purpose: drop the queued review job and review wake so the green PR stalls.
					if err := w.db.Q().Exec(ctx, `DELETE FROM agent_jobs WHERE issue_id = ? AND reason = 'review'`, w.prs[0].issueID); err != nil {
						return err
					}
					if err := w.db.Q().Exec(ctx, `DELETE FROM agent_review_wakes WHERE issue_id = ?`, w.prs[0].issueID); err != nil {
						return err
					}
					// Move the clock past the 30m grace window without running SweepLeadWatch.
					w.fake.Pass(31 * time.Minute)
				}
				return nil
			},
		},
		{
			name:      "rule 2 no duplicate run",
			wantRule:  ruleNoDuplicateRun,
			maxEvents: 3,
			events: []Event{
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
				{Kind: EventMessage, Issue: 0, Agent: 1, From: -1},
				{Kind: EventJobTake},
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done"},
				{Kind: EventChecksGreen, Slot: 0},
				{Kind: EventReadGit},
			},
			afterStep: func(ctx context.Context, w *world, _ int, ev Event) error {
				if ev.Kind == EventJobEnd && len(w.prs) > 0 {
					pr := w.prs[0]
					now := w.fake.Now().UnixMilli()
					for _, id := range []string{"dup-a", "dup-b"} {
						if err := w.db.Q().Exec(ctx, `INSERT INTO runner_git_actions
							(id, runner_id, repo_id, project_id, issue_id, pr_number, kind, branch, target_branch, expected_head, target_sha, state, not_before, created_at, updated_at)
							VALUES (?, ?, ?, ?, ?, ?, 'follow', ?, 'main', ?, ?, 'sent', 0, ?, ?)`,
							id, w.runner.RunnerID, w.repoID, w.projectID, pr.issueID, pr.number, pr.branch, pr.headSHA, w.repo.BranchHead("main"), now, now); err != nil {
							return err
						}
					}
				}
				return nil
			},
		},
		{
			name:      "rule 2 merge without review or checks",
			wantRule:  ruleMergeNeedsReviewAndGreenCI,
			maxEvents: 3,
			events: []Event{
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
				{Kind: EventMessage, Issue: 0, Agent: 1, From: -1},
				{Kind: EventJobTake},
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done"},
				{Kind: EventReadGit},
			},
			afterStep: func(_ context.Context, w *world, _ int, ev Event) error {
				if ev.Kind == EventJobEnd && len(w.prs) > 0 {
					w.repo.Merge(w.prs[0].number, "squash")
				}
				return nil
			},
		},
		{
			name:      "rule 2 re-handed ended job attempt",
			wantRule:  ruleNoDuplicateRun,
			maxEvents: 4,
			events: []Event{
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventJobTake},
				{Kind: EventJobEnd, Slot: 0, Outcome: "failed"},
				{Kind: EventJobTake},
			},
			afterStep: func(ctx context.Context, w *world, _ int, ev Event) error {
				if ev.Kind == EventJobEnd {
					for ja := range w.endedAttempts {
						return w.db.Q().Exec(ctx, `UPDATE agent_jobs SET state = 'queued', attempt = attempt - 1, handed_at = NULL, handed_seq = 0, ended_at = NULL WHERE id = ? AND attempt = ?`, ja.jobID, ja.attempt)
					}
				}
				return nil
			},
		},
		{
			name:      "rule 3 message lost",
			wantRule:  ruleMessageLost,
			maxEvents: 3,
			events: []Event{
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventJobTake},
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventMessage, Issue: 0, Agent: 0, From: 1},
				{Kind: EventCommit, Mode: "main"},
				{Kind: EventReadGit},
			},
			afterStep: func(ctx context.Context, w *world, _ int, _ Event) error {
				for _, m := range w.sentMessages {
					if !m.resolved {
						return w.db.Q().Exec(ctx, `DELETE FROM agent_job_inputs WHERE id = ?`, m.inputID)
					}
				}
				return nil
			},
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := Scenario{
				Config: Config{
					Seed:       int64(200 + i),
					MergeMode:  "top_agent",
					FollowMode: "never",
					Issues:     1,
					Workers:    1,
					Steps:      len(tc.events),
				},
				Events: tc.events,
			}
			runFn := func(ctx context.Context, cand Scenario) (RunResult, error) {
				res, _, err := runScenarioWith(ctx, cand, false, tc.afterStep)
				return res, err
			}
			origRes, err := runFn(ctx, sc)
			if err != nil {
				t.Fatalf("original run failed: %v", err)
			}
			if origRes.Violation == nil || origRes.Violation.Rule != tc.wantRule {
				t.Fatalf("expected original violation rule %q, got %v", tc.wantRule, origRes.Violation)
			}
			shrunk, attempts, err := Shrink(ctx, sc, origRes, tc.wantRule, runFn)
			if err != nil {
				t.Fatalf("shrink failed: %v", err)
			}
			if shrunk.Violation == nil || shrunk.Violation.Rule != tc.wantRule {
				t.Fatalf("expected shrunk violation rule %q, got %v", tc.wantRule, shrunk.Violation)
			}
			if len(shrunk.Scenario.Events) > tc.maxEvents {
				t.Fatalf("expected <= %d events after shrink, got %d: %+v", tc.maxEvents, len(shrunk.Scenario.Events), shrunk.Scenario.Events)
			}
			// Re-run the shortened scenario from scratch and confirm it fails again.
			replayRes, err := runFn(ctx, shrunk.Scenario)
			if err != nil {
				t.Fatalf("replay shrunk scenario: %v", err)
			}
			if replayRes.Violation == nil || replayRes.Violation.Rule != tc.wantRule {
				t.Fatalf("shortened scenario did not reproduce %q: %v", tc.wantRule, replayRes.Violation)
			}
			snippet := FormatGoTest(shrunk.Scenario, shrunk.Violation)
			if _, err := parser.ParseFile(token.NewFileSet(), "replay_test.go", "package main\n\n"+snippet, 0); err != nil {
				t.Fatalf("FormatGoTest produced invalid Go:\n%s\nerr: %v", snippet, err)
			}
			t.Logf("%s: shortened %d -> %d events (%d attempts): %s", tc.name, len(sc.Events), len(shrunk.Scenario.Events), attempts, shrunk.Violation)
		})
	}
}

func TestNewEvents(t *testing.T) {
	ctx := t.Context()
	events := []Event{
		{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
		{Kind: EventServerCrash, After: 0},
		{Kind: EventServerCrash, Target: "job_take", After: 1},
		{Kind: EventRunnerCrash, Mode: "hard_poll"},
		{Kind: EventJobTake, Mode: "drop_ack"},
		{Kind: EventRunnerCrash, Mode: "push_then_crash"},
		{Kind: EventRunnerCrash, Mode: "hard_poll"},
		{Kind: EventJobTake},
		{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done", Mode: "delay"},
		{Kind: EventLateAnswer, Slot: 0},
		{Kind: EventDupAnswer, Slot: 0},
		{Kind: EventLimit, Mode: "runner_max_jobs", Slot: 0},
		{Kind: EventLimit, Mode: "project_at_once", Slot: 0},
		{Kind: EventLimit, Mode: "day_tokens", Agent: 1},
		{Kind: EventLimit, Mode: "month_tokens"},
		{Kind: EventLimit, Mode: "clear_limits"},
		{Kind: EventLimit, Mode: "github_fail", Slot: 0},
		{Kind: EventLimit, Mode: "github_limit", Minutes: 5},
		{Kind: EventLimit, Mode: "late_pulls", Slot: 1},
		{Kind: EventPerson, Mode: "pause_runner"},
		{Kind: EventPerson, Mode: "resume_runner"},
		{Kind: EventPerson, Mode: "pause_agent", Agent: 1},
		{Kind: EventPerson, Mode: "resume_agent_start", Agent: 1},
		{Kind: EventPerson, Mode: "stop_issue", Issue: 0},
		{Kind: EventPerson, Mode: "take_over", Issue: 0},
		{Kind: EventPerson, Mode: "hand_back", Issue: 0, Agent: 1},
		{Kind: EventPerson, Mode: "close_issue", Issue: 0},
		{Kind: EventPerson, Mode: "reopen_issue", Issue: 0},
		{Kind: EventAssign, Issue: 1, Agent: 1, From: -1},
		{Kind: EventJobTake},
		{Kind: EventLimit, Mode: "runner_limit", Minutes: 5},
		{Kind: EventTimePasses, Minutes: 6},
		{Kind: EventJobTake},
		{Kind: EventLimit, Mode: "signed_out"},
		{Kind: EventLimit, Mode: "signed_in"},
		{Kind: EventJobTake, Mode: "lost"},
		{Kind: EventRunnerCrash, Mode: "hard_poll"},
		{Kind: EventJobTake},
		{Kind: EventPerson, Mode: "stop_job", Slot: 0},
		{Kind: EventJobTake},
	}
	sc := Scenario{
		Config: Config{Seed: 300, MergeMode: "top_agent", FollowMode: "never", Issues: 2, Workers: 1, Steps: len(events)},
		Events: events,
	}
	first, firstTables, err := runScenario(ctx, sc, true)
	if err != nil {
		t.Fatalf("new events run failed: %v", err)
	}
	if first.Violation != nil {
		t.Fatalf("new events run violated rule: %v\nrecords: %+v", first.Violation, first.Records)
	}
	if first.EventsRun != len(events) {
		t.Fatalf("expected %d events run, got %d", len(events), first.EventsRun)
	}
	expectStep := func(idx int, wantRes string, wantSubs ...string) {
		t.Helper()
		rec := first.Records[idx]
		if rec.Result != wantRes {
			t.Errorf("step %d (%s mode=%q target=%q): got result %q (%s), want %q",
				idx, rec.Event.Kind, rec.Event.Mode, rec.Event.Target, rec.Result, rec.Detail, wantRes)
		}
		for _, sub := range wantSubs {
			if !strings.Contains(rec.Detail, sub) {
				t.Errorf("step %d (%s mode=%q target=%q): detail %q missing %q",
					idx, rec.Event.Kind, rec.Event.Mode, rec.Event.Target, rec.Detail, sub)
			}
		}
	}
	expectStep(0, "ok")
	expectStep(1, "ok", "restart")
	expectStep(2, "ok", "target=job_take", "crashed=true")
	expectStep(3, "ok", "mode=hard_poll")
	expectStep(4, "ok")
	expectStep(5, "ok", "mode=push_then_crash", "pushed=")
	expectStep(6, "ok", "mode=hard_poll")
	expectStep(7, "ok", "job=")
	expectStep(8, "ok", "delayed")
	expectStep(9, "ok", "end:")
	expectStep(10, "err:replaced", "poll")
	expectStep(11, "ok", "mode=runner_max_jobs")
	expectStep(12, "ok", "mode=project_at_once")
	expectStep(13, "ok", "mode=day_tokens")
	expectStep(14, "ok", "mode=month_tokens")
	expectStep(15, "ok", "mode=clear_limits")
	expectStep(16, "ok", "mode=github_fail")
	expectStep(17, "ok", "mode=github_limit")
	expectStep(18, "ok", "mode=late_pulls")
	expectStep(19, "ok", "mode=pause_runner")
	expectStep(20, "ok", "mode=resume_runner")
	expectStep(21, "ok", "mode=pause_agent")
	expectStep(22, "ok", "mode=resume_agent_start")
	expectStep(23, "ok", "mode=stop_issue")
	expectStep(24, "ok", "mode=take_over")
	expectStep(25, "ok", "mode=hand_back")
	expectStep(26, "ok", "mode=close_issue")
	expectStep(27, "ok", "mode=reopen_issue")
	expectStep(28, "ok")
	expectStep(29, "ok", "job=")
	expectStep(30, "ok", "mode=runner_limit")
	expectStep(31, "ok")
	expectStep(32, "ok", "job=")
	expectStep(33, "ok", "mode=signed_out")
	expectStep(34, "ok", "mode=signed_in")
	expectStep(35, "ok", "lost jobs=1")
	expectStep(36, "ok", "mode=hard_poll")
	expectStep(37, "ok", "job=")
	expectStep(38, "ok", "mode=stop_job")
	expectStep(39, "ok", "stop=1")

	// Same scenario must remain repeatable even with server/runner crashes and lost/dup/late answers.
	second, secondTables, err := runScenario(ctx, sc, true)
	if err != nil {
		t.Fatalf("second new events run failed: %v", err)
	}
	if second.Violation != nil {
		t.Fatalf("second new events run violated rule: %v", second.Violation)
	}
	if second.EventsRun != len(events) {
		t.Fatalf("second run: expected %d events run, got %d", len(events), second.EventsRun)
	}
	assertIdenticalRuns(t, first, firstTables, second, secondTables)
}

func TestTalkAnswerAndMessageRuleEdgeCases(t *testing.T) {
	ctx := t.Context()

	t.Run("talk_answer reply is tracked without false alarm", func(t *testing.T) {
		simMu.Lock()
		defer simMu.Unlock()
		w, err := newWorld(ctx, normalizeConfig(Config{Seed: 501, MergeMode: "top_agent", FollowMode: "never", Issues: 1, Workers: 1}))
		if err != nil {
			t.Fatal(err)
		}
		defer w.close()

		steps := []Event{
			{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
			{Kind: EventJobTake},
			{Kind: EventJobEnd, Slot: 0, Outcome: "failed"},
			{Kind: EventTimePasses, Minutes: 60}, // wakes lead in a project talk job
			{Kind: EventJobTake},
			{Kind: EventMessage, Issue: 0, Agent: 1, From: 0}, // lead asks worker 1 from its talk job
			{Kind: EventJobTake},
			{Kind: EventMessage, Issue: 0, Agent: 0, From: 1}, // worker 1 answers lead -> talk_answer
		}
		for i, ev := range steps {
			rec, err := w.step(ctx, i, ev)
			if err != nil {
				t.Fatalf("step %d (%s): %v", i, ev.Kind, err)
			}
			if rec.Result != "ok" {
				t.Fatalf("step %d (%s): %s (%s)", i, ev.Kind, rec.Result, rec.Detail)
			}
			viol, err := w.checkAllRules(ctx, i)
			if err != nil {
				t.Fatalf("check rules step %d: %v", i, err)
			}
			if viol != nil {
				t.Fatalf("step %d (%s) violated rule: %v", i, ev.Kind, viol)
			}
		}
		var foundTalkAnswer bool
		for _, m := range w.sentMessages {
			if m.inputKind == "talk_answer" {
				foundTalkAnswer = true
				if m.commentID == "" {
					t.Fatalf("expected talk_answer sentMessage to have commentID, got %+v", m)
				}
			}
		}
		if !foundTalkAnswer {
			t.Fatalf("expected a tracked talk_answer message, got %+v", w.sentMessages)
		}
	})

	t.Run("crash during message and unrelated comment still fail rule 3", func(t *testing.T) {
		simMu.Lock()
		defer simMu.Unlock()
		w, err := newWorld(ctx, normalizeConfig(Config{Seed: 502, MergeMode: "top_agent", FollowMode: "never", Issues: 1, Workers: 1}))
		if err != nil {
			t.Fatal(err)
		}
		defer w.close()

		for i, ev := range []Event{
			{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
			{Kind: EventJobTake},
		} {
			if _, err := w.step(ctx, i, ev); err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
		}
		// Find the first write count that persists the agent_job_inputs row before crashing.
		var crashedAt int
		for after := 1; after <= 12; after++ {
			rec, err := w.step(ctx, 2, Event{Kind: EventServerCrash, Target: "message", After: after, Issue: 0, Agent: 0, From: 1})
			if err != nil {
				t.Fatalf("crash after=%d: %v", after, err)
			}
			if len(w.sentMessages) > 0 {
				crashedAt = after
				t.Logf("message crash captured input at after=%d (%s)", after, rec.Detail)
				break
			}
		}
		if crashedAt == 0 || len(w.sentMessages) == 0 {
			t.Fatalf("expected server_crash target=message to capture a committed message input")
		}
		m := w.sentMessages[0]
		if m.commentID == "" {
			t.Fatalf("expected crash-captured message to record commentID, got %+v", m)
		}
		if err := w.db.Q().Exec(ctx, `DELETE FROM agent_job_inputs WHERE id = ?`, m.inputID); err != nil {
			t.Fatal(err)
		}
		// Add an unrelated comment input on the sender's job mentioning the issue key and "unread".
		if err := w.db.Q().Exec(ctx, `INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES ('unrelated-cmt', ?, 'comment', ?, ?)`,
			w.running[0].ID, "unrelated unread note on "+m.issueKey, w.fake.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		viol, err := w.checkMessages(ctx, 3)
		if err != nil {
			t.Fatal(err)
		}
		if viol == nil || viol.Rule != ruleMessageLost {
			t.Fatalf("expected message_lost after crash and unrelated comment, got %v", viol)
		}
		// Even with an empty commentID, LIKE '%%' must never match unrelated inputs.
		w.sentMessages[0].commentID = ""
		heard, err := w.senderHeardWhy(ctx, w.sentMessages[0])
		if err != nil {
			t.Fatal(err)
		}
		if heard {
			t.Fatalf("expected senderHeardWhy to return false when commentID is empty and comment is unrelated")
		}
	})

	t.Run("unrelated limit, unread, and stopped notices do not hide lost message", func(t *testing.T) {
		simMu.Lock()
		defer simMu.Unlock()
		w, err := newWorld(ctx, normalizeConfig(Config{Seed: 503, MergeMode: "top_agent", FollowMode: "never", Issues: 1, Workers: 2}))
		if err != nil {
			t.Fatal(err)
		}
		defer w.close()

		steps := []Event{
			{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
			{Kind: EventJobTake},
			{Kind: EventMessage, Issue: 0, Agent: 2, From: 1},
		}
		for i, ev := range steps {
			rec, err := w.step(ctx, i, ev)
			if err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
			if rec.Result != "ok" {
				t.Fatalf("step %d: %s (%s)", i, rec.Result, rec.Detail)
			}
		}
		if len(w.sentMessages) != 1 {
			t.Fatalf("expected 1 tracked agent message, got %+v", w.sentMessages)
		}
		m := w.sentMessages[0]
		now := w.fake.Now().UnixMilli()
		if err := w.db.Q().Exec(ctx, `DELETE FROM agent_job_inputs WHERE id = ?`, m.inputID); err != nil {
			t.Fatal(err)
		}
		// Unrelated message_limit notice mentioning the issue key.
		if err := w.db.Q().Exec(ctx, `INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES ('lim-1', ?, 'message_limit', ?, ?)`,
			w.running[0].ID, "Message limit reached on "+m.issueKey+" (20 per hour). Further agent messages are blocked for now.", now); err != nil {
			t.Fatal(err)
		}
		// Unrelated comment mentioning "unread" and the issue key.
		if err := w.db.Q().Exec(ctx, `INSERT INTO agent_job_inputs (id, job_id, kind, body, created_at) VALUES ('cmt-1', ?, 'comment', ?, ?)`,
			w.running[0].ID, "Earlier unread message on "+m.issueKey, now); err != nil {
			t.Fatal(err)
		}
		// Unrelated agent.stopped notification for a different agent on the same issue.
		if err := w.db.Q().Exec(ctx, `INSERT INTO events (id, workspace_id, project_id, issue_id, actor_id, via, kind, field, new_value, created_at)
			VALUES ('ev-stop-other', ?, ?, ?, ?, 'system', 'agent.stopped', '', ?, ?)`,
			w.wsID, w.projectID, m.issueID, w.owner.UserID, w.agents[0].id, now); err != nil {
			t.Fatal(err)
		}
		if err := w.db.Q().Exec(ctx, `INSERT INTO notifications (id, user_id, event_id, topic, mail_waits, created_at)
			VALUES ('notif-stop-other', ?, 'ev-stop-other', 'agent.stopped', FALSE, ?)`,
			m.fromAgentID, now); err != nil {
			t.Fatal(err)
		}
		viol, err := w.checkMessages(ctx, 4)
		if err != nil {
			t.Fatal(err)
		}
		if viol == nil || viol.Rule != ruleMessageLost {
			t.Fatalf("expected unrelated notices not to hide lost message, got %v", viol)
		}
	})

	t.Run("person comment input is tracked by rule 3", func(t *testing.T) {
		simMu.Lock()
		defer simMu.Unlock()
		w, err := newWorld(ctx, normalizeConfig(Config{Seed: 504, MergeMode: "top_agent", FollowMode: "never", Issues: 1, Workers: 1}))
		if err != nil {
			t.Fatal(err)
		}
		defer w.close()

		for i, ev := range []Event{
			{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
			{Kind: EventJobTake},
			{Kind: EventMessage, Issue: 0, From: -1},
		} {
			rec, err := w.step(ctx, i, ev)
			if err != nil {
				t.Fatalf("step %d: %v", i, err)
			}
			if rec.Result != "ok" {
				t.Fatalf("step %d: %s (%s)", i, rec.Result, rec.Detail)
			}
		}
		if len(w.sentMessages) != 1 || !w.sentMessages[0].fromHuman || w.sentMessages[0].inputKind != "comment" {
			t.Fatalf("expected tracked human comment input, got %+v", w.sentMessages)
		}
		if err := w.db.Q().Exec(ctx, `DELETE FROM agent_job_inputs WHERE id = ?`, w.sentMessages[0].inputID); err != nil {
			t.Fatal(err)
		}
		viol, err := w.checkMessages(ctx, 3)
		if err != nil {
			t.Fatal(err)
		}
		if viol == nil || viol.Rule != ruleMessageLost {
			t.Fatalf("expected message_lost for deleted person comment input, got %v", viol)
		}
	})
}

func TestPushThenCrashMovesPullHead(t *testing.T) {
	ctx := t.Context()
	simMu.Lock()
	defer simMu.Unlock()
	w, err := newWorld(ctx, normalizeConfig(Config{Seed: 505, MergeMode: "top_agent", FollowMode: "never", Issues: 1, Workers: 1}))
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()

	steps := []Event{
		{Kind: EventAssign, Issue: 0, Agent: 1, From: -1},
		{Kind: EventJobTake},
		{Kind: EventJobEnd, Slot: 0, WithPR: true, Outcome: "done"},
		{Kind: EventChecksGreen, Slot: 0},
		{Kind: EventReadGit},
		{Kind: EventJobTake},
		{Kind: EventVerdict, Slot: 0, Verdict: "changes"},
		{Kind: EventReadGit},
		{Kind: EventJobTake},
	}
	for i, ev := range steps {
		rec, err := w.step(ctx, i, ev)
		if err != nil {
			t.Fatalf("step %d (%s): %v", i, ev.Kind, err)
		}
		if rec.Result != "ok" {
			t.Fatalf("step %d (%s): %s (%s)", i, ev.Kind, rec.Result, rec.Detail)
		}
	}
	if len(w.prs) != 1 {
		t.Fatalf("expected 1 PR, got %d", len(w.prs))
	}
	pr := w.prs[0]
	oldHead := pr.headSHA
	rec, err := w.step(ctx, len(steps), Event{Kind: EventRunnerCrash, Mode: "push_then_crash", Slot: 0})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Result != "ok" || !strings.Contains(rec.Detail, "pushed=") {
		t.Fatalf("expected push_then_crash to push, got %+v", rec)
	}
	branchHead := w.repo.BranchHead(pr.branch)
	pullHead := w.repo.PullHead(pr.number)
	if branchHead == oldHead {
		t.Fatalf("expected branch head to move past %s", oldHead)
	}
	if pullHead != branchHead || pr.headSHA != branchHead {
		t.Fatalf("expected pull head (%s) and pr.headSHA (%s) to match branch head (%s)", pullHead, pr.headSHA, branchHead)
	}
	// If merged on that moved head without new checks/review, rule 2 catches it.
	w.repo.Merge(pr.number, "squash")
	viol, err := w.checkMergeRule(ctx, len(steps)+1)
	if err != nil {
		t.Fatal(err)
	}
	if viol == nil || viol.Rule != ruleMergeNeedsReviewAndGreenCI {
		t.Fatalf("expected merge rule violation on unreported push head, got %v", viol)
	}
}

func TestSimPostgres(t *testing.T) {
	if strings.TrimSpace(os.Getenv("KURA_TEST_POSTGRES_URL")) == "" {
		t.Skip("KURA_TEST_POSTGRES_URL is not set")
	}
	ctx := t.Context()

	t.Run("fixed merge repeatable", func(t *testing.T) {
		sc := shortMergeScenario(11, "top_agent", "never")
		sc.Config.Dialect = dialectPostgres
		first, firstTables, err := runScenario(ctx, sc, true)
		if err != nil {
			t.Fatalf("postgres first run: %v", err)
		}
		if first.Violation != nil {
			t.Fatalf("postgres first run violated rule: %v", first.Violation)
		}
		if first.Merges == 0 {
			t.Fatalf("expected at least one merge on postgres")
		}
		second, secondTables, err := runScenario(ctx, sc, true)
		if err != nil {
			t.Fatalf("postgres second run: %v", err)
		}
		assertIdenticalRuns(t, first, firstTables, second, secondTables)
	})

	t.Run("random seeds", func(t *testing.T) {
		for _, seed := range []int64{1, 2} {
			res, err := RunSeed(ctx, Config{Seed: seed, Dialect: dialectPostgres, Issues: 2, Workers: 2, Steps: 25})
			if err != nil {
				t.Fatalf("postgres seed %d: %v", seed, err)
			}
			if res.Violation != nil {
				t.Fatalf("postgres seed %d violated rule: %s\n%s", seed, res.Violation, FormatGoTest(res.Scenario, res.Violation))
			}
		}
	})
}

func TestLongSeedRuns(t *testing.T) {
	if os.Getenv("KURA_SIM_LONG") == "" {
		t.Skip("set KURA_SIM_LONG=1 to run long seed sweeps")
	}
	ctx := t.Context()

	t.Run("seed 7 repeatable", func(t *testing.T) {
		sc := Generate(Config{Seed: 7, MergeMode: "top_agent", FollowMode: "never", Issues: 3, Workers: 2, Steps: 200})
		first, firstTables, err := runScenario(ctx, sc, true)
		if err != nil {
			t.Fatalf("first run: %v", err)
		}
		if first.Violation != nil {
			t.Logf("seed 7 violation: %s", first.Violation)
		}
		second, secondTables, err := runScenario(ctx, sc, true)
		if err != nil {
			t.Fatalf("second run: %v", err)
		}
		assertIdenticalRuns(t, first, firstTables, second, secondTables)
	})

	t.Run("different seeds differ", func(t *testing.T) {
		base := Config{Issues: 3, Workers: 2, Steps: 40}
		seenEvents := map[string]int64{}
		seenHashes := map[string]int64{}
		for _, seed := range []int64{1, 2, 3} {
			cfg := base
			cfg.Seed = seed
			res, err := RunSeed(ctx, cfg)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			var b strings.Builder
			for _, r := range res.Records {
				b.WriteString(string(r.Event.Kind))
				b.WriteByte(',')
				b.WriteString(r.Result)
				b.WriteByte(';')
			}
			sig := b.String()
			if prev, dup := seenEvents[sig]; dup {
				t.Fatalf("seed %d produced identical event trace to seed %d", seed, prev)
			}
			seenEvents[sig] = seed
			if prev, dup := seenHashes[res.FullHash]; dup {
				t.Fatalf("seed %d produced identical db hash to seed %d", seed, prev)
			}
			seenHashes[res.FullHash] = seed
		}
	})

	t.Run("seed sweep", func(t *testing.T) {
		count := 30
		if raw := os.Getenv("KURA_SIM_SEEDS"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				count = n
			}
		}
		steps := 100
		if raw := os.Getenv("KURA_SIM_STEPS"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				steps = n
			}
		}
		byRule := map[string]int{}
		clean := 0
		for seed := int64(1); seed <= int64(count); seed++ {
			res, err := RunSeed(ctx, Config{Seed: seed, Issues: 3, Workers: 2, Steps: steps})
			if err != nil {
				t.Fatalf("seed %d error: %v", seed, err)
			}
			if res.Violation == nil {
				clean++
				continue
			}
			byRule[res.Violation.Rule]++
			shrunk, attempts, sErr := Shrink(ctx, res.Scenario, res, res.Violation.Rule, RunScenario)
			if sErr != nil {
				t.Logf("seed %d FAIL (%s), shrink err=%v", seed, res.Violation, sErr)
				continue
			}
			t.Logf("seed %d FAIL -> shortened %d->%d (%d attempts): %s\n%s",
				seed, res.EventsRun, len(shrunk.Scenario.Events), attempts, shrunk.Violation, FormatGoTest(shrunk.Scenario, shrunk.Violation))
		}
		t.Logf("sweep summary: seeds=%d steps=%d clean=%d violations=%v", count, steps, clean, byRule)
	})
}
