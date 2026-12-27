#!/bin/sh
# Switches Kura (PostgreSQL + Caddy) between kura-blue and kura-green without
# dropping requests. Works from 2.4.0 to a later version (2.3.0 does not hold
# the PostgreSQL advisory lock for background work).
#
# Usage:
#   ./changeover.sh [options] VERSION
#   ./changeover.sh [options] --rollback
#
# Options:
#   --timeout SECONDS      Wait limit for /api/v1/ready (default: 120)
#   --keep-old             Keep the previous container running after the switch
#   --no-pull              Skip pulling the target image before starting it
#   --dir PATH             Directory holding compose.yaml and caddy/ (default: script dir)
#   --digest sha256:HEX    Pin the target image to this manifest digest
#   --upstream-file PATH   Caddy file with the line "reverse_proxy ADDR" or "to ADDR" (default: DIR/caddy/upstream.caddy)
#   --caddy-reload CMD     Reload command for Caddy running on the host (e.g. "sudo systemctl reload caddy")
#   --blue-upstream ADDR   Upstream address for kura-blue (default: kura-blue:8080)
#   --green-upstream ADDR  Upstream address for kura-green (default: kura-green:8080)
#   -h, --help             Show this help text
set -eu

usage() {
	sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
}

die() {
	printf 'changeover: %s\n' "$*" >&2
	exit 1
}

timeout=120
keep_old=0
no_pull=0
rollback=0
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
version=""
digest=""
upstream_file=""
caddy_reload=""
blue_upstream="kura-blue:8080"
green_upstream="kura-green:8080"

while [ $# -gt 0 ]; do
	case "$1" in
		--timeout)
			[ $# -ge 2 ] || die "--timeout needs a number of seconds"
			timeout=$2
			shift 2
			;;
		--keep-old)
			keep_old=1
			shift
			;;
		--no-pull)
			no_pull=1
			shift
			;;
		--rollback)
			rollback=1
			shift
			;;
		--dir)
			[ $# -ge 2 ] || die "--dir needs a directory path"
			dir=$2
			shift 2
			;;
		--digest)
			[ $# -ge 2 ] || die "--digest needs sha256:<64 hex>"
			digest=$2
			shift 2
			;;
		--upstream-file)
			[ $# -ge 2 ] || die "--upstream-file needs a path"
			upstream_file=$2
			shift 2
			;;
		--caddy-reload)
			[ $# -ge 2 ] || die "--caddy-reload needs a command"
			caddy_reload=$2
			shift 2
			;;
		--blue-upstream)
			[ $# -ge 2 ] || die "--blue-upstream needs host:port"
			blue_upstream=$2
			shift 2
			;;
		--green-upstream)
			[ $# -ge 2 ] || die "--green-upstream needs host:port"
			green_upstream=$2
			shift 2
			;;
		-h|--help)
			usage
			exit 0
			;;
		--)
			shift
			break
			;;
		-*)
			die "unknown option: $1 (see --help)"
			;;
		*)
			[ -z "$version" ] || die "unexpected extra argument: $1"
			version=$1
			shift
			;;
	esac
done

if [ $# -gt 0 ]; then
	[ -z "$version" ] || die "unexpected extra argument: $1"
	[ $# -eq 1 ] || die "unexpected extra argument: $2"
	version=$1
fi

case "$timeout" in
	''|0|*[!0-9]*)
		die "--timeout must be a positive integer number of seconds"
		;;
esac

if [ "$rollback" -eq 1 ]; then
	[ -z "$version" ] || die "do not pass a version together with --rollback"
	[ -z "$digest" ] || die "do not pass --digest together with --rollback"
else
	case "$version" in
		''|-*|*[!0-9A-Za-z._+-]*)
			die "pass a valid VERSION (letters, digits, '.', '_', '+', '-') or --rollback"
			;;
	esac
	if [ -n "$digest" ]; then
		printf '%s\n' "$digest" | grep -Eq '^sha256:[0-9a-fA-F]{64}$' || die "--digest must be sha256:<64 hex>"
		digest=$(printf '%s' "$digest" | tr 'A-F' 'a-f')
	fi
fi

for addr in "$blue_upstream" "$green_upstream"; do
	case "$addr" in
		''|*[!0-9A-Za-z._:\[\]-]*)
			die "invalid upstream address: $addr"
			;;
	esac
done
[ "$blue_upstream" != "$green_upstream" ] || die "--blue-upstream and --green-upstream must differ"

compose_file="$dir/compose.yaml"
# Compose reads this file by itself only as long as nobody names one with -f.
override_file=""
for f in "$dir/compose.override.yaml" "$dir/compose.override.yml"; do
	if [ -f "$f" ]; then
		override_file=$f
		break
	fi
done
host_caddy=0
if [ -n "$caddy_reload" ]; then
	host_caddy=1
