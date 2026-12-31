package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/github"
	"github.com/emresimseeek/kura/internal/service"
)

func TestSameSeedRepeatable(t *testing.T) {
	ctx := t.Context()
	cfg := Config{Seed: 7, MergeMode: "top_agent", FollowMode: "never", Issues: 3, Workers: 2, Steps: 200}

	sc := Generate(cfg)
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
		t.Fatalf("db hash differs for same seed:\n  first:  full=%s portable=%s\n  second: full=%s portable=%s",
			first.FullHash, first.PortableHash, second.FullHash, second.PortableHash)
	}

	replayed, err := RunScenario(ctx, first.Scenario)
	if err != nil {
		t.Fatalf("replay run: %v", err)
	}
	if !slices.Equal(first.Records, replayed.Records) {
		t.Fatalf("replayed records differ from seed run")
	}
	if first.FullHash != replayed.FullHash || first.PortableHash != replayed.PortableHash {
		t.Fatalf("replayed db hash differs from seed run")
	}
}

func TestDifferentSeedsDiffer(t *testing.T) {
	ctx := t.Context()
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
}

func TestFixedShortRun(t *testing.T) {
	ctx := t.Context()
	var totalEvents, totalMerges int
	for _, seed := range []int64{1, 2} {
		res, err := RunSeed(ctx, Config{Seed: seed, Issues: 3, Workers: 2, Steps: 100})
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		if res.Violation != nil {
			t.Fatalf("seed %d violated rule: %v", seed, res.Violation)
		}
		totalEvents += res.EventsRun
		totalMerges += res.Merges
	}
	t.Logf("fixed short run: events=%d merges=%d", totalEvents, totalMerges)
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
