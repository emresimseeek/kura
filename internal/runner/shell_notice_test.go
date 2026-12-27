package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/runner/program"
)

type capturePromptProgram struct {
	name    string
	mu      sync.Mutex
	prompts []string
	rotate  bool
}

func (p *capturePromptProgram) Name() string { return p.name }

func (p *capturePromptProgram) Check(context.Context) (program.Status, error) {
	return program.Status{Version: "1.6.4", SignedIn: true}, nil
}

func (p *capturePromptProgram) Start(_ context.Context, spec program.Spec) (program.Session, error) {
	p.mu.Lock()
	p.prompts = append(p.prompts, spec.Prompt)
	call := len(p.prompts)
	rotate := p.rotate && call == 1
	p.mu.Unlock()

	s := newFakeSession("sess-" + p.name)
	if rotate {
		s.res = program.Result{Outcome: program.Failed, Detail: "context window exceeded", SessionFull: true}
	} else {
		s.res = program.Result{Outcome: program.Done}
	}
	close(s.events)
	return s, nil
}

func TestShellUnavailableNotice(t *testing.T) {
	if got := shellUnavailableNotice(program.Codex, true, true, true, false); got != "" {
		t.Fatalf("expected empty notice for codex, got %q", got)
	}
	if got := shellUnavailableNotice(program.Antigravity, false, true, true, false); got != "" {
		t.Fatalf("expected empty notice when hostname is allowed, got %q", got)
	}

	withBuild := shellUnavailableNotice(program.Antigravity, true, true, true, false)
	for _, want := range []string{"run_command", "sethostname", "git log", "run_build has no .git", "read_file", "edit_file", "write_file", "run_build"} {
		if !strings.Contains(withBuild, want) {
			t.Fatalf("expected %q in notice, got %q", want, withBuild)
		}
	}

	noBuild := shellUnavailableNotice(program.Antigravity, true, true, false, false)
	if strings.Contains(noBuild, "run_build") {
		t.Fatalf("must not mention run_build when build tool is unavailable, got %q", noBuild)
	}
	if !strings.Contains(noBuild, "git log") || !strings.Contains(noBuild, "read_file") {
		t.Fatalf("expected git log and read_file in notice, got %q", noBuild)
	}

	review := shellUnavailableNotice(program.Antigravity, true, true, false, true)
	if strings.Contains(review, "edit_file") || strings.Contains(review, "write_file") {
		t.Fatalf("review notice must not tell agent to edit files, got %q", review)
	}
	if !strings.Contains(review, "read_file") {
		t.Fatalf("review notice must mention read_file, got %q", review)
	}
}

func TestRunnerPrependsShellNoticeForAntigravityWhenHostnameBlocked(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prog       string
		blocked    bool
		rotate     bool
		wantNotice bool
	}{
		{name: "antigravity blocked", prog: program.Antigravity, blocked: true, wantNotice: true},
		{name: "antigravity blocked rotated", prog: program.Antigravity, blocked: true, rotate: true, wantNotice: true},
		{name: "antigravity allowed", prog: program.Antigravity, blocked: false, wantNotice: false},
		{name: "codex blocked", prog: program.Codex, blocked: true, wantNotice: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeServer(t, "kura_runner_tok")
			var sent atomic.Bool
			fs.mu.Lock()
			fs.pollHook = func(w http.ResponseWriter, _ *http.Request, _ PollRequest) bool {
				if sent.CompareAndSwap(false, true) {
					_ = json.NewEncoder(w).Encode(PollResponse{
						MaxJobs: 1,
						Jobs: []Job{{
							ID:      "job-shell-notice",
							Attempt: 1,
							Reason:  "assigned",
							Key:     "kura_key_1",
							MCPURL:  fs.srv.URL + "/mcp",
							Issue:   JobIssue{ID: "i1", Key: "KUR-1", Title: "Title"},
							Project: JobProject{ID: "p1", Key: "KUR", Rights: "local", Internet: InternetOff},
							Agent:   JobAgent{ID: "a1", Name: "Bot"},
							Program: tc.prog,
							Prompt:  "task prompt",
							Minutes: 5,
						}},
					})
					return true
				}
				return false
			}
			fs.mu.Unlock()

			var logBuf bytes.Buffer
			prog := &capturePromptProgram{name: tc.prog, rotate: tc.rotate}
			r, err := New(Options{
				Config:         Config{ServerURL: fs.srv.URL, Token: "kura_runner_tok"},
				Dir:            t.TempDir(),
				Programs:       map[string]program.Program{tc.prog: prog},
				Log:            slog.New(slog.NewTextHandler(&logBuf, nil)),
				InitialBackoff: 5 * time.Millisecond,
				MaxBackoff:     10 * time.Millisecond,
				CheckSandbox: func(context.Context) program.SandboxProbe {
					return program.SandboxProbe{
						OK:              true,
						HasSocat:        true,
						Checked:         true,
						HostnameBlocked: tc.blocked,
					}
				},
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			steadyPolls(r)

			ctx, cancel := context.WithCancel(context.Background())
			cancel = fs.atEnd(cancel)
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = r.Run(ctx)
			}()

			<-fs.endCh
			cancel()
			<-done

			prog.mu.Lock()
			prompts := append([]string(nil), prog.prompts...)
			prog.mu.Unlock()

			wantCalls := 1
			if tc.rotate {
				wantCalls = 2
			}
			if len(prompts) != wantCalls {
				t.Fatalf("expected %d Start calls, got %d", wantCalls, len(prompts))
			}
			for i, gotPrompt := range prompts {
				hasNotice := strings.HasPrefix(gotPrompt, "Note: run_command cannot start")
				if hasNotice != tc.wantNotice {
					t.Fatalf("call %d prompt notice mismatch: got=%v want=%v prompt=%q", i+1, hasNotice, tc.wantNotice, gotPrompt)
				}
				if !strings.Contains(gotPrompt, "task prompt") {
					t.Fatalf("call %d original prompt missing: %q", i+1, gotPrompt)
				}
			}
			hasLog := strings.Contains(logBuf.String(), "take the new runner/seccomp-bwrap.json")
			if hasLog != tc.wantNotice {
				t.Fatalf("log notice mismatch: got=%v want=%v log=%q", hasLog, tc.wantNotice, logBuf.String())
			}
		})
	}
}