fi
upstream="$upstream_file"
if [ -z "$upstream" ]; then
	upstream="$dir/caddy/upstream.caddy"
fi
caddyfile="$dir/caddy/Caddyfile"

[ -f "$compose_file" ] || die "missing $compose_file"
if [ "$host_caddy" -eq 0 ]; then
	[ -f "$caddyfile" ] || die "missing $caddyfile"
fi
[ -f "$upstream" ] || die "missing $upstream"

upstream_dir=$(dirname -- "$upstream")
use_sudo=0
if [ "$host_caddy" -eq 1 ] && [ ! -w "$upstream_dir" ]; then
	use_sudo=1
fi

lock_dir="$dir/.changeover.lock"
have_lock=0
tmp_upstream=""
bak_upstream=""
tmp_env=""

remove_file() {
	path=$1
	[ -n "$path" ] || return 0
	if [ "$use_sudo" -eq 1 ] && [ "$path" != "$tmp_env" ]; then
		sudo rm -f "$path" 2>/dev/null || :
	else
		rm -f "$path" 2>/dev/null || :
	fi
}

cleanup() {
	remove_file "$tmp_upstream"
	remove_file "$bak_upstream"
	if [ -n "$tmp_env" ] && [ -f "$tmp_env" ]; then
		rm -f "$tmp_env"
	fi
	if [ "$have_lock" -eq 1 ]; then
		rm -f "$lock_dir/pid" 2>/dev/null || :
		rmdir "$lock_dir" 2>/dev/null || :
	fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if ! mkdir "$lock_dir" 2>/dev/null; then
	# A host that restarted in the middle leaves the lock behind, and nobody would ever remove it.
	lock_pid=$(cat "$lock_dir/pid" 2>/dev/null || :)
	case "$lock_pid" in
		''|*[!0-9]*) die "another change-over is already running ($lock_dir exists)" ;;
	esac
	if ps -p "$lock_pid" -o args= 2>/dev/null | grep -q changeover; then
		die "another change-over is already running (process $lock_pid)"
	fi
	printf 'Taking over the lock of a change-over that was interrupted.\n'
fi
have_lock=1
printf '%s\n' "$$" >"$lock_dir/pid"

compose() {
	if [ -n "$override_file" ]; then
		docker compose --project-directory "$dir" -f "$compose_file" -f "$override_file" "$@"
	else
		docker compose --project-directory "$dir" -f "$compose_file" "$@"
	fi
}

is_running() {
	svc=$1
	shift
	running=$(compose "$@" ps --status running --services 2>/dev/null) || return 1
	printf '%s\n' "$running" | grep -Fxq "$svc"
}

check_ready() {
	svc=$1
	addr=$2
	if [ "$host_caddy" -eq 1 ]; then
		if command -v curl >/dev/null 2>&1; then
			body=$(curl -fsS --max-time 2 "http://${addr}/api/v1/ready" 2>/dev/null) || return 1
		else
			body=$(wget -q -T 2 -O - "http://${addr}/api/v1/ready" 2>/dev/null) || return 1
		fi
	else
		body=$(compose exec -T proxy wget -q -T 2 -O - "http://${svc}:8080/api/v1/ready" 2>/dev/null) || return 1
	fi
	printf '%s\n' "$body" | grep -Eq '"ready"[[:space:]]*:[[:space:]]*true'
}

wait_ready() {
	svc=$1
	addr=$2
	now=$(date +%s)
	deadline=$((now + timeout))
	while :; do
		if check_ready "$svc" "$addr"; then
			return 0
		fi
		now=$(date +%s)
		if [ "$now" -ge "$deadline" ]; then
			return 1
		fi
		sleep 1
	done
}

