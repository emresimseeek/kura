package program

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveTranscript_PreservesSignInAndOpenCode(t *testing.T) {
	home := t.TempDir()
	runnerDir := t.TempDir()
	t.Setenv("HOME", home)
	workDir := filepath.Join(runnerDir, "work", "KUR-42")
	const sessID = "sess-abc-123"

	// Claude Code: removes only session transcript in encoded project dir, keeps credentials.
	claudeDir := filepath.Join(home, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	enc := claudeProjectDirNames(workDir)[0]
	claudeProj := filepath.Join(claudeDir, "projects", enc)
	if err := os.MkdirAll(filepath.Join(claudeProj, sessID), 0o700); err != nil {
		t.Fatal(err)
	}
	credClaude := filepath.Join(claudeDir, ".credentials.json")
	if err := os.WriteFile(credClaude, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeProj, sessID+".jsonl"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	RemoveTranscript(ClaudeCode, runnerDir, "proj1", workDir, sessID)
	if _, err := os.Stat(claudeProj); !os.IsNotExist(err) {
		t.Fatalf("expected empty claude project transcript dir removed, err=%v", err)
	}
	if _, err := os.Stat(credClaude); err != nil {
		t.Fatalf("claude sign-in file must stay untouched: %v", err)
	}

	// Codex: removes rollout-*-<sessionID>.jsonl, preserves auth.json and state_*.sqlite.
	codexDir := filepath.Join(home, ".codex")
	t.Setenv("CODEX_HOME", codexDir)
	rolloutDir := filepath.Join(codexDir, "sessions", "2026", "12", "25")
	if err := os.MkdirAll(rolloutDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(rolloutDir, "rollout-2026-12-25T10-00-00-"+sessID+".jsonl")
	otherRollout := filepath.Join(rolloutDir, "rollout-2026-12-25T10-00-00-other.jsonl")
	authCodex := filepath.Join(codexDir, "auth.json")
	stateDB := filepath.Join(codexDir, "state_5.sqlite")
	for _, p := range []string{rollout, otherRollout, authCodex, stateDB} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	RemoveTranscript(Codex, runnerDir, "proj1", workDir, sessID)
	if _, err := os.Stat(rollout); !os.IsNotExist(err) {
		t.Fatalf("expected codex rollout removed, err=%v", err)
	}
	for _, keep := range []string{otherRollout, authCodex, stateDB} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("codex file %s must stay untouched: %v", keep, err)
		}
	}

	// Antigravity: removes brain/<sessionID> and conversations/<sessionID>.*, preserves sign-in.
	gemDir := filepath.Join(home, ".gemini")
	brainDir := filepath.Join(gemDir, "antigravity-acp", "brain", sessID)
	convFile := filepath.Join(gemDir, "antigravity-acp", "conversations", sessID+".pb")
	otherConv := filepath.Join(gemDir, "antigravity-acp", "conversations", "other.pb")
	gemAuth := filepath.Join(gemDir, "credentials.json")
	if err := os.MkdirAll(brainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(convFile), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{convFile, otherConv, gemAuth} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	RemoveTranscript(Antigravity, runnerDir, "proj1", workDir, sessID)
	if _, err := os.Stat(brainDir); !os.IsNotExist(err) {
		t.Fatalf("expected antigravity brain dir removed, err=%v", err)
	}
	if _, err := os.Stat(convFile); !os.IsNotExist(err) {
		t.Fatalf("expected antigravity conversation file removed, err=%v", err)
	}
	for _, keep := range []string{otherConv, gemAuth} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("antigravity file %s must stay untouched: %v", keep, err)
		}
	}

	// OpenCode: opencode.db holds credentials and transcripts together; must remain untouched.
	ocDir := filepath.Join(home, ".local", "share", "opencode")
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	if err := os.MkdirAll(ocDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ocDB := filepath.Join(ocDir, "opencode.db")
	if err := os.WriteFile(ocDB, []byte("creds-and-sessions"), 0o600); err != nil {
		t.Fatal(err)
	}
	RemoveTranscript(OpenCode, runnerDir, "proj1", workDir, sessID)
	if _, err := os.Stat(ocDB); err != nil {
		t.Fatalf("opencode.db must stay untouched: %v", err)
	}

	// Invalid session IDs are ignored safely.
	RemoveTranscript(ClaudeCode, runnerDir, "proj1", workDir, "../evil")
	RemoveTranscript(Codex, runnerDir, "proj1", workDir, "")
}
