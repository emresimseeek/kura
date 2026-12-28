#!/bin/sh
# Runs signed Kura updates from the host using Docker Compose. Kura itself
# never receives access to Docker.
#
# Cron example (runs every 5 minutes; flock prevents overlap):
#   */5 * * * * /srv/kura/autoupdate.sh --dir /srv/kura >>/var/log/kura-autoupdate.log 2>&1
#
# Options:
#   --dir PATH                Directory holding compose.yaml and .env (default: script dir)
#   --mode auto|blue-green|single
#                             Deployment layout (default: auto)
#   --backup-dir PATH         Host folder for backups made before updating (default: DIR/autoupdate-backups)
#   --runner-dir PATH         Optional folder holding runner/compose.yaml to update after Kura
#   --runner-services "LIST"  Optional space-separated runner service names (default: auto-detect runner-*)
#   --upstream-file PATH      Passed through to changeover.sh
#   --caddy-reload CMD        Passed through to changeover.sh
#   --blue-upstream ADDR      Passed through to changeover.sh
#   --green-upstream ADDR     Passed through to changeover.sh
#   --timeout SECONDS         Readiness wait limit (default: 120)
#   --watch-bg SECONDS        Watch time after blue-green switch (default: 1800)
#   --watch-single SECONDS    Watch time after single-container start (default: 300)
#   --poll-interval SECONDS   Health check interval while watching (default: 15)
#   --runner-wait SECONDS     Max wait for a finishing runner to exit (default: 7800)
#   --min-free-gb GB          Min free GiB for Docker images before backing up (default: 3)
#   -h, --help                Show this help text
set -eu

usage() {
	sed -n '2,25p' "$0" | sed 's/^# \{0,1\}//'
}

log() {
	printf 'autoupdate: %s\n' "$*"
}

warn() {
	printf 'autoupdate: %s\n' "$*" >&2
}

die() {
	warn "$*"
	exit 1
}

dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
mode="auto"
backup_dir=""
runner_dir=""
runner_services=""
upstream_file=""
caddy_reload=""
blue_upstream=""
green_upstream=""
timeout=120
watch_bg=1800
watch_single=300
poll_interval=15
runner_wait=7800
min_free_gb=3

while [ $# -gt 0 ]; do
	case "$1" in
		--dir) [ $# -ge 2 ] || die "--dir needs a path"; dir=$2; shift 2 ;;
		--mode) [ $# -ge 2 ] || die "--mode needs auto, blue-green, or single"; mode=$2; shift 2 ;;
		--backup-dir) [ $# -ge 2 ] || die "--backup-dir needs a path"; backup_dir=$2; shift 2 ;;
		--runner-dir) [ $# -ge 2 ] || die "--runner-dir needs a path"; runner_dir=$2; shift 2 ;;
		--runner-services) [ $# -ge 2 ] || die "--runner-services needs a list"; runner_services=$2; shift 2 ;;
		--upstream-file) [ $# -ge 2 ] || die "--upstream-file needs a path"; upstream_file=$2; shift 2 ;;
		--caddy-reload) [ $# -ge 2 ] || die "--caddy-reload needs a command"; caddy_reload=$2; shift 2 ;;
		--blue-upstream) [ $# -ge 2 ] || die "--blue-upstream needs host:port"; blue_upstream=$2; shift 2 ;;
		--green-upstream) [ $# -ge 2 ] || die "--green-upstream needs host:port"; green_upstream=$2; shift 2 ;;
		--timeout) [ $# -ge 2 ] || die "--timeout needs seconds"; timeout=$2; shift 2 ;;
		--watch-bg) [ $# -ge 2 ] || die "--watch-bg needs seconds"; watch_bg=$2; shift 2 ;;
		--watch-single) [ $# -ge 2 ] || die "--watch-single needs seconds"; watch_single=$2; shift 2 ;;
		--poll-interval) [ $# -ge 2 ] || die "--poll-interval needs seconds"; poll_interval=$2; shift 2 ;;
		--runner-wait) [ $# -ge 2 ] || die "--runner-wait needs seconds"; runner_wait=$2; shift 2 ;;
		--min-free-gb) [ $# -ge 2 ] || die "--min-free-gb needs gigabytes"; min_free_gb=$2; shift 2 ;;
		-h|--help) usage; exit 0 ;;
		*) die "unknown option: $1 (see --help)" ;;
	esac
done

for num in "$timeout" "$watch_bg" "$watch_single" "$poll_interval" "$runner_wait"; do
	case "$num" in
		''|*[!0-9]*) die "time values must be non-negative integers" ;;
	esac
done
case "$min_free_gb" in
	''|*[!0-9]*) die "--min-free-gb must be a non-negative integer" ;;
esac
[ "$timeout" -gt 0 ] || die "--timeout must be positive"
[ "$poll_interval" -gt 0 ] || die "--poll-interval must be positive"
case "$mode" in
	auto|blue-green|single) ;;
	*) die "--mode must be auto, blue-green, or single" ;;
esac

compose_file="$dir/compose.yaml"
[ -f "$compose_file" ] || die "missing $compose_file"
[ -n "$backup_dir" ] || backup_dir="$dir/autoupdate-backups"
state_file="$dir/.autoupdate-state"
rejected_file="$dir/.autoupdate-rejected"
pending_reports_file="$dir/.autoupdate-pending-reports"
script_sums_file="$dir/.autoupdate-script-sums"
lock_path="$dir/.autoupdate.lock"
tmp_state=""
tmp_env=""
tmp_aux=""
tmp_scripts_dir=""
have_mkdir_lock=0

cleanup() {
	[ -n "$tmp_state" ] && rm -f "$tmp_state" 2>/dev/null || :
	[ -n "$tmp_env" ] && rm -f "$tmp_env" 2>/dev/null || :
	[ -n "$tmp_aux" ] && rm -f "$tmp_aux" 2>/dev/null || :
	[ -n "$tmp_scripts_dir" ] && rm -rf "$tmp_scripts_dir" 2>/dev/null || :
	if [ "$have_mkdir_lock" -eq 1 ]; then
		rm -f "$lock_path/pid" 2>/dev/null || :
		rmdir "$lock_path" 2>/dev/null || :
	fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Acquire an exclusive lock so only one instance runs at a time.
if command -v flock >/dev/null 2>&1; then
	exec 9>"$lock_path"
	if ! flock -n 9; then
		exit 0
	fi
else
	if ! mkdir "$lock_path" 2>/dev/null; then
		if [ -f "$lock_path/pid" ]; then
			old_pid=$(cat "$lock_path/pid" 2>/dev/null || true)
			case "$old_pid" in
				''|*[!0-9]*) ;;
				*)
					if ! kill -0 "$old_pid" 2>/dev/null; then
						rm -f "$lock_path/pid" 2>/dev/null || :
						rmdir "$lock_path" 2>/dev/null || :
						mkdir "$lock_path" 2>/dev/null || exit 0
					else
						exit 0
					fi
					;;
			esac
		else
			exit 0
		fi
	fi
	printf '%s\n' "$$" >"$lock_path/pid"
	have_mkdir_lock=1
fi

# Compose reads an override file by itself only as long as nobody names one with -f.
compose_in() {
	in_dir=$1
	shift
	for in_file in "$in_dir/compose.override.yaml" "$in_dir/compose.override.yml"; do
		if [ -f "$in_file" ]; then
			docker compose --project-directory "$in_dir" -f "$in_dir/compose.yaml" -f "$in_file" "$@"
			return
		fi
	done
	docker compose --project-directory "$in_dir" -f "$in_dir/compose.yaml" "$@"
}

# Without a terminal (journal, cron), keep pull progress quiet; errors still go to stderr.
pull_in() {
	in_dir=$1
	shift
	if [ -t 2 ]; then
		compose_in "$in_dir" pull "$@"
	else
		compose_in "$in_dir" pull --quiet "$@"
	fi
}

# with_env NAME=VALUE ... -- COMMAND runs a function of this script with these settings.
with_env() (
	while [ "$1" != "--" ]; do
		export "$1"
		shift
	done
	shift
	"$@"
)

compose() {
	compose_in "$dir" "$@"
}

runner_compose() {
	compose_in "$runner_dir" "$@"
}

is_running() {
	svc=$1
	shift
	running=$(compose "$@" ps --status running --services 2>/dev/null) || return 1
	printf '%s\n' "$running" | grep -Fxq "$svc"
}

