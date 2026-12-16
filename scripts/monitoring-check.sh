#!/usr/bin/env bash
# Probe /api/v1/health and verify alert hysteresis and recovery against loopback targets.
set -euo pipefail

mode="probe"
base_url=""
alert_url=""
dry_run=0
timeout_sec="10"
interval_sec="0"
threshold="3"
max_probes="20"
report_file=""

usage() {
  cat <<'USAGE'
Usage: scripts/monitoring-check.sh [options]

Check API, database, and PostGIS health, or test alert and recovery rules against a local mock target.

Options:
  --help               Show this help text and exit 0.
  --mode <mode>        Select probe (default) or verify-alerts.
  --url <base_url>     Set the target base URL (for example, http://127.0.0.1:8080).
  --alert-url <url>    Set the webhook URL for verify-alerts mode (loopback only).
  --dry-run            Print alert and recovery payloads to stdout instead of sending a webhook.
  --timeout <sec>      Set the request timeout in seconds (default: 10).
  --interval <sec>     Set the delay between probes in seconds (default: 0).
  --threshold <int>    Set consecutive failures before an alert fires (default: 3).
  --max-probes <int>   Set maximum probes in verify-alerts mode (default: 20).
  --report-file <path> Write a sanitized JSON or Markdown report to this path.
USAGE
}

require_value() {
  local flag="$1"
  if [[ $# -lt 2 || -z "${2:-}" ]]; then
    echo "monitoring-check: missing value for $flag" >&2
    exit 2
  fi
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --help|-h)
      usage
      exit 0
      ;;
    --mode)
      require_value "$@"
      mode="$2"
      shift 2
      ;;
    --url)
      require_value "$@"
      base_url="$2"
      shift 2
      ;;
    --alert-url)
      require_value "$@"
      alert_url="$2"
      shift 2
      ;;
    --dry-run)
      dry_run=1
      shift
      ;;
    --timeout)
      require_value "$@"
      timeout_sec="$2"
      shift 2
      ;;
    --interval)
      require_value "$@"
      interval_sec="$2"
      shift 2
      ;;
    --threshold)
      require_value "$@"
      threshold="$2"
      shift 2
      ;;
    --max-probes)
      require_value "$@"
      max_probes="$2"
      shift 2
      ;;
    --report-file)
      require_value "$@"
      report_file="$2"
      shift 2
      ;;
    *)
      echo "monitoring-check: unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ -z "$base_url" ]]; then
  echo "monitoring-check: --url is required" >&2
  exit 2
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "monitoring-check: python3 is required" >&2
  exit 2
fi

if ! command -v curl >/dev/null 2>&1; then
  echo "monitoring-check: curl is required" >&2
  exit 2
fi

# Validate numeric flags.
if ! python3 - "$timeout_sec" "$interval_sec" "$threshold" "$max_probes" <<'PY'
import sys

timeout_s, interval_s, threshold_s, max_probes_s = sys.argv[1:5]
try:
    t = float(timeout_s)
    if t <= 0:
        raise ValueError("timeout must be positive")
except ValueError:
    sys.stderr.write(f"monitoring-check: invalid --timeout: {timeout_s}\n")
    sys.exit(2)

try:
    iv = float(interval_s)
    if iv < 0:
        raise ValueError("interval must be non-negative")
except ValueError:
    sys.stderr.write(f"monitoring-check: invalid --interval: {interval_s}\n")
    sys.exit(2)

for name, raw in (("--threshold", threshold_s), ("--max-probes", max_probes_s)):
    if not raw.isdigit() or int(raw) < 1:
        sys.stderr.write(f"monitoring-check: invalid {name}: {raw}\n")
        sys.exit(2)
PY
then
  exit 2
fi

