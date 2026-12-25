package runner

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestMaybeUpdateAndRestart(t *testing.T) {
	var logs bytes.Buffer
	r, err := New(Options{
		Dir:     t.TempDir(),
		Config:  Config{ServerURL: "https://kura.example.com", Token: "kura_runner_test", Name: "box"},
		Version: "2.0.0",
		Log:     slog.New(slog.NewTextHandler(&logs, nil)),
		CheckRestart: func(string) (string, bool) {
			return "2.1.0", true
		},
		VerifyBinary: func(context.Context, string) bool { return true },
		WillRestart:  func() bool { return false },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if r.maybeUpdateAndRestart(t.Context()) {
		t.Fatal("must not exit when supervisor will not restart")
	}
	if !strings.Contains(logs.String(), "restart runner") {
		t.Fatalf("expected restart due log, got %q", logs.String())
	}

	// With supervisor restart enabled, stay alive while a job is active.
	r.opts.WillRestart = func() bool { return true }
	r.active["j1"] = &runningJob{}
	if r.maybeUpdateAndRestart(t.Context()) {
		t.Fatal("must not exit while a job is running")
	}
	delete(r.active, "j1")
	if !r.maybeUpdateAndRestart(t.Context()) {
		t.Fatal("expected clean restart when idle and supervised")
	}

	// If binary on disk does not verify as the expected version, never restart.
	r.opts.VerifyBinary = func(context.Context, string) bool { return false }
	if r.maybeUpdateAndRestart(t.Context()) {
		t.Fatal("must not restart when staged binary probe disagrees")
	}
}