detect_mode() {
	if [ "$mode" != "auto" ]; then
		printf '%s\n' "$mode"
		return 0
	fi
	if grep -Eq '^[[:space:]]+kura-blue:' "$compose_file" && grep -Eq '^[[:space:]]+kura-green:' "$compose_file"; then
		printf 'blue-green\n'
	else
		printf 'single\n'
	fi
}

upstream_path() {
	if [ -n "$upstream_file" ]; then
		printf '%s\n' "$upstream_file"
	else
		printf '%s/caddy/upstream.caddy\n' "$dir"
	fi
}

active_bg_slot() {
	up=$(upstream_path)
	[ -f "$up" ] || return 1
	blue_addr=${blue_upstream:-kura-blue:8080}
	green_addr=${green_upstream:-kura-green:8080}
	blue_re=$(printf '%s' "$blue_addr" | sed 's/[][\\.^$*+?(){}|]/\\&/g')
	green_re=$(printf '%s' "$green_addr" | sed 's/[][\\.^$*+?(){}|]/\\&/g')
	bh=$(grep -Ec "^[[:space:]]*(reverse_proxy|to)[[:space:]]+${blue_re}([[:space:]{]|$)" "$up" || true)
	gh=$(grep -Ec "^[[:space:]]*(reverse_proxy|to)[[:space:]]+${green_re}([[:space:]{]|$)" "$up" || true)
	if [ "$bh" -eq 1 ] && [ "$gh" -eq 0 ]; then
		printf 'blue\n'
	elif [ "$gh" -eq 1 ] && [ "$bh" -eq 0 ]; then
		printf 'green\n'
	else
		return 1
	fi
}

json_str() {
	json=$1
	key=$2
	printf '%s\n' "$json" | sed -n "s/.*\"${key}\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" | head -n 1
}

json_bool() {
	json=$1
	key=$2
	if printf '%s\n' "$json" | grep -Eq "\"${key}\"[[:space:]]*:[[:space:]]*true([^a-zA-Z0-9_]|$)"; then
		printf 'true\n'
	else
		printf 'false\n'
	fi
}

json_num() {
	json=$1
	key=$2
	val=$(printf '%s\n' "$json" | sed -n "s/.*\"${key}\"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p" | head -n 1)
	[ -n "$val" ] && printf '%s\n' "$val" || printf '0\n'
}

json_image_digest() {
	json=$1
	name=$2
	printf '%s\n' "$json" | sed -n "s/.*\"${name}\"[[:space:]]*:[[:space:]]*\"\(sha256:[0-9a-fA-F]\{64\}\)\".*/\1/p" | head -n 1 | tr 'A-F' 'a-f'
}

valid_version() {
	printf '%s\n' "$1" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'
}

valid_digest() {
	printf '%s\n' "$1" | grep -Eq '^sha256:[0-9a-f]{64}$'
}

# Reads one key from a .env file without sourcing or printing secrets.
read_env_var() {
	file=$1
	key=$2
	[ -f "$file" ] || return 0
	LC_ALL=C awk -v key="$key" '
		index($0, key "=") == 1 {
			val = substr($0, length(key) + 2)
			sub(/\r$/, "", val)
			print val
			exit
		}
	' "$file"
}

# Updates one variable in an .env file atomically, preserving other lines and mode.
save_env_var() {
	env_dir=$1
	key=$2
	val=$3
	only_if_present=${4:-0}
	env_file="$env_dir/.env"
	if [ ! -e "$env_file" ] && [ ! -L "$env_file" ]; then
		return 0
	fi
	if [ -L "$env_file" ] || [ ! -f "$env_file" ]; then
		warn "$env_file is not a regular file; set $key manually."
		return 1
	fi
	if [ "$only_if_present" -eq 1 ] && ! LC_ALL=C grep -Eq "^${key}=" "$env_file"; then
		return 0
	fi
	old_umask=$(umask)
	umask 077
	tmp_env="$env_dir/.env.tmp.$$"
	if ! cp -p "$env_file" "$tmp_env" 2>/dev/null; then
		umask "$old_umask"
		tmp_env=""
		return 1
	fi
	umask "$old_umask"

	has_nl=1
	if [ -s "$env_file" ]; then
		last_byte=$(tail -c 1 "$env_file" | od -An -tx1 | tr -d ' \n')
		[ "$last_byte" = "0a" ] || has_nl=0
	fi
	if LC_ALL=C grep -Eq "^${key}=" "$env_file"; then
		LC_ALL=C awk -v key="$key" -v val="$val" -v has_nl="$has_nl" '
			{
				if (NR > 1) printf "\n"
				if (index($0, key "=") == 1) {
					cr = (substr($0, length($0)) == "\r") ? "\r" : ""
					printf "%s=%s%s", key, val, cr
				} else {
					printf "%s", $0
				}
			}
			END { if (has_nl == 1 && NR > 0) printf "\n" }
		' "$env_file" >"$tmp_env" || { rm -f "$tmp_env"; tmp_env=""; return 1; }
	else
		{
			cat "$env_file"
			[ "$has_nl" -eq 0 ] && printf '\n'
			printf '%s=%s\n' "$key" "$val"
		} >"$tmp_env" || { rm -f "$tmp_env"; tmp_env=""; return 1; }
	fi
	mv -f "$tmp_env" "$env_file" || { rm -f "$tmp_env"; tmp_env=""; return 1; }
	tmp_env=""
}

read_state_var() {
	key=$1
	[ -f "$state_file" ] || return 0
	LC_ALL=C awk -v key="$key" '
		index($0, key "=") == 1 {
			print substr($0, length(key) + 2)
			exit
		}
	' "$state_file"
}

write_state() {
	old_umask=$(umask)
	umask 077
	tmp_state="$dir/.autoupdate-state.tmp.$$"
	cat >"$tmp_state" <<EOF
PHASE=${st_phase}
MODE=${st_mode}
TARGET_VERSION=${st_target_ver}
TARGET_DIGEST=${st_target_digest}
RUNNER_DIGEST=${st_runner_digest}
BUILDER_DIGEST=${st_builder_digest}
OLD_VERSION=${st_old_ver}
OLD_DIGEST=${st_old_digest}
OLD_SLOT=${st_old_slot}
NEW_SLOT=${st_new_slot}
NEW_CONTAINER_ID=${st_new_cid}
WATCH_UNTIL=${st_watch_until}
UNHEALTHY_STREAK=${st_unhealthy}
RESTART_COUNT_BASE=${st_restart_base}
CHANGEOVER_ALLOWED=${st_changeover_ok}
NEEDS_APPROVAL=${st_needs_approval}
EOF
	chmod 600 "$tmp_state"
	mv -f "$tmp_state" "$state_file"
	umask "$old_umask"
	tmp_state=""
}

load_state() {
	st_phase=$(read_state_var PHASE)
	st_mode=$(read_state_var MODE)
	st_target_ver=$(read_state_var TARGET_VERSION)
	st_target_digest=$(read_state_var TARGET_DIGEST)
	st_runner_digest=$(read_state_var RUNNER_DIGEST)
	st_builder_digest=$(read_state_var BUILDER_DIGEST)
	st_old_ver=$(read_state_var OLD_VERSION)
	st_old_digest=$(read_state_var OLD_DIGEST)
	st_old_slot=$(read_state_var OLD_SLOT)
	st_new_slot=$(read_state_var NEW_SLOT)
	st_new_cid=$(read_state_var NEW_CONTAINER_ID)
	st_watch_until=$(read_state_var WATCH_UNTIL)
	st_unhealthy=$(read_state_var UNHEALTHY_STREAK)
	st_restart_base=$(read_state_var RESTART_COUNT_BASE)
	st_changeover_ok=$(read_state_var CHANGEOVER_ALLOWED)
	st_needs_approval=$(read_state_var NEEDS_APPROVAL)
	[ -n "$st_unhealthy" ] || st_unhealthy=0
	[ -n "$st_restart_base" ] || st_restart_base=0
}

is_rejected() {
	v=$1
	[ -f "$rejected_file" ] && grep -Fxq "$v" "$rejected_file"
}

add_rejected() {
	v=$1
	valid_version "$v" || return 0
	is_rejected "$v" && return 0
	old_umask=$(umask)
	umask 077
	tmp_aux="$dir/.autoupdate-rejected.tmp.$$"
	{
		[ -f "$rejected_file" ] && cat "$rejected_file"
		printf '%s\n' "$v"
	} >"$tmp_aux"
	chmod 600 "$tmp_aux"
	mv -f "$tmp_aux" "$rejected_file"
	umask "$old_umask"
	tmp_aux=""
}

