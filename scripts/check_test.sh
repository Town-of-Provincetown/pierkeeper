#!/usr/bin/env bash
# Tests for scripts/check.sh --classify-staging. scripts/pre-push_test.sh tests the hook.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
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

assert_classify "release checks" \
  "docs_only=false need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=true" \
  scripts/release.sh

assert_classify "pre-push hook" \
  "docs_only=false need_generate=false need_backend=false need_db_tests=false need_api_tests=false need_all_backend=false need_web=false need_pnpm_install=false need_script_tests=true" \
  .githooks/pre-push

exit $fail
