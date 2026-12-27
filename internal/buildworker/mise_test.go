package buildworker

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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

func TestResolveMiseBinPathsSafeEnvAndValidation(t *testing.T) {
	base := t.TempDir()
	projDir := filepath.Join(base, "work", "projects", "proj-a")
	buildDir := filepath.Join(projDir, "builds", "KUR-1")
	tmpDir := filepath.Join(projDir, "tmp", "run-1")
	installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
	goBin := filepath.Join(installs, "go", "1.27.5", "bin")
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

	envLog := filepath.Join(base, "env.log")
	fakeMise := filepath.Join(base, "fake-mise")
	writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
if [ "$1" != "bin-paths" ]; then
  echo "unexpected args: $@" >&2
  exit 2
fi
{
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
} > %q
echo "UNTRUSTED_REPO_WARNING" >&2
printf '%%s\n' %q %q %q "relative/bin" "/bad:colon/bin"
`, envLog, goBin, outsideBin, escapeLink))

	w, err := New(Options{Dir: filepath.Join(base, "work"), Socket: shortSockPath(t), Unconfined: true})
	if err != nil {
		t.Fatal(err)
	}
	w.miseBin = fakeMise
	t.Setenv("CI", "true")

	got := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir)
	if len(got) != 1 || got[0] != goBin {
		t.Fatalf("expected only [%s], got %v", goBin, got)
	}
	rawEnv, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatal(err)
	}
	envText := string(rawEnv)
	for _, want := range []string{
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
	base := t.TempDir()
	projDir := filepath.Join(base, "work", "projects", "proj-a")
	buildDir := filepath.Join(projDir, "builds", "KUR-1")
	tmpDir := filepath.Join(projDir, "tmp", "run-1")
	installs := filepath.Join(projDir, ".local", "share", "mise", "installs")

	goRoot := filepath.Join(installs, "go", "1.27.5", "bin")
	goOld := filepath.Join(installs, "go", "1.26.0", "bin")
	pnpmDir := filepath.Join(installs, "pnpm", "12.28.0")
	node24 := filepath.Join(installs, "node", "24.0.0", "bin")
	node26 := filepath.Join(installs, "node", "26.15.0", "bin")
	ruby34 := filepath.Join(installs, "ruby", "3.4.0", "bin")
	zigDir := filepath.Join(installs, "zig", "0.14.0")
	for _, d := range []string{
		buildDir, tmpDir, goRoot, goOld, pnpmDir, node24, node26, ruby34, zigDir,
		filepath.Join(buildDir, "web"),
		filepath.Join(buildDir, "app1"),
		filepath.Join(buildDir, "app2"),
		filepath.Join(buildDir, "app3"),
		filepath.Join(buildDir, "app4"),
		filepath.Join(buildDir, ".hidden"),
		filepath.Join(buildDir, "node_modules"),
		filepath.Join(base, "real-linked"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(buildDir, "web", "package.json"),
		filepath.Join(buildDir, "app1", "package.json"),
		filepath.Join(buildDir, "app2", "package.json"),
		filepath.Join(buildDir, "app3", "package.json"),
		filepath.Join(buildDir, "app4", ".tool-versions"),
		filepath.Join(buildDir, ".hidden", "mise.toml"),
		filepath.Join(buildDir, "node_modules", "package.json"),
		filepath.Join(base, "real-linked", "mise.toml"),
	} {
		if err := os.WriteFile(f, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(base, "real-linked"), filepath.Join(buildDir, "linked")); err != nil {
		t.Fatal(err)
	}

	fakeMise := filepath.Join(base, "fake-mise")
	writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
case "$(pwd)" in
  %q) printf '%%s\n' %q ;;
  %q) printf '%%s\n' %q %q ;;
  %q) printf '%%s\n' %q ;;
  %q) printf '%%s\n' %q ;;
  %q) printf '%%s\n' %q ;;
  %q) printf '%%s\n' %q ;;
  *) printf '%%s\n' %q ;;
esac
`,
		buildDir, goRoot,
		filepath.Join(buildDir, "web"), goOld, pnpmDir,
		filepath.Join(buildDir, "app1"), node24,
		filepath.Join(buildDir, "app2"), node26,
		filepath.Join(buildDir, "app3"), ruby34,
		filepath.Join(buildDir, "app4"), ruby34,
		zigDir, // must never be reached for .hidden, node_modules, or linked
	))

	w, err := New(Options{Dir: filepath.Join(base, "work"), Socket: shortSockPath(t), Unconfined: true})
	if err != nil {
		t.Fatal(err)
	}
	w.miseBin = fakeMise

	got := w.resolveMiseBinPaths(context.Background(), projDir, buildDir, tmpDir)
	want := []string{goRoot, ruby34, pnpmDir}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestWorkerRunAndAppStartUseMisePathsAndNoexecHint(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	projDir := filepath.Join(workDir, "projects", "proj-a")
	installs := filepath.Join(projDir, ".local", "share", "mise", "installs")
	toolA := filepath.Join(installs, "mytool", "1.0.0", "bin")
	toolB := filepath.Join(installs, "latertool", "2.0.0", "bin")
	writeExec(t, filepath.Join(toolA, "mytool"), "#!/bin/sh\necho mytool-1.0.0\n")
	writeExec(t, filepath.Join(toolB, "latertool"), "#!/bin/sh\necho latertool-2.0.0\n")

	// Keep fakeMise inside projDir so Landlock allows executing it on Linux.
	ciLog := filepath.Join(projDir, "probe-ci.log")
	fakeMise := filepath.Join(projDir, "fake-mise")
	writeExec(t, fakeMise, fmt.Sprintf(`#!/bin/sh
echo "CI=${CI-UNSET}" >> %q
if [ -f setup-done ]; then
  printf '%%s\n' %q %q
else
  printf '%%s\n' %q
fi
`, ciLog, toolA, toolB, toolA))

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
	w.tmpNoexecFn = func() bool { return true }
	ctx := context.Background()

	runBuild := func(id, setupCmd, cmd string) (buildproto.WorkerMsg, string) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer sConn.Close()
			w.handleRun(ctx, sConn, buildproto.WorkerMsg{
				Type:       buildproto.MsgRun,
				Protocol:   buildproto.ProtocolVersion,
				ID:         id,
				ProjectID:  "proj-a",
				WorkKey:    "KUR-1",
				SetupCmd:   setupCmd,
				RunSetup:   setupCmd != "",
				Command:    cmd,
				Env:        map[string]string{"CI": "true"},
				TimeoutSec: 30,
				FullSync:   true,
			})
		}()
		_ = buildproto.WriteFrame(cConn, buildproto.WorkerMsg{Type: buildproto.MsgRunStart, ID: id})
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
		<-done
		return last, out.String()
	}

	// 1. build_setup sees mytool, writes setup-done, and command immediately sees latertool.
	resp, out := runBuild("run-mise", "mytool && touch setup-done", "mytool && latertool")
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 0 {
		t.Fatalf("run-mise failed: %+v out=%q", resp, out)
	}
	if !strings.Contains(out, "mytool-1.0.0") || !strings.Contains(out, "latertool-2.0.0") {
		t.Fatalf("expected mytool and latertool output, got %q", out)
	}
	if raw, err := os.ReadFile(ciLog); err != nil || strings.Contains(string(raw), "CI=true") || !strings.Contains(string(raw), "CI=UNSET") {
		t.Fatalf("req.Env CI leaked to mise probe: err=%v content=%q", err, string(raw))
	}

	// 2. Exit 126 with /tmp Permission denied appends the noexec hint naming $TMPDIR.
	resp, out = runBuild("run-noexec", "", `echo "/bin/sh: 1: /tmp/probe: Permission denied" >&2; exit 126`)
	if resp.Type != buildproto.MsgDone || resp.ExitCode != 126 {
		t.Fatalf("run-noexec unexpected resp: %+v out=%q", resp, out)
	}
	if !strings.Contains(out, "noexec") || !strings.Contains(out, filepath.Join(projDir, "tmp", "run-")) {
		t.Fatalf("expected noexec hint naming run tmp dir, got %q", out)
	}

	// 3. start_app sees mytool on PATH and emits the noexec hint when exiting 126 on /tmp.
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
			Command:    `mytool && echo "/bin/sh: 1: /tmp/app: Permission denied" >&2 && exit 126`,
			Port:       49151,
			TimeoutSec: 15,
			FullSync:   true,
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
	if !strings.Contains(appOut.String(), "mytool-1.0.0") || !strings.Contains(appOut.String(), "noexec") || !strings.Contains(appOut.String(), filepath.Join(projDir, "tmp", "app-")) {
		t.Fatalf("expected mytool and noexec hint in app output, got %q", appOut.String())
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
		{"go fork/exec", true, 1, "fork/exec /tmp/go-build123/b001/exe/pkg.test: permission denied", true},
		{"execve error", true, 1, "execve /tmp/bin: Permission denied", true},
		{"tmp not noexec", false, 126, "/bin/sh: 1: /tmp/probe: Permission denied", false},
		{"success exit", true, 0, "/bin/sh: 1: /tmp/probe: Permission denied", false},
		{"non-tmp path", true, 126, "/bin/sh: 1: /work/bin/x: Permission denied", false},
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
