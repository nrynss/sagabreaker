#!/bin/sh
# Sagabreaker production monitoring check (T8.8).
#
# Runs ON the production host (foleyflow) as root, driven by
# sagabreaker-check.timer (every 5 minutes). Each check is
# independent: all run, failures are collected, and the script
# exits non-zero if any check failed. One timestamped PASS/FAIL
# line per check goes to stdout (the systemd journal) and is
# appended to the log file below.
#
# Checks:
#   readiness  in-container GET /readyz answers status ok
#              (docker exec wget; the container publishes no host
#              port in production). SAGABREAKER_CHECK_URL overrides
#              the target with a host-side wget (test/debug only).
#   disk       volume filesystem free space: FAIL below 10% free
#              or below 2 GiB free (whichever is hit; both are
#              reported). df on the volume mountpoint.
#   ledger     host python3 read-only SQLite query on the volume
#              database: today's inference_charges count,
#              sum(actual), and pending (actual IS NULL) counts.
#              FAIL if a pending charge is stale (see below), or
#              today's count exceeds BUDGET_COUNT_ALERT, or (only
#              when BUDGET_NANOS_ALERT is set) today's actual
#              nanos exceed it. Under the production `free` rate
#              card actual is always 0, so the count and pending
#              signals are the real budget alerts; the nanos
#              check is for a future priced configuration.
#   health     docker inspect Health.Status == healthy.
#   forced     FAIL only when SAGABREAKER_FORCE_FAIL=1 (test-only
#              alert-path exercise; documented in operations.md).
#
# Pending staleness: inference_charges has a UTC `day` column but
# no timestamp, so "pending older than 1h" is approximated as
# pending rows whose day is before today (UTC). A charge reserved
# today is normally in flight for seconds-to-minutes (observed
# settling within one check interval) and is reported but not
# failed; a still-pending charge from a previous UTC day is
# unambiguously stale (>1h except for the first minutes after UTC
# midnight, where it is at most slightly over-eager) and needs
# provider reconciliation (docs/operations.md "Provider outage").
#
# Alerting: on failure only, if SAGABREAKER_ALERT_WEBHOOK is set
# (operator file /srv/sagabreaker/monitoring.env, mode 0600), the
# alert is delivered (ntfy) AND logged; with no webhook set it is
# log-only. The configured URL is an ntfy-style <base>/<topic>:
# the topic is parsed from the URL's last path segment and a JSON
# {topic,title,message} body is POSTed to <base>/ (5s timeout) —
# this works for ntfy.sh and any self-hosted ntfy base. If topic
# parsing fails, it falls back to a generic webhook POST of
# {service,checks,failures} JSON to the URL as-is. A failed alert
# POST is logged (WARN, without the URL/topic) and never masks
# the check result. The webhook value is never printed.
#
# Numeric thresholds: DISK_PCT_MIN / DISK_BYTES_MIN /
# BUDGET_COUNT_ALERT / LOG_MAX (and BUDGET_NANOS_ALERT when set)
# must be non-negative integers. An invalid override is a
# fail-closed `config` FAIL (exit non-zero) with the documented
# default used for the remaining comparisons — never silently
# ignored.
#
# Backup overlap: the daily backup stops the container for ~2s;
# a 5-minute check landing in that window can FAIL readiness (and
# possibly health) once and self-clears next run. The readiness
# check retries once after 3s before failing, which makes such a
# false-fail rarer. A FAIL confined to the backup window with a
# PASS 5 minutes later needs no action.
#
# Log rotation: when the log exceeds 1 MiB at startup, the last
# ~256 KiB are kept (tail copy back over the same file, so inode
# and mode are preserved; the first retained line may be partial).
set -eu