remove_rejected() {
	v=$1
	[ -f "$rejected_file" ] || return 0
	old_umask=$(umask)
	umask 077
	tmp_aux="$dir/.autoupdate-rejected.tmp.$$"
	grep -Fxv "$v" "$rejected_file" >"$tmp_aux" || true
	if [ -s "$tmp_aux" ]; then
		chmod 600 "$tmp_aux"
		mv -f "$tmp_aux" "$rejected_file"
	else
		rm -f "$tmp_aux" "$rejected_file"
	fi
	umask "$old_umask"
	tmp_aux=""
}

# Its standard input is closed: the loop over the kept reports reads its file there.
send_report_once() {
	r_svc=$1
	r_profile=$2
	r_state=$3
	r_ver=$4
	r_detail=${5:-}
	if [ -n "$r_profile" ]; then
		if [ -n "$r_detail" ]; then
			compose --profile "$r_profile" exec -T "$r_svc" /usr/local/bin/kura autoupdate report --state "$r_state" --version "$r_ver" --detail "$r_detail" </dev/null >/dev/null 2>&1
		else
			compose --profile "$r_profile" exec -T "$r_svc" /usr/local/bin/kura autoupdate report --state "$r_state" --version "$r_ver" </dev/null >/dev/null 2>&1
		fi
	else
		if [ -n "$r_detail" ]; then
			compose exec -T "$r_svc" /usr/local/bin/kura autoupdate report --state "$r_state" --version "$r_ver" --detail "$r_detail" </dev/null >/dev/null 2>&1
		else
			compose exec -T "$r_svc" /usr/local/bin/kura autoupdate report --state "$r_state" --version "$r_ver" </dev/null >/dev/null 2>&1
		fi
	fi
}

queue_pending_report() {
	q_state=$1
	q_ver=$2
	q_detail=$(printf '%s' "${3:-}" | tr '|\r\n\t' '    ')
	line="${q_state}|${q_ver}|${q_detail}"
	if [ -f "$pending_reports_file" ] && grep -Fxq "$line" "$pending_reports_file"; then
		return 0
	fi
	old_umask=$(umask)
	umask 077
	tmp_aux="$dir/.autoupdate-pending-reports.tmp.$$"
	{
		[ -f "$pending_reports_file" ] && cat "$pending_reports_file"
		printf '%s\n' "$line"
	} | tail -n 50 >"$tmp_aux"
	chmod 600 "$tmp_aux"
	mv -f "$tmp_aux" "$pending_reports_file"
	umask "$old_umask"
	tmp_aux=""
}

flush_pending_reports() {
	f_svc=$1
	f_profile=$2
	[ -f "$pending_reports_file" ] || return 0
	old_umask=$(umask)
	umask 077
	tmp_aux="$dir/.autoupdate-pending-reports.tmp.$$"
	: >"$tmp_aux"
	while IFS='|' read -r p_state p_ver p_detail || [ -n "$p_state" ]; do
		[ -n "$p_state" ] && [ -n "$p_ver" ] || continue
		if ! send_report_once "$f_svc" "$f_profile" "$p_state" "$p_ver" "$p_detail"; then
			printf '%s|%s|%s\n' "$p_state" "$p_ver" "$p_detail" >>"$tmp_aux"
		fi
	done <"$pending_reports_file"
	if [ -s "$tmp_aux" ]; then
		chmod 600 "$tmp_aux"
		mv -f "$tmp_aux" "$pending_reports_file"
	else
		rm -f "$tmp_aux" "$pending_reports_file"
	fi
	umask "$old_umask"
	tmp_aux=""
}

report_state() {
	r_svc=$1
	r_profile=$2
	r_state=$3
	r_ver=$4
	r_detail=${5:-}
	if ! send_report_once "$r_svc" "$r_profile" "$r_state" "$r_ver" "$r_detail"; then
		queue_pending_report "$r_state" "$r_ver" "$r_detail"
	fi
}

# Extracts repository name (cuts @digest first, then :tag only after last slash).
image_repo() {
	ir_ref=${1%%@*}
	case "$ir_ref" in ''|sha256:*) return 0 ;; esac
	case "${ir_ref##*/}" in *:*) ir_ref=${ir_ref%:*} ;; esac
	if [ -n "$ir_ref" ]; then printf '%s\n' "$ir_ref"; fi
}

