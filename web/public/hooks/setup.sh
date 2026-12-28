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

STATE_BASE="$HOME/.config/kura"
STATE_DIR="$STATE_BASE/$FOLDER"
KEY_FILE="$STATE_DIR/wake-key"

has_good_key() {
  [ -f "$KEY_FILE" ] || return 1
  case "$(uname -s 2>/dev/null || true)" in
    MINGW*|MSYS*|CYGWIN*) ;;
    *)
      perms=""
      if perms=$(stat -c '%a' "$KEY_FILE" 2>/dev/null); then
        :
      elif perms=$(stat -f '%Lp' "$KEY_FILE" 2>/dev/null); then
        :
      else
        return 1
      fi
      case "$perms" in
        400|600) ;;
        *) return 1 ;;
      esac
      ;;
  esac
  existing=""
  IFS= read -r existing < "$KEY_FILE" || true
  existing=$(printf '%s' "$existing" | tr -d '\r\n"\\')
  [ -n "$existing" ]
}

HAS_KEY=0
PROMPT="Wake key: "
if has_good_key; then
  HAS_KEY=1
  PROMPT="Wake key (Enter to keep current): "
fi

# Read the wake key silently without ever putting it in arguments or output.
KEY=""
read_key() {
  if [ -t 0 ] && ( : </dev/tty ) 2>/dev/null; then
    printf '%s' "$PROMPT" >/dev/tty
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
    printf '%s' "$PROMPT" >&2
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
if [ -z "$KEY" ] && [ "$HAS_KEY" != "1" ]; then
  printf 'Wake key cannot be empty.\n' >&2
  exit 1
fi

umask 077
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
  TMP_DL=$(mktemp "$TARGET/.kura-wake.js.XXXXXX")
  curl -fsSL "$ORIGIN/hooks/wake-plugin.mjs" -o "$TMP_DL"
  chmod 644 "$TMP_DL"
  mv -f "$TMP_DL" "$TARGET/kura-wake.js"
  TMP_DL=""

  # Remove our former wake-plugin.mjs (not auto-loaded by OpenCode 2) only if it is ours.
  if [ -f "$TARGET/wake-plugin.mjs" ]; then
    FIRST_LINE=""
    IFS= read -r FIRST_LINE < "$TARGET/wake-plugin.mjs" || true
    case "$FIRST_LINE" in
      "// Kura wake plugin"*) rm -f "$TARGET/wake-plugin.mjs" ;;
    esac
  fi

  TMP_URL=$(mktemp "$STATE_DIR/.wake-url.XXXXXX")
  printf '%s\n' "$ORIGIN/api/v1/wake/poll" > "$TMP_URL"
  chmod 600 "$TMP_URL"
  mv -f "$TMP_URL" "$STATE_DIR/wake-url"
  TMP_URL=""
  if [ -n "$KEY" ]; then
    TMP_KEY=$(mktemp "$STATE_DIR/.wake-key.XXXXXX")
    cat > "$TMP_KEY" <<EOF
$KEY
EOF
    chmod 600 "$TMP_KEY"
    mv -f "$TMP_KEY" "$STATE_DIR/wake-key"
    TMP_KEY=""
  fi

  printf 'Wake plugin is set up in %s/kura-wake.js. New sessions use it.\n' "$TARGET"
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
wrote_cmd = f'KURA_WAKE_DIR="{state_dir}" "{script_path}" wrote'
wrote_matcher = "mcp__.*__(ask_question|answer_question|message_agent|claim_task)"
wrote_entry = {
    "matcher": wrote_matcher,
    "hooks": [{"type": "command", "command": wrote_cmd, "async": True, "timeout": 10}],
}
if mode == "wait":
    # With asyncRewake alone, a session that a program starts (stream-json) and that has MCP servers waits for the
    # hook before its first turn, up to its whole timeout. With async too it starts at once and is still woken.
    waiting = {"type": "command", "command": cmd, "async": True, "asyncRewake": True, "timeout": 3600}
    plan = [
        (("SessionStart", "Stop"), {"hooks": [waiting]}),
        (("PostToolUse",), wrote_entry),
    ]
else:
    plan = [
        (("Stop", "UserPromptSubmit"), {"hooks": [{"type": "command", "command": cmd, "timeout": 10}]}),
        (("PostToolUse",), wrote_entry),
    ]

def is_own_wake_hook(item):
    if not isinstance(item, dict):
        return False
    c = str(item.get("command", ""))
    refs_script = (f'"{script_path}"' in c) or (c == script_path) or c.startswith(script_path + " ")
    if not refs_script:
        return False
    return (f'KURA_WAKE_DIR="{state_dir}"' in c) or ("KURA_WAKE_DIR=" not in c)

for events, entry in plan:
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
            if isinstance(items, list):
                rem = [item for item in items if not is_own_wake_hook(item)]
                if len(rem) == len(items):
                    kept.append(group)
                elif rem:
                    kept.append({**group, "hooks": rem})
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
printf '%s\n' "$ORIGIN/api/v1/wake/poll" > "$TMP_URL"
chmod 600 "$TMP_URL"
mv -f "$TMP_URL" "$STATE_DIR/wake-url"
TMP_URL=""
if [ -n "$KEY" ]; then
  TMP_KEY=$(mktemp "$STATE_DIR/.wake-key.XXXXXX")
  cat > "$TMP_KEY" <<EOF
$KEY
EOF
  chmod 600 "$TMP_KEY"
  mv -f "$TMP_KEY" "$STATE_DIR/wake-key"
  TMP_KEY=""
fi

printf 'Wake hook (%s) is set up in %s. New sessions use it.\n' "$MODE" "$TARGET"
