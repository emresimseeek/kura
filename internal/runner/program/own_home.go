package program

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/emresimseeek/kura/internal/buildproto"
)

// ownToolDirs are the variables that say where common tools cache and install, with the folder
// of each in an own home.
var ownToolDirs = [][2]string{
	{"XDG_CACHE_HOME", ".cache"},
	{"npm_config_cache", ".cache/npm"},
	{"npm_config_prefix", ".local"},
	{"GOCACHE", ".cache/go-build"},
	{"GOPATH", "go"},
	{"GOMODCACHE", "go/pkg/mod"},
	{"CARGO_HOME", ".cargo"},
	{"PIP_CACHE_DIR", ".cache/pip"},
	{"PYTHONUSERBASE", ".local"},
	{"UV_CACHE_DIR", ".cache/uv"},
	{"UV_TOOL_DIR", ".local/share/uv/tools"},
	{"BUN_INSTALL", ".bun"},
	{"GRADLE_USER_HOME", ".gradle"},
}

// ownToolEnv does without the wall what it can for a job with an own home. It is for the programs
// whose shell writes wherever the user can: what such a job caches and installs goes to its own
// home. Claude Code and Codex hold their shell to the working copy, and moving these folders
// would only hide from it what it reads today. HOME and the folders of the programs stay, because
// the sign-ins are there.
func ownToolEnv(wall WallSpec, env []string) ([]string, error) {
	if wall.CheckOnly || wall.RunnerDir == "" || !buildproto.IsOwnHomeID(wall.ProjectID) ||
		(wall.Program != OpenCode && wall.Program != Antigravity) {
		return env, nil
	}
	home := filepath.Join(wall.RunnerDir, "state", "sessions", wall.ProjectID, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, fmt.Errorf("create own home: %w", err)
	}
	var own []string
	for _, d := range ownToolDirs {
		own = append(own, d[0]+"="+filepath.Join(home, filepath.FromSlash(d[1])))
	}
	// What the job installs is found after what the machine has. Windows may spell it Path.
	name, path := "PATH", ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			name, path = k, v
		}
	}
	for _, bin := range []string{".local/bin", "go/bin", ".cargo/bin", ".bun/bin"} {
		path += string(os.PathListSeparator) + filepath.Join(home, filepath.FromSlash(bin))
	}
	return mergeEnv(env, own, []string{name + "=" + strings.TrimPrefix(path, string(os.PathListSeparator))}), nil
}
