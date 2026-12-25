package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/runner"
)

func TestRunRunnerStatusShowsProxyBlocked(t *testing.T) {
	dir := t.TempDir()
	cfg := runner.Config{ServerURL: "https://kura.example", Token: "tok", Name: "box"}
	if err := runner.SaveConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}

	orig := runnerPrograms
	runnerPrograms = nil
	t.Cleanup(func() { runnerPrograms = orig })

	var out bytes.Buffer
	if err := runRunnerStatus(context.Background(), dir, nil, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Status: stopped") {
		t.Fatalf("unexpected stopped status without proxy_block.json: %s", out.String())
	}

	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const wantMsg = "something in front of Kura answered 403 for 24 hours; restart kura runner"
	raw, _ := json.Marshal(map[string]any{"status": 403, "limit_hours": 24, "message": wantMsg})
	if err := os.WriteFile(filepath.Join(stateDir, "proxy_block.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := runRunnerStatus(context.Background(), dir, nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Status: stopped ("+wantMsg+")") {
		t.Fatalf("expected stopped status in output, got:\n%s", out.String())
	}
}
