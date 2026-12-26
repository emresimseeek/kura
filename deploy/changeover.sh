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
#   --timeout SECONDS  Wait limit for /api/v1/ready (default: 120)
#   --keep-old         Keep the previous container running after the switch
#   --no-pull          Skip pulling the target image before starting it
#   --dir PATH         Directory holding compose.yaml and caddy/ (default: script dir)
#   -h, --help         Show this help text
set -eu

usage() {
	sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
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
else
	case "$version" in
		''|-*|*[!0-9A-Za-z._+-]*)
			die "pass a valid VERSION (letters, digits, '.', '_', '+', '-') or --rollback"
			;;
	esac
fi

compose_file="$dir/compose.yaml"
caddyfile="$dir/caddy/Caddyfile"
upstream="$dir/caddy/upstream.caddy"

[ -f "$compose_file" ] || die "missing $compose_file"
[ -f "$caddyfile" ] || die "missing $caddyfile"
[ -f "$upstream" ] || die "missing $upstream"

lock_dir="$dir/.changeover.lock"
have_lock=0
tmp_upstream=""
bak_upstream=""
tmp_env=""

cleanup() {
	if [ -n "$tmp_upstream" ] && [ -f "$tmp_upstream" ]; then
		rm -f "$tmp_upstream"
	fi
	if [ -n "$bak_upstream" ] && [ -f "$bak_upstream" ]; then
		rm -f "$bak_upstream"
	fi
	if [ -n "$tmp_env" ] && [ -f "$tmp_env" ]; then
		rm -f "$tmp_env"
	fi
	if [ "$have_lock" -eq 1 ]; then
		rmdir "$lock_dir" 2>/dev/null || :
	fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

mkdir "$lock_dir" 2>/dev/null || die "another change-over is already running ($lock_dir exists)"
have_lock=1

compose() {
	docker compose --project-directory "$dir" -f "$compose_file" "$@"
}

is_running() {
	svc=$1
	shift
	running=$(compose "$@" ps --status running --services 2>/dev/null) || return 1
	printf '%s\n' "$running" | grep -Fxq "$svc"
}

check_ready() {
	svc=$1
	body=$(compose exec -T proxy wget -q -T 2 -O - "http://${svc}:8080/api/v1/ready" 2>/dev/null) || return 1
	printf '%s\n' "$body" | grep -Eq '"ready"[[:space:]]*:[[:space:]]*true'
}

wait_ready() {
	svc=$1
	now=$(date +%s)
	deadline=$((now + timeout))
	while :; do
		if check_ready "$svc"; then
			return 0
		fi
		now=$(date +%s)
		if [ "$now" -ge "$deadline" ]; then
			return 1
		fi
		sleep 1
	done
}

# Updates one slot's version line in .env atomically, preserving all other lines
# byte for byte as well as owner and mode. Never prints .env contents.
save_env_version() {
	key=$1
	val=$2
	env_file="$dir/.env"
	if [ ! -e "$env_file" ] && [ ! -L "$env_file" ]; then
		printf 'No .env found; set %s=%s there so future docker compose commands keep this version.\n' "$key" "$val"
		return 0
	fi
	if [ -L "$env_file" ] || [ ! -f "$env_file" ]; then
		printf 'changeover: %s is not a regular file; set %s=%s there manually.\n' "$env_file" "$key" "$val" >&2
		return 1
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

blue_hits=$(grep -Ec '^[[:space:]]*reverse_proxy[[:space:]]+kura-blue:8080([[:space:]{]|$)' "$upstream" || true)
green_hits=$(grep -Ec '^[[:space:]]*reverse_proxy[[:space:]]+kura-green:8080([[:space:]{]|$)' "$upstream" || true)

if [ "$blue_hits" -eq 1 ] && [ "$green_hits" -eq 0 ]; then
	old_slot=blue
	new_slot=green
	new_var=KURA_GREEN_VERSION
elif [ "$green_hits" -eq 1 ] && [ "$blue_hits" -eq 0 ]; then
	old_slot=green
	new_slot=blue
	new_var=KURA_BLUE_VERSION
else
	die "$upstream must contain exactly one reverse_proxy line for kura-blue:8080 or kura-green:8080"
fi

old_service="kura-$old_slot"
new_service="kura-$new_slot"

is_running proxy || die "proxy is not running; start it with: docker compose -f \"$compose_file\" --profile $old_slot up -d"
is_running db || die "db is not running; start it with: docker compose -f \"$compose_file\" --profile $old_slot up -d"

if [ "$rollback" -eq 1 ]; then
	if ! is_running "$new_service" --profile "$new_slot"; then
		die "$new_service is not running; rollback only works while the old container still runs. Run changeover.sh VERSION to start a version."
	fi
	printf 'Checking %s readiness...\n' "$new_service"
	if ! wait_ready "$new_service"; then
		die "$new_service did not answer ready within ${timeout}s; keeping $old_service active"
	fi
	label="rollback"
else
	if ! is_running "$old_service" --profile "$old_slot"; then
		die "$old_service is not running; start the active slot first with: docker compose -f \"$compose_file\" --profile $old_slot up -d"
	fi
	if [ "$no_pull" -eq 0 ]; then
		printf 'Pulling %s (%s)...\n' "$new_service" "$version"
		env "$new_var=$version" docker compose --project-directory "$dir" -f "$compose_file" \
			--profile "$new_slot" pull "$new_service"
	fi
	printf 'Starting %s (%s) beside %s...\n' "$new_service" "$version" "$old_service"
	env "$new_var=$version" docker compose --project-directory "$dir" -f "$compose_file" \
		--profile "$new_slot" up -d --no-deps --force-recreate "$new_service"
	printf 'Waiting for http://%s:8080/api/v1/ready (limit %ss)...\n' "$new_service" "$timeout"
	if ! wait_ready "$new_service"; then
		printf 'Last logs from %s:\n' "$new_service" >&2
		compose --profile "$new_slot" logs --tail 50 "$new_service" >&2 || :
		printf 'Removing %s; %s stays untouched.\n' "$new_service" "$old_service" >&2
		compose --profile "$new_slot" rm -s -f "$new_service" >&2 || :
		exit 1
	fi
	label="version $version"
fi

# Atomically swap upstream.caddy inside the bind-mounted caddy directory.
bak_upstream="$dir/caddy/.upstream.caddy.bak.$$"
tmp_upstream="$dir/caddy/.upstream.caddy.tmp.$$"
cp -p "$upstream" "$bak_upstream"

cat >"$tmp_upstream" <<EOF
# active: ${new_service} (${label})
reverse_proxy ${new_service}:8080 {
	lb_try_duration 10s
	fail_duration 1s
	health_uri /api/v1/ready
	health_interval 5s
	# Stay below Kura's 2-minute idle timeout to avoid reuse races on POST.
	transport http {
		keepalive 90s
	}
}
EOF
chmod 644 "$tmp_upstream"
mv -f "$tmp_upstream" "$upstream"
tmp_upstream=""

printf 'Switching proxy to %s (%s)...\n' "$new_service" "$label"
if ! compose exec -T proxy caddy reload --config /etc/caddy/Caddyfile; then
	printf 'Proxy reload failed; restoring %s.\n' "$old_service" >&2
	mv -f "$bak_upstream" "$upstream"
	bak_upstream=""
	if [ "$rollback" -eq 0 ]; then
		compose --profile "$new_slot" rm -s -f "$new_service" >&2 || :
	fi
	exit 1
fi
rm -f "$bak_upstream"
bak_upstream=""

env_ok=1
if [ "$rollback" -eq 0 ]; then
	if ! save_env_version "$new_var" "$version"; then
		env_ok=0
	fi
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
