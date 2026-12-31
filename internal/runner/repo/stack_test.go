package repo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCommitPush(t *testing.T, work, bare, branch, file, content, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(work, file), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, work, "add", file)
	runPlainGit(t, work, "commit", "-m", msg)
	runPlainGit(t, work, "push", bare, "HEAD:refs/heads/"+branch)
	return strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/"+branch))
}

func TestStackFollowAndRetargetModes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		mergeMode    string // "merge", "squash", "rebase"
		deleteLower  bool
		squashExtra  bool
		wantConflict bool
	}{
		{name: "merge commit", mergeMode: "merge", deleteLower: true},
		{name: "squash merge", mergeMode: "squash", deleteLower: true, squashExtra: true},
		{name: "rebase merge", mergeMode: "rebase", deleteLower: true},
		{name: "squash conflict", mergeMode: "squash", deleteLower: true, wantConflict: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const tok = "ghs_stack_tok"
			ctx := context.Background()
			srv := newGitHTTPServer(t, tok)
			bare, _ := srv.createRepo(t, "acme/stack", "main")
			m := newTestManager(t)

			work := t.TempDir()
			runPlainGit(t, "", "clone", "--branch", "main", bare, work)
			runPlainGit(t, work, "config", "user.name", "Dev")
			runPlainGit(t, work, "config", "user.email", "dev@example.test")

			// Base commit on main.
			writeCommitPush(t, work, bare, "main", "base.txt", "base\n", "base")

			// Lower PR branch kura/kur-1.
			runPlainGit(t, work, "checkout", "-b", "kura/kur-1")
			lower1 := writeCommitPush(t, work, bare, "kura/kur-1", "lower.txt", "lower-v1\n", "lower v1")

			// Upper PR branch kura/kur-2 starts from lower1 via Prepare(BaseBranch).
			prep, err := m.Prepare(ctx, PrepareRequest{
				RepoName:      "acme/stack",
				CloneURL:      srv.url("acme/stack"),
				DefaultBranch: "main",
				BaseBranch:    "kura/kur-1",
				Branch:        "kura/kur-2",
				IssueKey:      "KUR-2",
				ReadToken:     tok,
			})
			if err != nil {
				t.Fatalf("Prepare stacked failed: %v", err)
			}
			if prep.BaseOID != lower1 {
				t.Fatalf("expected BaseOID=%s (lower1), got %s", lower1, prep.BaseOID)
			}
			if err := os.WriteFile(filepath.Join(prep.WorktreeDir, "upper.txt"), []byte("upper\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			com, err := m.CommitTurn(ctx, CommitRequest{
				RepoName:      "acme/stack",
				DefaultBranch: "main",
				Branch:        "kura/kur-2",
				IssueKey:      "KUR-2",
				Message:       "upper change",
			})
			if err != nil || !com.Committed {
				t.Fatalf("CommitTurn failed: %v", err)
			}
			pushRes, err := m.Push(ctx, PushRequest{
				RepoName:      "acme/stack",
				CloneURL:      srv.url("acme/stack"),
				DefaultBranch: "main",
				Branch:        "kura/kur-2",
				IssueKey:      "KUR-2",
				BaseOID:       prep.BaseOID,
				PushToken:     tok,
			})
			if err != nil || !pushRes.Pushed {
				t.Fatalf("Push failed: %+v err=%v", pushRes, err)
			}

			// New commit below on kura/kur-1; upper follows it cleanly.
			lower2 := writeCommitPush(t, work, bare, "kura/kur-1", "lower2.txt", "lower-v2\n", "lower v2")
			followRes, err := m.FollowMerge(ctx, FollowRequest{
				RepoName:      "acme/stack",
				CloneURL:      srv.url("acme/stack"),
				DefaultBranch: "main",
				TargetBranch:  "kura/kur-1",
				Branch:        "kura/kur-2",
				IssueKey:      "KUR-2",
				ExpectedHead:  pushRes.HeadOID,
				ReadToken:     tok,
				GetPushAccess: func(context.Context) (PushAccess, error) { return PushAccess{Token: tok}, nil },
			})
			if err != nil || followRes.Status != "merged" || followRes.TargetOID != lower2 {
				t.Fatalf("FollowMerge lower failed: %+v err=%v", followRes, err)
			}

			// Simulate merging kura/kur-1 into main using mergeMode.
			runPlainGit(t, work, "checkout", "main")
			switch tc.mergeMode {
			case "merge":
				runPlainGit(t, work, "merge", "--no-ff", "kura/kur-1", "-m", "merge lower")
			case "squash":
				if tc.wantConflict {
					writeCommitPush(t, work, bare, "main", "upper.txt", "conflicting on main\n", "main conflict")
				}
				runPlainGit(t, work, "merge", "--squash", "kura/kur-1")
				if tc.squashExtra {
					if err := os.WriteFile(filepath.Join(work, "lower.txt"), []byte("lower-v1-edited-in-squash\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					runPlainGit(t, work, "add", "lower.txt")
				}
				runPlainGit(t, work, "commit", "-m", "squash lower")
			case "rebase":
				// Advance main first so rebase creates brand-new commit SHAs.
				writeCommitPush(t, work, bare, "main", "main-moved.txt", "moved\n", "main moved")
				runPlainGit(t, work, "checkout", "-b", "rebased-lower", "kura/kur-1")
				runPlainGit(t, work, "rebase", "main")
				runPlainGit(t, work, "checkout", "main")
				runPlainGit(t, work, "merge", "--ff-only", "rebased-lower")
			}
			runPlainGit(t, work, "push", bare, "HEAD:refs/heads/main")
			mainHead := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

			if tc.deleteLower {
				runPlainGit(t, bare, "update-ref", "-d", "refs/heads/kura/kur-1")
			}

			var squashBases []SquashBase
			if tc.mergeMode == "squash" {
				squashBases = []SquashBase{{PRNumber: 1, HeadSHA: lower2, SquashSHA: mainHead}}
			}
			retRes, err := m.FollowMerge(ctx, FollowRequest{
				RepoName:      "acme/stack",
				CloneURL:      srv.url("acme/stack"),
				DefaultBranch: "main",
				Branch:        "kura/kur-2",
				IssueKey:      "KUR-2",
				ExpectedHead:  followRes.HeadOID,
				SquashBases:   squashBases,
				ReadToken:     tok,
				GetPushAccess: func(context.Context) (PushAccess, error) {
					if tc.wantConflict {
						t.Fatal("push token must not be requested on conflict")
					}
					return PushAccess{Token: tok}, nil
				},
			})
			if err != nil {
				t.Fatalf("FollowMerge failed: %v", err)
			}
			if tc.wantConflict {
				if retRes.Status != "conflict" || len(retRes.ConflictFiles) == 0 {
					t.Fatalf("expected conflict, got %+v", retRes)
				}
				return
			}
			if retRes.Status != "merged" || retRes.TargetOID != mainHead {
				t.Fatalf("expected merged onto %s, got %+v", mainHead, retRes)
			}

			// Verify diff main..retargeted contains ONLY upper.txt (upper's own changes).
			diff := strings.TrimSpace(runPlainGit(t, bare, "diff", "--name-only", mainHead, retRes.HeadOID))
			if diff != "upper.txt" {
				t.Fatalf("expected only upper.txt left in diff after %s retarget, got %q", tc.mergeMode, diff)
			}
		})
	}
}

