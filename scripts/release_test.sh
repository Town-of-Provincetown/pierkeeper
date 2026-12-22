#!/usr/bin/env bash
# Check deployment matching and the promotion route in a disposable repository.
set -euo pipefail
source "$(dirname "$0")/release.sh"
root=$(git rev-parse --show-toplevel)
grep -Fxq '@AGENTS.md' "$root/CLAUDE.md"
grep -Fq 'https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md' "$root/AGENTS.md"

reject() {
  local reason=$1
  shift
  if (set -e; "$@") >"$tmp/out" 2>&1 || ! grep -Fq "$reason" "$tmp/out"; then
    cat "$tmp/out" >&2
    echo "Expected refusal: $reason" >&2
    exit 1
  fi
}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Keep TLS and HTTP bound to each canonical hostname on Railway.
(
  curl() {
    [[ "$*" == *"--connect-to $host:443:$target:443"* && "${!#}" == "https://$host/api/v1/health" ]] || return 1
    echo "$body"
  }
  body='{"status":"ok","database":true,"postgis":true}'
  host=dev.pierkeeper.com target=v1l5ay0d.up.railway.app
  check_health dev
  host=staging.pierkeeper.com target=giklpa2s.up.railway.app
  check_health staging
  host=pierkeeper.com target=mwium3gc.up.railway.app
  check_health production
  body='{"status":"ok","database":true,"postgis":false}'
  if check_health production; then exit 1; fi
  curl() { return 22; }
  if check_health production; then exit 1; fi
)

# Only deployments that Railway recorded count. A skipped commit leaves the one before it live.
GITHUB_REPOSITORY=town/pierkeeper
(
  gh() {
    echo '[{"id":1,"sha":"a","creator":{"login":"railway-app[bot]"}},{"id":3,"sha":"c","creator":{"login":"someone"}},{"id":2,"sha":"b","creator":{"login":"railway-app[bot]"}}]'
  }
  deployment_state() { echo success; }
  test "$(latest_deployment dev)" = "2 b success"
  deployment_state() { if [[ $1 == 2 ]]; then echo inactive; else echo success; fi; }
  test "$(latest_deployment dev)" = "1 a success"
  deployment_state() { if [[ $1 == 2 ]]; then echo failure; else echo success; fi; }
  test "$(latest_deployment dev)" = "2 b failure"
  deployment_state() { echo inactive; }
  test -z "$(latest_deployment dev)"
  deployment_state() { return 1; }
  if latest_deployment dev >/dev/null; then echo "Accepted an unread state" >&2; exit 1; fi
  gh() { echo '[]'; }
  test -z "$(latest_deployment dev)"
)

git init -q -b development "$tmp/work"
cd "$tmp/work"
git config user.name Test
git config user.email test@example.invalid
commit() { mkdir -p "$(dirname "$1")"; echo "$RANDOM$RANDOM" >>"$1"; git add -A; git commit -qm "$1"; git rev-parse HEAD; }
app=$(commit web/app.ts)
commit docs/guide.md >/dev/null
commit web/README.md >/dev/null
words=$(commit .github/workflows/x.yml)
newer=$(commit backend/main.go)
same_application "$app" "$app"
same_application "$app" "$words"
if same_application "$app" "$newer"; then echo "Accepted undeployed code" >&2; exit 1; fi
if same_application "$newer" "$app"; then echo "Accepted a newer deployment" >&2; exit 1; fi
if same_application 0000000000000000000000000000000000000000 "$app"; then exit 1; fi

RELEASE_ATTEMPTS=2 RELEASE_INTERVAL=0
railway=success healthy=0
latest_deployment() { echo "$1" >>"$tmp/environments"; echo "7 $app $railway"; }
check_health() { return "$healthy"; }
wait_for_release dev "$words" >/dev/null
reject "No finished Railway deployment" wait_for_release dev "$newer"
railway=failure
reject "Railway deployment 7 on dev: failure" wait_for_release dev "$app"
railway=in_progress
reject "No finished Railway deployment" wait_for_release dev "$app"
railway=success healthy=1
reject "not healthy" wait_for_release dev "$app"
healthy=0

HEAD_REPO=$GITHUB_REPOSITORY AUTHOR_TYPE=User HEAD_SHA=$app
: >"$tmp/environments"
HEAD_REF=development BASE_REF=staging check_promotion >/dev/null
HEAD_REF=staging BASE_REF=production check_promotion >/dev/null
test "$(cat "$tmp/environments")" = $'dev\nstaging'
HEAD_REF=development BASE_REF=production reject "from staging" check_promotion
HEAD_REF=claude/topic BASE_REF=staging reject "from development" check_promotion
HEAD_REF=development BASE_REF=staging HEAD_REPO=fork/pierkeeper reject "from development" check_promotion
HEAD_REF=development BASE_REF=staging AUTHOR_TYPE=Bot reject "A person must open" check_promotion
HEAD_REF=development BASE_REF=development reject "does not take promotions" check_promotion
echo "Release checks and promotion route passed."
