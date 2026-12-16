#!/usr/bin/env bash
# Rehearse production rollback scenarios in an isolated temporary Git remote.
# Sources scripts/promote-alpha.sh (which sources scripts/rollback.sh) and mocks
# external deployment and HTTP health endpoints locally on 127.0.0.1.
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd "$script_dir/.." && pwd)
caller_pwd=$(pwd)

usage() {
  cat <<'EOF'
Usage: scripts/rollback-rehearsal.sh [options]

Run isolated production rollback rehearsals against a local bare remote and loopback mock HTTP server.
Never touches origin, GitHub, Railway, or live hosts.

Options:
  --scenario <name>     Scenario to run: all, healthy, unhealthy, incompatible, hold-release (default: all)
  --report-file <path>  Write sanitized Markdown rehearsal report to <path>
  --help                Show this help text and exit 0
EOF
}

scenario="all"
report_file=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --help)
      usage
      exit 0
      ;;
    --scenario)
      if [ "$#" -lt 2 ]; then
        echo "rollback-rehearsal: --scenario requires a value" >&2
        exit 1
      fi
      scenario=$2
      shift 2
      ;;
    --report-file)
      if [ "$#" -lt 2 ]; then
        echo "rollback-rehearsal: --report-file requires a value" >&2
        exit 1
      fi
      report_file=$2
      shift 2
      ;;
    *)
      echo "rollback-rehearsal: unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

case "$scenario" in
  all|healthy|unhealthy|incompatible|hold-release) ;;
  *)
    echo "rollback-rehearsal: invalid scenario '$scenario' (expected all, healthy, unhealthy, incompatible, or hold-release)" >&2
    exit 1
    ;;
esac

