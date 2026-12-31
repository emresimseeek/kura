package repo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFollowMergeCleanAndConflict(t *testing.T) {
	t.Parallel()
	const tok = "ghs_follow_tok"
	ctx := context.Background()
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/follow", "main")
	m := newTestManager(t)

	// Create branch kura/kur-10 with its own file change.
	work := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, work)
	runPlainGit(t, work, "config", "user.name", "Author")
	runPlainGit(t, work, "config", "user.email", "author@example.test")
	runPlainGit(t, work, "checkout", "-b", "kura/kur-10")
	if err := os.WriteFile(filepath.Join(work, "feature.txt"), []byte("feature\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, work, "add", "feature.txt")
	runPlainGit(t, work, "commit", "-m", "feature work")
	runPlainGit(t, work, "push", bare, "HEAD:refs/heads/kura/kur-10")
	branchHead := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-10"))

	// Advance main on a non-overlapping file.
	runPlainGit(t, work, "checkout", "main")
	if err := os.WriteFile(filepath.Join(work, "other.txt"), []byte("other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, work, "add", "other.txt")
	runPlainGit(t, work, "commit", "-m", "main moves")
	runPlainGit(t, work, "push", bare, "HEAD:refs/heads/main")
	mainHead := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

	gotPush := false
	res, err := m.FollowMerge(ctx, FollowRequest{
		RepoName:      "acme/follow",
		CloneURL:      srv.url("acme/follow"),
		DefaultBranch: "main",
		TargetBranch:  "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		ExpectedHead:  branchHead,
		AuthorName:    "Bot",
		AuthorEmail:   "bot@example.invalid",
		ReadToken:     tok,
		GetPushAccess: func(context.Context) (PushAccess, error) {
			gotPush = true
			return PushAccess{Token: tok}, nil
		},
	})
	if err != nil {
		t.Fatalf("FollowMerge clean failed: %v", err)
	}
	if res.Status != "merged" || !gotPush || res.HeadOID == "" || res.TargetOID != mainHead {
		t.Fatalf("unexpected clean result: %+v gotPush=%v", res, gotPush)
	}
	parents := strings.Fields(strings.TrimSpace(runPlainGit(t, bare, "show", "--no-patch", "--format=%P", res.HeadOID)))
	if len(parents) != 2 || parents[0] != branchHead || parents[1] != mainHead {
		t.Fatalf("expected 2-parent merge commit (%s, %s), got %v", branchHead, mainHead, parents)
	}

	// Calling again when already up to date does not request a push token.
	gotPush = false
	res2, err := m.FollowMerge(ctx, FollowRequest{
		RepoName:      "acme/follow",
		CloneURL:      srv.url("acme/follow"),
		DefaultBranch: "main",
		TargetBranch:  "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		ExpectedHead:  res.HeadOID,
		ReadToken:     tok,
		GetPushAccess: func(context.Context) (PushAccess, error) {
			gotPush = true
			return PushAccess{Token: tok}, nil
		},
	})
	if err != nil || res2.Status != "up_to_date" || gotPush {
		t.Fatalf("expected up_to_date without push, got %+v err=%v gotPush=%v", res2, err, gotPush)
	}

	// Remote moved guard: ExpectedHead mismatch refuses to push.
	resMoved, err := m.FollowMerge(ctx, FollowRequest{
		RepoName:      "acme/follow",
		CloneURL:      srv.url("acme/follow"),
		DefaultBranch: "main",
		TargetBranch:  "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		ExpectedHead:  branchHead,
		ReadToken:     tok,
		GetPushAccess: func(context.Context) (PushAccess, error) {
			t.Fatal("push token must not be requested when remote moved")
			return PushAccess{}, nil
		},
	})
	if err != nil || resMoved.Status != "remote_moved" {
		t.Fatalf("expected remote_moved, got %+v err=%v", resMoved, err)
	}

	// Conflicting edit on main reports conflict without pushing or requesting a push token.
	if err := os.WriteFile(filepath.Join(work, "feature.txt"), []byte("conflict from main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, work, "add", "feature.txt")
	runPlainGit(t, work, "commit", "-m", "conflicting main")
	runPlainGit(t, work, "push", bare, "HEAD:refs/heads/main")
	resConf, err := m.FollowMerge(ctx, FollowRequest{
		RepoName:      "acme/follow",
		CloneURL:      srv.url("acme/follow"),
		DefaultBranch: "main",
		TargetBranch:  "main",
		Branch:        "kura/kur-10",
		IssueKey:      "KUR-10",
		ExpectedHead:  res.HeadOID,
		ReadToken:     tok,
		GetPushAccess: func(context.Context) (PushAccess, error) {
			t.Fatal("push token must not be requested on conflict")
			return PushAccess{}, nil
		},
	})
	if err != nil || resConf.Status != "conflict" || len(resConf.ConflictFiles) == 0 {
		t.Fatalf("expected conflict with files, got %+v err=%v", resConf, err)
	}
}

// The work directory of the issue stays after its job. A merge made meanwhile must reach its files
// before anything is committed there, or the next job would take the merge back.
// The branch moves at the remote, and the next job of the author begins. Whatever happened to the
// branch in between, its old files must not be committed on top and take the merge back.
func TestFollowMergeKeepsIdleWorktree(t *testing.T) {
	t.Parallel()
	t.Run("nothing between", func(t *testing.T) { t.Parallel(); testIdleWorktree(t, "") })
	t.Run("a review between", func(t *testing.T) { t.Parallel(); testIdleWorktree(t, "review") })
	t.Run("the branch went ahead alone", func(t *testing.T) { t.Parallel(); testIdleWorktree(t, "ahead") })
	t.Run("a copy of an older runner", func(t *testing.T) { t.Parallel(); testIdleWorktree(t, "unrecorded") })
	t.Run("a copy of an older runner with work", func(t *testing.T) { t.Parallel(); testIdleWorktree(t, "unrecorded work") })
}

func testIdleWorktree(t *testing.T, between string) {
	t.Helper()
	const tok = "ghs_follow_tok"
	ctx := context.Background()
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/idle", "main")
	m := newTestManager(t)
	prepare := func() PrepareResult {
		t.Helper()
		res, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/idle", CloneURL: srv.url("acme/idle"), DefaultBranch: "main",
			Branch: "kura/kur-11", IssueID: "issue-11", IssueKey: "KUR-11", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	first := prepare()
	if err := os.WriteFile(filepath.Join(first.WorktreeDir, "feature.txt"), []byte("feature\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	committed, err := m.CommitTurn(ctx, CommitRequest{
		RepoName: "acme/idle", DefaultBranch: "main", Branch: "kura/kur-11", IssueID: "issue-11", IssueKey: "KUR-11",
		Message: "feature", AuthorName: "Bot", AuthorEmail: "bot@example.invalid",
	})
	if err != nil {
		t.Fatal(err)
	}
	repoPath, err := m.repoPath("acme/idle")
	if err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, repoPath, "push", bare, "refs/heads/kura/kur-11:refs/heads/kura/kur-11")

	other := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, other)
	runPlainGit(t, other, "config", "user.name", "Author")
	runPlainGit(t, other, "config", "user.email", "author@example.test")
	if err := os.WriteFile(filepath.Join(other, "other.txt"), []byte("other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, other, "add", "other.txt")
	runPlainGit(t, other, "commit", "-m", "main moves")
	runPlainGit(t, other, "push", bare, "HEAD:refs/heads/main")

	followed, err := m.FollowMerge(ctx, FollowRequest{
		RepoName: "acme/idle", CloneURL: srv.url("acme/idle"), DefaultBranch: "main", TargetBranch: "main",
		Branch: "kura/kur-11", IssueKey: "KUR-11", ExpectedHead: committed.HeadOID, ReadToken: tok,
		GetPushAccess: func(context.Context) (PushAccess, error) { return PushAccess{Token: tok}, nil },
	})
	if err != nil || followed.Status != "merged" {
		t.Fatalf("got %+v, %v", followed, err)
	}

	switch between {
	case "review":
		review, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/idle", CloneURL: srv.url("acme/idle"), DefaultBranch: "main",
			Branch: "kura/kur-11", IssueID: "issue-11", IssueKey: "KUR-11", WorktreeKey: "KUR-11-review", ReadOnly: true, ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.ResetWorktree(ctx, ResetRequest{
			RepoName: "acme/idle", DefaultBranch: "main", Branch: "kura/kur-11", IssueID: "issue-11", IssueKey: "KUR-11", WorktreeKey: "KUR-11-review",
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(review.WorktreeDir, "other.txt")); err != nil {
			t.Fatalf("the reviewer does not see the merge: %v", err)
		}
	case "ahead", "unrecorded", "unrecorded work":
		runPlainGit(t, repoPath, "update-ref", "refs/heads/kura/kur-11", "refs/remotes/origin/kura/kur-11")
	}
	if strings.HasPrefix(between, "unrecorded") {
		// Runners before 2.5.4 did not write down which commit a copy holds.
		if err := m.noteWorktreeHead(first.WorktreeKey, ""); err != nil {
			t.Fatal(err)
		}
	}
	work := between == "unrecorded work"
	if work {
		if err := os.WriteFile(filepath.Join(first.WorktreeDir, "work.txt"), []byte("work\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	again := prepare()
	if !again.Reused || again.RemoteOID != followed.HeadOID {
		t.Fatalf("got %+v", again)
	}
	if _, err := m.Integrate(ctx, IntegrateRequest{
		RepoName: "acme/idle", DefaultBranch: "main", Branch: "kura/kur-11", IssueID: "issue-11", IssueKey: "KUR-11",
		TargetOID: again.RemoteOID, CommitMessage: "left over", AuthorName: "Bot", AuthorEmail: "bot@example.invalid",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(again.WorktreeDir, "other.txt")); err != nil {
		t.Fatalf("the merge did not reach the work directory: %v", err)
	}
	if work {
		if got := runPlainGit(t, repoPath, "ls-tree", "--name-only", "refs/heads/kura/kur-11", "other.txt", "work.txt"); got != "other.txt\nwork.txt\n" {
			t.Fatalf("the branch holds %q, want the merge and the work", got)
		}
	} else if head := strings.TrimSpace(runPlainGit(t, repoPath, "rev-parse", "refs/heads/kura/kur-11")); head != followed.HeadOID {
		t.Fatalf("the branch is at %s, want the merge %s", head, followed.HeadOID)
	}
}

func TestFollowMergeOldBaseSHA(t *testing.T) {
	t.Parallel()
	const tok = "ghs_oldbase_tok"
	ctx := context.Background()
	srv := newGitHTTPServer(t, tok)
	bare, _ := srv.createRepo(t, "acme/stackbase", "main")
	m := newTestManager(t)

	seed := t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Author")
	runPlainGit(t, seed, "config", "user.email", "author@example.test")
	if err := os.WriteFile(filepath.Join(seed, "shared.txt"), []byte("line 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "shared.txt")
	runPlainGit(t, seed, "commit", "-m", "base")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

	// Lower branch L1.
	runPlainGit(t, seed, "checkout", "-b", "kura/kur-1")
	if err := os.WriteFile(filepath.Join(seed, "shared.txt"), []byte("line 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "shared.txt")
	runPlainGit(t, seed, "commit", "-m", "L1")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-1")

	// Upper branch from L1 with one commit on another file.
	runPlainGit(t, seed, "checkout", "-b", "kura/kur-2")
	if err := os.WriteFile(filepath.Join(seed, "upper.txt"), []byte("upper\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "upper.txt")
	runPlainGit(t, seed, "commit", "-m", "upper")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-2")
	upperHead := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))

	// Lower gets L2 changing shared.txt.
	runPlainGit(t, seed, "checkout", "kura/kur-1")
	if err := os.WriteFile(filepath.Join(seed, "shared.txt"), []byte("line 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "shared.txt")
	runPlainGit(t, seed, "commit", "-m", "L2")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-1")
	l2 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))

	// Default branch = squash of L2.
	runPlainGit(t, seed, "checkout", "main")
	if err := os.WriteFile(filepath.Join(seed, "shared.txt"), []byte("line 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "shared.txt")
	runPlainGit(t, seed, "commit", "-m", "squash L2")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
	squashSHA := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

	// With SquashBases containing final head L2 (not contained in upperHead):
	// candidate is rejected, so merge conflicts instead of reverting shared.txt to line 1.
	resL2, err := m.FollowMerge(ctx, FollowRequest{
		RepoName: "acme/stackbase", CloneURL: srv.url("acme/stackbase"), DefaultBranch: "main", TargetBranch: "main",
		Branch: "kura/kur-2", IssueKey: "KUR-2", ExpectedHead: upperHead,
		SquashBases:   []SquashBase{{PRNumber: 1, HeadSHA: l2, SquashSHA: squashSHA}},
		ReadToken:     tok,
		GetPushAccess: func(context.Context) (PushAccess, error) { return PushAccess{Token: tok}, nil },
	})
	if err != nil {
		t.Fatalf("FollowMerge(L2) failed: %v", err)
	}
	if resL2.Status != "conflict" || resL2.MergeBaseOID != "" || resL2.Detail != "" {
		t.Fatalf("FollowMerge(L2) expected conflict without squash base or detail, got %+v", resL2)
	}

	// Verify L1 (only part of the PR) is never sent by the server; when L2 is complete,
	// FollowMerge merges cleanly and keeps line 2.
	runPlainGit(t, seed, "checkout", "kura/kur-2")
	runPlainGit(t, seed, "merge", "--no-ff", l2, "-m", "take final L2")
	runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-2")
	upperWithL2 := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/kura/kur-2"))
	// Edit shared.txt in main's squash commit so normal merge conflicts.
	runPlainGit(t, seed, "checkout", "main")
	if err := os.WriteFile(filepath.Join(seed, "shared.txt"), []byte("line 2 squashed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPlainGit(t, seed, "add", "shared.txt")
	runPlainGit(t, seed, "commit", "--amend", "-m", "squash L2")
	runPlainGit(t, seed, "push", "--force", bare, "HEAD:refs/heads/main")
	squashSHA2 := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

	resFull, err := m.FollowMerge(ctx, FollowRequest{
		RepoName: "acme/stackbase", CloneURL: srv.url("acme/stackbase"), DefaultBranch: "main", TargetBranch: "main",
		Branch: "kura/kur-2", IssueKey: "KUR-2", ExpectedHead: upperWithL2,
		SquashBases:   []SquashBase{{PRNumber: 1, HeadSHA: l2, SquashSHA: squashSHA2}},
		ReadToken:     tok,
		GetPushAccess: func(context.Context) (PushAccess, error) { return PushAccess{Token: tok}, nil },
	})
	if err != nil || resFull.Status != "merged" || resFull.MergeBaseOID != l2 {
		t.Fatalf("FollowMerge(full L2) failed: %+v, err=%v", resFull, err)
	}
	got := runPlainGit(t, bare, "show", resFull.HeadOID+":shared.txt")
	if strings.TrimSpace(got) != "line 2 squashed" {
		t.Fatalf("FollowMerge(full L2) shared.txt = %q, want line 2 squashed", got)
	}
}
