package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func TestConfigFinishMinutes(t *testing.T) {
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")
	dir := t.TempDir()
	raw := `{"server_url":"https://kura.example","token":"tok","name":"r1"}`
	if err := os.WriteFile(ConfigPath(dir), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FinishMinutes != nil || cfg.finishMinutes() != DefaultFinishMinutes {
		t.Fatalf("got FinishMinutes=%v effective=%d, want nil/%d", cfg.FinishMinutes, cfg.finishMinutes(), DefaultFinishMinutes)
	}

	// Explicit 0 round-trips through JSON as non-nil 0.
	cfg.FinishMinutes = intPtrVal(0)
	if err := SaveConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.FinishMinutes == nil || *loaded.FinishMinutes != 0 || loaded.finishMinutes() != 0 {
		t.Fatalf("expected loaded 0, got %v", loaded.FinishMinutes)
	}

	// Positive value round-trips.
	cfg.FinishMinutes = intPtrVal(45)
	if err := SaveConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadConfig(dir)
	if err != nil || loaded.finishMinutes() != 45 {
		t.Fatalf("expected 45, got %d (err=%v)", loaded.finishMinutes(), err)
	}

	// Environment variable overrides runner.json and clamps bounds.
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "15")
	if got := loaded.finishMinutes(); got != 15 {
		t.Fatalf("env override: got %d, want 15", got)
	}
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "0")
	if got := loaded.finishMinutes(); got != 0 {
		t.Fatalf("env 0: got %d, want 0", got)
	}
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "99999")
	if got := loaded.finishMinutes(); got != MaxFinishMinutes {
		t.Fatalf("env clamp max: got %d, want %d", got, MaxFinishMinutes)
	}
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "-5")
	if got := loaded.finishMinutes(); got != 0 {
		t.Fatalf("env clamp min: got %d, want 0", got)
	}
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "not-a-number")
	if got := loaded.finishMinutes(); got != 45 {
		t.Fatalf("invalid env fallback: got %d, want 45", got)
	}
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")

	// Out-of-range values rejected by both SaveConfig and LoadConfig.
	for _, bad := range []int{-1, MaxFinishMinutes + 1} {
		cfg.FinishMinutes = intPtrVal(bad)
		if err := SaveConfig(dir, cfg); err == nil {
			t.Fatalf("SaveConfig accepted invalid finish_minutes=%d", bad)
		}
		badJSON := `{"server_url":"https://kura.example","token":"tok","name":"r1","finish_minutes":` + jsonInt(bad) + `}`
		if err := os.WriteFile(ConfigPath(dir), []byte(badJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(dir); err == nil {
			t.Fatalf("LoadConfig accepted invalid finish_minutes=%d", bad)
		}
	}
}

func startFakeBuildWorker(t *testing.T, onRun func(req buildproto.WorkerMsg) (int, string)) string {
	t.Helper()
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var first buildproto.WorkerMsg
				if err := buildproto.ReadFrame(conn, &first); err != nil {
					return
				}
				switch first.Type {
				case buildproto.MsgHealth:
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
						Type:     buildproto.MsgHealth,
						Protocol: buildproto.ProtocolVersion,
						OK:       true,
						Version:  "test",
					})
				case buildproto.MsgList:
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				case buildproto.MsgCancel, buildproto.MsgRemove:
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				case buildproto.MsgRun:
					for {
						var m buildproto.WorkerMsg
						if err := buildproto.ReadFrame(conn, &m); err != nil {
							return
						}
						if m.Type == buildproto.MsgRunStart {
							break
						}
					}
					code, out := 0, "ok\n"
					if onRun != nil {
						code, out = onRun(first)
					}
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{Type: buildproto.MsgOutput, ID: first.ID, Data: []byte(out)})
					_ = buildproto.WriteFrame(conn, buildproto.WorkerMsg{
						Type:     buildproto.MsgDone,
						ID:       first.ID,
						ExitCode: code,
						SetupOK:  true,
					})
				}
			}(c)
		}
	}()
	return sock
}