# Validate URL syntax and enforce the Dual Loopback Safety Invariant before any network call.
# In any mode other than probe, both --url and --alert-url (when set) must use a loopback host.
validate_url_and_guard() {
  local label="$1"
  local raw_url="$2"
  local require_loopback="$3"
  python3 - "$label" "$raw_url" "$require_loopback" <<'PY'
import sys
from urllib.parse import urlsplit

label, raw_url, req_loop = sys.argv[1:4]
parsed = urlsplit(raw_url)
scheme = (parsed.scheme or "").lower()
if scheme not in ("http", "https"):
    sys.stderr.write(f"monitoring-check: {label} must use http or https\n")
    sys.exit(2)

host = (parsed.hostname or "").lower()
if not host:
    sys.stderr.write(f"monitoring-check: {label} has no host\n")
    sys.exit(2)

if req_loop == "1":
    allowed = ("127.0.0.1", "localhost", "::1", "[::1]")
    if host not in allowed:
        sys.stderr.write(
            f"monitoring-check: refused non-loopback host '{host}' in {label} (loopback only)\n"
        )
        sys.exit(2)

# Print sanitized host[:port] and sanitized URL without credentials or query string.
display_host = f"[{host}]" if ":" in host else host
if parsed.port is not None:
    display_host = f"{display_host}:{parsed.port}"
clean_path = parsed.path or ""
clean_url = f"{scheme}://{display_host}{clean_path}"
sys.stdout.write(f"{display_host}\t{clean_url}\n")
PY
}

require_loopback="0"
if [[ "$mode" != "probe" ]]; then
  require_loopback="1"
fi

if ! url_meta=$(validate_url_and_guard "--url" "$base_url" "$require_loopback"); then
  exit 2
fi
target_host=${url_meta%%$'\t'*}
clean_base_url=${url_meta#*$'\t'}
probe_url="${clean_base_url%/}/api/v1/health"

alert_host=""
clean_alert_url=""
if [[ -n "$alert_url" ]]; then
  if ! alert_meta=$(validate_url_and_guard "--alert-url" "$alert_url" "$require_loopback"); then
    exit 2
  fi
  alert_host=${alert_meta%%$'\t'*}
  clean_alert_url=${alert_meta#*$'\t'}
fi

case "$mode" in
  probe)
    ;;
  verify-alerts)
    if [[ -z "$clean_alert_url" && "$dry_run" -eq 0 ]]; then
      echo "monitoring-check: verify-alerts requires --alert-url or --dry-run" >&2
      exit 2
    fi
    ;;
  *)
    echo "monitoring-check: unknown --mode: $mode" >&2
    exit 2
    ;;
esac

tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT
checks_log="$tmp_dir/checks.tsv"
: > "$checks_log"

utc_now() {
  date -u +"%Y-%m-%dT%H:%M:%SZ"
}

