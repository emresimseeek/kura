package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/runner/program"
	"github.com/emresimseeek/kura/internal/runner/repo"
)

func TestRemoveTranscriptsCleansSessionFile(t *testing.T) {
	dir := t.TempDir()
	mgr, err := repo.NewManager(filepath.Join(dir, "work"), filepath.Join(dir, "bare"), filepath.Join(dir, "empty"))
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{opts: Options{Dir: dir}, repo: mgr}

	rec := worktreeRecord{
		IssueKey:  "KUR-99",
		ProjectID: "proj-1",
		Transcripts: []transcriptRef{
			{Program: program.ClaudeCode, SessionID: "sess-abc-123"},
		},
	}
	wtPath, err := mgr.WorktreePath(rec.storageKey())
	if err != nil {
		t.Fatal(err)
	}
	claudeDir := filepath.Join(dir, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	enc := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(wtPath)
	transcriptDir := filepath.Join(claudeDir, "projects", enc)
	if err := os.MkdirAll(transcriptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	transcriptFile := filepath.Join(transcriptDir, "sess-abc-123.jsonl")
	if err := os.WriteFile(transcriptFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r.removeTranscripts(rec)

	if _, err := os.Stat(transcriptFile); !os.IsNotExist(err) {
		t.Fatalf("expected transcript %s to be removed, stat err=%v", transcriptFile, err)
	}
}