CONTAINER="${SAGABREAKER_CONTAINER:-sagabreaker-sagabreaker-1}"
VOLUME="${SAGABREAKER_VOLUME:-sagabreaker_sagabreaker-data}"
LOG_FILE="${SAGABREAKER_CHECK_LOG:-/var/log/sagabreaker-check.log}"
LOG_MAX_BYTES="${SAGABREAKER_CHECK_LOG_MAX_BYTES:-1048576}"
LOG_KEEP_BYTES="${SAGABREAKER_CHECK_LOG_KEEP_BYTES:-262144}"
DISK_PCT_MIN="${SAGABREAKER_DISK_FREE_PCT_MIN:-10}"
DISK_BYTES_MIN="${SAGABREAKER_DISK_FREE_BYTES_MIN:-2147483648}"
COUNT_ALERT="${SAGABREAKER_BUDGET_COUNT_ALERT:-${BUDGET_COUNT_ALERT:-200}}"
NANOS_ALERT="${SAGABREAKER_BUDGET_NANOS_ALERT:-${BUDGET_NANOS_ALERT:-}}"
ALERT_WEBHOOK="${SAGABREAKER_ALERT_WEBHOOK:-}"
CHECK_URL="${SAGABREAKER_CHECK_URL:-}"
FORCE_FAIL="${SAGABREAKER_FORCE_FAIL:-0}"

FAIL_COUNT=0
FAIL_NAMES=""

ts() { date -u +%Y-%m-%dT%H:%M:%SZ; }

emit() {
  printf '%s %s\n' "$(ts)" "$*"
  printf '%s %s\n' "$(ts)" "$*" >> "$LOG_FILE" 2>/dev/null || true
}

record_fail() {
  # record_fail <check-name> <detail> (check names listed once)
  _name="$1"
  shift
  FAIL_COUNT=$((FAIL_COUNT + 1))
  case " ${FAIL_NAMES} " in
    *" ${_name} "*) ;;
    *) FAIL_NAMES="${FAIL_NAMES} ${_name}" ;;
  esac
  emit "FAIL ${_name} $*"
}

record_pass() {
  # record_pass <check-name> <detail>
  _name="$1"
  shift
  emit "PASS ${_name} $*"
}

# --- numeric override validation (fail-closed) ---------------------------
is_nonneg_int() {
  case "$1" in
    ''|*[!0-9]*) return 1 ;;
    *) return 0 ;;
  esac
}
if ! is_nonneg_int "$DISK_PCT_MIN"; then
  record_fail config "SAGABREAKER_DISK_FREE_PCT_MIN=${DISK_PCT_MIN} not_a_non_negative_integer using_default=10"
  DISK_PCT_MIN=10
fi
if ! is_nonneg_int "$DISK_BYTES_MIN"; then
  record_fail config "SAGABREAKER_DISK_FREE_BYTES_MIN=${DISK_BYTES_MIN} not_a_non_negative_integer using_default=2147483648"
  DISK_BYTES_MIN=2147483648
fi
if ! is_nonneg_int "$COUNT_ALERT"; then
  record_fail config "BUDGET_COUNT_ALERT=${COUNT_ALERT} not_a_non_negative_integer using_default=200"
  COUNT_ALERT=200
fi
if [ -n "$NANOS_ALERT" ] && ! is_nonneg_int "$NANOS_ALERT"; then
  record_fail config "BUDGET_NANOS_ALERT=${NANOS_ALERT} not_a_non_negative_integer using_default=unset"
  NANOS_ALERT=""
fi
if ! is_nonneg_int "$LOG_MAX_BYTES"; then
  record_fail config "SAGABREAKER_CHECK_LOG_MAX_BYTES=${LOG_MAX_BYTES} not_a_non_negative_integer using_default=1048576"
  LOG_MAX_BYTES=1048576
fi
if ! is_nonneg_int "$LOG_KEEP_BYTES"; then
  record_fail config "SAGABREAKER_CHECK_LOG_KEEP_BYTES=${LOG_KEEP_BYTES} not_a_non_negative_integer using_default=262144"
  LOG_KEEP_BYTES=262144
