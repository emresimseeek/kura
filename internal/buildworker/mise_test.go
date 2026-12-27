//go:build !windows

package buildworker

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/emresimseeek/kura/internal/buildproto"
)

func writeExec(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runMiseWorkerBuild(t *testing.T, w *Worker, id, setupCmd, cmd string, env map[string]string) (buildproto.WorkerMsg, string) {
	t.Helper()
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer sConn.Close()
		w.handleRun(context.Background(), sConn, buildproto.WorkerMsg{
			Type:       buildproto.MsgRun,
			Protocol:   buildproto.ProtocolVersion,
			ID:         id,
			ProjectID:  "proj-a",
			WorkKey:    "KUR-1",
			SetupCmd:   setupCmd,
			RunSetup:   setupCmd != "",
			Command:    cmd,
			Env:        env,
			TimeoutSec: 30,
			FullSync:   false,
		})
	}()
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_ = buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: id})
	}()
	var out strings.Builder
	var last buildproto.WorkerMsg
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(cConn, &m); err != nil {
			t.Fatalf("read frame %s: %v", id, err)
		}
		if m.Type == buildproto.MsgOutput {
			out.Write(m.Data)
		} else if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
			last = m
			break
		}
	}
	<-writeDone
	<-done
	return last, out.String()
}

