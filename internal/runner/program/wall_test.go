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
		HomeDst:     "/data",
		HomeSrc:     "/data/runner/state/sessions/proj-1/home",
		CoverDirs:   []string{"/opt/other-secret"},
		CoverFiles:  []string{"/opt/netrc"},
		BindRODirs:  []string{"/data/.local/bin", "/data/runner/repos/demo.git"},
		BindROFiles: []string{"/data/runner/jobs/j1/mcp.json"},
		BindOwnDirs: []string{"/data/.claude"},
		SessionMounts: []WallMount{
			{Src: "/data/runner/state/sessions/proj-1/claude/projects", Dst: "/data/.claude/projects"},
		},
		OwnROMounts: []WallMount{
			{Src: "/data/.claude/settings.json", Dst: "/data/.claude/settings.json", ReadOnly: true},
		},
		BindRWDirs:  []string{"/data/runner/work/APP-1"},
		BindRWFiles: []string{"/data/runner/jobs/j1/build.sock"},
		Chdir:       "/data/runner/work/APP-1",
		InfoFD:      3,
		Command:     "/data/.local/bin/claude",
		Args:        []string{"-p"},
	})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--unshare-user --unshare-pid --unshare-ipc",
		"--ro-bind / /",
		"--bind /data/runner/jobs/j1/tmp /tmp",
		"--perms 1777 --tmpfs /var/tmp",
		"--bind /data/runner/state/sessions/proj-1/home /data",
		"--tmpfs /data/runner",
		"--tmpfs /opt/other-secret",
		"--ro-bind /dev/null /opt/netrc",
		"--ro-bind /data/.local/bin /data/.local/bin",
		"--ro-bind /data/runner/repos/demo.git /data/runner/repos/demo.git",
		"--ro-bind /data/runner/jobs/j1/mcp.json /data/runner/jobs/j1/mcp.json",
		"--bind /data/.claude /data/.claude",
		"--bind /data/runner/state/sessions/proj-1/claude/projects /data/.claude/projects",
		"--ro-bind /data/.claude/settings.json /data/.claude/settings.json",
		"--bind /data/runner/work/APP-1 /data/runner/work/APP-1",
		"--bind /data/runner/jobs/j1/build.sock /data/runner/jobs/j1/build.sock",
		"--dev-bind /dev /dev --proc /proc --die-with-parent",
		"--chdir /data/runner/work/APP-1",
		"--info-fd 3",
		"-- /data/.local/bin/claude -p",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("BuildWallArgs missing %q in:\n%s", want, joined)
		}
	}

	idxSeq := func(subs ...string) {
		t.Helper()
		prev := -1
		for _, s := range subs {
			i := strings.Index(joined, s)
			if i < 0 {
				t.Fatalf("missing %q in %s", s, joined)
			}
			if i <= prev {
				t.Fatalf("order wrong: %q (at %d) must follow previous (at %d) in:\n%s", s, i, prev, joined)
			}
			prev = i
		}
	}
	idxSeq(
		"--ro-bind / /",
		"--bind /data/runner/state/sessions/proj-1/home /data",
		"--tmpfs /data/runner",
		"--ro-bind /data/.local/bin /data/.local/bin",
		"--bind /data/.claude /data/.claude",
		"--bind /data/runner/state/sessions/proj-1/claude/projects /data/.claude/projects",
		"--ro-bind /data/.claude/settings.json /data/.claude/settings.json",
		"--bind /data/runner/work/APP-1 /data/runner/work/APP-1",
	)
}

