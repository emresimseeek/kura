package repo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFollowMergeCleanAndConflict(t *testing.T) {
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
		GetPushToken: func(context.Context) (string, error) {
			gotPush = true
			return tok, nil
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
		GetPushToken: func(context.Context) (string, error) {
			gotPush = true
			return tok, nil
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
		GetPushToken: func(context.Context) (string, error) {
			t.Fatal("push token must not be requested when remote moved")
			return "", nil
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
		GetPushToken: func(context.Context) (string, error) {
			t.Fatal("push token must not be requested on conflict")
			return "", nil
		},
	})
	if err != nil || resConf.Status != "conflict" || len(resConf.ConflictFiles) == 0 {
		t.Fatalf("expected conflict with files, got %+v err=%v", resConf, err)
	}
}

// The work directory of the issue stays after its job. A merge made meanwhile must reach its files
// before anything is committed there, or the next job would take the merge back.
func TestFollowMergeKeepsIdleWorktree(t *testing.T) {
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
		GetPushToken: func(context.Context) (string, error) { return tok, nil },
	})
	if err != nil || followed.Status != "merged" {
		t.Fatalf("got %+v, %v", followed, err)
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
	if head := strings.TrimSpace(runPlainGit(t, repoPath, "rev-parse", "refs/heads/kura/kur-11")); head != followed.HeadOID {
		t.Fatalf("the branch is at %s, want the merge %s", head, followed.HeadOID)
	}
}
