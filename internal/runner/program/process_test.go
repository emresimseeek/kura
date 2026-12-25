package program

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBaseEnvExcludesSecrets(t *testing.T) {
	t.Setenv("KURA_RUNNER_TOKEN", "runner-secret")
	t.Setenv("OPENAI_API_KEY", "openai-secret")
	t.Setenv("ANTHROPIC_API_KEY", "anthropic-secret")
	t.Setenv("GH_TOKEN", "gh-secret")
	t.Setenv("TERM", "xterm-256color")

	env := baseEnv([]string{"KURA_API_KEY=job-key", "TERM=dumb", "INVALID_NO_EQ"})
	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{"runner-secret", "openai-secret", "anthropic-secret", "gh-secret", "INVALID_NO_EQ"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("baseEnv leaked %q", forbidden)
		}
	}
	if !slices.Contains(env, "KURA_API_KEY=job-key") {
		t.Fatalf("expected KURA_API_KEY in env, got %v", env)
	}
	if !slices.Contains(env, "TERM=dumb") || slices.Contains(env, "TERM=xterm-256color") {
		t.Fatalf("expected later TERM to win, got %v", env)
	}
}

func TestReadLinesLargeAndEOF(t *testing.T) {
	big := strings.Repeat("a", 128<<10)
	input := "\n" + big + "\r\nsecond-no-newline"
	var got []string
	err := readLines(strings.NewReader(input), 256<<10, func(line []byte) error {
		got = append(got, string(line))
		return nil
	})
	if err != nil {
		t.Fatalf("readLines returned error: %v", err)
	}
	if len(got) != 2 || got[0] != big || got[1] != "second-no-newline" {
		t.Fatalf("unexpected lines: count=%d first=%d second=%q", len(got), len(got[0]), got[1])
	}
}

func TestReadLinesTooLong(t *testing.T) {
	input := strings.Repeat("z", 2048) + "\n"
	err := readLines(strings.NewReader(input), 1024, func([]byte) error {
		t.Fatal("callback must not be called for oversized line")
		return nil
	})
	if !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("expected ErrLineTooLong, got %v", err)
	}
}

func TestTailBufferBoundsMemory(t *testing.T) {
	b := newTailBuffer(8)
	_, _ = b.Write([]byte("12345"))
	_, _ = b.Write([]byte("67890"))
	if got := b.String(); got != "34567890" {
		t.Fatalf("got %q, want %q", got, "34567890")
	}
	_, _ = b.Write([]byte("abcdefghijkl"))
	if got := b.String(); got != "efghijkl" {
		t.Fatalf("got %q, want %q", got, "efghijkl")
	}
}

func TestRedactSecretAndClassifyText(t *testing.T) {
	if got := redactSecret("Authorization: Bearer s3cr3t!", "s3cr3t"); got != "Authorization: Bearer [redacted]!" {
		t.Fatalf("unexpected redaction: %q", got)
	}
	cases := []struct {
		in   string
		want Outcome
	}{
		{"Not logged in", SignedOut},
		{"HTTP 401 unauthorized", SignedOut},
		{"401 unauthorized", SignedOut},
		{"status 401", SignedOut},
		{"tool printed unauthorized access", Failed},
		{"usage limit reached", Limit},
		{"HTTP 429 rate_limit", Limit},
		{"status 429", Limit},
		{"http 429", Limit},
		{"429 too many requests", Limit},
		{"RESOURCE_EXHAUSTED: quota exceeded", Limit},
		{"FreeUsageLimitError", Limit},
		{"GoUsageLimitError", Limit},
		{"rate_limit_error", Limit},
		{"overloaded_error", Failed},
		{"HTTP 529 overloaded", Failed},
		{"1429 tests passed", Failed},
		{"connection reset by peer", Failed},
	}
	for _, tc := range cases {
		if got := classifyText(tc.in); got != tc.want {
			t.Fatalf("classifyText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStopKillsStubbornProcessGroup(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	env := baseEnv([]string{
		"KURA_TEST_FAKE_PROGRAM=stubborn-tree",
		"KURA_TEST_CHILD_PID=" + pidFile,
	})
	p, err := StartProcess(context.Background(), os.Args[0], nil, dir, env)
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}

	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected ready line, got %q (err=%v)", line, err)
	}

	p.Stop(50 * time.Millisecond)
	// Child inherited stdout; EOF arrives only once both leader and child are gone.
	if _, err := io.ReadAll(p.Stdout); err != nil {
		t.Fatalf("drain stdout: %v", err)
	}
	_ = p.Wait()
	if _, err := os.Stat(pidFile); err != nil {
		t.Fatalf("expected child pid file: %v", err)
	}
}

