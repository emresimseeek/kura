package program

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBuildWallArgsPure(t *testing.T) {
	args := BuildWallArgs(WallConfig{
		RunnerDirs:  []string{"/data/runner"},
		TmpDir:      "/data/runner/jobs/j1/tmp",
		CoverVarTmp: true,
		CoverDirs:   []string{"/data/.codex", "/data/.ssh"},
		CoverFiles:  []string{"/data/.netrc"},
		SessionMounts: []WallMount{
			{Src: "/data/runner/state/sessions/proj-1/claude/projects", Dst: "/data/.claude/projects"},
		},
		BindRODirs:  []string{"/data/runner/repos/demo.git"},
		BindRWDirs:  []string{"/data/runner/work/APP-1"},
		BindROFiles: []string{"/data/runner/jobs/j1/mcp.json"},
		BindRWFiles: []string{"/data/runner/jobs/j1/build.sock"},
		Chdir:       "/data/runner/work/APP-1",
		InfoFD:      3,
		Command:     "/usr/local/bin/claude",
		Args:        []string{"-p"},
	})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--unshare-user --unshare-pid --unshare-ipc",
		"--bind / /",
		"--bind /data/runner/jobs/j1/tmp /tmp",
		"--perms 1777 --tmpfs /var/tmp",
		"--tmpfs /data/runner",
		"--tmpfs /data/.codex",
		"--tmpfs /data/.ssh",
		"--ro-bind /dev/null /data/.netrc",
		"--bind /data/runner/state/sessions/proj-1/claude/projects /data/.claude/projects",
		"--ro-bind /data/runner/repos/demo.git /data/runner/repos/demo.git",
		"--bind /data/runner/work/APP-1 /data/runner/work/APP-1",
		"--ro-bind /data/runner/jobs/j1/mcp.json /data/runner/jobs/j1/mcp.json",
		"--bind /data/runner/jobs/j1/build.sock /data/runner/jobs/j1/build.sock",
		"--dev-bind /dev /dev --proc /proc --die-with-parent",
		"--chdir /data/runner/work/APP-1",
		"--info-fd 3",
		"-- /usr/local/bin/claude -p",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("BuildWallArgs missing %q in:\n%s", want, joined)
		}
	}

	// Ordering: runner dir tmpfs must come before re-binding work copy back in.
	runnerIdx := slices.Index(args, "/data/runner")
	workIdx := slices.Index(args, "/data/runner/work/APP-1")
	if runnerIdx < 0 || workIdx < 0 || runnerIdx >= workIdx {
		t.Fatalf("expected --tmpfs /data/runner before --bind workDir, got: %v", args)
	}
}

