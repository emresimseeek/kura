package repo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func setupRepoForSquashTest(t *testing.T, repoName string) (srv *gitHTTPServer, bare, seed, tok string) {
	t.Helper()
	tok = "ghs_sq_" + strings.ReplaceAll(repoName, "/", "_")
	srv = newGitHTTPServer(t, tok)
	bare, _ = srv.createRepo(t, repoName, "main")
	seed = t.TempDir()
	runPlainGit(t, "", "clone", "--branch", "main", bare, seed)
	runPlainGit(t, seed, "config", "user.name", "Author")
	runPlainGit(t, seed, "config", "user.email", "author@example.test")
	writeCommitPush(t, seed, bare, "main", "base.txt", "line 1\nline 2\nline 3\nline 4\n", "base")
	return srv, bare, seed, tok
}

func TestSquashMergeBaseRuleAndSafetyNet(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("complete head resolves conflict keeps two parents and reports base", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-complete")
		m := newTestManager(t)

		// PR #180 touches a.txt in two commits; final head is prHead.
		runPlainGit(t, seed, "checkout", "-b", "kura/pr-180")
		writeCommitPush(t, seed, bare, "kura/pr-180", "a.txt", "alpha v1\n", "pr180 c1")
		prHead := writeCommitPush(t, seed, bare, "kura/pr-180", "a.txt", "alpha v2\n", "pr180 c2")

		// Branch B starts from prHead and adds b.txt.
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2")
		branchHead := writeCommitPush(t, seed, bare, "kura/kur-2", "b.txt", "branch work\n", "branch work")

		// PR #180 is squash-merged into main with a squash-time adjustment on a.txt
		// so a normal 3-way merge of main into B conflicts on a.txt.
		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-180")
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("alpha v2 edited in squash\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "a.txt")
		runPlainGit(t, seed, "commit", "-m", "squash pr180")
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
		squashSHA := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

		// Verify normal merge without candidates conflicts on a.txt.
		prep, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-complete", CloneURL: srv.url("acme/sq-complete"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(prep.WorktreeDir, "b.txt")); err != nil {
			t.Fatal(err)
		}
		repoPath, err := m.repoPath("acme/sq-complete")
		if err != nil {
			t.Fatal(err)
		}
		_, _, origCode, _ := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome},
			"merge-tree", "--write-tree", "--name-only", "-z", "--", branchHead, squashSHA)
		if origCode != 1 {
			t.Fatalf("expected standard merge-tree to conflict (code 1), got %d", origCode)
		}

		// Integrate inside a job resolves cleanly with --merge-base=prHead and keeps both parents.
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-complete", DefaultBranch: "main", Branch: "kura/kur-2",
			IssueKey: "KUR-2", TargetOID: squashSHA, MergeMessage: "merge main",
			SquashBases: []SquashBase{{PRNumber: 180, HeadSHA: prHead, SquashSHA: squashSHA}},
		})
		if err != nil {
			t.Fatalf("Integrate failed: %v", err)
		}
		if !intRes.Merged || intRes.Conflicts {
			t.Fatalf("expected clean merge, got %+v", intRes)
		}
		if intRes.MergeBaseOID != prHead || intRes.MergeBasePR != 180 {
			t.Fatalf("expected MergeBase=(%s, 180), got (%s, %d)", prHead, intRes.MergeBaseOID, intRes.MergeBasePR)
		}
		parents := strings.Fields(strings.TrimSpace(runPlainGit(t, repoPath, "show", "--no-patch", "--format=%P", intRes.HeadOID)))
		if len(parents) != 2 || parents[0] != branchHead || parents[1] != squashSHA {
			t.Fatalf("expected parents (%s, %s), got %v", branchHead, squashSHA, parents)
		}
		if got := strings.TrimSpace(runPlainGit(t, repoPath, "show", intRes.HeadOID+":a.txt")); got != "alpha v2 edited in squash" {
			t.Fatalf("a.txt = %q, want squash version", got)
		}
		if got := strings.TrimSpace(runPlainGit(t, repoPath, "show", intRes.HeadOID+":b.txt")); got != "branch work" {
			t.Fatalf("b.txt = %q, want branch work", got)
		}

		// FollowMerge (retarget) uses the same function and reports the base in Detail.
		m2 := newTestManager(t)
		fRes, err := m2.FollowMerge(ctx, FollowRequest{
			RepoName: "acme/sq-complete", CloneURL: srv.url("acme/sq-complete"),
			DefaultBranch: "main", TargetBranch: "main", Branch: "kura/kur-2",
			IssueKey: "KUR-2", ExpectedHead: branchHead, ReadToken: tok,
			SquashBases:   []SquashBase{{PRNumber: 180, HeadSHA: prHead, SquashSHA: squashSHA}},
			GetPushAccess: func(context.Context) (PushAccess, error) { return PushAccess{Token: tok}, nil },
		})
		if err != nil {
			t.Fatalf("FollowMerge failed: %v", err)
		}
		if fRes.Status != "merged" || fRes.MergeBaseOID != prHead || fRes.MergeBasePR != 180 {
			t.Fatalf("unexpected FollowMerge result: %+v", fRes)
		}
		wantDetail := "merged" + FormatMergeBaseNote(prHead, 180)
		if fRes.Detail != wantDetail {
			t.Fatalf("FollowMerge Detail = %q, want %q", fRes.Detail, wantDetail)
		}
		fParents := strings.Fields(strings.TrimSpace(runPlainGit(t, bare, "show", "--no-patch", "--format=%P", fRes.HeadOID)))
		if len(fParents) != 2 || fParents[0] != branchHead || fParents[1] != squashSHA {
			t.Fatalf("expected FollowMerge parents (%s, %s), got %v", branchHead, squashSHA, fParents)
		}
	})

	t.Run("partial head rejected and does not drop later commits", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-partial")
		m := newTestManager(t)

		runPlainGit(t, seed, "checkout", "-b", "kura/pr-185")
		writeCommitPush(t, seed, bare, "kura/pr-185", "part.txt", "part 1\n", "p1")
		// Branch B forks here and carries only part 1.
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2")
		writeCommitPush(t, seed, bare, "kura/kur-2", "b.txt", "b\n", "b")

		// PR #185 receives part 2 after B branched, then is squashed into main.
		runPlainGit(t, seed, "checkout", "kura/pr-185")
		finalHead := writeCommitPush(t, seed, bare, "kura/pr-185", "part.txt", "part 2\n", "p2")
		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-185")
		runPlainGit(t, seed, "commit", "-m", "squash pr185")
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
		squashSHA := strings.TrimSpace(runPlainGit(t, bare, "rev-parse", "refs/heads/main"))

		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-partial", CloneURL: srv.url("acme/sq-partial"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-partial", DefaultBranch: "main", Branch: "kura/kur-2",
			IssueKey: "KUR-2", TargetOID: squashSHA, MergeMessage: "merge main",
			SquashBases: []SquashBase{{PRNumber: 185, HeadSHA: finalHead, SquashSHA: squashSHA}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !intRes.Conflicts || intRes.MergeBaseOID != "" {
			t.Fatalf("expected conflict without squash base for partial head, got %+v", intRes)
		}
	})

	t.Run("one complete and one partial (a8779417) loses no lines", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-a8779417")
		m := newTestManager(t)

		// PR #178 complete head h178.
		runPlainGit(t, seed, "checkout", "-b", "kura/pr-178")
		h178 := writeCommitPush(t, seed, bare, "kura/pr-178", "pr178.txt", "pr178 v1\n", "pr178")

		// PR #185 starts from main; branch carries only p1 (lines1), not final head h185 (lines1 + lines2).
		runPlainGit(t, seed, "checkout", "-b", "kura/pr-185", "main")
		p185 := writeCommitPush(t, seed, bare, "kura/pr-185", "pr185.txt", "keep line 1\n", "pr185 p1")

		// Branch B contains h178 completely and p185 only in part, plus its own change.
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-b", h178)
		runPlainGit(t, seed, "merge", "--no-ff", p185, "-m", "take part of 185")
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-b")
		writeCommitPush(t, seed, bare, "kura/kur-b", "b.txt", "b change\n", "b change")

		// PR #185 gets a later commit with extra lines (h185).
		runPlainGit(t, seed, "checkout", "kura/pr-185")
		h185 := writeCommitPush(t, seed, bare, "kura/pr-185", "pr185.txt", "keep line 1\nkeep line 2\n", "pr185 p2")

		// main squashes #178 (with a squash-time adjustment so naive merge conflicts on pr178.txt)
		// and squashes #185.
		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-178")
		if err := os.WriteFile(filepath.Join(seed, "pr178.txt"), []byte("pr178 v1 squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "pr178.txt")
		runPlainGit(t, seed, "commit", "-m", "squash 178")
		s178 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))

		runPlainGit(t, seed, "merge", "--squash", "kura/pr-185")
		runPlainGit(t, seed, "commit", "-m", "squash 185")
		mainHead := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		s185 := mainHead
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-a8779417", CloneURL: srv.url("acme/sq-a8779417"),
			DefaultBranch: "main", Branch: "kura/kur-b", IssueKey: "KUR-B", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		// Even with #185 listed first, #185 is rejected (only partial) and #178 is selected.
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-a8779417", DefaultBranch: "main", Branch: "kura/kur-b",
			IssueKey: "KUR-B", TargetOID: mainHead, MergeMessage: "merge main",
			SquashBases: []SquashBase{
				{PRNumber: 185, HeadSHA: h185, SquashSHA: s185},
				{PRNumber: 178, HeadSHA: h178, SquashSHA: s178},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		repoPath, _ := m.repoPath("acme/sq-a8779417")
		if intRes.MergeBaseOID != h178 || intRes.MergeBasePR != 178 {
			t.Fatalf("expected #178 (%s) selected, got (%s, %d) conflicts=%v", h178, intRes.MergeBaseOID, intRes.MergeBasePR, intRes.ConflictFiles)
		}
		if intRes.Merged {
			got185 := strings.TrimSpace(runPlainGit(t, repoPath, "show", intRes.HeadOID+":pr185.txt"))
			if got185 != "keep line 1\nkeep line 2" {
				t.Fatalf("pr185.txt lost lines: %q", got185)
			}
			if got178 := strings.TrimSpace(runPlainGit(t, repoPath, "show", intRes.HeadOID+":pr178.txt")); got178 != "pr178 v1 squashed" {
				t.Fatalf("pr178.txt = %q", got178)
			}
		} else if intRes.Conflicts {
			// A conflict on pr185.txt is safe (never silent line loss), while pr178.txt must not conflict.
			for _, f := range intRes.ConflictFiles {
				if f == "pr178.txt" {
					t.Fatalf("unexpected conflict on complete PR #178 file: %v", intRes.ConflictFiles)
				}
			}
		}
	})

	t.Run("two complete heads nested picks outer", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-nested")
		m := newTestManager(t)

		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1")
		h1 := writeCommitPush(t, seed, bare, "kura/pr-1", "one.txt", "one\n", "pr1")
		runPlainGit(t, seed, "checkout", "-b", "kura/pr-2")
		h2 := writeCommitPush(t, seed, bare, "kura/pr-2", "two.txt", "two\n", "pr2")
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-3")
		writeCommitPush(t, seed, bare, "kura/kur-3", "three.txt", "three\n", "pr3")

		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-1")
		if err := os.WriteFile(filepath.Join(seed, "one.txt"), []byte("one squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "one.txt")
		runPlainGit(t, seed, "commit", "-m", "squash 1")
		s1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "merge", "--squash", "-X", "ours", "kura/pr-2")
		if err := os.WriteFile(filepath.Join(seed, "two.txt"), []byte("two squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "two.txt")
		runPlainGit(t, seed, "commit", "-m", "squash 2")
		s2 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-nested", CloneURL: srv.url("acme/sq-nested"),
			DefaultBranch: "main", Branch: "kura/kur-3", IssueKey: "KUR-3", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-nested", DefaultBranch: "main", Branch: "kura/kur-3",
			IssueKey: "KUR-3", TargetOID: s2, MergeMessage: "merge main",
			SquashBases: []SquashBase{
				{PRNumber: 1, HeadSHA: h1, SquashSHA: s1},
				{PRNumber: 2, HeadSHA: h2, SquashSHA: s2},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !intRes.Merged || intRes.MergeBaseOID != h2 || intRes.MergeBasePR != 2 {
			t.Fatalf("expected outer head #2 (%s) picked cleanly, got %+v", h2, intRes)
		}
	})

	t.Run("two complete heads incomparable merges as today", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-incomp")
		m := newTestManager(t)

		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1", "main")
		h1 := writeCommitPush(t, seed, bare, "kura/pr-1", "one.txt", "one\n", "pr1")
		runPlainGit(t, seed, "checkout", "-b", "kura/pr-2", "main")
		h2 := writeCommitPush(t, seed, bare, "kura/pr-2", "two.txt", "two\n", "pr2")
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-3", h1)
		runPlainGit(t, seed, "merge", "--no-ff", h2, "-m", "take both")
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-3")
		writeCommitPush(t, seed, bare, "kura/kur-3", "three.txt", "three\n", "pr3")

		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-1")
		if err := os.WriteFile(filepath.Join(seed, "one.txt"), []byte("one squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "one.txt")
		runPlainGit(t, seed, "commit", "-m", "squash 1")
		s1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "merge", "--squash", "-X", "ours", "kura/pr-2")
		if err := os.WriteFile(filepath.Join(seed, "two.txt"), []byte("two squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "two.txt")
		runPlainGit(t, seed, "commit", "-m", "squash 2")
		s2 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-incomp", CloneURL: srv.url("acme/sq-incomp"),
			DefaultBranch: "main", Branch: "kura/kur-3", IssueKey: "KUR-3", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-incomp", DefaultBranch: "main", Branch: "kura/kur-3",
			IssueKey: "KUR-3", TargetOID: s2, MergeMessage: "merge main",
			SquashBases: []SquashBase{
				{PRNumber: 1, HeadSHA: h1, SquashSHA: s1},
				{PRNumber: 2, HeadSHA: h2, SquashSHA: s2},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !intRes.Conflicts || intRes.MergeBaseOID != "" {
			t.Fatalf("expected conflict without base for incomparable heads, got %+v", intRes)
		}
	})

	t.Run("S not in main or S already in branch rejected", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-s-pos")
		m := newTestManager(t)

		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1")
		h1 := writeCommitPush(t, seed, bare, "kura/pr-1", "a.txt", "a\n", "pr1")
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2")
		branchHead := writeCommitPush(t, seed, bare, "kura/kur-2", "b.txt", "b\n", "b")

		// Squash sits on a side branch not merged into main.
		runPlainGit(t, seed, "checkout", "-b", "side", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-1")
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "a.txt")
		runPlainGit(t, seed, "commit", "-m", "squash on side")
		sSide := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/side")

		// main conflicts on a.txt independently.
		runPlainGit(t, seed, "checkout", "main")
		mainHead := writeCommitPush(t, seed, bare, "main", "a.txt", "a on main\n", "main edit")

		// Fetch side into bare so sSide exists as an object in repoPath.
		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-s-pos", CloneURL: srv.url("acme/sq-s-pos"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		repoPath, _ := m.repoPath("acme/sq-s-pos")
		runPlainGit(t, repoPath, "fetch", bare, "refs/heads/side:refs/heads/side")

		// S not yet in main -> rejected.
		if got, ok, err := m.selectSquashMergeBase(ctx, repoPath, branchHead, mainHead, []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: sSide}}); err != nil || ok {
			t.Fatalf("expected S not in main rejected, got %+v ok=%v err=%v", got, ok, err)
		}

		// S already in branch (branch contains sMain, target has sMain as ancestor too) -> rejected.
		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--no-ff", "-X", "theirs", "side", "-m", "bring side")
		mainWithSide := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")
		runPlainGit(t, seed, "checkout", "kura/kur-2")
		runPlainGit(t, seed, "merge", "--no-ff", "-X", "theirs", "side", "-m", "branch already has side")
		branchWithSide := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-2")
		runPlainGit(t, repoPath, "fetch", bare, "refs/heads/main:refs/remotes/origin/main", "refs/heads/kura/kur-2:refs/heads/kura/kur-2")

		if got, ok, err := m.selectSquashMergeBase(ctx, repoPath, branchWithSide, mainWithSide, []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: sSide}}); err != nil || ok {
			t.Fatalf("expected S already in branch rejected, got %+v ok=%v err=%v", got, ok, err)
		}
	})

	t.Run("merge commit and rebase merge not used as squash base", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-modes")
		m := newTestManager(t)

		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1")
		h1 := writeCommitPush(t, seed, bare, "kura/pr-1", "a.txt", "a1\n", "pr1 c1")
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2")
		writeCommitPush(t, seed, bare, "kura/kur-2", "b.txt", "b\n", "b")

		// Merge commit (2 parents) into main.
		runPlainGit(t, seed, "checkout", "main")
		writeCommitPush(t, seed, bare, "main", "other.txt", "other\n", "main move")
		runPlainGit(t, seed, "merge", "--no-ff", "kura/pr-1", "-m", "merge pr1")
		mergeSHA := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		// Independent conflict on a.txt after merge commit.
		mainConflict := writeCommitPush(t, seed, bare, "main", "a.txt", "a conflict\n", "main conflict")

		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-modes", CloneURL: srv.url("acme/sq-modes"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		repoPath, _ := m.repoPath("acme/sq-modes")
		branchHead := strings.TrimSpace(runPlainGit(t, repoPath, "rev-parse", "refs/heads/kura/kur-2"))
		// Even if merge commit SHA is passed as a candidate, 2 parents -> rejected.
		if got, ok, err := m.selectSquashMergeBase(ctx, repoPath, branchHead, mainConflict, []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: mergeSHA}}); err != nil || ok {
			t.Fatalf("expected 2-parent merge commit rejected, got %+v ok=%v err=%v", got, ok, err)
		}

		// Rebase merge without a squash record (no candidates) merges as today.
		srvR, bareR, seedR, tokR := setupRepoForSquashTest(t, "acme/sq-rebase")
		mR := newTestManager(t)
		runPlainGit(t, seedR, "checkout", "-b", "kura/pr-r")
		writeCommitPush(t, seedR, bareR, "kura/pr-r", "r.txt", "r1\n", "r1")
		writeCommitPush(t, seedR, bareR, "kura/pr-r", "r.txt", "r2\n", "r2")
		runPlainGit(t, seedR, "checkout", "-b", "kura/kur-r")
		writeCommitPush(t, seedR, bareR, "kura/kur-r", "b.txt", "b\n", "b")
		runPlainGit(t, seedR, "checkout", "main")
		writeCommitPush(t, seedR, bareR, "main", "m.txt", "m\n", "m")
		runPlainGit(t, seedR, "checkout", "-b", "reb", "kura/pr-r")
		runPlainGit(t, seedR, "rebase", "main")
		runPlainGit(t, seedR, "checkout", "main")
		runPlainGit(t, seedR, "merge", "--ff-only", "reb")
		if err := os.WriteFile(filepath.Join(seedR, "r.txt"), []byte("r3\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seedR, "add", "r.txt")
		runPlainGit(t, seedR, "commit", "-m", "main edit r")
		runPlainGit(t, seedR, "push", bareR, "HEAD:refs/heads/main")
		mainR := strings.TrimSpace(runPlainGit(t, bareR, "rev-parse", "refs/heads/main"))
		if _, err := mR.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-rebase", CloneURL: srvR.url("acme/sq-rebase"),
			DefaultBranch: "main", Branch: "kura/kur-r", IssueKey: "KUR-R", ReadToken: tokR,
		}); err != nil {
			t.Fatal(err)
		}
		resR, err := mR.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-rebase", DefaultBranch: "main", Branch: "kura/kur-r",
			IssueKey: "KUR-R", TargetOID: mainR, MergeMessage: "merge main",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resR.MergeBaseOID != "" {
			t.Fatalf("expected no squash base for rebase merge, got %+v", resR)
		}
	})

	t.Run("two natural merge bases rejected", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-crisscross")
		m := newTestManager(t)

		// Build criss-cross merge between main and kura/kur-2 so git merge-base --all returns 2 commits.
		runPlainGit(t, seed, "checkout", "-b", "left", "main")
		left := writeCommitPush(t, seed, bare, "left", "left.txt", "left\n", "left")
		runPlainGit(t, seed, "checkout", "-b", "right", "main")
		right := writeCommitPush(t, seed, bare, "right", "right.txt", "right\n", "right")

		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--no-ff", left, "-m", "main gets left")
		runPlainGit(t, seed, "merge", "--no-ff", right, "-m", "main gets right")
		// PR #1 is branched after criss-cross commit? No, keep two merge bases between main and branch:
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2", right)
		runPlainGit(t, seed, "merge", "--no-ff", left, "-m", "branch gets left")
		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1")
		h1 := writeCommitPush(t, seed, bare, "kura/pr-1", "a.txt", "a\n", "pr1")
		runPlainGit(t, seed, "checkout", "kura/kur-2")
		runPlainGit(t, seed, "merge", "--ff-only", h1)
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-2")

		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-1")
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "a.txt")
		runPlainGit(t, seed, "commit", "-m", "squash pr1")
		s1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-crisscross", CloneURL: srv.url("acme/sq-crisscross"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		repoPath, _ := m.repoPath("acme/sq-crisscross")
		branchHead := strings.TrimSpace(runPlainGit(t, repoPath, "rev-parse", "refs/heads/kura/kur-2"))
		if bases := strings.Fields(runPlainGit(t, repoPath, "merge-base", "--all", branchHead, s1)); len(bases) != 2 {
			t.Fatalf("expected 2 natural merge bases in test fixture, got %v", bases)
		}
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-crisscross", DefaultBranch: "main", Branch: "kura/kur-2",
			IssueKey: "KUR-2", TargetOID: s1, MergeMessage: "merge main",
			SquashBases: []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: s1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !intRes.Conflicts || intRes.MergeBaseOID != "" {
			t.Fatalf("expected conflict without squash base when 2 natural merge bases exist, got %+v", intRes)
		}
	})

	t.Run("git without merge-base falls back as today", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("shell wrapper test")
		}
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-oldgit")
		m := newTestManager(t)

		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1")
		h1 := writeCommitPush(t, seed, bare, "kura/pr-1", "a.txt", "a\n", "pr1")
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2")
		writeCommitPush(t, seed, bare, "kura/kur-2", "b.txt", "b\n", "b")
		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-1")
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "a.txt")
		runPlainGit(t, seed, "commit", "-m", "squash pr1")
		s1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-oldgit", CloneURL: srv.url("acme/sq-oldgit"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		wrapDir := t.TempDir()
		oldVer := filepath.Join(wrapDir, "git-239")
		if err := os.WriteFile(oldVer, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'git version 2.39.5'; exit 0; fi\nexec "+realGit+" \"$@\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		m.gitPath = oldVer
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-oldgit", DefaultBranch: "main", Branch: "kura/kur-2",
			IssueKey: "KUR-2", TargetOID: s1, MergeMessage: "merge main",
			SquashBases: []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: s1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !intRes.Conflicts || intRes.MergeBaseOID != "" {
			t.Fatalf("expected fallback conflict on git 2.39, got %+v", intRes)
		}

		// Also verify unknown --merge-base error fallback even if --version claims 2.47.3.
		badFlag := filepath.Join(wrapDir, "git-bad-flag")
		if err := os.WriteFile(badFlag, []byte("#!/bin/sh\nfor a in \"$@\"; do case \"$a\" in --merge-base=*) echo \"error: unknown option \\`merge-base='\" >&2; exit 129;; esac; done\nexec "+realGit+" \"$@\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		m.gitPath = badFlag
		repoPath, _ := m.repoPath("acme/sq-oldgit")
		branchHead := strings.TrimSpace(runPlainGit(t, repoPath, "rev-parse", "refs/heads/kura/kur-2"))
		_, _, code, used, err := m.mergeTreeWithFallback(ctx, repoPath, branchHead, s1, []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: s1}})
		if code != 1 || used.HeadSHA != "" {
			t.Fatalf("expected original conflict when --merge-base fails, got code=%d used=%+v err=%v", code, used, err)
		}
	})

	t.Run("clean normal merge keeps exact tree and ignores squash base", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-clean")
		m := newTestManager(t)

		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1")
		h1 := writeCommitPush(t, seed, bare, "kura/pr-1", "a.txt", "a\n", "pr1")
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2")
		branchHead := writeCommitPush(t, seed, bare, "kura/kur-2", "b.txt", "b\n", "b")
		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-1")
		runPlainGit(t, seed, "commit", "-m", "squash pr1")
		s1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

		if _, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-clean", CloneURL: srv.url("acme/sq-clean"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		}); err != nil {
			t.Fatal(err)
		}
		repoPath, _ := m.repoPath("acme/sq-clean")
		wantRaw, _, wantCode, wantErr := m.gitRunBytes(ctx, gitOpts{gitDir: repoPath, emptyHome: m.emptyHome},
			"merge-tree", "--write-tree", "--name-only", "-z", "--", branchHead, s1)
		if wantErr != nil || wantCode != 0 {
			t.Fatalf("expected clean normal merge, got code=%d err=%v", wantCode, wantErr)
		}
		wantTree, _, _ := parseMergeTreeOutput(wantRaw)

		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-clean", DefaultBranch: "main", Branch: "kura/kur-2",
			IssueKey: "KUR-2", TargetOID: s1, MergeMessage: "merge main",
			SquashBases: []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: s1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !intRes.Merged || intRes.MergeBaseOID != "" {
			t.Fatalf("expected normal merge without squash base, got %+v", intRes)
		}
		gotTree := strings.TrimSpace(runPlainGit(t, repoPath, "rev-parse", intRes.HeadOID+"^{tree}"))
		if gotTree != wantTree {
			t.Fatalf("tree = %s, want %s", gotTree, wantTree)
		}
	})

	t.Run("branch merged newer main between H and S rejected without undoing revert or deletion", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-newer-main")
		m := newTestManager(t)

		// M0 on main: x.txt = old.
		m0 := writeCommitPush(t, seed, bare, "main", "x.txt", "old\n", "m0 x old")

		// PR #1 branches from M0, does not touch x.txt, and ends at H1.
		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1", m0)
		h1 := writeCommitPush(t, seed, bare, "kura/pr-1", "a.txt", "alpha\n", "pr1 a")

		// Branch B starts from H1 and adds b.txt.
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2", h1)
		writeCommitPush(t, seed, bare, "kura/kur-2", "b.txt", "branch\n", "branch b")

		// M1 on main updates x.txt to new and adds added.txt.
		runPlainGit(t, seed, "checkout", "main")
		writeCommitPush(t, seed, bare, "main", "x.txt", "new\n", "m1 x new")
		m1 := writeCommitPush(t, seed, bare, "main", "added.txt", "added\n", "m1 add file")

		// Branch B merges M1 after picking up H1 (so natural merge base N = M1 is newer than H1).
		runPlainGit(t, seed, "checkout", "kura/kur-2")
		runPlainGit(t, seed, "merge", "--no-ff", m1, "-m", "branch merges m1")
		branchHead := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/kur-2")

		// PR #1 is squashed onto main with an adjustment on a.txt so the normal merge conflicts on a.txt.
		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-1")
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("alpha squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "a.txt")
		runPlainGit(t, seed, "commit", "-m", "squash pr1")
		s1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))

		// M2 on main reverts x.txt back to old and deletes added.txt.
		if err := os.WriteFile(filepath.Join(seed, "x.txt"), []byte("old\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "x.txt")
		runPlainGit(t, seed, "rm", "added.txt")
		runPlainGit(t, seed, "commit", "-m", "m2 revert x and delete added")
		m2 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

		prep, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-newer-main", CloneURL: srv.url("acme/sq-newer-main"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		repoPath, _ := m.repoPath("acme/sq-newer-main")
		if bases := strings.Fields(runPlainGit(t, repoPath, "merge-base", "--all", branchHead, m2)); len(bases) != 1 || bases[0] != m1 {
			t.Fatalf("expected single natural merge base %s, got %v", m1, bases)
		}
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-newer-main", DefaultBranch: "main", Branch: "kura/kur-2",
			IssueKey: "KUR-2", TargetOID: m2, MergeMessage: "merge main",
			SquashBases: []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: s1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !intRes.Conflicts || intRes.MergeBaseOID != "" {
			t.Fatalf("expected conflict without squash base when branch merged newer main, got %+v", intRes)
		}
		gotX, err := os.ReadFile(filepath.Join(prep.WorktreeDir, "x.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotX) != "old\n" {
			t.Fatalf("x.txt = %q, want %q (main revert must not be undone)", string(gotX), "old\n")
		}
		if _, err := os.Stat(filepath.Join(prep.WorktreeDir, "added.txt")); !os.IsNotExist(err) {
			t.Fatalf("added.txt should stay deleted, stat err=%v", err)
		}
	})

	t.Run("squash base still used when H itself contains newer main", func(t *testing.T) {
		t.Parallel()
		srv, bare, seed, tok := setupRepoForSquashTest(t, "acme/sq-h-contains-main")
		m := newTestManager(t)

		// M0 on main: x.txt = old.
		m0 := writeCommitPush(t, seed, bare, "main", "x.txt", "old\n", "m0 x old")

		// PR #1 branches from M0 and changes a.txt.
		runPlainGit(t, seed, "checkout", "-b", "kura/pr-1", m0)
		writeCommitPush(t, seed, bare, "kura/pr-1", "a.txt", "alpha\n", "pr1 a")

		// M1 on main updates x.txt to new and adds added.txt.
		runPlainGit(t, seed, "checkout", "main")
		writeCommitPush(t, seed, bare, "main", "x.txt", "new\n", "m1 x new")
		m1 := writeCommitPush(t, seed, bare, "main", "added.txt", "added\n", "m1 add file")

		// PR #1 merges M1 before ending at H1 (so N = M1 is an ancestor of H1).
		runPlainGit(t, seed, "checkout", "kura/pr-1")
		runPlainGit(t, seed, "merge", "--no-ff", m1, "-m", "pr1 merges m1")
		h1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/kura/pr-1")

		// Branch B starts from H1 and adds b.txt.
		runPlainGit(t, seed, "checkout", "-b", "kura/kur-2", h1)
		writeCommitPush(t, seed, bare, "kura/kur-2", "b.txt", "branch\n", "branch b")

		// PR #1 is squashed onto main with an adjustment on a.txt.
		runPlainGit(t, seed, "checkout", "main")
		runPlainGit(t, seed, "merge", "--squash", "kura/pr-1")
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("alpha squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "a.txt")
		runPlainGit(t, seed, "commit", "-m", "squash pr1")
		s1 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))

		// M2 on main reverts x.txt back to old and deletes added.txt.
		if err := os.WriteFile(filepath.Join(seed, "x.txt"), []byte("old\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runPlainGit(t, seed, "add", "x.txt")
		runPlainGit(t, seed, "rm", "added.txt")
		runPlainGit(t, seed, "commit", "-m", "m2 revert x and delete added")
		m2 := strings.TrimSpace(runPlainGit(t, seed, "rev-parse", "HEAD"))
		runPlainGit(t, seed, "push", bare, "HEAD:refs/heads/main")

		prep, err := m.Prepare(ctx, PrepareRequest{
			RepoName: "acme/sq-h-contains-main", CloneURL: srv.url("acme/sq-h-contains-main"),
			DefaultBranch: "main", Branch: "kura/kur-2", IssueKey: "KUR-2", ReadToken: tok,
		})
		if err != nil {
			t.Fatal(err)
		}
		repoPath, _ := m.repoPath("acme/sq-h-contains-main")
		branchHead := strings.TrimSpace(runPlainGit(t, repoPath, "rev-parse", "refs/heads/kura/kur-2"))
		if bases := strings.Fields(runPlainGit(t, repoPath, "merge-base", "--all", branchHead, m2)); len(bases) != 1 || bases[0] != m1 {
			t.Fatalf("expected single natural merge base %s, got %v", m1, bases)
		}
		intRes, err := m.Integrate(ctx, IntegrateRequest{
			RepoName: "acme/sq-h-contains-main", DefaultBranch: "main", Branch: "kura/kur-2",
			IssueKey: "KUR-2", TargetOID: m2, MergeMessage: "merge main",
			SquashBases: []SquashBase{{PRNumber: 1, HeadSHA: h1, SquashSHA: s1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !intRes.Merged || intRes.Conflicts || intRes.MergeBaseOID != h1 || intRes.MergeBasePR != 1 {
			t.Fatalf("expected clean merge using H1 (%s), got %+v", h1, intRes)
		}
		gotX, err := os.ReadFile(filepath.Join(prep.WorktreeDir, "x.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if string(gotX) != "old\n" {
			t.Fatalf("x.txt = %q, want %q", string(gotX), "old\n")
		}
		if _, err := os.Stat(filepath.Join(prep.WorktreeDir, "added.txt")); !os.IsNotExist(err) {
			t.Fatalf("added.txt should stay deleted, stat err=%v", err)
		}
	})
}