run_single_probe() {
  local probe_index="$1"
  local resp_file="$tmp_dir/resp_${probe_index}.json"
  local err_file="$tmp_dir/err_${probe_index}.txt"
  local curl_out=""
  local curl_rc=0

  curl_out=$(curl -sS -o "$resp_file" -w '%{http_code} %{time_total}' --max-time "$timeout_sec" "$probe_url" 2>"$err_file") || curl_rc=$?

  python3 - "$probe_index" "$curl_rc" "$curl_out" "$resp_file" "$err_file" <<'PY'
import json
import re
import sys

probe_index, curl_rc_s, curl_out, resp_path, err_path = sys.argv[1:6]
curl_rc = int(curl_rc_s)

http_code = 0
latency_ms = 0
parts = curl_out.strip().split()
if len(parts) >= 1 and parts[0].isdigit():
    http_code = int(parts[0])
if len(parts) >= 2:
    try:
        latency_ms = int(round(float(parts[1]) * 1000.0))
    except ValueError:
        latency_ms = 0

def sanitize_text(val):
    if not val:
        return ""
    text = " ".join(str(val).splitlines()).strip()
    # Redact common email, credential query, and key=value patterns.
    text = re.sub(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}", "[redacted-email]", text)
    text = re.sub(
        r"(?i)\b(token|password|passwd|secret|api_key|apikey|authorization|bearer)\s*[=:]\s*\S+",
        r"\1=[redacted]",
        text,
    )
    text = re.sub(r"://[^/@\s]+@", "://[redacted]@", text)
    if len(text) > 240:
        text = text[:240] + "..."
    return text

ok = False
component = "network"
detail = ""

if curl_rc != 0:
    try:
        with open(err_path, "r", encoding="utf-8", errors="replace") as fh:
            err_msg = fh.read()
    except OSError:
        err_msg = ""
    component = "network"
    detail = sanitize_text(err_msg) or f"curl failed with exit code {curl_rc}"
else:
    try:
        with open(resp_path, "r", encoding="utf-8", errors="replace") as fh:
            data = json.load(fh)
    except Exception:
        data = None

    if not isinstance(data, dict):
        component = "http_status"
        detail = f"invalid JSON response (HTTP {http_code})"
    else:
        status = data.get("status")
        db_ok = data.get("database")
        pg_ok = data.get("postgis")
        raw_detail = sanitize_text(data.get("detail", ""))
        if db_ok is not True:
            component = "database"
            detail = raw_detail or f"database unavailable (HTTP {http_code})"
        elif pg_ok is not True:
            component = "postgis"
            detail = raw_detail or f"postgis unavailable (HTTP {http_code})"
        elif http_code != 200:
            component = "http_status"
            detail = raw_detail or f"unexpected HTTP status {http_code}"
        elif status != "ok":
            component = "http_status"
            detail = raw_detail or f"unexpected health status {sanitize_text(status)}"
        else:
            ok = True
            component = "ok"
            detail = "ok"

ok_str = "true" if ok else "false"
sys.stdout.write(f"{probe_index}\t{ok_str}\t{component}\t{http_code}\t{latency_ms}\t{detail}\n")
PY
}

emit_webhook_event() {
  local event_name="$1"
  local status_name="$2"
  local probe_idx="$3"
  local failures="$4"
  local component="$5"
  local http_code="$6"
  local latency_ms="$7"
  local detail="$8"
  local ts
  ts=$(utc_now)

  local payload
  payload=$(python3 - "$event_name" "$status_name" "$target_host" "$ts" "$probe_idx" "$failures" "$threshold" "$component" "$http_code" "$latency_ms" "$detail" <<'PY'
import json
import sys

(
    event_name,
    status_name,
    target_host,
    ts,
    probe_idx,
    failures,
    threshold,
    component,
    http_code,
    latency_ms,
    detail,
) = sys.argv[1:12]

doc = {
    "event": event_name,
    "status": status_name,
    "target_host": target_host,
    "timestamp_utc": ts,
    "probe_index": int(probe_idx),
    "consecutive_failures": int(failures),
    "threshold": int(threshold),
    "failure_component": component,
    "http_status": int(http_code),
    "latency_ms": int(latency_ms),
    "detail": detail,
}
sys.stdout.write(json.dumps(doc, separators=(",", ":")))
PY
)

  if [[ "$dry_run" -eq 1 ]]; then
    printf '[dry-run] %s\n' "$payload"
    return 0
  fi

  local hook_code=""
  local hook_err="$tmp_dir/hook_err.txt"
  local hook_rc=0
  hook_code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time "$timeout_sec" \
    -X POST -H 'Content-Type: application/json' -d "$payload" "$clean_alert_url" 2>"$hook_err") || hook_rc=$?
  if [[ "$hook_rc" -ne 0 ]]; then
    echo "monitoring-check: failed to deliver $event_name webhook to $alert_host (curl exit $hook_rc)" >&2
    return 1
  fi
  case "$hook_code" in
    2??) return 0 ;;
    *)
      echo "monitoring-check: webhook $alert_host returned HTTP $hook_code for $event_name" >&2
      return 1
      ;;
  esac
}

