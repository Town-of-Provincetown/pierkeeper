#!/usr/bin/env bash
# ci-changes.sh: decides which CI jobs a commit needs (.github/workflows/ci.yml, job "changes").
#
# The rule: compare the commit with the newest commit that passed CI and is its ancestor, and run
# only the parts that changed since then. A commit already green (a promotion of a staging commit
# to production) runs nothing. Anything unknown runs everything, so a mistake here runs too much,
# never too little.
#
#   ci-changes.sh classify < paths      prints backend=… and web=… for a list of changed paths
#   ci-changes.sh                       writes base, backend and web to $GITHUB_OUTPUT
#
# Environment for the second form: EVENT (github.event_name), PR_BASE (the pull request's base
# commit), QUEUE_BASE (the commit that the merge queue adds a change to), GH_TOKEN + GH_REPO (to list the earlier CI runs). Test: scripts/ci-changes_test.sh.
set -euo pipefail

# classify reads changed paths, one per line, and says which halves of the suite they need.
classify() {
  local backend=false web=false f
  while IFS= read -r f; do
    [ -z "$f" ] && continue
    case "$f" in
      # Words only: no test, build or image reads them.
      docs/* | *.md | LICENSE | .github/dependabot.yml) ;;
      # The Schema page draws this file (web/schema-map/schemaMap.ts), so a web test checks it.
      backend/internal/db/schema.sql) backend=true web=true ;;
      backend/*) backend=true ;;
      web/* | e2e/*) web=true ;;
      # The contract, the shared packages, the lockfiles, the workflows and anything new.
      *) backend=true web=true ;;
    esac
  done
  echo "backend=$backend"
  echo "web=$web"
}

# last_green prints the newest commit that passed CI on a push and is an ancestor of HEAD.
last_green() {
  local sha
  for sha in $(gh run list --workflow ci.yml --event push --status success --limit 50 \
    --json headSha --jq '.[].headSha'); do
    if git cat-file -e "$sha^{commit}" 2>/dev/null && git merge-base --is-ancestor "$sha" HEAD; then
      echo "$sha"
      return 0
    fi
  done
  return 1
}

main() {
  local out=${GITHUB_OUTPUT:-/dev/stdout} base=""
  case "${EVENT:-}" in
    pull_request) base=$(git merge-base "${PR_BASE:?}" HEAD) ;;
    push) base=$(last_green || true) ;;
    merge_group) base=${QUEUE_BASE:?} ;;
    # A manual run, or an event this script does not know, tests everything.
    *) base="" ;;
  esac

  if [ -z "$base" ]; then
    echo "No earlier green commit to compare with: run everything."
    { echo "base=$(git merge-base origin/production HEAD 2>/dev/null || true)"; echo "backend=true"; echo "web=true"; } >>"$out"
    return
  fi

  # Rename detection hides the old path. Removing code can require tests even when the new path is documentation.
  local paths parts
  paths=$(git diff --no-renames --name-only "$base" HEAD)
  echo "Changes since $base:"
  sed 's/^/  /' <<<"$paths"
  parts=$(classify <<<"$paths")
  # Some tests compare the two halves (tenancy/reserved_test.go reads web/src/App.tsx). A pull
  # request runs only its own half, so the queue runs both for each change to code.
  if [[ ${EVENT:-} == merge_group && $parts == *true* ]]; then
    parts=$'backend=true\nweb=true'
  fi
  { echo "base=$base"; echo "$parts"; } >>"$out"
}

if [ "${1:-}" = "classify" ]; then
  classify
else
  main
fi
