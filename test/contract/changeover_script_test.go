package contract

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestChangeoverScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("deploy/changeover.sh requires a POSIX shell")
	}
	t.Parallel()

	srcDir := filepath.Join("..", "..", "deploy")
	copyDeploy := func(t *testing.T) string {
		t.Helper()
		dst := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dst, "caddy"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{"compose.yaml", "changeover.sh", filepath.Join("caddy", "Caddyfile"), filepath.Join("caddy", "upstream.caddy")} {
			raw, err := os.ReadFile(filepath.Join(srcDir, rel))
			if err != nil {
				t.Fatal(err)
			}
			if rel == "changeover.sh" {
				writeProgram(t, filepath.Join(dst, rel), raw)
				continue
			}
			if err := os.WriteFile(filepath.Join(dst, rel), raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dst
	}

	makeFakeDocker := func(t *testing.T, stateDir string) (binDir, logFile string) {
		t.Helper()
		binDir = t.TempDir()
		logFile = filepath.Join(stateDir, "calls.log")
		script := `#!/bin/sh
set -eu
state_dir="${FAKE_STATE_DIR:?}"
log_file="$state_dir/calls.log"
printf '%s | env_blue=%s env_green=%s\n' "$*" "${KURA_BLUE_VERSION:-}" "${KURA_GREEN_VERSION:-}" >>"$log_file"

# Expect: docker compose --project-directory DIR -f FILE [--profile P] CMD ...
shift # compose
while [ $# -gt 0 ]; do
	case "$1" in
		--project-directory|-f|--profile) shift 2 ;;
		*) break ;;
	esac
done
cmd=${1:-}
shift || true

case "$cmd" in
	ps)
		cat "$state_dir/running"
		;;
	pull)
		if [ "${FAKE_PULL_EXIT:-0}" -ne 0 ]; then
			printf 'simulated pull error\n' >&2
		fi
		exit "${FAKE_PULL_EXIT:-0}"
		;;
	up)
		svc=""
		for a in "$@"; do svc=$a; done
		if ! grep -Fxq "$svc" "$state_dir/running"; then
			printf '%s\n' "$svc" >>"$state_dir/running"
		fi
		;;
	stop)
		svc=$1
		tmp="$state_dir/running.tmp"
		grep -Fxv "$svc" "$state_dir/running" >"$tmp" || true
		mv "$tmp" "$state_dir/running"
		;;
	rm)
		svc=""
		for a in "$@"; do svc=$a; done
		tmp="$state_dir/running.tmp"
		grep -Fxv "$svc" "$state_dir/running" >"$tmp" || true
		mv "$tmp" "$state_dir/running"
		;;
	logs)
		printf 'simulated container log line\n'
		;;
	exec)
		# exec -T proxy CMD ...
		shift 2
		sub=$1
		if [ "$sub" = "wget" ]; then
			url=""
			for a in "$@"; do url=$a; done
			if [ "${FAKE_READY:-ok}" = "ok" ]; then
				printf '{"ready":true}\n'
				exit 0
			fi
			if [ -f "$state_dir/fail_ready_for" ] && printf '%s\n' "$url" | grep -Fq "$(cat "$state_dir/fail_ready_for")"; then
				printf '{"error":{"code":"not_ready"}}\n'
				exit 1
			fi
			if [ "${FAKE_READY:-ok}" = "fail" ]; then
				exit 1
			fi
			printf '{"ready":true}\n'
		elif [ "$sub" = "caddy" ]; then
			if [ "${FAKE_RELOAD_EXIT:-0}" -ne 0 ]; then
				printf 'simulated reload failure\n' >&2
				exit "$FAKE_RELOAD_EXIT"
			fi
			cp "$(cat "$state_dir/upstream_path")" "$state_dir/reloaded_upstream"
		fi
		;;
	*)
		printf 'unexpected docker compose cmd: %s\n' "$cmd" >&2
		exit 2
		;;
esac
`
		writeProgram(t, filepath.Join(binDir, "docker"), []byte(script))
		return binDir, logFile
	}

	run := func(t *testing.T, dir, binDir, stateDir string, extraEnv []string, args ...string) (string, error) {
		t.Helper()
		upstream := filepath.Join(dir, "caddy", "upstream.caddy")
		if err := os.WriteFile(filepath.Join(stateDir, "upstream_path"), []byte(upstream), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(filepath.Join(dir, "changeover.sh"), args...)
		cmd.Env = append([]string{
			"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			"FAKE_STATE_DIR=" + stateDir,
		}, extraEnv...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	readUpstream := func(t *testing.T, dir string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, "caddy", "upstream.caddy"))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	readFile := func(t *testing.T, path string) string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	t.Run("switches blue to green then green to blue in order", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, logFile := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		out, err := run(t, dir, bin, state, nil, "2.4.1")
		if err != nil {
			t.Fatalf("blue->green failed: %v\n%s", err, out)
		}
		if got := readUpstream(t, dir); !strings.Contains(got, "reverse_proxy kura-green:8080") {
			t.Fatalf("upstream after switch = %q, want kura-green:8080", got)
		}
		if got := readFile(t, filepath.Join(state, "reloaded_upstream")); !strings.Contains(got, "kura-green:8080") {
			t.Fatalf("caddy reloaded upstream = %q, want kura-green:8080", got)
		}
		log := readFile(t, logFile)
		for _, want := range []string{
			"--profile green pull --quiet kura-green | env_blue= env_green=2.4.1",
			"--profile green up -d --no-deps --force-recreate kura-green | env_blue= env_green=2.4.1",
			"wget -q -T 2 -O - http://kura-green:8080/api/v1/ready",
			"caddy reload --config /etc/caddy/Caddyfile",
			"--profile blue stop kura-blue",
		} {
			if !strings.Contains(log, want) {
				t.Errorf("calls log missing %q:\n%s", want, log)
			}
		}
		// Ensure ordering: pull -> up -> ready -> reload -> stop.
		idx := func(sub string) int { return strings.Index(log, sub) }
		if !(idx("pull --quiet kura-green") < idx("up -d --no-deps --force-recreate kura-green") &&
			idx("up -d --no-deps --force-recreate kura-green") < idx("http://kura-green:8080/api/v1/ready") &&
			idx("http://kura-green:8080/api/v1/ready") < idx("caddy reload") &&
			idx("caddy reload") < idx("stop kura-blue")) {
			t.Fatalf("unexpected step order:\n%s", log)
		}
		if got := readFile(t, filepath.Join(state, "running")); strings.Contains(got, "kura-blue") || !strings.Contains(got, "kura-green") {
			t.Fatalf("running services after switch = %q, want kura-green without kura-blue", got)
		}

		// Second change-over goes back to blue.
		out, err = run(t, dir, bin, state, nil, "--no-pull", "2.4.2")
		if err != nil {
			t.Fatalf("green->blue failed: %v\n%s", err, out)
		}
		if got := readUpstream(t, dir); !strings.Contains(got, "reverse_proxy kura-blue:8080") {
			t.Fatalf("upstream after second switch = %q, want kura-blue:8080", got)
		}
		if got := readFile(t, filepath.Join(state, "running")); strings.Contains(got, "kura-green") || !strings.Contains(got, "kura-blue") {
			t.Fatalf("running services after second switch = %q, want kura-blue without kura-green", got)
		}
	})

	t.Run("removes unready container and leaves old running", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, logFile := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := readUpstream(t, dir)

		out, err := run(t, dir, bin, state, []string{"FAKE_READY=fail"}, "--timeout", "1", "--no-pull", "2.4.1")
		if err == nil {
			t.Fatalf("expected failure when new container never gets ready:\n%s", out)
		}
		if got := readUpstream(t, dir); got != before {
			t.Fatalf("upstream changed on failed deploy:\nbefore=%q\nafter=%q", before, got)
		}
		log := readFile(t, logFile)
		if !strings.Contains(log, "logs --tail 50 kura-green") {
			t.Errorf("expected logs from kura-green:\n%s", log)
		}
		if !strings.Contains(log, "rm -s -f kura-green") {
			t.Errorf("expected rm -s -f kura-green:\n%s", log)
		}
		if strings.Contains(log, "caddy reload") || strings.Contains(log, "stop kura-blue") {
			t.Errorf("must not reload or stop old container:\n%s", log)
		}
		if got := readFile(t, filepath.Join(state, "running")); !strings.Contains(got, "kura-blue") || strings.Contains(got, "kura-green") {
			t.Fatalf("running services = %q, want only kura-blue running", got)
		}
	})

	t.Run("keep-old and rollback work while old container runs", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, logFile := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if out, err := run(t, dir, bin, state, nil, "--keep-old", "--no-pull", "2.4.1"); err != nil {
			t.Fatalf("switch with --keep-old failed: %v\n%s", err, out)
		}
		if got := readFile(t, filepath.Join(state, "running")); !strings.Contains(got, "kura-blue") || !strings.Contains(got, "kura-green") {
			t.Fatalf("running services = %q, want both blue and green", got)
		}

		// If the old container is not ready, rollback refuses without switching.
		if err := os.WriteFile(filepath.Join(state, "fail_ready_for"), []byte("kura-blue"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := run(t, dir, bin, state, []string{"FAKE_READY=selective"}, "--rollback", "--timeout", "1"); err == nil {
			t.Fatal("expected rollback to fail when old container is not ready")
		}
		if got := readUpstream(t, dir); !strings.Contains(got, "kura-green:8080") {
			t.Fatalf("upstream changed on refused rollback: %q", got)
		}
		_ = os.Remove(filepath.Join(state, "fail_ready_for"))

		// When the old container is ready, rollback switches back and stops green.
		if out, err := run(t, dir, bin, state, nil, "--rollback"); err != nil {
			t.Fatalf("rollback failed: %v\n%s", err, out)
		}
		if got := readUpstream(t, dir); !strings.Contains(got, "reverse_proxy kura-blue:8080") {
			t.Fatalf("upstream after rollback = %q, want kura-blue:8080", got)
		}
		if got := readFile(t, filepath.Join(state, "running")); !strings.Contains(got, "kura-blue") || strings.Contains(got, "kura-green") {
			t.Fatalf("running services after rollback = %q, want only kura-blue", got)
		}

		// Rolling back again fails because kura-green is no longer running.
		if _, err := run(t, dir, bin, state, nil, "--rollback"); err == nil {
			t.Fatal("expected rollback to fail when target slot is stopped")
		}
		if !strings.Contains(readFile(t, logFile), "caddy reload") {
			t.Fatal("expected caddy reload in log")
		}
	})

	t.Run("restores upstream and removes new container if caddy reload fails", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, logFile := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := readUpstream(t, dir)

		if _, err := run(t, dir, bin, state, []string{"FAKE_RELOAD_EXIT=1"}, "--no-pull", "2.4.1"); err == nil {
			t.Fatal("expected failure when caddy reload exits 1")
		}
		if got := readUpstream(t, dir); got != before {
			t.Fatalf("upstream not restored after failed reload:\nbefore=%q\nafter=%q", before, got)
		}
		if log := readFile(t, logFile); !strings.Contains(log, "rm -s -f kura-green") || strings.Contains(log, "stop kura-blue") {
			t.Fatalf("unexpected cleanup after failed reload:\n%s", log)
		}
	})

	t.Run("rejects invalid arguments and missing prerequisites", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, _ := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		for _, args := range [][]string{
			{},
			{"../bad"},
			{"2.4.0;id"},
			{"-bad"},
			{"--rollback", "2.4.1"},
			{"--timeout", "0", "2.4.1"},
			{"--unknown"},
		} {
			if _, err := run(t, dir, bin, state, nil, args...); err == nil {
				t.Errorf("expected error for args %v", args)
			}
		}

		// Missing proxy container.
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("db\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := run(t, dir, bin, state, nil, "--no-pull", "2.4.1"); err == nil || !strings.Contains(out, "proxy is not running") {
			t.Errorf("expected proxy error, got err=%v out=%q", err, out)
		}

		// Missing active container.
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := run(t, dir, bin, state, nil, "--no-pull", "2.4.1"); err == nil || !strings.Contains(out, "kura-blue is not running") {
			t.Errorf("expected active slot error, got err=%v out=%q", err, out)
		}

		// Invalid upstream.caddy.
		if err := os.WriteFile(filepath.Join(dir, "caddy", "upstream.caddy"), []byte("reverse_proxy other:8080\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := run(t, dir, bin, state, nil, "--no-pull", "2.4.1"); err == nil || !strings.Contains(out, "kura-blue:8080 or kura-green:8080") {
			t.Errorf("expected upstream error, got err=%v out=%q", err, out)
		}
	})

	t.Run("persists slot version in .env without altering other lines or mode", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, _ := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		envPath := filepath.Join(dir, ".env")
		const secret = "s3cr3t$pw&\\value%here"
		// Deliberately omit trailing newline, include a comment with the key name,
		// a prefix-similar key, and CRLF on an earlier line.
		initial := "# keep KURA_GREEN_VERSION=0.0.0\r\n" +
			"POSTGRES_PASSWORD=" + secret + "\r\n" +
			"KURA_BLUE_VERSION=2.4.0\n" +
			"KURA_GREEN_VERSION_NOTE=stay\n" +
			"KURA_BASE_URL=https://kura.example.com"
		if err := os.WriteFile(envPath, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}

		// Failed readiness must leave .env byte for byte and mode unchanged.
		out, err := run(t, dir, bin, state, []string{"FAKE_READY=fail"}, "--timeout", "1", "--no-pull", "2.4.1")
		if err == nil {
			t.Fatalf("expected failure when unready:\n%s", out)
		}
		if got := readFile(t, envPath); got != initial {
			t.Fatalf(".env changed on failed start:\ngot=%q\nwant=%q", got, initial)
		}
		if strings.Contains(out, secret) {
			t.Fatalf("script output leaked .env secret")
		}
		if info, err := os.Stat(envPath); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf(".env mode after failed start = %v (err=%v), want 0600", info.Mode().Perm(), err)
		}

		// Failed reload must also leave .env untouched.
		out, err = run(t, dir, bin, state, []string{"FAKE_RELOAD_EXIT=1"}, "--no-pull", "2.4.1")
		if err == nil {
			t.Fatalf("expected failure when reload fails:\n%s", out)
		}
		if got := readFile(t, envPath); got != initial {
			t.Fatalf(".env changed on failed reload:\ngot=%q\nwant=%q", got, initial)
		}
		if strings.Contains(out, secret) {
			t.Fatalf("script output leaked .env secret on failed reload")
		}

		// Successful blue->green appends KURA_GREEN_VERSION=2.4.1 after adding the missing newline.
		out, err = run(t, dir, bin, state, nil, "--no-pull", "--keep-old", "2.4.1")
		if err != nil {
			t.Fatalf("blue->green failed: %v\n%s", err, out)
		}
		wantAfterGreen := initial + "\nKURA_GREEN_VERSION=2.4.1\n"
		if got := readFile(t, envPath); got != wantAfterGreen {
			t.Fatalf(".env after blue->green:\ngot=%q\nwant=%q", got, wantAfterGreen)
		}
		if info, err := os.Stat(envPath); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf(".env mode after blue->green = %v (err=%v), want 0600", info.Mode().Perm(), err)
		}
		if strings.Contains(out, secret) {
			t.Fatalf("script output leaked .env secret after switch")
		}
		if leftovers, _ := filepath.Glob(filepath.Join(dir, ".env.tmp.*")); len(leftovers) != 0 {
			t.Fatalf("leftover temp files: %v", leftovers)
		}

		// Rollback leaves .env unchanged because KURA_BLUE_VERSION=2.4.0 stayed intact.
		out, err = run(t, dir, bin, state, nil, "--rollback")
		if err != nil {
			t.Fatalf("rollback failed: %v\n%s", err, out)
		}
		if got := readFile(t, envPath); got != wantAfterGreen {
			t.Fatalf(".env changed on rollback:\ngot=%q\nwant=%q", got, wantAfterGreen)
		}

		// Next switch replaces the existing KURA_GREEN_VERSION line and keeps every other byte and mode.
		crlfEnv := strings.Replace(wantAfterGreen, "KURA_GREEN_VERSION=2.4.1\n", "KURA_GREEN_VERSION=2.4.1\r\n", 1) + "LAST_NO_NL=1"
		if err := os.WriteFile(envPath, []byte(crlfEnv), 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(envPath, 0o640); err != nil {
			t.Fatal(err)
		}
		out, err = run(t, dir, bin, state, nil, "--no-pull", "2.4.3")
		if err != nil {
			t.Fatalf("second blue->green failed: %v\n%s", err, out)
		}
		wantReplaced := strings.Replace(crlfEnv, "KURA_GREEN_VERSION=2.4.1\r\n", "KURA_GREEN_VERSION=2.4.3\r\n", 1)
		if got := readFile(t, envPath); got != wantReplaced {
			t.Fatalf(".env after replacing CRLF line:\ngot=%q\nwant=%q", got, wantReplaced)
		}
		if info, err := os.Stat(envPath); err != nil || info.Mode().Perm() != 0o640 {
			t.Fatalf(".env mode after replace = %v (err=%v), want 0640", info.Mode().Perm(), err)
		}
		if strings.Contains(out, secret) {
			t.Fatalf("script output leaked .env secret after replace")
		}
	})

	t.Run("tells which line to set when .env is missing", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, _ := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		out, err := run(t, dir, bin, state, nil, "--no-pull", "2.4.1")
		if err != nil {
			t.Fatalf("switch without .env failed: %v\n%s", err, out)
		}
		if !strings.Contains(out, "KURA_GREEN_VERSION=2.4.1") {
			t.Fatalf("expected output to name KURA_GREEN_VERSION=2.4.1, got:\n%s", out)
		}
		if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
			t.Fatalf("expected .env to remain absent, stat err=%v", err)
		}
	})

	t.Run("passes digest and persists it beside version", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, logFile := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		envPath := filepath.Join(dir, ".env")
		if err := os.WriteFile(envPath, []byte("KURA_BLUE_VERSION=2.4.1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		digest := "sha256:" + strings.Repeat("a", 64)
		out, err := run(t, dir, bin, state, nil, "--digest", digest, "2.4.2")
		if err != nil {
			t.Fatalf("digest switch failed: %v\n%s", err, out)
		}
		gotEnv := readFile(t, envPath)
		if !strings.Contains(gotEnv, "KURA_GREEN_VERSION=2.4.2\n") || !strings.Contains(gotEnv, "KURA_GREEN_DIGEST=@"+digest+"\n") {
			t.Fatalf("unexpected .env after digest switch:\n%s", gotEnv)
		}
		if !strings.Contains(readFile(t, logFile), "pull --quiet kura-green") {
			t.Fatalf("expected quiet pull in log")
		}
	})

	t.Run("shows pull error when pull fails without a terminal", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, logFile := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		out, err := run(t, dir, bin, state, []string{"FAKE_PULL_EXIT=1"}, "2.4.2")
		if err == nil {
			t.Fatalf("expected failure when pull fails:\n%s", out)
		}
		if !strings.Contains(out, "simulated pull error") {
			t.Fatalf("expected pull error in output, got:\n%s", out)
		}
		if got := readFile(t, logFile); !strings.Contains(got, "pull --quiet kura-green") {
			t.Fatalf("expected quiet pull in log:\n%s", got)
		}
	})

	t.Run("keeps the lines of the person, their override file and a database elsewhere", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, log := makeFakeDocker(t, state)
		compose := readFile(t, filepath.Join(dir, "compose.yaml"))
		without := regexp.MustCompile(`(?m)^  db:\n(    .*\n)+`).ReplaceAllString(compose, "")
		for name, content := range map[string]string{
			filepath.Join(dir, "compose.yaml"):          without,
			filepath.Join(dir, "compose.override.yaml"): "services: {}\n",
			filepath.Join(state, "running"):             "kura-blue\n",
			filepath.Join(dir, ".env"):                  "COMPOSE_PROFILES=blue\n",
			filepath.Join(state, "upstream.caddy"):      "# mine\nto 127.0.0.1:8090\nheader_up X-Mine 127.0.0.1:8090\n",
		} {
			if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		writeProgram(t, filepath.Join(bin, "curl"), []byte("#!/bin/sh\nprintf '{\"ready\":true}\\n'\n"))
		up := filepath.Join(state, "upstream.caddy")
		out, err := run(t, dir, bin, state, nil, "--no-pull", "--upstream-file", up, "--caddy-reload", "true",
			"--blue-upstream", "127.0.0.1:8090", "--green-upstream", "127.0.0.1:8091", "2.4.3")
		if err != nil {
			t.Fatalf("change over failed: %v\n%s", err, out)
		}
		if got, want := readFile(t, up), "# mine\nto 127.0.0.1:8091\nheader_up X-Mine 127.0.0.1:8090\n"; got != want {
			t.Errorf("upstream file = %q, want %q", got, want)
		}
		if got := readFile(t, filepath.Join(dir, ".env")); !strings.Contains(got, "COMPOSE_PROFILES=green\n") {
			t.Errorf(".env = %q, want the new place", got)
		}
		for line := range strings.Lines(readFile(t, log)) {
			if !strings.Contains(line, "compose.override.yaml") {
				t.Errorf("Compose was called without the override file: %s", line)
			}
		}
	})

	t.Run("switches host caddy without proxy container", func(t *testing.T) {
		dir := copyDeploy(t)
		state := t.TempDir()
		bin, _ := makeFakeDocker(t, state)
		if err := os.WriteFile(filepath.Join(state, "running"), []byte("db\nkura-blue\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hostUp := filepath.Join(state, "host-upstream.caddy")
		reloaded := filepath.Join(state, "host-reloaded")
		if err := os.WriteFile(hostUp, []byte("reverse_proxy 127.0.0.1:8081 {\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Stand-in curl for host readiness checks.
		writeProgram(t, filepath.Join(bin, "curl"), []byte("#!/bin/sh\nprintf '{\"ready\":true}\\n'\n"))
		reloadCmd := "cp " + hostUp + " " + reloaded
		out, err := run(t, dir, bin, state, nil,
			"--no-pull",
			"--upstream-file", hostUp,
			"--caddy-reload", reloadCmd,
			"--blue-upstream", "127.0.0.1:8081",
			"--green-upstream", "127.0.0.1:8082",
			"2.4.2",
		)
		if err != nil {
			t.Fatalf("host caddy switch failed: %v\n%s", err, out)
		}
		if got := readFile(t, hostUp); !strings.Contains(got, "reverse_proxy 127.0.0.1:8082") {
			t.Fatalf("host upstream = %q, want 127.0.0.1:8082", got)
		}
		if got := readFile(t, reloaded); !strings.Contains(got, "127.0.0.1:8082") {
			t.Fatalf("host reloaded file = %q, want 127.0.0.1:8082", got)
		}
	})
}

// writeProgram has another process write the file. Were it open here, a server
// that another test starts at that moment would inherit it, and Linux refuses
// to run a file that somebody has open for writing ("text file busy").
func writeProgram(t *testing.T, path string, content []byte) {
	t.Helper()
	cmd := exec.Command("sh", "-c", `cat >"$1" && chmod 755 "$1"`, "sh", path)
	cmd.Stdin = bytes.NewReader(content)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("write %s: %v\n%s", path, err, out)
	}
}
