package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/repo"
)

func TestSameKeyDifferentWorkspacesAndKeyRename(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_f1")
	cloneA := startLocalGitRemote(t, fs.gitToken, "alpha/private")
	cloneB := startLocalGitRemote(t, fs.gitToken, "beta/public")
	now := time.Unix(1_700_000_000, 0)

	r, err := New(Options{
		Dir:    t.TempDir(),
		Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_f1", Name: "r", WorktreeDays: 3},
		Now:    func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	jobA := Job{
		ID: "job-a", Attempt: 1,
		Issue: JobIssue{ID: "01941234-5678-7abc-8def-aaaaaaaaaaaa", Key: "APP-1"},
		Repo:  &JobRepo{Name: "alpha/private", GitHubID: 101, CloneURL: cloneA, DefaultBranch: "main", Branch: "kura/app-1"},
	}
	jobB := Job{
		ID: "job-b", Attempt: 1,
		Issue: JobIssue{ID: "01941234-5678-7abc-8def-bbbbbbbbbbbb", Key: "APP-1"},
		Repo:  &JobRepo{Name: "beta/public", GitHubID: 202, CloneURL: cloneB, DefaultBranch: "main", Branch: "kura/app-1"},
	}
	keyA := r.resolveWorktreeKey(jobA, false)
	keyB := r.resolveWorktreeKey(jobB, false)
	if keyA != "APP-1-aaaaaaaaaaaa" || keyB != "APP-1-bbbbbbbbbbbb" || keyA == keyB {
		t.Fatalf("expected unique issue-id worktree keys, got keyA=%q keyB=%q", keyA, keyB)
	}

	ctx := context.Background()
	prepA, err := r.repo.Prepare(ctx, repo.PrepareRequest{
		RepoName: jobA.Repo.Name, RepoID: repo.RepoIdentity(jobA.Repo.GitHubID, jobA.Repo.Name),
		CloneURL: jobA.Repo.CloneURL, DefaultBranch: "main", Branch: jobA.Repo.Branch,
		IssueID: jobA.Issue.ID, IssueKey: jobA.Issue.Key, WorktreeKey: keyA, ReadToken: fs.gitToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	prepB, err := r.repo.Prepare(ctx, repo.PrepareRequest{
		RepoName: jobB.Repo.Name, RepoID: repo.RepoIdentity(jobB.Repo.GitHubID, jobB.Repo.Name),
		CloneURL: jobB.Repo.CloneURL, DefaultBranch: "main", Branch: jobB.Repo.Branch,
		IssueID: jobB.Issue.ID, IssueKey: jobB.Issue.Key, WorktreeKey: keyB, ReadToken: fs.gitToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	if prepA.WorktreeDir == prepB.WorktreeDir {
		t.Fatalf("same-key issues shared worktree dir: %s", prepA.WorktreeDir)
	}

	r.saveWorktreeRecord(worktreeRecord{
		IssueID: jobA.Issue.ID, IssueKey: jobA.Issue.Key, WorktreeKey: keyA,
		RepoID: repo.RepoIdentity(jobA.Repo.GitHubID, jobA.Repo.Name), RepoName: jobA.Repo.Name,
		Branch: jobA.Repo.Branch, DefaultBranch: "main", BaseOID: prepA.BaseOID,
		UnpushedReason: "uncommitted changes", UnpushedBytes: 10,
	})
	r.saveWorktreeRecord(worktreeRecord{
		IssueID: jobB.Issue.ID, IssueKey: jobB.Issue.Key, WorktreeKey: keyB,
		RepoID: repo.RepoIdentity(jobB.Repo.GitHubID, jobB.Repo.Name), RepoName: jobB.Repo.Name,
		Branch: jobB.Repo.Branch, DefaultBranch: "main", BaseOID: prepB.BaseOID,
	})

	// Reported unpushed entry shows the issue key, never the folder name.
	snap := r.unpushedWorktreesSnapshot()
	if len(snap) != 1 || snap[0].IssueKey != "APP-1" {
		t.Fatalf("expected unpushed report with issue key APP-1, got %+v", snap)
	}

	// Ambiguous issue key + branch across two workspaces must not guess.
	if _, _, _, ambiguous := r.findWorktreeRecord("APP-1", "kura/app-1"); !ambiguous {
		t.Fatal("expected findWorktreeRecord to report ambiguity across two workspaces")
	}

	// Renaming the issue key keeps using the same record and folder for the same issue ID.
	jobARenamed := jobA
	jobARenamed.Issue.Key = "NEW-1"
	jobARenamed.Issue.FormerKeys = []string{"APP"}
	if got := r.resolveWorktreeKey(jobARenamed, false); got != keyA {
		t.Fatalf("expected renamed issue to keep worktree key %q, got %q", keyA, got)
	}
	if _, err := r.repo.Prepare(ctx, repo.PrepareRequest{
		RepoName: jobARenamed.Repo.Name, RepoID: repo.RepoIdentity(jobARenamed.Repo.GitHubID, jobARenamed.Repo.Name),
		CloneURL: jobARenamed.Repo.CloneURL, DefaultBranch: "main", Branch: jobARenamed.Repo.Branch,
		IssueID: jobARenamed.Issue.ID, IssueKey: jobARenamed.Issue.Key, FormerKeys: jobARenamed.Issue.FormerKeys,
		WorktreeKey: keyA, ReadToken: fs.gitToken,
	}); err != nil {
		t.Fatalf("Prepare after rename: %v", err)
	}

	// Changing the repository of an issue with unpushed work moves the old copy aside.
	if err := os.WriteFile(filepath.Join(prepA.WorktreeDir, "unsaved.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepMoved, err := r.repo.Prepare(ctx, repo.PrepareRequest{
		RepoName: jobB.Repo.Name, RepoID: repo.RepoIdentity(jobB.Repo.GitHubID, jobB.Repo.Name),
		CloneURL: jobB.Repo.CloneURL, DefaultBranch: "main", Branch: jobA.Repo.Branch,
		IssueID: jobA.Issue.ID, IssueKey: jobARenamed.Issue.Key, FormerKeys: jobARenamed.Issue.FormerKeys,
		WorktreeKey: keyA, ReadToken: fs.gitToken,
	})
	if err != nil {
		t.Fatalf("Prepare after repo change: %v", err)
	}
	if prepMoved.Reused || prepMoved.Displaced == nil {
		t.Fatalf("expected old dirty copy displaced on repo change, got %+v", prepMoved)
	}
	r.recordDisplacedWorktree(keyA, prepMoved.Displaced, jobARenamed.Issue.Key)
	r.wtMu.Lock()
	dispRec, ok := r.worktrees[prepMoved.Displaced.WorktreeKey]
	r.wtMu.Unlock()
	if !ok || !dispRec.Displaced || dispRec.RepoName != "alpha/private" || dispRec.UnpushedReason == "" {
		t.Fatalf("unexpected displaced record: ok=%v rec=%+v", ok, dispRec)
	}
	if strings.Contains(r.unpushedWorktreesSnapshot()[0].IssueKey, "aaaaaaaaaaaa") {
		t.Fatalf("folder name leaked into unpushed_worktrees: %+v", r.unpushedWorktreesSnapshot())
	}
}

func TestDisplacedMissingRecordActions(t *testing.T) {
	var mu sync.Mutex
	results := map[string]WorktreeActionResult{}
	fs := newFakeServer(t, "kura_runner_disp")
	origHandler := fs.srv.Config.Handler
	fs.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/api/v1/runner/worktrees/") && strings.HasSuffix(req.URL.Path, "/result") {
			id := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/api/v1/runner/worktrees/"), "/result")
			var res WorktreeActionResult
			_ = json.NewDecoder(req.Body).Decode(&res)
			mu.Lock()
			results[id] = res
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		origHandler.ServeHTTP(w, req)
	})

	r, err := New(Options{
		Dir:    t.TempDir(),
		Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_disp", Name: "r"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dispKey := "APP-5-1234567890ab-old-deadbeef"
	dispDir := filepath.Join(r.workDir, dispKey)
	if err := os.MkdirAll(dispDir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.saveWorktreeRecord(worktreeRecord{
		IssueKey:       "APP-5",
		WorktreeKey:    dispKey,
		Displaced:      true,
		UnpushedReason: "missing worktree record",
	})

	ctx := context.Background()
	r.runWorktreeAction(ctx, WorktreeAction{ID: "act-push", IssueKey: "APP-5", Action: "push"})
	mu.Lock()
	pushRes := results["act-push"]
	mu.Unlock()
	if pushRes.OK || !strings.Contains(pushRes.Detail, "only discard") {
		t.Fatalf("push must refuse displaced worktree with missing record, got %+v", pushRes)
	}

	r.runWorktreeAction(ctx, WorktreeAction{ID: "act-disc", IssueKey: "APP-5", Action: "discard"})
	mu.Lock()
	discRes := results["act-disc"]
	mu.Unlock()
	if !discRes.OK {
		t.Fatalf("discard should remove displaced worktree with missing record, got %+v", discRes)
	}
	if _, err := os.Stat(dispDir); !os.IsNotExist(err) {
		t.Fatalf("expected displaced directory removed, got err=%v", err)
	}
}
