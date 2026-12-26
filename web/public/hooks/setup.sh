#!/bin/sh
# Install Kura's optional wake hook or plugin and store the wake key in mode 0600.
# Usage: setup.sh <origin> <folder> <target> <wait|check|plugin>
# Reads the wake key silently from /dev/tty (or stdin when there is no tty).

set -eu

if [ "$#" -ne 4 ]; then
  printf 'Usage: setup.sh <origin> <folder> <target> <wait|check|plugin>\n' >&2
  exit 1
fi

ORIGIN="${1%/}"
FOLDER="$2"
TARGET="$3"
MODE="$4"

case "$ORIGIN" in
  https://*|http://*) ;;
  *)
    printf 'Invalid origin: must start with http:// or https://\n' >&2
    exit 1
    ;;
esac
case "$ORIGIN" in
  *[[:space:]]*)
    printf 'Invalid origin: must not contain whitespace.\n' >&2
    exit 1
    ;;
esac
case "$FOLDER" in
  ""|*[!a-z-]*)
    printf 'Invalid folder name: use only lowercase letters a-z and hyphens.\n' >&2
    exit 1
    ;;
esac
if [ -z "$TARGET" ]; then
  printf 'Target path is required.\n' >&2
  exit 1
fi
case "$MODE" in
  wait|check|plugin) ;;
  *)
    printf 'Invalid mode: must be wait, check, or plugin.\n' >&2
    exit 1
    ;;
esac

if [ -z "${HOME:-}" ]; then
  printf 'HOME is not set.\n' >&2
  exit 1
fi
if ! command -v curl >/dev/null 2>&1; then
  printf 'curl is required.\n' >&2
  exit 1
fi
# On Windows Python 3 is often called python or py, and python3 can be a stub that only points to the store.
PY=""
for name in python3 python py; do
  if command -v "$name" >/dev/null 2>&1 &&
    "$name" -c 'import sys; sys.exit(sys.version_info[0] != 3)' </dev/null >/dev/null 2>&1; then
    PY="$name"
    break
  fi
done
if [ "$MODE" != "plugin" ] && [ -z "$PY" ]; then
  printf 'Python 3 is required (python3, python or py).\n' >&2
  exit 1
fi

# Read the wake key silently without ever putting it in arguments or output.
KEY=""
read_key() {
  if [ -t 0 ] && ( : </dev/tty ) 2>/dev/null; then
    printf 'Wake key: ' >/dev/tty
    STTY_STATE=""
    if command -v stty >/dev/null 2>&1; then
      STTY_STATE=$(stty -g </dev/tty 2>/dev/null || true)
      stty -echo </dev/tty 2>/dev/null || true
      trap 'if [ -n "$STTY_STATE" ]; then stty "$STTY_STATE" </dev/tty 2>/dev/null || true; else stty echo </dev/tty 2>/dev/null || true; fi' EXIT INT TERM
    fi
    IFS= read -r KEY </dev/tty || true
    if [ -n "$STTY_STATE" ]; then
      stty "$STTY_STATE" </dev/tty 2>/dev/null || stty echo </dev/tty 2>/dev/null || true
    elif command -v stty >/dev/null 2>&1; then
      stty echo </dev/tty 2>/dev/null || true
    fi
    trap - EXIT INT TERM
    printf '\n' >/dev/tty
  elif [ -t 0 ]; then
    printf 'Wake key: ' >&2
    STTY_STATE=""
    if command -v stty >/dev/null 2>&1; then
      STTY_STATE=$(stty -g 2>/dev/null || true)
      stty -echo 2>/dev/null || true
      trap 'if [ -n "$STTY_STATE" ]; then stty "$STTY_STATE" 2>/dev/null || true; else stty echo 2>/dev/null || true; fi' EXIT INT TERM
    fi
    IFS= read -r KEY || true
    if [ -n "$STTY_STATE" ]; then
      stty "$STTY_STATE" 2>/dev/null || true
    elif command -v stty >/dev/null 2>&1; then
      stty echo 2>/dev/null || true
    fi
    trap - EXIT INT TERM
    printf '\n' >&2
  else
    IFS= read -r KEY || true
  fi
}

read_key
CR=$(printf '\r')
KEY="${KEY%"$CR"}"
if [ -z "$KEY" ]; then
  printf 'Wake key cannot be empty.\n' >&2
  exit 1
fi

umask 077
STATE_BASE="$HOME/.config/kura"
STATE_DIR="$STATE_BASE/$FOLDER"
mkdir -p "$STATE_BASE" "$STATE_DIR"
chmod 700 "$STATE_BASE" "$STATE_DIR"

TMP_DL=""
TMP_URL=""
TMP_KEY=""
cleanup() {
  [ -n "$TMP_DL" ] && rm -f "$TMP_DL"
  [ -n "$TMP_URL" ] && rm -f "$TMP_URL"
  [ -n "$TMP_KEY" ] && rm -f "$TMP_KEY"
  return 0
}
trap cleanup EXIT INT TERM