func TestReplacedRunnerFinishesJobWithFollowUpBuildCommitPushPR(t *testing.T) {
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")
	fs := newFakeServer(t, "kura_runner_fin")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/fin")
	dir := filepath.Join(filepath.Dir(shortRunnerSock(t)), "r")

	var buildRan atomic.Bool
	workerSock := startFakeBuildWorker(t, func(req buildproto.WorkerMsg) (int, string) {
		buildRan.Store(true)
		return 0, "tests passed\n"
	})

	started := make(chan struct{})
	followUpSent := make(chan struct{})
	proceedBuild := make(chan struct{})
	workDone := make(chan struct{})
	var workDir string
	var progStarts atomic.Int32
	var receivedInput atomic.Bool
	sess := newFakeSession("sess-fin-1")

	prog := &fakeProgram{
		name:   program.Codex,
		status: program.Status{Version: "1.0.0", SignedIn: true},
		onStart: func(ctx context.Context, spec program.Spec) (*fakeSession, error) {
			progStarts.Add(1)
			workDir = spec.Dir
			close(started)
			go func() {
				defer close(workDone)
				<-proceedBuild
				// Use the real per-job build socket registered by job.go instead of
				// calling registerJob a second time (which deadlocks on copyLock).
				if spec.BuildMCP == nil {
					t.Errorf("expected spec.BuildMCP configured for job")
					close(sess.events)
					return
				}
				conn, err := net.Dial("unix", spec.BuildMCP.Env["KURA_BUILD_JOB_SOCKET"])
				if err != nil {
					t.Errorf("dial job build socket: %v", err)
					close(sess.events)
					return
				}
				err = buildproto.WriteFrame(conn, buildproto.JobRPCRequest{
					Token:          spec.BuildMCP.Env["KURA_BUILD_JOB_TOKEN"],
					Method:         "run_build",
					Command:        "go test ./...",
					TimeoutMinutes: 5,
					WaitSeconds:    30,
				})
				var res buildproto.JobRPCResponse
				if err == nil {
					err = buildproto.ReadFrame(conn, &res)
				}
				_ = conn.Close()
				if err != nil || !res.OK || res.ExitCode == nil || *res.ExitCode != 0 {
					t.Errorf("build while finishing failed: err=%v res=%+v", err, res)
				}
				if err := os.WriteFile(filepath.Join(workDir, "feature.txt"), []byte("done while finishing\n"), 0o600); err != nil {
					t.Errorf("write file: %v", err)
				}
				sess.res = program.Result{Outcome: program.Done}
				sess.events <- program.Event{Kind: program.Text, Title: "Answer", Body: "Finished work.\n\nCommit: feat: finish job after replace\nPR-Title: feat: finish job after replace\nPR-Body:\nCompleted during finishing.\nEnd-PR\n"}
				sess.events <- program.Event{Kind: program.Turn, Title: "turn done"}
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var stage atomic.Int32 // 0=hand job-1, 1=enter finishing, 2=send follow-up, 3=hold until wakePoll/empty
	var seenFinishingPoll atomic.Bool
	var seenFinalEmpty atomic.Bool
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
		switch stage.Load() {
		case 0:
			if req.Finishing == nil || *req.Finishing {
				t.Errorf("poll 1: expected finishing=false, got %v", req.Finishing)
			}
			stage.Store(1)
			_ = json.NewEncoder(w).Encode(PollResponse{
				MaxJobs: 2,
				Jobs: []Job{{
					ID: "job-1", Attempt: 1, Key: "kura_job_1", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "iss-1", Key: "KUR-1", Title: "Finish job"},
					Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsPullRequest, Build: true, BuildMinutes: 5},
					Agent:   JobAgent{ID: "ag-1", Name: "Bot", GitName: "Bot", GitEmail: "bot@example.com"},
					Program: program.Codex,
					Prompt:  "do work",
					Repo:    &JobRepo{Name: "acme/fin", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-1"},
				}},
			})
			return true
		case 1:
			select {
			case <-started:
			case <-r.Context().Done():
				return true
			}
			// Simulate replacement by a new runner: server puts us into finishing mode
			// and also attach bogus new work to verify the runner ignores it.
			stage.Store(2)
			_ = json.NewEncoder(w).Encode(PollResponse{
				MaxJobs:   2,
				Finishing: true,
				Jobs: []Job{{
					ID: "job-should-ignore", Attempt: 1, Key: "kura_job_2", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "iss-2", Key: "KUR-2", Title: "Ignored"},
					Program: program.Codex,
				}},
				WorktreeActions: []WorktreeAction{{ID: "wa-1", IssueKey: "KUR-9", Action: "discard"}},
				GitActions:      []GitAction{{ID: "ga-1", Kind: "follow", IssueID: "iss-9", IssueKey: "KUR-9", RepoName: "acme/fin"}},
				CheckPrograms:   true,
				CheckRequestID:  "chk-1",
				Disk:            &DiskSettings{CleanNow: true, CleanRequestID: "cln-1"},
			})
			return true
		case 2:
			seenFinishingPoll.Store(true)
			if req.Finishing == nil || !*req.Finishing {
				t.Errorf("follow-up poll: expected finishing=true, got %v", req.Finishing)
			}
			if req.Free != 0 {
				t.Errorf("follow-up poll: expected free=0 while finishing, got %d", req.Free)
			}
			if len(req.Running) != 1 || req.Running[0].Job != "job-1" {
				t.Errorf("follow-up poll: expected running=[job-1], got %+v", req.Running)
			}
			stage.Store(3)
			close(followUpSent)
			_ = json.NewEncoder(w).Encode(PollResponse{
				MaxJobs:   2,
				Finishing: true,
				Inputs: []JobInputs{{
					Job:   "job-1",
					Items: []InputItem{{ID: "in-1", Kind: "message", Text: "include test note"}},
				}},
			})
			return true
		default:
			if req.Finishing == nil || !*req.Finishing {
				t.Errorf("finishing poll: expected finishing=true, got %v", req.Finishing)
			}
			if req.Free != 0 {
				t.Errorf("finishing poll: expected free=0, got %d", req.Free)
			}
			if len(req.Running) == 0 {
				seenFinalEmpty.Store(true)
				_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
				return true
			}
			// Hold the poll like the real server until wakePoll cancels it after /end.
			<-r.Context().Done()
			return true
		}
	}

	r, err := New(Options{
		Dir:            dir,
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_fin", Name: "fin", BuildSocket: workerSock, FinishMinutes: intPtrVal(60)},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		Sleep:          defaultSleep,
		Jitter:         func(d time.Duration) time.Duration { return d },
		Log:            slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !r.builds.checkHealth(t.Context()) {
		t.Fatal("expected fake build worker healthy before starting runner")
	}

	done := make(chan error, 1)
	go func() {
		done <- r.Run(context.Background())
	}()

	<-followUpSent

	// Wait until the follow-up message is delivered and acknowledged in the same running session.
	ack := <-fs.ackCh
	if len(ack.Delivered) != 1 || ack.Delivered[0] != "in-1" {
		t.Fatalf("unexpected ack: %+v", ack)
	}
	sess.mu.Lock()
	for _, m := range sess.sent {
		if m == "include test note" {
			receivedInput.Store(true)
		}
	}
	sess.mu.Unlock()
	if !receivedInput.Load() {
		t.Fatal("follow-up input was not delivered to the finishing job session")
	}
	close(proceedBuild)

	if err := <-done; err != nil {
		t.Fatalf("expected clean exit nil after finishing, got %v", err)
	}
	<-workDone

	if progStarts.Load() != 1 {
		t.Fatalf("expected exactly 1 job started in same session, got %d", progStarts.Load())
	}
	if !seenFinishingPoll.Load() || !seenFinalEmpty.Load() {
		t.Fatalf("expected finishing poll (%v) and final empty poll (%v)", seenFinishingPoll.Load(), seenFinalEmpty.Load())
	}
	if !buildRan.Load() {
		t.Fatal("expected build to run while finishing")
	}
	fs.mu.Lock()
	ends := append([]EndRequest(nil), fs.ends...)
	prs := append([]PullRequestRequest(nil), fs.prs...)
	gitReqs := append([]GitTokenRequest(nil), fs.gitReqs...)
	fs.mu.Unlock()
	if len(ends) != 1 || ends[0].Outcome != OutcomeDone {
		t.Fatalf("expected 1 done /end, got %+v", ends)
	}
	if len(prs) != 1 || prs[0].Title != "feat: finish job after replace" {
		t.Fatalf("expected PR opened while finishing, got %+v", prs)
	}
	sawPush := false
	for _, gr := range gitReqs {
		if gr.For == "push" {
			sawPush = true
		}
	}
	if !sawPush {
		t.Fatalf("expected git push token request while finishing, got %+v", gitReqs)
	}
}

func TestTwoRunnerProcessesReplacedFinishesWhileNewStartsNext(t *testing.T) {
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")
	dir := t.TempDir()

	// Stateful server simulating KUR-248 active + single drain_instance slots.
	type jobRec struct {
		owner string
		state string
	}
	var mu sync.Mutex
	activeInst := ""
	drainInst := ""
	jobs := map[string]*jobRec{
		"job-old": {state: "queued"},
		"job-new": {state: "queued"},
	}
	job1Started := make(chan struct{})
	job2Started := make(chan struct{})
	releaseJob1 := make(chan struct{})
	oldEndedCh := make(chan struct{})
	newEndedCh := make(chan struct{})
	oldReplacedCh := make(chan struct{})
	var oldReplacedOnce sync.Once
	var seenOldFinalEmpty atomic.Bool
	var ends []string
	var startCount sync.Map
	jobRunner := make(map[string]string)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/runner/poll", func(w http.ResponseWriter, r *http.Request) {
		var req PollRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		if drainInst != "" && req.Instance == drainInst {
			// Tell the old runner immediately on its first poll after replacement,
			// matching the real server.
			if req.Finishing == nil || !*req.Finishing {
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
				return
			}
			if len(req.Running) == 0 {
				hasMine := false
				for _, j := range jobs {
					if j.owner == req.Instance && j.state == "running" {
						hasMine = true
					}
				}
				if !hasMine {
					drainInst = ""
					seenOldFinalEmpty.Store(true)
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
					return
				}
			}
			mu.Unlock()
			// Hold the poll like the real server until wakePoll cancels it after /end.
			<-r.Context().Done()
			return
		}
		if activeInst != "" && activeInst != req.Instance {
			oldHasJob := false
			for _, j := range jobs {
				if j.owner == activeInst && j.state == "running" {
					oldHasJob = true
				}
			}
			if oldHasJob {
				drainInst = activeInst
				oldReplacedOnce.Do(func() { close(oldReplacedCh) })
			}
		}
		activeInst = req.Instance
		var hand []Job
		if req.Free > 0 {
			switch {
			case drainInst == "" && jobs["job-old"].state == "queued":
				j := jobs["job-old"]
				j.state = "running"
				j.owner = req.Instance
				hand = append(hand, Job{
					ID: "job-old", Attempt: 1, Key: "k-job-old", MCPURL: "http://" + r.Host + "/mcp",
					Issue:   JobIssue{ID: "iss-job-old", Key: "KUR-job-old", Title: "job-old"},
					Program: program.Codex,
					Prompt:  "work job-old",
				})
			case drainInst != "" && req.Instance != drainInst && jobs["job-new"].state == "queued":
				j := jobs["job-new"]
				j.state = "running"
				j.owner = req.Instance
				hand = append(hand, Job{
					ID: "job-new", Attempt: 1, Key: "k-job-new", MCPURL: "http://" + r.Host + "/mcp",
					Issue:   JobIssue{ID: "iss-job-new", Key: "KUR-job-new", Title: "job-new"},
					Program: program.Codex,
					Prompt:  "work job-new",
				})
			}
		}
		mu.Unlock()
		if len(hand) > 0 {
			_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Jobs: hand})
			return
		}
		// Hold idle active polls until canceled or until replacement moves rOld to finishing.
		select {
		case <-r.Context().Done():
		case <-oldReplacedCh:
			mu.Lock()
			isDrain := drainInst != "" && req.Instance == drainInst
			mu.Unlock()
			if isDrain {
				_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
				return
			}
			<-r.Context().Done()
		}
	})
	mux.HandleFunc("/api/v1/runner/jobs/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/end") {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/runner/jobs/"), "/")
			jobID := parts[0]
			mu.Lock()
			if j := jobs[jobID]; j != nil {
				j.state = "done"
				j.owner = ""
			}
			ends = append(ends, jobID)
			mu.Unlock()
			if jobID == "job-old" {
				close(oldEndedCh)
			} else if jobID == "job-new" {
				close(newEndedCh)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	makeProg := func(label string) *fakeProgram {
		return &fakeProgram{
			name:   program.Codex,
			status: program.Status{Version: "1.0.0", SignedIn: true},
			onStart: func(ctx context.Context, spec program.Spec) (*fakeSession, error) {
				v, _ := startCount.LoadOrStore(spec.Prompt, new(atomic.Int32))
				v.(*atomic.Int32).Add(1)
				mu.Lock()
				jobRunner[spec.Prompt] = label
				mu.Unlock()
				s := newFakeSession("sess-" + label)
				go func() {
					if spec.Prompt == "work job-old" {
						close(job1Started)
						<-releaseJob1
					} else {
						close(job2Started)
					}
					s.res = program.Result{Outcome: program.Done}
					s.events <- program.Event{Kind: program.Turn, Title: "done"}
					close(s.events)
				}()
				return s, nil
			},
		}
	}

	rOld, err := New(Options{
		Dir:            dir,
		Config:         Config{ServerURL: srv.URL, Token: "kura_tok", Name: "r", FinishMinutes: intPtrVal(60)},
		Programs:       map[string]program.Program{program.Codex: makeProg("old")},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  10 * time.Millisecond,
		Sleep:          defaultSleep,
		Jitter:         func(d time.Duration) time.Duration { return d },
		Log:            slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	oldDone := make(chan error, 1)
	go func() { oldDone <- rOld.Run(context.Background()) }()

	<-job1Started

	rNew, err := New(Options{
		Dir:            dir,
		Config:         Config{ServerURL: srv.URL, Token: "kura_tok", Name: "r", FinishMinutes: intPtrVal(60)},
		Programs:       map[string]program.Program{program.Codex: makeProg("new")},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  10 * time.Millisecond,
		Sleep:          defaultSleep,
		Jitter:         func(d time.Duration) time.Duration { return d },
		Log:            slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	newCtx, newCancel := context.WithCancel(context.Background())
	newDone := make(chan error, 1)
	go func() { newDone <- rNew.Run(newCtx) }()

	// job-new must start and finish on rNew while job-old is still blocked on rOld.
	<-job2Started
	<-newEndedCh

	close(releaseJob1)
	<-oldEndedCh
	if err := <-oldDone; err != nil {
		t.Fatalf("rOld exited with err: %v", err)
	}
	newCancel()
	<-newDone

	if !seenOldFinalEmpty.Load() {
		t.Fatal("expected rOld to send final empty finishing poll")
	}
	for prompt, wantRunner := range map[string]string{"work job-old": "old", "work job-new": "new"} {
		v, ok := startCount.Load(prompt)
		if !ok || v.(*atomic.Int32).Load() != 1 {
			t.Fatalf("expected %q started exactly once, got %v", prompt, v)
		}
		mu.Lock()
		gotRunner := jobRunner[prompt]
		mu.Unlock()
		if gotRunner != wantRunner {
			t.Fatalf("expected %q to run on %s, got %s", prompt, wantRunner, gotRunner)
		}
	}
}

func TestFinishingRunnerLimitStopsCommitsAndReturnsJob(t *testing.T) {
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")
	for _, tc := range []struct {
		name  string
		limit int
	}{
		{name: "limit_1m_expires", limit: 1},
		{name: "limit_0m_immediate", limit: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeServer(t, "kura_runner_lim")
			cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/lim")
			var nowMu sync.Mutex
			curNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
			nowFn := func() time.Time {
				nowMu.Lock()
				defer nowMu.Unlock()
				return curNow
			}

			started := make(chan struct{})
			enteredFinishing := make(chan struct{})
			var workDir string
			sess := newFakeSession("sess-lim")
			prog := &fakeProgram{
				name: program.Codex,
				onStart: func(ctx context.Context, spec program.Spec) (*fakeSession, error) {
					workDir = spec.Dir
					if err := os.WriteFile(filepath.Join(workDir, "wip.txt"), []byte("uncommitted\n"), 0o600); err != nil {
						return nil, err
					}
					sess.events <- program.Event{Kind: program.Notice, Title: "working"}
					close(started)
					go func() {
						<-sess.stopCh
						close(sess.events)
					}()
					return sess, nil
				},
			}

			var polls atomic.Int32
			var finalPoll atomic.Pointer[PollRequest]
			var sawFinal atomic.Bool
			fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
				n := polls.Add(1)
				switch n {
				case 1:
					_ = json.NewEncoder(w).Encode(PollResponse{
						MaxJobs: 2,
						Jobs: []Job{{
							ID: "job-lim", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
							Issue:   JobIssue{ID: "iss-lim", Key: "KUR-7", Title: "Limit test"},
							Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsPullRequest},
							Agent:   JobAgent{ID: "ag-1", Name: "Bot", GitName: "Bot", GitEmail: "bot@example.com"},
							Program: program.Codex,
							Repo:    &JobRepo{Name: "acme/lim", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-7"},
						}},
					})
					return true
				case 2:
					select {
					case <-started:
					case <-r.Context().Done():
						return true
					}
					_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
					return true
				case 3:
					if tc.limit == 0 {
						cp := req
						finalPoll.Store(&cp)
						sawFinal.Store(true)
						_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
						return true
					}
					close(enteredFinishing)
					<-r.Context().Done()
					return true
				default:
					cp := req
					finalPoll.Store(&cp)
					sawFinal.Store(true)
					_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
					return true
				}
			}

			r, err := New(Options{
				Dir:            t.TempDir(),
				Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_lim", Name: "lim", FinishMinutes: intPtrVal(tc.limit)},
				Programs:       map[string]program.Program{program.Codex: prog},
				Now:            nowFn,
				StepFlushDelay: time.Millisecond,
				Sleep:          func(context.Context, time.Duration) error { return nil },
				Jitter:         func(d time.Duration) time.Duration { return d },
				Log:            slog.New(slog.DiscardHandler),
			})
			if err != nil {
				t.Fatal(err)
			}
			steadyPolls(r)

			done := make(chan error, 1)
			go func() { done <- r.Run(context.Background()) }()

			if tc.limit > 0 {
				select {
				case <-enteredFinishing:
				case <-time.After(10 * time.Second):
					t.Fatal("timed out waiting to enter finishing")
				}
				sess.mu.Lock()
				stoppedEarly := sess.stopped
				sess.mu.Unlock()
				if stoppedEarly {
					t.Fatal("session must not stop before finish_minutes expires")
				}
				nowMu.Lock()
				curNow = curNow.Add(time.Duration(tc.limit) * time.Minute)
				nowMu.Unlock()
				r.onFinishDeadline()
			}

			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("expected nil exit after finish limit, got %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for runner to exit after finish limit")
			}

			sess.mu.Lock()
			stopped := sess.stopped
			sess.mu.Unlock()
			if !stopped {
				t.Fatal("expected running session stopped after finish limit")
			}
			if !sawFinal.Load() {
				t.Fatal("expected final poll returning job after finish limit")
			}
			fp := finalPoll.Load()
			if fp.Finishing == nil || !*fp.Finishing || len(fp.Running) != 0 {
				t.Fatalf("expected final poll finishing=true running=[], got finishing=%v running=%+v", fp.Finishing, fp.Running)
			}
			fs.mu.Lock()
			ends := len(fs.ends)
			steps := len(fs.steps)
			var sawPush bool
			for _, gr := range fs.gitReqs {
				if gr.For == "push" {
					sawPush = true
				}
			}
			fs.mu.Unlock()
			if ends != 0 {
				t.Fatalf("expired finishing runner must not call /end, got %d", ends)
			}
			if steps == 0 {
				t.Fatal("expected buffered steps flushed on finish limit expiry")
			}
			if sawPush {
				t.Fatal("expired finishing runner must commit locally without pushing")
			}
			// Verify local commit exists on branch in bare repo.
			barePath := filepath.Join(r.reposDir, "acme", "lim.git")
			if out, err := exec.Command("git", "--git-dir="+barePath, "show", "kura/kur-7:wip.txt").Output(); err != nil || string(out) != "uncommitted\n" {
				t.Fatalf("expected wip.txt committed locally on branch, got %q err=%v", string(out), err)
			}
		})
	}
}

func TestFinishingRunnerStopSignalStopsImmediately(t *testing.T) {
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")
	fs := newFakeServer(t, "kura_runner_sig")
	cloneURL := startLocalGitRemote(t, fs.gitToken, "acme/sig")
	started := make(chan struct{})
	enteredFinishing := make(chan struct{})
	sess := newFakeSession("sess-sig")
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(ctx context.Context, spec program.Spec) (*fakeSession, error) {
			if err := os.WriteFile(filepath.Join(spec.Dir, "sig.txt"), []byte("saved\n"), 0o600); err != nil {
				return nil, err
			}
			close(started)
			go func() {
				<-sess.stopCh
				close(sess.events)
			}()
			return sess, nil
		},
	}

	var polls atomic.Int32
	var finalPoll atomic.Pointer[PollRequest]
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				MaxJobs: 2,
				Jobs: []Job{{
					ID: "job-sig", Attempt: 1, Key: "k", MCPURL: fs.srv.URL + "/mcp",
					Issue:   JobIssue{ID: "iss-sig", Key: "KUR-8", Title: "Signal test"},
					Project: JobProject{ID: "proj-1", Key: "KUR", Rights: RightsPullRequest},
					Agent:   JobAgent{ID: "ag-1", Name: "Bot", GitName: "Bot", GitEmail: "bot@example.com"},
					Program: program.Codex,
					Repo:    &JobRepo{Name: "acme/sig", CloneURL: cloneURL, DefaultBranch: "main", Branch: "kura/kur-8"},
				}},
			})
			return true
		case 2:
			select {
			case <-started:
			case <-r.Context().Done():
				return true
			}
			_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
			return true
		case 3:
			close(enteredFinishing)
			<-r.Context().Done()
			return true
		default:
			cp := req
			finalPoll.Store(&cp)
			_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
			return true
		}
	}

	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_sig", Name: "sig", FinishMinutes: intPtrVal(120)},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
		Log:            slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	<-enteredFinishing
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean nil exit on stop signal while finishing, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for immediate stop while finishing")
	}

	fp := finalPoll.Load()
	if fp == nil || fp.Finishing == nil || !*fp.Finishing || len(fp.Running) != 0 {
		t.Fatalf("expected final poll finishing=true running=[], got %+v", fp)
	}
	barePath := filepath.Join(r.reposDir, "acme", "sig.git")
	if out, err := exec.Command("git", "--git-dir="+barePath, "show", "kura/kur-8:sig.txt").Output(); err != nil || string(out) != "saved\n" {
		t.Fatalf("expected sig.txt committed locally on signal, got %q err=%v", string(out), err)
	}
}

