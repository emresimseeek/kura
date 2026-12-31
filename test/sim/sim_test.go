package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/service"
)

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
				MergeMode:  o.mergeMode,
				FollowMode: o.followMode,
				Issues:     o.issues,
				Workers:    o.workers,
				Steps:      o.steps,
			})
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
		res, det, err := w.doJobTake(ctx)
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
			t.Fatalf("first run violated rule: %v", first.Violation)
		}
		if first.Merges == 0 {
			t.Fatalf("expected seed 7 to merge at least one PR")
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
			if res.Violation != nil {
				t.Fatalf("seed %d violated rule: %v", seed, res.Violation)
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
}
