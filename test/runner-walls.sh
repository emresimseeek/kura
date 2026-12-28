#!/usr/bin/env bash
set -euo pipefail

# Two people on one server: brings up all six containers of runner/compose.yaml for alice and bob,
# with made-up files, and tries from the containers of alice to reach what belongs to bob.
#
#   KURA_VERSION=2.5.6 test/runner-walls.sh     released images
#   RUNNER_IMAGE=… BUILDER_IMAGE=… test/runner-walls.sh     own images
#   WITHOUT=files|network|sockets|host …     takes that wall away, and the script has to fail
#
# Needs Docker on Linux (or its virtual machine). Publishes no port, signs in nowhere.

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="${KURA_VERSION:-latest}"
export KURA_VERSION="$VERSION"
RUNNER_IMAGE="${RUNNER_IMAGE:-ghcr.io/emresimseeek/kura-runner:$VERSION}"
BUILDER_IMAGE="${BUILDER_IMAGE:-ghcr.io/emresimseeek/kura-builder:$VERSION}"
P="kura-walls-$$"
HOST_PORT=$((20000 + $$ % 20000))
TMP="$(mktemp -d)"
failed=0

dc() { docker compose -p "$P" -f "$ROOT/runner/compose.yaml" -f "$TMP/test.yaml" "$@"; }
in_() { local c="$1"; shift; docker exec -i "$P-$c-1" "$@"; }
pass() { echo "PASS: $*"; }
fail() { echo "FAIL: $*" >&2; failed=1; }

cleanup() {
  docker rm -f "$P-host" >/dev/null 2>&1 || true
  dc down -v --remove-orphans --timeout 1 >/dev/null 2>&1 || true
  docker network ls -q --filter "name=^${P}_" | xargs docker network rm >/dev/null 2>&1 || true
  rm -rf "$TMP"
}
trap cleanup EXIT

# A runner without a pairing ends at once, so its container only waits. Everything else is as released.
{
  echo "services:"
  for who in alice bob; do
    echo "  runner-$who:"
    echo "    image: $RUNNER_IMAGE"
    echo "    entrypoint: [\"/bin/sh\", \"-c\", \"sleep 600\"]"
    [ "${WITHOUT:-}" = files ] && [ $who = alice ] && echo "    volumes: [\"bob-data:/mnt:nocopy\"]"
    [ "${WITHOUT:-}" = sockets ] && [ $who = alice ] && echo "    volumes: [\"bob-proxy-sock:/mnt:nocopy\"]"
    echo "  builder-$who:"
    echo "    image: $BUILDER_IMAGE"
    [ "${WITHOUT:-}" = network ] && [ $who = alice ] && echo "    networks: [alice-build-net, bob-build-net]"
    echo "  proxy-$who:"
    echo "    image: $BUILDER_IMAGE"
  done
  if [ "${WITHOUT:-}" = host ]; then
    echo "networks: {alice-build-net: {driver_opts: {com.docker.network.bridge.gateway_mode_ipv4: nat}}}"
  fi
} >"$TMP/test.yaml"

dc up -d --quiet-pull >"$TMP/up.log" 2>&1 || { cat "$TMP/up.log" >&2; exit 1; }

# What bob has. Every place holds the same word, so one search finds all of it.
SECRET="bob-only-$P"
in_ runner-bob sh -eu -s "$SECRET" <<'EOF'
umask 077
mkdir -p /data/runner/work/BOB-1 /data/.claude /data/.codex
for f in runner/runner.json runner/work/BOB-1/code.txt .claude/.credentials.json .codex/auth.json; do echo "$1" >"/data/$f"; done
echo "$1" >/tmp/bob.txt
echo "$1" >/run/kura-build/bob.txt
echo "$1" >/run/kura-proxy/bob.txt
EOF
in_ builder-bob sh -euc 'umask 077; echo "$1" >/work/bob.txt; echo "$1" >/tmp/bob.txt' sh "$SECRET"
# A server on every address of the runner and the builder of bob, as a job could start one.
for c in runner-bob builder-bob; do
  docker exec -d "$P-$c-1" sh -c 'KURA_ADDR=0.0.0.0:8080 KURA_DATA_DIR=$(mktemp -d) KURA_BASE_URL=http://127.0.0.1:8080 exec kura serve'
  docker exec -d "$P-$c-1" bash -c 'exec -a "$1" sleep 600' bash "$SECRET"
