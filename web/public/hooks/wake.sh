#!/bin/sh
# Long-poll or check Kura for waiting items without leaving duplicate processes
# or exposing the wake key in command-line arguments or logs.
# Usage: wake.sh [wait|check|wrote] [url]
# Reads the hook event JSON from stdin and the wake key from $KURA_WAKE_DIR/wake-key
# (default ~/.config/kura/wake-key, mode 0600 or 0400).

set -u

MODE="${1:-wait}"

# One-shot runs (-p/--print without --input-format stream-json) wait for SessionStart
# hooks up to their timeout; exit immediately in wait mode.
is_oneshot_wait() {
  pid="${CLAUDE_PID:-}"
  case "$pid" in
    ""|*[!0-9]*) pid="" ;;
  esac
  if [ -n "$pid" ]; then
    if [ -r "/proc/$pid/cmdline" ]; then
      has_print=0
      has_stream=0
      skip_first=1
      prev=""
      # Replace NUL with newline so POSIX sh can iterate over exact argv entries.
      while IFS= read -r arg; do
        if [ "$skip_first" = "1" ]; then
          skip_first=0
          continue
        fi
        case "$arg" in
          --) break ;;
          -p|--print) has_print=1 ;;
          --input-format=stream-json) has_stream=1 ;;
          stream-json) [ "$prev" = "--input-format" ] && has_stream=1 ;;
        esac
        prev="$arg"
      done <<EOF
$(tr '\0' '\n' < "/proc/$pid/cmdline" 2>/dev/null || true)
EOF
      if [ "$has_print" = "1" ] && [ "$has_stream" = "0" ]; then
        return 0
      fi
      [ "$skip_first" = "0" ] && return 1
    fi
    raw_args=$(ps -o args= -p "$pid" 2>/dev/null || true)
    if [ -n "$raw_args" ]; then
      case "$raw_args" in
        *"--input-format stream-json"*|*"--input-format=stream-json"*)
          return 1
          ;;
      esac
      case " $raw_args " in
        *" -p "*|*" --print "*)
          return 0
          ;;
      esac
      return 1
    fi
  fi
  [ "${CLAUDE_CODE_ENTRYPOINT:-}" = "sdk-cli" ]
}

if [ "$MODE" = "wait" ] && is_oneshot_wait; then
  exit 0
fi

URL="${2:-${KURA_WAKE_URL:-}}"
STATE_DIR="${KURA_WAKE_DIR:-${HOME:-}/.config/kura}"
KEY_FILE="$STATE_DIR/wake-key"
if [ -z "$URL" ] && [ -f "$STATE_DIR/wake-url" ]; then
  IFS= read -r URL < "$STATE_DIR/wake-url" || true
fi

# Never disturb the session when unconfigured or missing prerequisites.
[ -n "$URL" ] || exit 0
case "$URL" in
  https://*|http://*) ;;
  *) exit 0 ;;
esac
[ -f "$KEY_FILE" ] || exit 0
command -v curl >/dev/null 2>&1 || exit 0

# On Windows Python 3 is often called python or py, and python3 can be a stub that only points to the store.
PY=""
find_python() {
  for name in python3 python py; do
    if command -v "$name" >/dev/null 2>&1 &&
      "$name" -c 'import sys; sys.exit(sys.version_info[0] != 3)' </dev/null >/dev/null 2>&1; then
      PY="$name"
      return 0
    fi
  done
  return 1
}

# Python on Windows ends lines with a carriage return and does not read UTF-8 by itself.
py3() {
  PYTHONUTF8=1 "$PY" "$@" | tr -d '\r'
}

if command -v jq >/dev/null 2>&1; then
  PARSER="jq"
elif find_python; then
  PARSER="python"
else
  exit 0
fi

# Require owner-only permissions on the key file (no group/other bits) on Unix.
case "$(uname -s 2>/dev/null || true)" in
  MINGW*|MSYS*|CYGWIN*) ;;
  *)
    PERMS=""
    if PERMS=$(stat -c '%a' "$KEY_FILE" 2>/dev/null); then
      :
    elif PERMS=$(stat -f '%Lp' "$KEY_FILE" 2>/dev/null); then
      :
    else
      exit 0
    fi
    case "$PERMS" in
      400|600) ;;
      *) exit 0 ;;
    esac
    ;;
