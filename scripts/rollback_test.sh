#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/promote-alpha.sh"
export RUNNER_TEMP=$(mktemp -d) GITHUB_RUN_ID=123
trap 'rm -rf "$RUNNER_TEMP"' EXIT
git init -q --bare "$RUNNER_TEMP/origin"
git init -q "$RUNNER_TEMP/test"
cd "$RUNNER_TEMP/test"
git config user.name Test
git config user.email test@example.invalid
git remote add origin "$RUNNER_TEMP/origin"
mkdir -p backend/cmd/migrate
echo release > backend/cmd/migrate/release-mode
git add backend && git commit -qm base
base=$(git rev-parse HEAD)
echo new > ui
git add ui && git commit -qm candidate
sha=$(git rev-parse HEAD)
git push -q origin "$base:refs/heads/production" HEAD:staging HEAD:development
latest_production() { current production; }
request_advance() {
  test "$2" = "$sha"
  test "$(current production)" = "$4"
  case "$1" in
    production) test "$3" = "$sha" ;;
    recover)
      test "$4" = "$sha"
      test "$(current "recovery-pending/$GITHUB_RUN_ID")" = "$3" ;;
    *) return 1 ;;
  esac
  git push -q origin "$3:refs/heads/production"
  echo "$1" >> "$RUNNER_TEMP/requests"
}
# The first health request failed after Railway deployed the candidate.
wait_for_site() {
  if [[ $4 == "$sha" && ! -f $RUNNER_TEMP/rechecked ]]; then
    touch "$RUNNER_TEMP/rechecked"
    return 1
  fi
  return 0
}
release_production "$sha"
test "$(current production)" = "$sha"
test -z "$(git ls-remote origin "$hold")"
test "$(cat "$RUNNER_TEMP/requests")" = production
# Start the permanent failure case on the disposable remote.
git push -q --force-with-lease="refs/heads/production:$sha" origin "$base:refs/heads/production"
: > "$RUNNER_TEMP/requests"
wait_for_site() { [[ $4 != "$sha" ]]; }
# Run under errexit, just as the action does.
set +e
(set -e; release_production "$sha")
rc=$?
set -e
test "$rc" != 0
test "$(cat "$RUNNER_TEMP/requests")" = $'production\nrecover'
test -z "$(git ls-remote origin "refs/heads/recovery-pending/$GITHUB_RUN_ID")"
restored=$(current production)
test "$(git rev-parse "$restored^")" = "$sha"
test "$(git diff --name-only "$base" "$restored")" = backend/cmd/migrate/release-mode
test "$(git show "$restored:backend/cmd/migrate/release-mode")" = rollback
test "$(git ls-remote origin "$hold" | cut -f1)" = "$sha"
echo incompatible > backend/writer
git add backend && git commit -qm writer
if compatible_source "$base" HEAD; then exit 1; fi
echo 'Recovery, failure status, pause and incompatible source tests passed.'