func TestRunnerFallsBackWhenServerRejectsFinishing(t *testing.T) {
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")
	fs := newFakeServer(t, "kura_runner_old")
	var logs bytes.Buffer
	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
		switch polls.Add(1) {
		case 1:
			if req.Finishing == nil {
				t.Errorf("poll 1: expected finishing field sent")
			}
			fs.writeProblem(w, http.StatusUnprocessableEntity, "invalid", "body.finishing: unexpected property")
			return true
		case 2:
			if req.Finishing != nil {
				t.Errorf("poll 2: expected finishing omitted after 422 fallback, got %v", *req.Finishing)
			}
			fs.writeProblem(w, http.StatusConflict, "replaced", "another process connected")
			return true
		default:
			t.Errorf("unexpected extra poll")
			return true
		}
	}

	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_old", Name: "old"},
		StepFlushDelay: time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
		Log:            slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	err = r.Run(context.Background())
	if !errors.Is(err, ErrReplaced) {
		t.Fatalf("expected ErrReplaced after fallback, got %v", err)
	}
	if !strings.Contains(logs.String(), "does not support finishing") {
		t.Fatalf("expected fallback log message, got %q", logs.String())
	}
}

func TestPeriodicRecoverStateFlushesOrphanedResult(t *testing.T) {
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")
	fs := newFakeServer(t, "kura_runner_rec")
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}

	var nowMu sync.Mutex
	curNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	}

	// Keep one lock held to simulate a still-living finishing runner owning job-live.
	liveLock, ok, err := repo.AcquireOwnerLock(ownerTableLockPath(stateDir), jobLockPath(stateDir, "job-live"), false)
	if err != nil || !ok {
		t.Fatalf("acquire live lock: ok=%v err=%v", ok, err)
	}
	defer repo.ReleaseOwnerLock(ownerTableLockPath(stateDir), liveLock)

	liveState := jobState{
		JobID:      "job-live",
		Attempt:    1,
		IssueKey:   "KUR-2",
		PendingEnd: &EndRequest{Attempt: 1, Outcome: OutcomeDone, Usage: []program.Usage{}},
	}
	if err := saveJobState(stateDir, liveState); err != nil {
		t.Fatal(err)
	}

	var pollCalls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, req PollRequest) bool {
		switch pollCalls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2})
			return true
		case 2:
			<-r.Context().Done()
			return true
		case 3:
			<-r.Context().Done()
			return true
		default:
			<-r.Context().Done()
			return true
		}
	}

	r, err := New(Options{
		Dir:                 dir,
		Config:              Config{ServerURL: fs.srv.URL, Token: "kura_runner_rec", Name: "rec"},
		Now:                 nowFn,
		RecoverInterval:     5 * time.Minute,
		PollWakeMinInterval: time.Millisecond,
		StepFlushDelay:      time.Millisecond,
		IdlePollPause:       time.Millisecond,
		Sleep:               func(context.Context, time.Duration) error { return nil },
		Jitter:              func(d time.Duration) time.Duration { return d },
		Log:                 slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	// Wait until initial poll completes, then drop an orphaned finished state (no owner lock).
	select {
	case <-fs.pollCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for initial poll")
	}
	orphanSpoolPath, _ := jobSpoolPath(stateDir, "job-orphan")
	orphanSpool, _, err := newStepSpool(orphanSpoolPath, defaultSpoolBytes, defaultSpoolSteps)
	if err != nil {
		t.Fatal(err)
	}
	if err := orphanSpool.Append(Step{Seq: 1, Kind: StepStatus, Title: "last step", At: curNow.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	orphanState := jobState{
		JobID:      "job-orphan",
		Attempt:    1,
		IssueKey:   "KUR-1",
		PendingEnd: &EndRequest{Attempt: 1, Outcome: OutcomeDone, Detail: "finished offline", Usage: []program.Usage{}},
	}
	if err := saveJobState(stateDir, orphanState); err != nil {
		t.Fatal(err)
	}

	// Wait until poll 2 is in flight so waking triggers a real Run() loop check at +4m.
	select {
	case <-fs.pollCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for second poll")
	}
	nowMu.Lock()
	curNow = curNow.Add(4 * time.Minute)
	nowMu.Unlock()
	r.wakePoll()
	select {
	case <-fs.pollCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for third poll at +4m")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "job-orphan.json")); err != nil {
		t.Fatalf("expected job-orphan.json untouched before RecoverInterval, err=%v", err)
	}

	// Advance past RecoverInterval and trigger recovery on the running process.
	nowMu.Lock()
	curNow = curNow.Add(time.Minute)
	nowMu.Unlock()
	r.wakePoll()

	select {
	case end := <-fs.endCh:
		if end.Outcome != OutcomeDone || end.Detail != "finished offline" {
			t.Fatalf("unexpected recovered /end: %+v", end)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for periodic recoverState to flush orphaned result")
	}
	fs.mu.Lock()
	gotSteps := len(fs.steps)
	fs.mu.Unlock()
	if gotSteps == 0 {
		t.Fatal("expected orphaned spool step flushed before /end")
	}

	fs.atEnd(cancel)()
	<-done

	if _, err := os.Stat(filepath.Join(stateDir, "job-orphan.json")); !os.IsNotExist(err) {
		t.Fatalf("expected job-orphan.json removed after recovery, err=%v", err)
	}
	if _, err := os.Stat(orphanSpoolPath); !os.IsNotExist(err) {
		t.Fatalf("expected job-orphan.spool removed after recovery, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "job-live.json")); err != nil {
		t.Fatalf("expected locked job-live.json left untouched, err=%v", err)
	}
}

func TestFinishingRunnerWaitsForInFlightAuxOp(t *testing.T) {
	t.Setenv("KURA_RUNNER_FINISH_MINUTES", "")
	auxStarted := make(chan struct{})
	auxRelease := make(chan struct{})
	auxPollWhileBusy := make(chan struct{})
	var polls atomic.Int32
	var seenEmpty atomic.Bool
	var auxDone atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/runner/poll", func(w http.ResponseWriter, r *http.Request) {
		var req PollRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch polls.Add(1) {
		case 1:
			_ = json.NewEncoder(w).Encode(PollResponse{
				MaxJobs: 2,
				WorktreeActions: []WorktreeAction{{
					ID: "wa-1", IssueKey: "KUR-1", Action: "discard",
				}},
			})
			return
		case 2:
			select {
			case <-auxStarted:
			case <-r.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
			return
		case 3:
			if auxDone.Load() {
				t.Errorf("expected runner still polling while aux op is busy")
			}
			close(auxPollWhileBusy)
			<-r.Context().Done()
			return
		default:
			if len(req.Running) == 0 && auxDone.Load() {
				seenEmpty.Store(true)
			}
			_ = json.NewEncoder(w).Encode(PollResponse{MaxJobs: 2, Finishing: true})
		}
	})
	mux.HandleFunc("/api/v1/runner/worktrees/", func(w http.ResponseWriter, r *http.Request) {
		close(auxStarted)
		<-auxRelease
		auxDone.Store(true)
		_ = json.NewEncoder(w).Encode(map[string]any{})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	r, err := New(Options{
		Dir:            t.TempDir(),
		Config:         Config{ServerURL: srv.URL, Token: "kura_runner_aux", Name: "aux", FinishMinutes: intPtrVal(60)},
		StepFlushDelay: time.Millisecond,
		IdlePollPause:  10 * time.Millisecond,
		Sleep:          defaultSleep,
		Jitter:         func(d time.Duration) time.Duration { return d },
		Log:            slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Seed a worktree record so runWorktreeAction reaches the server result endpoint.
	r.saveWorktreeRecord(worktreeRecord{IssueID: "iss-1", IssueKey: "KUR-1", WorktreeKey: "KUR-1", Displaced: true})

	done := make(chan error, 1)
	go func() { done <- r.Run(context.Background()) }()

	select {
	case <-auxPollWhileBusy:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for runner to keep polling while worktree action is in flight")
	}

	// Runner must still be alive while the worktree action has not completed.
	select {
	case err := <-done:
		t.Fatalf("runner exited prematurely while worktree action was still in flight: %v", err)
	default:
	}

	close(auxRelease)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean nil exit once aux op finished, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for finishing runner to exit after aux op completed")
	}
	if !seenEmpty.Load() {
		t.Fatal("expected final empty poll after aux op completed")
	}
}