# Removes unused images older than the two newest distinct IDs per repository.
prune_old_images() {
	[ $# -gt 0 ] || return 0
	po_cids=$(docker ps -aq 2>/dev/null) || { warn "could not list containers; skipping image cleanup"; return 0; }
	po_used=""
	if [ -n "$po_cids" ]; then
		# shellcheck disable=SC2086
		po_used=$(docker inspect --format '{{.Image}}' $po_cids 2>/dev/null) || { warn "could not inspect containers; skipping image cleanup"; return 0; }
		printf '%s\n' "$po_used" | grep -q '[^[:space:]]' || { warn "could not read container image IDs; skipping image cleanup"; return 0; }
	fi
	po_kept_ids=""
	po_rm_ids=""
	for po_repo in "$@"; do
		[ -n "$po_repo" ] || continue
		po_list=$(docker image ls --all --digests --no-trunc --format '{{.CreatedAt}}|{{.ID}}|{{.Tag}}|{{.Digest}}' "$po_repo" 2>/dev/null) || { warn "could not list images for $po_repo; skipping"; continue; }
		[ -n "$po_list" ] || continue
		po_sorted=$(printf '%s\n' "$po_list" | LC_ALL=C sort -r)
		po_newest=""
		po_n=0
		while IFS='|' read -r _po_at po_id po_tag po_dig; do
			[ -n "$po_id" ] || continue
			if printf '%s\n' "$po_newest" | grep -Fxq -e "$po_id"; then
				po_kept_ids=$(printf '%s\n%s' "$po_kept_ids" "$po_id")
			elif [ "$po_n" -lt 2 ]; then
				po_newest=$(printf '%s\n%s' "$po_newest" "$po_id")
				po_n=$((po_n + 1))
				po_kept_ids=$(printf '%s\n%s' "$po_kept_ids" "$po_id")
			elif printf '%s\n' "$po_used" | grep -Fxq -e "$po_id"; then
				po_kept_ids=$(printf '%s\n%s' "$po_kept_ids" "$po_id")
			else
				if [ -n "$po_tag" ] && [ "$po_tag" != "<none>" ]; then
					po_ref="${po_repo}:${po_tag}"
				elif [ -n "$po_dig" ] && [ "$po_dig" != "<none>" ]; then
					po_ref="${po_repo}@${po_dig}"
				else
					warn "skipping image $po_id in $po_repo without tag or digest"
					po_kept_ids=$(printf '%s\n%s' "$po_kept_ids" "$po_id")
					continue
				fi
				if docker image rm "$po_ref" >/dev/null 2>&1; then
					po_rm_ids=$(printf '%s\n%s' "$po_rm_ids" "$po_id")
				else
					warn "failed to remove image $po_ref"
					po_kept_ids=$(printf '%s\n%s' "$po_kept_ids" "$po_id")
				fi
			fi
		done <<EOF
$po_sorted
EOF
	done
	po_counts=$(printf '%s\n--\n%s\n' "$po_kept_ids" "$po_rm_ids" | awk '
		$0 == "--" { s = 1; next }
		NF { if (s) rm[$0] = 1; else kept[$0] = 1 }
		END {
			k = 0; r = 0
			for (id in kept) k++
			for (id in rm) if (!(id in kept)) r++
			print r, k
		}
	')
	log "images: removed ${po_counts%% *}, kept ${po_counts#* }"
}

prune_kura_images() {
	pk_scope=$1
	pk_svc=${2:-}
	pk_prof=${3:-}
	pk_cids=""
	pk_bcids=""
	pk_cb=""
	pk_skip=""
	if [ "$pk_scope" != "runners" ]; then
		if [ -n "$pk_prof" ]; then
			pk_cids=$(compose --profile "$pk_prof" ps -q "$pk_svc" 2>/dev/null || true)
		else
			pk_cids=$(compose ps -q "$pk_svc" 2>/dev/null || true)
		fi
	fi
	if [ -n "$runner_dir" ] && [ -f "$runner_dir/compose.yaml" ]; then
		pk_cb=$(read_env_var "$runner_dir/.env" KURA_BUILDER_IMAGE)
		if [ -n "$pk_cb" ]; then pk_skip=$(image_repo "$pk_cb"); fi
		if [ "$pk_scope" != "server" ]; then
			pk_svcs=${runner_services:-$(awk '/^  runner-[A-Za-z0-9_-]+:/ { sub(/^  /, ""); sub(/:.*/, ""); print }' "$runner_dir/compose.yaml")}
			for pk_rsvc in $pk_svcs; do
				pk_id=$(runner_compose ps -q "$pk_rsvc" 2>/dev/null || true)
				if [ -n "$pk_id" ]; then pk_cids="$pk_cids $pk_id"; fi
				pk_id=$(runner_compose ps -q "builder-${pk_rsvc#runner-}" 2>/dev/null || true)
				if [ -n "$pk_id" ]; then
					if [ -n "$pk_cb" ]; then
						pk_bcids="$pk_bcids $pk_id"
					else
						pk_cids="$pk_cids $pk_id"
					fi
				fi
			done
		fi
	fi
	[ -n "$pk_cids" ] || return 0
	if [ -n "$pk_bcids" ]; then
		# shellcheck disable=SC2086
		pk_bimgs=$(docker inspect --format '{{.Config.Image}}' $pk_bcids 2>/dev/null) || { warn "could not inspect container images; skipping image cleanup"; return 0; }
		printf '%s\n' "$pk_bimgs" | grep -q '[^[:space:]]' || { warn "could not read container image names; skipping image cleanup"; return 0; }
		while IFS= read -r pk_ref; do
			if [ -n "$pk_ref" ]; then
				pk_r=$(image_repo "$pk_ref")
				if [ -n "$pk_r" ]; then
					pk_skip=$(printf '%s\n%s' "$pk_skip" "$pk_r")
				fi
			fi
		done <<EOF
$pk_bimgs
EOF
	fi
	# shellcheck disable=SC2086
	pk_imgs=$(docker inspect --format '{{.Config.Image}}' $pk_cids 2>/dev/null) || { warn "could not inspect container images; skipping image cleanup"; return 0; }
	printf '%s\n' "$pk_imgs" | grep -q '[^[:space:]]' || { warn "could not read container image names; skipping image cleanup"; return 0; }
	pk_repos=""
	while IFS= read -r pk_ref; do
		if [ -n "$pk_ref" ]; then
			pk_r=$(image_repo "$pk_ref")
			if [ -n "$pk_r" ]; then
				if [ -z "$pk_skip" ] || ! printf '%s\n' "$pk_skip" | grep -Fxq -e "$pk_r"; then
					pk_repos="$pk_repos $pk_r"
				fi
			fi
		fi
	done <<EOF
$pk_imgs
EOF
	[ -n "$pk_repos" ] || return 0
	# shellcheck disable=SC2086
	prune_old_images $(printf '%s\n' $pk_repos | LC_ALL=C sort -u) || true
}

image_free_bytes() {
	if_min=""
	if_root=$(docker info --format '{{.DockerRootDir}}' 2>/dev/null || true)
	for if_dir in /var/lib/containerd "$if_root"; do
		if [ -n "$if_dir" ] && [ -d "$if_dir" ]; then
			if if_b=$(free_bytes_of "$if_dir"); then
				if [ -z "$if_min" ] || [ "$if_b" -lt "$if_min" ]; then if_min=$if_b; fi
			fi
		fi
	done
	[ -n "$if_min" ] || return 1
	printf '%s\n' "$if_min"
}

check_image_space() {
	[ "$min_free_gb" -gt 0 ] || return 0
	cs_need=$((min_free_gb * 1073741824))
	cs_free=$(image_free_bytes) || { warn "could not measure free space for Docker images; continuing"; return 0; }
	[ "$cs_free" -lt "$cs_need" ] || return 0
	cs_free_gb=$(awk -v b="$cs_free" 'BEGIN { printf "%.1f", int(b * 10 / 1073741824) / 10 }')
	warn "only ${cs_free_gb} GiB free for Docker images (need ${min_free_gb} GiB); removing old images first"
	prune_kura_images all "$1" "$2"
	cs_free=$(image_free_bytes) || { warn "could not measure free space for Docker images; continuing"; return 0; }
	[ "$cs_free" -lt "$cs_need" ] || return 0
	cs_free_gb=$(awk -v b="$cs_free" 'BEGIN { printf "%.1f", int(b * 10 / 1073741824) / 10 }')
	cs_msg="only ${cs_free_gb} GiB free for Docker images, need ${min_free_gb} GiB; remove unused images or backups, free disk space, or lower --min-free-gb"
	report_state "$1" "$2" "failed" "$3" "$cs_msg"
	die "$cs_msg"
}

free_bytes_of() {
	path=$1
	kb=$(df -Pk "$path" 2>/dev/null | awk 'NR==2 {print $4}')
	case "$kb" in
		''|*[!0-9]*) return 1 ;;
	esac
	printf '%s\n' "$((kb * 1024))"
}

make_backup_and_verify() {
	b_svc=$1
	b_profile=$2
	mkdir -p "$backup_dir"
	chmod 700 "$backup_dir" 2>/dev/null || :

	if [ -n "$b_profile" ]; then
		b_out=$(compose --profile "$b_profile" exec -T "$b_svc" /usr/local/bin/kura backup /data/.kura-autoupdate.tar.gz 2>&1) || {
			warn "backup failed"
			compose --profile "$b_profile" exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
			return 1
		}
		if ! compose --profile "$b_profile" exec -T "$b_svc" /usr/local/bin/kura backup --check /data/.kura-autoupdate.tar.gz >/dev/null 2>&1; then
			warn "backup check failed"
			compose --profile "$b_profile" exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
			return 1
		fi
	else
		b_out=$(compose exec -T "$b_svc" /usr/local/bin/kura backup /data/.kura-autoupdate.tar.gz 2>&1) || {
			warn "backup failed"
			compose exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
			return 1
		}
		if ! compose exec -T "$b_svc" /usr/local/bin/kura backup --check /data/.kura-autoupdate.tar.gz >/dev/null 2>&1; then
			warn "backup check failed"
			compose exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
			return 1
		fi
	fi

	# Pre-check estimated size from `kura backup` output before copying to host.
	est_mb=$(printf '%s\n' "$b_out" | sed -n 's/.* \([0-9][0-9.]*\) MB\..*/\1/p' | head -n 1)
	if [ -n "$est_mb" ]; then
		est_bytes=$(awk -v m="$est_mb" 'BEGIN { printf "%d", (m * 1000000) + 2097152 }')
		need=$((est_bytes * 2))
		free_b=$(free_bytes_of "$backup_dir") || return 1
		if [ "$free_b" -lt "$need" ]; then
			warn "not enough free disk space in $backup_dir for backup"
			if [ -n "$b_profile" ]; then
				compose --profile "$b_profile" exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
			else
				compose exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
			fi
			return 1
		fi
	fi

	ts=$(date -u +%Y%m%d-%H%M%S)
	host_backup="$backup_dir/kura-autoupdate-${ts}.tar.gz"
	old_umask=$(umask)
	umask 077
	if [ -n "$b_profile" ]; then
		if ! compose --profile "$b_profile" cp "$b_svc:/data/.kura-autoupdate.tar.gz" "$host_backup" >/dev/null 2>&1; then
			umask "$old_umask"
			rm -f "$host_backup" 2>/dev/null || :
			compose --profile "$b_profile" exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
			warn "could not copy backup archive from container"
			return 1
		fi
		umask "$old_umask"
		compose --profile "$b_profile" exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
	else
		if ! compose cp "$b_svc:/data/.kura-autoupdate.tar.gz" "$host_backup" >/dev/null 2>&1; then
			umask "$old_umask"
			rm -f "$host_backup" 2>/dev/null || :
			compose exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
			warn "could not copy backup archive from container"
			return 1
		fi
		umask "$old_umask"
		compose exec -T "$b_svc" /usr/local/bin/kura autoupdate clean-backup >/dev/null 2>&1 || :
	fi

	if [ ! -f "$host_backup" ] || ! head -c 1 "$host_backup" >/dev/null 2>&1; then
		rm -f "$host_backup" 2>/dev/null || :
		warn "copied backup archive is not readable"
		return 1
	fi
	b_size=$(wc -c <"$host_backup" | tr -d '[:space:]')
	case "$b_size" in
		''|0|*[!0-9]*)
			rm -f "$host_backup" 2>/dev/null || :
			warn "backup archive is empty"
			return 1
			;;
	esac
	need=$((b_size * 2))
	free_b=$(free_bytes_of "$backup_dir") || { warn "cannot measure free space on $backup_dir"; return 1; }
	free_d=$(free_bytes_of "$dir") || { warn "cannot measure free space on $dir"; return 1; }
	if [ "$free_b" -lt "$need" ] || [ "$free_d" -lt "$need" ]; then
		warn "refusing update: less than twice the backup size is free on disk"
		return 1
	fi

	# Keep only the newest 3 backups made by autoupdate.sh; never delete others.
	old_list=$(find "$backup_dir" -maxdepth 1 -type f -name 'kura-autoupdate-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]-[0-9][0-9][0-9][0-9][0-9][0-9].tar.gz' | sort | awk '
		{ lines[NR] = $0 }
		END {
			for (i = 1; i <= NR - 3; i++) print lines[i]
		}
	')
	if [ -n "$old_list" ]; then
		printf '%s\n' "$old_list" | while IFS= read -r old_file; do
			[ -n "$old_file" ] && rm -f "$old_file"
		done
	fi
	return 0
}

call_changeover_forward() {
	ver=$1
	dig=$2
	set -- "$dir/changeover.sh" --dir "$dir" --timeout "$timeout" --keep-old --digest "$dig"
	[ -n "$upstream_file" ] && set -- "$@" --upstream-file "$upstream_file"
	[ -n "$caddy_reload" ] && set -- "$@" --caddy-reload "$caddy_reload"
	[ -n "$blue_upstream" ] && set -- "$@" --blue-upstream "$blue_upstream"
	[ -n "$green_upstream" ] && set -- "$@" --green-upstream "$green_upstream"
	set -- "$@" "$ver"
	"$@"
}

call_changeover_rollback() {
	set -- "$dir/changeover.sh" --dir "$dir" --timeout "$timeout" --rollback
	[ -n "$upstream_file" ] && set -- "$@" --upstream-file "$upstream_file"
	[ -n "$caddy_reload" ] && set -- "$@" --caddy-reload "$caddy_reload"
	[ -n "$blue_upstream" ] && set -- "$@" --blue-upstream "$blue_upstream"
	[ -n "$green_upstream" ] && set -- "$@" --green-upstream "$green_upstream"
	"$@"
}

wait_single_ready() {
	svc=$1
	now=$(date +%s)
	deadline=$((now + timeout))
	while :; do
		if hj=$(compose exec -T "$svc" /usr/local/bin/kura autoupdate health 2>/dev/null); then
			if [ "$(json_bool "$hj" ready)" = "true" ]; then
				return 0
			fi
		fi
		now=$(date +%s)
		[ "$now" -ge "$deadline" ] && return 1
		sleep 1
	done
}

# Updates runner containers side by side, waits for finishing jobs, then
# recreates matching builder and proxy services as documented in docs/runner.md.
update_runners() {
	[ -n "$runner_dir" ] || return 0
	[ -f "$runner_dir/compose.yaml" ] || { warn "runner compose.yaml not found in $runner_dir"; return 1; }
	ver=$st_target_ver
	r_dig=""
	b_dig=""
	valid_digest "$st_runner_digest" && r_dig="@$st_runner_digest"
	custom_builder=$(read_env_var "$runner_dir/.env" KURA_BUILDER_IMAGE)
	if [ -z "$custom_builder" ] && valid_digest "$st_builder_digest"; then
		b_dig="@$st_builder_digest"
	fi

	services=$runner_services
	if [ -z "$services" ]; then
		services=$(awk '/^  runner-[A-Za-z0-9_-]+:/ { sub(/^  /, ""); sub(/:.*/, ""); print }' "$runner_dir/compose.yaml")
	fi
	[ -n "$services" ] || return 0

	env_ok=1
	for rsvc in $services; do
		suffix=${rsvc#runner-}
		bsvc="builder-$suffix"
		psvc="proxy-$suffix"
		has_builder=0
		has_proxy=0
		grep -Eq "^  ${bsvc}:" "$runner_dir/compose.yaml" && has_builder=1
		grep -Eq "^  ${psvc}:" "$runner_dir/compose.yaml" && has_proxy=1

		old_ids=$(runner_compose ps -q "$rsvc" 2>/dev/null || true)
		count=$(printf '%s\n' "$old_ids" | grep -c . || true)
		if [ "$count" -eq 0 ]; then
			continue
		fi
		if [ "$count" -eq 2 ]; then
			# Resuming after a restart while the older runner finishes its jobs.
			# shellcheck disable=SC2086
			old_id=$(docker inspect --format '{{.Created}} {{.Id}}' $old_ids 2>/dev/null | sort | head -n 1 | awk '{print $2}')
			if [ -z "$old_id" ]; then
				warn "could not determine older container for $rsvc"
				env_ok=0
				continue
			fi
			docker update --restart=no "$old_id" >/dev/null 2>&1 || :
		elif [ "$count" -eq 1 ]; then
			old_id=$(printf '%s\n' "$old_ids" | head -n 1)

			pull_list=$rsvc
			[ "$has_builder" -eq 1 ] && pull_list="$pull_list $bsvc"
			[ "$has_proxy" -eq 1 ] && pull_list="$pull_list $psvc"
			if ! with_env KURA_VERSION="$ver" KURA_RUNNER_DIGEST="$r_dig" KURA_BUILDER_DIGEST="$b_dig" -- \
				pull_in "$runner_dir" $pull_list; then
				warn "failed to pull images for $rsvc"
				env_ok=0
				continue
			fi

			if ! docker update --restart=no "$old_id" >/dev/null; then
				warn "failed to disable restart on old $rsvc container"
				env_ok=0
				continue
			fi
			if ! with_env KURA_VERSION="$ver" KURA_RUNNER_DIGEST="$r_dig" KURA_BUILDER_DIGEST="$b_dig" -- \
				runner_compose up -d --no-deps --no-recreate --scale "${rsvc}=2" "$rsvc"; then
				warn "failed to start new $rsvc container"
				env_ok=0
				continue
			fi
		else
			warn "skipping $rsvc: expected 1 or 2 running containers, found $count"
			env_ok=0
			continue
		fi

		now=$(date +%s)
		deadline=$((now + runner_wait))
		exited=0
		while :; do
			running=$(docker inspect --format '{{.State.Running}}' "$old_id" 2>/dev/null || printf 'false')
			if [ "$running" != "true" ]; then
				exited=1
				break
			fi
			now=$(date +%s)
			if [ "$now" -ge "$deadline" ]; then
				break
			fi
			sleep "$poll_interval"
		done
		if [ "$exited" -ne 1 ]; then
			warn "old $rsvc container is still finishing jobs after ${runner_wait}s; skipping builder/proxy recreate"
			env_ok=0
			continue
		fi
		docker rm "$old_id" >/dev/null 2>&1 || :

		up_bp=""
		[ "$has_builder" -eq 1 ] && up_bp="$up_bp $bsvc"
		[ "$has_proxy" -eq 1 ] && up_bp="$up_bp $psvc"
		if [ -n "$up_bp" ]; then
			if ! with_env KURA_VERSION="$ver" KURA_RUNNER_DIGEST="$r_dig" KURA_BUILDER_DIGEST="$b_dig" -- \
				runner_compose up -d --no-deps $up_bp; then
				warn "failed to recreate $up_bp"
				env_ok=0
			fi
		fi
	done

	save_env_var "$runner_dir" KURA_VERSION "$ver" 0 || env_ok=0
	if [ -n "$r_dig" ]; then
		save_env_var "$runner_dir" KURA_RUNNER_DIGEST "$r_dig" 0 || env_ok=0
	fi
	if [ -n "$b_dig" ]; then
		save_env_var "$runner_dir" KURA_BUILDER_DIGEST "$b_dig" 0 || env_ok=0
	fi
	[ "$env_ok" -eq 1 ]
}

do_rollback() {
	reason=$1
	st_phase="rolling_back"
	write_state
	if [ "$st_mode" = "blue-green" ]; then
		if call_changeover_rollback; then
			add_rejected "$st_target_ver"
			report_state "kura-$st_old_slot" "$st_old_slot" "rolled-back" "$st_target_ver" "$reason"
			rm -f "$state_file"
			warn "rolled back $st_target_ver: $reason"
			return 0
		fi
		report_state "kura-$st_new_slot" "$st_new_slot" "failed" "$st_target_ver" "rollback failed after: $reason"
		warn "rollback failed after: $reason"
		return 1
	fi

	# Single container: only start the previous version when the release keeps it working.
	if [ "$st_needs_approval" != "0" ] || [ "$st_changeover_ok" != "1" ] || ! valid_version "$st_old_ver"; then
		add_rejected "$st_target_ver"
		report_state "kura" "" "failed" "$st_target_ver" "unhealthy ($reason); previous version not started because migrations may break it"
		rm -f "$state_file"
		warn "update $st_target_ver unhealthy ($reason); refusing automatic downgrade"
		return 1
	fi
	old_dig_ref=""
	valid_digest "$st_old_digest" && old_dig_ref="@$st_old_digest"
	compose stop kura >/dev/null 2>&1 || :
	save_env_var "$dir" KURA_VERSION "$st_old_ver" 0 || :
	if [ -n "$old_dig_ref" ]; then
		save_env_var "$dir" KURA_DIGEST "$old_dig_ref" 0 || :
	else
		save_env_var "$dir" KURA_DIGEST "" 1 || :
	fi
	if with_env KURA_VERSION="$st_old_ver" KURA_DIGEST="$old_dig_ref" -- \
		compose up -d --no-deps --force-recreate kura &&
		wait_single_ready kura; then
		add_rejected "$st_target_ver"
		report_state "kura" "" "rolled-back" "$st_target_ver" "$reason"
		rm -f "$state_file"
		warn "rolled back $st_target_ver to $st_old_ver: $reason"
		return 0
	fi
	add_rejected "$st_target_ver"
	queue_pending_report "failed" "$st_target_ver" "failed to restore previous version $st_old_ver after: $reason"
	rm -f "$state_file"
	warn "failed to restore previous version $st_old_ver after: $reason"
	return 1
}

run_kura() {
	rk_svc=$1
	rk_prof=$2
	shift 2
	if [ -n "$rk_prof" ]; then
		compose --profile "$rk_prof" exec -T "$rk_svc" /usr/local/bin/kura "$@" </dev/null
	else
		compose exec -T "$rk_svc" /usr/local/bin/kura "$@" </dev/null
	fi
}

file_sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print tolower($1) }'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{ print tolower($1) }'
	else
		return 1
	fi
}

