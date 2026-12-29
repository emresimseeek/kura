package runner

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/emresimseeek/kura/internal/runner/program"
)

func setupControllableGitRemote(t *testing.T, token, repoName, branch string, rejectPush *atomic.Bool) (cloneURL, bareDir string) {
	t.Helper()
	root := t.TempDir()
	bareDir = filepath.Join(root, filepath.FromSlash(repoName)+".git")
	if err := os.MkdirAll(filepath.Dir(bareDir), 0o700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, "", "init", "--bare", "--initial-branch=main", bareDir)
	seed := t.TempDir()
	mustGit(t, "", "init", "--initial-branch=main", seed)
	if err := os.WriteFile(filepath.Join(seed, "README.md"), []byte("init\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", "README.md")
	mustGit(t, seed, "commit", "-m", "init")
	mustGit(t, seed, "push", bareDir, "HEAD:refs/heads/main")
	if branch != "" {
		mustGit(t, seed, "checkout", "-b", branch)
		if err := os.WriteFile(filepath.Join(seed, "base.txt"), []byte("base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mustGit(t, seed, "add", "base.txt")
		mustGit(t, seed, "commit", "-m", "branch base")
		mustGit(t, seed, "push", bareDir, "HEAD:refs/heads/"+branch)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "x-access-token" || p != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "unauth", http.StatusUnauthorized)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case strings.HasSuffix(rel, ".git/info/refs"):
			service := r.URL.Query().Get("service")
			if service == "git-receive-pack" && rejectPush != nil && rejectPush.Load() {
				http.Error(w, "push rejected by hook", http.StatusForbidden)
				return
			}
			sub := strings.TrimPrefix(service, "git-")
			out, err := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", "--advertise-refs", bareDir).Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
			hdr := "# service=" + service + "\n"
			fmt.Fprintf(w, "%04x%s0000", len(hdr)+4, hdr)
			_, _ = w.Write(out)
		case strings.HasSuffix(rel, ".git/git-upload-pack"), strings.HasSuffix(rel, ".git/git-receive-pack"):
			service := "git-upload-pack"
			sub := "upload-pack"
			if strings.HasSuffix(rel, ".git/git-receive-pack") {
				if rejectPush != nil && rejectPush.Load() {
					http.Error(w, "push rejected by hook", http.StatusForbidden)
					return
				}
				service = "git-receive-pack"
				sub = "receive-pack"
			}
			cmd := exec.CommandContext(r.Context(), "git", sub, "--stateless-rpc", bareDir)
			cmd.Stdin = r.Body
			out, err := cmd.Output()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-"+service+"-result")
			_, _ = w.Write(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/" + repoName + ".git", bareDir
}

func gitOut(t *testing.T, bareDir string, args ...string) string {
	t.Helper()
	cmdArgs := append([]string{"--git-dir", bareDir}, args...)
	out, err := exec.Command("git", cmdArgs...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func TestCreatedCommitsCarriedAcrossJobs(t *testing.T) {
	const (
		tok      = "kura_runner_created_commits"
		repoName = "acme/carry"
		branch   = "kura/kur-1"
		issueID  = "01a2c01c-966c-70d6-b5d4-ea385abd0001"
		issueKey = "KUR-1"
	)
	newJob := func(id, cloneURL string) Job {
		return Job{
			ID: id, Attempt: 1, Key: "k-" + id, MCPURL: "http://127.0.0.1/mcp",
			Reason:  "comment",
			Issue:   JobIssue{ID: issueID, Key: issueKey, Title: "Carry commits"},
			Project: JobProject{ID: "p1", Key: "KUR", Rights: RightsPullRequest},
			Program: program.Codex,
			Repo: &JobRepo{
				Name: repoName, CloneURL: cloneURL,
				DefaultBranch: "main", Branch: branch, ExpectNewBranch: true,
			},
		}
	}

	t.Run("refused_push_then_second_job_creates_and_pushes", func(t *testing.T) {
		fs1 := newFakeServer(t, tok)
		var rejectPush atomic.Bool
		rejectPush.Store(true)
		cloneURL, _ := setupControllableGitRemote(t, fs1.gitToken, repoName, "", &rejectPush)
		runnerDir := t.TempDir()
		stateDir := filepath.Join(runnerDir, "state")

		j1 := newJob("job-1", cloneURL)
		j1.MCPURL = fs1.srv.URL + "/mcp"
		end1, _ := runOnePushHeadJob(t, fs1, runnerDir, j1, func(workDir string) {
			if err := os.WriteFile(filepath.Join(workDir, "first.txt"), []byte("first\n"), 0o600); err != nil {
				t.Error(err)
			}
		}, false)
		if end1.Outcome != OutcomeFailed {
			t.Fatalf("expected job 1 push failure, got %+v", end1)
		}
		wtMap, err := loadWorktrees(stateDir)
		if err != nil {
			t.Fatalf("loadWorktrees: %v", err)
		}
		var wtKey string
		var c1 string
		for k, rec := range wtMap {
			wtKey = k
			if len(rec.CreatedCommits) != 1 {
				t.Fatalf("expected 1 persisted created commit after refused push, got %+v", rec.CreatedCommits)
			}
			c1 = rec.CreatedCommits[0]
		}
		if wtKey == "" || c1 == "" {
			t.Fatal("expected worktree record with c1 after job 1")
		}
		fs1.mu.Lock()
		prCount1 := len(fs1.prs)
		fs1.mu.Unlock()
		if prCount1 != 0 {
			t.Fatalf("expected no PR call after refused push, got %d", prCount1)
		}

		// Job 2 creates a second commit and pushes; both commits must be reported to /pull-request,
		// while job 2's commits_count only counts its own commit.
		rejectPush.Store(false)
		fs2 := newFakeServer(t, tok)
		j2 := newJob("job-2", cloneURL)
		j2.MCPURL = fs2.srv.URL + "/mcp"
		j2.Repo.ExpectNewBranch = false
		end2, _ := runOnePushHeadJob(t, fs2, runnerDir, j2, func(workDir string) {
			if err := os.WriteFile(filepath.Join(workDir, "second.txt"), []byte("second\n"), 0o600); err != nil {
				t.Error(err)
			}
		}, false)
		if end2.Outcome != OutcomeDone {
			t.Fatalf("expected job 2 done, got %+v", end2)
		}
		if end2.CommitsCount == nil || *end2.CommitsCount != 1 {
			t.Fatalf("expected job 2 commits_count=1, got %v", end2.CommitsCount)
		}
		fs2.mu.Lock()
		prs := slices.Clone(fs2.prs)
		fs2.mu.Unlock()
		if len(prs) != 1 {
			t.Fatalf("expected 1 PR call, got %d", len(prs))
		}
		c2 := strings.ToLower(prs[0].Head)
		if !slices.Contains(prs[0].Commits, c1) || !slices.Contains(prs[0].Commits, c2) {
			t.Fatalf("expected PR commits to contain c1=%s and c2=%s, got %v", c1, c2, prs[0].Commits)
		}
		wtMap, err = loadWorktrees(stateDir)
		if err != nil {
			t.Fatalf("loadWorktrees after PR: %v", err)
		}
		if got := wtMap[wtKey].CreatedCommits; len(got) != 0 {
			t.Fatalf("expected reported commits cleared from worktree record, got %v", got)
		}
	})

	t.Run("refused_push_then_second_job_pushes_same_commit", func(t *testing.T) {
		fs1 := newFakeServer(t, tok)
		var rejectPush atomic.Bool
		rejectPush.Store(true)
		cloneURL, _ := setupControllableGitRemote(t, fs1.gitToken, repoName, "", &rejectPush)
		runnerDir := t.TempDir()

		j1 := newJob("job-retry-1", cloneURL)
		j1.MCPURL = fs1.srv.URL + "/mcp"
		end1, _ := runOnePushHeadJob(t, fs1, runnerDir, j1, func(workDir string) {
			if err := os.WriteFile(filepath.Join(workDir, "only.txt"), []byte("only\n"), 0o600); err != nil {
				t.Error(err)
			}
		}, false)
		if end1.Outcome != OutcomeFailed {
			t.Fatalf("expected job 1 failed, got %+v", end1)
		}
		rejectPush.Store(false)
		fs2 := newFakeServer(t, tok)
		j2 := newJob("job-retry-2", cloneURL)
		j2.MCPURL = fs2.srv.URL + "/mcp"
		j2.Repo.ExpectNewBranch = false
		end2, _ := runOnePushHeadJob(t, fs2, runnerDir, j2, nil, false)
		if end2.Outcome != OutcomeDone {
			t.Fatalf("expected job 2 done, got %+v", end2)
		}
		if end2.CommitsCount != nil && *end2.CommitsCount != 0 {
			t.Fatalf("expected job 2 commits_count unset or 0, got %d", *end2.CommitsCount)
		}
		fs2.mu.Lock()
		prs := slices.Clone(fs2.prs)
		fs2.mu.Unlock()
		if len(prs) != 1 || !slices.Contains(prs[0].Commits, strings.ToLower(prs[0].Head)) {
			t.Fatalf("expected PR commits to report carried head commit, got %+v", prs)
		}
	})

	t.Run("foreign_remote_commit_not_reported", func(t *testing.T) {
		fs1 := newFakeServer(t, tok)
		var rejectPush atomic.Bool
		rejectPush.Store(true)
		cloneURL, bareDir := setupControllableGitRemote(t, fs1.gitToken, repoName, branch, &rejectPush)
		runnerDir := t.TempDir()

		j1 := newJob("job-f1", cloneURL)
		j1.MCPURL = fs1.srv.URL + "/mcp"
		j1.Repo.ExpectNewBranch = false
		end1, _ := runOnePushHeadJob(t, fs1, runnerDir, j1, func(workDir string) {
			if err := os.WriteFile(filepath.Join(workDir, "mine.txt"), []byte("mine\n"), 0o600); err != nil {
				t.Error(err)
			}
		}, false)
		if end1.Outcome != OutcomeFailed {
			t.Fatalf("expected job 1 failed, got %+v", end1)
		}
		foreignOID := strings.ToLower(pushForeignCommit(t, bareDir, branch, "foreign.txt", "foreign\n"))

		rejectPush.Store(false)
		fs2 := newFakeServer(t, tok)
		j2 := newJob("job-f2", cloneURL)
		j2.MCPURL = fs2.srv.URL + "/mcp"
		j2.Repo.ExpectNewBranch = false
		end2, _ := runOnePushHeadJob(t, fs2, runnerDir, j2, nil, false)
		if end2.Outcome != OutcomeDone {
			t.Fatalf("expected job 2 done, got %+v", end2)
		}
		fs2.mu.Lock()
		prs := slices.Clone(fs2.prs)
		fs2.mu.Unlock()
		if len(prs) != 1 {
			t.Fatalf("expected 1 PR call, got %d", len(prs))
		}
		if slices.Contains(prs[0].Commits, foreignOID) {
			t.Fatalf("foreign commit %s must not be reported in PR commits %v", foreignOID, prs[0].Commits)
		}
		mergeOID := strings.ToLower(prs[0].Head)
		mergeP1 := gitOut(t, bareDir, "rev-parse", mergeOID+"^1")
		mergeP2 := gitOut(t, bareDir, "rev-parse", mergeOID+"^2")
		if mergeP2 != foreignOID {
			t.Fatalf("expected merge %s second parent %s, got %s", mergeOID, foreignOID, mergeP2)
		}
		if len(prs[0].Commits) != 2 || !slices.Contains(prs[0].Commits, mergeP1) || !slices.Contains(prs[0].Commits, mergeOID) {
			t.Fatalf("expected only job 1's commit (%s) and runner merge commit (%s) in PR commits, got %v", mergeP1, mergeOID, prs[0].Commits)
		}
	})

	t.Run("remote_branch_merge_commit_recorded_without_remote_commit", func(t *testing.T) {
		fs1 := newFakeServer(t, tok)
		var rejectPush atomic.Bool
		rejectPush.Store(true)
		cloneURL, bareDir := setupControllableGitRemote(t, fs1.gitToken, repoName, branch, &rejectPush)
		runnerDir := t.TempDir()
		stateDir := filepath.Join(runnerDir, "state")

		j1 := newJob("job-rm-1", cloneURL)
		j1.MCPURL = fs1.srv.URL + "/mcp"
		j1.Repo.ExpectNewBranch = false
		end1, _ := runOnePushHeadJob(t, fs1, runnerDir, j1, func(workDir string) {
			if err := os.WriteFile(filepath.Join(workDir, "mine.txt"), []byte("mine\n"), 0o600); err != nil {
				t.Error(err)
			}
		}, false)
		if end1.Outcome != OutcomeFailed {
			t.Fatalf("expected job 1 push failure, got %+v", end1)
		}
		wtMap, err := loadWorktrees(stateDir)
		if err != nil {
			t.Fatalf("loadWorktrees: %v", err)
		}
		var wtKey, c1 string
		for k, rec := range wtMap {
			wtKey = k
			if len(rec.CreatedCommits) != 1 {
				t.Fatalf("expected 1 persisted created commit after job 1, got %v", rec.CreatedCommits)
			}
			c1 = rec.CreatedCommits[0]
		}
		if wtKey == "" || c1 == "" {
			t.Fatal("expected worktree record with c1 after job 1")
		}

		// Remote branch advances (e.g. follow action or foreign push) while c1 stays local.
		remoteOID := strings.ToLower(pushForeignCommit(t, bareDir, branch, "remote.txt", "remote\n"))

		rejectPush.Store(false)
		fs2 := newFakeServer(t, tok)
		j2 := newJob("job-rm-2", cloneURL)
		j2.MCPURL = fs2.srv.URL + "/mcp"
		j2.Repo.ExpectNewBranch = false
		end2, _ := runOnePushHeadJob(t, fs2, runnerDir, j2, func(workDir string) {
			if err := os.WriteFile(filepath.Join(workDir, "second.txt"), []byte("second\n"), 0o600); err != nil {
				t.Error(err)
			}
		}, false)
		if end2.Outcome != OutcomeDone {
			t.Fatalf("expected job 2 done, got %+v", end2)
		}
		fs2.mu.Lock()
		prs := slices.Clone(fs2.prs)
		fs2.mu.Unlock()
		if len(prs) != 1 {
			t.Fatalf("expected 1 PR call, got %d", len(prs))
		}
		c2 := strings.ToLower(prs[0].Head)
		mergeOID := strings.ToLower(strings.TrimSpace(gitOut(t, bareDir, "rev-parse", c2+"^1")))
		mergeP1 := strings.ToLower(strings.TrimSpace(gitOut(t, bareDir, "rev-parse", mergeOID+"^1")))
		mergeP2 := strings.ToLower(strings.TrimSpace(gitOut(t, bareDir, "rev-parse", mergeOID+"^2")))
		if mergeP1 != c1 || mergeP2 != remoteOID {
			t.Fatalf("expected merge %s parents (%s, %s), got (%s, %s)", mergeOID, c1, remoteOID, mergeP1, mergeP2)
		}
		if !slices.Contains(prs[0].Commits, c1) || !slices.Contains(prs[0].Commits, mergeOID) || !slices.Contains(prs[0].Commits, c2) {
			t.Fatalf("expected PR commits to contain c1=%s, merge=%s, c2=%s; got %v", c1, mergeOID, c2, prs[0].Commits)
		}
		if slices.Contains(prs[0].Commits, remoteOID) {
			t.Fatalf("remote commit %s must not be reported in PR commits %v", remoteOID, prs[0].Commits)
		}
		wtMap, err = loadWorktrees(stateDir)
		if err != nil {
			t.Fatalf("loadWorktrees after PR: %v", err)
		}
		if got := wtMap[wtKey].CreatedCommits; len(got) != 0 {
			t.Fatalf("expected reported commits cleared from worktree record, got %v", got)
		}
	})

	t.Run("leftover_edits_commit_before_merge_recorded_without_foreign_commit", func(t *testing.T) {
		fs1 := newFakeServer(t, tok)
		var rejectPush atomic.Bool
		rejectPush.Store(true)
		cloneURL, bareDir := setupControllableGitRemote(t, fs1.gitToken, repoName, branch, &rejectPush)
		runnerDir := t.TempDir()
		stateDir := filepath.Join(runnerDir, "state")

		j1 := newJob("job-lo-1", cloneURL)
		j1.MCPURL = fs1.srv.URL + "/mcp"
		j1.Repo.ExpectNewBranch = false
		end1, _ := runOnePushHeadJob(t, fs1, runnerDir, j1, func(workDir string) {
			if err := os.WriteFile(filepath.Join(workDir, "mine.txt"), []byte("mine\n"), 0o600); err != nil {
				t.Error(err)
			}
		}, false)
		if end1.Outcome != OutcomeFailed {
			t.Fatalf("expected job 1 push failure, got %+v", end1)
		}
		wtMap, err := loadWorktrees(stateDir)
		if err != nil {
			t.Fatalf("loadWorktrees: %v", err)
		}
		var wtKey, c1 string
		for k, rec := range wtMap {
			wtKey = k
			if len(rec.CreatedCommits) != 1 {
				t.Fatalf("expected 1 persisted created commit after job 1, got %v", rec.CreatedCommits)
			}
			c1 = rec.CreatedCommits[0]
		}
		if wtKey == "" || c1 == "" {
			t.Fatal("expected worktree record with c1 after job 1")
		}

		// Simulate leftover uncommitted edits in the worktree before Integrate merges a remote commit.
		leftoverPath := filepath.Join(runnerDir, "work", wtKey, "leftover.txt")
		if err := os.WriteFile(leftoverPath, []byte("leftover\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		foreignOID := strings.ToLower(pushForeignCommit(t, bareDir, branch, "foreign.txt", "foreign\n"))

		rejectPush.Store(false)
		fs2 := newFakeServer(t, tok)
		j2 := newJob("job-lo-2", cloneURL)
		j2.MCPURL = fs2.srv.URL + "/mcp"
		j2.Repo.ExpectNewBranch = false
		end2, _ := runOnePushHeadJob(t, fs2, runnerDir, j2, nil, false)
		if end2.Outcome != OutcomeDone {
			t.Fatalf("expected job 2 done, got %+v", end2)
		}
		fs2.mu.Lock()
		prs := slices.Clone(fs2.prs)
		fs2.mu.Unlock()
		if len(prs) != 1 {
			t.Fatalf("expected 1 PR call, got %d", len(prs))
		}
		mergeOID := strings.ToLower(prs[0].Head)
		leftoverOID := strings.ToLower(strings.TrimSpace(gitOut(t, bareDir, "rev-parse", mergeOID+"^1")))
		mergeP2 := strings.ToLower(strings.TrimSpace(gitOut(t, bareDir, "rev-parse", mergeOID+"^2")))
		leftoverParent := strings.ToLower(strings.TrimSpace(gitOut(t, bareDir, "rev-parse", leftoverOID+"^1")))
		if leftoverParent != c1 || mergeP2 != foreignOID {
			t.Fatalf("unexpected commit graph: c1=%s leftover=%s (parent=%s) merge=%s (p2=%s foreign=%s)", c1, leftoverOID, leftoverParent, mergeOID, mergeP2, foreignOID)
		}
		if !slices.Contains(prs[0].Commits, c1) || !slices.Contains(prs[0].Commits, leftoverOID) || !slices.Contains(prs[0].Commits, mergeOID) {
			t.Fatalf("expected PR commits to contain c1=%s, leftover=%s, merge=%s; got %v", c1, leftoverOID, mergeOID, prs[0].Commits)
		}
		if slices.Contains(prs[0].Commits, foreignOID) {
			t.Fatalf("foreign commit %s must not be reported in PR commits %v", foreignOID, prs[0].Commits)
		}
		wtMap, err = loadWorktrees(stateDir)
		if err != nil {
			t.Fatalf("loadWorktrees after PR: %v", err)
		}
		if got := wtMap[wtKey].CreatedCommits; len(got) != 0 {
			t.Fatalf("expected reported commits cleared from worktree record, got %v", got)
		}
	})

	t.Run("displaced_and_replaced_records_do_not_leak_commits", func(t *testing.T) {
		r, err := New(Options{
			Dir:    t.TempDir(),
			Config: Config{ServerURL: "http://127.0.0.1:1", Token: tok, Name: "r"},
		})
		if err != nil {
			t.Fatal(err)
		}
		job := newJob("job-meta", "http://127.0.0.1/acme/carry.git")
		r.recordWorktreeCreatedCommit("wt-1", job, "base0", "", "AAAA")
		if got := r.worktreeCreatedCommits("wt-1", job); !slices.Equal(got, []string{"aaaa"}) {
			t.Fatalf("expected [aaaa], got %v", got)
		}
		// saveWorktreeRecord with empty CreatedCommits preserves prev.CreatedCommits for same identity.
		r.saveWorktreeRecord(worktreeRecord{
			IssueID: job.Issue.ID, IssueKey: job.Issue.Key, WorktreeKey: "wt-1",
			RepoName: job.Repo.Name, Branch: job.Repo.Branch, DefaultBranch: job.Repo.DefaultBranch,
		})
		if got := r.worktreeCreatedCommits("wt-1", job); !slices.Equal(got, []string{"aaaa"}) {
			t.Fatalf("expected saveWorktreeRecord to keep [aaaa], got %v", got)
		}
		// Different branch never inherits commits.
		otherBranch := job
		otherRepo := *job.Repo
		otherRepo.Branch = "kura/kur-1-2"
		otherBranch.Repo = &otherRepo
		if got := r.worktreeCreatedCommits("wt-1", otherBranch); len(got) != 0 {
			t.Fatalf("expected no commits for different branch, got %v", got)
		}
		// Displaced record never leaks commits.
		_ = r.updateWorktrees(func(list map[string]worktreeRecord) bool {
			rec := list["wt-1"]
			rec.Displaced = true
			list["wt-1"] = rec
			return true
		})
		if got := r.worktreeCreatedCommits("wt-1", job); len(got) != 0 {
			t.Fatalf("expected no commits for displaced record, got %v", got)
		}
		// mergeCommitLists caps to the newest limit entries.
		prev := make([]string, 95)
		for i := range prev {
			prev[i] = fmt.Sprintf("%040x", i+1)
		}
		cur := make([]string, 10)
		for i := range cur {
			cur[i] = fmt.Sprintf("%040x", 100+i)
		}
		merged := mergeCommitLists(prev, cur, maxCreatedCommits)
		if len(merged) != maxCreatedCommits || merged[0] != fmt.Sprintf("%040x", 6) || merged[len(merged)-1] != cur[len(cur)-1] {
			t.Fatalf("unexpected capped merge result: len=%d first=%s last=%s", len(merged), merged[0], merged[len(merged)-1])
		}
	})
}
