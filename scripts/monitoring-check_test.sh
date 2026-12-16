#!/usr/bin/env bash
# Test scripts/monitoring-check.sh against an ephemeral local loopback mock server.
set -euo pipefail

script_dir=$(cd "$(dirname "$0")" && pwd)
target_script="$script_dir/monitoring-check.sh"

if [[ ! -x "$target_script" ]]; then
  echo "monitoring-check_test: $target_script must be executable" >&2
  exit 1
fi

tmp_dir=$(mktemp -d)
server_pid=""

cleanup() {
  if [[ -n "$server_pid" ]]; then
    kill "$server_pid" >/dev/null 2>&1 || true
    wait "$server_pid" >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp_dir"
}
trap cleanup EXIT

# Verify --help exits 0 under /bin/bash.
/bin/bash "$target_script" --help >/dev/null

# Start an ephemeral Python HTTP mock server on 127.0.0.1:0.
port_file="$tmp_dir/port.txt"
state_file="$tmp_dir/state.json"
events_file="$tmp_dir/events.jsonl"
: > "$events_file"

cat > "$state_file" <<'JSON'
{
  "sequence": [
    {"code": 200, "body": {"status": "ok", "database": true, "postgis": true}}
  ],
  "index": 0,
  "health_calls": 0
}
JSON

python3 - "$port_file" "$state_file" "$events_file" <<'PY' &
import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

port_path, state_path, events_path = sys.argv[1:4]
lock = threading.Lock()

class MockHandler(BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        return

    def do_GET(self):
        if self.path != "/api/v1/health":
            self.send_response(404)
            self.end_headers()
            return
        with lock:
            with open(state_path, "r", encoding="utf-8") as fh:
                st = json.load(fh)
            seq = st["sequence"]
            idx = st["index"]
            entry = seq[idx] if idx < len(seq) else seq[-1]
            st["index"] = idx + 1
            st["health_calls"] = st.get("health_calls", 0) + 1
            with open(state_path, "w", encoding="utf-8") as fh:
                json.dump(st, fh)
        body = json.dumps(entry["body"]).encode("utf-8")
        self.send_response(int(entry["code"]))
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        if self.path != "/alert":
            self.send_response(404)
            self.end_headers()
            return
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length)
        with lock:
            with open(state_path, "r", encoding="utf-8") as fh:
                st = json.load(fh)
            health_calls = st.get("health_calls", 0)
            payload = json.loads(raw.decode("utf-8"))
            with open(events_path, "a", encoding="utf-8") as fh:
                fh.write(json.dumps({"health_calls": health_calls, "payload": payload}) + "\n")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"accepted":true}')

server = ThreadingHTTPServer(("127.0.0.1", 0), MockHandler)
with open(port_path, "w", encoding="utf-8") as fh:
    fh.write(str(server.server_address[1]))
server.serve_forever()
PY
server_pid=$!

# Wait for ephemeral port file.
for _i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
  if [[ -s "$port_file" ]]; then
    break
  fi
  sleep 0.1
done
if [[ ! -s "$port_file" ]]; then
  echo "monitoring-check_test: mock server did not start" >&2
  exit 1
fi
port=$(cat "$port_file")
base_url="http://127.0.0.1:$port"
alert_url="http://127.0.0.1:$port/alert"

set_mock_sequence() {
  local json_seq="$1"
  python3 - "$state_file" "$events_file" "$json_seq" <<'PY'
import json
import sys

state_path, events_path, json_seq = sys.argv[1:4]
seq = json.loads(json_seq)
with open(state_path, "w", encoding="utf-8") as fh:
    json.dump({"sequence": seq, "index": 0, "health_calls": 0}, fh)
with open(events_path, "w", encoding="utf-8") as fh:
    fh.write("")
PY
}

# Case 1: Healthy 200 DB + PostGIS -> pass.
set_mock_sequence '[{"code":200,"body":{"status":"ok","database":true,"postgis":true}}]'
report_1="$tmp_dir/case1.json"
out_1=$(/bin/bash "$target_script" --mode probe --url "$base_url" --report-file "$report_1")
case "$out_1" in
  *"PROBE OK"*"http_status=200"*"database=true"*"postgis=true"*) ;;
  *) echo "Case 1 failed: unexpected output: $out_1" >&2; exit 1 ;;
esac

# Case 2: 503 DB down (database:false) -> fail with DB detail.
set_mock_sequence '[{"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"database unreachable: connection refused"}}]'
set +e
out_2=$(/bin/bash "$target_script" --mode probe --url "$base_url" 2>&1)
rc_2=$?
set -e
if [[ "$rc_2" -eq 0 ]]; then
  echo "Case 2 failed: expected non-zero exit for DB down" >&2
  exit 1
fi
case "$out_2" in
  *"component=database"*"database unreachable"*) ;;
  *) echo "Case 2 failed: missing DB detail in output: $out_2" >&2; exit 1 ;;
esac

