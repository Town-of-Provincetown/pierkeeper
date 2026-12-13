#!/usr/bin/env bash
# check.sh: the local test suite, run before every push to staging or main.
#
# GitHub Actions CI is turned off (2026-10-26, to save Actions minutes). This script runs the
# checks locally on this machine. When every check passes, it records the commit in
# .git/harbor-checked/<sha> (full) or .git/harbor-checked/<sha>.staging (staging).
# .githooks/pre-push refuses a push to staging or main unless the commit being pushed has
# the matching record (AGENTS.md, "Hard rule: all work is covered by tests").
#
# Run from anywhere in the repository:
#   scripts/check.sh --staging  required check for every deploy to staging (never run full check.sh for staging)
#   scripts/check.sh            full suite, for promotions to main only (about 10 minutes; backend tests about 5)
#
# The working tree must be clean: the record names a commit, so it must test that commit and
# nothing else. Commit first, then run the checks, then push.
#
# Backend tests need PostgreSQL + PostGIS: Docker (testcontainers), or an external server in
# HARBOR_TEST_DATABASE_URL. With Colima, the script points testcontainers at the active Docker
# context by itself.
set -euo pipefail

mode="full"
case "${1:-}" in
  "") ;;
  --staging) mode="staging" ;;
  --classify-staging) mode="classify-staging" ;;
  *)
    echo "check: unknown option: $1" >&2
    echo "Usage: scripts/check.sh [--staging]" >&2
    exit 1
    ;;
esac
if [ "$#" -gt 1 ]; then
  echo "check: unexpected extra arguments" >&2
  echo "Usage: scripts/check.sh [--staging]" >&2
  exit 1
fi

