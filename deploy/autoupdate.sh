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
		-h|--help) usage; exit 0 ;;
		*) die "unknown option: $1 (see --help)" ;;
	esac
done

for num in "$timeout" "$watch_bg" "$watch_single" "$poll_interval" "$runner_wait"; do
	case "$num" in
		''|*[!0-9]*) die "time values must be non-negative integers" ;;
	esac
done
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
images_file="$dir/.autoupdate-images"
lock_path="$dir/.autoupdate.lock"
space_refusal_msg=""
tmp_state=""
tmp_env=""
tmp_aux=""
have_mkdir_lock=0

cleanup() {
	[ -n "$tmp_state" ] && rm -f "$tmp_state" 2>/dev/null || :
	[ -n "$tmp_env" ] && rm -f "$tmp_env" 2>/dev/null || :
	[ -n "$tmp_aux" ] && rm -f "$tmp_aux" 2>/dev/null || :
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
OLD_SERVER_IMAGE_ID=${st_old_server_id}
OLD_RUNNER_DIGEST=${st_old_runner_digest}
OLD_RUNNER_IMAGE_IDS=${st_old_runner_ids}
OLD_BUILDER_DIGEST=${st_old_builder_digest}
OLD_BUILDER_IMAGE_IDS=${st_old_builder_ids}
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
	st_old_server_id=$(read_state_var OLD_SERVER_IMAGE_ID)
	st_old_runner_digest=$(read_state_var OLD_RUNNER_DIGEST)
	st_old_runner_ids=$(read_state_var OLD_RUNNER_IMAGE_IDS)
	st_old_builder_digest=$(read_state_var OLD_BUILDER_DIGEST)
	st_old_builder_ids=$(read_state_var OLD_BUILDER_IMAGE_IDS)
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

free_bytes_of() {
	path=$1
	kb=$(df -Pk "$path" 2>/dev/null | awk 'NR==2 {print $4}')
	case "$kb" in
		''|*[!0-9]*) return 1 ;;
	esac
	printf '%s\n' "$((kb * 1024))"
}

# Reads one key from .autoupdate-images (previous version image references).
read_image_record_var() {
	key=$1
	[ -f "$images_file" ] || return 0
	LC_ALL=C awk -v key="$key" '
		index($0, key "=") == 1 {
			print substr($0, length(key) + 2)
			exit
		}
	' "$images_file"
}

write_image_record() {
	w_kd=$1
	w_ki=$2
	w_rd=$3
	w_ri=$4
	w_bd=$5
	w_bi=$6
	old_umask=$(umask)
	umask 077
	tmp_aux="$dir/.autoupdate-images.tmp.$$"
	cat >"$tmp_aux" <<EOF
PREV_KURA_DIGEST=${w_kd}
PREV_KURA_ID=${w_ki}
PREV_RUNNER_DIGEST=${w_rd}
PREV_RUNNER_ID=${w_ri}
PREV_BUILDER_DIGEST=${w_bd}
PREV_BUILDER_ID=${w_bi}
EOF
	chmod 600 "$tmp_aux"
	mv -f "$tmp_aux" "$images_file"
	umask "$old_umask"
	tmp_aux=""
}

# Strips @digest and :tag while preserving registry ports (host:port/repo).
image_repo_of() {
	ref=$1
	ref=${ref%%@*}
	base=${ref##*/}
	case "$base" in
		*:*) ref=${ref%:*} ;;
	esac
	printf '%s\n' "$ref"
}

unique_words() {
	printf '%s\n' "$*" | tr ' \t\r\n' '\n\n\n\n' | awk 'NF && !seen[$0]++' | tr '\n' ' ' | sed 's/ *$//'
}

# Reads resolved image repositories for exact service names from compose config.
compose_repos_for_services() {
	c_dir=$1
	c_ver=$2
	c_svcs=$3
	shift 3
	if [ -n "$c_ver" ]; then
		cfg=$(with_env KURA_VERSION="$c_ver" -- compose_in "$c_dir" "$@" config 2>/dev/null) || return 1
	else
		cfg=$(compose_in "$c_dir" "$@" config 2>/dev/null) || return 1
	fi
	printf '%s\n' "$cfg" | awk -v svcs="$c_svcs" '
		BEGIN {
			n = split(svcs, arr, /[ \t]+/)
			for (i = 1; i <= n; i++) if (arr[i] != "") want[arr[i]] = 1
			in_services = 0
			svc_indent = -1
			prop_indent = -1
			cur_svc = ""
		}
		/^[[:space:]]*#/ || /^[[:space:]]*$/ { next }
		{
			match($0, /^[ ]*/)
			ind = RLENGTH
			line = substr($0, ind + 1)
			if (ind == 0) {
				in_services = (line ~ /^services:[[:space:]]*$/)
				svc_indent = -1
				prop_indent = -1
				cur_svc = ""
				next
			}
			if (!in_services) next
			if (svc_indent < 0) svc_indent = ind
			if (ind == svc_indent) {
				prop_indent = -1
				cur_svc = ""
				if (match(line, /^[A-Za-z0-9_.-]+:/)) {
					name = substr(line, 1, RLENGTH - 1)
					if (name in want) cur_svc = name
				}
				next
			}
			if (cur_svc != "") {
				if (prop_indent < 0 && ind > svc_indent) prop_indent = ind
				if (ind == prop_indent && index(line, "image:") == 1) {
					val = substr(line, 7)
					sub(/^[[:space:]]+/, "", val)
					sub(/[[:space:]]+$/, "", val)
					if ((substr(val, 1, 1) == "\"" && substr(val, length(val), 1) == "\"") ||
						(substr(val, 1, 1) == "'"'"'" && substr(val, length(val), 1) == "'"'"'")) {
						val = substr(val, 2, length(val) - 2)
					}
					if (val != "") print val
				}
			}
		}
	' | while IFS= read -r img; do
		[ -n "$img" ] && image_repo_of "$img"
	done | awk 'NF && !seen[$0]++'
}

