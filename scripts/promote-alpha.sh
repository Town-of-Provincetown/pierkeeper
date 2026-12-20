#!/usr/bin/env bash
# Release only the current development commit, after Railway confirms each environment.
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/rollback.sh"

status_for() {
  local env=$1 sha=$2
  jq -er --arg env "pierkeeper / $env" --arg sha "$sha" '
    [.[] | select(.environment == $env and .sha == $sha and .creator.login == "railway-app[bot]")]
    | max_by(.id) | .id // 0'
}

current() {
  local branch=$1
  git ls-remote --exit-code origin "refs/heads/$branch" | cut -f1
}

require_tip() {
  local branch=$1 sha=$2
  if [[ $(current "$branch") != "$sha" ]]; then
    echo "Stop: $branch no longer points to $sha." >&2
    return 1
  fi
}

# Probe the Railway deployment with the site's Host and TLS certificate.
# Public DNS and CDN routing are checked separately during release verification.
check_health() {
  local host=$1 origin
  case "$host" in
    dev.pierkeeper.com) origin=v1l5ay0d.up.railway.app ;;
    staging.pierkeeper.com) origin=giklpa2s.up.railway.app ;;
    pierkeeper.com) origin=mwium3gc.up.railway.app ;;
    web-dev-f1fff8a3.up.railway.app) origin=$host ;;
    *) return 1 ;;
  esac
  curl --retry 3 --retry-all-errors --max-time 15 -fsS \
    --connect-to "$host:443:$origin:443" "https://$host/api/v1/health" |
    jq -e '.status == "ok" and .database == true and .postgis == true' >/dev/null
}

wait_for_site() {
  local branch=$1 env=$2 host=$3 sha=$4 id state
  local api="repos/$GITHUB_REPOSITORY/deployments"
  for attempt in {1..100}; do
    require_tip "$branch" "$sha" || return 1
    id=$(gh api "$api?sha=$sha&per_page=100" | status_for "$env" "$sha") || return 2
    if [[ $id != 0 ]]; then
      state=$(gh api "$api/$id/statuses?per_page=1" --jq '.[0] | select(.creator.login == "railway-app[bot]") | .state') || return 2
      case "$state" in
        success)
          check_health "$host" || return 1
          echo "$env passed Railway deployment $id and live health for $sha"
          return 0 ;;
        error|failure|inactive) echo "$env deployment $id: $state" >&2; return 1 ;;
      esac
    fi
    sleep 10
  done
  echo "No successful Railway deployment for $env at $sha" >&2
  return 2
}

request_advance() {
  bash scripts/request.sh "$@"
}

advance() {
  local target=$1 sha=$2 old
  require_tip development "$sha" || return 1
  if [[ $target == production ]]; then require_tip staging "$sha" || return 1; fi
  old=$(current "$target") || return 1
  git merge-base --is-ancestor "$old" "$sha" || {
    echo "Stop: $target has unmerged work." >&2
    return 1
  }
  if [[ $old != "$sha" ]]; then
    request_advance "$target" "$sha" "$sha" "$old"
  fi
}

promote() {
  local sha=$1
  [[ "$sha" =~ ^[a-f0-9]{40}$ ]]
  wait_for_site development dev dev.pierkeeper.com "$sha"
  require_tip development "$sha"
  advance staging "$sha"
  wait_for_site staging staging staging.pierkeeper.com "$sha"
  release_production "$sha"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then promote "$1"; fi
