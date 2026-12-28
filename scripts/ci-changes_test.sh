#!/usr/bin/env bash
# Tests for scripts/ci-changes.sh. CI runs this before it trusts the script.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail=0

check() { # check NAME EXPECTED PATHS...
  local name=$1 want=$2 got
  shift 2
  got=$(printf '%s\n' "$@" | "$here/ci-changes.sh" classify | paste -sd' ' -)
  if [ "$got" != "$want" ]; then
    echo "FAIL $name: want '$want', got '$got'"
    fail=1
  else
    echo "ok   $name"
  fi
}

check "nothing changed"        "backend=false web=false"
check "docs only"              "backend=false web=false" docs/superpowers/specs/x.md AGENTS.md README.md
check "markdown in a code dir" "backend=false web=false" backend/README.md web/src/README.md
check "dependabot config"      "backend=false web=false" .github/dependabot.yml
check "backend only"           "backend=true web=false"  backend/internal/api/router.go
check "a migration"            "backend=true web=false"  backend/migrations/0095_x.up.sql
check "the schema file"        "backend=true web=true"   backend/internal/db/schema.sql
check "web only"               "backend=false web=true"  web/src/App.tsx
check "smoke tests"            "backend=false web=true"  e2e/tests/public.spec.ts
check "both"                   "backend=true web=true"   backend/go.mod web/package.json
check "the contract"           "backend=true web=true"   openapi/openapi.yaml
check "shared package"         "backend=true web=true"   packages/core/src/index.ts
check "lockfile"               "backend=true web=true"   pnpm-lock.yaml
check "a workflow"             "backend=true web=true"   .github/workflows/ci.yml
check "a script"               "backend=true web=true"   scripts/coverage-gate.sh
check "an unknown file"        "backend=true web=true"   Makefile
check "docs plus code"         "backend=true web=false"  docs/a.md backend/cmd/server/main.go

# A manual run has no earlier green push. Only origin/production exists here.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(
  cd "$tmp"
  git init -q -b topic
  git config user.email test@example.com
  git config user.name Test
  git commit -qm base --allow-empty
  base=$(git rev-parse HEAD)
  git update-ref refs/remotes/origin/production "$base"
  git commit -qm change --allow-empty
  EVENT=workflow_dispatch GITHUB_OUTPUT="$tmp/output" "$here/ci-changes.sh"
  if ! diff -u <(printf 'base=%s\nbackend=true\nweb=true\n' "$base") "$tmp/output"; then
    echo "FAIL manual CI must compare with production and run both suites"
    exit 1
  fi
  echo "ok   manual CI with only origin/production"

  expect_jobs() {
    local event=$1 label=$2 backend=$3 web=$4 before base_var=PR_BASE
    before=$(git rev-parse HEAD^)
    if [[ $event == merge_group ]]; then base_var=QUEUE_BASE; fi
    : >"$tmp/output"
    env EVENT="$event" "$base_var=$before" GITHUB_OUTPUT="$tmp/output" "$here/ci-changes.sh" >/dev/null
    if ! diff -u <(printf 'base=%s\nbackend=%s\nweb=%s\n' "$before" "$backend" "$web") "$tmp/output"; then
      echo "FAIL $event, $label"
      exit 1
    fi
    echo "ok   $event, $label"
  }

  # The queue compares with the commit before the change, and runs both halves for any code.
  queue() {
    local label=$1 path=$2 want=$3
    mkdir -p "$(dirname "$path")"
    echo change >"$path"
    git add "$path"
    git commit -qm "$label"
    expect_jobs merge_group "$label" "$want" "$want"
  }
  queue "web only" web/a.ts true
  queue "backend only" backend/a.go true
  queue "docs only" docs/a.md false

  # Reproduce rename detection even when the caller disabled it globally.
  git config diff.renames true
  check_move() {
    local from=$1 to=$2 backend=$3 web=$4 both=false
    git mv "$from" "$to"
    git commit -qm "Move $from to $to"
    expect_jobs pull_request "$from to $to" "$backend" "$web"
    if [[ $backend == true || $web == true ]]; then both=true; fi
    expect_jobs merge_group "$from to $to" "$both" "$both"
  }
  check_move backend/a.go docs/example.md true false
  check_move docs/example.md web/example.ts false true
  check_move web/example.ts backend/example.go true true
  check_move web/a.ts docs/a.ts false true
  check_move docs/a.md docs/guide.md false false
)

exit $fail