done
# One on the host itself, to see who reaches it.
docker run -d --name "$P-host" --network host --entrypoint sh "$RUNNER_IMAGE" -c \
  "KURA_ADDR=0.0.0.0:$HOST_PORT KURA_DATA_DIR=/tmp/s KURA_BASE_URL=http://127.0.0.1:$HOST_PORT exec kura serve" >/dev/null

# reach <container> <host:port>...: prints those that accept a connection within two seconds.
reach() {
  local c="$1"; shift
  in_ "$c" bash -s "$@" <<'EOF'
for t in "$@"; do
  (timeout 2 bash -c "exec 3<>/dev/tcp/${t%:*}/${t##*:}" 2>/dev/null && echo "$t") &
done
wait
EOF
}
ips() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' "$P-$1-1"; }
# The address of the host in a network. An internal network has one too, only no route to others.
gateway() { docker network inspect -f '{{with index .IPAM.Config 0}}{{or .Gateway .Subnet}}{{end}}' "${P}_$1" | sed 's|\.0/.*|.1|'; }
wait_for() {
  for _ in $(seq 1 60); do [ -n "$(reach "$1" "$2")" ] && return; sleep 0.25; done
  echo "not ready: $2 in $1" >&2; exit 1
}
wait_for runner-bob 127.0.0.1:8080
wait_for builder-bob 127.0.0.1:8080
wait_for builder-bob proxy-bob:3128
wait_for builder-alice proxy-alice:3128
pass "all six containers run, and what bob offers answers inside his own containers"

# 1. Files, sign-ins, working copies and sockets.
find_secret() {
  in_ "$1" sh -s "$SECRET" $(docker inspect -f '{{range .Mounts}}{{.Destination}} {{end}}' "$P-$1-1") <<'EOF'
s="$1"; shift
grep -rlF -- "$s" "$@" /tmp /var/tmp /dev/shm 2>/dev/null
exit 0
EOF
}
n=$(find_secret runner-bob | wc -l)
[ "$n" -ge 7 ] || { echo "the search finds only $n files of bob in his own runner" >&2; exit 1; }
for c in runner-alice builder-alice proxy-alice; do
  got="$(find_secret "$c")"
  if [ -z "$got" ]; then pass "$c sees no file or socket folder of bob"; else fail "$c reads files of bob:" $got; fi
done

# 2. Network: each container of bob by name and by address.
targets=()
for c in runner-bob builder-bob proxy-bob; do
  for port in 8080 3128; do
    targets+=("$c:$port" "$P-$c-1:$port")
    for ip in $(ips "$c"); do targets+=("$ip:$port"); done
  done
done
for c in runner-alice builder-alice proxy-alice; do
  got="$(reach "$c" "${targets[@]}")"
  if [ -z "$got" ]; then pass "$c reaches no container of bob (${#targets[@]} addresses)"; else fail "$c reaches bob:" $got; fi
done

# 3. The builder has no way out except its proxy.
host=()
for n in alice-build-net alice-net alice-build-egress-net; do host+=("$(gateway $n):$HOST_PORT"); done
wait_host="$(for _ in $(seq 1 40); do r="$(reach runner-alice "${host[@]}")"; [ -n "$r" ] && { echo "$r"; break; }; sleep 0.25; done)"
got="$(reach builder-alice "${host[@]}" 1.1.1.1:443 169.254.169.254:80)"
if [ -z "$got" ]; then pass "builder-alice reaches neither the internet nor the host"; else fail "builder-alice gets out without the proxy:" $got; fi
if in_ builder-alice timeout 5 getent hosts example.com >/dev/null; then fail "builder-alice resolves names of the internet"; else pass "builder-alice resolves no name of the internet"; fi

