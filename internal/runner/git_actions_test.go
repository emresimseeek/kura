package runner

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func TestRunGitActionWithReadOnlyJob(t *testing.T) {
	runGit := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	setupRemote := func(t *testing.T, token, repoName, branch string) (cloneURL, bare, oldHead, main2 string) {
		t.Helper()
		cloneURL, bare = startLocalGitRemoteBare(t, token, repoName)
		work := t.TempDir()
		runGit(t, work, "clone", bare, "repo")
		repoDir := filepath.Join(work, "repo")
		runGit(t, repoDir, "checkout", "-b", branch)
		if err := os.WriteFile(filepath.Join(repoDir, "feature.txt"), []byte("feature\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, repoDir, "add", "feature.txt")
		runGit(t, repoDir, "commit", "-m", "feature")
		oldHead = runGit(t, repoDir, "rev-parse", "HEAD")
		runGit(t, repoDir, "push", "origin", branch)

		runGit(t, repoDir, "checkout", "main")
		if err := os.WriteFile(filepath.Join(repoDir, "main2.txt"), []byte("main2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, repoDir, "add", "main2.txt")
		runGit(t, repoDir, "commit", "-m", "main2")
		main2 = runGit(t, repoDir, "rev-parse", "HEAD")
		runGit(t, repoDir, "push", "origin", "main")
		return cloneURL, bare, oldHead, main2
	}

	newTestRunner := func(t *testing.T, srvURL, token string, prog program.Program) *Runner {
		t.Helper()
		stateDir := t.TempDir()
		r, err := New(Options{
			Dir: stateDir,
			Config: Config{
				ServerURL: srvURL,
				Token:     token,
				Name:      "r",
			},
			Programs: map[string]program.Program{program.Codex: prog},
			Log:      slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.releaseProcessLock)
		return r
	}

	newActionServer := func(t *testing.T, token, gitToken string, pushHook func()) (*httptest.Server, chan GitActionResult) {
		t.Helper()
		resCh := make(chan GitActionResult, 4)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch {
			case r.URL.Path == "/api/v1/runner/poll":
				_ = json.NewEncoder(w).Encode(PollResponse{})
			case strings.HasSuffix(r.URL.Path, "/git"):
				var req struct {
					For string `json:"for"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				if strings.Contains(r.URL.Path, "/git-actions/") && req.For == "push" && pushHook != nil {
					pushHook()
				}
				_ = json.NewEncoder(w).Encode(GitTokenResponse{Token: gitToken, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
			case strings.HasSuffix(r.URL.Path, "/result") && strings.Contains(r.URL.Path, "/git-actions/"):
				var res GitActionResult
				_ = json.NewDecoder(r.Body).Decode(&res)
				resCh <- res
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(r.URL.Path, "/end"):
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(r.URL.Path, "/steps"):
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		t.Cleanup(srv.Close)
		return srv, resCh
	}

	t.Run("read_only_review_and_merge_jobs_do_not_take_over_follow_and_lock_transfers", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			reason   string
			readOnly bool
		}{
			{"review", "review", true},
			{"merge_without_flag", "merge", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				const token = "kura_runner_ro"
				const gitToken = "fake_git_token_ro"
				const branch = "kura/kur-397"
				cloneURL, bare, oldHead, main2 := setupRemote(t, gitToken, "acme/ro-"+tc.name, branch)

				pushEntered := make(chan struct{}, 1)
				allowPush := make(chan struct{})
				var pushOnce sync.Once
				srv, resCh := newActionServer(t, token, gitToken, func() {
					pushOnce.Do(func() {
						pushEntered <- struct{}{}
						<-allowPush
					})
				})

				started := make(chan struct{}, 1)
				releaseJob := make(chan struct{})
				prog := &wrapSessionProgram{
					name: program.Codex,
					start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
						cs := &captureSendSession{fakeSession: newFakeSession("s-ro"), sentCh: make(chan string, 2)}
						started <- struct{}{}
						go func() {
							<-releaseJob
							close(cs.events)
						}()
						return cs, nil
					},
				}
				r := newTestRunner(t, srv.URL, token, prog)

				roJob := Job{
					ID:      "job-ro-1",
					Attempt: 1,
					Key:     "kura_job_ro",
					MCPURL:  srv.URL + "/mcp",
					Program: program.Codex,
					Reason:  tc.reason,
					Prompt:  "review",
					Issue:   JobIssue{ID: "iss-1", Key: "KUR-397", Title: "behind main"},
					Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsFull, ReadOnly: tc.readOnly},
					Repo:    &JobRepo{Name: "acme/ro-" + tc.name, CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
				}
				if !r.startJob(roJob) {
					t.Fatal("failed to start read-only job")
				}
				<-started

				act := GitAction{
					ID:            "ga-ro-1",
					Kind:          "follow",
					IssueID:       roJob.Issue.ID,
					IssueKey:      roJob.Issue.Key,
					RepoName:      roJob.Repo.Name,
					CloneURL:      cloneURL,
					Branch:        branch,
					DefaultBranch: "main",
					TargetBranch:  "main",
					ExpectedHead:  oldHead,
					TargetSHA:     main2,
					AuthorName:    "Bot",
					AuthorEmail:   "bot@example.com",
				}
				var wg sync.WaitGroup
				wg.Add(1)
				r.auxOps.Add(1)
				go func() {
					defer wg.Done()
					r.runGitAction(t.Context(), act)
				}()

				select {
				case <-pushEntered:
				case <-time.After(15 * time.Second):
					t.Fatal("expected FollowMerge to run while read-only job is active")
				}

				// The read-only job must not have received a target sync request.
				if rj := r.findActiveJobForIssue(roJob.Issue.ID, roJob.Issue.Key); rj != nil && rj.hasPendingTargetSync() {
					t.Fatal("read-only job must not take over pending target sync")
				}

				// Finish the read-only job while FollowMerge is paused before pushing.
				// Lock ownership must transfer to the git action so a writable job cannot start yet.
				roRJ := r.findActiveJobForIssue(roJob.Issue.ID, roJob.Issue.Key)
				close(releaseJob)
				if roRJ != nil {
					<-roRJ.done
				}
				writerJob := roJob
				writerJob.ID = "job-w-1"
				writerJob.Reason = "assigned"
				writerJob.Project.ReadOnly = false
				if r.startJob(writerJob) {
					t.Fatal("expected writable job refused while concurrent git action holds transferred issue lock")
				}

				close(allowPush)
				var res GitActionResult
				select {
				case res = <-resCh:
				case <-time.After(15 * time.Second):
					t.Fatal("timed out waiting for git action result")
				}
				wg.Wait()
				if res.Status != "merged" || res.HeadOID == "" || res.HeadOID == oldHead {
					t.Fatalf("expected merged result with new head, got %+v", res)
				}
				if got := runGit(t, bare, "rev-parse", "refs/heads/"+branch); got != res.HeadOID {
					t.Fatalf("remote branch head = %s, want %s", got, res.HeadOID)
				}

				// After FollowMerge finishes, the issue lock must be released.
				releaseJob = make(chan struct{})
				if !r.startJob(writerJob) {
					t.Fatal("expected writable job to start after git action released lock")
				}
				<-started
				wRJ := r.findActiveJobForIssue(writerJob.Issue.ID, writerJob.Issue.Key)
				close(releaseJob)
				if wRJ != nil {
					<-wRJ.done
				}
			})
		}
	})

	t.Run("writable_job_keeps_taking_over_follow", func(t *testing.T) {
		const token = "kura_runner_wr"
		const gitToken = "fake_git_token_wr"
		const branch = "kura/kur-398"
		cloneURL, _, oldHead, main2 := setupRemote(t, gitToken, "acme/wr", branch)
		srv, resCh := newActionServer(t, token, gitToken, nil)

		started := make(chan struct{}, 1)
		releaseJob := make(chan struct{})
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-wr"), sentCh: make(chan string, 2)}
				started <- struct{}{}
				go func() {
					<-releaseJob
					close(cs.events)
				}()
				return cs, nil
			},
		}
		r := newTestRunner(t, srv.URL, token, prog)
		wJob := Job{
			ID:      "job-wr-1",
			Attempt: 1,
			Key:     "kura_job_wr",
			MCPURL:  srv.URL + "/mcp",
			Program: program.Codex,
			Reason:  "assigned",
			Prompt:  "code",
			Issue:   JobIssue{ID: "iss-2", Key: "KUR-398", Title: "active writer"},
			Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsFull},
			Repo:    &JobRepo{Name: "acme/wr", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
		}
		if !r.startJob(wJob) {
			t.Fatal("failed to start writable job")
		}
		<-started

		act := GitAction{
			ID:            "ga-wr-1",
			Kind:          "follow",
			IssueID:       wJob.Issue.ID,
			IssueKey:      wJob.Issue.Key,
			RepoName:      wJob.Repo.Name,
			CloneURL:      cloneURL,
			Branch:        branch,
			DefaultBranch: "main",
			TargetBranch:  "main",
			ExpectedHead:  oldHead,
			TargetSHA:     main2,
		}
		var wg sync.WaitGroup
		wg.Add(1)
		r.auxOps.Add(1)
		go func() {
			defer wg.Done()
			r.runGitAction(t.Context(), act)
		}()

		var res GitActionResult
		select {
		case res = <-resCh:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for deferred result")
		}
		wg.Wait()
		if res.Status != "deferred" || res.Detail != "active job will merge between turns" {
			t.Fatalf("expected deferred handoff for writable job, got %+v", res)
		}
		rj := r.findActiveJobForIssue(wJob.Issue.ID, wJob.Issue.Key)
		if rj == nil || !rj.hasPendingTargetSync() {
			t.Fatal("expected writable job to hold pending target sync")
		}
		close(releaseJob)
		<-rj.done
	})

	t.Run("deferred_action_passes_squash_bases_to_job_merge_and_logs_base", func(t *testing.T) {
		const token = "kura_runner_sq"
		const gitToken = "fake_git_token_sq"
		const branch = "kura/kur-447"
		cloneURL, bare := startLocalGitRemoteBare(t, gitToken, "acme/sq-sync")
		work := t.TempDir()
		runGit(t, work, "clone", bare, "repo")
		repoDir := filepath.Join(work, "repo")
		if err := os.WriteFile(filepath.Join(repoDir, "base.txt"), []byte("base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, repoDir, "add", "base.txt")
		runGit(t, repoDir, "commit", "-m", "base")
		runGit(t, repoDir, "push", "origin", "main")

		// Lower PR #180.
		runGit(t, repoDir, "checkout", "-b", "kura/pr-180")
		if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("alpha\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, repoDir, "add", "a.txt")
		runGit(t, repoDir, "commit", "-m", "pr180")
		prHead := runGit(t, repoDir, "rev-parse", "HEAD")

		// Branch carries complete pr180 head + own commit.
		runGit(t, repoDir, "checkout", "-b", branch)
		if err := os.WriteFile(filepath.Join(repoDir, "b.txt"), []byte("beta\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, repoDir, "add", "b.txt")
		runGit(t, repoDir, "commit", "-m", "branch work")
		branchHead := runGit(t, repoDir, "rev-parse", "HEAD")
		runGit(t, repoDir, "push", "origin", branch)

		// Squash PR #180 into main with an adjustment so naive merge conflicts on a.txt.
		runGit(t, repoDir, "checkout", "main")
		runGit(t, repoDir, "merge", "--squash", "kura/pr-180")
		if err := os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("alpha squashed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		runGit(t, repoDir, "add", "a.txt")
		runGit(t, repoDir, "commit", "-m", "squash pr180")
		squashSHA := runGit(t, repoDir, "rev-parse", "HEAD")
		runGit(t, repoDir, "push", "origin", "main")

		var stepsMu sync.Mutex
		var stepBodies []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch {
			case r.URL.Path == "/api/v1/runner/poll":
				_ = json.NewEncoder(w).Encode(PollResponse{})
			case strings.HasSuffix(r.URL.Path, "/git"):
				_ = json.NewEncoder(w).Encode(GitTokenResponse{Token: gitToken, ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
			case strings.HasSuffix(r.URL.Path, "/steps"):
				var req struct {
					Steps []Step `json:"steps"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				stepsMu.Lock()
				for _, st := range req.Steps {
					stepBodies = append(stepBodies, st.Title+": "+st.Body)
				}
				stepsMu.Unlock()
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		}))
		t.Cleanup(srv.Close)

		started := make(chan struct{}, 1)
		releaseJob := make(chan struct{})
		prog := &wrapSessionProgram{
			name: program.Codex,
			start: func(_ context.Context, _ program.Spec) (*captureSendSession, error) {
				cs := &captureSendSession{fakeSession: newFakeSession("s-sq"), sentCh: make(chan string, 2)}
				started <- struct{}{}
				go func() {
					<-releaseJob
					close(cs.events)
				}()
				return cs, nil
			},
		}
		r := newTestRunner(t, srv.URL, token, prog)
		wJob := Job{
			ID:      "job-sq-1",
			Attempt: 1,
			Key:     "kura_job_sq",
			MCPURL:  srv.URL + "/mcp",
			Program: program.Codex,
			Reason:  "assigned",
			Prompt:  "code",
			Issue:   JobIssue{ID: "iss-sq", Key: "KUR-447", Title: "sq sync"},
			Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsFull},
			Repo:    &JobRepo{Name: "acme/sq-sync", CloneURL: cloneURL, DefaultBranch: "main", Branch: branch},
		}
		if !r.startJob(wJob) {
			t.Fatal("failed to start writable job")
		}
		<-started

		act := GitAction{
			ID:            "ga-sq-1",
			Kind:          "retarget",
			IssueID:       wJob.Issue.ID,
			IssueKey:      wJob.Issue.Key,
			RepoName:      wJob.Repo.Name,
			CloneURL:      cloneURL,
			Branch:        branch,
			DefaultBranch: "main",
			TargetBranch:  "main",
			ExpectedHead:  branchHead,
			TargetSHA:     squashSHA,
			SquashBases:   []repo.SquashBase{{PRNumber: 180, HeadSHA: prHead, SquashSHA: squashSHA}},
		}
		r.auxOps.Add(1)
		r.runGitAction(t.Context(), act)

		rj := r.findActiveJobForIssue(wJob.Issue.ID, wJob.Issue.Key)
		if rj == nil {
			t.Fatal("expected active job")
		}
		gotBases := rj.squashBasesFor("main", false)
		if len(gotBases) != 1 || gotBases[0].HeadSHA != prHead || gotBases[0].PRNumber != 180 {
			t.Fatalf("expected squash base from deferred action, got %+v", gotBases)
		}
		if len(rj.squashBasesFor("kura/other", false)) != 0 || len(rj.squashBasesFor("main", true)) != 0 {
			t.Fatal("expected squash bases only for default branch merges")
		}
		// Run integrateTarget directly to verify the job step names the base.
		if err := rj.integrateTarget(squashSHA, "main", false); err != nil {
			t.Fatalf("integrateTarget failed: %v", err)
		}
		close(releaseJob)
		<-rj.done

		wantNote := "Merged main: "
		wantBase := repo.FormatMergeBaseNote(prHead, 180)
		found := false
		stepsMu.Lock()
		for _, s := range stepBodies {
			if strings.HasPrefix(s, wantNote) && strings.Contains(s, wantBase) {
				found = true
				break
			}
		}
		gotSteps := append([]string(nil), stepBodies...)
		stepsMu.Unlock()
		if !found {
			t.Fatalf("expected step with %q and %q, got %v", wantNote, wantBase, gotSteps)
		}
	})
}
