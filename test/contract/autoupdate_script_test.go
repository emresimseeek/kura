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

case "${1:-}" in
	info)
		d_root=$(cat "$state_dir/docker_root" 2>/dev/null || printf '/var/lib/docker')
		d_stat=$(cat "$state_dir/driver_status" 2>/dev/null || printf '[[driver-type overlay2]]')
		printf '%s|%s\n' "$d_root" "$d_stat"
		exit 0
		;;
	ps)
		if [ "${2:-}" = "-aq" ]; then
			if [ -f "$state_dir/containers.tsv" ]; then
				awk -F'\t' 'NF >= 1 && $1 != "" { print $1 }' "$state_dir/containers.tsv"
			fi
			exit 0
		fi
		exit 0
		;;
	image)
		sub=${2:-}
		shift 2 || true
		case "$sub" in
			ls)
				show_all=0
				while [ $# -gt 0 ]; do
					case "$1" in
						--all|-a) show_all=1; shift ;;
						--format|-f|--filter) [ $# -ge 2 ] && shift 2 || shift ;;
						--digests|--no-trunc) shift ;;
						*) shift ;;
					esac
				done
				if [ -f "$state_dir/images.tsv" ]; then
					awk -F'\t' -v all="$show_all" 'NF >= 4 && (all == 1 || ($3 != "" && $3 != "<none>")) { printf "%s\t%s\t%s\t%s\n", $1, $2, $3, $4 }' "$state_dir/images.tsv"
				fi
				exit 0
				;;
			inspect)
				fmt=""
				while [ $# -gt 0 ]; do
					case "$1" in
						--format|-f) fmt=$2; shift 2 ;;
						*) break ;;
					esac
				done
				[ -f "$state_dir/images.tsv" ] || exit 1
				found=0
				for img_ref in "$@"; do
					line=$(awk -F'\t' -v q="$img_ref" '
						$1 == q { print; exit }
						$2 ":" $3 == q { print; exit }
						$2 "@" $4 == q { print; exit }
						index(" " $7 " ", " " q " ") > 0 { print; exit }
						index(" " $8 " ", " " q " ") > 0 { print; exit }
					' "$state_dir/images.tsv")
					[ -n "$line" ] || continue
					found=1
					if printf '%s\n' "$fmt" | grep -Fq '.Size'; then
						printf '%s\n' "$line" | awk -F'\t' '{ print $6 }'
					elif printf '%s\n' "$fmt" | grep -Fq '.Created'; then
						printf '%s\n' "$line" | awk -F'\t' '{ printf "%s\t%s\t%s\t%s\n", $1, $5, $7, $8 }'
					elif printf '%s\n' "$fmt" | grep -Fq '.RepoDigests'; then
						printf '%s\n' "$line" | awk -F'\t' '{ print $8 }'
					fi
				done
				[ "$found" -eq 1 ] || exit 1
				exit 0
				;;
			rm)
				for a in "$@"; do
					case "$a" in
						-f|--force)
							printf 'fake docker refuses force image rm\n' >&2
							exit 99
							;;
					esac
				done
				rc=0
				for ref in "$@"; do
					if [ -n "${FAKE_IMAGE_RM_FAIL:-}" ] && { [ "$FAKE_IMAGE_RM_FAIL" = "all" ] || [ "$FAKE_IMAGE_RM_FAIL" = "$ref" ]; }; then
						printf 'simulated rm failure for %s\n' "$ref" >&2
						rc=1
						continue
					fi
					if [ -f "$state_dir/images.tsv" ]; then
						tmp="$state_dir/images.tsv.tmp"
						awk -F'\t' -v r="$ref" '
							$2 ":" $3 == r { next }
							$2 "@" $4 == r { next }
							{
								tags = ""
								nt = split($7, ts, /[ ]+/)
								kept_t = 0
								for (i = 1; i <= nt; i++) {
									if (ts[i] == "" || ts[i] == r) continue
									tags = (tags == "") ? ts[i] : tags " " ts[i]
									kept_t++
								}
								digs = ""
								nd = split($8, ds, /[ ]+/)
								kept_d = 0
								for (i = 1; i <= nd; i++) {
									if (ds[i] == "" || ds[i] == r) continue
									digs = (digs == "") ? ds[i] : digs " " ds[i]
									kept_d++
								}
								if (r == $2 ":" $3 || r == $2 "@" $4 || index(" " $7 " ", " " r " ") > 0 || index(" " $8 " ", " " r " ") > 0) {
									if (kept_t == 0 && kept_d == 0) next
									printf "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", $1, $2, $3, $4, $5, $6, tags, digs
									next
								}
								print
							}
						' "$state_dir/images.tsv" >"$tmp"
						mv "$tmp" "$state_dir/images.tsv"
					fi
					if [ -f "$state_dir/rm_frees_kb" ] && [ -f "$state_dir/df_map" ]; then
						add_kb=$(cat "$state_dir/rm_frees_kb")
						tmp="$state_dir/df_map.tmp"
						awk -F'=' -v add="$add_kb" 'NF==2 && $2 ~ /^[0-9]+$/ { printf "%s=%d\n", $1, $2 + add; next } { print }' "$state_dir/df_map" >"$tmp"
						mv "$tmp" "$state_dir/df_map"
					fi
				done
				exit "$rc"
				;;
			prune)
				printf 'fake docker refuses image prune\n' >&2
				exit 99
				;;
		esac
		exit 1
		;;
	system)
		printf 'fake docker refuses system command\n' >&2
		exit 99
		;;
	inspect)
		shift # inspect
		fmt=""
		while [ $# -gt 0 ]; do
			case "$1" in
				--type)
					shift 2
					;;
				--format|-f)
					fmt=$2
					shift 2
					;;
				*) break ;;
			esac
		done
		if printf '%s\n' "$fmt" | grep -Fq 'State.Running'; then
			if [ -f "$state_dir/containers.tsv" ] && [ $# -ge 1 ]; then
				found_run=$(awk -F'\t' -v cid="$1" '$1 == cid { print $3; exit }' "$state_dir/containers.tsv")
				if [ -n "$found_run" ]; then
					printf '%s\n' "$found_run"
					exit 0
				fi
			fi
			cat "$state_dir/inspect_running" 2>/dev/null || printf 'true\n'
		elif printf '%s\n' "$fmt" | grep -Fq 'RestartCount'; then
			cat "$state_dir/inspect_restarts" 2>/dev/null || printf '0\n'
		elif printf '%s\n' "$fmt" | grep -Fq '.Image'; then
			if [ "${FAKE_CONTAINER_INSPECT_FAIL:-0}" -ne 0 ]; then
				printf 'simulated inspect error\n' >&2
				exit "$FAKE_CONTAINER_INSPECT_FAIL"
			fi
			if [ -f "$state_dir/containers.tsv" ]; then
				for cid in "$@"; do
					awk -F'\t' -v c="$cid" '$1 == c { print $2; exit }' "$state_dir/containers.tsv"
				done
			else
				for cid in "$@"; do
					printf 'sha256:default-img-%s\n' "$cid"
				done
			fi
		elif printf '%s\n' "$fmt" | grep -Fq '.Created' && printf '%s\n' "$fmt" | grep -Fq '.Id'; then
			for cid in "$@"; do
				if printf '%s\n' "$cid" | grep -Fq 'old-'; then
					printf '2026-01-01T00:00:00Z %s\n' "$cid"
				else
					printf '2026-01-02T00:00:00Z %s\n' "$cid"
				fi
			done
		fi
		exit 0
		;;
	update)
		exit 0
		;;
	rm)
		shift
		if [ -f "$state_dir/containers.tsv" ]; then
			for cid in "$@"; do
				tmp="$state_dir/containers.tsv.tmp"
				awk -F'\t' -v c="$cid" '$1 != c { print }' "$state_dir/containers.tsv" >"$tmp"
				mv "$tmp" "$state_dir/containers.tsv"
			done
		fi
		exit 0
		;;