write_report() {
  local outcome="$1"
  local probes_run="$2"
  local alerts_emitted="$3"
  local recoveries_emitted="$4"
  local alert_status="$5"
  local last_http="$6"
  local last_component="$7"
  local last_latency="$8"

  if [[ -z "$report_file" ]]; then
    return 0
  fi

  local report_dir
  report_dir=$(dirname "$report_file")
  if [[ -n "$report_dir" && "$report_dir" != "." ]]; then
    mkdir -p "$report_dir"
  fi

  local ts
  ts=$(utc_now)

  python3 - "$report_file" "$ts" "$mode" "$target_host" "$outcome" "$probes_run" "$threshold" "$max_probes" "$alerts_emitted" "$recoveries_emitted" "$alert_status" "$last_http" "$last_component" "$last_latency" "$checks_log" <<'PY'
import json
import re
import sys

(
    report_path,
    ts,
    mode,
    target_host,
    outcome,
    probes_run,
    threshold,
    max_probes,
    alerts_emitted,
    recoveries_emitted,
    alert_status,
    last_http,
    last_component,
    last_latency,
    checks_path,
) = sys.argv[1:16]

checks = []
with open(checks_path, "r", encoding="utf-8") as fh:
    for line in fh:
        line = line.rstrip("\n")
        if not line:
            continue
        idx_s, ok_s, comp, http_s, lat_s, detail = line.split("\t", 5)
        checks.append({
            "probe_index": int(idx_s),
            "ok": ok_s == "true",
            "component": comp,
            "http_status": int(http_s),
            "latency_ms": int(lat_s),
            "detail": detail,
        })

if report_path.endswith(".json"):
    content = json.dumps(
        {
            "timestamp_utc": ts,
            "mode": mode,
            "target_host": target_host,
            "outcome": outcome,
            "probes_run": int(probes_run),
            "threshold": int(threshold),
            "max_probes": int(max_probes),
            "alerts_emitted": int(alerts_emitted),
            "recoveries_emitted": int(recoveries_emitted),
            "alert_status": alert_status,
            "last_http_status": int(last_http),
            "last_component": last_component,
            "latency_ms": int(last_latency),
            "checks": checks,
        },
        indent=2,
    ) + "\n"
else:
    lines = [
        "# PierKeeper Monitoring Check Report",
        "",
        f"- Timestamp (UTC): `{ts}`",
        f"- Mode: `{mode}`",
        f"- Target host: `{target_host}`",
        f"- Outcome: `{outcome}`",
        f"- Probes run: `{probes_run}`",
        f"- Latency (ms): `{last_latency}`",
        f"- Last HTTP status: `{last_http}`",
        f"- Last component: `{last_component}`",
        f"- Alerts emitted: `{alerts_emitted}`",
        f"- Recoveries emitted: `{recoveries_emitted}`",
        f"- Alert status: `{alert_status}`",
        "",
        "| Probe | Result | Component | HTTP Status | Latency (ms) | Detail |",
        "|---|---|---|---|---|---|",
    ]
    for c in checks:
        res = "pass" if c["ok"] else "fail"
        detail_safe = c["detail"].replace("|", "/")
        lines.append(
            f"| {c['probe_index']} | {res} | `{c['component']}` | {c['http_status']} | {c['latency_ms']} | {detail_safe} |"
        )
    content = "\n".join(lines) + "\n"

# Defense-in-depth leak check before writing the report file.
leak_patterns = [
    re.compile("sk_" + "live_"),
    re.compile("rk_" + "live_"),
    re.compile("sk_" + "test_"),
    re.compile("rk_" + "test_"),
    re.compile("BEGIN " + "PRIVATE KEY"),
    re.compile("postgres" + "://[^@\\s]+@"),
]
for pat in leak_patterns:
    if pat.search(content):
        sys.stderr.write("monitoring-check: report output failed secret leak guard\n")
        sys.exit(1)

with open(report_path, "w", encoding="utf-8") as out:
    out.write(content)
PY
}

