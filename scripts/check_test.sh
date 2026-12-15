#!/usr/bin/env bash
# Tests for scripts/check.sh --classify-staging and .githooks/pre-push.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
fail=0

assert_classify() {
  local name=$1 want=$2 got
  shift 2
  got=$(printf '%s\n' "$@" | "$here/check.sh" --classify-staging | paste -sd' ' -)
  if [ "$got" != "$want" ]; then
    echo "FAIL $name:"
    echo "  want: $want"
    echo "  got:  $got"
    fail=1
  else
    echo "ok   $name"
  fi
}

assert_classify "docs only" \
  "docs_only=true need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=false" \
  docs/a.md README.md AGENTS.md

assert_classify "openapi contract" \
  "docs_only=false need_generate=true need_backend=true need_db_tests=false need_api_tests=true need_all_backend=false need_web=true need_pnpm_install=false need_script_tests=false" \
  openapi/openapi.yaml

assert_classify "sql queries" \
  "docs_only=false need_generate=true need_backend=true need_db_tests=true need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=false" \
  backend/queries/x.sql

assert_classify "shared core package" \
  "docs_only=false need_generate=true need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=true need_pnpm_install=false need_script_tests=false" \
  packages/core/src/index.ts

assert_classify "backend go file" \
  "docs_only=false need_generate=false need_backend=true need_db_tests=false need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=false" \
  backend/internal/foo/bar.go

assert_classify "database migration" \
  "docs_only=false need_generate=false need_backend=true need_db_tests=true need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=false" \
  backend/migrations/0124_x.up.sql

assert_classify "web source file" \
  "docs_only=false need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=true need_pnpm_install=false need_script_tests=false" \
  web/src/App.tsx

assert_classify "web package.json" \
  "docs_only=false need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=true need_pnpm_install=true need_script_tests=false" \
  web/package.json

assert_classify "pnpm lockfile" \
  "docs_only=false need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=true need_pnpm_install=true need_script_tests=false" \
  pnpm-lock.yaml

assert_classify "check script" \
  "docs_only=false need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=true" \
  scripts/check.sh

assert_classify "Alpha build" \
  "docs_only=false need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=true" \
  scripts/build-alpha.sh

assert_classify "pre-push hook" \
  "docs_only=false need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=true" \
  .githooks/pre-push

# End-to-end tests for .githooks/pre-push in a temporary bare + working repository.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

git init --bare -q "$tmp/origin.git"
git clone -q "$tmp/origin.git" "$tmp/work"
(
  cd "$tmp/work"
  git config user.email "test@example.com"
  git config user.name "Test"
  git checkout -q -b staging
  echo "init" > README.md
  git add README.md
  git commit -q -m "initial"
  git push -q -u origin staging
  git push -q origin staging:production

  mkdir -p .githooks
  cp "$root/.githooks/pre-push" .githooks/pre-push
  chmod +x .githooks/pre-push
  git config core.hooksPath .githooks

  # Commit 1: Railway builds staging after a push.
  echo "one" > file.txt
  git add file.txt
  git commit -q -m "commit one"
  sha1=$(git rev-parse HEAD)

  git push -q origin staging || fail=1
  git push -q origin HEAD:dev || fail=1
  git push -q origin HEAD:development || fail=1

  # With .staging record -> push to staging must succeed.
  mkdir -p .git/harbor-checked
  date -u +%FT%TZ > ".git/harbor-checked/$sha1.staging"
  if git push -q origin staging >/dev/null 2>&1; then
    echo "ok   pre-push accepts staging with .staging record"
  else
    echo "FAIL pre-push: staging push with .staging record should succeed"
    fail=1
  fi

  # Push to production with only .staging record -> must fail.
  if git push origin "$sha1:production" >/dev/null 2>&1; then
    echo "FAIL pre-push: production push with only .staging record should fail"
    fail=1
  else
    echo "ok   pre-push rejects production with only .staging record"
  fi

  # A single-branch clone may have no tracking ref for staging.
  git config remote.origin.fetch "+refs/heads/production:refs/remotes/origin/production"
  git update-ref -d refs/remotes/origin/staging

  if git push origin :production >/dev/null 2> "$tmp/error" || ! grep -q "deleting production" "$tmp/error"; then
    echo "FAIL pre-push: hook should reject production deletion"
    fail=1
  fi

  # A suite record alone cannot replace the production build.
  date -u +%FT%TZ > ".git/harbor-checked/$sha1"
  if git push -q origin "$sha1:production" 2>"$tmp/error" || ! grep -q "build required" "$tmp/error"; then
    echo "FAIL pre-push: accepted a suite record without a build"
    fail=1
  fi
  date -u +%FT%TZ > ".git/harbor-checked/$sha1.alpha"
  if git push -q origin "$sha1:production" >/dev/null 2>&1; then
    echo "ok   pre-push accepts production with exact build record"
  else
    echo "FAIL pre-push: production push with exact build record should succeed"
    fail=1
  fi

  if git push --force origin HEAD~1:production >/dev/null 2> "$tmp/error" || ! grep -q "production can only move forward" "$tmp/error"; then
    echo "FAIL pre-push: hook should reject production rewinds"
    fail=1
  fi

  # Commit 2: full record, NOT on origin/staging -> push to production must fail.
  echo "two" > file.txt
  git add file.txt
  git commit -q -m "commit two"
  sha2=$(git rev-parse HEAD)
  date -u +%FT%TZ > ".git/harbor-checked/$sha2"

  if git push origin "$sha2:production" >/dev/null 2>&1; then
    echo "FAIL pre-push: production push with stale build should fail"
    fail=1
  else
    echo "ok   pre-push rejects a build for a different commit"
  fi

  # Push commit 2 to staging with full record -> must succeed.
  if git push -q origin staging >/dev/null 2>&1; then
    echo "ok   pre-push accepts staging with full record"
  else
    echo "FAIL pre-push: staging push with full record should succeed"
    fail=1
  fi
  exit $fail
) || fail=1

exit $fail