esac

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
	config)
		printf 'services:\n'
		if [ -n "$proj_dir" ] && [ -f "$proj_dir/compose.yaml" ]; then
			awk -v env_file="$proj_dir/.env" '
				function env_val(k,    line, v) {
					if (k in env) return env[k]
					return ""
				}
				BEGIN {
					while ((getline line < env_file) > 0) {
						sub(/\r$/, "", line)
						p = index(line, "=")
						if (p > 1) env[substr(line, 1, p - 1)] = substr(line, p + 1)
					}
					close(env_file)
					in_services = 0
					cur = ""
					anchor = ""
				}
				/^x-runner-common:/ { anchor = "runner"; next }
				/^x-builder-common:/ { anchor = "builder"; next }
				/^x-proxy-common:/ { anchor = "proxy"; next }
				/^[^ ]/ { in_services = ($0 ~ /^services:/); anchor = ""; cur = ""; next }
				anchor != "" && /^  image:/ {
					v = $0; sub(/^  image:[[:space:]]*/, "", v)
					if (anchor == "runner") r_img = v
					else if (anchor == "builder") b_img = v
					else if (anchor == "proxy") p_img = v
					next
				}
				!in_services { next }
				/^  [A-Za-z0-9_-]+:/ {
					cur = $0; sub(/^  /, "", cur); sub(/:.*/, "", cur)
					if (cur ~ /^runner-/ && r_img != "") svc_img[cur] = r_img
					else if (cur ~ /^builder-/ && b_img != "") svc_img[cur] = b_img
					else if (cur ~ /^proxy-/ && p_img != "") svc_img[cur] = p_img
					next
				}
				cur != "" && /^    image:/ {
					v = $0; sub(/^    image:[[:space:]]*/, "", v)
					svc_img[cur] = v
					next
				}
				END {
					for (s in svc_img) {
						img = svc_img[s]
						if (index(img, "${KURA_BUILDER_IMAGE:-") == 1) {
							if (env_val("KURA_BUILDER_IMAGE") != "") {
								img = env_val("KURA_BUILDER_IMAGE")
							} else {
								sub(/^\$\{KURA_BUILDER_IMAGE:-/, "", img)
								sub(/\}$/, "", img)
							}
						}
						sub(/:.*/, "", img)
						if (img != "") {
							printf "  %s:\n    image: %s:resolved\n", s, img
						}
					}
				}
			' "$proj_dir/compose.yaml"
		fi
		;;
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
		if [ -f "$state_dir/on_up.tsv" ]; then
			for a in "$@"; do
				case "$a" in
					-*) continue ;;
				esac
				line=$(awk -F'\t' -v s="$a" '$1 == s { print; exit }' "$state_dir/on_up.tsv")
				[ -n "$line" ] || continue
				new_cid=$(printf '%s\n' "$line" | awk -F'\t' '{ print $2 }')
				new_img=$(printf '%s\n' "$line" | awk -F'\t' '{ print $3 }')
				replace=$(printf '%s\n' "$line" | awk -F'\t' '{ print $4 }')
				if [ -f "$state_dir/svc_cids.tsv" ]; then
					tmp="$state_dir/svc_cids.tsv.tmp"
					if [ "$replace" = "replace" ]; then
						awk -F'\t' -v s="$a" '$1 != s { print }' "$state_dir/svc_cids.tsv" >"$tmp"
					else
						cat "$state_dir/svc_cids.tsv" >"$tmp"
					fi
					if ! awk -F'\t' -v s="$a" -v c="$new_cid" '$1 == s && $2 == c { found=1 } END { exit (found ? 0 : 1) }' "$tmp"; then
						printf '%s\t%s\n' "$a" "$new_cid" >>"$tmp"
					fi
					mv "$tmp" "$state_dir/svc_cids.tsv"
				fi
				if [ -f "$state_dir/containers.tsv" ]; then
					tmp="$state_dir/containers.tsv.tmp"
					if [ "$replace" = "replace" ]; then
						old_cids=$(awk -F'\t' -v s="$a" '$1 == s { print $2 }' "$state_dir/svc_cids.tsv.prev" 2>/dev/null || true)
						awk -F'\t' -v c="$new_cid" '$1 != c { print }' "$state_dir/containers.tsv" >"$tmp"
						if [ -f "$state_dir/replace_removes.tsv" ]; then
							rm_cid=$(awk -F'\t' -v s="$a" '$1 == s { print $2; exit }' "$state_dir/replace_removes.tsv")
							if [ -n "$rm_cid" ]; then
								awk -F'\t' -v rc="$rm_cid" '$1 != rc { print }' "$tmp" >"$tmp.2"
								mv "$tmp.2" "$tmp"
							fi
						fi
					else
						awk -F'\t' -v c="$new_cid" '$1 != c { print }' "$state_dir/containers.tsv" >"$tmp"
					fi
					printf '%s\t%s\ttrue\n' "$new_cid" "$new_img" >>"$tmp"
					mv "$tmp" "$state_dir/containers.tsv"
				fi
			done
		fi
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
path=""
for a in "$@"; do path=$a; done
if [ -n "$state_dir" ] && [ -f "$state_dir/df_map" ]; then
	val=$(awk -F'=' -v p="$path" 'NF==2 && $1 == p { print $2; exit }' "$state_dir/df_map")
	if [ -n "$val" ]; then
		if [ "$val" = "FAIL" ]; then
			exit 1
		fi
		printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n'
		printf '/dev/fake 100000000 50000000 %s 50%% %s\n' "$val" "$path"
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

	t.Run("removes unused old images while protecting current, previous, stopped, other repos, and continuing on rm error", func(t *testing.T) {
		dir := copyDeploy(t, false)
		runnerDir := t.TempDir()
		rawRunner, err := os.ReadFile(runnerSrc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runnerDir, "compose.yaml"), rawRunner, 0o644); err != nil {
			t.Fatal(err)
		}
		oldKuraDig := "sha256:" + strings.Repeat("1", 64)
		oldRunnerDig := "sha256:" + strings.Repeat("2", 64)
		oldBuilderDig := "sha256:" + strings.Repeat("3", 64)
		stoppedDig := "sha256:" + strings.Repeat("4", 64)
		pruneKuraDig := "sha256:" + strings.Repeat("5", 64)
		failKuraDig := "sha256:" + strings.Repeat("6", 64)
		tagKuraDig := "sha256:" + strings.Repeat("7", 64)
		sharedDig := "sha256:" + strings.Repeat("8", 64)
		pruneRunnerDig := "sha256:" + strings.Repeat("9", 64)
		pruneBuilderDig := "sha256:" + strings.Repeat("0", 64)

		id := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
		kRepo := "ghcr.io/emresimseeek/kura"
		rRepo := "ghcr.io/emresimseeek/kura-runner"
		bRepo := "ghcr.io/emresimseeek/kura-builder"

		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(fmt.Sprintf("KURA_BLUE_VERSION=2.4.1\nKURA_BLUE_DIGEST=@%s\nPOSTGRES_PASSWORD=supersecretpw\n", oldKuraDig)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runnerDir, ".env"), []byte(fmt.Sprintf("KURA_VERSION=2.4.1\nKURA_RUNNER_DIGEST=@%s\nKURA_BUILDER_DIGEST=@%s\n", oldRunnerDig, oldBuilderDig)), 0o600); err != nil {
			t.Fatal(err)
		}

		state := t.TempDir()
		bin, logFile, _ := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":100}`), 0o644)
		_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/var/lib/docker=50000000\n"), 0o644)

		images := strings.Join([]string{
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t60000000\t\t%s@%s", id("a"), kRepo, kuraDig, kRepo, kuraDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t60000000\t\t%s@%s", id("1"), kRepo, oldKuraDig, kRepo, oldKuraDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-26T00:00:00Z\t60000000\t\t%s@%s", id("4"), kRepo, stoppedDig, kRepo, stoppedDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t60000000\t\t%s@%s", id("5"), kRepo, pruneKuraDig, kRepo, pruneKuraDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-24T00:00:00Z\t60000000\t\t%s@%s", id("6"), kRepo, failKuraDig, kRepo, failKuraDig),
			fmt.Sprintf("%s\t%s\t2.3.7\t%s\t2026-12-23T00:00:00Z\t60000000\t%s:2.3.7\t%s@%s", id("7"), kRepo, tagKuraDig, kRepo, kRepo, tagKuraDig),
			fmt.Sprintf("%s\t%s\t2.3.6\t%s\t2026-12-22T00:00:00Z\t60000000\t%s:2.3.6 other/shared:1.0\t%s@%s", id("8"), kRepo, sharedDig, kRepo, kRepo, sharedDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t500000000\t\t%s@%s", id("b"), rRepo, runnerDig, rRepo, runnerDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t500000000\t\t%s@%s", id("2"), rRepo, oldRunnerDig, rRepo, oldRunnerDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-26T00:00:00Z\t500000000\t\t%s@%s", id("9"), rRepo, pruneRunnerDig, rRepo, pruneRunnerDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t200000000\t\t%s@%s", id("c"), bRepo, builderDig, bRepo, builderDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t200000000\t\t%s@%s", id("3"), bRepo, oldBuilderDig, bRepo, oldBuilderDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-26T00:00:00Z\t200000000\t\t%s@%s", id("0"), bRepo, pruneBuilderDig, bRepo, pruneBuilderDig),
			fmt.Sprintf("%s\t%s-extra\t1.0\t<none>\t2026-12-20T00:00:00Z\t50000000\t%s-extra:1.0\t", id("d"), kRepo, kRepo),
			fmt.Sprintf("%s\tpostgres\t18.7-alpine3.25\t<none>\t2026-12-20T00:00:00Z\t100000000\tpostgres:18.7-alpine3.25\t", id("e")),
			fmt.Sprintf("%s\tcaddy\t2.11.9-alpine\t<none>\t2026-12-20T00:00:00Z\t40000000\tcaddy:2.11.9-alpine\t", id("f")),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(images), 0o644)

		containers := strings.Join([]string{
			fmt.Sprintf("cid-kura-blue\t%s\ttrue", id("1")),
			fmt.Sprintf("cid-stopped-kura\t%s\tfalse", id("4")),
			fmt.Sprintf("cid-stopped-shared\t%s\tfalse", id("8")),
			fmt.Sprintf("old-runner-cid\t%s\tfalse", id("2")),
			fmt.Sprintf("cid-builder-alice\t%s\ttrue", id("3")),
			fmt.Sprintf("cid-proxy-alice\t%s\ttrue", id("3")),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(containers), 0o644)

		svcCids := strings.Join([]string{
			"kura-blue\tcid-kura-blue",
			"runner-alice\told-runner-cid",
			"builder-alice\tcid-builder-alice",
			"proxy-alice\tcid-proxy-alice",
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte(svcCids), 0o644)

		onUp := strings.Join([]string{
			fmt.Sprintf("kura-green\tcid-kura-green\t%s\treplace", id("a")),
			fmt.Sprintf("runner-alice\tnew-runner-cid\t%s\tadd", id("b")),
			fmt.Sprintf("builder-alice\tnew-builder-alice\t%s\treplace", id("c")),
			fmt.Sprintf("proxy-alice\tnew-proxy-alice\t%s\treplace", id("c")),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state, "on_up.tsv"), []byte(onUp), 0o644)
		_ = os.WriteFile(filepath.Join(state, "replace_removes.tsv"), []byte("builder-alice\tcid-builder-alice\nproxy-alice\tcid-proxy-alice\n"), 0o644)

		out, err := runScript(t, dir, bin, state,
			[]string{fmt.Sprintf("FAKE_IMAGE_RM_FAIL=%s@%s", kRepo, failKuraDig)},
			"--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice",
			"--watch-bg", "0", "--poll-interval", "1", "--runner-wait", "5",
		)
		if err != nil {
			t.Fatalf("update failed despite rm failure being non-fatal: %v\n%s", err, out)
		}
		if !strings.Contains(out, "could not remove old image") {
			t.Fatalf("expected warning for failed image removal, got:\n%s", out)
		}
		if !strings.Contains(out, "old image cleanup: removed 4, kept 9") {
			t.Fatalf("expected summary 'removed 4, kept 9', got:\n%s", out)
		}

		left := mustRead(t, filepath.Join(state, "images.tsv"))
		for _, mustKeep := range []string{
			kuraDig, oldKuraDig, stoppedDig, failKuraDig, sharedDig,
			runnerDig, oldRunnerDig,
			builderDig, oldBuilderDig,
			"kura-extra:1.0", "postgres:18.7-alpine3.25", "caddy:2.11.9-alpine",
		} {
			if !strings.Contains(left, mustKeep) {
				t.Fatalf("expected image %s to stay, remaining:\n%s", mustKeep, left)
			}
		}
		for _, mustGo := range []string{pruneKuraDig, tagKuraDig, pruneRunnerDig, pruneBuilderDig} {
			if strings.Contains(left, mustGo) {
				t.Fatalf("expected old image %s to be removed, remaining:\n%s", mustGo, left)
			}
		}
		rmLines := func(log string) string {
			var out []string
			for _, line := range strings.Split(log, "\n") {
				if strings.HasPrefix(line, "image rm ") {
					out = append(out, line)
				}
			}
			return strings.Join(out, "\n")
		}
		if rmLog := rmLines(mustRead(t, logFile)); strings.Contains(rmLog, "kura-extra") || strings.Contains(rmLog, "other/shared") || strings.Contains(rmLog, "postgres") || strings.Contains(rmLog, "caddy") {
			t.Fatalf("unrelated repo appeared in image rm commands:\n%s", rmLog)
		}
		recPath := filepath.Join(dir, ".autoupdate-images")
		info, err := os.Stat(recPath)
		if err != nil {
			t.Fatalf("expected .autoupdate-images record: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected .autoupdate-images mode 0600, got %o", info.Mode().Perm())
		}
		rec := mustRead(t, recPath)
		for _, want := range []string{
			"PREV_KURA_DIGEST=" + oldKuraDig,
			"PREV_RUNNER_DIGEST=" + oldRunnerDig,
			"PREV_BUILDER_DIGEST=" + oldBuilderDig,
		} {
			if !strings.Contains(rec, want) {
				t.Fatalf("expected %q in .autoupdate-images, got:\n%s", want, rec)
			}
		}
	})

	t.Run("keeps previous runner and builder images on resumed runner_update and old state file", func(t *testing.T) {
		id := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
		kRepo := "ghcr.io/emresimseeek/kura"
		rRepo := "ghcr.io/emresimseeek/kura-runner"
		bRepo := "ghcr.io/emresimseeek/kura-builder"
		oldKuraDig := id("1")
		oldRunnerDig := id("2")
		oldBuilderDig := id("3")
		pruneRunnerDig := id("9")
		pruneBuilderDig := id("0")
		pruneKuraDig := id("5")

		setupCase := func(t *testing.T, withOldFields bool, twoRunners bool) (string, string, string, string) {
			t.Helper()
			dir := copyDeploy(t, false)
			runnerDir := t.TempDir()
			rawRunner, err := os.ReadFile(runnerSrc)
			if err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(runnerDir, "compose.yaml"), rawRunner, 0o644)
			_ = os.WriteFile(filepath.Join(runnerDir, ".env"), []byte(fmt.Sprintf("KURA_VERSION=2.4.1\nKURA_RUNNER_DIGEST=@%s\nKURA_BUILDER_DIGEST=@%s\n", oldRunnerDig, oldBuilderDig)), 0o600)
			state := t.TempDir()
			bin, _, _ := makeFakes(t, state)
			_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-green\n"), 0o644)
			_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/var/lib/docker=50000000\n"), 0o644)

			images := strings.Join([]string{
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t60000000\t\t%s@%s", id("a"), kRepo, kuraDig, kRepo, kuraDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t60000000\t\t%s@%s", id("1"), kRepo, oldKuraDig, kRepo, oldKuraDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t60000000\t\t%s@%s", id("5"), kRepo, pruneKuraDig, kRepo, pruneKuraDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t500000000\t\t%s@%s", id("b"), rRepo, runnerDig, rRepo, runnerDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t500000000\t\t%s@%s", id("2"), rRepo, oldRunnerDig, rRepo, oldRunnerDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t500000000\t\t%s@%s", id("9"), rRepo, pruneRunnerDig, rRepo, pruneRunnerDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t200000000\t\t%s@%s", id("c"), bRepo, builderDig, bRepo, builderDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t200000000\t\t%s@%s", id("3"), bRepo, oldBuilderDig, bRepo, oldBuilderDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t200000000\t\t%s@%s", id("0"), bRepo, pruneBuilderDig, bRepo, pruneBuilderDig),
			}, "\n") + "\n"
			_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(images), 0o644)

			var cLines []string
			var sLines []string
			cLines = append(cLines, fmt.Sprintf("cid-kura-green\t%s\ttrue", id("a")))
			cLines = append(cLines, fmt.Sprintf("old-runner-cid\t%s\tfalse", id("2")))
			sLines = append(sLines, "runner-alice\told-runner-cid")
			if twoRunners {
				cLines = append(cLines, fmt.Sprintf("new-runner-cid\t%s\ttrue", id("b")))
				sLines = append(sLines, "runner-alice\tnew-runner-cid")
			}
			cLines = append(cLines, fmt.Sprintf("cid-builder-alice\t%s\ttrue", id("3")))
			cLines = append(cLines, fmt.Sprintf("cid-proxy-alice\t%s\ttrue", id("3")))
			sLines = append(sLines, "builder-alice\tcid-builder-alice", "proxy-alice\tcid-proxy-alice")
			_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(strings.Join(cLines, "\n")+"\n"), 0o644)
			_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte(strings.Join(sLines, "\n")+"\n"), 0o644)

			onUp := strings.Join([]string{
				fmt.Sprintf("runner-alice\tnew-runner-cid\t%s\tadd", id("b")),
				fmt.Sprintf("builder-alice\tnew-builder-alice\t%s\treplace", id("c")),
				fmt.Sprintf("proxy-alice\tnew-proxy-alice\t%s\treplace", id("c")),
			}, "\n") + "\n"
			_ = os.WriteFile(filepath.Join(state, "on_up.tsv"), []byte(onUp), 0o644)
			_ = os.WriteFile(filepath.Join(state, "replace_removes.tsv"), []byte("builder-alice\tcid-builder-alice\nproxy-alice\tcid-proxy-alice\n"), 0o644)

			saved := fmt.Sprintf(
				"PHASE=runner_update\nMODE=blue-green\nTARGET_VERSION=2.4.2\nTARGET_DIGEST=%s\nRUNNER_DIGEST=%s\nBUILDER_DIGEST=%s\nOLD_VERSION=2.4.1\nOLD_DIGEST=%s\nOLD_SLOT=blue\nNEW_SLOT=green\nNEW_CONTAINER_ID=cid-kura-green\nWATCH_UNTIL=0\nUNHEALTHY_STREAK=0\nRESTART_COUNT_BASE=0\nCHANGEOVER_ALLOWED=1\nNEEDS_APPROVAL=0\n",
				kuraDig, runnerDig, builderDig, oldKuraDig,
			)
			if withOldFields {
				saved += fmt.Sprintf(
					"OLD_SERVER_IMAGE_ID=%s\nOLD_RUNNER_DIGEST=%s\nOLD_RUNNER_IMAGE_IDS=%s\nOLD_BUILDER_DIGEST=%s\nOLD_BUILDER_IMAGE_IDS=%s\n",
					id("1"), oldRunnerDig, id("2"), oldBuilderDig, id("3"),
				)
			}
			_ = os.WriteFile(filepath.Join(dir, ".autoupdate-state"), []byte(saved), 0o600)
			return dir, runnerDir, bin, state
		}

		for _, tc := range []struct {
			name          string
			withOldFields bool
			twoRunners    bool
		}{
			{name: "resumed after scale=2 with saved old fields", withOldFields: true, twoRunners: true},
			{name: "resumed from old state file without old fields", withOldFields: false, twoRunners: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir, runnerDir, bin, state := setupCase(t, tc.withOldFields, tc.twoRunners)
				out, err := runScript(t, dir, bin, state, nil,
					"--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice",
					"--poll-interval", "1", "--runner-wait", "5",
				)
				if err != nil {
					t.Fatalf("runner_update resume failed: %v\n%s", err, out)
				}
				left := mustRead(t, filepath.Join(state, "images.tsv"))
				for _, mustKeep := range []string{kuraDig, oldKuraDig, runnerDig, oldRunnerDig, builderDig, oldBuilderDig} {
					if !strings.Contains(left, mustKeep) {
						t.Fatalf("expected %s kept, remaining:\n%s", mustKeep, left)
					}
				}
				for _, mustGo := range []string{pruneKuraDig, pruneRunnerDig, pruneBuilderDig} {
					if strings.Contains(left, mustGo) {
						t.Fatalf("expected %s removed, remaining:\n%s", mustGo, left)
					}
				}
			})
		}
	})

	t.Run("first run without record keeps running and newest other per fork repo and leaves custom builder alone", func(t *testing.T) {
		dir := copyDeploy(t, false)
		rawCompose, _ := os.ReadFile(filepath.Join(dir, "compose.yaml"))
		forkCompose := strings.ReplaceAll(string(rawCompose), "ghcr.io/emresimseeek/kura", "ghcr.io/myfork/kura")
		_ = os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(forkCompose), 0o644)

		runnerDir := t.TempDir()
		rawRunner, _ := os.ReadFile(runnerSrc)
		_ = os.WriteFile(filepath.Join(runnerDir, "compose.yaml"), rawRunner, 0o644)
		_ = os.WriteFile(filepath.Join(runnerDir, ".env"), []byte("KURA_VERSION=2.4.1\nKURA_BUILDER_IMAGE=myorg/my-builder:custom\n"), 0o600)

		id := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
		kRepo := "ghcr.io/myfork/kura"
		rRepo := "ghcr.io/emresimseeek/kura-runner"
		cRepo := "myorg/my-builder"

		state := t.TempDir()
		bin, logFile, _ := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":100}`), 0o644)
		// Force pre-pull prune (no .autoupdate-images file yet!) and free enough space after rm.
		_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/srv/docker=500000\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "docker_root"), []byte("/srv/docker\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "rm_frees_kb"), []byte("1000000\n"), 0o644)

		images := strings.Join([]string{
			fmt.Sprintf("%s\t%s\t2.4.1\t%s\t2026-12-27T12:00:00Z\t100000000\t%s:2.4.1\t%s@%s", id("1"), kRepo, id("1"), kRepo, kRepo, id("1")),
			fmt.Sprintf("%s\t%s\t2.4.0\t%s\t2026-12-26T12:00:00.100Z\t100000000\t%s:2.4.0\t%s@%s", id("4"), kRepo, id("4"), kRepo, kRepo, id("4")),
			fmt.Sprintf("%s\t%s\t2.3.9\t%s\t2026-12-26T12:00:00Z\t100000000\t%s:2.3.9\t%s@%s", id("5"), kRepo, id("5"), kRepo, kRepo, id("5")),
			fmt.Sprintf("%s\t%s\t2.4.1\t%s\t2026-12-27T12:00:00Z\t400000000\t%s:2.4.1\t%s@%s", id("2"), rRepo, id("2"), rRepo, rRepo, id("2")),
			fmt.Sprintf("%s\t%s\t2.4.0\t%s\t2026-12-26T12:00:00Z\t400000000\t%s:2.4.0\t%s@%s", id("8"), rRepo, id("8"), rRepo, rRepo, id("8")),
			fmt.Sprintf("%s\t%s\t2.3.9\t%s\t2026-12-25T12:00:00Z\t400000000\t%s:2.3.9\t%s@%s", id("9"), rRepo, id("9"), rRepo, rRepo, id("9")),
			fmt.Sprintf("%s\t%s\tcustom\t<none>\t2026-12-27T12:00:00Z\t900000000\t%s:custom\t", id("3"), cRepo, cRepo),
			fmt.Sprintf("%s\t%s\told\t<none>\t2026-12-20T12:00:00Z\t900000000\t%s:old\t", id("6"), cRepo, cRepo),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(images), 0o644)

		containers := strings.Join([]string{
			fmt.Sprintf("cid-kura-blue\t%s\ttrue", id("1")),
			fmt.Sprintf("old-runner-cid\t%s\tfalse", id("2")),
			fmt.Sprintf("cid-builder-alice\t%s\ttrue", id("3")),
			fmt.Sprintf("cid-proxy-alice\t%s\ttrue", id("3")),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(containers), 0o644)
		_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte("kura-blue\tcid-kura-blue\nrunner-alice\told-runner-cid\nbuilder-alice\tcid-builder-alice\nproxy-alice\tcid-proxy-alice\n"), 0o644)

		out, err := runScript(t, dir, bin, state, nil,
			"--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice",
			"--watch-bg", "0", "--poll-interval", "1", "--runner-wait", "5",
		)
		if err != nil {
			t.Fatalf("first run with low space failed: %v\n%s", err, out)
		}
		if !strings.Contains(out, "low free space on /srv/docker") || !strings.Contains(out, "continuing") {
			t.Fatalf("expected pre-pull prune to free space and continue, got:\n%s", out)
		}
		fullLog := mustRead(t, logFile)
		pullIdx := strings.Index(fullLog, " pull --quiet kura-green")
		if pullIdx < 0 {
			t.Fatalf("expected kura-green pull in docker log:\n%s", fullLog)
		}
		preLog := fullLog[:pullIdx]
		if !strings.Contains(preLog, "image rm "+kRepo+":2.3.9") || !strings.Contains(preLog, "image rm "+rRepo+":2.3.9") {
			t.Fatalf("expected pre-pull prune to remove 2.3.9 for both repos:\n%s", preLog)
		}
		if strings.Contains(preLog, ":2.4.0") || strings.Contains(preLog, ":2.4.1") {
			t.Fatalf("pre-pull prune without record must keep running (2.4.1) and newest other (2.4.0):\n%s", preLog)
		}
		left := mustRead(t, filepath.Join(state, "images.tsv"))
		for _, mustKeep := range []string{kRepo + ":2.4.1", rRepo + ":2.4.1", cRepo + ":custom", cRepo + ":old"} {
			if !strings.Contains(left, mustKeep) {
				t.Fatalf("expected %s kept, remaining:\n%s", mustKeep, left)
			}
		}
		for _, mustGo := range []string{kRepo + ":2.3.9", rRepo + ":2.3.9"} {
			if strings.Contains(left, mustGo) {
				t.Fatalf("expected %s removed, remaining:\n%s", mustGo, left)
			}
		}
		if strings.Contains(fullLog, "myorg/my-builder") {
			t.Fatalf("custom builder must never be touched:\n%s", fullLog)
		}
	})

	t.Run("refuses update before backup and pull when containerd store stays too full and keeps unpinned single old image", func(t *testing.T) {
		id := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
		kRepo := "ghcr.io/emresimseeek/kura"

		// Sub-case A: containerd store /var/lib/containerd stays full while /var/lib/docker has plenty of space.
		dir := copyDeploy(t, false)
		state := t.TempDir()
		bin, logFile, reportsFile := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "driver_status"), []byte("[[driver-type io.containerd.snapshotter.v1]]\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/var/lib/docker=90000000\n/var/lib/containerd=100000\n"), 0o644)
		images := strings.Join([]string{
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t100000000\t\t%s@%s", id("1"), kRepo, id("1"), kRepo, id("1")),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-26T00:00:00Z\t100000000\t\t%s@%s", id("2"), kRepo, id("2"), kRepo, id("2")),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t100000000\t\t%s@%s", id("3"), kRepo, id("3"), kRepo, id("3")),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(images), 0o644)
		_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(fmt.Sprintf("cid-kura-blue\t%s\ttrue\n", id("1"))), 0o644)
		_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte("kura-blue\tcid-kura-blue\n"), 0o644)

		out, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--watch-bg", "0", "--poll-interval", "1")
		if err == nil {
			t.Fatalf("expected refusal when /var/lib/containerd stays full:\n%s", out)
		}
		if !strings.Contains(out, "/var/lib/containerd") || !strings.Contains(out, "free on") || !strings.Contains(out, "need at least") || !strings.Contains(out, "docker image ls") {
			t.Fatalf("refusal missing required details:\n%s", out)
		}
		if log := mustRead(t, logFile); strings.Contains(log, "kura backup") || strings.Contains(log, " pull --quiet ") || strings.Contains(log, " pull kura") {
			t.Fatalf("must not back up or pull when image space check refuses:\n%s", log)
		}
		if rep := mustRead(t, reportsFile); !strings.Contains(rep, "--state failed --version 2.4.2") || !strings.Contains(rep, "/var/lib/containerd") {
			t.Fatalf("expected failed report with containerd path, got:\n%s", rep)
		}
		if left := mustRead(t, filepath.Join(state, "images.tsv")); strings.Contains(left, id("3")) || !strings.Contains(left, id("1")) || !strings.Contains(left, id("2")) {
			t.Fatalf("expected oldest image pruned while current and previous kept, remaining:\n%s", left)
		}

		// Sub-case B: unmeasurable containerd path warns and continues.
		dir2 := copyDeploy(t, true)
		state2 := t.TempDir()
		bin2, _, _ := makeFakes(t, state2)
		_ = os.WriteFile(filepath.Join(state2, "running"), []byte("kura\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "driver_status"), []byte("[[driver-type io.containerd.snapshotter.v1]]\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "df_map"), []byte("/var/lib/containerd=FAIL\n"), 0o644)
		// Unpinned single container: OLD_DIGEST empty; old image ID captured from running container before replace.
		images2 := strings.Join([]string{
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t60000000\t\t%s@%s", id("a"), kRepo, kuraDig, kRepo, kuraDig),
			fmt.Sprintf("%s\t%s\t2.4.1\t<none>\t2026-12-27T00:00:00Z\t60000000\t%s:2.4.1\t", id("1"), kRepo, kRepo),
			fmt.Sprintf("%s\t%s\t2.4.0\t<none>\t2026-12-26T00:00:00Z\t60000000\t%s:2.4.0\t", id("5"), kRepo, kRepo),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state2, "images.tsv"), []byte(images2), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "containers.tsv"), []byte(fmt.Sprintf("cid-kura\t%s\ttrue\n", id("1"))), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "svc_cids.tsv"), []byte("kura\tcid-kura\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "on_up.tsv"), []byte(fmt.Sprintf("kura\tcid-kura-new\t%s\treplace\n", id("a"))), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "replace_removes.tsv"), []byte("kura\tcid-kura\n"), 0o644)

		out2, err := runScript(t, dir2, bin2, state2, nil, "--dir", dir2, "--watch-single", "0", "--poll-interval", "1")
		if err != nil {
			t.Fatalf("unmeasurable space check must warn and continue, got: %v\n%s", err, out2)
		}
		if !strings.Contains(out2, "cannot measure free space on /var/lib/containerd") {
			t.Fatalf("expected warning about unmeasurable /var/lib/containerd, got:\n%s", out2)
		}
		left2 := mustRead(t, filepath.Join(state2, "images.tsv"))
		if !strings.Contains(left2, id("a")) || !strings.Contains(left2, id("1")) || strings.Contains(left2, id("5")) {
			t.Fatalf("expected unpinned old single image kept and older removed, remaining:\n%s", left2)
		}
	})

	t.Run("rollback and failed runner update remove no images", func(t *testing.T) {
		id := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
		kRepo := "ghcr.io/emresimseeek/kura"
		rRepo := "ghcr.io/emresimseeek/kura-runner"
		images := strings.Join([]string{
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t60000000\t\t%s@%s", id("a"), kRepo, kuraDig, kRepo, kuraDig),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t60000000\t\t%s@%s", id("1"), kRepo, id("1"), kRepo, id("1")),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t60000000\t\t%s@%s", id("5"), kRepo, id("5"), kRepo, id("5")),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t400000000\t\t%s@%s", id("2"), rRepo, id("2"), rRepo, id("2")),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t400000000\t\t%s@%s", id("9"), rRepo, id("9"), rRepo, id("9")),
		}, "\n") + "\n"

		// Sub-case A: rollback.
		dir := copyDeploy(t, false)
		state := t.TempDir()
		bin, logFile, _ := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":25,"total":50}`), 0o644)
		_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/var/lib/docker=50000000\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(images), 0o644)
		_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(fmt.Sprintf("cid-kura-blue\t%s\ttrue\n", id("1"))), 0o644)
		_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte("kura-blue\tcid-kura-blue\n"), 0o644)

		if _, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--watch-bg", "5", "--poll-interval", "1"); err == nil {
			t.Fatal("expected rollback exit")
		}
		if log := mustRead(t, logFile); strings.Contains(log, "image rm") {
			t.Fatalf("rollback must not remove images:\n%s", log)
		}
		if left := mustRead(t, filepath.Join(state, "images.tsv")); !strings.Contains(left, id("5")) || !strings.Contains(left, id("9")) {
			t.Fatalf("expected all images untouched on rollback:\n%s", left)
		}

		// Sub-case B: failed runner update.
		dir2 := copyDeploy(t, false)
		runnerDir := t.TempDir()
		rawRunner, _ := os.ReadFile(runnerSrc)
		_ = os.WriteFile(filepath.Join(runnerDir, "compose.yaml"), rawRunner, 0o644)
		_ = os.WriteFile(filepath.Join(runnerDir, ".env"), []byte("KURA_VERSION=2.4.1\n"), 0o600)
		state2 := t.TempDir()
		bin2, logFile2, _ := makeFakes(t, state2)
		_ = os.WriteFile(filepath.Join(state2, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "next.json"), []byte(installJSON), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "df_map"), []byte("/var/lib/docker=50000000\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "images.tsv"), []byte(images), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "containers.tsv"), []byte(fmt.Sprintf("cid-kura-blue\t%s\ttrue\nold-runner-cid\t%s\ttrue\n", id("1"), id("2"))), 0o644)
		_ = os.WriteFile(filepath.Join(state2, "svc_cids.tsv"), []byte("kura-blue\tcid-kura-blue\nrunner-alice\told-runner-cid\n"), 0o644)

		if _, err := runScript(t, dir2, bin2, state2, []string{"FAKE_RUNNER_PULL_EXIT=1"},
			"--dir", dir2, "--runner-dir", runnerDir, "--runner-services", "runner-alice",
			"--watch-bg", "0", "--poll-interval", "1", "--runner-wait", "5",
		); err == nil {
			t.Fatal("expected failure when runner pull fails")
		}
		if log := mustRead(t, logFile2); strings.Contains(log, "image rm") {
			t.Fatalf("failed runner update must not remove images:\n%s", log)
		}
		if left := mustRead(t, filepath.Join(state2, "images.tsv")); !strings.Contains(left, id("5")) || !strings.Contains(left, id("9")) {
			t.Fatalf("expected all images untouched on failed runner update:\n%s", left)
		}
	})

	t.Run("failed runner update records previous server image for next low-space update", func(t *testing.T) {
		id := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
		kRepo := "ghcr.io/emresimseeek/kura"
		rRepo := "ghcr.io/emresimseeek/kura-runner"
		d1, d2, d3, d4 := id("1"), id("2"), id("3"), id("4")
		rd1, rd2 := id("b"), id("d")

		dir := copyDeploy(t, true)
		runnerDir := t.TempDir()
		rawRunner, err := os.ReadFile(runnerSrc)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(runnerDir, "compose.yaml"), rawRunner, 0o644)
		_ = os.WriteFile(filepath.Join(dir, ".env"), []byte(fmt.Sprintf("KURA_VERSION=2.5.1\nKURA_DIGEST=@%s\n", d1)), 0o600)
		_ = os.WriteFile(filepath.Join(runnerDir, ".env"), []byte(fmt.Sprintf("KURA_VERSION=2.5.1\nKURA_RUNNER_DIGEST=@%s\n", rd1)), 0o600)

		state := t.TempDir()
		bin, logFile, _ := makeFakes(t, state)
		_ = os.WriteFile(filepath.Join(state, "running"), []byte("kura\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
		_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/var/lib/docker=50000000\n"), 0o644)

		images := strings.Join([]string{
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t100000000\t\t%s@%s", d1, kRepo, d1, kRepo, d1),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-26T00:00:00Z\t100000000\t\t%s@%s", d2, kRepo, d2, kRepo, d2),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-26T00:00:00Z\t100000000\t\t%s@%s", rd1, rRepo, rd1, rRepo, rd1),
			fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t100000000\t\t%s@%s", rd2, rRepo, rd2, rRepo, rd2),
		}, "\n") + "\n"
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(images), 0o644)
		_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(fmt.Sprintf("cid-kura\t%s\ttrue\nold-runner-cid\t%s\tfalse\n", d1, rd1)), 0o644)
		_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte("kura\tcid-kura\nrunner-alice\told-runner-cid\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "replace_removes.tsv"), []byte("kura\tcid-kura\n"), 0o644)

		// Run 1: 2.5.1 -> 2.5.2 succeeds; records previous server digest d1.
		next1 := fmt.Sprintf(`{"action":"install","version":"2.5.2","running_version":"2.5.1","images":{"kura":"%s","kura-runner":"%s"},"needs_approval":false,"min_changeover_version":"2.4.0","changeover_allowed":true}`, d2, rd2)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(next1), 0o644)
		_ = os.WriteFile(filepath.Join(state, "on_up.tsv"), []byte(fmt.Sprintf("kura\tcid-kura-2\t%s\treplace\nrunner-alice\tnew-runner-cid\t%s\tadd\n", d2, rd2)), 0o644)
		if out, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice", "--watch-single", "0", "--poll-interval", "1", "--runner-wait", "5"); err != nil {
			t.Fatalf("2.5.1 -> 2.5.2 failed: %v\n%s", err, out)
		}
		if rec := mustRead(t, filepath.Join(dir, ".autoupdate-images")); !strings.Contains(rec, "PREV_KURA_DIGEST="+d1) {
			t.Fatalf("expected PREV_KURA_DIGEST=%s after first update, got:\n%s", d1, rec)
		}

		// Run 2: 2.5.2 -> 2.5.3 installs server but runner pull fails; must still record d2 as previous server image.
		_ = os.Remove(logFile)
		curImages := mustRead(t, filepath.Join(state, "images.tsv"))
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(curImages+fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t100000000\t\t%s@%s\n", d3, kRepo, d3, kRepo, d3)), 0o644)
		next2 := fmt.Sprintf(`{"action":"install","version":"2.5.3","running_version":"2.5.2","images":{"kura":"%s","kura-runner":"%s"},"needs_approval":false,"min_changeover_version":"2.4.0","changeover_allowed":true}`, d3, rd2)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(next2), 0o644)
		_ = os.WriteFile(filepath.Join(state, "on_up.tsv"), []byte(fmt.Sprintf("kura\tcid-kura-3\t%s\treplace\n", d3)), 0o644)
		_ = os.WriteFile(filepath.Join(state, "replace_removes.tsv"), []byte("kura\tcid-kura-2\n"), 0o644)
		if _, err := runScript(t, dir, bin, state, []string{"FAKE_RUNNER_PULL_EXIT=1"}, "--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice", "--watch-single", "0", "--poll-interval", "1", "--runner-wait", "5"); err == nil {
			t.Fatal("expected failure when runner pull fails on 2.5.3")
		}
		if log := mustRead(t, logFile); strings.Contains(log, "image rm ") {
			t.Fatalf("failed runner update must not remove images:\n%s", log)
		}
		if rec := mustRead(t, filepath.Join(dir, ".autoupdate-images")); !strings.Contains(rec, "PREV_KURA_DIGEST="+d2) || !strings.Contains(rec, "PREV_RUNNER_DIGEST="+rd1) {
			t.Fatalf("expected PREV_KURA_DIGEST=%s and preserved PREV_RUNNER_DIGEST=%s, got:\n%s", d2, rd1, rec)
		}

		// Run 3: 2.5.3 -> 2.5.4 with low space removes d1 and keeps d2 (previous) and d3 (running).
		_ = os.Remove(logFile)
		curImages = mustRead(t, filepath.Join(state, "images.tsv"))
		_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(curImages+fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t100000000\t\t%s@%s\n", d4, kRepo, d4, kRepo, d4)), 0o644)
		curContainers := mustRead(t, filepath.Join(state, "containers.tsv"))
		_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(strings.ReplaceAll(curContainers, "new-runner-cid\t"+rd2+"\ttrue", "new-runner-cid\t"+rd2+"\tfalse")), 0o644)
		_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte("kura\tcid-kura-3\nrunner-alice\tnew-runner-cid\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/var/lib/docker=150000\n"), 0o644)
		_ = os.WriteFile(filepath.Join(state, "rm_frees_kb"), []byte("500000\n"), 0o644)
		next3 := fmt.Sprintf(`{"action":"install","version":"2.5.4","running_version":"2.5.3","images":{"kura":"%s","kura-runner":"%s"},"needs_approval":false,"min_changeover_version":"2.4.0","changeover_allowed":true}`, d4, rd2)
		_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(next3), 0o644)
		_ = os.WriteFile(filepath.Join(state, "on_up.tsv"), []byte(fmt.Sprintf("kura\tcid-kura-4\t%s\treplace\n", d4)), 0o644)
		_ = os.WriteFile(filepath.Join(state, "replace_removes.tsv"), []byte("kura\tcid-kura-3\n"), 0o644)
		out, err := runScript(t, dir, bin, state, nil, "--dir", dir, "--runner-dir", runnerDir, "--runner-services", "runner-alice", "--watch-single", "0", "--poll-interval", "1", "--runner-wait", "5")
		if err != nil {
			t.Fatalf("2.5.3 -> 2.5.4 low-space update failed: %v\n%s", err, out)
		}
		fullLog := mustRead(t, logFile)
		pullIdx := strings.Index(fullLog, " pull --quiet kura")
		if pullIdx < 0 {
			t.Fatalf("expected kura pull in docker log:\n%s", fullLog)
		}
		preLog := fullLog[:pullIdx]
		var preRM []string
		for _, line := range strings.Split(preLog, "\n") {
			if strings.HasPrefix(line, "image rm ") {
				preRM = append(preRM, line)
			}
		}
		preRMLog := strings.Join(preRM, "\n")
		if !strings.Contains(preRMLog, "image rm "+kRepo+"@"+d1) {
			t.Fatalf("expected pre-pull cleanup to remove %s:\n%s", d1, preRMLog)
		}
		if strings.Contains(preRMLog, d2) || strings.Contains(preRMLog, d3) {
			t.Fatalf("pre-pull cleanup must keep previous (%s) and running (%s):\n%s", d2, d3, preRMLog)
		}
	})

	t.Run("empty runner compose repos and failed container inspect never fail cleanup", func(t *testing.T) {
		id := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
		kRepo := "ghcr.io/emresimseeek/kura"
		oldKuraDig := id("1")
		pruneKuraDig := id("5")

		// Sub-case A: runner service with only build: (no image:) leaves runner_managed_repos empty,
		// and KURA_BUILDER_IMAGE matches the runner image repo in the second check.
		for _, tc := range []struct {
			name          string
			runnerCompose string
			runnerEnv     string
			runnerSvc     string
		}{
			{
				name:          "build-only runner service",
				runnerCompose: "services:\n  runner-alice:\n    build: .\n",
				runnerEnv:     "KURA_VERSION=2.4.1\n",
				runnerSvc:     "runner-alice",
			},
			{
				name:          "custom builder matches runner repo",
				runnerCompose: "services:\n  runner-alice:\n    image: myorg/same:2.4.1\n",
				runnerEnv:     "KURA_VERSION=2.4.1\nKURA_BUILDER_IMAGE=myorg/same:custom\n",
				runnerSvc:     "runner-alice",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := copyDeploy(t, false)
				runnerDir := t.TempDir()
				_ = os.WriteFile(filepath.Join(runnerDir, "compose.yaml"), []byte(tc.runnerCompose), 0o644)
				_ = os.WriteFile(filepath.Join(runnerDir, ".env"), []byte(tc.runnerEnv), 0o600)
				_ = os.WriteFile(filepath.Join(dir, ".env"), []byte(fmt.Sprintf("KURA_BLUE_VERSION=2.4.1\nKURA_BLUE_DIGEST=@%s\n", oldKuraDig)), 0o600)

				state := t.TempDir()
				bin, _, _ := makeFakes(t, state)
				_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
				_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
				_ = os.WriteFile(filepath.Join(state, "inspect_running"), []byte("false\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/var/lib/docker=50000000\n"), 0o644)
				images := strings.Join([]string{
					fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t60000000\t\t%s@%s", id("a"), kRepo, kuraDig, kRepo, kuraDig),
					fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t60000000\t\t%s@%s", id("1"), kRepo, oldKuraDig, kRepo, oldKuraDig),
					fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t60000000\t\t%s@%s", id("5"), kRepo, pruneKuraDig, kRepo, pruneKuraDig),
				}, "\n") + "\n"
				_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(images), 0o644)
				_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(fmt.Sprintf("cid-kura-blue\t%s\ttrue\nold-runner-cid\t%s\tfalse\n", id("1"), id("9"))), 0o644)
				_ = os.WriteFile(filepath.Join(state, "svc_cids.tsv"), []byte("kura-blue\tcid-kura-blue\nrunner-alice\told-runner-cid\n"), 0o644)
				_ = os.WriteFile(filepath.Join(state, "on_up.tsv"), []byte(fmt.Sprintf("kura-green\tcid-kura-green\t%s\treplace\n", id("a"))), 0o644)

				out, err := runScript(t, dir, bin, state, nil,
					"--dir", dir, "--runner-dir", runnerDir, "--runner-services", tc.runnerSvc,
					"--watch-bg", "0", "--poll-interval", "1", "--runner-wait", "5",
				)
				if err != nil {
					t.Fatalf("update failed on %s: %v\n%s", tc.name, err, out)
				}
				if _, err := os.Stat(filepath.Join(dir, ".autoupdate-state")); !os.IsNotExist(err) {
					t.Fatalf("expected .autoupdate-state removed after healthy update")
				}
				if left := mustRead(t, filepath.Join(state, "images.tsv")); strings.Contains(left, pruneKuraDig) || !strings.Contains(left, oldKuraDig) || !strings.Contains(left, kuraDig) {
					t.Fatalf("expected old kura image pruned while current and previous kept, remaining:\n%s", left)
				}
			})
		}

		// Sub-case B: docker ps lists containers but docker inspect fails for all of them.
		t.Run("container inspect failure skips cleanup", func(t *testing.T) {
			dir := copyDeploy(t, false)
			_ = os.WriteFile(filepath.Join(dir, ".env"), []byte(fmt.Sprintf("KURA_BLUE_VERSION=2.4.1\nKURA_BLUE_DIGEST=@%s\n", oldKuraDig)), 0o600)
			state := t.TempDir()
			bin, logFile, _ := makeFakes(t, state)
			_ = os.WriteFile(filepath.Join(state, "running"), []byte("proxy\ndb\nkura-blue\n"), 0o644)
			_ = os.WriteFile(filepath.Join(state, "next.json"), []byte(installJSON), 0o644)
			_ = os.WriteFile(filepath.Join(state, "health.json"), []byte(`{"ready":true,"window_seconds":600,"errors":0,"total":10}`), 0o644)
			_ = os.WriteFile(filepath.Join(state, "df_map"), []byte("/var/lib/docker=50000000\n"), 0o644)
			images := strings.Join([]string{
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-28T00:00:00Z\t60000000\t\t%s@%s", id("a"), kRepo, kuraDig, kRepo, kuraDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-27T00:00:00Z\t60000000\t\t%s@%s", id("1"), kRepo, oldKuraDig, kRepo, oldKuraDig),
				fmt.Sprintf("%s\t%s\t<none>\t%s\t2026-12-25T00:00:00Z\t60000000\t\t%s@%s", id("5"), kRepo, pruneKuraDig, kRepo, pruneKuraDig),
			}, "\n") + "\n"
			_ = os.WriteFile(filepath.Join(state, "images.tsv"), []byte(images), 0o644)
			_ = os.WriteFile(filepath.Join(state, "containers.tsv"), []byte(fmt.Sprintf("cid-kura-blue\t%s\ttrue\ncid-stopped\t%s\tfalse\n", id("1"), pruneKuraDig)), 0o644)

			out, err := runScript(t, dir, bin, state, []string{"FAKE_CONTAINER_INSPECT_FAIL=1"}, "--dir", dir, "--watch-bg", "0", "--poll-interval", "1")
			if err != nil {
				t.Fatalf("update failed when container inspect failed: %v\n%s", err, out)
			}
			if !strings.Contains(out, "cannot list container images; skipping old image cleanup") {
				t.Fatalf("expected warning skipping cleanup, got:\n%s", out)
			}
			if log := mustRead(t, logFile); strings.Contains(log, "image rm ") {
				t.Fatalf("must not remove images when container inspect failed:\n%s", log)
			}
			if left := mustRead(t, filepath.Join(state, "images.tsv")); !strings.Contains(left, pruneKuraDig) {
				t.Fatalf("expected all images kept when container inspect failed:\n%s", left)
			}
		})
	})
}