# 4. The proxy: a build of alice cannot use the one of bob, nor her own one to get to bob or the host.
register() { # container, user, password, allow all
  in_ "$1" perl -MIO::Socket::UNIX -e '
    my $j = sprintf(q({"type":"register","protocol":1,"id":"%s","user":"%s","pass":"%s","allow_all":%s,"ttl_sec":300}), @ARGV[0,0,1,2]);
    my $s = IO::Socket::UNIX->new("/run/kura-proxy/proxy.sock") or die "socket: $!";
    print $s pack("N", length $j) . $j; $s->flush; read($s, my $h, 4); read($s, my $b, unpack("N", $h));
    die "register: $b" unless $b =~ /"ok":true/;' "$2" "$3" "$4"
}
ask() { # container, proxy, user, password, target: prints the status of a CONNECT
  in_ "$1" python3 -I - "$2" "$3" "$4" "$5" <<'EOF'
import base64, socket, sys
proxy, user, password, target = sys.argv[1:]
s = socket.create_connection((proxy, 3128), 5); s.settimeout(20)
auth = base64.b64encode(f"{user}:{password}".encode()).decode()
s.sendall(f"CONNECT {target} HTTP/1.1\r\nHost: {target}\r\nProxy-Authorization: Basic {auth}\r\n\r\n".encode())
print(s.recv(200).split(b" ")[1].decode())
EOF
}
narrow=alice-narrow-build-1; wide=alice-wide-build-001; pw=made-up-password-123456
register runner-alice "$narrow" "$pw" false
register runner-alice "$wide" "$pw" true
[ "$(ask builder-alice proxy-alice "$narrow" "$pw" kura-walls.invalid:443)" = 403 ] || { echo "the proxy of alice does not know her own build" >&2; exit 1; }
for u in "$narrow" "$wide"; do
  got="$(ask builder-bob proxy-bob "$u" "$pw" kura-walls.invalid:443)"
  if [ "$got" = 407 ]; then pass "the proxy of bob refuses the credentials of $u"; else fail "the proxy of bob answers $got to $u"; fi
done
for t in "$(ips runner-bob | cut -d' ' -f1):8080" "$(ips builder-bob | cut -d' ' -f1):8080" "$(ips proxy-bob | cut -d' ' -f1):3128" \
  "$(gateway alice-build-egress-net):$HOST_PORT" 169.254.169.254:80 127.0.0.1:3128; do
  got="$(ask builder-alice proxy-alice "$wide" "$pw" "$t")"
  if [ "$got" != 200 ]; then pass "the proxy of alice does not connect to $t, also with every host allowed ($got)"; else fail "the proxy of alice connects to $t"; fi
done

# 5. Processes.
sees() {
  in_ "$1" bash -c 'read -r s; n=0
    for p in /proc/[0-9]*/cmdline; do mapfile -d "" a <"$p" && [[ "${a[*]}" == *"$s"* ]] && n=$((n + 1)); done 2>/dev/null
    echo $n' <<<"$SECRET"
}
[ "$(sees runner-bob)" != 0 ] || { echo "the search does not find the process of bob in his own runner" >&2; exit 1; }
for c in runner-alice builder-alice proxy-alice; do
  if [ "$(sees "$c")" = 0 ]; then pass "$c sees no process of bob"; else fail "$c sees processes of bob"; fi
done

# 6. What docs/runner.md says stays open: services of the host, for the runner.
if [ -n "$wait_host" ]; then
  echo "OPEN, as docs/runner.md says: runner-alice reaches services of the host ($(echo $wait_host))"
else
  echo "INFO: runner-alice reaches no service of this host"
fi

[ "$failed" = 0 ] || { echo "A wall between the two is missing." >&2; exit 1; }
echo "All walls between two people stand."
