package program

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func TestOwnHomeSharesNoMountWithTheProject(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	runnerDir := filepath.Join(base, "runner")
	workDir := filepath.Join(runnerDir, "work", "APP-1")
	// Folders that the session lists do not name, one with a sign-in beside them, and Antigravity's.
	shared := []string{
		".claude/backups", ".claude/sessions", ".claude/a-later-version", ".codex/.tmp", ".codex/cache",
		".gemini/antigravity-cli/implicit", ".gemini/antigravity-cli/media_cas",
	}
	dirs := []string{workDir}
	for _, d := range shared {
		dirs = append(dirs, filepath.Join(home, filepath.FromSlash(d)))
	}
	if err := os.MkdirAll(filepath.Join(home, ".local", "share", "opencode"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ownID := buildproto.OwnHomeID("issue-1")
	for _, tc := range []struct {
		program string
		folders []string // of the shared directory, which an own home has of its own
		files   []string // that hold what jobs said, also when no job has made them yet
	}{
		{ClaudeCode, []string{".claude/projects", ".claude/backups", ".claude/sessions", ".claude/a-later-version"}, []string{".claude/history.jsonl"}},
		{Codex, []string{".codex/sessions", ".codex/.tmp", ".codex/cache"}, []string{".codex/history.jsonl", ".codex/session_index.jsonl", ".codex/turn_metadata_1.sqlite"}},
		{Antigravity, []string{".gemini/antigravity-cli/brain", ".gemini/antigravity-cli/implicit", ".gemini/antigravity-cli/media_cas"}, []string{".gemini/antigravity-cli/history.jsonl", ".gemini/antigravity-cli/conversation_summaries.db"}},
	} {
		sources := func(projectID string) (map[string]bool, map[string]string) {
			cfg, _, err := PrepareWall(WallSpec{
				Program: tc.program, RunnerDir: runnerDir, ProjectID: projectID, WorkDir: workDir,
				JobDir: filepath.Join(runnerDir, "jobs", projectID), Env: []string{"HOME=" + home},
			}, "/bin/true", nil)
			if err != nil {
				t.Fatalf("PrepareWall(%s, %s): %v", tc.program, projectID, err)
			}
			all, at := map[string]bool{cfg.HomeSrc: true}, map[string]string{}
			for _, m := range cfg.SessionMounts {
				if !m.ReadOnly {
					all[m.Src] = true
					at[m.Dst] = m.Src
				}
			}
			return all, at
		}
		ofProject, _ := sources("proj-a")
		ofOwn, at := sources(ownID)
		for src := range ofOwn {
			if ofProject[src] {
				t.Fatalf("%s: %s is mounted for the project and for the own home", tc.program, src)
			}
		}
		ownBase := evalSymlinksOrSelf(filepath.Join(runnerDir, "state", "sessions", ownID))
		for _, rel := range append(tc.folders, tc.files...) {
			dst := filepath.Join(evalSymlinksOrSelf(home), filepath.FromSlash(rel))
			if !strings.HasPrefix(at[dst], ownBase+string(os.PathSeparator)) {
				t.Errorf("%s: %s of the own home comes from %q", tc.program, rel, at[dst])
			}
		}
	}

	// OpenCode keeps sign-in and transcripts in one database: it gets no job with an own home.
	if _, err := (&OpenCodeCLI{}).Start(t.Context(), Spec{ProjectID: ownID}); !errors.Is(err, errOpenCodeOwnHome) {
		t.Fatalf("OpenCode started a job with an own home: %v", err)
	}
}

func TestOwnToolEnvWithoutWall(t *testing.T) {
	runnerDir := t.TempDir()
	env := []string{"HOME=/home/someone", "PATH=/usr/bin", "GOPATH=/home/someone/go"}
	own := buildproto.OwnHomeID("issue-1")

	got, err := ownToolEnv(WallSpec{Program: Antigravity, RunnerDir: runnerDir, ProjectID: own}, env)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(runnerDir, "state", "sessions", own, "home")
	if envValue(got, "HOME") != "/home/someone" || envValue(got, "GOPATH") != filepath.Join(dir, "go") {
		t.Fatalf("HOME must stay and GOPATH move: %v", got)
	}
	if !strings.HasPrefix(envValue(got, "PATH"), "/usr/bin"+string(os.PathListSeparator)) {
		t.Fatalf("PATH = %q, want the machine first", envValue(got, "PATH"))
	}
	for _, wall := range []WallSpec{
		{Program: Antigravity, RunnerDir: runnerDir, ProjectID: "proj-a"},
		{Program: ClaudeCode, RunnerDir: runnerDir, ProjectID: own},
	} {
		if got, err := ownToolEnv(wall, env); err != nil || envValue(got, "GOPATH") != "/home/someone/go" {
			t.Fatalf("%s %s: env changed: %v %v", wall.Program, wall.ProjectID, got, err)
		}
	}
}