func TestStopKillsChildIgnoringSIGTERM(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	dir := t.TempDir()
	env := baseEnv([]string{"KURA_TEST_FAKE_PROGRAM=leader-obeys-child-ignores"})
	p, err := StartProcess(context.Background(), os.Args[0], nil, dir, env)
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected ready line, got %q (err=%v)", line, err)
	}
	// Leader handles SIGTERM and exits immediately; child ignores SIGTERM and holds stdout.
	// Reading stdout to EOF before Wait proves the exit path killed the rest of the group.
	p.Stop(50 * time.Millisecond)
	if _, err := io.ReadAll(p.Stdout); err != nil {
		t.Fatalf("drain stdout: %v", err)
	}
	_ = p.Wait()
}

func TestNormalExitKillsBackgroundChild(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	dir := t.TempDir()
	env := baseEnv([]string{"KURA_TEST_FAKE_PROGRAM=normal-exit-bg-child"})
	p, err := StartProcess(context.Background(), os.Args[0], nil, dir, env)
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected ready line, got %q (err=%v)", line, err)
	}
	// Normal exit (no Stop called): closing stdin lets leader exit 0 while background child stays alive.
	p.CloseStdin()
	<-p.Exited()
	// Reading stdout to EOF before Wait proves the group kill ran after normal exit.
	if _, err := io.ReadAll(p.Stdout); err != nil {
		t.Fatalf("drain stdout: %v", err)
	}
	_ = p.Wait()
}

func TestWaitDoesNotHangOnSetsidOrphan(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "orphan.pid")
	t.Cleanup(func() {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				killPID(pid)
			}
		}
	})
	env := baseEnv([]string{
		"KURA_TEST_FAKE_PROGRAM=setsid-orphan",
		"KURA_TEST_CHILD_PID=" + pidFile,
	})
	p, err := StartProcess(context.Background(), os.Args[0], nil, dir, env)
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected ready line, got %q (err=%v)", line, err)
	}
	// Leader exits 0 immediately while the setsid orphan keeps stdout and stderr open.
	// Wait must return via bounded pipe drain on normal exit, not only after forced kill.
	_ = p.Wait()
}

func TestWaitCloseAfterFinishMarksBeforeStop(t *testing.T) {
	if !platformSupported {
		t.Skip(ErrUnsupported.Error())
	}
	dir := t.TempDir()
	env := baseEnv([]string{"KURA_TEST_FAKE_PROGRAM=normal-exit-bg-child"})
	p, err := StartProcess(context.Background(), os.Args[0], nil, dir, env)
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected ready line, got %q (err=%v)", line, err)
	}

	readDone := make(chan struct{})
	var finishKilled atomic.Bool
	sawStopping := make(chan bool, 1)
	go func() {
		<-p.Exited()
		// A Wait() racing with Finish must observe finishKilled already true once Stopping is set.
		sawStopping <- p.Stopping() && !finishKilled.Load()
		close(readDone)
	}()

	killed, err := waitCloseAfterFinish(context.Background(), p, readDone, time.Millisecond, func() {
		if p.Stopping() {
			t.Errorf("beforeStop ran after proc.Stopping() was already true")
		}
		finishKilled.Store(true)
	})
	_ = p.Wait()
	if err != nil || !killed {
		t.Fatalf("expected killed=true err=nil, got killed=%v err=%v", killed, err)
	}
	if reportedStopped := <-sawStopping; reportedStopped {
		t.Fatalf("Wait observer saw Stopping()==true before finishKilled was set")
	}
}

func TestEventStreamConcurrentEmitStopClose(t *testing.T) {
	for range 200 {
		es := newEventStream(2)
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 32 {
					es.emit(Event{Kind: Text, Body: "x"})
				}
			}()
		}
		go func() {
			es.stop()
		}()
		es.close()
		es.stop()
		es.close()
		wg.Wait()
		if es.emit(Event{Kind: Text, Body: "after"}) {
			t.Fatal("emit after close must return false")
		}
	}

	// Full buffer with no reader must unblock on close without losing buffered items.
	es := newEventStream(1)
	if !es.emit(Event{Kind: Text, Body: "fill"}) {
		t.Fatal("expected first emit to fill buffer")
	}
	done := make(chan bool, 1)
	go func() {
		done <- es.emit(Event{Kind: Text, Body: "blocked"})
	}()
	es.close()
	if <-done {
		t.Fatal("blocked emit released by close must return false")
	}
	if _, ok := <-es.events(); !ok {
		t.Fatal("expected buffered event before close")
	}
	if _, ok := <-es.events(); ok {
		t.Fatal("expected closed channel after buffered event")
	}
}
