package program

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClaudeAuthStampTracksMetadataWithoutOpening(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, "custom-claude")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cli := &ClaudeCLI{extraEnv: []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + cfgDir}}
	s0 := cli.AuthStamp()

	cred := filepath.Join(cfgDir, ".credentials.json")
	if err := os.WriteFile(cred, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	s1 := cli.AuthStamp()
	if s1 == s0 {
		t.Fatal("expected stamp to change after creating .credentials.json")
	}

	// Unreadable permissions verify AuthStamp only uses stat metadata, never opens the file.
	if os.Geteuid() != 0 {
		if err := os.Chmod(cred, 0); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chmod(cred, 0o600) }()
		s2 := cli.AuthStamp()
		if s2 == s1 {
			t.Fatal("expected stamp to change when file mode changes")
		}
	}
	if err := os.Chmod(cred, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(cred, future, future); err != nil {
		t.Fatal(err)
	}
	if cli.AuthStamp() == s1 {
		t.Fatal("expected stamp to change when mtime changes")
	}
	if err := os.Remove(cred); err != nil {
		t.Fatal(err)
	}
	if cli.AuthStamp() == s1 {
		t.Fatal("expected stamp to change after removing .credentials.json")
	}
}

func TestCodexAuthStampTracksAuthFile(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, "codex-home")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cli := &CodexCLI{extraEnv: []string{"HOME=" + home, "CODEX_HOME=" + codexDir}}
	s0 := cli.AuthStamp()

	authFile := filepath.Join(codexDir, "auth.json")
	if err := os.WriteFile(authFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	s1 := cli.AuthStamp()
	if s1 == s0 {
		t.Fatal("expected stamp to change after creating auth.json")
	}
	if err := os.WriteFile(authFile, []byte(`{"x":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if cli.AuthStamp() == s1 {
		t.Fatal("expected stamp to change after resizing auth.json")
	}
}

func TestOpenCodeAuthStampTracksDatabaseAndWAL(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	ocDir := filepath.Join(dataDir, "opencode")
	if err := os.MkdirAll(ocDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cli := &OpenCodeCLI{extraEnv: []string{"HOME=" + home, "XDG_DATA_HOME=" + dataDir, "OPENCODE_DB=custom.db"}}
	if cli.MayUseKeychain() {
		t.Fatal("OpenCode should not claim keychain storage")
	}
	s0 := cli.AuthStamp()

	wal := filepath.Join(ocDir, "custom.db-wal")
	if err := os.WriteFile(wal, []byte("wal"), 0o600); err != nil {
		t.Fatal(err)
	}
	s1 := cli.AuthStamp()
	if s1 == s0 {
		t.Fatal("expected stamp to change after creating OPENCODE_DB-wal")
	}
	authFile := filepath.Join(ocDir, "auth.json")
	if err := os.WriteFile(authFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cli.AuthStamp() == s1 {
		t.Fatal("expected stamp to change after creating legacy auth.json")
	}
}

func TestAntigravityAuthStampTracksCredentialDirsAndSkipsNoise(t *testing.T) {
	home := t.TempDir()
	cliDir := filepath.Join(home, ".gemini", "antigravity-cli")
	brainDir := filepath.Join(cliDir, "brain")
	convDir := filepath.Join(cliDir, "conversations")
	cacheDir := filepath.Join(cliDir, "cache")
	for _, d := range []string{brainDir, convDir, cacheDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cli := &AntigravityCLI{extraEnv: []string{"HOME=" + home}}
	s0 := cli.AuthStamp()

	// Session and cache writes should not change the auth stamp.
	if err := os.WriteFile(filepath.Join(brainDir, "note.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(convDir, "c.db"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "projects.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cli.AuthStamp() != s0 {
		t.Fatal("expected brain/conversations/cache writes to be ignored")
	}

	// A new credential file under ~/.gemini/antigravity-cli changes the stamp immediately.
	tok := filepath.Join(cliDir, "oauth-token")
	if err := os.WriteFile(tok, []byte("tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	s1 := cli.AuthStamp()
	if s1 == s0 {
		t.Fatal("expected stamp to change after creating token file")
	}

	// A file under ~/.config/antigravity also changes the stamp.
	cfgDir := filepath.Join(home, ".config", "antigravity")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "auth"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cli.AuthStamp() == s1 {
		t.Fatal("expected stamp to change after creating file under ~/.config/antigravity")
	}
}