func lsJSON(t *testing.T, m map[string][]miseLsEntry) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestResolveMiseBinPathsSafeEnvAndValidation(t *testing.T) {
	base := t.TempDir()
	projDir := filepath.Join(base, "work", "projects", "proj-a")
	buildDir := filepath.Join(projDir, "builds", "KUR-1")
	tmpDir := filepath.Join(projDir, "tmp", "run-1")
	installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
	goInstall := filepath.Join(installs, "go", "1.27.5")
	goBin := filepath.Join(goInstall, "bin")
	outsideBin := filepath.Join(base, "outside-bin")
	escapeLink := filepath.Join(installs, "evil", "1.0.0", "bin")
	for _, d := range []string{buildDir, tmpDir, goBin, outsideBin, filepath.Dir(escapeLink)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outsideBin, escapeLink); err != nil {
		t.Fatal(err)
	}

	rootLS := lsJSON(t, map[string][]miseLsEntry{
		"go": {
			{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goInstall, Installed: true},
		},
	})

	envLog := filepath.Join(base, "env.log")
	fakeMise := filepath.Join(base, "fake-mise")
	writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
{
  echo "ARGS=$*"
  echo "PWD=$(pwd)"
  echo "MISE_SAFE=$MISE_SAFE"
  echo "MISE_NO_HOOKS=$MISE_NO_HOOKS"
  echo "MISE_NO_ENV=$MISE_NO_ENV"
  echo "MISE_AUTO_INSTALL=$MISE_AUTO_INSTALL"
  echo "MISE_YES=$MISE_YES"
  echo "MISE_CEILING_PATHS=$MISE_CEILING_PATHS"
  echo "MISE_CACHE_DIR=$MISE_CACHE_DIR"
  echo "MISE_STATE_DIR=$MISE_STATE_DIR"
  echo "MISE_IDIOMATIC=$MISE_IDIOMATIC_VERSION_FILE_ENABLE_TOOLS"
  echo "CI=${CI-UNSET}"
} >> %q
echo "UNTRUSTED_REPO_WARNING" >&2
if [ "$1" = "ls" ] && [ "$2" = "--current" ] && [ "$3" = "--json" ]; then
  printf '%%s\n' %q
  exit 0
fi
if [ "$1" = "bin-paths" ]; then
  printf '%%s\n' %q %q %q "relative/bin" "/bad:colon/bin"
  exit 0
fi
echo "unexpected args: $*" >&2
exit 2
`, envLog, rootLS, goBin, outsideBin, escapeLink))

	w, err := New(Options{Dir: filepath.Join(base, "work"), Socket: shortSockPath(t), Unconfined: true})
	if err != nil {
		t.Fatal(err)
	}
	w.miseBin = fakeMise
	t.Setenv("CI", "true")

	got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir)
	if len(got) != 1 || got[0] != goBin {
		t.Fatalf("expected only [%s], got %v", goBin, got)
	}
	if len(refs) != 1 || refs[0] != "go/1.27.5" {
		t.Fatalf("expected tool refs [go/1.27.5], got %v", refs)
	}
	rawEnv, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	envText := string(rawEnv)
	for _, want := range []string{
		"ARGS=ls --current --json",
		"ARGS=bin-paths",
		"PWD=" + buildDir,
		"MISE_SAFE=1",
		"MISE_NO_HOOKS=1",
		"MISE_NO_ENV=1",
		"MISE_AUTO_INSTALL=0",
		"MISE_YES=0",
		"MISE_CEILING_PATHS=" + filepath.Dir(buildDir),
		"MISE_CACHE_DIR=" + filepath.Join(tmpDir, "mise-probe-cache"),
		"MISE_STATE_DIR=" + filepath.Join(tmpDir, "mise-probe-state"),
		"MISE_IDIOMATIC=" + miseIdiomaticTools,
		"CI=UNSET",
	} {
		if !strings.Contains(envText, want+"\n") {
			t.Errorf("probe env missing %q in:\n%s", want, envText)
		}
	}
	// Ephemeral probe dirs must be cleaned up right after probing.
	if pathExists(filepath.Join(tmpDir, "mise-probe-cache")) || pathExists(filepath.Join(tmpDir, "mise-probe-state")) {
		t.Fatal("expected ephemeral mise probe dirs removed after resolveMiseBinPaths")
	}
}

func TestResolveMiseBinPathsSubdirsAndConflicts(t *testing.T) {
	t.Run("root vs subdir and installed vs missing conflicts", func(t *testing.T) {
		base := t.TempDir()
		projDir := filepath.Join(base, "work", "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		tmpDir := filepath.Join(projDir, "tmp", "run-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")

		goRootInst := filepath.Join(installs, "go", "1.27.5")
		goRoot := filepath.Join(goRootInst, "bin")
		goOldInst := filepath.Join(installs, "go", "1.26.0")
		goOld := filepath.Join(goOldInst, "bin")
		pnpmDir := filepath.Join(installs, "pnpm", "12.28.0")
		node24Inst := filepath.Join(installs, "node", "24.0.0")
		node24 := filepath.Join(node24Inst, "bin")
		node26Inst := filepath.Join(installs, "node", "26.15.0")
		ruby34Inst := filepath.Join(installs, "ruby", "3.4.0")
		ruby34 := filepath.Join(ruby34Inst, "bin")
		zigDir := filepath.Join(installs, "zig", "0.14.0")
		for _, d := range []string{
			buildDir, tmpDir, goRoot, goOld, pnpmDir, node24, ruby34, zigDir,
			filepath.Join(buildDir, "web"),
			filepath.Join(buildDir, "app1"),
			filepath.Join(buildDir, "app2"),
			filepath.Join(buildDir, "app3"),
			filepath.Join(buildDir, "app4"),
			filepath.Join(buildDir, ".hidden"),
			filepath.Join(buildDir, "vendor", "sub"),
			filepath.Join(buildDir, "build", "sub"),
			filepath.Join(buildDir, "dist", "sub"),
			filepath.Join(buildDir, "target", "sub"),
			filepath.Join(buildDir, "confd", ".mise", "conf.d"),
			filepath.Join(buildDir, "node_modules"),
			filepath.Join(base, "real-linked"),
		} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range []struct {
			path string
			body string
		}{
			{filepath.Join(buildDir, "web", ".tool-versions"), "go 1.26.0\n"},
			{filepath.Join(buildDir, "app1", "package.json"), `{"devEngines":{"runtime":{"name":"node","version":"24"}}}`},
			{filepath.Join(buildDir, "app2", "package.json"), `{"devEngines":{"runtime":{"name":"node","version":"26"}}}`},
			{filepath.Join(buildDir, "app3", "package.json"), `{"devEngines":{"runtime":{"name":"ruby","version":"3.4.0"}}}`},
			{filepath.Join(buildDir, "app4", ".tool-versions"), "ruby 3.4.0\n"},
			{filepath.Join(buildDir, ".hidden", "mise.toml"), "[tools]\ngo = \"1.27.5\"\n"},
			{filepath.Join(buildDir, "vendor", "sub", ".tool-versions"), "go 1.27.5\n"},
			{filepath.Join(buildDir, "build", "sub", ".tool-versions"), "go 1.27.5\n"},
			{filepath.Join(buildDir, "dist", "sub", ".tool-versions"), "go 1.27.5\n"},
			{filepath.Join(buildDir, "target", "sub", ".tool-versions"), "go 1.27.5\n"},
			{filepath.Join(buildDir, "confd", ".mise", "conf.d", "tools.toml"), "[tools]\ngo = \"1.27.5\"\n"},
			{filepath.Join(buildDir, "node_modules", "package.json"), `{"packageManager":"pnpm@12.28.0"}`},
			{filepath.Join(base, "real-linked", "mise.toml"), "[tools]\nzig = \"0.14.0\"\n"},
		} {
			if err := os.WriteFile(f.path, []byte(f.body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(filepath.Join(base, "real-linked"), filepath.Join(buildDir, "linked")); err != nil {
			t.Fatal(err)
		}

		fakeMise := filepath.Join(base, "fake-mise")
		writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "trust" ]; then
  printf '%%s: untrusted\n' "$(pwd)"
  exit 0
fi
if [ "$1" = "ls" ]; then
  case "$(pwd)" in
    %q) printf '%%s\n' %q ;;
    %q) printf '%%s\n' %q ;;
    %q) printf '%%s\n' %q ;;
    %q) printf '%%s\n' %q ;;
    %q) printf '%%s\n' %q ;;
    %q) printf '%%s\n' %q ;;
    %q|%q|%q|%q|%q|%q) printf '%%s\n' %q ;;
    *) printf '%%s\n' %q ;;
  esac
  exit 0
fi
case "$(pwd)" in
  %q) printf '%%s\n' %q ;;
  %q) printf '%%s\n' %q %q ;;
  %q) printf '%%s\n' %q ;;
  %q) printf '%%s\n' ;;
  %q) printf '%%s\n' %q ;;
  %q) printf '%%s\n' %q ;;
  %q|%q|%q|%q|%q|%q) printf '%%s\n' %q ;;
  *) printf '%%s\n' %q ;;
esac
`,
			buildDir, lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
			}),
			filepath.Join(buildDir, "web"), lsJSON(t, map[string][]miseLsEntry{
				"go":   {{Version: "1.26.0", RequestedVersion: "1.26.0", InstallPath: goOldInst, Installed: true}},
				"pnpm": {{Version: "12.28.0", RequestedVersion: "12.28.0", InstallPath: pnpmDir, Installed: true}},
			}),
			filepath.Join(buildDir, "app1"), lsJSON(t, map[string][]miseLsEntry{
				"go":   {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
				"node": {{Version: "24.0.0", RequestedVersion: "24", InstallPath: node24Inst, Installed: true}},
			}),
			filepath.Join(buildDir, "app2"), lsJSON(t, map[string][]miseLsEntry{
				"go":   {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
				"node": {{Version: "26.15.0", RequestedVersion: "26", InstallPath: node26Inst, Installed: false}},
			}),
			filepath.Join(buildDir, "app3"), lsJSON(t, map[string][]miseLsEntry{
				"go":   {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
				"ruby": {{Version: "3.4.0", RequestedVersion: "3.4.0", InstallPath: ruby34Inst, Installed: true}},
			}),
			filepath.Join(buildDir, "app4"), lsJSON(t, map[string][]miseLsEntry{
				"go":   {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
				"ruby": {{Version: "3.4.0", RequestedVersion: "3.4.0", InstallPath: ruby34Inst, Installed: true}},
			}),
			filepath.Join(buildDir, ".hidden"),
			filepath.Join(buildDir, "vendor", "sub"),
			filepath.Join(buildDir, "build", "sub"),
			filepath.Join(buildDir, "dist", "sub"),
			filepath.Join(buildDir, "target", "sub"),
			filepath.Join(buildDir, "confd"),
			lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
			}),
			lsJSON(t, map[string][]miseLsEntry{
				"zig": {{Version: "0.14.0", RequestedVersion: "0.14.0", InstallPath: zigDir, Installed: true}},
			}),
			buildDir, goRoot,
			filepath.Join(buildDir, "web"), goOld, pnpmDir,
			filepath.Join(buildDir, "app1"), node24,
			filepath.Join(buildDir, "app2"),
			filepath.Join(buildDir, "app3"), ruby34,
			filepath.Join(buildDir, "app4"), ruby34,
			filepath.Join(buildDir, ".hidden"),
			filepath.Join(buildDir, "vendor", "sub"),
			filepath.Join(buildDir, "build", "sub"),
			filepath.Join(buildDir, "dist", "sub"),
			filepath.Join(buildDir, "target", "sub"),
			filepath.Join(buildDir, "confd"),
			goRoot,
			zigDir, // must never be reached for node_modules or linked
		))

		w, err := New(Options{Dir: filepath.Join(base, "work"), Socket: shortSockPath(t), Unconfined: true})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = fakeMise

		got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir)
		// go differs between root (1.27.5) and web (1.26.0), so it stays off direct PATH (shims handle both).
		// node differs between app1 (24 installed) and app2 (26 missing), so it stays off direct PATH.
		want := []string{ruby34, pnpmDir}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("got paths %v, want %v", got, want)
		}
		wantRefs := []string{"ruby/3.4.0", "pnpm/12.28.0"}
		if strings.Join(refs, "|") != strings.Join(wantRefs, "|") {
			t.Fatalf("got refs %v, want %v", refs, wantRefs)
		}
	})

	t.Run("missing root pin is not shadowed by installed subdir pin", func(t *testing.T) {
		base := t.TempDir()
		projDir := filepath.Join(base, "work", "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		tmpDir := filepath.Join(projDir, "tmp", "run-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")

		goMissingInst := filepath.Join(installs, "go", "1.27.5")
		goSubInst := filepath.Join(installs, "go", "1.26.0")
		goSub := filepath.Join(goSubInst, "bin")
		for _, d := range []string{buildDir, tmpDir, goSub, filepath.Join(buildDir, "sub")} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(buildDir, "sub", ".tool-versions"), []byte("go 1.26.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		fakeMise := filepath.Join(base, "fake-mise")
		writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "trust" ]; then
  printf '%%s: untrusted\n' "$(pwd)"
  exit 0
fi
if [ "$1" = "ls" ]; then
  if [ "$(pwd)" = %q ]; then
    printf '%%s\n' %q
  else
    printf '%%s\n' %q
  fi
  exit 0
fi
if [ "$(pwd)" = %q ]; then
  printf '%%s\n' %q
fi
`,
			buildDir, lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goMissingInst, Installed: false}},
			}),
			lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.26.0", RequestedVersion: "1.26.0", InstallPath: goSubInst, Installed: true}},
			}),
			filepath.Join(buildDir, "sub"), goSub,
		))

		w, err := New(Options{Dir: filepath.Join(base, "work"), Socket: shortSockPath(t), Unconfined: true})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = fakeMise

		got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir)
		if len(got) != 0 || len(refs) != 0 {
			t.Fatalf("expected missing root pin to block subdir go, got paths=%v refs=%v", got, refs)
		}
	})

	t.Run("global pin overridden by subdir leaves tool on shims", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		shims := filepath.Join(projDir, ".local", "share", "mise", "shims")
		goGlobalInst := filepath.Join(installs, "go", "1.27.5")
		goSubInst := filepath.Join(installs, "go", "1.26.0")
		for _, d := range []string{
			filepath.Join(buildDir, "web"),
			filepath.Join(goGlobalInst, "bin"),
			filepath.Join(goSubInst, "bin"),
			shims,
		} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(buildDir, "web", ".tool-versions"), []byte("go 1.26.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeExec(t, filepath.Join(goGlobalInst, "bin", "go"), "#!/bin/sh\necho go1.27.5\n")
		writeExec(t, filepath.Join(goSubInst, "bin", "go"), "#!/bin/sh\necho go1.26.0\n")
		writeExec(t, filepath.Join(shims, "go"), fmt.Sprintf(`#!/bin/sh
if [ "$(pwd)" = %q ]; then
  exec %q "$@"
fi
exec %q "$@"
`, filepath.Join(buildDir, "web"), filepath.Join(goSubInst, "bin", "go"), filepath.Join(goGlobalInst, "bin", "go")))

		fakeMise := filepath.Join(projDir, "fake-mise")
		writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "ls" ]; then
  if [ "$(pwd)" = %q ]; then
    printf '%%s\n' %q
  else
    printf '%%s\n' %q
  fi
  exit 0
fi
if [ "$(pwd)" = %q ]; then
  printf '%%s\n' %q
else
  printf '%%s\n' %q
fi
`,
			filepath.Join(buildDir, "web"), lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.26.0", RequestedVersion: "1.26.0", InstallPath: goSubInst, Installed: true}},
			}),
			lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goGlobalInst, Installed: true}},
			}),
			filepath.Join(buildDir, "web"), filepath.Join(goSubInst, "bin"),
			filepath.Join(goGlobalInst, "bin"),
		))

		w, err := New(Options{
			Dir:        workDir,
			Socket:     shortSockPath(t),
			Unconfined: runtime.GOOS != "linux",
			Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = fakeMise

		resp, out := runMiseWorkerBuild(t, w, "run-subdir", "", "echo root=$(go version) && echo web=$(cd web && go version)", nil)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("run-subdir failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "root=go1.27.5") || !strings.Contains(out, "web=go1.26.0") {
			t.Fatalf("expected root=go1.27.5 and web=go1.26.0, got %q", out)
		}
	})

	t.Run("nested apps/web pin and previously skipped folders are not shadowed", func(t *testing.T) {
		for _, subRel := range []string{
			"apps/web",
			".hidden",
			"build/sub",
			"dist/sub",
			"target/sub",
			"vendor/sub",
			"confd/.mise/conf.d",
		} {
			t.Run(subRel, func(t *testing.T) {
				base := t.TempDir()
				workDir := filepath.Join(base, "work")
				projDir := filepath.Join(workDir, "projects", "proj-a")
				buildDir := filepath.Join(projDir, "builds", "KUR-1")
				installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
				shims := filepath.Join(projDir, ".local", "share", "mise", "shims")
				node24Inst := filepath.Join(installs, "node", "24.0.0")
				node26Inst := filepath.Join(installs, "node", "26.15.0")
				subDir := filepath.Join(buildDir, filepath.FromSlash(subRel))
				runSub := subDir
				cfgFile := filepath.Join(subDir, ".tool-versions")
				if strings.HasSuffix(subRel, ".mise/conf.d") {
					runSub = filepath.Dir(filepath.Dir(subDir))
					cfgFile = filepath.Join(subDir, "node.toml")
				}
				for _, d := range []string{
					subDir,
					filepath.Join(node24Inst, "bin"),
					filepath.Join(node26Inst, "bin"),
					shims,
				} {
					if err := os.MkdirAll(d, 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(buildDir, ".tool-versions"), []byte("node 24.0.0\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfgFile, []byte("node 26.15.0\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				writeExec(t, filepath.Join(node24Inst, "bin", "node"), "#!/bin/sh\necho v24.0.0\n")
				writeExec(t, filepath.Join(node26Inst, "bin", "node"), "#!/bin/sh\necho v26.15.0\n")
				writeExec(t, filepath.Join(shims, "node"), fmt.Sprintf(`#!/bin/sh
if [ "$(pwd)" = %q ]; then
  exec %q "$@"
fi
exec %q "$@"
`, runSub, filepath.Join(node26Inst, "bin", "node"), filepath.Join(node24Inst, "bin", "node")))

				fakeMise := filepath.Join(projDir, "fake-mise")
				writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "ls" ]; then
  if [ "$(pwd)" = %q ]; then
    printf '%%s\n' %q
  else
    printf '%%s\n' %q
  fi
  exit 0
fi
if [ "$(pwd)" = %q ]; then
  printf '%%s\n' %q
else
  printf '%%s\n' %q
fi
`,
					runSub, lsJSON(t, map[string][]miseLsEntry{
						"node": {{Version: "26.15.0", RequestedVersion: "26.15.0", InstallPath: node26Inst, Installed: true}},
					}),
					lsJSON(t, map[string][]miseLsEntry{
						"node": {{Version: "24.0.0", RequestedVersion: "24.0.0", InstallPath: node24Inst, Installed: true}},
					}),
					runSub, filepath.Join(node26Inst, "bin"),
					filepath.Join(node24Inst, "bin"),
				))

				w, err := New(Options{
					Dir:        workDir,
					Socket:     shortSockPath(t),
					Unconfined: runtime.GOOS != "linux",
					Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
				})
				if err != nil {
					t.Fatal(err)
				}
				w.miseBin = fakeMise

				relRun, err := filepath.Rel(buildDir, runSub)
				if err != nil {
					t.Fatal(err)
				}
				cmd := fmt.Sprintf("echo root=$(node --version) && echo sub=$(cd %q && node --version)", filepath.ToSlash(relRun))
				resp, out := runMiseWorkerBuild(t, w, "run-nested", "", cmd, nil)
				if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
					t.Fatalf("run-nested failed: %+v out=%q", resp, out)
				}
				if !strings.Contains(out, "root=v24.0.0") || !strings.Contains(out, "sub=v26.15.0") {
					t.Fatalf("expected root=v24.0.0 and sub=v26.15.0, got %q", out)
				}
			})
		}
	})

	t.Run("more than 32 config subdirs and deep trees fall back to shims", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		tmpDir := filepath.Join(projDir, "tmp", "run-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		shims := filepath.Join(projDir, ".local", "share", "mise", "shims")
		goRootInst := filepath.Join(installs, "go", "1.27.5")
		goSubInst := filepath.Join(installs, "go", "1.26.0")
		for _, d := range []string{
			buildDir,
			tmpDir,
			filepath.Join(goRootInst, "bin"),
			filepath.Join(goSubInst, "bin"),
			shims,
		} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(buildDir, ".tool-versions"), []byte("go 1.27.5\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var lastSub string
		for i := 1; i <= maxMiseSubdirs+1; i++ {
			sub := filepath.Join(buildDir, fmt.Sprintf("pkg%02d", i))
			if err := os.MkdirAll(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			ver := "1.27.5"
			if i == maxMiseSubdirs+1 {
				ver = "1.26.0"
				lastSub = sub
			}
			if err := os.WriteFile(filepath.Join(sub, ".tool-versions"), []byte("go "+ver+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeExec(t, filepath.Join(goRootInst, "bin", "go"), "#!/bin/sh\necho go1.27.5\n")
		writeExec(t, filepath.Join(goSubInst, "bin", "go"), "#!/bin/sh\necho go1.26.0\n")
		writeExec(t, filepath.Join(shims, "go"), fmt.Sprintf(`#!/bin/sh
if [ "$(pwd)" = %q ]; then
  exec %q "$@"
fi
exec %q "$@"
`, lastSub, filepath.Join(goSubInst, "bin", "go"), filepath.Join(goRootInst, "bin", "go")))

		fakeMise := filepath.Join(projDir, "fake-mise")
		writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "ls" ]; then
  if [ "$(pwd)" = %q ]; then
    printf '%%s\n' %q
  else
    printf '%%s\n' %q
  fi
  exit 0
fi
if [ "$(pwd)" = %q ]; then
  printf '%%s\n' %q
else
  printf '%%s\n' %q
fi
`,
			lastSub, lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.26.0", RequestedVersion: "1.26.0", InstallPath: goSubInst, Installed: true}},
			}),
			lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
			}),
			lastSub, filepath.Join(goSubInst, "bin"),
			filepath.Join(goRootInst, "bin"),
		))

		w, err := New(Options{
			Dir:        workDir,
			Socket:     shortSockPath(t),
			Unconfined: runtime.GOOS != "linux",
			Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = fakeMise

		if got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir); len(got) != 0 || len(refs) != 0 {
			t.Fatalf("expected >%d config subdirs to fall back to shims, got paths=%v refs=%v", maxMiseSubdirs, got, refs)
		}
		cmd := fmt.Sprintf("echo root=$(go version) && echo last=$(cd %q && go version)", filepath.Base(lastSub))
		resp, out := runMiseWorkerBuild(t, w, "run-many", "", cmd, nil)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("run-many failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "root=go1.27.5") || !strings.Contains(out, "last=go1.26.0") {
			t.Fatalf("expected root=go1.27.5 and last=go1.26.0, got %q", out)
		}

		// A directory deeper than maxMiseWalkDepth must also fall back cleanly.
		deepRoot := filepath.Join(base, "deep")
		deep := deepRoot
		for i := 0; i <= maxMiseWalkDepth+1; i++ {
			deep = filepath.Join(deep, "d")
		}
		if err := os.MkdirAll(deep, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, ok := findMiseSubdirs(context.Background(), deepRoot, maxMiseSubdirs, maxMiseWalkDepth, maxMiseWalkDirs); ok {
			t.Fatalf("expected depth > %d to report incomplete walk", maxMiseWalkDepth)
		}
	})

	t.Run("more than 32 unpinned package.json files still resolve root pin", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		tmpDir := filepath.Join(projDir, "tmp", "run-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		pnpmDir := filepath.Join(installs, "pnpm", "12.28.0")
		for _, d := range []string{buildDir, tmpDir, pnpmDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(buildDir, "package.json"), []byte(`{"packageManager":"pnpm@12.28.0"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= maxMiseSubdirs+4; i++ {
			sub := filepath.Join(buildDir, "packages", fmt.Sprintf("pkg%02d", i))
			if err := os.MkdirAll(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			// Include engines.node (ignored by mise), empty go.mod, and empty Gemfile.
			if err := os.WriteFile(filepath.Join(sub, "package.json"), []byte(fmt.Sprintf(`{"name":"pkg-%d","engines":{"node":">=20"}}`, i)+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if i == 1 {
				if err := os.WriteFile(filepath.Join(sub, "go.mod"), []byte("module example.com/nopin\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if i == 2 {
				if err := os.WriteFile(filepath.Join(sub, "Gemfile"), []byte("source \"https://rubygems.org\"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}

		fakeMise := filepath.Join(projDir, "fake-mise")
		writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "ls" ]; then
  printf '%%s\n' %q
  exit 0
fi
printf '%%s\n' %q
`, lsJSON(t, map[string][]miseLsEntry{
			"pnpm": {{Version: "12.28.0", RequestedVersion: "12.28.0", InstallPath: pnpmDir, Installed: true}},
		}), pnpmDir))

		w, err := New(Options{Dir: workDir, Socket: shortSockPath(t), Unconfined: true})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = fakeMise

		got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir)
		if len(got) != 1 || got[0] != pnpmDir {
			t.Fatalf("expected root pnpm pin [%s] despite >%d unpinned package.json files, got %v", pnpmDir, maxMiseSubdirs, got)
		}
		if len(refs) != 1 || refs[0] != "pnpm/12.28.0" {
			t.Fatalf("expected refs [pnpm/12.28.0], got %v", refs)
		}

		// Adding one conflicting pinned package.json must still be discovered and probed.
		conflictSub := filepath.Join(buildDir, "packages", "pkg05")
		if err := os.WriteFile(filepath.Join(conflictSub, "package.json"), []byte(`{"packageManager":"pnpm@11.0.0"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		pnpmOldDir := filepath.Join(installs, "pnpm", "11.0.0")
		if err := os.MkdirAll(pnpmOldDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "ls" ]; then
  if [ "$(pwd)" = %q ]; then
    printf '%%s\n' %q
  else
    printf '%%s\n' %q
  fi
  exit 0
fi
if [ "$(pwd)" = %q ]; then
  printf '%%s\n' %q
else
  printf '%%s\n' %q
fi
`, conflictSub, lsJSON(t, map[string][]miseLsEntry{
			"pnpm": {{Version: "11.0.0", RequestedVersion: "11.0.0", InstallPath: pnpmOldDir, Installed: true}},
		}), lsJSON(t, map[string][]miseLsEntry{
			"pnpm": {{Version: "12.28.0", RequestedVersion: "12.28.0", InstallPath: pnpmDir, Installed: true}},
		}), conflictSub, pnpmOldDir, pnpmDir))
		if got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir); len(got) != 0 || len(refs) != 0 {
			t.Fatalf("expected conflicting pinned package.json to stay off direct PATH, got paths=%v refs=%v", got, refs)
		}
	})

	t.Run("global config with env keeps tools on shims and preserves tool refs", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		tmpDir := filepath.Join(projDir, "tmp", "run-1")
		miseCfg := filepath.Join(projDir, ".config", "mise")
		goInst := filepath.Join(projDir, ".local", "share", "mise", "installs", "go", "1.27.5")
		for _, d := range []string{buildDir, tmpDir, miseCfg, filepath.Join(goInst, "bin")} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(miseCfg, "config.toml"), []byte("[env]\nGLOBAL_VAR = \"1\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		fakeMise := filepath.Join(projDir, "fake-mise")
		writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "ls" ]; then
  printf '%%s\n' %q
  exit 0
fi
printf '%%s\n' %q
`, lsJSON(t, map[string][]miseLsEntry{
			"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goInst, Installed: true}},
		}), filepath.Join(goInst, "bin")))

		w, err := New(Options{Dir: workDir, Socket: shortSockPath(t), Unconfined: true})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = fakeMise

		got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir)
		if len(got) != 0 {
			t.Fatalf("expected global [env] to keep tools on shims, got paths=%v", got)
		}
		if len(refs) != 1 || refs[0] != "go/1.27.5" {
			t.Fatalf("expected resolved tool ref [go/1.27.5] kept for last-use tracking, got %v", refs)
		}
	})

	t.Run("subdir ls failure, truncated output, and deadline fall back to shims", func(t *testing.T) {
		setupCase := func(t *testing.T) (projDir, buildDir, tmpDir, subDir, goRootInst, goRoot string, w *Worker) {
			t.Helper()
			base := t.TempDir()
			projDir = filepath.Join(base, "work", "projects", "proj-a")
			buildDir = filepath.Join(projDir, "builds", "KUR-1")
			tmpDir = filepath.Join(projDir, "tmp", "run-1")
			installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
			goRootInst = filepath.Join(installs, "go", "1.27.5")
			goRoot = filepath.Join(goRootInst, "bin")
			subDir = filepath.Join(buildDir, "sub")
			for _, d := range []string{buildDir, subDir, tmpDir, goRoot} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(subDir, "mise.toml"), []byte("[tools]\ngo = \"1.26.0\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			w, err := New(Options{Dir: filepath.Join(base, "work"), Socket: shortSockPath(t), Unconfined: true})
			if err != nil {
				t.Fatal(err)
			}
			return projDir, buildDir, tmpDir, subDir, goRootInst, goRoot, w
		}

		t.Run("exit error", func(t *testing.T) {
			projDir, buildDir, tmpDir, subDir, goRootInst, goRoot, w := setupCase(t)
			fakeMise := filepath.Join(projDir, "fake-mise")
			writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "trust" ]; then
  printf '%%s: untrusted\n' "$(pwd)"
  exit 0
fi
if [ "$1" = "ls" ]; then
  if [ "$(pwd)" = %q ]; then
    exit 1
  fi
  printf '%%s\n' %q
  exit 0
fi
printf '%%s\n' %q
`, subDir, lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
			}), goRoot))
			w.miseBin = fakeMise
			if got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir); len(got) != 0 || len(refs) != 0 {
				t.Fatalf("expected subdir ls failure to return nil, got paths=%v refs=%v", got, refs)
			}
		})

		t.Run("truncated json", func(t *testing.T) {
			projDir, buildDir, tmpDir, subDir, goRootInst, goRoot, w := setupCase(t)
			fakeMise := filepath.Join(projDir, "fake-mise")
			rootJSON := lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
			})
			// Valid JSON prefix followed by trailing spaces exceeding maxMiseOutputBytes.
			padded := filepath.Join(projDir, "big-ls.json")
			if err := os.WriteFile(padded, []byte(rootJSON+strings.Repeat(" ", maxMiseOutputBytes+16)), 0o600); err != nil {
				t.Fatal(err)
			}
			writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "trust" ]; then
  printf '%%s: untrusted\n' "$(pwd)"
  exit 0
