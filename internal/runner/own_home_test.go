package runner

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
	"github.com/emresimseeek/kura/internal/runner/program"
)

func TestOwnHomeOfAHandedOutJob(t *testing.T) {
	fs := newFakeServer(t, "kura_runner_own")
	specs := make(chan program.Spec, 2)
	prog := &fakeProgram{
		name: program.Codex,
		onStart: func(_ context.Context, spec program.Spec) (*fakeSession, error) {
			specs <- spec
			s := newFakeSession("s-" + spec.Key)
			close(s.events)
			return s, nil
		},
	}
	var polls atomic.Int32
	fs.pollHook = func(w http.ResponseWriter, r *http.Request, _ PollRequest) bool {
		if polls.Add(1) != 1 {
			<-r.Context().Done()
			return true
		}
		// The bytes of a server: own_home is the only difference between the two jobs.
		job := func(id, extra string) json.RawMessage {
			return json.RawMessage(`{"id":"job-` + id + `","attempt":1,"key":"` + id + `","mcp_url":"` + fs.srv.URL + `/mcp",` +
				`"issue":{"id":"issue-` + id + `","key":"KUR-` + id + `"},"project":{"id":"proj-1","key":"KUR","rights":"local"},` +
				`"program":"codex"` + extra + `}`)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []json.RawMessage{job("1", ""), job("2", `,"own_home":true`)}})
		return true
	}
	dir := t.TempDir()
	r, err := New(Options{
		Dir:            dir,
		Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_own", Name: "r"},
		Programs:       map[string]program.Program{program.Codex: prog},
		StepFlushDelay: time.Millisecond,
		Sleep:          func(context.Context, time.Duration) error { return nil },
		Jitter:         func(d time.Duration) time.Duration { return d },
	})
	if err != nil {
		t.Fatal(err)
	}
	steadyPolls(r)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()

	homes := map[string]string{}
	for range 2 {
		spec := <-specs
		homes[spec.Key] = spec.ProjectID
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if homes["1"] != "proj-1" || homes["2"] != buildproto.OwnHomeID("issue-2") {
		t.Fatalf("homes = %v", homes)
	}
	if _, err := os.Stat(filepath.Join(r.stateDir, "sessions", homes["2"], "home")); err != nil {
		t.Fatalf("own home not made: %v", err)
	}
}

func TestOwnHomeGoesWithTheLastWorktreeOfItsIssue(t *testing.T) {
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	removed := make(chan string, 4)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.WorkerMsg
			if buildproto.ReadFrame(c, &req) == nil {
				if req.Type == buildproto.MsgRemoveHome {
					removed <- req.ProjectID
				}
				_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
			}
			_ = c.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close(); <-stopped })

	fs := newFakeServer(t, "kura_runner_drop")
	r, err := New(Options{Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_drop", Name: "r"}})
	if err != nil {
		t.Fatal(err)
	}
	r.builds.client = &BuildWorkerClient{Socket: sock}
	r.builds.ready = true
	ctx := context.Background()

	job := Job{OwnHome: true, Issue: JobIssue{ID: "issue-1", Key: "KUR-1"}, Project: JobProject{ID: "proj-1"}}
	next := job
	next.ID, next.Reason = "job-2", "review"
	if homeID(job) != homeID(next) || buildHomeID(job) != homeID(job) {
		t.Fatalf("the jobs of one issue have different homes: %q, %q, %q", homeID(job), homeID(next), buildHomeID(job))
	}
	if err := r.prepareOwnHome(job); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(r.stateDir, "sessions", homeID(job))
	for _, key := range []string{"KUR-1", "KUR-1-review"} {
		r.saveWorktreeRecord(worktreeRecord{
			IssueID: "issue-1", IssueKey: "KUR-1", WorktreeKey: key, ProjectID: homeID(job),
			Displaced: true, Review: key != "KUR-1", Branch: key, RepoName: "", FinishedAt: 1,
		})
	}

	r.dropWorktreeRecord("KUR-1-review")
	r.dropOwnHome(ctx, "issue-1")
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("own home removed although a worktree of the issue is there: %v", err)
	}
	r.dropWorktreeRecord("KUR-1")
	r.dropOwnHome(ctx, "issue-1")
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("own home kept after the last worktree went: %v", err)
	}
	if got := <-removed; got != homeID(job) {
		t.Fatalf("builder removed %q", got)
	}

	// A builder that was away still has homes: those without a folder here go.
	kept := buildproto.OwnHomeID("issue-3")
	if err := os.MkdirAll(filepath.Join(r.stateDir, "sessions", kept), 0o700); err != nil {
		t.Fatal(err)
	}
	gone := buildproto.OwnHomeID("issue-2")
	r.builds.reconcileHomes(ctx, []string{gone, kept, "proj-1"})
	var got []string
	for len(removed) > 0 {
		got = append(got, <-removed)
	}
	if !slices.Equal(got, []string{gone}) {
		t.Fatalf("builder removed %v, want %v", got, []string{gone})
	}
}

// The folder here can go first, by age or for the disk limit, while a worktree is kept.
func TestOwnBuildHomeIsAskedForAgain(t *testing.T) {
	sock := shortRunnerSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	home := buildproto.OwnHomeID("issue-1")
	removed := make(chan string)
	ended := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var req buildproto.WorkerMsg
			if buildproto.ReadFrame(c, &req) == nil {
				switch req.Type {
				case buildproto.MsgHealth:
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgHealth, Protocol: buildproto.ProtocolVersion, OK: true})
				case buildproto.MsgList:
					// The builder keeps listing the home, as if every removal had failed.
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgList, Homes: []string{home}})
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				case buildproto.MsgRemoveHome:
					select {
					case removed <- req.ProjectID:
					case <-ended:
					}
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgError, Error: "build home is in use"})
				default:
					_ = buildproto.WriteFrame(c, buildproto.WorkerMsg{Type: buildproto.MsgDone, OK: true})
				}
			}
			_ = c.Close()
		}
	}()

	fs := newFakeServer(t, "kura_runner_sweep")
	r, err := New(Options{Dir: t.TempDir(), Config: Config{ServerURL: fs.srv.URL, Token: "kura_runner_sweep", Name: "r"}})
	if err != nil {
		t.Fatal(err)
	}
	r.builds.client = &BuildWorkerClient{Socket: sock}
	r.builds.ready = true
	r.builds.homeInterval = time.Millisecond

	// The last worktree goes when the folder here is gone already.
	go r.dropOwnHome(context.Background(), "issue-1")
	if got := <-removed; got != home {
		t.Fatalf("builder asked to remove %q", got)
	}

	// The removal failed, and the running runner asks again, more than once.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.builds.runLoops(ctx)
	}()
	// The start of the loop asks once; what follows comes from the timer.
	for range 3 {
		if got := <-removed; got != home {
			t.Fatalf("builder asked to remove %q", got)
		}
	}
	close(ended)
	cancel()
	<-done
	_ = ln.Close()
	<-stopped
}
