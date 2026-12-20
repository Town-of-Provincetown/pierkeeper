#!/usr/bin/env bash
# Sourced by promote-alpha.sh. Keep production locked after any failed release.
hold=refs/tags/production-hold
latest_production() {
  gh api "repos/$GITHUB_REPOSITORY/deployments?environment=pierkeeper%20%2F%20production&per_page=1" |
    jq -er '.[0] | select(.creator.login=="railway-app[bot]") | .sha'
}

compatible_source() {
  # No assumption about new data writers, imports, dependencies or migrations.
  git diff --quiet "$1" "$2" -- backend .github/workflows || return 1
  [[ $(git show "$1:backend/cmd/migrate/release-mode") == release ]]
}

recovery_tree() (
  # Preserve history. Only the pre-deploy mode differs from the verified source.
  export GIT_INDEX_FILE="$RUNNER_TEMP/restore-$GITHUB_RUN_ID.index"
  git read-tree "$1"
  local blob
  blob=$(printf 'rollback\n' | git hash-object -w --stdin)
  git update-index --cacheinfo 100644 "$blob" backend/cmd/migrate/release-mode
  git write-tree
)

recover_production() {
  local previous=$1 failed=$2 tree restored
  require_tip production "$failed"
  test "$(latest_production)" = "$failed"
  compatible_source "$previous" "$failed" || {
    echo "::error::Database compatibility unknown. Production held for review."
    return 1
  }
  tree=$(recovery_tree "$previous")
  restored=$(git -c user.name=github-actions[bot] -c user.email=41898282+github-actions[bot]@users.noreply.github.com commit-tree "$tree" -p "$failed" -m "Restore verified $previous after $failed with read-only predeploy")
  require_tip production "$failed"
  test "$(latest_production)" = "$failed"
  local pending="refs/heads/recovery-pending/$GITHUB_RUN_ID"
  git push origin "$restored:$pending"
  request_advance recover "$failed" "$restored" "$failed"
  git push --force-with-lease="$pending:$restored" origin ":$pending"
  wait_for_site production production pierkeeper.com "$restored"
  echo "Restored $previous as $restored. Production remains held."
}

release_production() {
  local candidate=$1 previous result
  previous=$(current production)
  test -z "$(git ls-remote origin "$hold")"
  test "$(latest_production)" = "$previous"
  wait_for_site production production pierkeeper.com "$previous"
  if [[ $previous == "$candidate" ]]; then return 0; fi
  git push origin "$candidate:$hold"
  require_tip production "$previous"
  advance production "$candidate"
  # Recheck a failed response against the same release before recovery.
  for result in 1 2; do
    require_tip development "$candidate"
    require_tip staging "$candidate"
    require_tip production "$candidate"
    test "$(git ls-remote origin "$hold" | cut -f1)" = "$candidate"
    wait_for_site production production pierkeeper.com "$candidate" || {
      # Missing deployment evidence cannot authorize rollback.
      test "$?" = 1
      test "$(latest_production)" = "$candidate"
      continue
    }
    require_tip development "$candidate"
    require_tip staging "$candidate"
    require_tip production "$candidate"
    test "$(latest_production)" = "$candidate"
    git push --force-with-lease="$hold:$candidate" origin ":$hold"
    return 0
  done
  echo "::error::Production failed. Further releases paused. Checking recovery."
  recover_production "$previous" "$candidate"
  return 1
}