func TestStackThreeSteps(t *testing.T) {
	t.Parallel()
	const tok = "ghs_stack3_tok"
	ctx := context.Background()
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/stack3", "main")
	m := newTestManager(t)

	work := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, work)
	runPlainGit(t, work, "config", "user.name", "Dev")
	runPlainGit(t, work, "config", "user.email", "dev@example.test")
	writeCommitPush(t, work, bare, "main", "base.txt", "base\n", "base")

	runPlainGit(t, work, "checkout", "-b", "kura/kur-1")
	s1 := writeCommitPush(t, work, bare, "kura/kur-1", "a.txt", "a\n", "step 1")
	runPlainGit(t, work, "checkout", "-b", "kura/kur-2")
	s2 := writeCommitPush(t, work, bare, "kura/kur-2", "b.txt", "b\n", "step 2")
	runPlainGit(t, work, "checkout", "-b", "kura/kur-3")
	s3 := writeCommitPush(t, work, bare, "kura/kur-3", "c.txt", "c\n", "step 3")

	// Squash step 1 into main and delete its branch.
	runPlainGit(t, work, "checkout", "main")
	runPlainGit(t, work, "merge", "--squash", "kura/kur-1")
	runPlainGit(t, work, "commit", "-m", "squash step 1")
	runPlainGit(t, work, "push", bare, "HEAD:refs/heads/main")
	mainHead := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))
	runPlainGit(t, bare, "update-ref", "-d", "refs/heads/kura/kur-1")

	// Retarget step 2 onto main; then step 3 follows step 2.
	r2, err := m.FollowMerge(ctx, FollowRequest{
		RepoName: "acme/stack3", CloneURL: srv.url("acme/stack3"), DefaultBranch: "main",
		Branch: "kura/kur-2", IssueKey: "KUR-2", ExpectedHead: s2,
		SquashBases:   []SquashBase{{PRNumber: 1, HeadSHA: s1, SquashSHA: mainHead}},
		ReadToken:     tok,
		GetPushAccess: func(context.Context) (PushAccess, error) { return PushAccess{Token: tok}, nil },
	})
	if err != nil || r2.Status != "merged" {
		t.Fatalf("step 2 retarget failed: %+v err=%v", r2, err)
	}
	if d := strings.TrimSpace(runPlainGit(t, bare, "diff", "--name-only", mainHead, r2.HeadOID)); d != "b.txt" {
		t.Fatalf("expected step 2 diff b.txt, got %q", d)
	}
	f3, err := m.FollowMerge(ctx, FollowRequest{
		RepoName: "acme/stack3", CloneURL: srv.url("acme/stack3"), DefaultBranch: "main",
		TargetBranch: "kura/kur-2", Branch: "kura/kur-3", IssueKey: "KUR-3", ExpectedHead: s3, ReadToken: tok,
		GetPushAccess: func(context.Context) (PushAccess, error) { return PushAccess{Token: tok}, nil },
	})
	if err != nil || f3.Status != "merged" {
		t.Fatalf("step 3 follow failed: %+v err=%v", f3, err)
	}
	if d := strings.TrimSpace(runPlainGit(t, bare, "diff", "--name-only", r2.HeadOID, f3.HeadOID)); d != "c.txt" {
		t.Fatalf("expected step 3 diff c.txt, got %q", d)
	}
}