if [[ "$mode" == "probe" ]]; then
  result_line=$(run_single_probe 1)
  printf '%s\n' "$result_line" >> "$checks_log"

  IFS=$'\t' read -r _p_idx p_ok p_comp p_http p_lat p_detail <<EOF
$result_line
EOF

  if [[ "$p_ok" == "true" ]]; then
    write_report "pass" 1 0 0 "none" "$p_http" "$p_comp" "$p_lat"
    echo "PROBE OK target=$target_host http_status=$p_http database=true postgis=true latency_ms=$p_lat"
    exit 0
  else
    write_report "fail" 1 0 0 "none" "$p_http" "$p_comp" "$p_lat"
    echo "PROBE FAIL target=$target_host component=$p_comp http_status=$p_http latency_ms=$p_lat detail=$p_detail" >&2
    exit 1
  fi
fi

# verify-alerts mode
consecutive_failures=0
alert_active=0
alerts_emitted=0
recoveries_emitted=0
probes_run=0
last_http=0
last_comp="network"
last_lat=0
last_detail=""
last_fail_count=0

probe_idx=1
while [[ "$probe_idx" -le "$max_probes" ]]; do
  result_line=$(run_single_probe "$probe_idx")
  printf '%s\n' "$result_line" >> "$checks_log"

  IFS=$'\t' read -r _p_idx p_ok p_comp p_http p_lat p_detail <<EOF
$result_line
EOF

  probes_run="$probe_idx"
  last_http="$p_http"
  last_comp="$p_comp"
  last_lat="$p_lat"
  last_detail="$p_detail"

  if [[ "$p_ok" == "true" ]]; then
    if [[ "$alert_active" -eq 1 ]]; then
      emit_webhook_event "recovery" "ok" "$probe_idx" "$last_fail_count" "none" "$p_http" "$p_lat" "health check recovered after $last_fail_count consecutive failures"
      recoveries_emitted=$((recoveries_emitted + 1))
      alert_active=0
      consecutive_failures=0
      break
    fi
    consecutive_failures=0
  else
    consecutive_failures=$((consecutive_failures + 1))
    last_fail_count="$consecutive_failures"
    if [[ "$consecutive_failures" -eq "$threshold" && "$alert_active" -eq 0 ]]; then
      alert_active=1
      emit_webhook_event "alert" "failing" "$probe_idx" "$consecutive_failures" "$p_comp" "$p_http" "$p_lat" "$p_detail"
      alerts_emitted=$((alerts_emitted + 1))
    fi
  fi

  if [[ "$probe_idx" -lt "$max_probes" ]]; then
    if [[ "$interval_sec" != "0" && "$interval_sec" != "0.0" ]]; then
      sleep "$interval_sec"
    fi
  fi
  probe_idx=$((probe_idx + 1))
done

alert_status="none"
if [[ "$alert_active" -eq 1 ]]; then
  alert_status="firing"
elif [[ "$recoveries_emitted" -gt 0 ]]; then
  alert_status="recovered"
fi

if [[ "$alerts_emitted" -ge 1 && "$recoveries_emitted" -ge 1 && "$alert_active" -eq 0 ]]; then
  write_report "pass" "$probes_run" "$alerts_emitted" "$recoveries_emitted" "$alert_status" "$last_http" "$last_comp" "$last_lat"
  echo "VERIFY-ALERTS OK target=$target_host probes=$probes_run alerts=$alerts_emitted recoveries=$recoveries_emitted latency_ms=$last_lat"
  exit 0
fi

write_report "fail" "$probes_run" "$alerts_emitted" "$recoveries_emitted" "$alert_status" "$last_http" "$last_comp" "$last_lat"
echo "VERIFY-ALERTS FAIL target=$target_host probes=$probes_run alerts=$alerts_emitted recoveries=$recoveries_emitted alert_status=$alert_status last_component=$last_comp detail=$last_detail" >&2
exit 1
