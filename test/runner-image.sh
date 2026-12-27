#!/usr/bin/env bash
set -euo pipefail

# Smoke-tests runner/Dockerfile with two hardened containers (all resources prefixed kura-img-*).
# Checks non-root user, read-only root filesystem, volume and network isolation,
# absence of container engine sockets, runner status, and disk-limit worktree cleanup.

IMAGE="kura-img-test:local"
NET_A="kura-img-net-a"
NET_B="kura-img-net-b"
VOL_A="kura-img-vol-a"
VOL_B="kura-img-vol-b"
CONT_A="kura-img-a"
CONT_B="kura-img-b"
CONT_W="kura-img-w"

cleanup() {
  docker rm -f "$CONT_A" "$CONT_B" "$CONT_W" >/dev/null 2>&1 || true
  docker network rm "$NET_A" "$NET_B" >/dev/null 2>&1 || true
  docker volume rm "$VOL_A" "$VOL_B" >/dev/null 2>&1 || true
  docker image rm -f "$IMAGE" >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

pass() {
  echo "PASS: $*"
}

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
# Start clean in case an earlier run was interrupted.
cleanup

echo "==> Building $IMAGE from runner/Dockerfile"
docker build -f "$REPO_ROOT/runner/Dockerfile" --build-arg VERSION=test -t "$IMAGE" "$REPO_ROOT"

docker network create --driver bridge -o com.docker.network.bridge.enable_icc=false "$NET_A" >/dev/null
docker network create --driver bridge -o com.docker.network.bridge.enable_icc=false "$NET_B" >/dev/null
docker volume create "$VOL_A" >/dev/null
docker volume create "$VOL_B" >/dev/null

COMMON_FLAGS=(
  --read-only
  --tmpfs /tmp:size=128m,mode=1777,nosuid,nodev
  --cap-drop ALL
  --security-opt no-new-privileges:true
  --pids-limit 512
  --cpus 1
  --memory 512m
  --memory-swap 512m
  --entrypoint /bin/sh
)

docker run -d --name "$CONT_A" "${COMMON_FLAGS[@]}" \
  --network "$NET_A" \
  -v "$VOL_A:/data" \
  "$IMAGE" -c "sleep 180" >/dev/null

docker run -d --name "$CONT_B" "${COMMON_FLAGS[@]}" \
  --network "$NET_B" \
  -v "$VOL_B:/data" \
  "$IMAGE" -c "sleep 180" >/dev/null

# 1. Non-root user with fixed UID/GID.
uid="$(docker exec "$CONT_A" id -u)"
gid="$(docker exec "$CONT_A" id -g)"
[ "$uid" = "65532" ] && [ "$gid" = "65532" ] || fail "expected 65532:65532, got ${uid}:${gid}"
pass "non-root user (${uid}:${gid})"

# 2. Read-only root filesystem, writable /tmp and /data.
if docker exec "$CONT_A" touch /ro-probe 2>/dev/null; then
  fail "root filesystem is writable"
fi
if docker exec "$CONT_A" touch /usr/local/bin/ro-probe 2>/dev/null; then
  fail "/usr/local/bin is writable"
fi
docker exec "$CONT_A" sh -c 'touch /tmp/rw-probe && rm /tmp/rw-probe && touch /data/runner/rw-probe && rm /data/runner/rw-probe'
pass "root filesystem is read-only; /tmp and /data are writable"

# 3. Volume isolation between containers.
docker exec "$CONT_A" sh -c 'umask 077 && echo secret-a > /data/runner/secret-a'
if docker exec "$CONT_B" test -e /data/runner/secret-a; then
  fail "container B can see container A volume data"
fi
if docker exec "$CONT_B" grep -q "$VOL_A" /proc/mounts; then
  fail "container A volume appears mounted in container B"
fi
docker exec "$CONT_A" rm -f /data/runner/secret-a
pass "volumes are isolated between containers"

# 4. Network isolation between containers.
docker exec -d "$CONT_B" sh -c 'KURA_ADDR=0.0.0.0:8080 KURA_DATA_DIR=/tmp/srv KURA_BASE_URL=http://127.0.0.1:8080 exec /usr/local/bin/kura serve'
ready=0
for _ in $(seq 1 40); do
  if docker exec "$CONT_B" sh -c 'KURA_ADDR=127.0.0.1:8080 /usr/local/bin/kura health' >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 0.25
done
[ "$ready" = "1" ] || fail "probe server in container B did not become ready"

ip_b="$(docker inspect -f "{{with index .NetworkSettings.Networks \"$NET_B\"}}{{.IPAddress}}{{end}}" "$CONT_B")"
[ -n "$ip_b" ] || fail "could not determine container B IP"

if docker exec "$CONT_A" bash -c "timeout 2 bash -c 'exec 3<>/dev/tcp/${ip_b}/8080'" 2>/dev/null; then
  fail "container A reached container B by IP ${ip_b}:8080"
fi
if docker exec "$CONT_A" bash -c "timeout 2 bash -c 'exec 3<>/dev/tcp/${CONT_B}/8080'" 2>/dev/null; then
  fail "container A reached container B by name ${CONT_B}:8080"
fi
pass "network isolation blocks ${CONT_A} -> ${CONT_B} (${ip_b}:8080)"

# 5. No container engine socket or host variable.
docker exec "$CONT_A" sh -c '
  for s in /var/run/docker.sock /run/docker.sock /run/podman/podman.sock; do
    if [ -e "$s" ]; then echo "found $s" >&2; exit 1; fi
  done
  if [ -n "${DOCKER_HOST:-}" ] || [ -n "${CONTAINER_HOST:-}" ]; then
    echo "container host env set" >&2
    exit 1
  fi
'
pass "no container engine socket or host env"

# 6. Version, git version, and runner status work.
ver="$(docker exec "$CONT_A" /usr/local/bin/kura version)"
[ "$ver" = "kura test" ] || fail "unexpected kura version: $ver"
git_ver="$(docker exec "$CONT_A" git --version)"
status_out="$(docker exec "$CONT_A" /usr/local/bin/kura runner status)"
echo "$status_out" | grep -q "Paired: no" || fail "runner status missing Paired: no: $status_out"
echo "$status_out" | grep -q "Runner disk:" || fail "runner status missing Runner disk: $status_out"
echo "$status_out" | grep -q "Builds disk:" || fail "runner status missing Builds disk: $status_out"
echo "$status_out" | grep -q "claude code: not installed" || fail "runner status missing claude code"
echo "$status_out" | grep -q "codex: not installed" || fail "runner status missing codex"
echo "$status_out" | grep -q "antigravity: not installed" || fail "runner status missing antigravity"
echo "$status_out" | grep -q "opencode: not installed" || fail "runner status missing opencode"
pass "kura runner status works ($ver, $git_ver)"

# Informational check: does nested bubblewrap work under these hardened flags?
if docker exec "$CONT_A" bwrap --ro-bind / / true >/dev/null 2>&1; then
  echo "INFO: nested bubblewrap succeeded under current runtime"
else
  echo "INFO: nested bubblewrap blocked under hardened flags (expected on strict seccomp/AppArmor)"
fi

# 7. Disk limit removes a clean finished worktree and preserves a dirty one.
docker exec "$CONT_A" sh -eu -c '
  mkdir -p /data/runner/repos /data/runner/work /data/runner/state /tmp/seed
  cd /tmp/seed
  git init -b main >/dev/null
  git config user.name "Test"
  git config user.email "test@example.invalid"
  echo hello > file.txt
  git add file.txt
  git commit -m "initial" >/dev/null
  oid="$(git rev-parse HEAD)"

  git clone --bare /tmp/seed /data/runner/repos/demo.git >/dev/null 2>&1
  git --git-dir=/data/runner/repos/demo.git update-ref refs/heads/kura/lim-1 "$oid"
  git --git-dir=/data/runner/repos/demo.git update-ref refs/heads/kura/keep-1 "$oid"

  git clone --no-hardlinks --branch kura/lim-1 /data/runner/repos/demo.git /data/runner/work/LIM-1 >/dev/null 2>&1
  git -C /data/runner/work/LIM-1 remote remove origin
  git clone --no-hardlinks --branch kura/keep-1 /data/runner/repos/demo.git /data/runner/work/KEEP-1 >/dev/null 2>&1
  git -C /data/runner/work/KEEP-1 remote remove origin
  echo unsaved > /data/runner/work/KEEP-1/dirty.txt

  # Recent finished timestamps (1 hour ago) so only disk_limit_gb triggers cleanup.
  now_ms="$(date +%s)000"
  finished_ms=$((now_ms - 3600000))

  cat > /data/runner/state/worktrees.json <<EOF
{
  "LIM-1": {"issue_key":"LIM-1","repo_name":"demo","branch":"kura/lim-1","default_branch":"main","base_oid":"$oid","remote_oid":"$oid","finished_at":$finished_ms},
  "KEEP-1": {"issue_key":"KEEP-1","repo_name":"demo","branch":"kura/keep-1","default_branch":"main","base_oid":"$oid","remote_oid":"$oid","finished_at":$finished_ms}
}
EOF
  chmod 0600 /data/runner/state/worktrees.json

  # Logical size > 1 GiB (sparse file uses minimal disk blocks).
  truncate -s 1100M /data/runner/state/filler

  cat > /data/runner/runner.json <<EOF
{"server_url":"http://127.0.0.1:1","token":"kura_runner_test","name":"img-a","disk_limit_gb":1,"worktree_days":3}
EOF
  chmod 0600 /data/runner/runner.json

  cd /data
  rm -rf /tmp/seed
  /usr/local/bin/kura runner >/tmp/runner.log 2>&1 &
  pid=$!
  started=0
  for _ in $(seq 1 40); do
    if grep -q "runner started" /tmp/runner.log 2>/dev/null; then
      started=1
      break
    fi
    sleep 0.25
  done
  kill -TERM "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true

  if [ "$started" != "1" ]; then
    echo "runner did not reach started state:" >&2
    cat /tmp/runner.log >&2
    exit 1
  fi
  if [ -e /data/runner/work/LIM-1 ]; then
    echo "clean worktree LIM-1 was not removed by disk limit" >&2
    cat /tmp/runner.log >&2
    exit 1
  fi
  if [ ! -e /data/runner/work/KEEP-1/dirty.txt ]; then
    echo "dirty worktree KEEP-1 was removed" >&2
    cat /tmp/runner.log >&2
    exit 1
  fi
  grep -q "keeping worktree with unsaved work" /tmp/runner.log || {
    echo "missing warning for unsaved worktree KEEP-1" >&2
    cat /tmp/runner.log >&2
    exit 1
  }
'
pass "disk limit removed clean worktree LIM-1 and kept dirty worktree KEEP-1"

# 8. Outer bubblewrap wall (with runner/compose.yaml seccomp + systempaths flags):
# nested bwrap (including --hostname while container hostname stays locked), hidden runner.json /
# sibling worktree / other program auth / other project session, writable own copy, SIGTERM grace
# via --info-fd child pid, and setsid child cleanup on stop.
docker run -d --name "$CONT_W" "${COMMON_FLAGS[@]}" \
  --security-opt "seccomp=$REPO_ROOT/runner/seccomp-bwrap.json" \
  --security-opt systempaths=unconfined \
  --network "$NET_A" \
  "$IMAGE" -c "sleep 180" >/dev/null

docker exec -i "$CONT_W" sh -eu <<'EOF'
mkdir -p /data/runner/work/APP-1 /data/runner/work/OTHER-2 /data/runner/jobs/j1/tmp \
  /data/runner/state/sessions/proj-a/home /data/runner/state/sessions/proj-b/home \
  /data/runner/state/sessions/proj-a/claude /data/runner/state/sessions/proj-b/claude \
  /data/.local/bin /data/.claude/projects /data/.claude/skills /data/.codex
echo secret-runner > /data/runner/runner.json
echo secret-other-wt > /data/runner/work/OTHER-2/secret.txt
echo secret-codex > /data/.codex/auth.json
echo secret-proj-b > /data/runner/state/sessions/proj-b/claude/b.jsonl
echo ok-proj-a > /data/runner/state/sessions/proj-a/claude/a.jsonl
echo "{}" > /data/.claude/settings.json
echo orig-cred > /data/.claude/.credentials.json
echo bin-orig > /data/.local/bin/tool
chmod 1777 /data/runner/jobs/j1/tmp

orig_host="$(hostname)"
test -n "$orig_host"
if hostname kura-other >/dev/null 2>&1; then
  echo "expected hostname change in container to fail under cap-drop ALL" >&2
  exit 1
fi
test "$(hostname)" = "$orig_host"

bwrap --unshare-user --unshare-pid --unshare-ipc --ro-bind / / \
  --bind /data/runner/jobs/j1/tmp /tmp \
  --bind /data/runner/state/sessions/proj-a/home /data \
  --tmpfs /data/runner \
  --ro-bind /data/.local/bin /data/.local/bin \
  --bind /data/.claude /data/.claude \
  --bind /data/runner/state/sessions/proj-a/claude /data/.claude/projects \
  --ro-bind /data/.claude/settings.json /data/.claude/settings.json \
  --ro-bind /data/.claude/skills /data/.claude/skills \
  --bind /data/runner/work/APP-1 /data/runner/work/APP-1 \
  --dev-bind /dev /dev --proc /proc --die-with-parent \
  --chdir /data/runner/work/APP-1 -- /bin/sh -eu -c '
    test ! -e /data/runner/runner.json
    test ! -e /data/runner/work/OTHER-2/secret.txt
    test ! -e /data/.codex/auth.json
    test ! -e /data/runner/state/sessions/proj-b/claude/b.jsonl
    test -f /data/.claude/projects/a.jsonl
    test ! -e /data/.claude/projects/b.jsonl
    ! (echo bad > /data/.local/bin/tool) 2>/dev/null
    ! (echo bad > /data/.claude/settings.json) 2>/dev/null
    ! (echo bad > /data/.claude/skills/evil) 2>/dev/null
    ! (echo bad > /etc/evil) 2>/dev/null
    mkdir -p /data/.cache && echo c1 > /data/.cache/x
    echo new-cred > /data/.claude/.credentials.json.tmp
    mv /data/.claude/.credentials.json.tmp /data/.claude/.credentials.json
    echo wrote-ok > /data/runner/work/APP-1/out.txt
    bwrap --unshare-user --unshare-pid --unshare-net --unshare-ipc --unshare-uts \
      --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --die-with-parent --new-session -- /bin/true
    nested_host="$(bwrap --unshare-user --unshare-pid --unshare-net --unshare-ipc --unshare-uts \
      --hostname kura-probe \
      --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --die-with-parent --new-session -- hostname)"
    test "$nested_host" = "kura-probe"
  '
test "$(hostname)" = "$orig_host"
test "$(cat /data/runner/work/APP-1/out.txt)" = "wrote-ok"
test "$(cat /data/.local/bin/tool)" = "bin-orig"
test "$(cat /data/.claude/settings.json)" = "{}"
test "$(cat /data/.claude/.credentials.json)" = "new-cred"
test "$(cat /data/runner/state/sessions/proj-a/home/.cache/x)" = "c1"
test ! -e /data/runner/state/sessions/proj-b/home/.cache/x

# Verify SIGTERM grace reaches the inner child via --info-fd and killing bwrap tears down setsid child.
cat > /data/runner/work/APP-1/grace.sh <<'SCRIPT'
#!/bin/sh
trap 'echo got-term > /data/runner/work/APP-1/term.mark; exit 0' TERM
setsid sleep 120 </dev/null >/dev/null 2>&1 &
echo $! > /data/runner/work/APP-1/setsid.pid
echo ready > /data/runner/work/APP-1/ready.mark
while :; do sleep 1; done
SCRIPT
chmod +x /data/runner/work/APP-1/grace.sh

rm -f /data/info.json /data/runner/work/APP-1/term.mark /data/runner/work/APP-1/ready.mark /data/runner/work/APP-1/setsid.pid
bwrap --unshare-user --unshare-pid --unshare-ipc --ro-bind / / \
  --bind /data/runner/jobs/j1/tmp /tmp \
  --bind /data/runner/state/sessions/proj-a/home /data \
  --tmpfs /data/runner \
  --bind /data/runner/work/APP-1 /data/runner/work/APP-1 \
  --dev-bind /dev /dev --proc /proc --die-with-parent \
  --info-fd 3 3>/data/info.json -- /data/runner/work/APP-1/grace.sh &
bwrap_pid=$!

for _ in $(seq 1 40); do
  if [ -s /data/runner/work/APP-1/ready.mark ] && [ -s /data/info.json ]; then
    break
  fi
  sleep 0.1
done
test -s /data/runner/work/APP-1/ready.mark
init_pid="$(sed -n 's/.*"child-pid": *\([0-9]*\).*/\1/p' /data/info.json)"
test -n "$init_pid"
child_pid="$(cat /proc/"$init_pid"/task/"$init_pid"/children | awk '{print $1}')"
test -n "$child_pid"
kill -TERM "$child_pid"
wait "$bwrap_pid" || true
test -f /data/runner/work/APP-1/term.mark
# Inner PID namespace is torn down when bwrap exits; no sleep 120 process remains.
! grep -qa "sleep 120" /proc/[0-9]*/cmdline 2>/dev/null
EOF
pass "outer bwrap wall isolates files, runs nested bwrap with --hostname without changing container hostname, delivers SIGTERM grace, and kills setsid child"
echo "All runner image checks passed."