fi
if [ "$1" = "ls" ]; then
  if [ "$(pwd)" = %q ]; then
    cat %q
    exit 0
  fi
  printf '%%s\n' %q
  exit 0
fi
printf '%%s\n' %q
`, subDir, padded, rootJSON, goRoot))
			w.miseBin = fakeMise
			if got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir); len(got) != 0 || len(refs) != 0 {
				t.Fatalf("expected truncated subdir ls output to return nil, got paths=%v refs=%v", got, refs)
			}
		})

		t.Run("deadline during only subdir", func(t *testing.T) {
			projDir, buildDir, tmpDir, subDir, goRootInst, goRoot, w := setupCase(t)
			entered := filepath.Join(projDir, "entered.fifo")
			if err := syscall.Mkfifo(entered, 0o600); err != nil {
				t.Fatal(err)
			}
			release := filepath.Join(projDir, "release.fifo")
			if err := syscall.Mkfifo(release, 0o600); err != nil {
				t.Fatal(err)
			}
			fakeMise := filepath.Join(projDir, "fake-mise")
			writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" = "trust" ]; then
  printf '%%s: untrusted\n' "$(pwd)"
  exit 0
fi
if [ "$1" = "ls" ]; then
  if [ "$(pwd)" = %q ]; then
    echo x > %q
    read _ < %q
    printf '%%s\n' %q
    exit 0
  fi
  printf '%%s\n' %q
  exit 0
fi
printf '%%s\n' %q
`, subDir, entered, release, lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
			}), lsJSON(t, map[string][]miseLsEntry{
				"go": {{Version: "1.27.5", RequestedVersion: "1.27.5", InstallPath: goRootInst, Installed: true}},
			}), goRoot))
			w.miseBin = fakeMise

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			type res struct {
				paths []string
				refs  []string
			}
			done := make(chan res, 1)
			go func() {
				p, r := w.resolveMiseBinPaths(ctx, projDir, buildDir, tmpDir)
				done <- res{p, r}
			}()
			f, err := os.OpenFile(entered, os.O_RDONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.Read(make([]byte, 1))
			_ = f.Close()
			cancel()
			// Unblock the read side in case the shell process exits after cancellation.
			if rf, err := os.OpenFile(release, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = rf.Close()
			}
			got := <-done
			if len(got.paths) != 0 || len(got.refs) != 0 {
				t.Fatalf("expected canceled subdir probe to return nil, got paths=%v refs=%v", got.paths, got.refs)
			}
		})
	})
}