esac

IFS= read -r KEY < "$KEY_FILE" || true
KEY=$(printf '%s' "$KEY" | tr -d '\r\n"\\')
[ -n "$KEY" ] || exit 0

INPUT=$(cat 2>/dev/null || true)
[ -n "$INPUT" ] || exit 0

json_get() {
  field="$1"
  if [ "$PARSER" = "jq" ]; then
    printf '%s' "$INPUT" | jq -r --arg f "$field" '.[$f] // "" | tostring' 2>/dev/null || true
  else
    printf '%s' "$INPUT" | py3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
    v = d.get(sys.argv[1], "")
    if isinstance(v, bool):
        print("true" if v else "false")
    elif v is None:
        print("")
    else:
        print(str(v))
except Exception:
    print("")
' "$field" 2>/dev/null || true
  fi
}

SESSION_ID=$(json_get session_id)
CWD=$(json_get cwd)
EVENT=$(json_get hook_event_name)
STOP_ACTIVE=$(json_get stop_hook_active)

[ -n "$SESSION_ID" ] || exit 0
if [ "$MODE" = "check" ] && [ "$EVENT" = "Stop" ] && [ "$STOP_ACTIVE" = "true" ]; then
  exit 0
fi

# Read the folder's git remote URL and strip user name, token, query, and fragment.
strip_repo_url() {
  raw="$1"
  [ -n "$raw" ] || return 0
  if [ "$PARSER" = "python" ]; then
    py3 -c '
import re, sys
from urllib.parse import urlsplit, urlunsplit
s = sys.argv[1].strip()
if not s:
    sys.exit(0)
if "://" in s:
    p = urlsplit(s)
    netloc = p.hostname or ""
    if p.port:
        netloc = f"{netloc}:{p.port}"
    path = re.sub(r"\.git$", "", p.path.rstrip("/"), flags=re.I)
    print(urlunsplit((p.scheme, netloc, path, "", "")))
else:
    s = re.split(r"[?#]", s, 1)[0]
    if "@" in s:
        s = s.rsplit("@", 1)[1]
    m = re.match(r"^([^:/]+):(.+)$", s)
    if m:
        s = f"{m.group(1)}/{m.group(2)}"
    s = re.sub(r"\.git$", "", s.rstrip("/"), flags=re.I)
    print(s)
' "$raw" 2>/dev/null || true
  else
    printf '%s' "$raw" | sed -E \
      -e 's/[?#].*$//' \
      -e 's#^([a-zA-Z][a-zA-Z0-9+.-]*://)[^/@]+@#\1#' \
      -e 's#^[^@/:]+@([^:/]+):(.+)$#\1/\2#' \
      -e 's#/*$##' \
      -e 's#\.[gG][iI][tT]$##'
  fi
}

REPO=""
if [ -n "$CWD" ] && [ -d "$CWD" ] && command -v git >/dev/null 2>&1; then
  RAW_REPO=$(git -C "$CWD" remote get-url origin 2>/dev/null || true)
  if [ -n "$RAW_REPO" ]; then
    REPO=$(strip_repo_url "$RAW_REPO")
  fi
fi

build_body() {
  wsec="$1"
  active="$2"
  if [ "$PARSER" = "jq" ]; then
    jq -nc --arg sid "$SESSION_ID" --arg repo "$REPO" --argjson ws "$wsec" --argjson act "$active" \
      '{session_id: $sid, repo: $repo, wait_seconds: $ws, active: $act}'
  else
    py3 -c '
import json, sys
print(json.dumps({
    "session_id": sys.argv[1],
    "repo": sys.argv[2],
    "wait_seconds": int(sys.argv[3]),
    "active": sys.argv[4] == "true",
}))
' "$SESSION_ID" "$REPO" "$wsec" "$active"
  fi
}

