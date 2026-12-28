package contract

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAutoupdateScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("deploy/autoupdate.sh requires a POSIX shell")
	}
	t.Parallel()

	srcDir := filepath.Join("..", "..", "deploy")
	runnerSrc := filepath.Join("..", "..", "runner", "compose.yaml")
	kuraDig := "sha256:" + strings.Repeat("a", 64)
	runnerDig := "sha256:" + strings.Repeat("b", 64)
	builderDig := "sha256:" + strings.Repeat("c", 64)

	installJSON := fmt.Sprintf(
		`{"action":"install","version":"2.4.2","running_version":"2.4.1","images":{"kura":"%s","kura-runner":"%s","kura-builder":"%s"},"needs_approval":false,"min_changeover_version":"2.4.0","changeover_allowed":true}`,
		kuraDig, runnerDig, builderDig,
	)

	copyDeploy := func(t *testing.T, single bool) string {
		t.Helper()
		dst := t.TempDir()
		if single {
			raw, err := os.ReadFile(filepath.Join("..", "..", "compose.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dst, "compose.yaml"), raw, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dst, ".env"), []byte("KURA_VERSION=2.4.1\nPOSTGRES_PASSWORD=supersecretpw\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.MkdirAll(filepath.Join(dst, "caddy"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, rel := range []string{"compose.yaml", filepath.Join("caddy", "Caddyfile"), filepath.Join("caddy", "upstream.caddy")} {
				raw, err := os.ReadFile(filepath.Join(srcDir, rel))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dst, rel), raw, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dst, ".env"), []byte("KURA_BLUE_VERSION=2.4.1\nPOSTGRES_PASSWORD=supersecretpw\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, sh := range []string{"changeover.sh", "autoupdate.sh"} {
			raw, err := os.ReadFile(filepath.Join(srcDir, sh))
			if err != nil {
				t.Fatal(err)
			}
			writeProgram(t, filepath.Join(dst, sh), raw)
		}
		return dst
	}

	makeFakes := func(t *testing.T, stateDir string) (binDir, logFile, reportsFile string) {
		t.Helper()
		binDir = t.TempDir()
		logFile = filepath.Join(stateDir, "docker.log")
		reportsFile = filepath.Join(stateDir, "reports.log")
		dockerScript := `#!/bin/sh
set -eu
state_dir="${FAKE_STATE_DIR:?}"
printf '%s\n' "$*" >>"$state_dir/docker.log"

if [ "$1" = "info" ]; then
	cat "$state_dir/docker_root" 2>/dev/null || true
	exit 0
fi
if [ "$1" = "ps" ]; then
	if [ "${FAKE_PS_FAIL:-0}" -ne 0 ]; then
		exit 1
	fi
	if [ -f "$state_dir/containers.tsv" ]; then
		awk -F'\t' 'NF >= 1 && $1 != "" { print $1 }' "$state_dir/containers.tsv"
	fi
	exit 0
fi
if [ "$1" = "inspect" ]; then
	shift
	fmt=""
	while [ $# -gt 0 ]; do
		case "$1" in
			--format|-f) fmt=$2; shift 2 ;;
			--format=*) fmt=${1#--format=}; shift ;;
			--type) shift 2 ;;
			--type=*) shift ;;
			*) break ;;
		esac
	done
	case "$fmt" in
		*State.Running*)
			cat "$state_dir/inspect_running" 2>/dev/null || printf 'true\n'
			;;
		*RestartCount*)
			cat "$state_dir/inspect_restarts" 2>/dev/null || printf '0\n'
			;;
		*.Config.Image*)
			[ "${FAKE_CONFIG_INSPECT_FAIL:-0}" -eq 0 ] || exit 1
			[ "${FAKE_CONFIG_INSPECT_EMPTY:-0}" -eq 0 ] || exit 0
			for cid in "$@"; do
				awk -F'\t' -v c="$cid" '$1 == c { print $3 }' "$state_dir/containers.tsv" 2>/dev/null || true
			done
			;;
		*.Image*)
			[ "${FAKE_CONTAINER_INSPECT_FAIL:-0}" -eq 0 ] || exit 1
			[ "${FAKE_CONTAINER_INSPECT_EMPTY:-0}" -eq 0 ] || exit 0
			for cid in "$@"; do
				awk -F'\t' -v c="$cid" '$1 == c { print $2 }' "$state_dir/containers.tsv" 2>/dev/null || true
			done
			;;
	esac
	exit 0
fi
if [ "$1" = "image" ]; then
	shift
	sub=${1:-}
	shift || true
	case "$sub" in
		ls)
			[ "${FAKE_IMAGE_LS_FAIL:-0}" -eq 0 ] || exit 1
			all=0
			while [ $# -gt 0 ]; do
				case "$1" in
					--all|-a) all=1; shift ;;
					--digests|--no-trunc) shift ;;
					--format|-f|--filter) shift 2 ;;
					--format=*|--filter=*) shift ;;
					*) break ;;
				esac
			done
			repo=${1:-}
			if [ -f "$state_dir/images.tsv" ]; then
				awk -F'\t' -v repo="$repo" -v all="$all" '
					(repo == "" || $3 == repo) && (all == 1 || ($4 != "" && $4 != "<none>")) {
						print $1 "|" $2 "|" $4 "|" $5
					}
				' "$state_dir/images.tsv"
			fi
			;;
		rm)
			[ "${FAKE_IMAGE_RM_FAIL:-0}" -eq 0 ] || exit 1
			ref=$1
			if [ -f "$state_dir/images.tsv" ]; then
				tmp="$state_dir/images.tsv.tmp"
				awk -F'\t' -v ref="$ref" '
					{
						by_tag = ($4 != "" && $4 != "<none>" && ($3 ":" $4) == ref)
						by_dig = ($5 != "" && $5 != "<none>" && ($3 "@" $5) == ref)
						if (!by_tag && !by_dig) print
					}
				' "$state_dir/images.tsv" >"$tmp"
				mv "$tmp" "$state_dir/images.tsv"
			fi
			if [ -f "$state_dir/rm_bump_df" ]; then
				cp "$state_dir/rm_bump_df" "$state_dir/df_map"
			fi
			;;
		*)
			exit 1
			;;
	esac
	exit 0
fi
if [ "$1" = "update" ] || [ "$1" = "rm" ]; then
	exit 0
fi

# docker compose --project-directory DIR -f FILE [--profile P] CMD ...
shift # compose
proj_dir=""
while [ $# -gt 0 ]; do
	case "$1" in
		--project-directory) proj_dir=$2; shift 2 ;;
		-f|--profile) shift 2 ;;
		*) break ;;
	esac
done
cmd=${1:-}
shift || true

case "$cmd" in
	ps)
		if [ "${1:-}" = "-q" ]; then
			svc=$2
			if [ -f "$state_dir/svc_cids.tsv" ]; then
				awk -F'\t' -v s="$svc" '$1 == s { print $2 }' "$state_dir/svc_cids.tsv"
			elif [ "$svc" = "runner-alice" ]; then
				printf 'old-runner-cid\n'
			else
				printf 'cid-%s\n' "$svc"
			fi
		else
			cat "$state_dir/running"
		fi
		;;
	pull)
		if [ "${FAKE_RUNNER_PULL_EXIT:-0}" -ne 0 ] && printf '%s\n' "$*" | grep -Fq 'runner-'; then
			printf 'simulated runner pull error\n' >&2
			exit "$FAKE_RUNNER_PULL_EXIT"
		fi
		if [ "${FAKE_PULL_EXIT:-0}" -ne 0 ]; then
			printf 'simulated pull error\n' >&2
		fi
		exit "${FAKE_PULL_EXIT:-0}"
		;;
	up)
		svc=""
		for a in "$@"; do svc=$a; done
		case "$svc" in
			kura|kura-blue|kura-green)
				if ! grep -Fxq "$svc" "$state_dir/running"; then
					printf '%s\n' "$svc" >>"$state_dir/running"
				fi
				;;
		esac
		;;
	stop|rm)
		svc=""
		for a in "$@"; do svc=$a; done
		tmp="$state_dir/running.tmp"
		grep -Fxv "$svc" "$state_dir/running" >"$tmp" || true
		mv "$tmp" "$state_dir/running"
		;;
	logs)
		printf 'fake log line\n'
		;;
	cp)
		dst=$2
		if [ "${FAKE_CP_EXIT:-0}" -ne 0 ]; then
			exit "$FAKE_CP_EXIT"
		fi
		printf 'backup-payload-bytes' >"$dst"
		;;
	exec)
		# exec -T SVC CMD ...
		shift
		svc=$1
		shift
		if [ "$1" = "wget" ]; then
			if [ "${FAKE_READY:-ok}" = "fail" ]; then
				exit 1
			fi
			printf '{"ready":true}\n'
			exit 0
		fi
		if [ "$1" = "caddy" ]; then
			exit 0
		fi
		# /usr/local/bin/kura ...
		shift
		sub=${1:-}
		shift || true
		case "$sub" in
			backup)
				if [ "${1:-}" = "--check" ]; then
					exit "${FAKE_BACKUP_CHECK_EXIT:-0}"
				fi
				if [ "${FAKE_BACKUP_EXIT:-0}" -ne 0 ]; then
					printf 'backup error\n' >&2
					exit "$FAKE_BACKUP_EXIT"
				fi
				printf 'Wrote %s with 5 files, 0.1 MB.\n' "$1"
				;;
			autoupdate)
				acmd=${1:-}
				shift || true
				case "$acmd" in
					next)
						cat "$state_dir/next.json"
						;;
					health)
						if [ -f "$state_dir/health_seq" ]; then
							n=0
							[ -f "$state_dir/health_idx" ] && n=$(cat "$state_dir/health_idx")
							n=$((n + 1))
							printf '%s\n' "$n" >"$state_dir/health_idx"
							line=$(sed -n "${n}p" "$state_dir/health_seq")
							[ -n "$line" ] || line=$(tail -n 1 "$state_dir/health_seq")
							printf '%s\n' "$line"
						else
							cat "$state_dir/health.json"
						fi
						;;
					report)
						if [ "${FAKE_REPORT_EXIT:-0}" -ne 0 ]; then
							exit "$FAKE_REPORT_EXIT"
						fi
						printf '%s | %s\n' "$svc" "$*" >>"$state_dir/reports.log"
						printf '{"ok":true}\n'
						;;
					clean-backup)
						printf '{"ok":true}\n'
						;;
				esac
				;;
		esac
		;;
esac
`
		dfScript := `#!/bin/sh
state_dir="${FAKE_STATE_DIR:-}"
last=""
for a in "$@"; do last=$a; done
if [ -n "$state_dir" ] && [ -f "$state_dir/df_map" ]; then
	val=$(awk -F'=' -v p="$last" '$1 == p { print $2; exit }' "$state_dir/df_map")
	if [ -n "$val" ]; then
		[ "$val" != "FAIL" ] || exit 1
		printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n'
		printf '/dev/fake 100000000 500000 %s 50%% %s\n' "$val" "$last"
		exit 0
	fi
fi
if [ -n "${FAKE_DF_KB:-}" ]; then
	printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n'
	printf '/dev/fake 1000000 500000 %s 50%% /\n' "$FAKE_DF_KB"
	exit 0
fi
exec /bin/df "$@"
`
		writeProgram(t, filepath.Join(binDir, "docker"), []byte(dockerScript))
		writeProgram(t, filepath.Join(binDir, "df"), []byte(dfScript))
		return binDir, logFile, reportsFile
	}

	runScript := func(t *testing.T, dir, binDir, stateDir string, extraEnv []string, args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, "autoupdate.sh"), args...)
		cmd.Env = append([]string{
			"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			"FAKE_STATE_DIR=" + stateDir,
		}, extraEnv...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	mustRead := func(t *testing.T, p string) string {
		t.Helper()
		raw, err := os.ReadFile(p)
		if err != nil {
			return ""
		}
		return string(raw)
	}

	t.Run("good blue-green release updates server, runner, builder, proxy and prunes backups", func(t *testing.T) {
		dir := copyDeploy(t, false)
		runnerDir := t.TempDir()
		rawRunner, err := os.ReadFile(runnerSrc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runnerDir, "compose.yaml"), rawRunner, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runnerDir, ".env"), []byte("KURA_VERSION=2.4.1\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		bdir := filepath.Join(dir, "autoupdate-backups")
		if err := os.MkdirAll(bdir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{
			"manual.tar.gz",
			"kura-autoupdate-20260101-000001.tar.gz",
			"kura-autoupdate-20260102-000001.tar.gz",
			"kura-autoupdate-20260103-000001.tar.gz",
		} {
			if err := os.WriteFile(filepath.Join(bdir, name), []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		state := t.TempDir()
		bin, logFile, reportsFile := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":100}`), 0o644)
		_ = os.WriteFile(filepath.Join(state, "inspect_running"), []byte("true\n"), 0o644)

		// Runner wait loop checks State.Running; flip it to false when docker update runs? Wait:
		// use --runner-services "runner-alice" and inspect_running=false after kura update via a custom docker wrapper.
		// Actually simpler: test runner exit cleanly by returning running=true for kura cid and false for old-runner-cid.
		dockerPath := filepath.Join(bin, "docker")
		rawDocker, _ := os.ReadFile(dockerPath)
		patched := strings.Replace(string(rawDocker),
			`cat "$state_dir/inspect_running" 2>/dev/null || printf 'true\n'`,
			`if printf '%s\n' "$*" | grep -Fq 'old-runner-cid'; then printf 'false\n'; else cat "$state_dir/inspect_running" 2>/dev/null || printf 'true\n'; fi`,
			1,
		)
		writeProgram(t, dockerPath, []byte(patched))

		out, err := runScript(t, dir, bin, state, nil,
			"--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice",
			"--watch-bg", "0", "--poll-interval", "1", "--runner-wait", "5",
		)
		if err != nil {
			t.Fatalf("good autoupdate failed: %v\n%s", err, out)
		}
		if strings.Contains(out, "supersecretpw") {
			t.Fatal("script printed .env secret")
		}
		if got := mustRead(t, reportsFile); !strings.Contains(got, "--state started --version 2.4.2") || !strings.Contains(got, "--state installed --version 2.4.2") {
			t.Fatalf("unexpected reports:\n%s", got)
		}
		if got := mustRead(t, logFile); !strings.Contains(got, "pull --quiet kura-green") ||
			!strings.Contains(got, "pull --quiet runner-alice builder-alice proxy-alice") ||
			!strings.Contains(got, "update --restart=no old-runner-cid") ||
			!strings.Contains(got, "--scale runner-alice=2 runner-alice") ||
			!strings.Contains(got, "up -d --no-deps builder-alice proxy-alice") {
			t.Fatalf("expected quiet pulls and runner update sequence missing in log:\n%s", got)
		}
		if _, err := os.Stat(filepath.Join(bdir, "manual.tar.gz")); err != nil {
			t.Fatalf("unrelated backup was deleted: %v", err)
		}
		if _, err := os.Stat(filepath.Join(bdir, "kura-autoupdate-20260101-000001.tar.gz")); !os.IsNotExist(err) {
			t.Fatalf("oldest autoupdate backup should have been pruned, err=%v", err)
		}
		if matches, _ := filepath.Glob(filepath.Join(bdir, "kura-autoupdate-*.tar.gz")); len(matches) != 3 {
			t.Fatalf("expected 3 autoupdate backups kept, got %v", matches)
		}
		if _, err := os.Stat(filepath.Join(dir, ".autoupdate-state")); !os.IsNotExist(err) {
			t.Fatalf("state file should be removed after completion")
		}
	})

	t.Run("container never gets ready leaves old running and reports failed", func(t *testing.T) {
		dir := copyDeploy(t, false)
		state := t.TempDir()
		bin, _, reportsFile := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"errors":0,"total":0}`), 0o644)

		if _, err := runScript(t, dir, bin, state, []string{"FAKE_READY=fail"}, "--dir", dir, "--timeout", "1", "--watch-bg", "0", "--poll-interval", "1"); err == nil {
			t.Fatal("expected failure when new container never gets ready")
		}
		if got := mustRead(t, filepath.Join(state, "running")); !strings.Contains(got, "kura-blue") || strings.Contains(got, "kura-green") {
			t.Fatalf("expected only kura-blue running, got %q", got)
		}
		if got := mustRead(t, reportsFile); !strings.Contains(got, "--state failed --version 2.4.2") {
			t.Fatalf("expected failed report, got:\n%s", got)
		}
	})

	t.Run("rolls back on high error rate and on three unready checks", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			health string
			seq    string
		}{
			{name: "more than 2 percent of 200", health: `{"ready":true,"window_seconds":600,"errors":5,"total":200}`},
			{name: "20 errors with fewer than 200", health: `{"ready":true,"window_seconds":600,"errors":20,"total":50}`},
			{name: "not ready three times in a row", seq: "{\"ready\":false}\n{\"ready\":false}\n{\"ready\":false}\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := copyDeploy(t, false)
				state := t.TempDir()
				bin, _, reportsFile := makeFakes(t, state)
				_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
				if tc.seq != "" {
					_ = os.WriteFile(filepath.Join(state, "health_seq"), []byte(tc.seq), 0o644)
				} else {
					_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(tc.health), 0o644)
				}

				if _, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--watch-bg", "10", "--poll-interval", "1"); err == nil {
					t.Fatal("expected rollback exit")
				}
				if got := mustRead(t, filepath.Join(dir, "caddy", "upstream.caddy")); !strings.Contains(got, "kura-blue:8080") {
					t.Fatalf("upstream did not roll back to kura-blue: %q", got)
				}
				if got := mustRead(t, reportsFile); !strings.Contains(got, "--state rolled-back --version 2.4.2") {
					t.Fatalf("expected rolled-back report, got:\n%s", got)
				}
			})
		}
	})

	t.Run("refuses update on failed backup or insufficient free space", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  []string
		}{
			{name: "backup command fails", env: []string{"FAKE_BACKUP_EXIT=1"}},
			{name: "backup check fails", env: []string{"FAKE_BACKUP_CHECK_EXIT=1"}},
			{name: "less than twice backup size free", env: []string{"FAKE_DF_KB=100"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := copyDeploy(t, false)
				state := t.TempDir()
				bin, logFile, reportsFile := makeFakes(t, state)
				_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
				_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"errors":0,"total":0}`), 0o644)

				if _, err := runScript(t, dir, bin, state, tc.env, "--dir", dir, "--watch-bg", "0", "--poll-interval", "1"); err == nil {
					t.Fatal("expected update refusal")
				}
				if got := mustRead(t, logFile); strings.Contains(got, "pull --quiet kura-green") || strings.Contains(got, "pull kura-green") {
					t.Fatalf("must not pull image after backup failure:\n%s", got)
				}
				if got := mustRead(t, reportsFile); !strings.Contains(got, "--state failed --version 2.4.2") {
					t.Fatalf("expected failed report, got:\n%s", got)
				}
			})
		}
	})

	t.Run("resumes interrupted watch from state file", func(t *testing.T) {
		dir := copyDeploy(t, false)
		state := t.TempDir()
		bin, _, reportsFile := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\nkura-green\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
		saved := fmt.Sprintf(
			"PHASE=watching\nMODE=blue-green\nTARGET_VERSION=2.4.2\nTARGET_DIGEST=%s\nOLD_VERSION=2.4.1\nOLD_SLOT=blue\nNEW_SLOT=green\nNEW_CONTAINER_ID=cid-kura-green\nWATCH_UNTIL=%d\nUNHEALTHY_STREAK=0\nRESTART_COUNT_BASE=0\nCHANGEOVER_ALLOWED=1\nNEEDS_APPROVAL=0\n",
			kuraDig, time.Now().Unix()-5,
		)
		if err := os.WriteFile(filepath.Join(dir, ".autoupdate-state"), []byte(saved), 0o600); err != nil {
			t.Fatal(err)
		}

		out, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--poll-interval", "1")
		if err != nil {
			t.Fatalf("resume failed: %v\n%s", err, out)
		}
		if got := mustRead(t, filepath.Join(state, "running")); strings.Contains(got, "kura-blue") || !strings.Contains(got, "kura-green") {
			t.Fatalf("expected kura-blue stopped after resume, got %q", got)
		}
		if got := mustRead(t, reportsFile); !strings.Contains(got, "--state installed --version 2.4.2") {
			t.Fatalf("expected installed report after resume, got:\n%s", got)
		}
		if _, err := os.Stat(filepath.Join(dir, ".autoupdate-state")); !os.IsNotExist(err) {
			t.Fatal("expected state file removed after resume")
		}
	})

	t.Run("single container does not downgrade on breaking release", func(t *testing.T) {
		dir := copyDeploy(t, true)
		state := t.TempDir()
		bin, logFile, reportsFile := makeFakes(t, state)
		breakingJSON := fmt.Sprintf(
			`{"action":"install","version":"2.4.2","running_version":"2.4.1","images":{"kura":"%s","kura-runner":"%s","kura-builder":"%s"},"needs_approval":true,"min_changeover_version":"2.4.2","changeover_allowed":false}`,
			kuraDig, runnerDig, builderDig,
		)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("kura\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(breakingJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":25,"total":50}`), 0o644)

		if _, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--watch-single", "10", "--poll-interval", "1"); err == nil {
			t.Fatal("expected failure on unhealthy breaking single-container release")
		}
		if got := mustRead(t, logFile); !strings.Contains(got, "pull --quiet kura") {
			t.Fatalf("expected quiet pull for single container in log:\n%s", got)
		}
		if got := mustRead(t, filepath.Join(dir, ".env")); !strings.Contains(got, "KURA_VERSION=2.4.2") {
			t.Fatalf("breaking single container must not revert .env to old version:\n%s", got)
		}
		if got := mustRead(t, reportsFile); !strings.Contains(got, "--state failed --version 2.4.2") {
			t.Fatalf("expected failed report (not rolled-back), got:\n%s", got)
		}
	})

	t.Run("resumes interrupted switching and replacing in both layouts", func(t *testing.T) {
		// Blue-green: upstream already switched to green -> resumes watching and stops blue.
		dir := copyDeploy(t, false)
		state := t.TempDir()
		bin, _, reportsFile := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(dir, "caddy", "upstream.caddy"), []byte("reverse_proxy kura-green:8080 {\n}\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\nkura-green\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":5}`), 0o644)
		switching := fmt.Sprintf("PHASE=switching\nMODE=blue-green\nTARGET_VERSION=2.4.2\nTARGET_DIGEST=%s\nOLD_VERSION=2.4.1\nOLD_SLOT=blue\nNEW_SLOT=green\nWATCH_UNTIL=0\nUNHEALTHY_STREAK=0\nRESTART_COUNT_BASE=0\nCHANGEOVER_ALLOWED=1\nNEEDS_APPROVAL=0\n", kuraDig)
		_ = os.WriteFile(filepath.Join(dir, ".autoupdate-state"), []byte(switching), 0o600)
		if out, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--watch-bg", "0", "--poll-interval", "1"); err != nil {
			t.Fatalf("switching resume (switched) failed: %v\n%s", err, out)
		}
		if got := mustRead(t, reportsFile); !strings.Contains(got, "--state installed --version 2.4.2") {
			t.Fatalf("expected installed after switching resume, got:\n%s", got)
		}

		// Blue-green: upstream still on blue -> removes kura-green and reports failed.
		dir2 := copyDeploy(t, false)
		state2 := t.TempDir()
		bin2, log2, reports2 := makeFakes(t, state2)
		_ = os.WriteFile(filepath.Join(state2, "running"), []byte("proxy\ndb\nkura-blue\nkura-green\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dir2, ".autoupdate-state"), []byte(switching), 0o600)
		if _, err := runScript(t, dir2, bin2, state2, nil, "--dir", dir2, "--watch-bg", "0", "--poll-interval", "1"); err == nil {
			t.Fatal("expected failure when switching interrupted before proxy switch")
		}
		if got := mustRead(t, log2); !strings.Contains(got, "rm -s -f kura-green") {
			t.Fatalf("expected kura-green removed, log:\n%s", got)
		}
		if got := mustRead(t, reports2); !strings.Contains(got, "--state failed --version 2.4.2") {
			t.Fatalf("expected failed report, got:\n%s", got)
		}

		// Single: container stopped during replace -> rolls back compatible release to 2.4.1.
		dir3 := copyDeploy(t, true)
		state3 := t.TempDir()
		bin3, _, reports3 := makeFakes(t, state3)
		_ = os.WriteFile(filepath.Join(state3, "running"), []byte(""), 0o644)
		_ = os.WriteFile(filepath.Join(state3, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":0}`), 0o644)
		replacing := fmt.Sprintf("PHASE=replacing\nMODE=single\nTARGET_VERSION=2.4.2\nTARGET_DIGEST=%s\nOLD_VERSION=2.4.1\nWATCH_UNTIL=0\nUNHEALTHY_STREAK=0\nRESTART_COUNT_BASE=0\nCHANGEOVER_ALLOWED=1\nNEEDS_APPROVAL=0\n", kuraDig)
		_ = os.WriteFile(filepath.Join(dir3, ".autoupdate-state"), []byte(replacing), 0o600)
		if _, err := runScript(t, dir3, bin3, state3, nil, "--dir", dir3, "--watch-single", "0", "--poll-interval", "1"); err == nil {
			t.Fatal("expected rollback exit when replacing interrupted with stopped container")
		}
		if got := mustRead(t, filepath.Join(dir3, ".env")); !strings.Contains(got, "KURA_VERSION=2.4.1") {
			t.Fatalf("expected .env reverted to 2.4.1, got:\n%s", got)
		}
		if got := mustRead(t, reports3); !strings.Contains(got, "--state rolled-back --version 2.4.2") {
			t.Fatalf("expected rolled-back report, got:\n%s", got)
		}

		// Single: container ready on target version -> resumes watching and reports installed.
		dir4 := copyDeploy(t, true)
		state4 := t.TempDir()
		bin4, _, reports4 := makeFakes(t, state4)
		_ = os.WriteFile(filepath.Join(dir4, ".env"), []byte("KURA_VERSION=2.4.2\n"), 0o600)
		_ = os.WriteFile(filepath.Join(state4, "running"), []byte("kura\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state4, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":5}`), 0o644)
		_ = os.WriteFile(filepath.Join(dir4, ".autoupdate-state"), []byte(replacing), 0o600)
		if out, err := runScript(t, dir4, bin4, state4, nil, "--dir", dir4, "--watch-single", "0", "--poll-interval", "1"); err != nil {
			t.Fatalf("replacing resume (ready) failed: %v\n%s", err, out)
		}
		if got := mustRead(t, reports4); !strings.Contains(got, "--state installed --version 2.4.2") {
			t.Fatalf("expected installed after replacing resume, got:\n%s", got)
		}
	})

	t.Run("records rejected version and retries lost report until install now lifts it", func(t *testing.T) {
		dir := copyDeploy(t, false)
		state := t.TempDir()
		bin, logFile, reportsFile := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":25,"total":50}`), 0o644)

		// Roll back while report delivery fails: version must be saved locally and report queued.
		if _, err := runScript(t, dir, bin, state, []string{"FAKE_REPORT_EXIT=1"}, "--dir", dir, "--watch-bg", "5", "--poll-interval", "1"); err == nil {
			t.Fatal("expected rollback exit")
		}
		if got := mustRead(t, filepath.Join(dir, ".autoupdate-rejected")); !strings.Contains(got, "2.4.2") {
			t.Fatalf("expected 2.4.2 in .autoupdate-rejected, got %q", got)
		}
		if got := mustRead(t, filepath.Join(dir, ".autoupdate-pending-reports")); !strings.Contains(got, "rolled-back|2.4.2|") {
			t.Fatalf("expected queued rolled-back report, got %q", got)
		}

		// Next run: report endpoint works again; pending report is flushed, and 2.4.2 is NOT reinstalled.
		_ = os.Remove(logFile)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":5}`), 0o644)
		out, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--watch-bg", "0", "--poll-interval", "1")
		if err != nil {
			t.Fatalf("follow-up run failed: %v\n%s", err, out)
		}
		if got := mustRead(t, logFile); strings.Contains(got, "pull --quiet kura-green") || strings.Contains(got, "pull kura-green") {
			t.Fatalf("rejected version must not be pulled again:\n%s", got)
		}
		if got := mustRead(t, reportsFile); !strings.Contains(got, "--state rolled-back --version 2.4.2") {
			t.Fatalf("expected queued report flushed, got:\n%s", got)
		}
		if _, err := os.Stat(filepath.Join(dir, ".autoupdate-pending-reports")); !os.IsNotExist(err) {
			t.Fatal("expected .autoupdate-pending-reports removed after flush")
		}

		// With install_now: true, the rejection is lifted and installation proceeds.
		installNowJSON := strings.Replace(installJSON, `"changeover_allowed":true`, `"install_now":true,"changeover_allowed":true`, 1)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installNowJSON), 0o644)
		out, err = runScript(t, dir, bin, state, nil, "--dir", dir, "--watch-bg", "0", "--poll-interval", "1")
		if err != nil {
			t.Fatalf("install-now run failed: %v\n%s", err, out)
		}
		if _, err := os.Stat(filepath.Join(dir, ".autoupdate-rejected")); !os.IsNotExist(err) {
			t.Fatal("expected .autoupdate-rejected cleared after install succeeded")
		}
	})

	setupRunner := func(t *testing.T, extraEnv string) string {
		t.Helper()
		runnerDir := t.TempDir()
		rawRunner, err := os.ReadFile(runnerSrc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runnerDir, "compose.yaml"), rawRunner, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runnerDir, ".env"), []byte("KURA_VERSION=2.4.1\n"+extraEnv), 0o600); err != nil {
			t.Fatal(err)
		}
		return runnerDir
	}

	allowRunnerExit := func(t *testing.T, binDir string) {
		t.Helper()
		dockerPath := filepath.Join(binDir, "docker")
		rawDocker, _ := os.ReadFile(dockerPath)
		patched := strings.Replace(string(rawDocker),
			`cat "$state_dir/inspect_running" 2>/dev/null || printf 'true\n'`,
			`if printf '%s\n' "$*" | grep -Fq 'old-runner-cid'; then printf 'false\n'; else cat "$state_dir/inspect_running" 2>/dev/null || printf 'true\n'; fi`,
			1,
		)
		writeProgram(t, dockerPath, []byte(patched))
	}

	imageRmLines := func(log string) []string {
		var rms []string
		for _, line := range strings.Split(log, "\n") {
			if strings.HasPrefix(line, "image rm ") {
				rms = append(rms, line)
			}
		}
		return rms
	}

	t.Run("prunes old images while keeping two newest, stopped container image, other repos and proxy", func(t *testing.T) {
		dir := copyDeploy(t, false)
		runnerDir := setupRunner(t, "")
		state := t.TempDir()
		bin, logFile, _ := makeFakes(t, state)
		allowRunnerExit(t, bin)

		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
		_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte(
			"kura-blue\tcid-kura-blue\n"+
				"kura-green\tcid-kura-green\n"+
				"runner-alice\told-runner-cid\n"+
				"builder-alice\tcid-builder-alice\n"+
				"proxy-alice\tcid-proxy-alice\n",
		), 0o644)
		_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(
			"cid-kura-green\tsha256:k4\tghcr.io/emresimseeek/kura:2.4.2@sha256:kd4\n"+
				"cid-kura-blue\tsha256:k3\tghcr.io/emresimseeek/kura:2.4.1\n"+
				"cid-stopped-kura\tsha256:k1\tghcr.io/emresimseeek/kura:2.3.9\n"+
				"old-runner-cid\tsha256:r3\tghcr.io/emresimseeek/kura-runner:2.4.2\n"+
				"cid-builder-alice\tsha256:b3\tlocalhost:5000/org/kura-builder:2.4.2\n"+
				"cid-proxy-alice\tsha256:p3\tother.example/proxy:2.4.2\n",
		), 0o644)
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(
			"2026-12-28 05:00:00 +0000 UTC\tsha256:k4\tghcr.io/emresimseeek/kura\t2.4.2\tsha256:kd4\n"+
				"2026-12-28 05:00:00 +0000 UTC\tsha256:k4\tghcr.io/emresimseeek/kura\tlatest\tsha256:kd4\n"+
				"2026-12-27 05:00:00 +0000 UTC\tsha256:k3\tghcr.io/emresimseeek/kura\t2.4.1\tsha256:kd3\n"+
				"2026-12-26 05:00:00 +0000 UTC\tsha256:k2\tghcr.io/emresimseeek/kura\t<none>\tsha256:kd2\n"+
				"2026-12-25 05:00:00 +0000 UTC\tsha256:k1\tghcr.io/emresimseeek/kura\t2.3.9\tsha256:kd1\n"+
				"2026-12-24 05:00:00 +0000 UTC\tsha256:k0\tghcr.io/emresimseeek/kura\t2.3.8\tsha256:kd0\n"+
				"2026-12-28 05:00:00 +0000 UTC\tsha256:r3\tghcr.io/emresimseeek/kura-runner\t2.4.2\tsha256:rd3\n"+
				"2026-12-27 05:00:00 +0000 UTC\tsha256:r2\tghcr.io/emresimseeek/kura-runner\t2.4.1\tsha256:rd2\n"+
				"2026-12-26 05:00:00 +0000 UTC\tsha256:r1\tghcr.io/emresimseeek/kura-runner\t2.4.0\tsha256:rd1\n"+
				"2026-12-28 05:00:00 +0000 UTC\tsha256:b3\tlocalhost:5000/org/kura-builder\t2.4.2\tsha256:bd3\n"+
				"2026-12-27 05:00:00 +0000 UTC\tsha256:b2\tlocalhost:5000/org/kura-builder\t2.4.1\tsha256:bd2\n"+
				"2026-12-26 05:00:00 +0000 UTC\tsha256:b1\tlocalhost:5000/org/kura-builder\t2.4.0\tsha256:bd1\n"+
				"2026-12-28 05:00:00 +0000 UTC\tsha256:o3\tother.example/app\t1.2\tsha256:od3\n"+
				"2026-12-27 05:00:00 +0000 UTC\tsha256:o2\tother.example/app\t1.1\tsha256:od2\n"+
				"2026-12-26 05:00:00 +0000 UTC\tsha256:o1\tother.example/app\t1.0\tsha256:od1\n"+
				"2026-12-28 05:00:00 +0000 UTC\tsha256:p3\tother.example/proxy\t2.4.2\tsha256:pd3\n"+
				"2026-12-27 05:00:00 +0000 UTC\tsha256:p2\tother.example/proxy\t2.4.1\tsha256:pd2\n"+
				"2026-12-26 05:00:00 +0000 UTC\tsha256:p1\tother.example/proxy\t2.4.0\tsha256:pd1\n",
		), 0o644)

		out, err := runScript(t, dir, bin, state, nil,
			"--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice",
			"--watch-bg", "0", "--poll-interval", "1", "--runner-wait", "5",
		)
		if err != nil {
			t.Fatalf("autoupdate failed: %v\n%s", err, out)
		}
		if !strings.Contains(out, "images: removed 2, kept 3") || !strings.Contains(out, "images: removed 2, kept 4") {
			t.Fatalf("expected summary log lines for server (removed 2, kept 3) and runners (removed 2, kept 4), got:\n%s", out)
		}
		log := mustRead(t, logFile)
		for _, line := range strings.Split(log, "\n") {
			if strings.Contains(line, " prune") || strings.HasPrefix(line, "prune") {
				t.Fatalf("must never invoke docker prune:\n%s", line)
			}
		}
		rms := strings.Join(imageRmLines(log), "\n")
		for _, want := range []string{
			"image rm ghcr.io/emresimseeek/kura@sha256:kd2",
			"image rm ghcr.io/emresimseeek/kura:2.3.8",
			"image rm ghcr.io/emresimseeek/kura-runner:2.4.0",
			"image rm localhost:5000/org/kura-builder:2.4.0",
		} {
			if !strings.Contains(rms, want) {
				t.Fatalf("missing %q in image rm calls:\n%s", want, rms)
			}
		}
		if len(imageRmLines(log)) != 4 {
			t.Fatalf("expected exactly 4 image rm calls, got:\n%s", rms)
		}
		if strings.Contains(rms, " -f") || strings.Contains(rms, "--force") {
			t.Fatalf("must not pass force flag to image rm:\n%s", rms)
		}
		left := mustRead(t, filepath.Join(state, "images.tsv"))
		for _, keep := range []string{"sha256:k4", "sha256:k3", "sha256:k1", "sha256:r3", "sha256:r2", "sha256:b3", "sha256:b2", "sha256:o1", "sha256:p1"} {
			if !strings.Contains(left, keep) {
				t.Fatalf("expected %s to remain in images.tsv:\n%s", keep, left)
			}
		}
	})

	t.Run("failed removal and unreadable lists do not fail the update", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			env    []string
			wantRm bool
		}{
			{name: "image rm fails", env: []string{"FAKE_IMAGE_RM_FAIL=1"}, wantRm: true},
			{name: "image ls fails", env: []string{"FAKE_IMAGE_LS_FAIL=1"}},
			{name: "container inspect fails", env: []string{"FAKE_CONTAINER_INSPECT_FAIL=1"}},
			{name: "container inspect returns empty", env: []string{"FAKE_CONTAINER_INSPECT_EMPTY=1"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := copyDeploy(t, false)
				state := t.TempDir()
				bin, logFile, _ := makeFakes(t, state)
				_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
				_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
				_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte("cid-kura-green\tsha256:k3\tghcr.io/emresimseeek/kura:2.4.2\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(
					"2026-12-28 05:00:00 +0000 UTC\tsha256:k3\tghcr.io/emresimseeek/kura\t2.4.2\tsha256:kd3\n"+
						"2026-12-27 05:00:00 +0000 UTC\tsha256:k2\tghcr.io/emresimseeek/kura\t2.4.1\tsha256:kd2\n"+
						"2026-12-26 05:00:00 +0000 UTC\tsha256:k1\tghcr.io/emresimseeek/kura\t2.4.0\tsha256:kd1\n",
				), 0o644)

				out, err := runScript(t, dir, bin, state, tc.env, "--dir", dir, "--watch-bg", "0", "--poll-interval", "1")
				if err != nil {
					t.Fatalf("cleanup fault must not fail update: %v\n%s", err, out)
				}
				rms := imageRmLines(mustRead(t, logFile))
				if tc.wantRm && len(rms) != 1 {
					t.Fatalf("expected 1 failed image rm attempt, got %v", rms)
				}
				if !tc.wantRm && len(rms) != 0 {
					t.Fatalf("expected no image rm when list is unreadable, got %v", rms)
				}
			})
		}
	})

	t.Run("failed runner update still prunes server images", func(t *testing.T) {
		dir := copyDeploy(t, false)
		runnerDir := setupRunner(t, "")
		state := t.TempDir()
		bin, logFile, _ := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
		_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(
			"cid-kura-green\tsha256:k3\tghcr.io/emresimseeek/kura:2.4.2\n"+
				"old-runner-cid\tsha256:r3\tghcr.io/emresimseeek/kura-runner:2.4.1\n",
		), 0o644)
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(
			"2026-12-28 05:00:00 +0000 UTC\tsha256:k3\tghcr.io/emresimseeek/kura\t2.4.2\tsha256:kd3\n"+
				"2026-12-27 05:00:00 +0000 UTC\tsha256:k2\tghcr.io/emresimseeek/kura\t2.4.1\tsha256:kd2\n"+
				"2026-12-26 05:00:00 +0000 UTC\tsha256:k1\tghcr.io/emresimseeek/kura\t2.4.0\tsha256:kd1\n"+
				"2026-12-28 05:00:00 +0000 UTC\tsha256:r3\tghcr.io/emresimseeek/kura-runner\t2.4.1\tsha256:rd3\n"+
				"2026-12-27 05:00:00 +0000 UTC\tsha256:r2\tghcr.io/emresimseeek/kura-runner\t2.4.0\tsha256:rd2\n"+
				"2026-12-26 05:00:00 +0000 UTC\tsha256:r1\tghcr.io/emresimseeek/kura-runner\t2.3.9\tsha256:rd1\n",
		), 0o644)

		if _, err := runScript(t, dir, bin, state, []string{"FAKE_RUNNER_PULL_EXIT=1"},
			"--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice",
			"--watch-bg", "0", "--poll-interval", "1", "--runner-wait", "5",
		); err == nil {
			t.Fatal("expected failure when runner pull fails")
		}
		rms := strings.Join(imageRmLines(mustRead(t, logFile)), "\n")
		if !strings.Contains(rms, "image rm ghcr.io/emresimseeek/kura:2.4.0") {
			t.Fatalf("expected server image pruned before failed runner update:\n%s", rms)
		}
		if strings.Contains(rms, "kura-runner") {
			t.Fatalf("must not prune runner images after failed runner update:\n%s", rms)
		}
	})

	t.Run("low image disk space cleans first and refuses before backup when still short", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			bump    bool
			wantErr bool
		}{
			{name: "cleanup frees enough space", bump: true},
			{name: "still too little refuses before backup", wantErr: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := copyDeploy(t, false)
				dockerRoot := t.TempDir()
				state := t.TempDir()
				bin, logFile, reportsFile := makeFakes(t, state)
				_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
				_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
				_ = os.WriteFile(filepath.Join(state, "docker_root"), []byte(dockerRoot+"\n"), 0o644)
				dfLow := fmt.Sprintf("/var/lib/containerd=99999999\n%s=1572864\n", dockerRoot)
				_ = os.WriteFile(filepath.Join(state, "df_map"), []byte(dfLow), 0o644)
				if tc.bump {
					dfOK := fmt.Sprintf("/var/lib/containerd=99999999\n%s=4194304\n", dockerRoot)
					_ = os.WriteFile(filepath.Join(state, "rm_bump_df"), []byte(dfOK), 0o644)
				}
				_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte("cid-kura-blue\tsha256:k3\tghcr.io/emresimseeek/kura:2.4.1\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(
					"2026-12-28 05:00:00 +0000 UTC\tsha256:k3\tghcr.io/emresimseeek/kura\t2.4.1\tsha256:kd3\n"+
						"2026-12-27 05:00:00 +0000 UTC\tsha256:k2\tghcr.io/emresimseeek/kura\t2.4.0\tsha256:kd2\n"+
						"2026-12-26 05:00:00 +0000 UTC\tsha256:k1\tghcr.io/emresimseeek/kura\t2.3.9\tsha256:kd1\n",
				), 0o644)

				out, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--min-free-gb", "3", "--watch-bg", "0", "--poll-interval", "1")
				log := mustRead(t, logFile)
				if !strings.Contains(log, "image rm ghcr.io/emresimseeek/kura:2.3.9") {
					t.Fatalf("expected cleanup before re-checking space:\n%s", log)
				}
				if tc.wantErr {
					if err == nil {
						t.Fatalf("expected refusal when space remains low:\n%s", out)
					}
					if strings.Contains(log, "kura backup") || strings.Contains(log, "pull --quiet kura-green") {
						t.Fatalf("must refuse before backup and pull:\n%s", log)
					}
					if !strings.Contains(out, "1.5 GiB") || !strings.Contains(out, "need 3 GiB") || !strings.Contains(out, "--min-free-gb") {
						t.Fatalf("refusal must name free, needed, and help:\n%s", out)
					}
					if got := mustRead(t, reportsFile); !strings.Contains(got, "--state failed --version 2.4.2") || !strings.Contains(got, "1.5 GiB") {
						t.Fatalf("expected failed report with free space:\n%s", got)
					}
				} else if err != nil {
					t.Fatalf("expected update to proceed after cleanup freed space: %v\n%s", err, out)
				}
			})
		}
	})

	t.Run("custom KURA_BUILDER_IMAGE repository is skipped even when shared by runner", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			line string
		}{
			{name: "unquoted", line: "KURA_BUILDER_IMAGE=localhost:5000/custom/builder:2.4.2\n"},
			{name: "double quoted", line: "KURA_BUILDER_IMAGE=\"localhost:5000/custom/builder:2.4.2\"\n"},
			{name: "single quoted", line: "KURA_BUILDER_IMAGE='localhost:5000/custom/builder:2.4.2'\n"},
			{name: "untagged with comment", line: "KURA_BUILDER_IMAGE=localhost:5000/custom/builder # comment\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := copyDeploy(t, false)
				runnerDir := setupRunner(t, tc.line)
				state := t.TempDir()
				bin, logFile, _ := makeFakes(t, state)
				allowRunnerExit(t, bin)

				_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
				_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
				_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte(
					"kura-blue\tcid-kura-blue\n"+
						"kura-green\tcid-kura-green\n"+
						"runner-alice\told-runner-cid\n"+
						"builder-alice\tcid-builder-alice\n",
				), 0o644)
				_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(
					"cid-kura-green\tsha256:k3\tghcr.io/emresimseeek/kura:2.4.2\n"+
						"old-runner-cid\tsha256:c3\tlocalhost:5000/custom/builder:2.4.2\n"+
						"cid-builder-alice\tsha256:c3\tlocalhost:5000/custom/builder:2.4.2\n",
				), 0o644)
				_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(
					"2026-12-28 05:00:00 +0000 UTC\tsha256:k3\tghcr.io/emresimseeek/kura\t2.4.2\tsha256:kd3\n"+
						"2026-12-27 05:00:00 +0000 UTC\tsha256:k2\tghcr.io/emresimseeek/kura\t2.4.1\tsha256:kd2\n"+
						"2026-12-26 05:00:00 +0000 UTC\tsha256:k1\tghcr.io/emresimseeek/kura\t2.4.0\tsha256:kd1\n"+
						"2026-12-28 05:00:00 +0000 UTC\tsha256:c3\tlocalhost:5000/custom/builder\t2.4.2\tsha256:cd3\n"+
						"2026-12-27 05:00:00 +0000 UTC\tsha256:c2\tlocalhost:5000/custom/builder\t2.4.1\tsha256:cd2\n"+
						"2026-12-26 05:00:00 +0000 UTC\tsha256:c1\tlocalhost:5000/custom/builder\t2.4.0\tsha256:cd1\n",
				), 0o644)

				out, err := runScript(t, dir, bin, state, nil,
					"--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice",
					"--watch-bg", "0", "--poll-interval", "1", "--runner-wait", "5",
				)
				if err != nil {
					t.Fatalf("autoupdate failed: %v\n%s", err, out)
				}
				rms := strings.Join(imageRmLines(mustRead(t, logFile)), "\n")
				if !strings.Contains(rms, "image rm ghcr.io/emresimseeek/kura:2.4.0") {
					t.Fatalf("expected server image pruned:\n%s", rms)
				}
				if strings.Contains(rms, "localhost:5000/custom/builder") {
					t.Fatalf("custom builder repository must be skipped even when shared by runner:\n%s", rms)
				}
			})
		}
	})
}