# Updates one variable line in .env atomically, preserving all other lines byte
# for byte as well as owner and mode. Never prints .env contents.
save_env_var() {
	key=$1
	val=$2
	only_if_present=${3:-0}
	env_file="$dir/.env"
	if [ ! -e "$env_file" ] && [ ! -L "$env_file" ]; then
		if [ "$only_if_present" -eq 0 ]; then
			printf 'No .env found; set %s=%s there so future docker compose commands keep this version.\n' "$key" "$val"
		fi
		return 0
	fi
	if [ -L "$env_file" ] || [ ! -f "$env_file" ]; then
		printf 'changeover: %s is not a regular file; set %s=%s there manually.\n' "$env_file" "$key" "$val" >&2
		return 1
	fi
	if [ "$only_if_present" -eq 1 ] && ! LC_ALL=C grep -Eq "^${key}=" "$env_file"; then
		return 0
	fi

	old_umask=$(umask)
	umask 077
	tmp_env="$dir/.env.tmp.$$"
	if ! cp -p "$env_file" "$tmp_env" 2>/dev/null; then
		umask "$old_umask"
		tmp_env=""
		printf 'changeover: could not update %s; set %s=%s there manually.\n' "$env_file" "$key" "$val" >&2
		return 1
	fi
	umask "$old_umask"

	has_nl=1
	if [ -s "$env_file" ]; then
		last_byte=$(tail -c 1 "$env_file" | od -An -tx1 | tr -d ' \n')
		[ "$last_byte" = "0a" ] || has_nl=0
	fi

	if LC_ALL=C grep -Eq "^${key}=" "$env_file"; then
		if ! LC_ALL=C awk -v key="$key" -v val="$val" -v has_nl="$has_nl" '
			{
				if (NR > 1) printf "\n"
				if (index($0, key "=") == 1) {
					cr = (substr($0, length($0)) == "\r") ? "\r" : ""
					printf "%s=%s%s", key, val, cr
				} else {
					printf "%s", $0
				}
			}
			END {
				if (has_nl == 1 && NR > 0) printf "\n"
			}
		' "$env_file" >"$tmp_env" 2>/dev/null; then
			rm -f "$tmp_env"
			tmp_env=""
			printf 'changeover: could not update %s; set %s=%s there manually.\n' "$env_file" "$key" "$val" >&2
			return 1
		fi
	else
		if ! {
			cat "$env_file"
			if [ "$has_nl" -eq 0 ]; then
				printf '\n'
			fi
			printf '%s=%s\n' "$key" "$val"
		} >"$tmp_env" 2>/dev/null; then
			rm -f "$tmp_env"
			tmp_env=""
			printf 'changeover: could not update %s; set %s=%s there manually.\n' "$env_file" "$key" "$val" >&2
			return 1
		fi
	fi

	if ! mv -f "$tmp_env" "$env_file" 2>/dev/null; then
		rm -f "$tmp_env"
		tmp_env=""
		printf 'changeover: could not update %s; set %s=%s there manually.\n' "$env_file" "$key" "$val" >&2
		return 1
	fi
	tmp_env=""
	return 0
}

escape_re() {
	printf '%s' "$1" | sed 's/[][\\.^$*+?(){}|]/\\&/g'
}

blue_re=$(escape_re "$blue_upstream")
green_re=$(escape_re "$green_upstream")
blue_hits=$(grep -Ec "^[[:space:]]*(reverse_proxy|to)[[:space:]]+${blue_re}([[:space:]{]|$)" "$upstream" || true)
green_hits=$(grep -Ec "^[[:space:]]*(reverse_proxy|to)[[:space:]]+${green_re}([[:space:]{]|$)" "$upstream" || true)

if [ "$blue_hits" -eq 1 ] && [ "$green_hits" -eq 0 ]; then
	old_slot=blue
	new_slot=green
	new_var=KURA_GREEN_VERSION
	new_digest_var=KURA_GREEN_DIGEST
	new_upstream=$green_upstream
elif [ "$green_hits" -eq 1 ] && [ "$blue_hits" -eq 0 ]; then
	old_slot=green
	new_slot=blue
	new_var=KURA_BLUE_VERSION
	new_digest_var=KURA_BLUE_DIGEST
	new_upstream=$blue_upstream
else
	die "$upstream must contain exactly one line "reverse_proxy ADDR" or "to ADDR" with $blue_upstream or $green_upstream"
fi

old_service="kura-$old_slot"
new_service="kura-$new_slot"

if [ "$host_caddy" -eq 0 ]; then
	is_running proxy || die "proxy is not running; start it with: docker compose -f \"$compose_file\" --profile $old_slot up -d"
fi
# A database of its own may run elsewhere; then the file has no such service.
if awk '/^[^ #]/ { in_services = /^services:/ } in_services && /^  db:/ { found = 1 } END { exit !found }' "$compose_file"; then
	is_running db || die "db is not running; start it with: docker compose -f \"$compose_file\" --profile $old_slot up -d"
fi

digest_ref=""
if [ -n "$digest" ]; then
	digest_ref="@$digest"
fi

if [ "$rollback" -eq 1 ]; then
	if ! is_running "$new_service" --profile "$new_slot"; then
		die "$new_service is not running; rollback only works while the old container still runs. Run changeover.sh VERSION to start a version."
	fi
	printf 'Checking %s readiness...\n' "$new_service"
	if ! wait_ready "$new_service" "$new_upstream"; then
		die "$new_service did not answer ready within ${timeout}s; keeping $old_service active"
	fi
	label="rollback"