fi
if [ "$LOG_KEEP_BYTES" -gt "$LOG_MAX_BYTES" ]; then
  LOG_KEEP_BYTES="$LOG_MAX_BYTES"
fi

# Log size cap: when over the limit, keep the last ~256 KiB.
# The tail is written to a temp file in the same directory and
# copied back over the log (same inode/mode, unlike mv).
if [ -f "$LOG_FILE" ]; then
  _size=$(wc -c < "$LOG_FILE" 2>/dev/null || echo 0)
  _size=$(printf '%s' "$_size" | tr -d ' ')
  case "$_size" in
    ''|*[!0-9]*) _size=0 ;;
  esac
  if [ "$_size" -gt "$LOG_MAX_BYTES" ]; then
    _log_tmp=""
    if _log_tmp=$(mktemp "${LOG_FILE}.tmp.XXXXXX" 2>/dev/null); then
      if tail -c "$LOG_KEEP_BYTES" "$LOG_FILE" > "$_log_tmp" 2>/dev/null; then
        cat "$_log_tmp" > "$LOG_FILE" 2>/dev/null || true
      fi
      rm -f "$_log_tmp"
    fi
    emit "INFO log_truncated previous_bytes=${_size} max_bytes=${LOG_MAX_BYTES} kept_tail_bytes=${LOG_KEEP_BYTES}"
  fi
fi

# --- (a) readiness (retry once after 3s: backup stop-window, etc.) -------
fetch_readyz() {
  if [ -n "$CHECK_URL" ]; then
    wget -qO- "$CHECK_URL" 2>/dev/null
  else
    docker exec "$CONTAINER" wget -qO- http://127.0.0.1:8080/readyz 2>/dev/null
  fi
}
if [ -n "$CHECK_URL" ]; then
  _ready_target="url=${CHECK_URL}"
else
  _ready_target="container=${CONTAINER}"
fi
_ready_ok=0
_ready_fail="fetch_failed"
_ready_attempts=0
_body=""
while [ "$_ready_attempts" -lt 2 ]; do
  _ready_attempts=$((_ready_attempts + 1))
  _body=""
  if _body=$(fetch_readyz); then
    case "$_body" in
      *'"status":"ok"'*) _ready_ok=1; break ;;
      *) _ready_fail="unexpected_body" ;;
    esac
  else
    _ready_fail="fetch_failed"
  fi
  if [ "$_ready_attempts" -eq 1 ]; then
    sleep 3
  fi
done
if [ "$_ready_ok" = 1 ]; then
  record_pass readiness "${_ready_target} status_ok attempts=${_ready_attempts}"
else
  record_fail readiness "${_ready_target} ${_ready_fail} attempts=${_ready_attempts} (retry_once_after_3s)"
fi

# --- (b) disk -------------------------------------------------------------
MOUNTPOINT=""
if MOUNTPOINT=$(docker volume inspect -f '{{.Mountpoint}}' "$VOLUME" 2>/dev/null) && [ -n "$MOUNTPOINT" ]; then
  _df=""
  if _df=$(df -P "$MOUNTPOINT" 2>/dev/null); then
    # df -P columns: Filesystem 1024-blocks Used Available Capacity% Mounted
    _avail_kb=$(printf '%s\n' "$_df" | awk 'NR==2 {print $4}')
    _cap=$(printf '%s\n' "$_df" | awk 'NR==2 {sub(/%/,"",$5); print $5}')
    case "$_avail_kb" in ''|*[!0-9-]*) _avail_kb="" ;; esac
    case "$_cap" in ''|*[!0-9-]*) _cap="" ;; esac
    if [ -n "$_avail_kb" ] && [ -n "$_cap" ]; then
      _free_bytes=$((_avail_kb * 1024))
      _free_pct=$((100 - _cap))
      _detail="mountpoint=${MOUNTPOINT} free_pct=${_free_pct} free_bytes=${_free_bytes} pct_min=${DISK_PCT_MIN} bytes_min=${DISK_BYTES_MIN}"
      if [ "$_free_pct" -lt "$DISK_PCT_MIN" ] || [ "$_free_bytes" -lt "$DISK_BYTES_MIN" ]; then
        record_fail disk "$_detail"
      else
        record_pass disk "$_detail"
      fi
    else
      record_fail disk "mountpoint=${MOUNTPOINT} df_parse_failed"
    fi
  else
    record_fail disk "mountpoint=${MOUNTPOINT} df_failed"
  fi