classify_staging() {
  local docs_only=true
  local need_generate=false
  local need_backend=false
  local need_db_tests=false
  local need_api_tests=false
  local need_all_backend=false
  local need_web=false
  local need_pnpm_install=false
  local need_script_tests=false
  local f

  while IFS= read -r f; do
    [ -z "$f" ] && continue
    case "$f" in
      docs/* | *.md | LICENSE | .github/dependabot.yml)
        continue
        ;;
    esac
    docs_only=false

    case "$f" in
      openapi/*)
        need_generate=true
        need_backend=true
        need_api_tests=true
        need_web=true
        ;;
      backend/queries/* | backend/sqlc.yaml)
        need_generate=true
        need_backend=true
        need_db_tests=true
        ;;
      packages/core/*)
        need_generate=true
        need_web=true
        case "$f" in
          */package.json) need_pnpm_install=true ;;
        esac
        ;;
      backend/migrations/* | backend/internal/db/schema.sql)
        need_backend=true
        need_db_tests=true
        ;;
      backend/go.mod | backend/go.sum)
        need_backend=true
        need_all_backend=true
        ;;
      backend/*)
        need_backend=true
        ;;
      package.json | pnpm-lock.yaml | pnpm-workspace.yaml | */package.json)
        need_web=true
        need_pnpm_install=true
        ;;
      web/* | e2e/*)
        need_web=true
        ;;
      scripts/check.sh | scripts/check_test.sh | scripts/pre-push_test.sh | .githooks/pre-commit | .githooks/pre-push | scripts/ci-changes.sh | scripts/ci-changes_test.sh)
        need_script_tests=true
        ;;
    esac
  done

  echo "docs_only=$docs_only"
  echo "need_generate=$need_generate"
  echo "need_backend=$need_backend"
  echo "need_db_tests=$need_db_tests"
  echo "need_api_tests=$need_api_tests"
  echo "need_all_backend=$need_all_backend"
  echo "need_web=$need_web"
  echo "need_pnpm_install=$need_pnpm_install"
  echo "need_script_tests=$need_script_tests"
}

if [ "$mode" = "classify-staging" ]; then
  classify_staging
  exit 0
fi

root=$(git rev-parse --show-toplevel)
cd "$root"

if [ -n "$(git status --porcelain)" ]; then
  echo "check: the working tree has changes. Commit them first: the record names a commit." >&2
  git status --short >&2
  exit 1
fi
sha=$(git rev-parse HEAD)
step() { printf '\n==> %s\n' "$1"; }

ensure_generators() {
  # `go install` puts the generators in $(go env GOPATH)/bin, which is often not on the PATH.
  export PATH="$PATH:$(go env GOPATH)/bin"
  local tool
  for tool in oapi-codegen sqlc; do
    if ! command -v "$tool" >/dev/null; then
      echo "check: $tool is missing. Install the pinned versions:" >&2
      echo "  go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.8.2" >&2
      echo "  go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1" >&2
      exit 1
    fi
  done
}

configure_docker() {
  if [ -z "${HARBOR_TEST_DATABASE_URL:-}" ] && [ -z "${DOCKER_HOST:-}" ] && command -v docker >/dev/null; then
    local host
    host=$(docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null || true)
    case "$host" in
      unix://*colima*) export DOCKER_HOST="$host" TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock ;;
    esac
  fi
}

record_pass() {
  local suffix="${1:-}"
  local checked_dir
  checked_dir="$(git rev-parse --git-common-dir)/harbor-checked"
  mkdir -p "$checked_dir"
  date -u +%FT%TZ > "$checked_dir/$sha$suffix"
}

if [ "$mode" = "staging" ]; then
  git fetch --quiet origin +refs/heads/staging:refs/remotes/origin/staging || true
  base=$(git merge-base origin/staging HEAD 2>/dev/null || git merge-base origin/main HEAD 2>/dev/null || true)
  if [ -z "$base" ] || [ "$base" = "$sha" ]; then
    base=$(git rev-parse HEAD~1 2>/dev/null || git hash-object -t tree /dev/null)
  fi

  changed_files=()
  while IFS= read -r line; do
    [ -n "$line" ] && changed_files+=("$line")
  done < <(git diff --name-only "$base" "$sha")

  eval "$(printf '%s\n' "${changed_files[@]}" | classify_staging)"

  if [ "$docs_only" = "true" ]; then
    step "Only documentation files changed; staging check passes"
    record_pass ".staging"
    printf '\ncheck: staging check passed on %s. You may push this commit to staging.\n' "${sha:0:7}"
    exit 0
  fi

  if [ "$need_generate" = "true" ]; then
    ensure_generators
    step "Generated code matches the contract and the queries"
    make generate
    if ! git diff --quiet -- backend/internal/api/gen.go backend/internal/db/gen packages/core/src/generated; then
      echo "check: generated code is stale. Commit the result of 'make generate' and run again." >&2
      git diff --stat -- backend/internal/api/gen.go backend/internal/db/gen packages/core/src/generated >&2
      exit 1
    fi
  fi

  if [ "$need_backend" = "true" ]; then
    configure_docker
    step "go vet"
    (cd backend && go vet ./...)

    go_pkgs=()
    if [ "$need_all_backend" = "true" ]; then
      go_pkgs=("./...")
    else
      if [ "$need_db_tests" = "true" ]; then
        go_pkgs+=("./internal/db")
      fi
      if [ "$need_api_tests" = "true" ]; then
        go_pkgs+=("./internal/api")
      fi
      for f in "${changed_files[@]}"; do
        case "$f" in
          *.md) continue ;;
          backend/*)
            rel="${f#backend/}"
            dir="$(dirname "$rel")"
            if [ "$dir" = "." ]; then
              pkg="."
            else
              pkg="./$dir"
            fi
            if [ -d "backend/$dir" ] && compgen -G "backend/$dir/*.go" >/dev/null; then
              go_pkgs+=("$pkg")
            fi
            ;;
        esac
      done
    fi

    if [ "${#go_pkgs[@]}" -gt 0 ]; then
      deduped_pkgs=()
      while IFS= read -r p; do
        [ -n "$p" ] && deduped_pkgs+=("$p")
      done < <(printf '%s\n' "${go_pkgs[@]}" | sort -u)

      step "Backend tests for changed packages (${deduped_pkgs[*]})"
      (cd backend && go test -count=1 -timeout 30m "${deduped_pkgs[@]}")
    fi
  fi

  if [ "$need_web" = "true" ]; then
    if [ "$need_pnpm_install" = "true" ] || [ ! -d node_modules ] || [ ! -d web/node_modules ]; then
      step "Install the web packages"
      pnpm install --frozen-lockfile
    fi

    step "Web type check"
    pnpm --filter web exec tsc --noEmit -p .
    pnpm --filter web exec tsc --noEmit -p tsconfig.node.json
    pnpm --filter @harbor/core exec tsc -p .
    pnpm --filter @harbor/e2e exec tsc -p .

    web_files=()
    for f in "${changed_files[@]}"; do
      case "$f" in
        *.md) continue ;;
        web/*)
          if [ -f "$f" ]; then
            web_files+=("${f#web/}")
          fi
          ;;
      esac
    done

    if [ "${#web_files[@]}" -gt 0 ]; then
      step "Web tests for changed files"
      pnpm --filter web exec vitest related --run "${web_files[@]}" --passWithNoTests
    fi

    step "Web production build"
    pnpm --filter web build
  fi

  if [ "$need_script_tests" = "true" ]; then
    step "Script tests"
    scripts/check_test.sh
    scripts/pre-push_test.sh
    scripts/ci-changes_test.sh
  fi

  if [ -n "$(git status --porcelain -- . ':!backend/coverage.out' ':!web/coverage')" ]; then
    echo "check: the checks changed tracked files. Commit them and run again." >&2
    git status --short >&2
    exit 1
  fi

  record_pass ".staging"
  printf '\ncheck: staging check passed on %s. You may push this commit to staging.\n' "${sha:0:7}"
  exit 0
fi

backend_min=$(sed -n 's/^ *BACKEND_COVERAGE_MIN: *"\([0-9.]*\)".*/\1/p' .github/workflows/ci.yml)
diff_min=$(sed -n 's/^ *DIFF_COVERAGE_MIN: *"\([0-9.]*\)".*/\1/p' .github/workflows/ci.yml)

