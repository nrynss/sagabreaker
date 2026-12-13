#!/bin/sh
# Binary smoke test (T6.3, docs/operations.md): proves a standalone
# binary built with the web UI embedded serves a stored atlas with
# no web/ directory beside it and no SUBQ_API_KEY, and that restart
# and restore-from-copy preserve the public work/analysis links
# while private books stay invisible across sessions.
#
# Usage: deploy/smoke.sh /path/to/sagabreaker-binary
#
# Precondition: the binary must embed the REAL web build, not the
# committed placeholder. Build it first (docs/operations.md):
#   (cd web && npm ci && npm run build)
#   cp -r web/dist/. internal/app/dist/
#   go build -o /tmp/sagabreaker ./cmd/sagabreaker
#   afterwards restore the placeholder:
#   rm -rf internal/app/dist/assets  (and restore dist/index.html)
#
# Env: SMOKE_PORT (default 18080, must be free on 127.0.0.1).
#      SMOKE_PID_FILE (default <binary dir>/sagabreaker-smoke.pid).
#
# Orphan recovery: the script traps EXIT/INT/TERM and always
# kills + verifies its binary. It CANNOT run a trap on SIGKILL,
# so a SIGKILLed smoke run can orphan the binary. The binary pid
# is therefore written to the pidfile at every start (and removed
# on verified stop): recover with
#   kill "$(cat "$SMOKE_PID_FILE")"; rm -f "$SMOKE_PID_FILE"
# A later run refuses to start while a pidfile pid matching this
# binary is still alive, instead of colliding with the orphan.
set -eu