else
  record_fail disk "volume=${VOLUME} inspect_or_mountpoint_failed"
  MOUNTPOINT=""
fi

# --- (c) budget / ledger --------------------------------------------------
if [ -n "$MOUNTPOINT" ]; then
  DB_PATH="${MOUNTPOINT}/sagabreaker/sagabreaker.db"
else
  # Fall back to the canonical Docker volume path so the ledger
  # check still runs (and fails on its own merits) even when the
  # disk check could not inspect the volume.
  DB_PATH="/var/lib/docker/volumes/${VOLUME}/_data/sagabreaker/sagabreaker.db"
fi

_ledger=""
if _ledger=$(python3 - "$DB_PATH" 2>/dev/null <<'PYEOF'
import sqlite3, sys
db = sys.argv[1]
con = sqlite3.connect("file:%s?mode=ro" % db, uri=True)
today = con.execute("SELECT date('now')").fetchone()[0]
count_today = con.execute(
    "SELECT COUNT(*) FROM inference_charges WHERE day=?", (today,)).fetchone()[0]
actual_today = con.execute(
    "SELECT COALESCE(SUM(actual),0) FROM inference_charges WHERE day=?",
    (today,)).fetchone()[0]
pending_total = con.execute(
    "SELECT COUNT(*) FROM inference_charges WHERE actual IS NULL").fetchone()[0]
pending_stale = con.execute(
    "SELECT COUNT(*) FROM inference_charges WHERE actual IS NULL AND day<?",
    (today,)).fetchone()[0]
print("%d %d %d %d" % (count_today, actual_today, pending_total, pending_stale))
PYEOF
); then
  # shellcheck disable=SC2086  # word splitting of the 4-number summary is intended
  set -- $_ledger
  _count="${1:-}"; _actual="${2:-}"; _pending="${3:-}"; _pending_stale="${4:-}"
  case "$_count" in ''|*[!0-9-]*) _count="" ;; esac
  case "$_actual" in ''|*[!0-9-]*) _actual="" ;; esac
  case "$_pending" in ''|*[!0-9-]*) _pending="" ;; esac
  case "$_pending_stale" in ''|*[!0-9-]*) _pending_stale="" ;; esac
  if [ -z "$_count" ] || [ -z "$_actual" ] || [ -z "$_pending" ] || [ -z "$_pending_stale" ]; then
    record_fail ledger "db=${DB_PATH} parse_failed raw=${_ledger}"
  else
    _detail="count_today=${_count} actual_today=${_actual} pending=${_pending} pending_stale=${_pending_stale} count_alert=${COUNT_ALERT} nanos_alert=${NANOS_ALERT:-unset}"
    _ledger_failed=0
    if [ "$_pending_stale" -gt 0 ]; then _ledger_failed=1; fi
    if [ "$_count" -gt "$COUNT_ALERT" ]; then _ledger_failed=1; fi
    # NANOS_ALERT is validated above: empty (unset) or a non-negative int.
    if [ -n "$NANOS_ALERT" ] && [ "$_actual" -gt "$NANOS_ALERT" ]; then _ledger_failed=1; fi
    if [ "$_ledger_failed" = 1 ]; then
      record_fail ledger "$_detail"
    else
      record_pass ledger "$_detail"
    fi
  fi
else
  record_fail ledger "db=${DB_PATH} query_failed"
fi

# --- (d) container health -------------------------------------------------
_health=""
if _health=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$CONTAINER" 2>/dev/null); then
  if [ "$_health" = "healthy" ]; then
    record_pass health "container=${CONTAINER} status=healthy"
  else
    record_fail health "container=${CONTAINER} status=${_health}"
  fi