if [ -n "$report_file" ]; then
  case "$report_file" in
    /*) ;;
    *) report_file="$caller_pwd/$report_file" ;;
  esac
fi

work_root=$(mktemp -d)
mock_pid=""

cleanup() {
  if [ -n "$mock_pid" ]; then
    kill "$mock_pid" >/dev/null 2>&1 || true
    wait "$mock_pid" >/dev/null 2>&1 || true
  fi
  rm -rf "$work_root"
}
trap cleanup EXIT

export RUNNER_TEMP="$work_root/runner"
export GITHUB_REPOSITORY="Town-of-Provincetown/pierkeeper-rehearsal.invalid"
mkdir -p "$RUNNER_TEMP"

# Source promote-alpha.sh (which sources rollback.sh).
# shellcheck source=scripts/promote-alpha.sh
source "$script_dir/promote-alpha.sh"

# Block any accidental external gh CLI calls.
gh() {
  echo "rehearsal guard: external gh call blocked: $*" >&2
  return 1
}

# Start a local loopback HTTP mock server on 127.0.0.1:0 for /api/v1/health.
mock_health_dir="$work_root/mock-health"
mock_port_file="$work_root/mock-port"
mock_server_log="$work_root/mock-server.log"
mkdir -p "$mock_health_dir"

python3 - "$mock_health_dir" "$mock_port_file" >"$mock_server_log" 2>&1 <<'PY' &
import http.server
import json
import os
import sys
import urllib.parse

health_dir = sys.argv[1]
port_file = sys.argv[2]

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        parsed = urllib.parse.urlparse(self.path)
        if parsed.path != "/api/v1/health":
            self.send_response(404)
            self.end_headers()
            return
        params = urllib.parse.parse_qs(parsed.query)
        sha = params.get("sha", [""])[0]
        state = "fail"
        if sha and all(c in "0123456789abcdef" for c in sha):
            state_path = os.path.join(health_dir, sha)
            if os.path.isfile(state_path):
                with open(state_path, "r", encoding="utf-8") as fh:
                    state = fh.read().strip()
        if state == "ok":
            body = json.dumps({"status": "ok", "database": True, "postgis": True}).encode("utf-8")
            self.send_response(200)
        else:
            body = json.dumps({
                "status": "degraded",
                "database": False,
                "postgis": True,
                "detail": "mock health failure for rehearsal",
            }).encode("utf-8")
            self.send_response(503)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format, *args):
        return

class Server(http.server.HTTPServer):
    allow_reuse_address = True

srv = Server(("127.0.0.1", 0), Handler)
with open(port_file, "w", encoding="utf-8") as fh:
    fh.write(str(srv.server_address[1]))
srv.serve_forever()
PY
mock_pid=$!

waited=0
while [ ! -s "$mock_port_file" ]; do
  if ! kill -0 "$mock_pid" >/dev/null 2>&1; then
    echo "rollback-rehearsal: mock HTTP server exited unexpectedly" >&2
    cat "$mock_server_log" >&2 || true
    exit 1
  fi
  waited=$((waited + 1))
  if [ "$waited" -ge 50 ]; then
    echo "rollback-rehearsal: timed out waiting for mock HTTP server port" >&2
    exit 1
  fi
  sleep 0.1
done
MOCK_PORT=$(cat "$mock_port_file")

# Global per-scenario state pointers updated before running each scenario.
SCENARIO_STATE_DIR=""
MOCK_RAILWAY_SHA_FILE=""
MOCK_REQUESTS_FILE=""
MOCK_HEALTH_LOG=""

set_mock_health() {
  local sha=$1 state=$2
  printf '%s\n' "$state" > "$mock_health_dir/$sha"
}

latest_production() {
  cat "$MOCK_RAILWAY_SHA_FILE"
}

request_advance() {
  local target=$1 target_sha=$2 new_sha=$3 expected_old=$4
  test "$(current production)" = "$expected_old"
  case "$target" in
    production)
      test "$target_sha" = "$new_sha"
      ;;
    recover)
      test "$target_sha" = "$expected_old"
      test "$(current "recovery-pending/$GITHUB_RUN_ID")" = "$new_sha"
      # A recovery commit restores the verified source tree with rollback mode.
      set_mock_health "$new_sha" "ok"
      ;;
    *)
      return 1
      ;;
  esac
  git push -q origin "$new_sha:refs/heads/production"
  printf '%s\n' "$new_sha" > "$MOCK_RAILWAY_SHA_FILE"
  printf '%s\n' "$target" >> "$MOCK_REQUESTS_FILE"
}

# Override wait_for_site: strictly ignore $3 (hardcoded pierkeeper.com in rollback.sh)
# and query only the local loopback HTTP mock server on 127.0.0.1.
wait_for_site() {
  local branch=$1 _env=$2 _ignored_host=$3 sha=$4
  require_tip "$branch" "$sha" || return 1
  test "$(latest_production)" = "$sha" || return 1
  if curl -fsS --max-time 5 "http://127.0.0.1:${MOCK_PORT}/api/v1/health?sha=${sha}" |
    jq -e '.status == "ok" and .database == true and .postgis == true' >/dev/null; then
    printf '%s ok\n' "$sha" >> "$MOCK_HEALTH_LOG"
    return 0
  fi
  printf '%s fail\n' "$sha" >> "$MOCK_HEALTH_LOG"
  return 1
}

init_scenario_repo() {
  local name=$1
  SCENARIO_STATE_DIR="$work_root/scenarios/$name"
  MOCK_RAILWAY_SHA_FILE="$SCENARIO_STATE_DIR/railway_sha"
  MOCK_REQUESTS_FILE="$SCENARIO_STATE_DIR/requests"
  MOCK_HEALTH_LOG="$SCENARIO_STATE_DIR/health_checks"
  export GITHUB_RUN_ID="rehearsal-$name"
  mkdir -p "$SCENARIO_STATE_DIR"
  : > "$MOCK_REQUESTS_FILE"
  : > "$MOCK_HEALTH_LOG"

  git init -q --bare "$SCENARIO_STATE_DIR/origin"
  git init -q -b development "$SCENARIO_STATE_DIR/work"
  cd "$SCENARIO_STATE_DIR/work"
  git config user.name "Rehearsal Runner"
  git config user.email "rehearsal@example.invalid"
  git remote add origin "$SCENARIO_STATE_DIR/origin"

  mkdir -p backend/cmd/migrate .github/workflows web
  printf 'release\n' > backend/cmd/migrate/release-mode
  printf 'package db\n' > backend/db.go
  printf 'name: ci\n' > .github/workflows/ci.yml
  printf 'home v1\n' > web/home.txt
  git add backend .github web
  git commit -qm "base release"
  local base
  base=$(git rev-parse HEAD)
  git push -q origin "$base:refs/heads/production" "$base:refs/heads/staging" "$base:refs/heads/development"
  printf '%s\n' "$base" > "$MOCK_RAILWAY_SHA_FILE"
  set_mock_health "$base" "ok"
}

REPORT_BODY=""
OVERALL_PASS=1

append_report_section() {
  local scen=$1 status=$2 candidate=$3 previous=$4 restored=$5 hold_state=$6 compat=$7 steps=$8
  REPORT_BODY="${REPORT_BODY}
### Scenario: \`${scen}\` — ${status}

| Field | Value |
|---|---|
| Scenario | \`${scen}\` |
| Result | \`${status}\` |
| Candidate SHA | \`${candidate}\` |
| Previous SHA | \`${previous}\` |
| Restored / Final Production SHA | \`${restored}\` |
| Hold Tag State (\`refs/tags/production-hold\`) | ${hold_state} |
| Compatibility Check | ${compat} |
| Recovery Steps | ${steps} |
"
}

run_healthy() {
  init_scenario_repo "healthy"
  local previous candidate rc restored hold_ref
  previous=$(current production)
  printf 'home v2\n' > web/home.txt
  git add web/home.txt
  git commit -qm "healthy web update"
  candidate=$(git rev-parse HEAD)
  git push -q origin HEAD:staging HEAD:development
  set_mock_health "$candidate" "ok"

  set +e
  (set -e; release_production "$candidate") >"$SCENARIO_STATE_DIR/output.log" 2>&1
  rc=$?
  set -e

  restored=$(current production)
  hold_ref=$(git ls-remote origin "$hold")

  if [ "$rc" -ne 0 ] || [ "$restored" != "$candidate" ] || [ -n "$hold_ref" ] || \
     [ "$(git show "$restored:backend/cmd/migrate/release-mode")" != "release" ] || \
     ! grep -Fxq "$candidate ok" "$MOCK_HEALTH_LOG"; then
    OVERALL_PASS=0
    append_report_section "healthy" "FAIL" "$candidate" "$previous" "$restored" \
      "unexpected (${hold_ref:-absent})" "not_needed" "Unexpected failure during healthy release."
    return 1
  fi

  append_report_section "healthy" "PASS" "$candidate" "$previous" "$restored" \
    "absent (deleted after health pass)" "not_needed (release promoted cleanly)" \
    "None required. Production advanced to candidate and hold tag cleared."
}

run_unhealthy() {
  init_scenario_repo "unhealthy"
  local previous candidate rc restored hold_ref pending_ref release_mode
  previous=$(current production)
  printf 'ui broken\n' > web/home.txt
  git add web/home.txt
  git commit -qm "unhealthy web update"
  candidate=$(git rev-parse HEAD)
  git push -q origin HEAD:staging HEAD:development
  set_mock_health "$candidate" "fail"

  set +e
  (set -e; release_production "$candidate") >"$SCENARIO_STATE_DIR/output.log" 2>&1
  rc=$?
  set -e

  restored=$(current production)
  hold_ref=$(git ls-remote origin "$hold" | cut -f1)
  pending_ref=$(git ls-remote origin "refs/heads/recovery-pending/$GITHUB_RUN_ID")
  release_mode=$(git show "$restored:backend/cmd/migrate/release-mode")

  if [ "$rc" -eq 0 ] || [ "$restored" = "$candidate" ] || \
     [ "$(git rev-parse "$restored^")" != "$candidate" ] || \
     [ "$(git diff --name-only "$previous" "$restored")" != "backend/cmd/migrate/release-mode" ] || \
     [ "$release_mode" != "rollback" ] || \
     [ "$hold_ref" != "$candidate" ] || [ -n "$pending_ref" ] || \
     ! grep -Fxq "$candidate fail" "$MOCK_HEALTH_LOG" || \
     ! grep -Fxq "$restored ok" "$MOCK_HEALTH_LOG"; then
    OVERALL_PASS=0
    append_report_section "unhealthy" "FAIL" "$candidate" "$previous" "$restored" \
      "unexpected (${hold_ref:-absent})" "compatible check failed or recovery incomplete" \
      "Verify recover_production assertions."
    return 1
  fi

  append_report_section "unhealthy" "PASS" "$candidate" "$previous" "$restored" \
    "locked at \`$candidate\`" \
    "compatible (backend and .github/workflows unchanged; release-mode was release)" \
    "Automatic recovery created fast-forward commit \`$restored\` with \`release-mode=rollback\`, cleaned \`recovery-pending/*\`, verified loopback health, and kept \`production-hold\`. Reconcile \`production\` into \`development\`, restore \`release-mode\` to \`release\`, and delete \`production-hold\`."
}

run_incompatible() {
  init_scenario_repo "incompatible"
  local previous candidate rc final_tip hold_ref pending_ref release_mode
  previous=$(current production)
  printf 'package db\n// incompatible writer change\n' > backend/db.go
  git add backend/db.go
  git commit -qm "unhealthy backend update"
  candidate=$(git rev-parse HEAD)
  git push -q origin HEAD:staging HEAD:development
  set_mock_health "$candidate" "fail"

  set +e
  (set -e; release_production "$candidate") >"$SCENARIO_STATE_DIR/output.log" 2>&1
  rc=$?
  set -e

  final_tip=$(current production)
  hold_ref=$(git ls-remote origin "$hold" | cut -f1)
  pending_ref=$(git ls-remote origin "refs/heads/recovery-pending/$GITHUB_RUN_ID")
  release_mode=$(git show "$final_tip:backend/cmd/migrate/release-mode")

  if [ "$rc" -eq 0 ] || [ "$final_tip" != "$candidate" ] || \
     [ "$hold_ref" != "$candidate" ] || [ -n "$pending_ref" ] || \
     [ "$release_mode" != "release" ] || \
     ! grep -Fq "Database compatibility unknown. Production held for review." "$SCENARIO_STATE_DIR/output.log"; then
    OVERALL_PASS=0
    append_report_section "incompatible" "FAIL" "$candidate" "$previous" "$final_tip" \
      "unexpected (${hold_ref:-absent})" "refusal check failed" \
      "Verify compatible_source refused automatic rollback."
    return 1
  fi

  append_report_section "incompatible" "PASS" "$candidate" "$previous" "$final_tip (held at failed candidate)" \
    "locked at \`$candidate\`" \
    "incompatible (backend changed between \`$previous\` and \`$candidate\`; automatic rollback refused)" \
    "Automatic rollback refused. Manual database compatibility review or backup restore required before updating \`production\` and removing \`production-hold\`."
}

run_hold_release() {
  init_scenario_repo "hold-release"
  local base failed rc1 restored blocked_candidate rc2 tip_during_hold reconciled rc3 final_tip hold_after
  base=$(current production)

  # Step 1: Trigger an unhealthy compatible release to establish a held/recovered state.
  printf 'ui regression\n' > web/home.txt
  git add web/home.txt
  git commit -qm "failed ui release"
  failed=$(git rev-parse HEAD)
  git push -q origin HEAD:staging HEAD:development
  set_mock_health "$failed" "fail"

  set +e
  (set -e; release_production "$failed") >"$SCENARIO_STATE_DIR/step1.log" 2>&1
  rc1=$?
  set -e
  restored=$(current production)
  if [ "$rc1" -eq 0 ] || [ "$restored" = "$failed" ] || [ "$(git ls-remote origin "$hold" | cut -f1)" != "$failed" ]; then
    OVERALL_PASS=0
    append_report_section "hold-release" "FAIL" "$failed" "$base" "$restored" \
      "setup failed" "setup failed" "Failed to establish held state."
    return 1
  fi

  # Step 2: Confirm a subsequent release fails while production-hold exists.
  printf 'ui feature 2\n' > web/feature2.txt
  git add web/feature2.txt
  git commit -qm "blocked candidate"
  blocked_candidate=$(git rev-parse HEAD)
  git push -q origin HEAD:staging HEAD:development
  set_mock_health "$blocked_candidate" "ok"

  set +e
  (set -e; release_production "$blocked_candidate") >"$SCENARIO_STATE_DIR/step2.log" 2>&1
  rc2=$?
  set -e
  tip_during_hold=$(current production)
  if [ "$rc2" -eq 0 ] || [ "$tip_during_hold" != "$restored" ]; then
    OVERALL_PASS=0
    append_report_section "hold-release" "FAIL" "$blocked_candidate" "$restored" "$tip_during_hold" \
      "hold did not block promotion" "unexpected" "Hold guard failed to block promotion."
    return 1
  fi

  # Step 3: Reconcile production into development, restore release-mode=release, delete hold tag, and promote.
  git fetch -q origin production
  git checkout -q development
  git merge -q --no-ff origin/production -m "Reconcile production recovery into development"
  printf 'release\n' > backend/cmd/migrate/release-mode
  printf 'ui fixed after reconciliation\n' > web/home.txt
  git add backend/cmd/migrate/release-mode web/home.txt
  git commit -qm "reconciled fix"
  reconciled=$(git rev-parse HEAD)
  git push -q origin HEAD:development HEAD:staging
  set_mock_health "$reconciled" "ok"

  git push -q --force-with-lease="$hold:$failed" origin ":$hold"

  set +e
  (set -e; release_production "$reconciled") >"$SCENARIO_STATE_DIR/step3.log" 2>&1
  rc3=$?
  set -e
  final_tip=$(current production)
  hold_after=$(git ls-remote origin "$hold")

  if [ "$rc3" -ne 0 ] || [ "$final_tip" != "$reconciled" ] || [ -n "$hold_after" ] || \
     [ "$(git show "$final_tip:backend/cmd/migrate/release-mode")" != "release" ]; then
    OVERALL_PASS=0
    append_report_section "hold-release" "FAIL" "$reconciled" "$restored" "$final_tip" \
      "unexpected (${hold_after:-absent})" "reconciliation promotion failed" \
      "Verify hold deletion and release-mode restoration."
    return 1
  fi

  append_report_section "hold-release" "PASS" "$reconciled" "$restored" "$final_tip" \
    "released (was \`$failed\`, now absent)" \
    "reconciled (merged \`production\` into \`development\`, restored \`release-mode\` to \`release\`)" \
    "Confirmed \`production-hold\` blocked \`$blocked_candidate\`. Reconciled \`$restored\` into \`development\`, restored \`release-mode=release\`, deleted \`production-hold\`, and promoted \`$reconciled\`."
}

case "$scenario" in
  all)
    run_healthy
    run_unhealthy
    run_incompatible
    run_hold_release
    ;;
  healthy)
    run_healthy
    ;;
  unhealthy)
    run_unhealthy
    ;;
  incompatible)
    run_incompatible
    ;;
  hold-release)
    run_hold_release
    ;;
esac

utc_now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
overall_label="PASS"
if [ "$OVERALL_PASS" -ne 1 ]; then
  overall_label="FAIL"
fi

full_report="# Rollback Rehearsal Report

- **Timestamp (UTC):** \`${utc_now}\`
- **Requested Scenario:** \`${scenario}\`
- **Overall Result:** \`${overall_label}\`
- **Isolation Mode:** Local bare Git remote + loopback mock HTTP server (\`127.0.0.1:${MOCK_PORT}\`; external hosts and \`gh\` blocked)
- **Live Infrastructure Touched:** None
${REPORT_BODY}"

if [ -n "$report_file" ]; then
  mkdir -p "$(dirname "$report_file")"
  printf '%s\n' "$full_report" > "$report_file"
  echo "rollback-rehearsal: $overall_label (report written to $report_file)"
else
  printf '%s\n' "$full_report"
fi

if [ "$OVERALL_PASS" -ne 1 ]; then
  exit 1
fi
