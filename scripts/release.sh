#!/usr/bin/env bash
# Check what Railway serves. People move changes to staging and production with pull requests.
#
#   release.sh verify <dev|staging|production> <sha>   wait for the deployment, then check its health
#   release.sh promotion                               check a promotion pull request (HEAD_REF, BASE_REF,
#                                                      HEAD_REPO, HEAD_SHA, AUTHOR_TYPE)
set -euo pipefail

# Probe the Railway deployment with the site's Host and TLS certificate.
# Public DNS and CDN routing are checked separately during release verification.
check_health() {
  local host origin
  case "$1" in
    dev) host=dev.pierkeeper.com origin=v1l5ay0d.up.railway.app ;;
    staging) host=staging.pierkeeper.com origin=giklpa2s.up.railway.app ;;
    production) host=pierkeeper.com origin=mwium3gc.up.railway.app ;;
    *) return 1 ;;
  esac
  curl --retry 3 --retry-all-errors --max-time 15 -fsS \
    --connect-to "$host:443:$origin:443" "https://$host/api/v1/health" |
    jq -e '.status == "ok" and .database == true and .postgis == true' >/dev/null
}

deployment_state() {
  gh api "repos/$GITHUB_REPOSITORY/deployments/$1/statuses?per_page=1" \
    --jq '.[0] | select(.creator.login == "railway-app[bot]") | .state'
}

# The newest deployment that Railway recorded and did not skip: "<id> <sha> <state>".
# Railway marks a deployment inactive when it skips the commit, or when a newer one replaces it.
latest_deployment() {
  local rows id sha state
  rows=$(gh api "repos/$GITHUB_REPOSITORY/deployments?environment=pierkeeper%20%2F%20$1&per_page=100" |
    jq -r '[.[] | select(.creator.login == "railway-app[bot]")] | sort_by(-.id)[] | "\(.id) \(.sha)"') || return 1
  while read -r id sha; do
    [[ -n $id ]] || continue
    state=$(deployment_state "$id") || return 1
    [[ $state == inactive ]] && continue
    echo "$id $sha ${state:-unknown}"
    return 0
  done <<<"$rows"
}

# Railway skips a push that changes only documents or GitHub settings (.railway/railway.ts,
# watchPatterns). Such a commit runs the same application as the deployed commit before it.
same_application() {
  local deployed=$1 sha=$2
  [[ $deployed == "$sha" ]] && return 0
  git merge-base --is-ancestor "$deployed" "$sha" 2>/dev/null || return 1
  git diff --quiet "$deployed" "$sha" -- . ':(exclude)docs' ':(exclude,glob)**/*.md' ':(exclude).github'
}

wait_for_release() {
  local env=$1 sha=$2 id deployed state
  for _ in $(seq 1 "${RELEASE_ATTEMPTS:-100}"); do
    read -r id deployed state <<<"$(latest_deployment "$env")" || true
    if [[ -n ${id:-} ]] && same_application "$deployed" "$sha"; then
      case "$state" in
        success)
          check_health "$env" || { echo "::error::$env is deployed but not healthy." >&2; return 1; }
          echo "$env serves $deployed (Railway deployment $id) and is healthy."
          return 0 ;;
        error | failure)
          echo "::error::Railway deployment $id on $env: $state." >&2
          return 1 ;;
      esac
    fi
    sleep "${RELEASE_INTERVAL:-10}"
  done
  echo "::error::No finished Railway deployment of $sha on $env." >&2
  return 1
}

patch_of() { git diff-tree -p "$1" | git patch-id --stable | cut -d' ' -f1; }

# A hotfix is the code of production plus copies of commits that development already has.
check_hotfix() {
  local commits commit source
  if ! git merge-base --is-ancestor origin/production "$HEAD_SHA"; then
    echo "::error::Start $HEAD_REF from the latest production." >&2
    return 1
  fi
  commits=$(git rev-list "origin/production..$HEAD_SHA") || return 1
  for commit in $commits; do
    source=$(git show -s --format=%B "$commit" |
      sed -n 's/^(cherry picked from commit \([0-9a-f]\{40\}\))$/\1/p' | tail -n 1)
    if [[ -z $source ]] || ! git merge-base --is-ancestor "$source" origin/development 2>/dev/null; then
      echo "::error::$commit is not a copy of a commit on development. Merge the fix there first, then use git cherry-pick -x." >&2
      return 1
    fi
    if [[ $(patch_of "$commit") != "$(patch_of "$source")" ]]; then
      echo "::warning::$commit differs from $source on development. Compare the two before you merge."
    fi
  done
  # The next deploy stops when a migration has a lower number than one that already ran.
  if [[ -n $(git diff --name-only origin/production "$HEAD_SHA" -- backend/migrations) ]]; then
    echo "::error::A hotfix cannot change backend/migrations. Promote through staging." >&2
    return 1
  fi
}

# Development goes to staging, and staging goes to production. An urgent fix can also go from a
# hotfix branch to production. Nothing else can.
check_promotion() {
  local from env sha=$HEAD_SHA
  case "$BASE_REF:$HEAD_REF" in
    staging:*) from=development env=dev ;;
    production:hotfix/?*) from=$HEAD_REF env=dev ;;
    production:*) from=staging env=staging ;;
    *) echo "::error::$BASE_REF does not take promotions." >&2; return 1 ;;
  esac
  if [[ $HEAD_REPO != "$GITHUB_REPOSITORY" || $HEAD_REF != "$from" ]]; then
    echo "::error::Open the pull request into $BASE_REF from $from. Merge fixes into development first." >&2
    return 1
  fi
  if [[ $AUTHOR_TYPE != User ]]; then
    echo "::error::A person must open the pull request into $BASE_REF." >&2
    return 1
  fi
  if [[ $HEAD_REF == hotfix/* ]]; then
    check_hotfix || return 1
    # Railway deployed the original commits on development, not the copies.
    sha=$(git rev-parse origin/development) || return 1
  fi
  wait_for_release "$env" "$sha"
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  case "${1:-}" in
    verify) wait_for_release "$2" "$3" ;;
    promotion) check_promotion ;;
    *) echo "Usage: release.sh verify <environment> <sha> | promotion" >&2; exit 2 ;;
  esac
fi