# Downloads and verifies autoupdate.sh (and changeover.sh when used) from the
# newly installed signed release, checks both before swapping either, and
# warns without failing the update on any error.
update_scripts_inner() {
	us_svc=$1
	us_prof=$2
	if ! valid_version "$st_target_ver"; then
		warn "invalid target version $st_target_ver; keeping current scripts"
		return 0
	fi
	us_list=""
	if [ -e "$dir/autoupdate.sh" ] || [ -L "$dir/autoupdate.sh" ]; then
		us_list="autoupdate.sh"
	fi
	if [ "$st_mode" = "blue-green" ] || [ -e "$dir/changeover.sh" ] || [ -L "$dir/changeover.sh" ]; then
		us_list="${us_list:+$us_list }changeover.sh"
	fi
	[ -n "$us_list" ] || return 0
	for us_name in $us_list; do
		us_dst="$dir/$us_name"
		if { [ -e "$us_dst" ] || [ -L "$us_dst" ]; } && { [ -L "$us_dst" ] || [ ! -f "$us_dst" ]; }; then
			warn "$us_dst is not a regular file; keeping current scripts"
			return 0
		fi
	done
	if ! command -v sha256sum >/dev/null 2>&1 && ! command -v shasum >/dev/null 2>&1; then
		warn "neither sha256sum nor shasum is installed; keeping current scripts"
		return 0
	fi

	tmp_scripts_dir="$dir/.autoupdate-scripts.tmp.$$"
	us_old_umask=$(umask)
	umask 077
	if ! mkdir "$tmp_scripts_dir" 2>/dev/null; then
		umask "$us_old_umask"
		tmp_scripts_dir=""
		warn "could not create temporary folder in $dir; keeping current scripts"
		return 0
	fi
	umask "$us_old_umask"

	# Check both downloads first: exit code, non-empty, syntax, checksum.
	for us_name in $us_list; do
		us_dl="$tmp_scripts_dir/$us_name.new"
		us_err="$tmp_scripts_dir/$us_name.err"
		if ! run_kura "$us_svc" "$us_prof" autoupdate script --version "$st_target_ver" --name "$us_name" >"$us_dl" 2>"$us_err"; then
			us_msg=$(head -n 1 "$us_err" 2>/dev/null || true)
			case "$us_msg" in
				*"release has no update script"*|*"unknown autoupdate subcommand"*)
					log "release $st_target_ver does not include signed update scripts; keeping current scripts"
					;;
				*)
					warn "could not fetch $us_name for $st_target_ver: ${us_msg:-failed}; keeping current scripts"
					;;
			esac
			return 0
		fi
		if [ ! -s "$us_dl" ]; then
			warn "downloaded $us_name for $st_target_ver is empty; keeping current scripts"
			return 0
		fi
		if ! sh -n "$us_dl" 2>"$us_err"; then
			us_msg=$(head -n 1 "$us_err" 2>/dev/null || true)
			warn "downloaded $us_name for $st_target_ver failed syntax check (${us_msg:-sh -n failed}); keeping current scripts"
			return 0
		fi
		us_new_sum=$(file_sha256 "$us_dl" 2>/dev/null || true)
		if ! valid_digest "sha256:$us_new_sum"; then
			warn "could not compute checksum for $us_name; keeping current scripts"
			return 0
		fi
		printf '%s\n' "$us_new_sum" >"$tmp_scripts_dir/$us_name.newsum"
	done

	# Compare both on-disk scripts against the recorded hash, or signed old/new sums.
	us_need_swap=0
	for us_name in $us_list; do
		us_dst="$dir/$us_name"
		us_new_sum=$(cat "$tmp_scripts_dir/$us_name.newsum")
		if [ ! -e "$us_dst" ]; then
			: >"$tmp_scripts_dir/$us_name.swap"
			us_need_swap=1
			continue
		fi
		: >"$tmp_scripts_dir/$us_name.existed"
		us_cur_sum=$(file_sha256 "$us_dst" 2>/dev/null || true)
		if ! valid_digest "sha256:$us_cur_sum"; then
			warn "could not compute checksum for $us_dst; keeping current scripts"
			return 0
		fi
		if [ "$us_cur_sum" = "$us_new_sum" ]; then
			continue
		fi
		us_note_sum=$(read_env_var "$script_sums_file" "$us_name" | tr 'A-F' 'a-f')
		if [ -n "$us_note_sum" ]; then
			if [ "$us_cur_sum" != "$us_note_sum" ]; then
				warn "$us_dst was changed by hand; not overwriting scripts (keep your changes and update manually, or replace with the signed $st_target_ver scripts)"
				return 0
			fi
		else
			us_old_sum=""
			us_old_err="$tmp_scripts_dir/$us_name.olderr"
			if valid_version "$st_old_ver"; then
				us_old_sum=$(run_kura "$us_svc" "$us_prof" autoupdate script --version "$st_old_ver" --name "$us_name" --sum 2>"$us_old_err" || true)
				us_old_sum=$(printf '%s\n' "$us_old_sum" | tr -d '[:space:]' | tr 'A-F' 'a-f')
			fi
			if [ -z "$us_old_sum" ] || ! valid_digest "sha256:$us_old_sum" || [ "$us_cur_sum" != "$us_old_sum" ]; then
				us_old_msg=$(head -n 1 "$us_old_err" 2>/dev/null || true)
				case "$us_old_msg" in
					""|*"release has no update script"*|*"unknown autoupdate subcommand"*)
						warn "$us_dst does not match the signed $st_old_ver or $st_target_ver release; not overwriting scripts (keep your changes and update manually, or replace with the signed $st_target_ver scripts)"
						;;
					*)
						warn "$us_dst does not match the signed $st_target_ver release and could not verify $st_old_ver ($us_old_msg); not overwriting scripts (keep your changes and update manually, or replace with the signed $st_target_ver scripts)"
						;;
				esac
				return 0
			fi
		fi
		: >"$tmp_scripts_dir/$us_name.swap"
		us_need_swap=1
	done

	if [ "$us_need_swap" -eq 1 ]; then
		# Stage new scripts preserving mode and owner, and back up old ones before swapping.
		for us_name in $us_list; do
			[ -f "$tmp_scripts_dir/$us_name.swap" ] || continue
			us_dst="$dir/$us_name"
			us_dl="$tmp_scripts_dir/$us_name.new"
			us_stage="$tmp_scripts_dir/$us_name.stage"
			if [ -f "$tmp_scripts_dir/$us_name.existed" ]; then
				if ! cp -p "$us_dst" "$us_stage" || ! cat "$us_dl" >"$us_stage"; then
					warn "could not stage $us_name with preserved permissions; keeping current scripts"
					return 0
				fi
				if ! cp -p "$us_dst" "$tmp_scripts_dir/$us_name.old"; then
					warn "could not back up $us_dst; keeping current scripts"
					return 0
				fi
			else
				if ! cp "$us_dl" "$us_stage" || ! chmod 755 "$us_stage"; then
					warn "could not stage $us_name; keeping current scripts"
					return 0
				fi
			fi
		done

		us_swapped=""
		for us_name in $us_list; do
			[ -f "$tmp_scripts_dir/$us_name.swap" ] || continue
			us_dst="$dir/$us_name"
			us_swap_ok=1
			if [ -f "$tmp_scripts_dir/$us_name.old" ] && ! mv -f "$tmp_scripts_dir/$us_name.old" "$us_dst.old"; then
				us_swap_ok=0
			elif ! mv -f "$tmp_scripts_dir/$us_name.stage" "$us_dst"; then
				us_swap_ok=0
			fi
			if [ "$us_swap_ok" -ne 1 ]; then
				warn "could not replace $us_dst; restoring previous scripts"
				for us_prev in $us_swapped; do
					if [ -f "$tmp_scripts_dir/$us_prev.existed" ]; then
						cp -p "$dir/$us_prev.old" "$tmp_scripts_dir/$us_prev.restore" 2>/dev/null && \
							mv -f "$tmp_scripts_dir/$us_prev.restore" "$dir/$us_prev" 2>/dev/null || \
							warn "could not restore $dir/$us_prev from $dir/$us_prev.old"
					else
						rm -f "$dir/$us_prev" 2>/dev/null || :
					fi
				done
				return 0
			fi
			us_swapped="${us_swapped:+$us_swapped }$us_name"
		done
		log "updated scripts to $st_target_ver: $us_swapped"
	fi

	# Record the verified hashes of scripts this run installed or confirmed.
	ss_tmp="$tmp_scripts_dir/sums.new"
	ss_ok=1
	if : >"$ss_tmp"; then
		for ss_name in $us_list; do
			ss_sum=$(cat "$tmp_scripts_dir/$ss_name.newsum")
			printf '%s=%s\n' "$ss_name" "$ss_sum" >>"$ss_tmp" || ss_ok=0
		done
		if [ "$ss_ok" -eq 1 ] && [ -f "$script_sums_file" ]; then
			while IFS='=' read -r ss_k ss_v || [ -n "$ss_k" ]; do
				[ -n "$ss_k" ] && [ -n "$ss_v" ] || continue
				case " $us_list " in
					*" $ss_k "*) ;;
					*) printf '%s=%s\n' "$ss_k" "$ss_v" >>"$ss_tmp" || ss_ok=0 ;;
				esac
			done <"$script_sums_file"
		fi
		if [ "$ss_ok" -eq 1 ] && { ! [ -f "$script_sums_file" ] || ! cmp -s "$ss_tmp" "$script_sums_file"; }; then
			chmod 600 "$ss_tmp" && mv -f "$ss_tmp" "$script_sums_file" || ss_ok=0
		fi
	else
		ss_ok=0
	fi
	[ "$ss_ok" -eq 1 ] || warn "could not record script checksums in $script_sums_file"
	return 0
}