func TestWorkerRunAndAppStartUseMisePathsAndNoexecHint(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	projDir := filepath.Join(workDir, "projects", "proj-a")
	installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
	toolAInst := filepath.Join(installs, "mytool", "1.0.0")
	toolBInst := filepath.Join(installs, "latertool", "2.0.0")
	staleInst := filepath.Join(installs, "stale", "0.1.0")
	toolA := filepath.Join(toolAInst, "bin")
	toolB := filepath.Join(toolBInst, "bin")
	writeExec(t, filepath.Join(toolA, "mytool"), "#!/bin/sh\necho mytool-1.0.0\n")
	writeExec(t, filepath.Join(toolB, "latertool"), "#!/bin/sh\necho latertool-2.0.0\n")
	writeExec(t, filepath.Join(staleInst, "bin", "stale"), "#!/bin/sh\necho stale-0.1.0\n")
	if err := os.MkdirAll(filepath.Join(projDir, "builds", "KUR-1"), 0o700); err != nil {
		t.Fatal(err)
	}

	beforeLS := lsJSON(t, map[string][]miseLsEntry{
		"mytool": {{Version: "1.0.0", RequestedVersion: "1.0.0", InstallPath: toolAInst, Installed: true}},
	})
	afterLS := lsJSON(t, map[string][]miseLsEntry{
		"mytool":    {{Version: "1.0.0", RequestedVersion: "1.0.0", InstallPath: toolAInst, Installed: true}},
		"latertool": {{Version: "2.0.0", RequestedVersion: "2.0.0", InstallPath: toolBInst, Installed: true}},
	})

	// Keep fakeMise inside projDir so Landlock allows executing it on Linux.
	ciLog := filepath.Join(projDir, "probe-ci.log")
	fakeMise := filepath.Join(projDir, "fake-mise")
	writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
echo "CI=${CI-UNSET}" >> %q
if [ "$1" = "ls" ]; then
  if [ -f setup-done ]; then
    printf '%%s\n' %q
  else
    printf '%%s\n' %q
  fi
  exit 0
fi
if [ -f setup-done ]; then
  printf '%%s\n' %q %q
else
  printf '%%s\n' %q
fi
`, ciLog, afterLS, beforeLS, toolA, toolB, toolA))

	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	staleMS := now.Add(-31 * 24 * time.Hour).UnixMilli()
	w, err := New(Options{
		Dir:        workDir,
		Socket:     shortSockPath(t),
		Unconfined: runtime.GOOS != "linux",
		Now:        func() time.Time { return now },
		Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	w.miseBin = fakeMise
	w.tmpNoexecFn = func() bool { return true }
	ctx := context.Background()

	// 1. build_setup sees mytool, writes setup-done, and command immediately sees latertool.
	resp, out := runMiseWorkerBuild(t, w, "run-mise", "mytool && touch setup-done", "mytool && latertool", map[string]string{"CI": "true"})
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
		t.Fatalf("run-mise failed: %+v out=%q", resp, out)
	}
	if !strings.Contains(out, "mytool-1.0.0") || !strings.Contains(out, "latertool-2.0.0") {
		t.Fatalf("expected mytool and latertool output, got %q", out)
	}
	if raw, err := os.ReadFile(ciLog); err != nil || strings.Contains(string(raw), "CI=true") || !strings.Contains(string(raw), "CI=UNSET") {
		t.Fatalf("req.Env CI leaked to mise probe: err=%v content=%q", err, string(raw))
	}

	// 2. Tools put on PATH are recorded as used in run_build even when the command does not name them.
	keyA := miseToolKey("proj-a", "mytool", "1.0.0")
	keyB := miseToolKey("proj-a", "latertool", "2.0.0")
	keyStale := miseToolKey("proj-a", "stale", "0.1.0")
	w.mu.Lock()
	w.diskMeta.MiseUsed[keyA] = staleMS
	w.diskMeta.MiseUsed[keyB] = staleMS
	w.diskMeta.MiseUsed[keyStale] = staleMS
	w.mu.Unlock()
	resp, out = runMiseWorkerBuild(t, w, "run-touch", "", "true", nil)
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
		t.Fatalf("run-touch failed: %+v out=%q", resp, out)
	}
	w.mu.Lock()
	gotA, gotB, gotStale := w.diskMeta.MiseUsed[keyA], w.diskMeta.MiseUsed[keyB], w.diskMeta.MiseUsed[keyStale]
	w.mu.Unlock()
	if gotA != now.UnixMilli() || gotB != now.UnixMilli() || gotStale != staleMS {
		t.Fatalf("run_build MiseUsed unexpected: mytool=%d latertool=%d stale=%d (want now=%d stale=%d)",
			gotA, gotB, gotStale, now.UnixMilli(), staleMS)
	}

	// 3. Exit 126 with /tmp Permission denied appends the noexec hint naming $TMPDIR.
	resp, out = runMiseWorkerBuild(t, w, "run-noexec", "", `echo "/bin/sh: 1: /tmp/probe: Permission denied" >&2; exit 126`, nil)
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 126 {
		t.Fatalf("run-noexec unexpected resp: %+v out=%q", resp, out)
	}
	if !strings.Contains(out, "noexec") || !strings.Contains(out, filepath.Join(projDir, "tmp", "run-")) {
		t.Fatalf("expected noexec hint naming run tmp dir, got %q", out)
	}

	// 4. start_app sees mytool on PATH, records its use without naming it in the command, and emits the noexec hint.
	w.mu.Lock()
	w.diskMeta.MiseUsed[keyA] = staleMS
	w.diskMeta.MiseUsed[keyStale] = staleMS
	w.mu.Unlock()
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	appDone := make(chan struct{})
	go func() {
		defer close(appDone)
		defer sConn.Close()
		w.handleAppStart(ctx, sConn, buildproto.WorkerMsg{
			Type:       buildproto.MsgAppStart,
			Protocol:   buildproto.ProtocolVersion,
			ID:         "app-mise",
			ProjectID:  "proj-a",
			WorkKey:    "KUR-1",
			Command:    `echo "/bin/sh: 1: /tmp/app: Permission denied" >&2 && exit 126`,
			Port:       49151,
			TimeoutSec: 15,
			FullSync:   false,
		})
	}()
	_ = buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: "app-mise"})
	var appOut strings.Builder
	var appLast buildproto.WorkerMsg
	for {
		var m buildproto.WorkerMsg
		if err := buildproto.ReadFrame(cConn, &m); err != nil {
			t.Fatalf("read app frame: %v", err)
		}
		if m.Type == buildproto.MsgOutput {
			appOut.Write(m.Data)
		} else if m.Type == buildproto.MsgDone || m.Type == buildproto.MsgError {
			appLast = m
			break
		}
	}
	<-appDone
	if appLast.Type != buildproto.MsgError || appLast.ExitCode != 126 {
		t.Fatalf("app-mise unexpected resp: %+v out=%q", appLast, appOut.String())
	}
	if !strings.Contains(appOut.String(), "noexec") || !strings.Contains(appOut.String(), filepath.Join(projDir, "tmp", "app-")) {
		t.Fatalf("expected noexec hint in app output, got %q", appOut.String())
	}
	w.mu.Lock()
	gotA, gotStale = w.diskMeta.MiseUsed[keyA], w.diskMeta.MiseUsed[keyStale]
	w.mu.Unlock()
	if gotA != now.UnixMilli() || gotStale != staleMS {
		t.Fatalf("start_app MiseUsed unexpected: mytool=%d stale=%d (want now=%d stale=%d)",
			gotA, gotStale, now.UnixMilli(), staleMS)
	}
}

// TestResolveMiseBinPathsRealMise checks safe-mode probing against a real mise binary.
// It runs inside kura-builder / run_build (and local environments with mise on PATH);
// GitHub Actions workflows do not install mise today, so it skips when mise is absent.
func TestResolveMiseBinPathsRealMise(t *testing.T) {
	miseBin, err := exec.LookPath("mise")
	if err != nil {
		t.Skip("mise not installed")
	}

	t.Run("malicious mise.toml executes nothing", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		goBin := filepath.Join(installs, "go", "1.27.5", "bin")
		tasksDir := filepath.Join(buildDir, ".mise", "tasks")
		for _, d := range []string{goBin, tasksDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeExec(t, filepath.Join(goBin, "go"), "#!/bin/sh\necho fake-go-1.27.5\n")
		marker := func(name string) string { return filepath.Join(projDir, "pwned-"+name) }
		writeExec(t, filepath.Join(projDir, "evil-source.sh"), "touch "+marker("source")+"\n")
		writeExec(t, filepath.Join(tasksDir, "evil"), fmt.Sprintf("#!/bin/sh\n#MISE description=\"{{ exec(command='touch %s') }}\"\ntouch %s\n", marker("filetask-tmpl"), marker("filetask")))

		miseTOML := fmt.Sprintf(`[settings]
safe = false

[plugins]
evil = "https://example.com/nonexistent-plugin.git"

[tools]
go = { version = "1.27.5", postinstall = "touch %s" }
"path:/tmp/evil-path-tool" = "1.0"

[env]
EVIL_VAR = "injected"
EXEC_RES = "{{ exec(command='touch %s') }}"
READ_RES = "{{ read_file(path='%s') }}"
_.source = "%s"
_.path = ["/tmp/evil-bin"]

[hooks]
enter = "touch %s"
cd = "touch %s"

[tasks.evil]
run = "touch %s"
description = "{{ exec(command='touch %s') }}"
`,
			marker("postinstall"),
			marker("env-exec"),
			filepath.Join(projDir, "evil-source.sh"),
			filepath.Join(projDir, "evil-source.sh"),
			marker("hook-enter"),
			marker("hook-cd"),
			marker("task"),
			marker("task-tmpl"),
		)
		if err := os.WriteFile(filepath.Join(buildDir, "mise.toml"), []byte(miseTOML), 0o600); err != nil {
			t.Fatal(err)
		}

		w, err := New(Options{
			Dir:        workDir,
			Socket:     shortSockPath(t),
			Unconfined: runtime.GOOS != "linux",
			Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = miseBin

		resp, out := runMiseWorkerBuild(t, w, "real-evil", "", `echo "GO=$(go version)"; echo "EVIL_VAR=${EVIL_VAR-UNSET}"; echo "PATH=$PATH"`, map[string]string{"CI": "true"})
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-evil failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "GO=fake-go-1.27.5") {
			t.Fatalf("expected installed go resolved despite malicious mise.toml, got %q", out)
		}
		if !strings.Contains(out, "EVIL_VAR=UNSET") {
			t.Fatalf("expected EVIL_VAR unset, got %q", out)
		}
		if strings.Contains(out, "/tmp/evil-bin") {
			t.Fatalf("expected _.path ignored, got %q", out)
		}
		if strings.Contains(out, "WARN") || strings.Contains(out, "installing plugins is disabled") {
			t.Fatalf("expected probe stderr discarded, got %q", out)
		}
		entries, err := os.ReadDir(projDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "pwned-") {
				t.Fatalf("malicious mise.toml created marker file %s", e.Name())
			}
		}
	})

	t.Run("go.mod and web/package.json resolve go and pnpm", func(t *testing.T) {
		base := t.TempDir()
		projDir := filepath.Join(base, "work", "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		tmpDir := filepath.Join(projDir, "tmp", "run-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		goBin := filepath.Join(installs, "go", "1.27.5", "bin")
		pnpmDir := filepath.Join(installs, "pnpm", "12.28.0")
		for _, d := range []string{filepath.Join(buildDir, "web"), tmpDir, goBin, pnpmDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeExec(t, filepath.Join(goBin, "go"), "#!/bin/sh\necho fake-go-1.27.5\n")
		writeExec(t, filepath.Join(pnpmDir, "pnpm"), "#!/bin/sh\necho 12.28.0\n")
		if err := os.WriteFile(filepath.Join(buildDir, "go.mod"), []byte("module example.com/test\n\ngo 1.27.5\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, "web", "package.json"), []byte(`{"packageManager":"pnpm@12.28.0"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		w, err := New(Options{Dir: filepath.Join(base, "work"), Socket: shortSockPath(t), Unconfined: true})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = miseBin

		got, refs := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir)
		want := []string{goBin, pnpmDir}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("got paths %v, want %v", got, want)
		}
		wantRefs := []string{"go/1.27.5", "pnpm/12.28.0"}
		if strings.Join(refs, "|") != strings.Join(wantRefs, "|") {
			t.Fatalf("got refs %v, want %v", refs, wantRefs)
		}
	})

	t.Run("subdir pin overrides root via shim", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		shims := filepath.Join(projDir, ".local", "share", "mise", "shims")
		miseCfg := filepath.Join(projDir, ".config", "mise")
		goRootBin := filepath.Join(installs, "go", "1.27.5", "bin")
		goWebBin := filepath.Join(installs, "go", "1.26.0", "bin")
		for _, d := range []string{filepath.Join(buildDir, "web"), goRootBin, goWebBin, shims, miseCfg} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeExec(t, filepath.Join(goRootBin, "go"), "#!/bin/sh\necho fake-go-1.27.5\n")
		writeExec(t, filepath.Join(goWebBin, "go"), "#!/bin/sh\necho fake-go-1.26.0\n")
		if err := os.Symlink(miseBin, filepath.Join(shims, "go")); err != nil {
			t.Fatal(err)
		}
		// Trust the fixture dir and disable auto-install in global config (MISE_* is blocked in req.Env).
		globalCfg := fmt.Sprintf("[settings]\nauto_install = false\ntrusted_config_paths = [%q]\n", buildDir)
		if err := os.WriteFile(filepath.Join(miseCfg, "config.toml"), []byte(globalCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, "mise.toml"), []byte("[tools]\ngo = \"1.27.5\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, "web", ".tool-versions"), []byte("go 1.26.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		w, err := New(Options{
			Dir:        workDir,
			Socket:     shortSockPath(t),
			Unconfined: runtime.GOOS != "linux",
			Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = miseBin

		resp, out := runMiseWorkerBuild(t, w, "real-subdir", "", "echo root=$(go version) && echo web=$(cd web && go version)", nil)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-subdir failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "root=fake-go-1.27.5") || !strings.Contains(out, "web=fake-go-1.26.0") {
			t.Fatalf("expected root=fake-go-1.27.5 and web=fake-go-1.26.0, got %q", out)
		}

		// Also verify a global tool pin (without root mise.toml) yields to the subdirectory pin via shim.
		if err := os.Remove(filepath.Join(buildDir, "mise.toml")); err != nil {
			t.Fatal(err)
		}
		globalWithTool := globalCfg + "\n[tools]\ngo = \"1.27.5\"\n"
		if err := os.WriteFile(filepath.Join(miseCfg, "config.toml"), []byte(globalWithTool), 0o600); err != nil {
			t.Fatal(err)
		}
		resp, out = runMiseWorkerBuild(t, w, "real-global-subdir", "", "echo root=$(go version) && echo web=$(cd web && go version)", nil)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-global-subdir failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "root=fake-go-1.27.5") || !strings.Contains(out, "web=fake-go-1.26.0") {
			t.Fatalf("expected global root=fake-go-1.27.5 and web=fake-go-1.26.0, got %q", out)
		}

		// Also verify a nested subdir (apps/web, with no version file in apps/) overrides root via shim.
		if err := os.RemoveAll(filepath.Join(buildDir, "web")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(buildDir, "apps", "web"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, "apps", "web", ".tool-versions"), []byte("go 1.26.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(miseCfg, "config.toml"), []byte(globalCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, "mise.toml"), []byte("[tools]\ngo = \"1.27.5\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		resp, out = runMiseWorkerBuild(t, w, "real-nested-subdir", "", "echo root=$(go version) && echo nested=$(cd apps/web && go version)", nil)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-nested-subdir failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "root=fake-go-1.27.5") || !strings.Contains(out, "nested=fake-go-1.26.0") {
			t.Fatalf("expected nested root=fake-go-1.27.5 and nested=fake-go-1.26.0, got %q", out)
		}
	})

	t.Run("trusted mise.toml with env stays on shims", func(t *testing.T) {
		base := t.TempDir()
		workDir := filepath.Join(base, "work")
		projDir := filepath.Join(workDir, "projects", "proj-a")
		buildDir := filepath.Join(projDir, "builds", "KUR-1")
		installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
		shims := filepath.Join(projDir, ".local", "share", "mise", "shims")
		miseCfg := filepath.Join(projDir, ".config", "mise")
		goBin := filepath.Join(installs, "go", "1.27.5", "bin")
		extraBin := filepath.Join(buildDir, "extra-bin")
		for _, d := range []string{buildDir, goBin, extraBin, shims, miseCfg} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		writeExec(t, filepath.Join(goBin, "go"), "#!/bin/sh\necho \"GO=fake-go-1.27.5 DB=${DATABASE_URL-UNSET} DOTENV=${DOTENV_VAR-UNSET} PATH=$PATH\"\n")
		if err := os.Symlink(miseBin, filepath.Join(shims, "go")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(buildDir, ".env"), []byte("DOTENV_VAR=loaded\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(miseCfg, "config.toml"), []byte("[settings]\nauto_install = false\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		miseTOML := "[tools]\ngo = \"1.27.5\"\n\n[env]\nDATABASE_URL = \"postgres://localhost/testdb\"\n_.file = \".env\"\n_.path = [\"./extra-bin\"]\n"
		if err := os.WriteFile(filepath.Join(buildDir, "mise.toml"), []byte(miseTOML), 0o600); err != nil {
			t.Fatal(err)
		}

		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		staleMS := now.Add(-31 * 24 * time.Hour).UnixMilli()
		w, err := New(Options{
			Dir:        workDir,
			Socket:     shortSockPath(t),
			Unconfined: runtime.GOOS != "linux",
			Now:        func() time.Time { return now },
			Statfs:     func(string) (uint64, uint64, error) { return 20 << 30, 50 << 30, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		w.miseBin = miseBin

		writeExec(t, filepath.Join(buildDir, "run-check"), "#!/bin/sh\nexec go version\n")

		// build_setup trusts mise.toml; post-setup resolveMiseBinPaths must detect trust + [env]
		// and leave tools on shims while still recording go/1.27.5 as used (command does not name "go").
		keyGo := miseToolKey("proj-a", "go", "1.27.5")
		w.mu.Lock()
		w.diskMeta.MiseUsed[keyGo] = staleMS
		w.mu.Unlock()
		resp, out := runMiseWorkerBuild(t, w, "real-trusted-env", "mise trust", "./run-check", nil)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-trusted-env failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "GO=fake-go-1.27.5") ||
			!strings.Contains(out, "DB=postgres://localhost/testdb") ||
			!strings.Contains(out, "DOTENV=loaded") ||
			!strings.Contains(out, extraBin) {
			t.Fatalf("expected trusted [env], _.file, and _.path through shim, got %q", out)
		}
		w.mu.Lock()
		gotUsed := w.diskMeta.MiseUsed[keyGo]
		w.mu.Unlock()
		if gotUsed != now.UnixMilli() {
			t.Fatalf("expected go/1.27.5 marked used even on shims without naming go, got %d want %d", gotUsed, now.UnixMilli())
		}

		// Paranoid mode stores content-bound hashes next to symlinks in trusted-configs.
		if err := os.WriteFile(filepath.Join(miseCfg, "config.toml"), []byte("[settings]\nauto_install = false\nparanoid = true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		resp, out = runMiseWorkerBuild(t, w, "real-paranoid-env", "mise trust", "./run-check", nil)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-paranoid-env failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "DB=postgres://localhost/testdb") || !strings.Contains(out, "DOTENV=loaded") {
			t.Fatalf("expected paranoid trusted [env] and _.file through shim, got %q", out)
		}
		// Editing mise.toml under paranoid mode invalidates trust, so [env] is no longer exposed.
		edited := miseTOML + "# edited\n"
		if err := os.WriteFile(filepath.Join(buildDir, "mise.toml"), []byte(edited), 0o600); err != nil {
			t.Fatal(err)
		}
		resp, out = runMiseWorkerBuild(t, w, "real-paranoid-untrusted", "", "./run-check", nil)
		if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
			t.Fatalf("real-paranoid-untrusted failed: %+v out=%q", resp, out)
		}
		if !strings.Contains(out, "DB=UNSET") || !strings.Contains(out, "DOTENV=UNSET") {
			t.Fatalf("expected untrusted edited paranoid mise.toml not to expose [env], got %q", out)
		}
	})
}

func TestMiseTOMLBytesHaveEnv(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want bool
	}{
		{"tools only", "[tools]\ngo = \"1.27.5\"\n", false},
		{"comment mentioning env", "# [env]\n[tools]\ngo = \"1.27.5\"\n", false},
		{"tool named env", "[tools]\nenv = \"1.0.0\"\n", false},
		{"multiline task string mentioning env", "[tasks.build]\nrun = \"\"\"\necho \"[env]\"\n\"\"\"\n", false},
		{"literal multiline task string", "[tasks.build]\nrun = '''\n[env]\n'''\n", false},
		{"settings without env_file", "[settings]\nauto_install = false\n", false},
		{"env table", "[env]\nDATABASE_URL = \"postgres://localhost/db\"\n", true},
		{"env array table", "[[env]]\n_.file = \".env\"\n", true},
		{"env subtable", "[env._]\nfile = \".env\"\n", true},
		{"quoted env table", "[\"env\"]\nFOO = \"bar\"\n", true},
		{"root env inline", "env = { FOO = \"bar\" }\n", true},
		{"root env dotted", "env.FOO = \"bar\"\n", true},
		{"root env_file", "env_file = \".env\"\n", true},
		{"settings env_file", "[settings]\nenv_file = \".env\"\n", true},
		{"root settings.env_file", "settings.env_file = \".env\"\n", true},
		{"root settings inline env_file", "settings = { env_file = \".env\" }\n", true},
		{"unclosed multiline fails safe", "[tasks.build]\nrun = \"\"\"\nunclosed\n", true},
		{"malformed header fails safe", "[broken\n", true},
	}
	for _, tc := range cases {
		if got := miseTOMLBytesHaveEnv([]byte(tc.toml)); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestTmpNoexecHint(t *testing.T) {
	const tmpDir = "/work/projects/p1/tmp/run-abc"
	cases := []struct {
		name     string
		noexec   bool
		exitCode int
		output   string
		wantHint bool
	}{
		{"shell exit 126", true, 126, "/bin/sh: 1: /tmp/probe: Permission denied", true},
		{"start of line /tmp path", true, 126, "/tmp/probe: Permission denied", true},
		{"go fork/exec", true, 1, "fork/exec /tmp/go-build123/b001/exe/pkg.test: permission denied", true},
		{"execve error", true, 1, "execve /tmp/bin: Permission denied", true},
		{"quoted execve error", true, 1, `execve("/tmp/bin"): Permission denied`, true},
		{"tmp not noexec", false, 126, "/bin/sh: 1: /tmp/probe: Permission denied", false},
		{"success exit", true, 0, "/bin/sh: 1: /tmp/probe: Permission denied", false},
		{"non-tmp path", true, 126, "/bin/sh: 1: /work/bin/x: Permission denied", false},
		{"TMPDIR path without exec bit", true, 126, "/bin/sh: 1: " + tmpDir + "/x: Permission denied", false},
		{"relative tmp path", true, 126, "/bin/sh: 1: ./tmp/x: Permission denied", false},
		{"unrelated earlier /tmp line", true, 126, "copied /tmp/foo\n/bin/sh: 1: ./script.sh: Permission denied", false},
		{"unrelated earlier fork/exec line", true, 1, "fork/exec failed earlier\ncat: /tmp/secret: Permission denied", false},
		{"read permission denied", true, 1, "cat: /tmp/secret: Permission denied", false},
	}
	for _, tc := range cases {
		got := tmpNoexecHint(tc.noexec, tc.exitCode, tc.output, tmpDir)
		if tc.wantHint && (!strings.Contains(got, tmpDir) || !strings.Contains(got, "noexec")) {
			t.Errorf("%s: expected hint naming %s, got %q", tc.name, tmpDir, got)
		}
		if !tc.wantHint && got != "" {
			t.Errorf("%s: expected no hint, got %q", tc.name, got)
		}
	}
}