BIN="${1:?usage: smoke.sh /path/to/sagabreaker-binary}"
[ -x "$BIN" ] || { echo "smoke: binary not executable: $BIN" >&2; exit 1; }
# Resolve to an absolute path: start() cd's elsewhere before exec.
case "$BIN" in
  /*) ;;
  *) BIN="$(pwd)/$BIN" ;;
esac
[ -x "$BIN" ] || { echo "smoke: binary not executable: $BIN" >&2; exit 1; }
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORT="${SMOKE_PORT:-18080}"
BASE="http://127.0.0.1:$PORT"
PIDFILE="${SMOKE_PID_FILE:-$(dirname "$BIN")/sagabreaker-smoke.pid}"
if ! WORK="$(mktemp -d)"; then
  echo "smoke: mktemp -d failed" >&2
  exit 1
fi
DATA="$WORK/data"
RUN_DIR="$WORK/run"
mkdir -p "$RUN_DIR"
PID=""
FAILED=0
fail() { FAILED=1; echo "SMOKE FAIL: $*" >&2; exit 1; }

# A pid is dead when it is gone or a zombie (not yet reaped).
pid_dead() {
  if ! kill -0 "$1" 2>/dev/null; then return 0; fi
  [ "$(awk '{print $3}' "/proc/$1/stat" 2>/dev/null)" = "Z" ]
}
wait_dead() { # $1 = pid, $2 = tenths of a second to allow
  i=0
  while [ "$i" -lt "$2" ]; do
    pid_dead "$1" && return 0
    i=$((i + 1)); sleep 0.1
  done
  pid_dead "$1"
}
kill_pid() { # best-effort hard kill used by stop() and the trap
  [ -n "$1" ] || return 0
  kill "$1" 2>/dev/null || true
  wait_dead "$1" 100 && { wait "$1" 2>/dev/null || true; return 0; }
  kill -9 "$1" 2>/dev/null || true
  wait_dead "$1" 50 && { wait "$1" 2>/dev/null || true; return 0; }
  return 1
}
remove_pidfile() { # $1 = pid the file must name to be removed
  [ -f "$PIDFILE" ] || return 0
  [ "$(cat "$PIDFILE" 2>/dev/null)" = "$1" ] && rm -f "$PIDFILE"
  return 0
}
cleanup() {
  rc=$?
  if [ "$rc" = 0 ] && [ "$FAILED" = 1 ]; then rc=1; fi
  if [ -n "$PID" ]; then
    kill_pid "$PID" || echo "smoke: WARNING: pid $PID still alive after kill" >&2
    remove_pidfile "$PID"
  fi
  rm -rf "$WORK"
  exit "$rc"
}
trap cleanup EXIT INT TERM

port_closed() {
  if curl -s --max-time 2 -o /dev/null "$BASE/healthz" 2>/dev/null; then
    return 1 # something still answers on the port
  fi
  if command -v ss >/dev/null 2>&1; then
    if ss -ltn 2>/dev/null | grep -q ":$PORT "; then return 1; fi
  fi
  return 0
}

start() { # $1 = data dir
  # Refuse to collide with an orphan from a SIGKILLed earlier run
  # (its trap could not run, but its pidfile remains).
  if [ -f "$PIDFILE" ]; then
    old="$(cat "$PIDFILE" 2>/dev/null || true)"
    if [ -n "$old" ] && kill -0 "$old" 2>/dev/null; then
      oldcmd="$(tr '\0' ' ' < "/proc/$old/cmdline" 2>/dev/null || true)"
      case "$oldcmd" in
        *"$BIN"*) fail "orphan binary pid $old from a previous run is still alive (pidfile $PIDFILE); recover with: kill $old; rm -f $PIDFILE" ;;
      esac
    fi
    rm -f "$PIDFILE" # stale pidfile (dead or reused pid): drop it
  fi
  port_closed || fail "port $PORT already in use before start (orphan from a previous run?)"
  # exec in the subshell so $! IS the binary pid (no wrapper between
  # the script and the process it must later kill and verify).
  (cd "$RUN_DIR" && exec env -u SUBQ_API_KEY \
    SAGABREAKER_FIXTURE=true \
    SAGABREAKER_ADDR="127.0.0.1:$PORT" \
    SAGABREAKER_DATA_DIR="$1" \
    "$BIN" >"$WORK/server.log" 2>&1) &
  PID=$!
  printf '%s\n' "$PID" > "$PIDFILE" 2>/dev/null \
    || echo "smoke: WARNING: cannot write pidfile $PIDFILE (SIGKILL orphan recovery unavailable)" >&2
  pid_dead "$PID" && { cat "$WORK/server.log" >&2; fail "binary exited immediately (data=$1)"; }
  cmdline="$(tr '\0' ' ' < "/proc/$PID/cmdline" 2>/dev/null || true)"
  case "$cmdline" in
    *"$BIN"*) ;;
    *) kill_pid "$PID" || true; fail "pid $PID cmdline $cmdline does not match binary $BIN" ;;
  esac
  i=0
  while [ $i -lt 50 ]; do
    if curl -sf "$BASE/healthz" >/dev/null 2>&1; then break; fi
    pid_dead "$PID" && { cat "$WORK/server.log" >&2; fail "binary died during startup (data=$1)"; }
    i=$((i + 1)); sleep 0.2
  done
  [ "$i" -lt 50 ] || { cat "$WORK/server.log" >&2; fail "server did not become healthy (data=$1)"; }
  curl -sf "$BASE/readyz" >/dev/null 2>&1 || fail "/readyz not answering after start"
  if command -v ss >/dev/null 2>&1; then
    listener="$(ss -ltnp 2>/dev/null | grep ":$PORT " || true)"
    case "$listener" in
      *"pid=$PID,"*) ;;
      *) kill_pid "$PID" || true; fail "listener on port $PORT is not pid $PID: $listener" ;;
    esac
  fi
}
stop() {
  [ -n "$PID" ] || return 0
  old="$PID"
  kill_pid "$old" || fail "pid $old still alive after TERM+KILL"
  pid_dead "$old" || fail "pid $old still alive after kill"
  if ! port_closed; then
    fail "port $PORT still answering/listening after pid $old died (orphan listener?)"
  fi
  remove_pidfile "$old"
  PID=""
  echo "stopped pid $old (dead, port $PORT closed)"
}
json_field() { # $1 = json text, $2 = field name (first occurrence)
  printf %s "$1" | sed -n "s/.*\"$2\": *\"\\([^\"]*\\)\".*/\\1/p" | head -n 1
}

echo "== start (fixture mode, no key, cwd=$RUN_DIR with no web/, pidfile=$PIDFILE)"
start "$DATA"
health="$(curl -s "$BASE/healthz")"
echo "healthz: $health"
case "$health" in *'"provider":"fixture"'*) ;; *) fail "healthz provider not fixture";; esac

echo "== embedded UI"
index_html="$(curl -s "$BASE/")"
case "$index_html" in
  *'assets/index-'*) ;;
  *) echo "$index_html" | head -c 400 >&2; fail "GET / is not the real embedded UI (placeholder? rebuild per docs/operations.md)" ;;