update_scripts() {
	update_scripts_inner "$1" "$2" || :
	if [ -n "$tmp_scripts_dir" ]; then
		rm -rf "$tmp_scripts_dir" 2>/dev/null || :
		tmp_scripts_dir=""
	fi
	return 0
}

watch_and_finish() {
	if [ "$st_mode" = "blue-green" ]; then
		w_svc="kura-$st_new_slot"
		w_prof="$st_new_slot"
	else
		w_svc="kura"
		w_prof=""
	fi
	while :; do
		if [ -n "$st_new_cid" ]; then
			c_run=$(docker inspect --format '{{.State.Running}}' "$st_new_cid" 2>/dev/null || printf 'false')
			c_rst=$(docker inspect --format '{{.RestartCount}}' "$st_new_cid" 2>/dev/null || printf '0')
			case "$c_rst" in
				''|*[!0-9]*) c_rst=0 ;;
			esac
			if [ "$c_run" != "true" ]; then
				do_rollback "container stopped during watch" || :
				exit 1
			fi
			if [ "$c_rst" -gt "$st_restart_base" ]; then
				do_rollback "container restarted during watch" || :
				exit 1
			fi
		fi

		if [ -n "$w_prof" ]; then
			hj=$(compose --profile "$w_prof" exec -T "$w_svc" /usr/local/bin/kura autoupdate health 2>/dev/null || true)
		else
			hj=$(compose exec -T "$w_svc" /usr/local/bin/kura autoupdate health 2>/dev/null || true)
		fi
		ready=$(json_bool "$hj" ready)
		if [ "$ready" != "true" ]; then
			st_unhealthy=$((st_unhealthy + 1))
			write_state
			if [ "$st_unhealthy" -ge 3 ]; then
				do_rollback "not ready three times in a row" || :
				exit 1
			fi
		else
			if [ "$st_unhealthy" -ne 0 ]; then
				st_unhealthy=0
				write_state
			fi
			errs=$(json_num "$hj" errors)
			total=$(json_num "$hj" total)
			if [ "$total" -ge 200 ] && [ $((errs * 100)) -gt $((total * 2)) ]; then
				do_rollback "server error rate ${errs}/${total} exceeded 2%" || :
				exit 1
			fi
			if [ "$total" -lt 200 ] && [ "$errs" -ge 20 ]; then
				do_rollback "server returned ${errs}/${total} errors" || :
				exit 1
			fi
		fi

		now=$(date +%s)
		if [ "$now" -ge "$st_watch_until" ]; then
			break
		fi
		rem=$((st_watch_until - now))
		if [ "$rem" -lt "$poll_interval" ]; then
			sleep "$rem"
		else
			sleep "$poll_interval"
		fi
	done

	if [ "$st_mode" = "blue-green" ]; then
		if is_running "kura-$st_old_slot" --profile "$st_old_slot"; then
			compose --profile "$st_old_slot" stop "kura-$st_old_slot" || :
		fi
	fi
	remove_rejected "$st_target_ver"
	flush_pending_reports "$w_svc" "$w_prof"
	report_state "$w_svc" "$w_prof" "installed" "$st_target_ver"
	update_scripts "$w_svc" "$w_prof" || :
	prune_kura_images server "$w_svc" "$w_prof"

	if [ -n "$runner_dir" ]; then
		st_phase="runner_update"
		write_state
		if ! update_runners; then
			rm -f "$state_file"
			warn "Kura $st_target_ver installed, but runner update needs attention"
			exit 1
		fi
		prune_kura_images runners
	fi
	rm -f "$state_file"
	log "installed $st_target_ver"
	exit 0
}