runner_service_list() {
	if [ -n "$runner_services" ]; then
		printf '%s\n' "$runner_services"
	elif [ -n "$runner_dir" ] && [ -f "$runner_dir/compose.yaml" ]; then
		awk '/^  runner-[A-Za-z0-9_-]+:/ { sub(/^  /, ""); sub(/:.*/, ""); print }' "$runner_dir/compose.yaml" | tr '\n' ' ' | sed 's/ *$//'
	fi
}

server_managed_repos() {
	srv_mode=$1
	srv_ver=${2:-}
	if [ "$srv_mode" = "blue-green" ]; then
		compose_repos_for_services "$dir" "$srv_ver" "kura-blue kura-green" --profile blue --profile green
	else
		compose_repos_for_services "$dir" "$srv_ver" "kura"
	fi
}

# Echoes "runner:<repo>" and (when KURA_BUILDER_IMAGE is empty) "builder:<repo>".
runner_managed_repos() {
	rm_ver=${1:-}
	[ -n "$runner_dir" ] && [ -f "$runner_dir/compose.yaml" ] || return 0
	rm_svcs=$(runner_service_list)
	[ -n "$rm_svcs" ] || return 0
	[ -n "$rm_ver" ] || rm_ver="0.0.0"

	rm_r_list=""
	rm_b_list=""
	rm_custom=$(read_env_var "$runner_dir/.env" KURA_BUILDER_IMAGE)
	rm_custom_repo=""
	[ -n "$rm_custom" ] && rm_custom_repo=$(image_repo_of "$rm_custom")

	for rm_r in $rm_svcs; do
		rm_r_list="$rm_r_list $rm_r"
		if [ -z "$rm_custom" ]; then
			rm_suf=${rm_r#runner-}
			grep -Eq "^  builder-${rm_suf}:" "$runner_dir/compose.yaml" && rm_b_list="$rm_b_list builder-$rm_suf"
			grep -Eq "^  proxy-${rm_suf}:" "$runner_dir/compose.yaml" && rm_b_list="$rm_b_list proxy-$rm_suf"
		fi
	done

	if rm_r_repos=$(compose_repos_for_services "$runner_dir" "$rm_ver" "$rm_r_list"); then
		printf '%s\n' "$rm_r_repos" | while IFS= read -r repo; do
			if [ -n "$repo" ] && [ "$repo" != "$rm_custom_repo" ]; then
				printf 'runner:%s\n' "$repo"
			fi
		done
	else
		warn "could not read runner image repository from $runner_dir/compose.yaml"
	fi
	if [ -n "$rm_b_list" ]; then
		if rm_b_repos=$(compose_repos_for_services "$runner_dir" "$rm_ver" "$rm_b_list"); then
			printf '%s\n' "$rm_b_repos" | while IFS= read -r repo; do
				if [ -n "$repo" ]; then
					printf 'builder:%s\n' "$repo"
				fi
			done
		else
			warn "could not read builder image repository from $runner_dir/compose.yaml"
		fi
	fi
}

container_image_ids() {
	ci_dir=$1
	ci_svc=$2
	ci_prof=${3:-}
	if [ -n "$ci_prof" ]; then
		ci_cids=$(compose_in "$ci_dir" --profile "$ci_prof" ps -q "$ci_svc" 2>/dev/null) || return 0
	else
		ci_cids=$(compose_in "$ci_dir" ps -q "$ci_svc" 2>/dev/null) || return 0
	fi
	[ -n "$ci_cids" ] || return 0
	# shellcheck disable=SC2086
	docker inspect --type container --format '{{.Image}}' $ci_cids 2>/dev/null | awk 'NF && !seen[$0]++'
}

all_container_image_ids() {
	ac_cids=$(docker ps -aq --no-trunc 2>/dev/null) || return 1
	[ -n "$ac_cids" ] || return 0
	# shellcheck disable=SC2086
	ac_raw=$(docker inspect --type container --format '{{.Image}}' $ac_cids 2>/dev/null) || true
	ac_ids=$(printf '%s\n' "$ac_raw" | awk 'NF && !seen[$0]++')
	[ -n "$ac_ids" ] || return 1
	printf '%s\n' "$ac_ids"
}

# Captures runner and builder digests and image IDs before update_runners replaces
# containers and overwrites KURA_RUNNER_DIGEST / KURA_BUILDER_DIGEST in .env.
capture_old_runner_images() {
	[ -n "$runner_dir" ] && [ -f "$runner_dir/compose.yaml" ] || return 0
	co_custom=$(read_env_var "$runner_dir/.env" KURA_BUILDER_IMAGE)
	if [ -z "$st_old_runner_digest" ]; then
		co_raw=$(read_env_var "$runner_dir/.env" KURA_RUNNER_DIGEST)
		co_dig=${co_raw#@}
		valid_digest "$co_dig" && st_old_runner_digest=$co_dig
	fi
	if [ -z "$co_custom" ] && [ -z "$st_old_builder_digest" ]; then
		co_raw=$(read_env_var "$runner_dir/.env" KURA_BUILDER_DIGEST)
		co_dig=${co_raw#@}
		valid_digest "$co_dig" && st_old_builder_digest=$co_dig
	fi

	co_svcs=$(runner_service_list)
	[ -n "$co_svcs" ] || return 0
	co_r_ids=$st_old_runner_ids
	co_b_ids=$st_old_builder_ids
	for co_rsvc in $co_svcs; do
		if [ -z "$st_old_runner_ids" ]; then
			co_cids=$(runner_compose ps -q "$co_rsvc" 2>/dev/null || true)
			co_cnt=$(printf '%s\n' "$co_cids" | grep -c . || true)
			if [ "$co_cnt" -eq 2 ]; then
				# shellcheck disable=SC2086
				co_old=$(docker inspect --format '{{.Created}} {{.Id}}' $co_cids 2>/dev/null | sort | head -n 1 | awk '{print $2}')
				if [ -n "$co_old" ]; then
					co_img=$(docker inspect --type container --format '{{.Image}}' "$co_old" 2>/dev/null | head -n 1 || true)
					[ -n "$co_img" ] && co_r_ids="$co_r_ids $co_img"
				fi
			elif [ "$co_cnt" -eq 1 ]; then
				co_img=$(docker inspect --type container --format '{{.Image}}' "$co_cids" 2>/dev/null | head -n 1 || true)
				[ -n "$co_img" ] && co_r_ids="$co_r_ids $co_img"
			fi
		fi
		if [ -z "$co_custom" ] && [ -z "$st_old_builder_ids" ]; then
			co_suf=${co_rsvc#runner-}
			for co_bp in "builder-$co_suf" "proxy-$co_suf"; do
				if grep -Eq "^  ${co_bp}:" "$runner_dir/compose.yaml"; then
					co_bp_imgs=$(container_image_ids "$runner_dir" "$co_bp" "" | tr '\n' ' ')
					[ -n "$co_bp_imgs" ] && co_b_ids="$co_b_ids $co_bp_imgs"
				fi
			done
		fi
	done
	st_old_runner_ids=$(unique_words "$co_r_ids")
	st_old_builder_ids=$(unique_words "$co_b_ids")
}

# Saves previous image digests/IDs to .autoupdate-images after a successful update
# so the pre-pull check on the next run still knows the previous version.
record_prev_images() {
	rp_with_runner=$1
	rp_kd=$(read_image_record_var PREV_KURA_DIGEST)
	rp_ki=$(read_image_record_var PREV_KURA_ID)
	rp_rd=$(read_image_record_var PREV_RUNNER_DIGEST)
	rp_ri=$(read_image_record_var PREV_RUNNER_ID)
	rp_bd=$(read_image_record_var PREV_BUILDER_DIGEST)
	rp_bi=$(read_image_record_var PREV_BUILDER_ID)

	if [ -n "$st_old_digest" ] || [ -n "$st_old_server_id" ]; then
		if [ "$st_old_digest" != "$st_target_digest" ] || { [ -z "$rp_kd" ] && [ -z "$rp_ki" ]; }; then
			rp_kd=$st_old_digest
			rp_ki=$st_old_server_id
		fi
	fi
	if [ "$rp_with_runner" -eq 1 ] && [ -n "$runner_dir" ]; then
		rp_custom=$(read_env_var "$runner_dir/.env" KURA_BUILDER_IMAGE)
		if [ -n "$st_old_runner_digest" ] || [ -n "$st_old_runner_ids" ]; then
			if [ "$st_old_runner_digest" != "$st_runner_digest" ] || { [ -z "$rp_rd" ] && [ -z "$rp_ri" ]; }; then
				rp_rd=$st_old_runner_digest
				rp_ri=$st_old_runner_ids
			fi
		fi
		if [ -z "$rp_custom" ] && { [ -n "$st_old_builder_digest" ] || [ -n "$st_old_builder_ids" ]; }; then
			if [ "$st_old_builder_digest" != "$st_builder_digest" ] || { [ -z "$rp_bd" ] && [ -z "$rp_bi" ]; }; then
				rp_bd=$st_old_builder_digest
				rp_bi=$st_old_builder_ids
			fi
		fi
	fi
	write_image_record "$rp_kd" "$rp_ki" "$rp_rd" "$rp_ri" "$rp_bd" "$rp_bi"
}

# Prints a byte count in MiB/GiB/KiB for logs and refusals.
human_bytes() {
	awk -v b="$1" 'BEGIN {
		if (b >= 1073741824) printf "%.2f GiB\n", b / 1073741824
		else if (b >= 1048576) printf "%.1f MiB\n", b / 1048576
		else if (b >= 1024) printf "%.0f KiB\n", b / 1024
		else printf "%.0f B\n", b
	}'
}

# Finds the directory where Docker stores images: /var/lib/containerd (or root from
# /etc/containerd/config.toml) when the containerd image store is active, otherwise
# DockerRootDir from docker info.
docker_image_store_dir() {
	di_out=$(docker info --format '{{.DockerRootDir}}|{{.DriverStatus}}' 2>/dev/null) || return 1
	di_root=${di_out%%|*}
	di_status=${di_out#*|}
	case "$di_status" in
		*io.containerd.snapshotter.v1*)
			di_cd_root="/var/lib/containerd"
			if [ -r /etc/containerd/config.toml ]; then
				di_parsed=$(awk '
					/^[[:space:]]*#/ || /^[[:space:]]*$/ { next }
					/^[[:space:]]*\[/ { exit }
					/^[[:space:]]*root[[:space:]]*=/ {
						sub(/^[[:space:]]*root[[:space:]]*=[[:space:]]*/, "")
						sub(/[[:space:]]*(#.*)?$/, "")
						if ((substr($0, 1, 1) == "\"" && substr($0, length($0), 1) == "\"") ||
							(substr($0, 1, 1) == "'"'"'" && substr($0, length($0), 1) == "'"'"'")) {
							$0 = substr($0, 2, length($0) - 2)
						}
						if ($0 != "") print
						exit
					}
				' /etc/containerd/config.toml 2>/dev/null || true)
				[ -n "$di_parsed" ] && di_cd_root=$di_parsed
			fi
			printf '%s\n' "$di_cd_root"
			return 0
			;;
	esac
	[ -n "$di_root" ] || return 1
	printf '%s\n' "$di_root"
}

# Removes unused old images belonging strictly to this installation's managed
# repositories (kura, and kura-runner / kura-builder when --runner-dir is set and
# KURA_BUILDER_IMAGE is unset). Never uses -f or prune.
# Mode: "pre" (before pulling; current is running, previous comes from .autoupdate-images)
#   or "post" (after healthy update; current is running, previous comes from st_old_*).
prune_old_images() {
	po_mode=$1
	po_with_runner=$2
	po_ver=${st_target_ver:-${running_ver:-}}
	po_mode_layout=${st_mode:-$(detect_mode)}

	po_roles=""
	if po_s_repos=$(server_managed_repos "$po_mode_layout" "$po_ver"); then
		while IFS= read -r repo; do
			if [ -n "$repo" ]; then
				po_roles="${po_roles}kura:${repo}
"
			fi
		done <<EOF
$po_s_repos
EOF
	else
		warn "could not read server image repository from $compose_file; skipping old image cleanup"
		return 0
	fi
	if [ "$po_with_runner" -eq 1 ] && [ -n "$runner_dir" ] && [ -f "$runner_dir/compose.yaml" ]; then
		po_r_roles=$(runner_managed_repos "$po_ver") || true
		if [ -n "$po_r_roles" ]; then
			po_roles="${po_roles}${po_r_roles}
"
		fi
	fi
	po_roles=$(printf '%s' "$po_roles" | awk 'NF && !seen[$0]++')
	[ -n "$po_roles" ] || return 0

	po_in_use=$(all_container_image_ids) || {
		warn "cannot list container images; skipping old image cleanup"
		return 0
	}
	po_ls=$(docker image ls --all --digests --no-trunc --format '{{.ID}}{{"\t"}}{{.Repository}}{{"\t"}}{{.Tag}}{{"\t"}}{{.Digest}}' 2>/dev/null) || {
		warn "cannot list images; skipping old image cleanup"
		return 0
	}
	[ -n "$po_ls" ] || return 0

	po_repos=$(printf '%s\n' "$po_roles" | cut -d: -f2- | awk 'NF && !seen[$0]++')
	po_matched_ls=$(
		{
			printf '%s\n' "$po_repos" | awk 'NF { printf "REPO\t%s\n", $0 }'
			printf '%s\n' "$po_ls" | awk 'NF { printf "LS\t%s\n", $0 }'
		} | awk -F'\t' '
			$1 == "REPO" { want[$2] = 1; next }
			$1 == "LS" && ($3 in want) && $2 != "" {
				printf "%s\t%s\t%s\t%s\n", $2, $3, $4, $5
			}
		'
	)
	[ -n "$po_matched_ls" ] || return 0

	# Collect per-role protected digests, protected IDs, and whether a previous image is recorded.
	po_rec_kd=$(read_image_record_var PREV_KURA_DIGEST)
	po_rec_ki=$(read_image_record_var PREV_KURA_ID)
	po_rec_rd=$(read_image_record_var PREV_RUNNER_DIGEST)
	po_rec_ri=$(read_image_record_var PREV_RUNNER_ID)
	po_rec_bd=$(read_image_record_var PREV_BUILDER_DIGEST)
	po_rec_bi=$(read_image_record_var PREV_BUILDER_ID)

	po_keep_digests=""
	po_keep_ids=""
	po_curr_digests=""
	po_curr_ids=""
	po_has_prev=""

	while IFS= read -r entry; do
		[ -n "$entry" ] || continue
		p_role=${entry%%:*}
		p_repo=${entry#*:}
		case "$p_role" in
			kura)
				if [ "$po_mode" = "pre" ]; then
					[ -n "$st_old_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_old_digest}
"
					[ -n "$st_target_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_target_digest}
"
					[ -n "$st_old_server_id" ] && po_curr_ids="${po_curr_ids}${p_repo}|${st_old_server_id}
"
					if [ -n "$po_rec_kd" ] || [ -n "$po_rec_ki" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$po_rec_kd" ] && po_keep_digests="${po_keep_digests}${p_repo}@${po_rec_kd}
"
						for pid in $po_rec_ki; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					fi
				else
					[ -n "$st_target_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_target_digest}
"
					if [ -n "$st_old_digest" ] || [ -n "$st_old_server_id" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$st_old_digest" ] && po_keep_digests="${po_keep_digests}${p_repo}@${st_old_digest}
"
						for pid in $st_old_server_id; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					elif [ -n "$po_rec_kd" ] || [ -n "$po_rec_ki" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$po_rec_kd" ] && po_keep_digests="${po_keep_digests}${p_repo}@${po_rec_kd}
"
						for pid in $po_rec_ki; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					fi
				fi
				;;
			runner)
				if [ "$po_mode" = "pre" ]; then
					[ -n "$st_old_runner_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_old_runner_digest}
"
					[ -n "$st_runner_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_runner_digest}
"
					for cid in $st_old_runner_ids; do po_curr_ids="${po_curr_ids}${p_repo}|${cid}
"; done
					if [ -n "$po_rec_rd" ] || [ -n "$po_rec_ri" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$po_rec_rd" ] && po_keep_digests="${po_keep_digests}${p_repo}@${po_rec_rd}
"
						for pid in $po_rec_ri; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					fi
				else
					[ -n "$st_runner_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_runner_digest}
"
					if [ -n "$st_old_runner_digest" ] || [ -n "$st_old_runner_ids" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$st_old_runner_digest" ] && po_keep_digests="${po_keep_digests}${p_repo}@${st_old_runner_digest}
"
						for pid in $st_old_runner_ids; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					elif [ -n "$po_rec_rd" ] || [ -n "$po_rec_ri" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$po_rec_rd" ] && po_keep_digests="${po_keep_digests}${p_repo}@${po_rec_rd}
"
						for pid in $po_rec_ri; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					fi
				fi
				;;
			builder)
				if [ "$po_mode" = "pre" ]; then
					[ -n "$st_old_builder_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_old_builder_digest}
"
					[ -n "$st_builder_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_builder_digest}
"
					for cid in $st_old_builder_ids; do po_curr_ids="${po_curr_ids}${p_repo}|${cid}
"; done
					if [ -n "$po_rec_bd" ] || [ -n "$po_rec_bi" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$po_rec_bd" ] && po_keep_digests="${po_keep_digests}${p_repo}@${po_rec_bd}
"
						for pid in $po_rec_bi; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					fi
				else
					[ -n "$st_builder_digest" ] && po_curr_digests="${po_curr_digests}${p_repo}@${st_builder_digest}
"
					if [ -n "$st_old_builder_digest" ] || [ -n "$st_old_builder_ids" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$st_old_builder_digest" ] && po_keep_digests="${po_keep_digests}${p_repo}@${st_old_builder_digest}
"
						for pid in $st_old_builder_ids; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					elif [ -n "$po_rec_bd" ] || [ -n "$po_rec_bi" ]; then
						po_has_prev="${po_has_prev}${p_repo}
"
						[ -n "$po_rec_bd" ] && po_keep_digests="${po_keep_digests}${p_repo}@${po_rec_bd}
"
						for pid in $po_rec_bi; do po_keep_ids="${po_keep_ids}${p_repo}|${pid}
"; done
					fi
				fi
				;;
		esac
	done <<EOF
$po_roles
EOF

	po_cand_ids=$(printf '%s\n' "$po_matched_ls" | awk -F'\t' '!seen[$1]++ { print $1 }' | tr '\n' ' ')
	# shellcheck disable=SC2086
	po_inspect=$(docker image inspect --format '{{.Id}}{{"\t"}}{{.Created}}{{"\t"}}{{range .RepoTags}}{{.}} {{end}}{{"\t"}}{{range .RepoDigests}}{{.}} {{end}}' $po_cand_ids 2>/dev/null || true)
	if [ -z "$po_inspect" ]; then
		po_inspect=""
		for pid in $po_cand_ids; do
			pi_line=$(docker image inspect --format '{{.Id}}{{"\t"}}{{.Created}}{{"\t"}}{{range .RepoTags}}{{.}} {{end}}{{"\t"}}{{range .RepoDigests}}{{.}} {{end}}' "$pid" 2>/dev/null || true)
			[ -n "$pi_line" ] && po_inspect="${po_inspect}${pi_line}
"
		done
	fi

	# Decide which image IDs to remove and which managed refs belong to each.
	# Pass all lists as tagged lines on stdin so newlines/backslashes are safe in every awk.
	# Output lines: KEEP|<id> or REMOVE|<id>|<tags>|<digests>
	po_plan=$(
		{
			printf '%s\n' "$po_repos" | awk 'NF { printf "REPO\t%s\n", $0 }'
			printf '%s\n' "$po_in_use" | awk 'NF { printf "INUSE\t%s\n", $0 }'
			printf '%s\n' "$po_keep_digests" | awk 'NF { printf "KEEPD\t%s\n", $0 }'
			printf '%s\n' "$po_keep_ids" | awk 'NF { printf "KEEPI\t%s\n", $0 }'
			printf '%s\n' "$po_curr_digests" | awk 'NF { printf "CURRD\t%s\n", $0 }'
			printf '%s\n' "$po_curr_ids" | awk 'NF { printf "CURRI\t%s\n", $0 }'
			printf '%s\n' "$po_has_prev" | awk 'NF { printf "HPREV\t%s\n", $0 }'
			printf '%s\n' "$po_matched_ls" | awk 'NF { printf "LS\t%s\n", $0 }'
			printf '%s\n' "$po_inspect" | awk 'NF { printf "INSP\t%s\n", $0 }'
		} | awk -F'\t' '
		function is_leap(y) {
			return (y % 4 == 0 && (y % 100 != 0 || y % 400 == 0))
		}
		function rfc3339_key(s,    y, mo, d, h, mi, se, frac, rest, off_sign, off_s, days, i, md, epoch) {
			if (!match(s, /^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]/)) return "000000000000.000000000"
			y = substr(s, 1, 4) + 0
			mo = substr(s, 6, 2) + 0
			d = substr(s, 9, 2) + 0
			h = substr(s, 12, 2) + 0
			mi = substr(s, 15, 2) + 0
			se = substr(s, 18, 2) + 0
			rest = substr(s, 20)
			frac = "000000000"
			if (substr(rest, 1, 1) == ".") {
				rest = substr(rest, 2)
				match(rest, /^[0-9]+/)
				frac = substr(rest, 1, RLENGTH) "000000000"
				frac = substr(frac, 1, 9)
				rest = substr(rest, RLENGTH + 1)
			}
			off_s = 0
			if (substr(rest, 1, 1) == "+" || substr(rest, 1, 1) == "-") {
				off_sign = (substr(rest, 1, 1) == "+") ? 1 : -1
				if (match(substr(rest, 2), /^[0-9][0-9]:[0-9][0-9]/)) {
					off_s = off_sign * ((substr(rest, 2, 2) + 0) * 3600 + (substr(rest, 5, 2) + 0) * 60)
				}
			}
			days = 0
			for (i = 1970; i < y; i++) days += is_leap(i) ? 366 : 365
			md[1]=31; md[2]=is_leap(y)?29:28; md[3]=31; md[4]=30; md[5]=31; md[6]=30
			md[7]=31; md[8]=31; md[9]=30; md[10]=31; md[11]=30; md[12]=31
			for (i = 1; i < mo; i++) days += md[i]
			days += (d - 1)
			epoch = (days * 86400) + (h * 3600) + (mi * 60) + se - off_s
			return sprintf("%012.0f.%s", epoch, frac)
		}
		function repo_of(ref,    b, p) {
			p = index(ref, "@")
			if (p > 0) ref = substr(ref, 1, p - 1)
			b = ref
			while ((p = index(b, "/")) > 0) b = substr(b, p + 1)
			if (index(b, ":") > 0) {
				sub(/:[^:\/]*$/, "", ref)
			}
			return ref
		}
		function add_uniq(map, id, val,    k) {
			if (val == "" || index(val, "<none>") > 0) return
			k = id SUBSEP val
			if (!(k in seen_ref)) {
				seen_ref[k] = 1
				map[id] = (map[id] == "") ? val : map[id] " " val
			}
		}
		$1 == "REPO" { managed[$2] = 1; next }
		$1 == "INUSE" { used[$2] = 1; next }
		$1 == "KEEPD" { kdig[tolower($2)] = 1; next }
		$1 == "KEEPI" { kid[$2] = 1; next }
		$1 == "CURRD" { cdig[tolower($2)] = 1; next }
		$1 == "CURRI" { cid[$2] = 1; next }
		$1 == "HPREV" { hprev[$2] = 1; next }
		$1 == "LS" {
			id = $2; repo = $3; tag = $4; dig = tolower($5)
			if (!(repo in managed)) next
			if (!(id in seen_id)) { seen_id[id] = 1; order[++nord] = id }
			pair = repo "|" id
			if (!(pair in seen_pair)) { seen_pair[pair] = 1; id_repos[id] = (id_repos[id] == "") ? repo : id_repos[id] "\n" repo }
			if (tag != "" && tag != "<none>") add_uniq(tags, id, repo ":" tag)
			if (dig != "" && dig != "<none>") add_uniq(digs, id, repo "@" dig)
			if (dig != "" && dig != "<none>") {
				rd = repo "@" dig
				if (rd in kdig) protect[id] = 1
				if (rd in cdig) { protect[id] = 1; is_curr[pair] = 1 }
			}
			if (pair in kid) protect[id] = 1
			if (pair in cid) { protect[id] = 1; is_curr[pair] = 1 }
			if (id in used) protect[id] = 1
			next
		}
		$1 == "INSP" && $2 != "" {
			id = $2
			if (!(id in seen_id)) next
			created[id] = rfc3339_key($3)
			nt = split($4, ts, /[ ]+/)
			for (j = 1; j <= nt; j++) {
				if (ts[j] == "") continue
				r = repo_of(ts[j])
				if (r in managed) {
					add_uniq(tags, id, ts[j])
					pair = r "|" id
					if (!(pair in seen_pair)) { seen_pair[pair] = 1; id_repos[id] = (id_repos[id] == "") ? r : id_repos[id] "\n" r }
				}
			}
			nd = split($5, ds, /[ ]+/)
			for (j = 1; j <= nd; j++) {
				if (ds[j] == "") continue
				r = repo_of(ds[j])
				if (r in managed) {
					dl = tolower(ds[j])
					add_uniq(digs, id, ds[j])
					pair = r "|" id
					if (!(pair in seen_pair)) { seen_pair[pair] = 1; id_repos[id] = (id_repos[id] == "") ? r : id_repos[id] "\n" r }
					if (dl in kdig) protect[id] = 1
					if (dl in cdig) { protect[id] = 1; is_curr[pair] = 1 }
				}
			}
		}
		END {
			# Without a recorded previous image for a repository (first run), keep
			# the newest other image of that repository.
			for (i = 1; i <= nord; i++) {
				id = order[i]
				nr = split(id_repos[id], ra, /\n/)
				for (j = 1; j <= nr; j++) {
					r = ra[j]
					if (r == "" || (r in hprev)) continue
					pair = r "|" id
					if (pair in is_curr) continue
					ck = (id in created) ? created[id] : "000000000000.000000000"
					if (!(r in best_key) || ck > best_key[r] || (ck == best_key[r] && id > best_id[r])) {
						best_key[r] = ck
						best_id[r] = id
					}
				}
			}
			for (r in best_id) protect[best_id[r]] = 1

			for (i = 1; i <= nord; i++) {
				id = order[i]
				if (id in protect) {
					printf "KEEP|%s\n", id
				} else {
					printf "REMOVE|%s|%s|%s\n", id, tags[id], digs[id]
				}
			}
		}
	'
	)

	po_removed=0
	po_kept=0
	while IFS='|' read -r p_act p_id p_tags p_digs; do
		[ -n "$p_act" ] || continue
		if [ "$p_act" = "KEEP" ]; then
			po_kept=$((po_kept + 1))
			continue
		fi
		if [ -z "$p_tags" ] && [ -z "$p_digs" ]; then
			warn "skipping image $p_id: no repository tag or digest found"
			po_kept=$((po_kept + 1))
			continue
		fi
		p_fail=0
		p_did_tag=0
		for p_ref in $p_tags; do
			p_did_tag=1
			if ! p_err=$(docker image rm "$p_ref" 2>&1); then
				warn "could not remove old image $p_ref: $p_err"
				p_fail=1
			fi
		done
		for p_ref in $p_digs; do
			if [ "$p_did_tag" -eq 1 ]; then
				p_left=$(docker image inspect --format '{{range .RepoDigests}}{{.}} {{end}}' "$p_id" 2>/dev/null || true)
				case " $p_left " in
					*" $p_ref "*) ;;
					*) continue ;;
				esac
			fi
			if ! p_err=$(docker image rm "$p_ref" 2>&1); then
				warn "could not remove old image $p_ref: $p_err"
				p_fail=1
			fi
		done
		if [ "$p_fail" -eq 0 ]; then
			po_removed=$((po_removed + 1))
		else
			po_kept=$((po_kept + 1))
		fi
	done <<EOF
$po_plan
EOF
	log "old image cleanup: removed $po_removed, kept $po_kept"
	return 0
}

prune_after_update() {
	pa_with_runner=$1
	prune_old_images post "$pa_with_runner"
}

# Rule: require 1.5x the summed size of the currently installed images that this
# run will pull, plus 256 MiB headroom. The 50% margin covers growth in the new
# release and temporary overlap while layers are pulled and unpacked (on the
# containerd image store, ImageInspect.Size already counts both compressed and
# unpacked layers).
check_image_space() {
	cs_inc_server=$1
	cs_inc_runner=$2
	space_refusal_msg=""

	cs_store=$(docker_image_store_dir) || {
		warn "cannot determine Docker image storage directory; skipping free space check"
		return 0
	}
	cs_free=$(free_bytes_of "$cs_store") || {
		warn "cannot measure free space on $cs_store; skipping free space check"
		return 0
	}

	cs_ids=""
	if [ "$cs_inc_server" -eq 1 ] && [ -n "${st_old_server_id:-}" ]; then
		cs_ids="$cs_ids $st_old_server_id"
	fi
	if [ "$cs_inc_runner" -eq 1 ] && [ -n "$runner_dir" ] && [ -f "$runner_dir/compose.yaml" ]; then
		cs_custom=$(read_env_var "$runner_dir/.env" KURA_BUILDER_IMAGE)
		cs_svcs=$(runner_service_list)
		cs_will_pull=0
		for cs_rsvc in $cs_svcs; do
			cs_cids=$(runner_compose ps -q "$cs_rsvc" 2>/dev/null || true)
			cs_cnt=$(printf '%s\n' "$cs_cids" | grep -c . || true)
			if [ "$cs_cnt" -eq 1 ]; then
				cs_will_pull=1
				break
			fi
		done
		if [ "$cs_will_pull" -eq 1 ]; then
			[ -n "${st_old_runner_ids:-}" ] && cs_ids="$cs_ids $st_old_runner_ids"
			[ -z "$cs_custom" ] && [ -n "${st_old_builder_ids:-}" ] && cs_ids="$cs_ids $st_old_builder_ids"
		fi
	fi
	cs_ids=$(unique_words "$cs_ids")
	[ -n "$cs_ids" ] || return 0

	cs_base=0
	for cs_id in $cs_ids; do
		cs_sz=$(docker image inspect --format '{{.Size}}' "$cs_id" 2>/dev/null | head -n 1 || true)
		case "$cs_sz" in
			''|*[!0-9]*) continue ;;
		esac
		cs_base=$(awk -v a="$cs_base" -v b="$cs_sz" 'BEGIN { printf "%.0f\n", a + b }')
	done
	if [ "$(awk -v b="$cs_base" 'BEGIN { print (b > 0) ? 1 : 0 }')" -ne 1 ]; then
		warn "cannot measure size of installed images; skipping free space check"
		return 0
	fi

	cs_need=$(awk -v b="$cs_base" 'BEGIN { printf "%.0f\n", (b * 1.5) + (256 * 1024 * 1024) }')
	if [ "$(awk -v f="$cs_free" -v n="$cs_need" 'BEGIN { print (f < n) ? 1 : 0 }')" -eq 0 ]; then
		return 0
	fi

	cs_free_h=$(human_bytes "$cs_free")
	cs_need_h=$(human_bytes "$cs_need")
	log "low free space on $cs_store (${cs_free_h} free, ${cs_need_h} needed); removing old images first"
	prune_old_images pre "$cs_inc_runner"

	cs_free=$(free_bytes_of "$cs_store") || {
		warn "cannot measure free space on $cs_store after cleanup; skipping free space check"
		return 0
	}
	if [ "$(awk -v f="$cs_free" -v n="$cs_need" 'BEGIN { print (f < n) ? 1 : 0 }')" -eq 1 ]; then
		cs_free_h=$(human_bytes "$cs_free")
		space_refusal_msg="refusing update: only ${cs_free_h} free on ${cs_store}, need at least ${cs_need_h} to pull new images; free disk space or remove unused containers and images (docker ps -a, docker image ls), keeping the running version"
		return 1
	fi
	log "free space on $cs_store is now $(human_bytes "$cs_free"); continuing"
	return 0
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

	if [ "$st_mode" = "blue-green" ] && [ -z "$st_old_server_id" ] && [ -n "$st_old_slot" ]; then
		st_old_server_id=$(container_image_ids "$dir" "kura-$st_old_slot" "$st_old_slot" | head -n 1 || true)
	fi
	record_prev_images 0
	if [ -n "$runner_dir" ]; then
		capture_old_runner_images
		st_phase="runner_update"
		write_state
		if ! update_runners; then
			rm -f "$state_file"
			warn "Kura $st_target_ver installed, but runner update needs attention"
			exit 1
		fi
		prune_after_update 1
		record_prev_images 1
	else
		prune_after_update 0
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
			capture_old_runner_images
			if ! check_image_space 0 1; then
				warn "$space_refusal_msg"
				rm -f "$state_file"
				exit 1
			fi
			if update_runners; then
				prune_after_update 1
				record_prev_images 1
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

old_digest_raw=$(read_env_var "$dir/.env" "$old_dig_var")
old_digest=${old_digest_raw#@}
valid_digest "$old_digest" || old_digest=""
old_server_id=$(container_image_ids "$dir" "$active_svc" "$active_prof" | head -n 1 || true)

st_phase="switching"
st_mode="$layout"
st_target_ver="$target_ver"
st_target_digest="$target_digest"
st_runner_digest="$runner_digest"
st_builder_digest="$builder_digest"
st_old_ver="$running_ver"
st_old_digest="$old_digest"
st_old_server_id="$old_server_id"
st_old_runner_digest=""
st_old_runner_ids=""
st_old_builder_digest=""
st_old_builder_ids=""
st_old_slot="$old_slot"
st_new_slot="$new_slot"
st_new_cid=""
st_watch_until=0
st_unhealthy=0
st_restart_base=0
st_changeover_ok="$changeover_ok"
st_needs_approval="$needs_approval"
if [ -n "$runner_dir" ]; then
	capture_old_runner_images
fi

if ! check_image_space 1 1; then
	report_state "$active_svc" "$active_prof" "failed" "$target_ver" "$space_refusal_msg"
	die "$space_refusal_msg"
fi

if ! make_backup_and_verify "$active_svc" "$active_prof"; then
	report_state "$active_svc" "$active_prof" "failed" "$target_ver" "backup failed or not enough free disk space"
	die "backup or disk space check failed; keeping current version"
fi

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