# Case 3: 503 PostGIS down (database:true, postgis:false) -> fail with PostGIS detail.
set_mock_sequence '[{"code":503,"body":{"status":"degraded","database":true,"postgis":false,"detail":"postgis unavailable: extension missing"}}]'
set +e
out_3=$(/bin/bash "$target_script" --mode probe --url "$base_url" 2>&1)
rc_3=$?
set -e
if [[ "$rc_3" -eq 0 ]]; then
  echo "Case 3 failed: expected non-zero exit for PostGIS down" >&2
  exit 1
fi
case "$out_3" in
  *"component=postgis"*"postgis unavailable"*) ;;
  *) echo "Case 3 failed: missing PostGIS detail in output: $out_3" >&2; exit 1 ;;
esac

# Case 4: Unreachable local port -> fail with network component.
dead_port=$(python3 - <<'PY'
import socket
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.bind(("127.0.0.1", 0))
port = s.getsockname()[1]
s.close()
print(port)
PY
)
set +e
out_4=$(/bin/bash "$target_script" --mode probe --url "http://127.0.0.1:$dead_port" --timeout 2 2>&1)
rc_4=$?
set -e
if [[ "$rc_4" -eq 0 ]]; then
  echo "Case 4 failed: expected non-zero exit for unreachable port" >&2
  exit 1
fi
case "$out_4" in
  *"component=network"*) ;;
  *) echo "Case 4 failed: missing network component in output: $out_4" >&2; exit 1 ;;
esac

# Case 5: Single-invocation deterministic hysteresis & recovery:
# 2 fails -> 1 ok -> 3 fails -> 1 ok (threshold 3, max-probes 7, interval 0).
set_mock_sequence '[
  {"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"transient db blip 1"}},
  {"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"transient db blip 2"}},
  {"code":200,"body":{"status":"ok","database":true,"postgis":true}},
  {"code":503,"body":{"status":"degraded","database":true,"postgis":false,"detail":"postgis failure 1"}},
  {"code":503,"body":{"status":"degraded","database":true,"postgis":false,"detail":"postgis failure 2"}},
  {"code":503,"body":{"status":"degraded","database":true,"postgis":false,"detail":"postgis failure 3"}},
  {"code":200,"body":{"status":"ok","database":true,"postgis":true}}
]'
report_5="$tmp_dir/case5.json"
out_5=$(/bin/bash "$target_script" --mode verify-alerts --url "$base_url" --alert-url "$alert_url" --threshold 3 --interval 0 --max-probes 7 --report-file "$report_5")
case "$out_5" in
  *"VERIFY-ALERTS OK"*"probes=7"*"alerts=1"*"recoveries=1"*) ;;
  *) echo "Case 5 failed: unexpected output: $out_5" >&2; exit 1 ;;
esac

python3 - "$events_file" "$state_file" "$report_5" <<'PY'
import json
import sys

events_path, state_path, report_path = sys.argv[1:4]
with open(state_path, "r", encoding="utf-8") as fh:
    st = json.load(fh)
assert st["health_calls"] == 7, f"expected 7 health calls, got {st['health_calls']}"

with open(events_path, "r", encoding="utf-8") as fh:
    events = [json.loads(line) for line in fh if line.strip()]
assert len(events) == 2, f"expected 2 webhook events, got {len(events)}: {events}"

# Event 0 must fire on probe 6 (0 alerts during transient probes 1..5).
assert events[0]["health_calls"] == 6, f"alert fired at probe {events[0]['health_calls']}, expected 6"
assert events[0]["payload"]["event"] == "alert"
assert events[0]["payload"]["consecutive_failures"] == 3
assert events[0]["payload"]["failure_component"] == "postgis"

# Event 1 must fire on probe 7 (recovery).
assert events[1]["health_calls"] == 7, f"recovery fired at probe {events[1]['health_calls']}, expected 7"
assert events[1]["payload"]["event"] == "recovery"
assert events[1]["payload"]["status"] == "ok"

with open(report_path, "r", encoding="utf-8") as fh:
    rep = json.load(fh)
assert rep["outcome"] == "pass"
assert rep["alerts_emitted"] == 1
assert rep["recoveries_emitted"] == 1
assert rep["alert_status"] == "recovered"
assert len(rep["checks"]) == 7
PY