# Resume an interrupted run after a reboot or crash.
if [ -f "$state_file" ]; then
	load_state
	case "$st_phase" in
		switching)
			cur_slot=$(active_bg_slot || printf '')
			if [ "$cur_slot" = "$st_new_slot" ]; then
				log "resuming watch after switch to $st_target_ver ($st_new_slot)"
				st_new_cid=$(compose --profile "$st_new_slot" ps -q "kura-$st_new_slot" 2>/dev/null | head -n 1 || true)
				if [ -n "$st_new_cid" ]; then
					st_restart_base=$(docker inspect --format '{{.RestartCount}}' "$st_new_cid" 2>/dev/null || printf '0')
					case "$st_restart_base" in
						''|*[!0-9]*) st_restart_base=0 ;;
					esac
				fi
				st_phase="watching"
				st_watch_until=$(($(date +%s) + watch_bg))
				write_state
				watch_and_finish
			fi
			log "interrupted before proxy switched to $st_target_ver; removing $st_new_slot"
			compose --profile "$st_new_slot" rm -s -f "kura-$st_new_slot" >/dev/null 2>&1 || :
			report_state "kura-$st_old_slot" "$st_old_slot" "failed" "$st_target_ver" "interrupted before proxy switch"
			rm -f "$state_file"
			exit 1
			;;
		replacing)
			env_ver=$(read_env_var "$dir/.env" KURA_VERSION)
			if is_running kura && [ "$env_ver" = "$st_target_ver" ] && wait_single_ready kura; then
				log "resuming watch after single-container replace to $st_target_ver"
				st_new_cid=$(compose ps -q kura 2>/dev/null | head -n 1 || true)
				if [ -n "$st_new_cid" ]; then
					st_restart_base=$(docker inspect --format '{{.RestartCount}}' "$st_new_cid" 2>/dev/null || printf '0')
					case "$st_restart_base" in
						''|*[!0-9]*) st_restart_base=0 ;;
					esac
				fi
				st_phase="watching"
				st_watch_until=$(($(date +%s) + watch_single))
				write_state
				watch_and_finish
			fi
			log "interrupted during single-container replace to $st_target_ver; attempting recovery"
			do_rollback "interrupted during replace" || :
			exit 1
			;;
		watching)
			log "resuming watch for $st_target_ver"
			watch_and_finish
			;;
		rolling_back)
			log "resuming rollback from $st_target_ver"
			do_rollback "resumed after interruption" || :
			exit 1
			;;
		runner_update)
			log "resuming runner update for $st_target_ver"
			if update_runners; then
				prune_kura_images runners
				rm -f "$state_file"
				exit 0
			fi
			rm -f "$state_file"
			exit 1
			;;
		*)
			rm -f "$state_file"
			die "unknown saved phase: $st_phase"
			;;
	esac
