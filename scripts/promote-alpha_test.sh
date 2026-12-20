#!/usr/bin/env bash
# Check release ordering, event selection and divergent history on a real local remote.
set -euo pipefail
source "$(dirname "$0")/promote-alpha.sh"
# Keep TLS and HTTP bound to each canonical hostname on Railway.
(
  curl() {
    [[ "$*" == *"--connect-to $host:443:$target:443"* && "${!#}" == "https://$host/api/v1/health" ]] || return 1
    echo "$body"
  }
  body='{"status":"ok","database":true,"postgis":true}'
  host=dev.pierkeeper.com target=v1l5ay0d.up.railway.app
  check_health "$host"
  host=staging.pierkeeper.com target=giklpa2s.up.railway.app
  check_health "$host"
  host=pierkeeper.com target=mwium3gc.up.railway.app
  check_health "$host"
  body='{"status":"ok","database":true,"postgis":false}'
  if check_health "$host"; then exit 1; fi
  curl() { return 22; }
  if check_health "$host"; then exit 1; fi
)
# Check both agent entry points before testing the release path.
root=$(git rev-parse --show-toplevel)
grep -Fxq '@AGENTS.md' "$root/CLAUDE.md"
grep -Fq 'https://github.com/Town-of-Provincetown/.github/blob/production/CI-CD-standard.md' "$root/AGENTS.md"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git init -q --bare "$tmp/remote"
git init -q -b topic "$tmp/work"
cd "$tmp/work"
git config user.name Test
git config user.email test@example.invalid
git remote add origin "$tmp/remote"
request_advance() {
  test "$2" = "$3" && test "$(current "$1")" = "$4" || return 1
  git push -q origin "$3:refs/heads/$1"
  echo "$1" >> "$tmp/requests"
}
git commit --allow-empty -qm base
base=$(git rev-parse HEAD)
git push -q origin HEAD:production HEAD:staging
git commit --allow-empty -qm release
sha=$(git rev-parse HEAD)
git push -q origin HEAD:development
events=$(jq -n --arg sha "$sha" --arg old "$base" '
  def event($id;$site;$rev;$user): {id:$id,environment:("pierkeeper / "+$site),sha:$rev,creator:{login:$user}};
  [event(1;"dev";$sha;"railway-app[bot]"),event(2;"dev";$sha;"railway-app[bot]"),
   event(3;"staging";$sha;"railway-app[bot]"),event(4;"dev";$old;"railway-app[bot]"),
   event(5;"dev";$sha;"someone-else")]')
test "$(status_for dev "$sha" <<< "$events")" = 2
test "$(status_for production "$sha" <<< "$events")" = 0
reject() {
  if (set -e; "$@") 2>/dev/null; then echo "Unexpected success: $*" >&2; exit 1; fi
}
reject advance production "$sha"
test "$(current production)" = "$base"
advance staging "$sha"
advance production "$sha"
test "$(cat "$tmp/requests")" = $'staging\nproduction'
test "$(current production)" = "$sha"
git commit -qm newer --allow-empty
git push -q origin HEAD:development
reject advance staging "$sha"
new=$(git rev-parse HEAD)
git switch --detach -q "$sha"
git commit -qm unrelated --allow-empty
git push -q origin HEAD:staging
reject advance staging "$new"
test "$(current production)" = "$sha"
echo "Promotion ordering, stale commits and divergence passed."