# Case 6: Non-recovery timeout (--max-probes exhausted while failing -> exits non-zero).
set_mock_sequence '[
  {"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"db down"}},
  {"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"db down"}},
  {"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"db down"}},
  {"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"db down"}},
  {"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"db down"}}
]'
report_6="$tmp_dir/case6.json"
set +e
out_6=$(/bin/bash "$target_script" --mode verify-alerts --url "$base_url" --alert-url "$alert_url" --threshold 3 --interval 0 --max-probes 5 --report-file "$report_6" 2>&1)
rc_6=$?
set -e
if [[ "$rc_6" -eq 0 ]]; then
  echo "Case 6 failed: expected non-zero exit when recovery is not reached" >&2
  exit 1
fi
python3 - "$events_file" "$report_6" <<'PY'
import json
import sys

events_path, report_path = sys.argv[1:3]
with open(events_path, "r", encoding="utf-8") as fh:
    events = [json.loads(line) for line in fh if line.strip()]
assert len(events) == 1, f"expected 1 alert and 0 recoveries, got {events}"
assert events[0]["payload"]["event"] == "alert"
with open(report_path, "r", encoding="utf-8") as fh:
    rep = json.load(fh)
assert rep["outcome"] == "fail"
assert rep["alert_status"] == "firing"
assert rep["recoveries_emitted"] == 0
PY

# Case 7: Dual Loopback Safety Invariant rejects live domains in --url AND in --alert-url
# BEFORE any network request is made.
set_mock_sequence '[{"code":200,"body":{"status":"ok","database":true,"postgis":true}}]'
for live_host in \
  "https://pierkeeper.com" \
  "https://staging.pierkeeper.com" \
  "https://harbormaster.boats" \
  "https://web-prod.up.railway.app" \
  "https://127.0.0.1.pierkeeper.com"; do
  set +e
  /bin/bash "$target_script" --mode verify-alerts --url "$live_host" --alert-url "$alert_url" >/dev/null 2>&1
  rc_u=$?
  /bin/bash "$target_script" --mode verify-alerts --url "$live_host" --dry-run >/dev/null 2>&1
  rc_d=$?
  /bin/bash "$target_script" --mode verify-alerts --url "$base_url" --alert-url "$live_host/hook" >/dev/null 2>&1
  rc_a=$?
  /bin/bash "$target_script" --mode verify-alerts --url "$base_url" --alert-url "$live_host/hook" --dry-run >/dev/null 2>&1
  rc_ad=$?
  set -e
  if [[ "$rc_u" -eq 0 || "$rc_d" -eq 0 || "$rc_a" -eq 0 || "$rc_ad" -eq 0 ]]; then
    echo "Case 7 failed: non-loopback host allowed: $live_host" >&2
    exit 1
  fi
done
# Verify zero requests reached the local mock server during any rejected dual-loopback call.
python3 - "$state_file" <<'PY'
import json
import sys
with open(sys.argv[1], "r", encoding="utf-8") as fh:
    st = json.load(fh)
assert st["health_calls"] == 0, f"expected 0 health calls before loopback failure, got {st['health_calls']}"
PY

# Also verify localhost and [::1] pass the loopback guard.
set_mock_sequence '[
  {"code":503,"body":{"status":"degraded","database":false,"postgis":false,"detail":"blip"}},
  {"code":200,"body":{"status":"ok","database":true,"postgis":true}}
]'
/bin/bash "$target_script" --mode verify-alerts --url "http://localhost:$port" --dry-run --threshold 1 --max-probes 2 >/dev/null
set +e
ipv6_out=$(/bin/bash "$target_script" --mode verify-alerts --url "http://[::1]:$dead_port" --dry-run --timeout 1 --threshold 1 --max-probes 1 2>&1)
ipv6_rc=$?
set -e
if [[ "$ipv6_rc" -ne 1 ]]; then
  echo "Case 7 failed: expected [::1] to pass loopback guard and fail on network (exit 1), got $ipv6_rc: $ipv6_out" >&2
  exit 1
fi

# Case 8: Report output contains no secrets or credentials.
dyn_user="op_user"
dyn_pass="pass_val_98765"
dyn_tok="tok_val_54321"
dyn_email="responder@example.invalid"
set_mock_sequence "[{\"code\":503,\"body\":{\"status\":\"degraded\",\"database\":false,\"postgis\":false,\"detail\":\"db err for ${dyn_email} token=${dyn_tok}\"}}]"
report_8_md="$tmp_dir/case8.md"
set +e
/bin/bash "$target_script" --mode probe --url "http://${dyn_user}:${dyn_pass}@127.0.0.1:$port/?token=${dyn_tok}" --report-file "$report_8_md" >/dev/null 2>&1
rc_8=$?
set -e
if [[ "$rc_8" -eq 0 ]]; then
  echo "Case 8 failed: expected non-zero exit for 503 probe" >&2
  exit 1
fi
python3 - "$report_8_md" "$dyn_pass" "$dyn_tok" "$dyn_email" "$port" <<'PY'
import sys

report_path, dyn_pass, dyn_tok, dyn_email, port = sys.argv[1:6]
with open(report_path, "r", encoding="utf-8") as fh:
    text = fh.read()
for forbidden in (dyn_pass, dyn_tok, dyn_email):
    assert forbidden not in text, f"secret leaked into report: {forbidden}"
assert f"127.0.0.1:{port}" in text, "sanitized target host missing from report"
assert "Timestamp (UTC)" in text
assert "Latency (ms)" in text
assert "Alert status" in text
PY

echo "monitoring-check_test: all 8 cases passed."