else
  record_fail health "container=${CONTAINER} inspect_failed"
fi

# --- test-only forced failure --------------------------------------------
if [ "$FORCE_FAIL" = "1" ]; then
  record_fail forced "SAGABREAKER_FORCE_FAIL=1 test-only check"
fi

# --- summary + alert delivery (ntfy-style URL, generic fallback) ----------
if [ "$FAIL_COUNT" -gt 0 ]; then
  emit "FAIL summary failures=${FAIL_COUNT} checks:${FAIL_NAMES}"
  if [ -n "$ALERT_WEBHOOK" ]; then
    # Failure check names are fixed identifiers (no quoting risk).
    _checks_json=""
    for _n in $FAIL_NAMES; do
      if [ -z "$_checks_json" ]; then _checks_json="\"${_n}\""; else _checks_json="${_checks_json},\"${_n}\""; fi
    done
    # ntfy-style URL <base>/<topic>: parse the topic from the last
    # path segment (trailing slashes stripped first). A valid topic
    # is [A-Za-z0-9._-]+ only; anything else (query strings, empty
    # segment, ...) falls back to the generic webhook POST below.
    _wh_url="${ALERT_WEBHOOK}"
    while [ "${_wh_url}" != "${_wh_url%/}" ]; do _wh_url="${_wh_url%/}"; done
    _ntfy_topic="${_wh_url##*/}"
    _ntfy_base=""
    case "$_wh_url" in
      */*) _ntfy_base="${_wh_url%/*}" ;;
    esac
    case "$_ntfy_topic" in
      ''|*[!A-Za-z0-9._-]*|*://*)
        _ntfy_topic=""
        ;;
    esac
    # A bare "https://host" (no path) yields topic="host" above;
    # require a path segment after the authority by checking the
    # remainder after scheme:// contains a slash with a topic.
    if [ -n "$_ntfy_topic" ]; then
      _wh_rest="${_wh_url#*://}"
      case "$_wh_rest" in
        */*) ;;
        *) _ntfy_topic="" ;;
      esac
    fi
    if command -v curl >/dev/null 2>&1; then
      if [ -n "$_ntfy_topic" ] && [ -n "$_ntfy_base" ]; then
        _ntfy_msg="sagabreaker check failures=${FAIL_COUNT} checks:${FAIL_NAMES} $(ts)"
        _ntfy_payload="{\"topic\":\"${_ntfy_topic}\",\"title\":\"sagabreaker check failed\",\"message\":\"${_ntfy_msg}\"}"
        if curl -fsS --max-time 5 -H 'Content-Type: application/json' -d "$_ntfy_payload" "${_ntfy_base}/" >/dev/null 2>&1; then
          emit "INFO alert webhook_delivered mode=ntfy failures=${FAIL_COUNT}"
        else
          emit "WARN alert webhook_failed mode=ntfy failures=${FAIL_COUNT} (alert failure does not mask check result)"
        fi
      else
        _payload="{\"service\":\"sagabreaker\",\"timestamp\":\"$(ts)\",\"checks\":[${_checks_json}],\"failures\":${FAIL_COUNT}}"
        if curl -fsS --max-time 5 -H 'Content-Type: application/json' -d "$_payload" "$ALERT_WEBHOOK" >/dev/null 2>&1; then
          emit "INFO alert webhook_delivered mode=generic failures=${FAIL_COUNT}"
        else
          emit "WARN alert webhook_failed mode=generic failures=${FAIL_COUNT} (alert failure does not mask check result)"
        fi
      fi
    else
      emit "WARN alert webhook_configured_but_curl_missing failures=${FAIL_COUNT}"
    fi
  else
    emit "INFO alert log_only_no_webhook_configured failures=${FAIL_COUNT}"
  fi
  exit 1
fi

emit "PASS summary failures=0"
exit 0
