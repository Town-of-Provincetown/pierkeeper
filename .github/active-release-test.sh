#!/usr/bin/env bash
set -euo pipefail
source .github/active-release.sh
GITHUB_REPOSITORY=fixture
gh() {
  case "$2" in
    *environment=*) echo '[{"id":2,"sha":"new","creator":{"login":"railway-app[bot]"}},{"id":1,"sha":"old","creator":{"login":"railway-app[bot]"}}]' ;;
    */2/statuses*) printf '[{"creator":{"login":"railway-app[bot]"},"state":"%s"}]' "$latest" ;;
    */1/statuses*) echo '[{"creator":{"login":"railway-app[bot]"},"state":"success"}]' ;;
    *) return 1 ;;
  esac
}
check_health() { test "$1" = pierkeeper.com; }
git() { test "$3" = old && test "$4" = same; }
sleep() { :; }
latest=inactive
verify_baseline same
if verify_baseline different; then exit 1; fi
for latest in failure error pending in_progress unknown; do
  if verify_baseline same; then exit 1; fi
done
latest=success
test "$(active_release)" = new