func TestPrepareWallSkipsMissingAndResolvesSymlinks(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	homeLink := filepath.Join(base, "home-link")
	realSSH := filepath.Join(base, "real-ssh")
	runnerDir := filepath.Join(base, "runner")
	workDir := filepath.Join(runnerDir, "work", "APP-1")
	jobDir := filepath.Join(runnerDir, "jobs", "j1")

	for _, d := range []string{realHome, realSSH, workDir, jobDir, filepath.Join(realHome, ".codex")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHome, homeLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realSSH, filepath.Join(realHome, ".ssh")); err != nil {
		t.Fatal(err)
	}
	// Dangling symlink must be ignored without error.
	if err := os.Symlink(filepath.Join(base, "does-not-exist"), filepath.Join(realHome, ".aws")); err != nil {
		t.Fatal(err)
	}
	netrcReal := filepath.Join(base, "real-netrc")
	if err := os.WriteFile(netrcReal, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(netrcReal, filepath.Join(realHome, ".netrc")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(realHome, ".claude", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}

	cfg, env, err := PrepareWall(WallSpec{
		Program:   ClaudeCode,
		RunnerDir: runnerDir,
		ProjectID: "proj-a",
		WorkDir:   workDir,
		JobDir:    jobDir,
		Env:       []string{"HOME=" + homeLink},
	}, "/bin/true", nil)
	if err != nil {
		t.Fatalf("PrepareWall: %v", err)
	}
	if !slices.Contains(env, "TMPDIR=/tmp") {
		t.Fatalf("expected TMPDIR=/tmp, got %v", env)
	}
	if !slices.Contains(cfg.CoverDirs, evalSymlinksOrSelf(realSSH)) {
		t.Fatalf("expected resolved .ssh target %q in CoverDirs: %v", realSSH, cfg.CoverDirs)
	}
	if !slices.Contains(cfg.CoverDirs, evalSymlinksOrSelf(filepath.Join(realHome, ".codex"))) {
		t.Fatalf("expected .codex in CoverDirs: %v", cfg.CoverDirs)
	}
	if !slices.Contains(cfg.CoverFiles, evalSymlinksOrSelf(netrcReal)) {
		t.Fatalf("expected resolved .netrc target %q in CoverFiles: %v", netrcReal, cfg.CoverFiles)
	}
	// Missing secret paths must not be created inside home.
	for _, absent := range []string{".gnupg", ".kube", ".docker", ".git-credentials"} {
		if _, err := os.Lstat(filepath.Join(realHome, absent)); !os.IsNotExist(err) {
			t.Fatalf("expected %s not created in home", absent)
		}
	}
	// Claude session dir for proj-a must be mounted over ~/.claude/projects.
	foundSess := false
	wantDst := evalSymlinksOrSelf(filepath.Join(realHome, ".claude", "projects"))
	wantPrefix := evalSymlinksOrSelf(filepath.Join(runnerDir, "state", "sessions", "proj-a", "claude"))
	for _, m := range cfg.SessionMounts {
		if m.Dst == wantDst && strings.HasPrefix(m.Src, wantPrefix) {
			foundSess = true
		}
	}
	if !foundSess {
		t.Fatalf("expected session mount %q -> %q, got %+v", wantPrefix, wantDst, cfg.SessionMounts)
	}
}

func TestClaudeDenyRulesHideRunnerAndSecretsAllowWorkDir(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	runnerDir := filepath.Join(base, "runner")
	workDir := filepath.Join(runnerDir, "work", "APP-1")
	otherWork := filepath.Join(runnerDir, "work", "OTHER-2")
	jobDir := filepath.Join(runnerDir, "jobs", "j1")
	for _, d := range []string{home, workDir, otherWork, jobDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	spec := Spec{
		Dir:       workDir,
		JobDir:    jobDir,
		RunnerDir: runnerDir,
		MCPURL:    "https://kura.example/mcp",
		Env:       []string{"HOME=" + home},
	}
	_, settingsPath, _, err := writeClaudeFiles(spec, InternetOff, nil)
	if err != nil {
		t.Fatalf("writeClaudeFiles: %v", err)
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
		Sandbox struct {
			Filesystem struct {
				DenyRead  []string `json:"denyRead"`
				AllowRead []string `json:"allowRead"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(parsed.Sandbox.Filesystem.DenyRead, runnerDir) {
		t.Fatalf("denyRead missing runnerDir %q: %v", runnerDir, parsed.Sandbox.Filesystem.DenyRead)
	}
	if !slices.Contains(parsed.Sandbox.Filesystem.AllowRead, workDir) {
		t.Fatalf("allowRead missing workDir %q: %v", workDir, parsed.Sandbox.Filesystem.AllowRead)
	}
	if !slices.Contains(parsed.Sandbox.Filesystem.DenyRead, filepath.Join(home, ".ssh")) {
		t.Fatalf("denyRead missing .ssh: %v", parsed.Sandbox.Filesystem.DenyRead)
	}
	if !slices.Contains(parsed.Sandbox.Filesystem.DenyRead, filepath.Join(home, ".codex")) {
		t.Fatalf("denyRead missing .codex: %v", parsed.Sandbox.Filesystem.DenyRead)
	}
	for _, want := range []string{
		"Read(/" + filepath.Join(runnerDir, "runner.json") + ")",
		"Read(/" + filepath.Join(runnerDir, "state") + "/**)",
		"Read(/" + otherWork + "/**)",
		"Read(/" + filepath.Join(home, ".ssh") + "/**)",
		"Read(/" + filepath.Join(home, ".netrc") + ")",
	} {
		if !slices.Contains(parsed.Permissions.Deny, want) {
			t.Fatalf("permissions.deny missing %q: %v", want, parsed.Permissions.Deny)
		}
	}
	// permissions.deny must never match workDir itself because deny beats allow in Claude Code.
	workDeny := "Read(/" + runnerDir + "/**)"
	if slices.Contains(parsed.Permissions.Deny, workDeny) || slices.Contains(parsed.Permissions.Deny, "Read(/"+workDir+"/**)") {
		t.Fatalf("permissions.deny must not block workDir: %v", parsed.Permissions.Deny)
	}
}

func TestLinuxWallIsolationGraceAndSetsid(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only bwrap wall integration test")
	}
	probe := CheckSandbox(context.Background())
	if !probe.OK {
		t.Skipf("bwrap unavailable in this container: %s", probe.Detail)
	}

	base := t.TempDir()
	home := filepath.Join(base, "home")
	runnerDir := filepath.Join(base, "runner")
	workDir := filepath.Join(runnerDir, "work", "APP-1")
	otherWork := filepath.Join(runnerDir, "work", "OTHER-2")
	jobDir := filepath.Join(runnerDir, "jobs", "j1")
	hostTmpFile := filepath.Join(os.TempDir(), "kura-wall-host-tmp-"+strconv.Itoa(os.Getpid()))
	_ = os.WriteFile(hostTmpFile, []byte("host-tmp-secret"), 0o600)
	defer os.Remove(hostTmpFile)

	for _, d := range []string{
		workDir, otherWork, jobDir,
		filepath.Join(runnerDir, "state", "sessions", "proj-a", "claude", "projects"),
		filepath.Join(runnerDir, "state", "sessions", "proj-b", "claude", "projects"),
		filepath.Join(home, ".claude", "projects"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".ssh"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite := func(p, data string, perm os.FileMode) {
		t.Helper()
		if err := os.WriteFile(p, []byte(data), perm); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(runnerDir, "runner.json"), "runner-token-secret", 0o600)
	mustWrite(filepath.Join(otherWork, "other.txt"), "other-work-secret", 0o600)
	mustWrite(filepath.Join(home, ".codex", "auth.json"), "codex-auth-secret", 0o600)
	mustWrite(filepath.Join(home, ".ssh", "id_ed25519"), "ssh-key-secret", 0o600)
	mustWrite(filepath.Join(runnerDir, "state", "sessions", "proj-b", "claude", "projects", "b.jsonl"), "proj-b-session", 0o600)
	mustWrite(filepath.Join(runnerDir, "state", "sessions", "proj-a", "claude", "projects", "a.jsonl"), "proj-a-session", 0o600)
	mustWrite(filepath.Join(workDir, "in.txt"), "ok", 0o600)

	script := filepath.Join(workDir, "probe.sh")
	body := `#!/bin/sh
set -eu
term_mark="$1"
setsid_pid_file="$2"
host_tmp="$3"
runner_dir="$4"
other_work="$5"
codex_auth="$6"
ssh_key="$7"
proj_b_sess="$8"
proj_a_sess="$9"

trap 'echo received-sigterm > "$term_mark"; exit 0' TERM

test ! -e "$runner_dir/runner.json"
test ! -e "$other_work/other.txt"
test ! -e "$codex_auth"
test ! -e "$ssh_key"
test ! -e "$proj_b_sess"
test ! -e "$host_tmp"
test -f "$proj_a_sess"
echo wrote-inside > out.txt

sleep 127 </dev/null >/dev/null 2>&1 &
setsid sh -c 'exec sleep 127' </dev/null >/dev/null 2>&1 &
echo $! > "$setsid_pid_file"
echo ready
while :; do
  sleep 1 &
  wait $! || true
done
`
	mustWrite(script, body, 0o700)

	termMark := filepath.Join(workDir, "term.mark")
	setsidFile := filepath.Join(workDir, "setsid.pid")
	args := []string{
		termMark,
		setsidFile,
		hostTmpFile,
		runnerDir,
		otherWork,
		filepath.Join(home, ".codex", "auth.json"),
		filepath.Join(home, ".ssh", "id_ed25519"),
		filepath.Join(runnerDir, "state", "sessions", "proj-b", "claude", "projects", "b.jsonl"),
		filepath.Join(home, ".claude", "projects", "a.jsonl"),
	}
	env := baseEnv([]string{"HOME=" + home})
	p, err := startProcessWithWall(context.Background(), script, args, workDir, env, &WallSpec{
		Program:   ClaudeCode,
		RunnerDir: runnerDir,
		ProjectID: "proj-a",
		WorkDir:   workDir,
		JobDir:    jobDir,
		Binary:    script,
	})
	if err != nil {
		t.Fatalf("startProcessWithWall: %v", err)
	}
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected ready, got %q err=%v stderr=%s", line, err, p.Stderr.String())
	}
	if b, err := os.ReadFile(filepath.Join(workDir, "out.txt")); err != nil || strings.TrimSpace(string(b)) != "wrote-inside" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected write inside work copy, got %q err=%v", string(b), err)
	}

	p.Stop(3 * time.Second)
	_ = p.Wait()

	if b, err := os.ReadFile(termMark); err != nil || strings.TrimSpace(string(b)) != "received-sigterm" {
		t.Fatalf("expected SIGTERM grace marker, got %q err=%v stderr=%s", string(b), err, p.Stderr.String())
	}
	// Verify no sleep 127 child survived inside the torn-down PID namespace.
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		cmd, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && strings.Contains(string(cmd), "sleep\x00127") {
			t.Fatalf("setsid child survived Stop: pid=%s cmdline=%q", e.Name(), string(cmd))
		}
	}
}

func TestDarwinStopKillsSetsidChildInTree(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only descendant kill test")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "setsid.pid")
	script := filepath.Join(dir, "run.sh")
	body := `#!/bin/sh
/usr/bin/perl -MPOSIX -e 'my $pid = fork(); if ($pid == 0) { POSIX::setsid(); close(STDIN); close(STDOUT); close(STDERR); exec("sleep", "120"); } open(my $fh, ">", $ARGV[0]); print $fh "$pid\n"; close($fh); $|=1; print "ready\n"; sleep 120;' "$1"
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := StartProcess(context.Background(), script, []string{pidFile}, dir, baseEnv(nil))
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	line, err := bufio.NewReader(p.Stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("expected ready, got %q err=%v stderr=%s", line, err, p.Stderr.String())
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("read setsid pid: %v", err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		p.Stop(0)
		_ = p.Wait()
		t.Fatalf("parse setsid pid %q: %v", string(raw), err)
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })

	// Watch child exit via kqueue before Stop so zombie reaping latency cannot flake kill(0).
	childExited := make(chan struct{})
	go func() {
		waitLeaderExit(child)
		close(childExited)
	}()

	p.Stop(200 * time.Millisecond)
	_ = p.Wait()
	select {
	case <-childExited:
	case <-t.Context().Done():
		t.Fatalf("expected setsid child %d to exit on Stop", child)
	}
}