if [ "$MODE" = "plugin" ]; then
  mkdir -p "$TARGET"
  TMP_DL=$(mktemp "$TARGET/.wake-plugin.mjs.XXXXXX")
  curl -fsSL "$ORIGIN/hooks/wake-plugin.mjs" -o "$TMP_DL"
  chmod 644 "$TMP_DL"
  mv -f "$TMP_DL" "$TARGET/wake-plugin.mjs"
  TMP_DL=""

  TMP_URL=$(mktemp "$STATE_DIR/.wake-url.XXXXXX")
  TMP_KEY=$(mktemp "$STATE_DIR/.wake-key.XXXXXX")
  printf '%s\n' "$ORIGIN/api/v1/wake/poll" > "$TMP_URL"
  cat > "$TMP_KEY" <<EOF
$KEY
EOF
  chmod 600 "$TMP_URL" "$TMP_KEY"
  mv -f "$TMP_URL" "$STATE_DIR/wake-url"
  TMP_URL=""
  mv -f "$TMP_KEY" "$STATE_DIR/wake-key"
  TMP_KEY=""

  printf 'Wake plugin is set up in %s/wake-plugin.mjs. New sessions use it.\n' "$TARGET"
  exit 0
fi

TMP_DL=$(mktemp "$STATE_BASE/.wake.sh.XXXXXX")
curl -fsSL "$ORIGIN/hooks/wake.sh" -o "$TMP_DL"
chmod 700 "$TMP_DL"
SCRIPT_PATH="$STATE_BASE/wake.sh"

# Validate and update the settings file atomically before replacing local files.
KURA_SETUP_TARGET="$TARGET" \
KURA_SETUP_STATE_DIR="$STATE_DIR" \
KURA_SETUP_SCRIPT="$SCRIPT_PATH" \
KURA_SETUP_MODE="$MODE" \
PYTHONUTF8=1 \
"$PY" - <<'PY'
import json, os, sys, tempfile

target = os.environ["KURA_SETUP_TARGET"]
state_dir = os.environ["KURA_SETUP_STATE_DIR"]
script_path = os.environ["KURA_SETUP_SCRIPT"]
mode = os.environ["KURA_SETUP_MODE"]

real_target = os.path.realpath(target)
parent = os.path.dirname(real_target) or "."
os.makedirs(parent, exist_ok=True)

file_mode = 0o600
if os.path.exists(real_target):
    file_mode = os.stat(real_target).st_mode & 0o777
    try:
        with open(real_target, "r", encoding="utf-8") as fh:
            data = json.load(fh)
    except (OSError, json.JSONDecodeError) as exc:
        sys.stderr.write(f"Could not update {target}: file is not valid JSON ({exc}). Left untouched.\n")
        sys.exit(1)
    if not isinstance(data, dict):
        sys.stderr.write(f"Could not update {target}: top-level JSON value must be an object. Left untouched.\n")
        sys.exit(1)
else:
    data = {}

hooks = data.get("hooks")
if hooks is None:
    hooks = {}
    data["hooks"] = hooks
elif not isinstance(hooks, dict):
    sys.stderr.write(f"Could not update {target}: 'hooks' must be an object. Left untouched.\n")
    sys.exit(1)

cmd = f'KURA_WAKE_DIR="{state_dir}" "{script_path}" {mode}'
if mode == "wait":
    events = ("SessionStart", "Stop")
    entry = {"hooks": [{"type": "command", "command": cmd, "asyncRewake": True, "timeout": 3600}]}
else:
    events = ("Stop", "UserPromptSubmit")
    entry = {"hooks": [{"type": "command", "command": cmd, "timeout": 10}]}

for ev in events:
    existing = hooks.get(ev)
    if existing is None:
        existing = []
    elif not isinstance(existing, list):
        sys.stderr.write(f"Could not update {target}: 'hooks.{ev}' must be a list. Left untouched.\n")
        sys.exit(1)
    kept = []
    for group in existing:
        items = group.get("hooks") if isinstance(group, dict) else None
        if isinstance(items, list) and any(
            isinstance(item, dict) and "wake.sh" in str(item.get("command", ""))
            for item in items
        ):
            continue
        kept.append(group)
    kept.append(entry)
    hooks[ev] = kept

fd, tmp_path = tempfile.mkstemp(prefix=".kura-wake-", dir=parent)
try:
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(data, fh, indent=2)
        fh.write("\n")
        fh.flush()
        os.fsync(fh.fileno())
    os.chmod(tmp_path, file_mode)
    os.replace(tmp_path, real_target)
except Exception:
    try:
        os.unlink(tmp_path)
    except OSError:
        pass
    raise
PY

mv -f "$TMP_DL" "$SCRIPT_PATH"
TMP_DL=""

TMP_URL=$(mktemp "$STATE_DIR/.wake-url.XXXXXX")
TMP_KEY=$(mktemp "$STATE_DIR/.wake-key.XXXXXX")
printf '%s\n' "$ORIGIN/api/v1/wake/poll" > "$TMP_URL"
cat > "$TMP_KEY" <<EOF
$KEY
EOF
chmod 600 "$TMP_URL" "$TMP_KEY"
mv -f "$TMP_URL" "$STATE_DIR/wake-url"
TMP_URL=""
mv -f "$TMP_KEY" "$STATE_DIR/wake-key"
TMP_KEY=""

printf 'Wake hook (%s) is set up in %s. New sessions use it.\n' "$MODE" "$TARGET"