format_notice() {
  file="$1"
  if [ "$PARSER" = "jq" ]; then
    jq -r '
      def plural($n; $s; $p): if $n == 1 then "\($n) \($s)" else "\($n) \($p)" end;
      def item_key: if (.key // "") == "" then .id else .key end;
      def is_waiting: (.kind == "question" or .kind == "plan");
      def is_standalone: (is_waiting and ((.key // "") == "" or .key == .id));
      if (.count // 0) <= 0 then ""
      else
        (.questions // 0) as $q |
        (.plans // 0) as $p |
        (.news // 0) as $n |
        ([
          (if $q > 0 then plural($q; "question"; "questions") else empty end),
          (if $p > 0 then plural($p; "plan"; "plans") else empty end)
        ] | join(" and ")) as $wWhat |
        ([(.items // [])[] | select(is_waiting) | item_key] | .[0:10] | join(", ")) as $wKeys |
        ([(.items // [])[] | select(is_waiting | not) | item_key] | .[0:10] | join(", ")) as $nKeys |
        ([(.items // [])[] | .other_project? | select(type == "string" and length > 0)] | reduce .[] as $x ([]; if index($x) then . else . + [$x] end) | .[0:10]) as $other |
        (if ($other | length) == 1 then " This is about project \($other[0]), not about this folder."
         elif ($other | length) > 1 then " This is about projects \($other | join(", ")), not about this folder."
         else "" end) as $otherTail |
        (any((.items // [])[]; is_standalone)) as $hasStandalone |
        (if $n == 1 then "1 answer or message" else "\($n) answers or messages" end) as $nWhat |
        if ($q + $p) > 0 and $n > 0 then
          "Kura: \($wWhat) waiting for your owner\(if $wKeys != "" then ": " + $wKeys else "" end); \($nWhat) for you\(if $nKeys != "" then ": " + $nKeys else "" end). Call list_notifications and get_task to read them.\($otherTail)"
        elif $n > 0 then
          "Kura: \($nWhat) for you\(if $nKeys != "" then ": " + $nKeys else "" end). Call list_notifications to read \(if $n == 1 then "it" else "them" end).\($otherTail)"
        elif $hasStandalone then
          "Kura: \($wWhat) waiting for your owner\(if $wKeys != "" then ": " + $wKeys else "" end). Call list_notifications or get_task with question_id to inspect.\($otherTail)"
        else
          "Kura: \($wWhat) waiting for your owner\(if $wKeys != "" then ": " + $wKeys else "" end). Call get_task to inspect.\($otherTail)"
        end
      end
    ' "$file" 2>/dev/null || true
  else
    py3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
if (d.get("count") or 0) <= 0:
    sys.exit(0)
items = d.get("items") or []
qn = d.get("questions") or 0
pn = d.get("plans") or 0
nn = d.get("news") or 0
w_parts = []
if qn > 0:
    w_parts.append(f"{qn} question" if qn == 1 else f"{qn} questions")
if pn > 0:
    w_parts.append(f"{pn} plan" if pn == 1 else f"{pn} plans")
w_what = " and ".join(w_parts)
w_items = [it for it in items if it.get("kind") in ("question", "plan")]
n_items = [it for it in items if it.get("kind") not in ("question", "plan")]
w_keys = ", ".join([(it.get("key") or it.get("id") or "") for it in w_items[:10] if (it.get("key") or it.get("id"))])
n_keys = ", ".join([(it.get("key") or it.get("id") or "") for it in n_items[:10] if (it.get("key") or it.get("id"))])
has_standalone = any(not it.get("key") or it.get("key") == it.get("id") for it in w_items)
n_what = "1 answer or message" if nn == 1 else f"{nn} answers or messages"
other_projects = []
for it in items:
    op = it.get("other_project")
    if isinstance(op, str) and op and op not in other_projects:
        other_projects.append(op)
other_projects = other_projects[:10]
if len(other_projects) == 1:
    other_tail = f" This is about project {other_projects[0]}, not about this folder."
elif len(other_projects) > 1:
    sep = ", "
    other_tail = f" This is about projects {sep.join(other_projects)}, not about this folder."
else:
    other_tail = ""
w_tail = f": {w_keys}" if w_keys else ""
n_tail = f": {n_keys}" if n_keys else ""
if (qn + pn) > 0 and nn > 0:
    print(f"Kura: {w_what} waiting for your owner{w_tail}; {n_what} for you{n_tail}. Call list_notifications and get_task to read them.{other_tail}")
elif nn > 0:
    pron = "it" if nn == 1 else "them"
    print(f"Kura: {n_what} for you{n_tail}. Call list_notifications to read {pron}.{other_tail}")
elif has_standalone:
    print(f"Kura: {w_what} waiting for your owner{w_tail}. Call list_notifications or get_task with question_id to inspect.{other_tail}")
else:
    print(f"Kura: {w_what} waiting for your owner{w_tail}. Call get_task to inspect.{other_tail}")
' < "$file" 2>/dev/null || true
  fi
}

json_field() {
  file="$1"
  field="$2"
  if [ "$PARSER" = "jq" ]; then
    jq -r --arg f "$field" '.[$f] // "" | tostring' "$file" 2>/dev/null || true
  else
    py3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
    v = d.get(sys.argv[1], "")
    if isinstance(v, bool):
        print("true" if v else "false")
    elif v is None:
        print("")
    else:
        print(str(v))
except Exception:
    print("")
' "$field" < "$file" 2>/dev/null || true
  fi
}

emit_check_json() {
  ev="$1"
  msg="$2"
  if [ "$PARSER" = "jq" ]; then
    if [ "$ev" = "Stop" ]; then
      jq -nc --arg r "$msg" '{decision: "block", reason: $r}'
    else
      jq -nc --arg ev "$ev" --arg r "$msg" '{hookSpecificOutput: {hookEventName: $ev, additionalContext: $r}}'
    fi
  else
    py3 -c '
import json, sys
ev, msg = sys.argv[1], sys.argv[2]
if ev == "Stop":
    print(json.dumps({"decision": "block", "reason": msg}, separators=(",", ":")))
else:
    print(json.dumps({"hookSpecificOutput": {"hookEventName": ev, "additionalContext": msg}}, separators=(",", ":")))
' "$ev" "$msg"
  fi
}

build_wrote_body() {
  if [ "$PARSER" = "jq" ]; then
    printf '%s' "$INPUT" | jq -c --arg sid "$SESSION_ID" --arg repo "$REPO" '
      def parse_str: if type == "string" then (try fromjson catch null) else . end;
      def unwrap:
        if type == "string" then
          (parse_str | if type == "object" then . else null end)
        elif type == "array" then
          ([.[] | select(type == "object" and .type == "text" and (.text | type == "string")) | (.text | parse_str) | select(type == "object")] | .[0])
        elif type == "object" then
          if (.isError == true or .is_error == true) then .
          elif (.structuredContent | type) == "object" then .structuredContent
          elif (.question | type) == "object" or (.plan | type) == "object" or (.comment | type) == "object" or (.task | type) == "object" then .
          elif (.content | type) == "array" then
            ([.content[] | select(type == "object" and .type == "text" and (.text | type == "string")) | (.text | parse_str) | select(type == "object")] | .[0])
          else .
          end
        else null
        end;
      def has_error:
        (.isError == true or .is_error == true or ((.error // "") | tostring | length) > 0);
      def tool_kind($tn):
        if ($tn == "ask_question" or $tn == "answer_question" or ($tn | endswith("__ask_question")) or ($tn | endswith("__answer_question"))) then "q"
        elif ($tn == "message_agent" or ($tn | endswith("__message_agent"))) then "m"
        elif ($tn == "claim_task" or ($tn | endswith("__claim_task"))) then "c"
        else null
        end;
      def first_str: map(select(type == "string" and length > 0)) | .[0];
      if (type != "object") or has_error then empty
      else
        (tool_kind(.tool_name // "")) as $kind |
        if $kind == null then empty
        else
          (.tool_response | unwrap) as $resp |
          if ($resp | type) != "object" or ($resp | has_error) then empty
          else
            (.tool_input | if type == "object" then . else {} end) as $in |
            if $kind == "q" then
              ([$resp.question.id?, $resp.plan.id?, $in.question_id?] | first_str) as $qid |
              if $qid != null then {session_id: $sid, repo: $repo, question_id: $qid}
              else
                ([$in.task_id?] | first_str) as $tid |
                if $tid != null then {session_id: $sid, repo: $repo, task_id: $tid} else empty end
              end
            elif $kind == "m" then
              ([$resp.comment.issue_id?, $in.task?, $in.task_id?] | first_str) as $tid |
              if $tid != null then {session_id: $sid, repo: $repo, task_id: $tid} else empty end
            else
              ([$resp.task.id?, $resp.task.key?] | first_str) as $tid |
              if $tid != null then {session_id: $sid, repo: $repo, task_id: $tid, claim: true} else empty end
            end
          end
        end
      end
    ' 2>/dev/null || true
  else
    printf '%s' "$INPUT" | py3 -c '
import json, sys

def has_error(obj):
    if obj.get("isError") is True or obj.get("is_error") is True:
        return True
    err = obj.get("error")
    return err is not None and err is not False and str(err) != ""

def unwrap(val):
    if isinstance(val, str):
        try:
            parsed = json.loads(val)
        except Exception:
            return None
        return parsed if isinstance(parsed, dict) else None
    if isinstance(val, list):
        for item in val:
            if isinstance(item, dict) and item.get("type") == "text" and isinstance(item.get("text"), str):
                try:
                    parsed = json.loads(item["text"])
                except Exception:
                    continue
                if isinstance(parsed, dict):
                    return parsed
        return None
    if isinstance(val, dict):
        if val.get("isError") is True or val.get("is_error") is True:
            return val
        if isinstance(val.get("structuredContent"), dict):
            return val["structuredContent"]
        if any(isinstance(val.get(k), dict) for k in ("question", "plan", "comment", "task")):
            return val
        if isinstance(val.get("content"), list):
            return unwrap(val["content"])
        return val
    return None

def first_str(*vals):
    for v in vals:
        if isinstance(v, str) and v:
            return v
    return None

sid, repo = sys.argv[1], sys.argv[2]
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
if not isinstance(d, dict) or has_error(d):
    sys.exit(0)
tn = d.get("tool_name")
if not isinstance(tn, str):
    sys.exit(0)
if tn in ("ask_question", "answer_question") or tn.endswith("__ask_question") or tn.endswith("__answer_question"):
    kind = "q"
elif tn == "message_agent" or tn.endswith("__message_agent"):
    kind = "m"
elif tn == "claim_task" or tn.endswith("__claim_task"):
    kind = "c"
else:
    sys.exit(0)
resp = unwrap(d.get("tool_response"))
if not isinstance(resp, dict) or has_error(resp):
    sys.exit(0)
inp = d.get("tool_input") if isinstance(d.get("tool_input"), dict) else {}
if kind == "q":
    q_obj = resp.get("question") if isinstance(resp.get("question"), dict) else {}
    p_obj = resp.get("plan") if isinstance(resp.get("plan"), dict) else {}
    qid = first_str(q_obj.get("id"), p_obj.get("id"), inp.get("question_id"))
    if qid:
        print(json.dumps({"session_id": sid, "repo": repo, "question_id": qid}, separators=(",", ":")))
    else:
        tid = first_str(inp.get("task_id"))
        if tid:
            print(json.dumps({"session_id": sid, "repo": repo, "task_id": tid}, separators=(",", ":")))
elif kind == "m":
    c_obj = resp.get("comment") if isinstance(resp.get("comment"), dict) else {}
    tid = first_str(c_obj.get("issue_id"), inp.get("task"), inp.get("task_id"))
    if tid:
        print(json.dumps({"session_id": sid, "repo": repo, "task_id": tid}, separators=(",", ":")))
else:
    t_obj = resp.get("task") if isinstance(resp.get("task"), dict) else {}
    tid = first_str(t_obj.get("id"), t_obj.get("key"))
    if tid:
        print(json.dumps({"session_id": sid, "repo": repo, "task_id": tid, "claim": True}, separators=(",", ":")))
' "$SESSION_ID" "$REPO" 2>/dev/null || true
  fi
}

if [ "$MODE" = "wrote" ]; then
  case "$URL" in
    */api/v1/wake/poll) WROTE_URL="${URL%/api/v1/wake/poll}/api/v1/wake/wrote" ;;
    */api/v1/wake/poll/) WROTE_URL="${URL%/api/v1/wake/poll/}/api/v1/wake/wrote" ;;
    */api/v1/wake/wrote) WROTE_URL="$URL" ;;
    *) exit 0 ;;
  esac
  BODY=$(build_wrote_body)
  [ -n "$BODY" ] || exit 0
  printf 'header = "Authorization: Bearer %s"\n' "$KEY" | \
    curl -sS --max-time 5 -o /dev/null \
      -X POST -H 'Content-Type: application/json' \
      --data "$BODY" --config - "$WROTE_URL" >/dev/null 2>&1 || true
  exit 0
fi

mkdir -p "$STATE_DIR" 2>/dev/null || exit 0
chmod 700 "$STATE_DIR" 2>/dev/null || true

RESP_FILE=$(mktemp "$STATE_DIR/.wake-resp.XXXXXX" 2>/dev/null) || exit 0
AUTH_FILE=""
CODE_FILE=""
CURL_PID=""
SLEEP_PID=""
PID_FILE=""

cleanup() {
  if [ -n "$CURL_PID" ]; then
    kill -TERM "$CURL_PID" 2>/dev/null || true
    wait "$CURL_PID" 2>/dev/null || true
    CURL_PID=""
  fi
  if [ -n "$SLEEP_PID" ]; then
    kill -TERM "$SLEEP_PID" 2>/dev/null || true
    wait "$SLEEP_PID" 2>/dev/null || true
    SLEEP_PID=""
  fi
  rm -f "$RESP_FILE" "$CODE_FILE" "$AUTH_FILE" 2>/dev/null || true
  if [ -n "$PID_FILE" ]; then
    rm -f "$PID_FILE.$$" 2>/dev/null || true
    if [ -f "$PID_FILE" ]; then
      cur_pid=""
      IFS=' ' read -r cur_pid _ < "$PID_FILE" 2>/dev/null || true
      if [ "$cur_pid" = "$$" ]; then
        rm -f "$PID_FILE" 2>/dev/null || true
      fi
    fi
  fi
}

trap 'cleanup; exit 0' INT TERM HUP
trap 'cleanup' EXIT

if [ "$MODE" = "check" ]; then
  BODY=$(build_body 0 true) || exit 0
  CODE=$(printf 'header = "Authorization: Bearer %s"\n' "$KEY" | \
    curl -sS --max-time 4 -o "$RESP_FILE" -w '%{http_code}' \
      -X POST -H 'Content-Type: application/json' \
      --data "$BODY" --config - "$URL" 2>/dev/null) || CODE="000"
  if [ "$CODE" = "200" ]; then
    NOTICE=$(format_notice "$RESP_FILE")
    if [ -n "$NOTICE" ]; then
      emit_check_json "$EVENT" "$NOTICE"
    fi
  fi
  exit 0
fi

# Hash session_id so PID file names stay safe and short.
if command -v sha256sum >/dev/null 2>&1; then
  SESS_HASH=$(printf '%s' "$SESSION_ID" | sha256sum | cut -d' ' -f1)
elif command -v shasum >/dev/null 2>&1; then
  SESS_HASH=$(printf '%s' "$SESSION_ID" | shasum -a 256 | cut -d' ' -f1)
else
  SESS_HASH=$(printf '%s' "$SESSION_ID" | cksum | tr ' ' '_')
fi

PID_FILE="$STATE_DIR/wake-$SESS_HASH.pid"
LOCK_DIR="$STATE_DIR/wake-$SESS_HASH.lock"

# Acquire a short per-session lock so replacing an older waiter is atomic.
LOCK_HELD=0
tries=0
while [ "$tries" -lt 10 ]; do
  if mkdir "$LOCK_DIR" 2>/dev/null; then
    LOCK_HELD=1
    break
  fi
  # Clear a stale lock left by a killed process.
  if [ -f "$LOCK_DIR/pid" ]; then
    lpid=""
    IFS= read -r lpid < "$LOCK_DIR/pid" 2>/dev/null || true
    if [ -n "$lpid" ] && ! kill -0 "$lpid" 2>/dev/null; then
      rm -rf "$LOCK_DIR" 2>/dev/null || true
      continue
    fi
  fi
  tries=$((tries + 1))
  sleep 0.05 2>/dev/null || sleep 1
done
if [ "$LOCK_HELD" = "1" ]; then
  printf '%s\n' "$$" > "$LOCK_DIR/pid" 2>/dev/null || true
  if [ -f "$PID_FILE" ]; then
    old_pid=""
    old_curl=""
    IFS=' ' read -r old_pid old_curl < "$PID_FILE" 2>/dev/null || true
    if [ -n "$old_curl" ] && [ "$old_curl" != "$$" ]; then
      kill -TERM "$old_curl" 2>/dev/null || true
    fi
    if [ -n "$old_pid" ] && [ "$old_pid" != "$$" ]; then
      kill -TERM "$old_pid" 2>/dev/null || true
    fi
  fi
  TMP_PID="$PID_FILE.$$"
  printf '%s %s\n' "$$" "" > "$TMP_PID" 2>/dev/null && mv -f "$TMP_PID" "$PID_FILE" 2>/dev/null || true
  rm -rf "$LOCK_DIR" 2>/dev/null || true
else
  # Another instance is actively replacing right now; avoid running two waiters.
  exit 0
fi

ACTIVE="true"
ERRS=0
POLL=0
MAX_POLLS=130

while [ "$POLL" -lt "$MAX_POLLS" ]; do
  # Exit quietly if a newer hook for this session took over.
  if [ -f "$PID_FILE" ]; then
    cur_pid=""
    IFS=' ' read -r cur_pid _ < "$PID_FILE" 2>/dev/null || true
    if [ -n "$cur_pid" ] && [ "$cur_pid" != "$$" ]; then
      exit 0
    fi
  fi
  POLL=$((POLL + 1))
  BODY=$(build_body 25 "$ACTIVE") || exit 0
  ACTIVE="false"
  CODE_FILE="$RESP_FILE.code"
  : > "$RESP_FILE"
  : > "$CODE_FILE"
  # Write the auth header to a 0600 file in $STATE_DIR so curl runs directly (not inside a pipe
  # subshell), keeping CURL_PID equal to the curl process itself for clean termination.
  AUTH_FILE=$(umask 077 && mktemp "$STATE_DIR/.wake-auth.XXXXXX" 2>/dev/null) || exit 0
  chmod 600 "$AUTH_FILE" 2>/dev/null || true
  printf 'header = "Authorization: Bearer %s"\n' "$KEY" > "$AUTH_FILE" 2>/dev/null || exit 0
  curl -sS --max-time 35 -o "$RESP_FILE" -w '%{http_code}' \
    -X POST -H 'Content-Type: application/json' \
    --data "$BODY" --config "$AUTH_FILE" "$URL" > "$CODE_FILE" 2>/dev/null &
  CURL_PID=$!
  TMP_PID="$PID_FILE.$$"
  printf '%s %s\n' "$$" "$CURL_PID" > "$TMP_PID" 2>/dev/null && mv -f "$TMP_PID" "$PID_FILE" 2>/dev/null || true
  wait "$CURL_PID" 2>/dev/null || true
  CURL_PID=""
  rm -f "$AUTH_FILE" 2>/dev/null || true
  AUTH_FILE=""
  CODE=""
  IFS= read -r CODE < "$CODE_FILE" 2>/dev/null || true
  rm -f "$CODE_FILE" 2>/dev/null || true
  CODE_FILE=""

  case "$CODE" in
    200)
      ERRS=0
      REPLACED=$(json_field "$RESP_FILE" replaced)
      if [ "$REPLACED" = "true" ]; then
        exit 0
      fi
      NOTICE=$(format_notice "$RESP_FILE")
      if [ -n "$NOTICE" ]; then
        printf '%s\n' "$NOTICE" >&2
        exit 2
      fi
      ;;
    401|403|404)
      exit 0
      ;;
    *)
      ERRS=$((ERRS + 1))
      case "$ERRS" in
        1) DELAY=2 ;;
        2) DELAY=15 ;;
        3) DELAY=30 ;;
        *) exit 0 ;;
      esac
      sleep "$DELAY" &
      SLEEP_PID=$!
      wait "$SLEEP_PID" 2>/dev/null || true
      SLEEP_PID=""
      ;;
  esac
done

exit 0
