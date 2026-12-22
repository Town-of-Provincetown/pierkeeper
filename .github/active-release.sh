#!/usr/bin/env bash
# Railway records inactive deployments for commits outside the image watch paths.
set -euo pipefail
active_release() {
  local api="repos/$GITHUB_REPOSITORY/deployments" rows id sha state
  rows=$(gh api "$api?environment=pierkeeper%20%2F%20production&per_page=100" |
    jq -er '.[] | select(.creator.login=="railway-app[bot]") | [.id,.sha] | @tsv') || return 1
  while read -r id sha; do
    state=$(gh api "$api/$id/statuses?per_page=1" |
      jq -er '.[0] | select(.creator.login=="railway-app[bot]") | .state') || return 1
    case "$state" in
      inactive) continue ;;
      success) echo "$sha"; return 0 ;;
      queued|pending|in_progress) return 2 ;;
      *) return 1 ;;
    esac
  done <<< "$rows"
  return 1
}

verify_baseline() {
  local target=$1 previous attempt code
  for attempt in {1..12}; do
    if previous=$(active_release); then
      git diff --exit-code "$previous" "$target" -- . ':!docs/**' ':!*.md' ':!.github/**' || return 1
      check_health pierkeeper.com || return 1
      test "$(active_release)" = "$previous" || return 1
      echo "Verified active production $previous for $target"
      return 0
    else
      code=$?
      if [[ $code != 2 ]]; then return 1; fi
      sleep 5
    fi
  done
  return 1
}