else
	if ! is_running "$old_service" --profile "$old_slot"; then
		die "$old_service is not running; start the active slot first with: docker compose -f \"$compose_file\" --profile $old_slot up -d"
	fi
	if [ "$no_pull" -eq 0 ]; then
		printf 'Pulling %s (%s)...\n' "$new_service" "$version"
		(
			export "$new_var=$version" "$new_digest_var=$digest_ref"
			# Without a terminal (journal, cron), keep pull progress quiet; errors still go to stderr.
			if [ -t 2 ]; then
				compose --profile "$new_slot" pull "$new_service"
			else
				compose --profile "$new_slot" pull --quiet "$new_service"
			fi
		)
	fi
	printf 'Starting %s (%s) beside %s...\n' "$new_service" "$version" "$old_service"
	(
		export "$new_var=$version" "$new_digest_var=$digest_ref"
		compose --profile "$new_slot" up -d --no-deps --force-recreate "$new_service"
	)
	if [ "$host_caddy" -eq 1 ]; then
		printf 'Waiting for http://%s/api/v1/ready (limit %ss)...\n' "$new_upstream" "$timeout"
	else
		printf 'Waiting for http://%s:8080/api/v1/ready (limit %ss)...\n' "$new_service" "$timeout"
	fi
	if ! wait_ready "$new_service" "$new_upstream"; then
		printf 'Last logs from %s:\n' "$new_service" >&2
		compose --profile "$new_slot" logs --tail 50 "$new_service" >&2 || :
		printf 'Removing %s; %s stays untouched.\n' "$new_service" "$old_service" >&2
		compose --profile "$new_slot" rm -s -f "$new_service" >&2 || :
		exit 1
	fi
	label="version $version"
fi

# Atomically swap upstream.caddy inside the caddy directory.
bak_upstream="$upstream_dir/.upstream.caddy.bak.$$"
tmp_upstream="$upstream_dir/.upstream.caddy.tmp.$$"

# Only the address changes, so whatever else stands in the file stays.
if [ "$new_slot" = blue ]; then old_re=$green_re; else old_re=$blue_re; fi
upstream_content=$(sed -E \
	-e "s/^([[:space:]]*(reverse_proxy|to)[[:space:]]+)${old_re}([[:space:]{]|\$)/\\1${new_upstream}\\3/" \
	-e "s/^# active: .*/# active: ${new_service} (${label})/" "$upstream")

if [ "$use_sudo" -eq 1 ]; then
	sudo cp -p "$upstream" "$bak_upstream"
	printf '%s\n' "$upstream_content" | sudo tee "$tmp_upstream" >/dev/null
	sudo chmod 644 "$tmp_upstream"
	sudo mv -f "$tmp_upstream" "$upstream"
else
	cp -p "$upstream" "$bak_upstream"
	printf '%s\n' "$upstream_content" >"$tmp_upstream"
	chmod 644 "$tmp_upstream"
	mv -f "$tmp_upstream" "$upstream"
fi
tmp_upstream=""

reload_proxy() {
	if [ "$host_caddy" -eq 1 ]; then
		sh -c "$caddy_reload"
	else
		compose exec -T proxy caddy reload --config /etc/caddy/Caddyfile
	fi
}

printf 'Switching proxy to %s (%s)...\n' "$new_service" "$label"
if ! reload_proxy; then
	printf 'Proxy reload failed; restoring %s.\n' "$old_service" >&2
	if [ "$use_sudo" -eq 1 ]; then
		sudo mv -f "$bak_upstream" "$upstream"
	else
		mv -f "$bak_upstream" "$upstream"
	fi
	bak_upstream=""
	if [ "$rollback" -eq 0 ]; then
		compose --profile "$new_slot" rm -s -f "$new_service" >&2 || :
	fi
	exit 1
fi
remove_file "$bak_upstream"
bak_upstream=""

env_ok=1
if [ "$rollback" -eq 0 ]; then
	if ! save_env_var "$new_var" "$version" 0; then
		env_ok=0
	fi
	if [ -n "$digest" ]; then
		if ! save_env_var "$new_digest_var" "$digest_ref" 0; then
			env_ok=0
		fi
	else
		if ! save_env_var "$new_digest_var" "" 1; then
			env_ok=0
		fi
	fi
fi

# Whoever names the place there gets it with "docker compose up -d" as well.
if [ -f "$dir/.env" ] && grep -qx "COMPOSE_PROFILES=$old_slot" "$dir/.env"; then
	save_env_var COMPOSE_PROFILES "$new_slot" 1 || env_ok=0
fi

if [ "$keep_old" -eq 1 ]; then
	printf 'Switched to %s (%s). %s is still running; run ./changeover.sh --rollback to switch back.\n' \
		"$new_service" "$label" "$old_service"
else
	if is_running "$old_service" --profile "$old_slot"; then
		printf 'Stopping %s...\n' "$old_service"
		compose --profile "$old_slot" stop "$old_service"
	fi
	printf 'Switched to %s (%s) and stopped %s.\n' "$new_service" "$label" "$old_service"
fi

[ "$env_ok" -eq 1 ] || exit 1