fi

layout=$(detect_mode)
if [ "$layout" = "blue-green" ]; then
	old_slot=$(active_bg_slot) || die "cannot determine active slot from $(upstream_path)"
	if [ "$old_slot" = "blue" ]; then
		new_slot="green"
		old_dig_var="KURA_BLUE_DIGEST"
	else
		new_slot="blue"
		old_dig_var="KURA_GREEN_DIGEST"
	fi
	active_svc="kura-$old_slot"
	active_prof="$old_slot"
	is_running "$active_svc" --profile "$active_prof" || die "$active_svc is not running"
	flush_pending_reports "$active_svc" "$active_prof"
	next_json=$(compose --profile "$active_prof" exec -T "$active_svc" /usr/local/bin/kura autoupdate next --layout "$layout") || die "kura autoupdate next failed"
else
	old_slot=""
	new_slot=""
	old_dig_var="KURA_DIGEST"
	active_svc="kura"
	active_prof=""
	is_running "$active_svc" || die "$active_svc is not running"
	flush_pending_reports "$active_svc" "$active_prof"
	next_json=$(compose exec -T "$active_svc" /usr/local/bin/kura autoupdate next --layout "$layout") || die "kura autoupdate next failed"
fi

action=$(json_str "$next_json" action)
if [ "$action" = "bad_signature" ]; then
	bad_ver=$(json_str "$next_json" version)
	die "release signature verification failed for ${bad_ver:-unknown}; refusing to install"
fi
if [ "$action" != "install" ]; then
	exit 0
fi

target_ver=$(json_str "$next_json" version)
running_ver=$(json_str "$next_json" running_version)
target_digest=$(json_image_digest "$next_json" kura)
runner_digest=$(json_image_digest "$next_json" kura-runner)
builder_digest=$(json_image_digest "$next_json" kura-builder)
changeover_ok=0
[ "$(json_bool "$next_json" changeover_allowed)" = "true" ] && changeover_ok=1
needs_approval=0
[ "$(json_bool "$next_json" needs_approval)" = "true" ] && needs_approval=1
install_now=0
[ "$(json_bool "$next_json" install_now)" = "true" ] && install_now=1

valid_version "$target_ver" || die "invalid target version from next: $target_ver"
valid_digest "$target_digest" || die "invalid kura image digest from next"

if is_rejected "$target_ver" && [ "$install_now" -ne 1 ]; then
	log "skipping $target_ver (recorded in .autoupdate-rejected)"
	exit 0
fi

if [ "$layout" = "blue-green" ] && [ "$changeover_ok" -ne 1 ]; then
	report_state "$active_svc" "$active_prof" "failed" "$target_ver" "cannot change over from $running_ver side by side"
	die "cannot change over from $running_ver to $target_ver side by side; upgrade with stop and start"
fi

check_image_space "$active_svc" "$active_prof" "$target_ver"

if ! make_backup_and_verify "$active_svc" "$active_prof"; then
	report_state "$active_svc" "$active_prof" "failed" "$target_ver" "backup failed or not enough free disk space"
	die "backup or disk space check failed; keeping current version"
fi

old_digest_raw=$(read_env_var "$dir/.env" "$old_dig_var")
old_digest=${old_digest_raw#@}
valid_digest "$old_digest" || old_digest=""

st_phase="switching"
st_mode="$layout"
st_target_ver="$target_ver"
st_target_digest="$target_digest"
st_runner_digest="$runner_digest"
st_builder_digest="$builder_digest"
st_old_ver="$running_ver"
st_old_digest="$old_digest"
st_old_slot="$old_slot"
st_new_slot="$new_slot"
st_new_cid=""
st_watch_until=0
st_unhealthy=0
st_restart_base=0
st_changeover_ok="$changeover_ok"
st_needs_approval="$needs_approval"

report_state "$active_svc" "$active_prof" "started" "$target_ver"

if [ "$layout" = "blue-green" ]; then
	write_state
	if ! call_changeover_forward "$target_ver" "$target_digest"; then
		rm -f "$state_file"
		report_state "$active_svc" "$active_prof" "failed" "$target_ver" "changeover failed; previous version stays active"
		die "changeover to $target_ver failed; previous version stays active"
	fi
	st_new_cid=$(compose --profile "$new_slot" ps -q "kura-$new_slot" 2>/dev/null | head -n 1 || true)
	if [ -n "$st_new_cid" ]; then
		st_restart_base=$(docker inspect --format '{{.RestartCount}}' "$st_new_cid" 2>/dev/null || printf '0')
		case "$st_restart_base" in
			''|*[!0-9]*) st_restart_base=0 ;;
		esac
	fi
	st_phase="watching"
	st_watch_until=$(($(date +%s) + watch_bg))
	write_state
	watch_and_finish
fi

# Single-container update: pull first, record state, stop, start new version, wait ready, watch 5 minutes.
target_dig_ref="@$target_digest"
if ! with_env KURA_VERSION="$target_ver" KURA_DIGEST="$target_dig_ref" -- \
	pull_in "$dir" kura; then
	report_state kura "" "failed" "$target_ver" "image pull failed; previous version stays running"
	die "pull failed for $target_ver; keeping current version"
fi

st_phase="replacing"
write_state

compose stop kura || :
if ! save_env_var "$dir" KURA_VERSION "$target_ver" 0 || ! save_env_var "$dir" KURA_DIGEST "$target_dig_ref" 0; then
	old_dig_ref=""
	valid_digest "$old_digest" && old_dig_ref="@$old_digest"
	with_env KURA_VERSION="$running_ver" KURA_DIGEST="$old_dig_ref" -- \
		compose up -d --no-deps --force-recreate kura >/dev/null 2>&1 || :
	rm -f "$state_file"
	report_state kura "" "failed" "$target_ver" "could not update .env"
	die "could not update .env for $target_ver"
fi

if ! with_env KURA_VERSION="$target_ver" KURA_DIGEST="$target_dig_ref" -- \
	compose up -d --no-deps --force-recreate kura; then
	do_rollback "failed to start new container" || :
	exit 1
fi
if ! wait_single_ready kura; then
	compose logs --tail 50 kura >&2 || :
	do_rollback "new container did not answer ready within ${timeout}s" || :
	exit 1
fi

st_new_cid=$(compose ps -q kura 2>/dev/null | head -n 1 || true)
if [ -n "$st_new_cid" ]; then
	st_restart_base=$(docker inspect --format '{{.RestartCount}}' "$st_new_cid" 2>/dev/null || printf '0')
	case "$st_restart_base" in
		''|*[!0-9]*) st_restart_base=0 ;;
	esac
fi
st_phase="watching"
st_watch_until=$(($(date +%s) + watch_single))
write_state
watch_and_finish
