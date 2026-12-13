#!/usr/bin/env bash
# check.sh: the full test suite, run locally before every push to staging or main.
#
# GitHub Actions CI is turned off (2026-10-26, to save Actions minutes). This script runs the
# same checks the CI workflow ran, on this machine. When every check passes, it records the
# commit in .git/harbor-checked/<sha>. .githooks/pre-push refuses a push to staging or main
# unless the commit being pushed has that record (docs/process/git-and-release.md, "Tests"; formerly "Hard rule: all work is covered
# by tests").
#
# Run from anywhere in the repository:
#   scripts/check.sh            every check (about 10 minutes; the backend tests about 5)
#
# The working tree must be clean: the record names a commit, so it must test that commit and
# nothing else. Commit first, then run the checks, then push.
#
# Backend tests need PostgreSQL + PostGIS: Docker (testcontainers), or an external server in
# HARBOR_TEST_DATABASE_URL. With Colima, the script points testcontainers at the active Docker
# context by itself.
set -euo pipefail
root=$(git rev-parse --show-toplevel)
cd "$root"

if [ -n "$(git status --porcelain)" ]; then
  echo "check: the working tree has changes. Commit them first: the record names a commit." >&2
  git status --short >&2
  exit 1
fi
sha=$(git rev-parse HEAD)
backend_min=$(sed -n 's/^ *BACKEND_COVERAGE_MIN: *"\([0-9.]*\)".*/\1/p' .github/workflows/ci.yml)
diff_min=$(sed -n 's/^ *DIFF_COVERAGE_MIN: *"\([0-9.]*\)".*/\1/p' .github/workflows/ci.yml)

step() { printf '\n==> %s\n' "$1"; }

step "Git hook tests"
scripts/pre-push_test.sh

# `go install` puts the generators in $(go env GOPATH)/bin, which is often not on the PATH.
export PATH="$PATH:$(go env GOPATH)/bin"
for tool in oapi-codegen sqlc; do
  if ! command -v "$tool" >/dev/null; then
    echo "check: $tool is missing. Install the pinned versions:" >&2
    echo "  go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0" >&2
    echo "  go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1" >&2
    exit 1
  fi
done

if [ -z "${HARBOR_TEST_DATABASE_URL:-}" ] && [ -z "${DOCKER_HOST:-}" ] && command -v docker >/dev/null; then
  host=$(docker context inspect --format '{{.Endpoints.docker.Host}}' 2>/dev/null || true)
  case "$host" in
    unix://*colima*) export DOCKER_HOST="$host" TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock ;;
  esac
fi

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

mkdir -p "$(git rev-parse --git-common-dir)/harbor-checked"
date -u +%FT%TZ > "$(git rev-parse --git-common-dir)/harbor-checked/$sha"
printf '\ncheck: every check passed on %s. You may push this commit.\n' "${sha:0:7}"