step "Git hook tests"
scripts/pre-push_test.sh

ensure_generators
configure_docker

step "Install the web packages"
pnpm install --frozen-lockfile

step "Generated code matches the contract and the queries"
make generate
if ! git diff --quiet -- backend/internal/api/gen.go backend/internal/db/gen packages/core/src/generated; then
  echo "check: generated code is stale. Commit the result of 'make generate' and run again." >&2
  git diff --stat -- backend/internal/api/gen.go backend/internal/db/gen packages/core/src/generated >&2
  exit 1
fi

step "go vet"
(cd backend && go vet ./...)

step "Backend tests with coverage (floor ${backend_min}%)"
(cd backend && go test -count=1 -timeout 30m -coverpkg=./... -coverprofile=coverage.out ./... \
  && ../scripts/coverage-gate.sh coverage.out "$backend_min")

step "Web type check"
pnpm --filter web exec tsc --noEmit -p .
pnpm --filter web exec tsc --noEmit -p tsconfig.node.json
pnpm --filter @harbor/core exec tsc -p .
pnpm --filter @harbor/e2e exec tsc -p .

step "Web tests with coverage floors"
pnpm --filter web exec vitest run --coverage

step "Web production build"
pnpm --filter web build

step "Changed lines covered (floor ${diff_min}%)"
git fetch --quiet origin main +refs/heads/staging:refs/remotes/origin/staging || true
base=$(git merge-base origin/staging HEAD 2>/dev/null || git merge-base origin/main HEAD)
if [ "$base" = "$sha" ]; then base=$(git rev-parse HEAD~1); fi
(cd backend && go run ./cmd/diffcover -repo .. -base "$base" -head "$sha" \
  -go coverage.out -lcov ../web/coverage/lcov.info -min "$diff_min")

if [ -n "$(git status --porcelain -- . ':!backend/coverage.out' ':!web/coverage')" ]; then
  echo "check: the checks changed tracked files. Commit them and run again." >&2
  git status --short >&2
  exit 1
fi

record_pass
printf '\ncheck: every check passed on %s. You may push this commit.\n' "${sha:0:7}"
