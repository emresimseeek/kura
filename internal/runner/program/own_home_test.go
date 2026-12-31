package program

import (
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
	for _, d := range []string{workDir, filepath.Join(home, ".claude"), filepath.Join(home, ".codex"), filepath.Join(home, ".gemini")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, prog := range []string{ClaudeCode, Codex, Antigravity} {
		sources := func(projectID string) map[string]bool {
			cfg, _, err := PrepareWall(WallSpec{
				Program: prog, RunnerDir: runnerDir, ProjectID: projectID, WorkDir: workDir,
				JobDir: filepath.Join(runnerDir, "jobs", projectID), Env: []string{"HOME=" + home},
			}, "/bin/true", nil)
			if err != nil {
				t.Fatalf("PrepareWall(%s, %s): %v", prog, projectID, err)
			}
			out := map[string]bool{cfg.HomeSrc: true}
			for _, m := range cfg.SessionMounts {
				out[m.Src] = true
			}
			return out
		}
		shared, own := sources("proj-a"), sources(buildproto.OwnHomeID("issue-1"))
		if len(own) < 2 {
			t.Fatalf("%s: own home has no session mounts: %v", prog, own)
		}
		for src := range own {
			if shared[src] {
				t.Fatalf("%s: %s is mounted for the project and for the own home", prog, src)
			}
		}
	}
}

func TestOwnToolEnvWithoutWall(t *testing.T) {
	runnerDir := t.TempDir()
	env := []string{"HOME=/home/someone", "PATH=/usr/bin", "GOPATH=/home/someone/go"}
	own := buildproto.OwnHomeID("issue-1")

	got, err := ownToolEnv(WallSpec{Program: OpenCode, RunnerDir: runnerDir, ProjectID: own}, env)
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
		{Program: OpenCode, RunnerDir: runnerDir, ProjectID: "proj-a"},
		{Program: ClaudeCode, RunnerDir: runnerDir, ProjectID: own},
	} {
		if got, err := ownToolEnv(wall, env); err != nil || envValue(got, "GOPATH") != "/home/someone/go" {
			t.Fatalf("%s %s: env changed: %v %v", wall.Program, wall.ProjectID, got, err)
		}
	}
}