esac
asset="$(printf %s "$index_html" | sed -n 's/.*src="\([^"]*\.js\)".*/\1/p' | head -n 1)"
curl -sf -o /dev/null "$BASE$asset" || fail "embedded asset $asset not served"

echo "== private upload as reader A"
jar_a="$WORK/jar-a.txt"; jar_b="$WORK/jar-b.txt"; : >"$jar_a"; : >"$jar_b"
upload="$(curl -s -c "$jar_a" -b "$jar_a" -H 'Content-Type: text/plain' \
  --data-binary @"$ROOT/testdata/stories/the-bell-book.txt" "$BASE/works")"
PRIVATE_ID="$(json_field "$upload" id)"
[ -n "$PRIVATE_ID" ] || fail "upload did not return a work id: $upload"
echo "private work: $PRIVATE_ID"
cookie_value="$(awk '$6=="saga_reader"{print $7}' "$jar_a")"
[ -n "$cookie_value" ] || fail "no reader cookie issued"
OWNER_A="reader-$(printf %s "$cookie_value" | sha256sum | awk '{print $1}')"
echo "reader A owner id derived from its cookie: $OWNER_A"

echo "== corpus import + fixture precompute as reader A (server stopped)"
stop
(cd "$ROOT" && go run ./scripts/corpus \
  -root "$ROOT" -data-dir "$DATA" -owner "$OWNER_A" \
  -edition the-bell-book -fixture -execute -precompute \
  -budget-nanos 100000000) >"$WORK/corpus.log" 2>&1 \
  || { cat "$WORK/corpus.log" >&2; fail "corpus import/precompute"; }
cat "$WORK/corpus.log"
ledger="$DATA/corpus-ledger.json"
PUBLIC_ID="$(json_field "$(cat "$ledger")" work_id)"
ANALYSIS_ID="$(json_field "$(cat "$ledger")" analysis_id)"
[ -n "$PUBLIC_ID" ] && [ -n "$ANALYSIS_ID" ] || fail "ledger missing public work/analysis ids"
echo "public work: $PUBLIC_ID analysis: $ANALYSIS_ID"

check_atlas() { # $1 = label
  open="$(curl -s -b "$jar_a" -c "$jar_a" -X POST "$BASE/works/$PUBLIC_ID/open")"
  sess="$(json_field "$open" session)"
  [ -n "$sess" ] || fail "$1: opening public work failed: $open"
  atlas="$(curl -s -w '\n%{http_code}' -b "$jar_a" \
    "$BASE/works/$PUBLIC_ID/sessions/$sess/atlas?analysis_id=$ANALYSIS_ID")"
  code="$(printf %s "$atlas" | tail -n 1)"
  [ "$code" = "200" ] || fail "$1: atlas GET = $code: $atlas"
  printf %s "$atlas" | grep -q '"Mina"' || fail "$1: stored atlas has no Mina: $atlas"
  echo "$1: stored atlas served (Mina present), work=$PUBLIC_ID analysis=$ANALYSIS_ID"
}

echo "== restart: stored atlas without Savant (fixture transport, key unset)"
start "$DATA"
check_atlas "restart"

echo "== privacy across sessions"
code="$(curl -s -o /dev/null -w '%{http_code}' -b "$jar_b" -X POST "$BASE/works/$PRIVATE_ID/open")"
[ "$code" = "404" ] || fail "reader B opened reader A's private book: $code"
open_b="$(curl -s -b "$jar_b" -c "$jar_b" -X POST "$BASE/works/$PUBLIC_ID/open")"
sess_b="$(json_field "$open_b" session)"
[ -n "$sess_b" ] || fail "reader B could not open the public edition: $open_b"
code="$(curl -s -o /dev/null -w '%{http_code}' -b "$jar_b" \
  "$BASE/works/$PUBLIC_ID/sessions/$sess_b/atlas?analysis_id=$ANALYSIS_ID")"
[ "$code" = "404" ] || fail "reader B read reader A's analysis: $code"
echo "privacy: private book 404 for B; public edition opens for B; A's analysis 404 for B"

echo "== reload preserves links (plain restart again)"
stop; start "$DATA"
check_atlas "second restart"

echo "== restore from a stopped copy preserves links"
stop
cp -a "$DATA" "$WORK/data-copy"
start "$WORK/data-copy"
check_atlas "restore-from-copy"
stop

echo "SMOKE OK"