func TestPrepareWallMountOrders(t *testing.T) {
	t.Run("runner dir inside HOME", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "data")
		runnerDir := filepath.Join(home, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		binDir := filepath.Join(home, ".local", "bin")
		claudeDir := filepath.Join(home, ".claude")
		for _, d := range []string{workDir, jobDir, binDir, claudeDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		binPath := filepath.Join(binDir, "claude")
		if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := PrepareWall(WallSpec{
			Program:   ClaudeCode,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Binary:    binPath,
			Env:       []string{"HOME=" + home},
		}, binPath, nil)
		if err != nil {
			t.Fatalf("PrepareWall: %v", err)
		}
		args := BuildWallArgs(cfg)
		joined := strings.Join(args, " ")
		realHome := evalSymlinksOrSelf(home)
		realRunner := evalSymlinksOrSelf(runnerDir)
		realWork := evalSymlinksOrSelf(workDir)
		realBinDir := evalSymlinksOrSelf(binDir)
		realClaude := evalSymlinksOrSelf(claudeDir)
		privHome := evalSymlinksOrSelf(filepath.Join(runnerDir, "state", "sessions", "proj-a", "home"))
		seq := []string{
			"--ro-bind / /",
			"--bind " + privHome + " " + realHome,
			"--tmpfs " + realRunner,
			"--ro-bind " + realBinDir + " " + realBinDir,
			"--bind " + realClaude + " " + realClaude,
			"--ro-bind " + filepath.Join(realClaude, "settings.json") + " " + filepath.Join(realClaude, "settings.json"),
			"--bind " + realWork + " " + realWork,
		}
		prev := -1
		for _, s := range seq {
			i := strings.Index(joined, s)
			if i < 0 || i <= prev {
				t.Fatalf("bad mount order for %q (idx=%d prev=%d):\n%s", s, i, prev, joined)
			}
			prev = i
		}
	})

	t.Run("HOME behind symlink", func(t *testing.T) {
		base := t.TempDir()
		realHome := filepath.Join(base, "real-home")
		homeLink := filepath.Join(base, "home-link")
		runnerDir := filepath.Join(base, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		for _, d := range []string{realHome, workDir, jobDir, filepath.Join(realHome, ".claude", "projects"), filepath.Join(realHome, ".codex")} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(realHome, homeLink); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realHome, ".claude.json"), []byte(`{"seeded":true}`), 0o600); err != nil {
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
		if envValue(env, "HOME") != homeLink {
			t.Fatalf("HOME env must keep its original value %q, got %q", homeLink, envValue(env, "HOME"))
		}
		if cfg.HomeDst != evalSymlinksOrSelf(realHome) {
			t.Fatalf("HomeDst = %q, want %q", cfg.HomeDst, evalSymlinksOrSelf(realHome))
		}
		// .codex inside realHome is absent from privateHome; no redundant cover dir needed.
		if slices.Contains(cfg.CoverDirs, evalSymlinksOrSelf(filepath.Join(realHome, ".codex"))) {
			t.Fatalf("expected .codex inside home omitted from CoverDirs: %v", cfg.CoverDirs)
		}
		// ~/.claude.json must be seeded into privateHome.
		seeded, err := os.ReadFile(filepath.Join(cfg.HomeSrc, ".claude.json"))
		if err != nil || string(seeded) != `{"seeded":true}` {
			t.Fatalf("expected seeded .claude.json, got %q err=%v", string(seeded), err)
		}
		// Missing secret paths must not be created in realHome.
		for _, absent := range []string{".gnupg", ".kube", ".docker", ".git-credentials"} {
			if _, err := os.Lstat(filepath.Join(realHome, absent)); !os.IsNotExist(err) {
				t.Fatalf("expected %s not created in home", absent)
			}
		}
		// Missing read-only Claude config stubs must be created empty inside realHome/.claude.
		if b, err := os.ReadFile(filepath.Join(realHome, ".claude", "settings.json")); err != nil || strings.TrimSpace(string(b)) != "{}" {
			t.Fatalf("expected empty {} settings.json stub, got %q err=%v", string(b), err)
		}
		if _, err := os.Stat(filepath.Join(realHome, ".claude", "skills")); err != nil {
			t.Fatalf("expected empty skills dir stub: %v", err)
		}
	})

	t.Run("CLAUDE_CONFIG_DIR outside HOME", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		extCfg := filepath.Join(base, "ext-claude")
		runnerDir := filepath.Join(base, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		for _, d := range []string{home, extCfg, workDir, jobDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		cfg, _, err := PrepareWall(WallSpec{
			Program:   ClaudeCode,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Env:       []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + extCfg},
		}, "/bin/true", nil)
		if err != nil {
			t.Fatalf("PrepareWall: %v", err)
		}
		realExt := evalSymlinksOrSelf(extCfg)
		if !slices.Contains(cfg.BindOwnDirs, realExt) {
			t.Fatalf("expected CLAUDE_CONFIG_DIR %q in BindOwnDirs: %v", realExt, cfg.BindOwnDirs)
		}
		foundRO := false
		for _, m := range cfg.OwnROMounts {
			if m.Dst == filepath.Join(realExt, "settings.json") && m.ReadOnly {
				foundRO = true
			}
		}
		if !foundRO {
			t.Fatalf("expected external settings.json locked ro: %+v", cfg.OwnROMounts)
		}
		// For another program (Codex), external CLAUDE_CONFIG_DIR must be covered.
		codexCfg, _, err := PrepareWall(WallSpec{
			Program:   Codex,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Env:       []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + extCfg},
		}, "/bin/true", nil)
		if err != nil {
			t.Fatalf("PrepareWall codex: %v", err)
		}
		if !slices.Contains(codexCfg.CoverDirs, realExt) {
			t.Fatalf("expected external CLAUDE_CONFIG_DIR covered for codex: %v", codexCfg.CoverDirs)
		}
	})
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
		if os.Getenv("CI") != "" {
			t.Fatalf("bwrap unavailable in CI: %s", probe.Detail)
		}
		t.Skipf("bwrap unavailable in this container: %s", probe.Detail)
	}

	base := t.TempDir()
	home := filepath.Join(base, "home")
	runnerDir := filepath.Join(home, "runner")
	workDir := filepath.Join(runnerDir, "work", "APP-1")
	otherWork := filepath.Join(runnerDir, "work", "OTHER-2")
	jobDir := filepath.Join(runnerDir, "jobs", "j1")
	localBin := filepath.Join(home, ".local", "bin")
	projBHome := filepath.Join(runnerDir, "state", "sessions", "proj-b", "home")
	hostTmpFile := filepath.Join(os.TempDir(), "kura-wall-host-tmp-"+strconv.Itoa(os.Getpid()))
	_ = os.WriteFile(hostTmpFile, []byte("host-tmp-secret"), 0o600)
	defer os.Remove(hostTmpFile)

	for _, d := range []string{
		workDir, otherWork, jobDir, localBin, projBHome,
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
	mustWrite(filepath.Join(home, ".profile"), "orig-profile", 0o600)
	mustWrite(filepath.Join(home, ".claude", "settings.json"), `{"orig":true}`, 0o600)
	mustWrite(filepath.Join(home, ".claude", ".credentials.json"), "old-cred", 0o600)
	mustWrite(filepath.Join(home, ".claude.json"), `{"origCJ":true}`, 0o600)
	mustWrite(filepath.Join(localBin, "x"), "orig-bin-x", 0o700)
	mustWrite(filepath.Join(projBHome, "secret.txt"), "proj-b-home", 0o600)
	mustWrite(filepath.Join(runnerDir, "state", "sessions", "proj-b", "claude", "projects", "b.jsonl"), "proj-b-session", 0o600)
	mustWrite(filepath.Join(runnerDir, "state", "sessions", "proj-a", "claude", "projects", "a.jsonl"), "proj-a-session", 0o600)
	mustWrite(filepath.Join(workDir, "in.txt"), "ok", 0o600)

	// Place the executable under ~/.local/bin so attempting to overwrite its own binary fails.
	script := filepath.Join(localBin, "probe.sh")
	body := `#!/bin/sh
set -eu
term_mark="$1"
setsid_pid_file="$2"
host_tmp="$3"
runner_dir="$4"
other_work="$5"
home_dir="$6"
self_bin="$7"

trap 'echo received-sigterm > "$term_mark"; exit 0' TERM

# Read isolation checks.
test ! -e "$runner_dir/runner.json"
test ! -e "$other_work/other.txt"
test ! -e "$home_dir/.codex/auth.json"
test ! -e "$home_dir/.ssh/id_ed25519"
test ! -e "$runner_dir/state/sessions/proj-b/claude/projects/b.jsonl"
test ! -e "$runner_dir/state/sessions/proj-b/home/secret.txt"
test ! -e "$host_tmp"
test -f "$home_dir/.claude/projects/a.jsonl"

# Write denial checks (must fail silently against read-only mounts).
! (echo evil > "$self_bin") 2>/dev/null
! (echo evil > "$home_dir/.local/bin/x") 2>/dev/null
! (echo evil > "$home_dir/.claude/settings.json") 2>/dev/null
! (echo evil > "$home_dir/.claude/skills/evil") 2>/dev/null
! (echo evil > /etc/evil) 2>/dev/null
! (echo evil > "$other_work/other.txt") 2>/dev/null
! (echo evil > "$runner_dir/state/sessions/proj-b/home/secret.txt") 2>/dev/null

# Writes inside private home (.profile, .claude.json, .cache/x) must not reach real home.
echo priv-profile > "$home_dir/.profile"
echo '{"proj":true}' > "$home_dir/.claude.json"
mkdir -p "$home_dir/.cache"
echo cache-a > "$home_dir/.cache/x"
echo tmp-a > /tmp/job-tmp.txt
echo wrote-inside > out.txt

# Sign-in refresh by atomic rename must persist on the shared program folder.
echo new-cred > "$home_dir/.claude/.credentials.json.tmp"
mv "$home_dir/.claude/.credentials.json.tmp" "$home_dir/.claude/.credentials.json"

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
	args := []string{termMark, setsidFile, hostTmpFile, runnerDir, otherWork, home, script}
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
	p.Stop(3 * time.Second)
	_ = p.Wait()

	// Verify real host files stayed unchanged, except credentials refresh persisted.
	checkFile := func(p, want string) {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil || strings.TrimSpace(string(b)) != want {
			t.Fatalf("%s = %q (err=%v), want %q", p, string(b), err, want)
		}
	}
	checkFile(filepath.Join(workDir, "out.txt"), "wrote-inside")
	checkFile(termMark, "received-sigterm")
	checkFile(script, strings.TrimSpace(body))
	checkFile(filepath.Join(localBin, "x"), "orig-bin-x")
	checkFile(filepath.Join(home, ".profile"), "orig-profile")
	checkFile(filepath.Join(home, ".claude", "settings.json"), `{"orig":true}`)
	checkFile(filepath.Join(home, ".claude.json"), `{"origCJ":true}`)
	checkFile(filepath.Join(otherWork, "other.txt"), "other-work-secret")
	checkFile(filepath.Join(projBHome, "secret.txt"), "proj-b-home")
	checkFile(filepath.Join(home, ".claude", ".credentials.json"), "new-cred")
	if _, err := os.Lstat(filepath.Join(home, ".claude", "skills", "evil")); !os.IsNotExist(err) {
		t.Fatalf("evil skill must not exist in real home")
	}

	// Next job of proj-a sees ~/.cache/x; proj-b does not.
	checkCache := func(projID, want string) {
		t.Helper()
		cScript := filepath.Join(workDir, "cache-"+projID+".sh")
		mustWrite(cScript, `#!/bin/sh
if [ -f "$1/.cache/x" ]; then cat "$1/.cache/x"; else echo missing; fi
`, 0o700)
		out, stderr, code, err := runWallCommand(context.Background(), WallSpec{
			Program:   ClaudeCode,
			RunnerDir: runnerDir,
			ProjectID: projID,
			WorkDir:   workDir,
			JobDir:    jobDir,
			Binary:    cScript,
		}, cScript, []string{home}, env, 4<<10)
		if err != nil || code != 0 || strings.TrimSpace(out) != want {
			t.Fatalf("cache check %s: out=%q stderr=%q code=%d err=%v want=%q", projID, out, stderr, code, err, want)
		}
	}
	checkCache("proj-a", "cache-a")
	checkCache("proj-b", "missing")

	// A binary stored inside the program's own writable folder must stay read-only.
	ownBinDir := filepath.Join(home, ".claude", "custom-bin")
	if err := os.MkdirAll(ownBinDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ownBin := filepath.Join(ownBinDir, "self.sh")
	ownBody := `#!/bin/sh
if (echo pwn > "$1") 2>/dev/null; then echo writable; else echo readonly; fi
`
	mustWrite(ownBin, ownBody, 0o700)
	out, stderr, code, err := runWallCommand(context.Background(), WallSpec{
		Program:   ClaudeCode,
		RunnerDir: runnerDir,
		ProjectID: "proj-a",
		WorkDir:   workDir,
		JobDir:    jobDir,
		Binary:    ownBin,
	}, ownBin, []string{ownBin}, env, 4<<10)
	if err != nil || code != 0 || strings.TrimSpace(out) != "readonly" {
		t.Fatalf("own-dir binary check: out=%q stderr=%q code=%d err=%v", out, stderr, code, err)
	}
	checkFile(ownBin, strings.TrimSpace(ownBody))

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

func TestPrepareWallSymlinkAttacks(t *testing.T) {
	t.Run("private home claude.json.tmp symlink is ignored", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		runnerDir := filepath.Join(base, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		privHome := filepath.Join(runnerDir, "state", "sessions", "proj-a", "home")
		for _, d := range []string{home, filepath.Join(home, ".claude"), workDir, jobDir, privHome} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		victim := filepath.Join(base, "victim.txt")
		if err := os.WriteFile(victim, []byte("untouched"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"seeded":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(privHome, ".claude.json.tmp")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := PrepareWall(WallSpec{
			Program:   ClaudeCode,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Env:       []string{"HOME=" + home},
		}, "/bin/true", nil); err != nil {
			t.Fatalf("PrepareWall: %v", err)
		}
		gotVictim, err := os.ReadFile(victim)
		if err != nil || string(gotVictim) != "untouched" {
			t.Fatalf("victim modified: %q err=%v", string(gotVictim), err)
		}
		gotSeeded, err := os.ReadFile(filepath.Join(privHome, ".claude.json"))
		if err != nil || string(gotSeeded) != `{"seeded":true}` {
			t.Fatalf("seeded .claude.json = %q err=%v", string(gotSeeded), err)
		}
	})

	t.Run("CLAUDE_CONFIG_DIR .claude.json symlink refused", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		cfgDir := filepath.Join(base, "ext-claude")
		runnerDir := filepath.Join(base, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		for _, d := range []string{home, cfgDir, workDir, jobDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		victim := filepath.Join(base, "secret.json")
		if err := os.WriteFile(victim, []byte(`{"secret":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(cfgDir, ".claude.json")); err != nil {
			t.Fatal(err)
		}
		_, _, err := PrepareWall(WallSpec{
			Program:   ClaudeCode,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Env:       []string{"HOME=" + home, "CLAUDE_CONFIG_DIR=" + cfgDir},
		}, "/bin/true", nil)
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink refusal for CLAUDE_CONFIG_DIR/.claude.json, got %v", err)
		}
	})

	t.Run("real home .claude.json symlink refused", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		runnerDir := filepath.Join(base, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		for _, d := range []string{home, filepath.Join(home, ".claude"), workDir, jobDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		victim := filepath.Join(base, "secret.json")
		if err := os.WriteFile(victim, []byte(`{"secret":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(home, ".claude.json")); err != nil {
			t.Fatal(err)
		}
		_, _, err := PrepareWall(WallSpec{
			Program:   ClaudeCode,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Env:       []string{"HOME=" + home},
		}, "/bin/true", nil)
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink refusal for ~/.claude.json, got %v", err)
		}
	})

	cases := []struct {
		name     string
		program  string
		setupDir string
		linkRel  string
		isDir    bool
	}{
		{name: "claude settings.json", program: ClaudeCode, setupDir: ".claude", linkRel: ".claude/settings.json"},
		{name: "claude skills dir", program: ClaudeCode, setupDir: ".claude", linkRel: ".claude/skills", isDir: true},
		{name: "claude session projects dir", program: ClaudeCode, setupDir: ".claude", linkRel: ".claude/projects", isDir: true},
		{name: "codex profile config.toml", program: Codex, setupDir: ".codex", linkRel: ".codex/work.config.toml"},
		{name: "codex .env", program: Codex, setupDir: ".codex", linkRel: ".codex/.env"},
		{name: "gemini antigravity-cli subroot", program: Antigravity, setupDir: ".gemini", linkRel: ".gemini/antigravity-cli", isDir: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			home := filepath.Join(base, "home")
			runnerDir := filepath.Join(base, "runner")
			workDir := filepath.Join(runnerDir, "work", "APP-1")
			jobDir := filepath.Join(runnerDir, "jobs", "j1")
			for _, d := range []string{filepath.Join(home, tc.setupDir), workDir, jobDir} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			victim := filepath.Join(base, "victim")
			if tc.isDir {
				if err := os.MkdirAll(victim, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(victim, []byte("orig"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			linkPath := filepath.Join(home, tc.linkRel)
			if err := os.Symlink(victim, linkPath); err != nil {
				t.Fatal(err)
			}
			_, _, err := PrepareWall(WallSpec{
				Program:   tc.program,
				RunnerDir: runnerDir,
				ProjectID: "proj-a",
				WorkDir:   workDir,
				JobDir:    jobDir,
				Env:       []string{"HOME=" + home},
			}, "/bin/true", nil)
			if err == nil || !strings.Contains(err.Error(), "symlink") || !strings.Contains(err.Error(), filepath.Base(tc.linkRel)) {
				t.Fatalf("expected symlink refusal naming %s, got %v", filepath.Base(tc.linkRel), err)
			}
			if tc.isDir {
				entries, rerr := os.ReadDir(victim)
				if rerr != nil || len(entries) != 0 {
					t.Fatalf("victim dir must stay empty: entries=%v err=%v", entries, rerr)
				}
			} else {
				got, rerr := os.ReadFile(victim)
				if rerr != nil || string(got) != "orig" {
					t.Fatalf("victim file must stay untouched: %q err=%v", string(got), rerr)
				}
			}
		})
	}
}

func TestPrepareWallSubrootsAndLockedNames(t *testing.T) {
	t.Run("antigravity creates all subroots", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		runnerDir := filepath.Join(base, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		for _, d := range []string{filepath.Join(home, ".gemini"), workDir, jobDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		cfg, _, err := PrepareWall(WallSpec{
			Program:   Antigravity,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Env:       []string{"HOME=" + home},
		}, "/bin/true", nil)
		if err != nil {
			t.Fatalf("PrepareWall: %v", err)
		}
		realGemini := evalSymlinksOrSelf(filepath.Join(home, ".gemini"))
		for _, sub := range []string{"antigravity-cli", "antigravity-acp", "antigravity", "antigravity-ide"} {
			for _, f := range []string{"settings.json", "mcp_config.json", "trustedFolders.json", "GEMINI.md", "AGENTS.md", "skills", "plugins", "extensions", "policies", "hooks", "commands", "updater"} {
				want := filepath.Join(realGemini, sub, f)
				if !slices.ContainsFunc(cfg.OwnROMounts, func(m WallMount) bool { return m.Dst == want && m.ReadOnly }) {
					t.Fatalf("missing ro mount %s", want)
				}
			}
			for _, s := range []string{"brain", "conversations"} {
				want := filepath.Join(realGemini, sub, s)
				if !slices.ContainsFunc(cfg.SessionMounts, func(m WallMount) bool { return m.Dst == want && !m.ReadOnly }) {
					t.Fatalf("missing session mount %s", want)
				}
			}
		}
	})

	t.Run("codex locked names and initial session files", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		codexDir := filepath.Join(home, ".codex")
		runnerDir := filepath.Join(base, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		for _, d := range []string{codexDir, workDir, jobDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(codexDir, "dev.config.toml"), []byte("model = \"x\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := PrepareWall(WallSpec{
			Program:   Codex,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Env:       []string{"HOME=" + home},
		}, "/bin/true", nil)
		if err != nil {
			t.Fatalf("PrepareWall: %v", err)
		}
		realCodex := evalSymlinksOrSelf(codexDir)
		for _, ro := range []string{".env", "agents", "hooks", "packages", "environments", "dev.config.toml"} {
			want := filepath.Join(realCodex, ro)
			if !slices.ContainsFunc(cfg.OwnROMounts, func(m WallMount) bool { return m.Dst == want && m.ReadOnly }) {
				t.Fatalf("codex missing ro mount %s", want)
			}
		}
		mc := filepath.Join(realCodex, "models_cache.json")
		if !slices.ContainsFunc(cfg.SessionMounts, func(m WallMount) bool { return m.Dst == mc && !m.ReadOnly }) {
			t.Fatalf("codex missing per-project models_cache.json mount")
		}
		for _, db := range codexInitialDBFiles {
			want := filepath.Join(realCodex, db)
			if !slices.ContainsFunc(cfg.SessionMounts, func(m WallMount) bool { return m.Dst == want && !m.ReadOnly }) {
				t.Fatalf("codex missing initial session DB mount %s", want)
			}
		}
	})

	t.Run("claude locked names and ide session dir", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "home")
		claudeDir := filepath.Join(home, ".claude")
		runnerDir := filepath.Join(base, "runner")
		workDir := filepath.Join(runnerDir, "work", "APP-1")
		jobDir := filepath.Join(runnerDir, "jobs", "j1")
		for _, d := range []string{claudeDir, workDir, jobDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		cfg, _, err := PrepareWall(WallSpec{
			Program:   ClaudeCode,
			RunnerDir: runnerDir,
			ProjectID: "proj-a",
			WorkDir:   workDir,
			JobDir:    jobDir,
			Env:       []string{"HOME=" + home},
		}, "/bin/true", nil)
		if err != nil {
			t.Fatalf("PrepareWall: %v", err)
		}
		realClaude := evalSymlinksOrSelf(claudeDir)
		for _, ro := range []string{"remote-settings.json", "policy-limits.json", "policy-limits.json.stamp.json", "local", "workflows"} {
			want := filepath.Join(realClaude, ro)
			if !slices.ContainsFunc(cfg.OwnROMounts, func(m WallMount) bool { return m.Dst == want && m.ReadOnly }) {
				t.Fatalf("claude missing ro mount %s", want)
			}
		}
		ide := filepath.Join(realClaude, "ide")
		if !slices.ContainsFunc(cfg.SessionMounts, func(m WallMount) bool { return m.Dst == ide && !m.ReadOnly }) {
			t.Fatalf("claude missing per-project ide mount")
		}
	})
}

func TestPrepareWallBinaryInsideOwnDir(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	codexDir := filepath.Join(home, ".codex")
	pkgBinDir := filepath.Join(codexDir, "packages", "v1")
	runnerDir := filepath.Join(base, "runner")
	workDir := filepath.Join(runnerDir, "work", "APP-1")
	jobDir := filepath.Join(runnerDir, "jobs", "j1")
	for _, d := range []string{pkgBinDir, workDir, jobDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pkgBin := filepath.Join(pkgBinDir, "codex")
	directBin := filepath.Join(codexDir, "codex-direct")
	for _, b := range []string{pkgBin, directBin} {
		if err := os.WriteFile(b, []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	cfg, _, err := PrepareWall(WallSpec{
		Program:   Codex,
		RunnerDir: runnerDir,
		ProjectID: "proj-a",
		WorkDir:   workDir,
		JobDir:    jobDir,
		Binary:    pkgBin,
		Env:       []string{"HOME=" + home},
	}, pkgBin, nil)
	if err != nil {
		t.Fatalf("PrepareWall pkgBin: %v", err)
	}
	joined := strings.Join(BuildWallArgs(cfg), " ")
	realCodex := evalSymlinksOrSelf(codexDir)
	realPkgDir := evalSymlinksOrSelf(pkgBinDir)
	realPkgBin := evalSymlinksOrSelf(pkgBin)
	ownIdx := strings.Index(joined, "--bind "+realCodex+" "+realCodex)
	roDirIdx := strings.Index(joined, "--ro-bind "+realPkgDir+" "+realPkgDir)
	roFileIdx := strings.Index(joined, "--ro-bind "+realPkgBin+" "+realPkgBin)
	if ownIdx < 0 || roDirIdx <= ownIdx || roFileIdx <= roDirIdx {
		t.Fatalf("bad mount order (own=%d roDir=%d roFile=%d):\n%s", ownIdx, roDirIdx, roFileIdx, joined)
	}

	cfgDirect, _, err := PrepareWall(WallSpec{
		Program:   Codex,
		RunnerDir: runnerDir,
		ProjectID: "proj-a",
		WorkDir:   workDir,
		JobDir:    jobDir,
		Binary:    directBin,
		Env:       []string{"HOME=" + home},
	}, directBin, nil)
	if err != nil {
		t.Fatalf("PrepareWall directBin: %v", err)
	}
	if slices.Contains(cfgDirect.BindBinRODirs, realCodex) {
		t.Fatalf("BindBinRODirs must not lock whole codexDir %s", realCodex)
	}
	if !slices.Contains(cfgDirect.BindBinROFiles, evalSymlinksOrSelf(directBin)) {
		t.Fatalf("BindBinROFiles must lock directBin: %v", cfgDirect.BindBinROFiles)
	}
}

func TestLinuxHiddenNodeManagerHint(t *testing.T) {
	if !wallEnabled() {
		t.Skip("linux-only wall check")
	}
	home := t.TempDir()
	nvmBin := filepath.Join(home, ".nvm", "versions", "node", "v22.0.0", "bin", "claude")
	localBin := filepath.Join(home, ".local", "bin", "claude")
	if got := hiddenNodeManagerHint(ClaudeCode, nvmBin, home); !strings.Contains(got, "Node version manager") || !strings.Contains(got, "kura runner install") {
		t.Fatalf("expected nvm hint, got %q", got)
	}
	if got := hiddenNodeManagerHint(ClaudeCode, localBin, home); got != "" {
		t.Fatalf("expected empty hint for .local/bin, got %q", got)
	}
	if got := hiddenNodeManagerHint(ClaudeCode, "/usr/local/bin/claude", home); got != "" {
		t.Fatalf("expected empty hint for system bin, got %q", got)
	}
}
