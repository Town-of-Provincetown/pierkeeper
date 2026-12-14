#!/usr/bin/env bash
# Exercise the hooks against a disposable local remote.
set -euo pipefail
root=$(git rev-parse --show-toplevel)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git init -q --bare "$tmp/origin"
git init -q -b topic "$tmp/work"
cd "$tmp/work"
git config user.name Test
git config user.email test@example.com
git remote add -t prod origin "$tmp/origin"
git commit -qm base --allow-empty
git push -q origin HEAD:prod HEAD:staging
git config core.hooksPath "$root/.githooks"

reject() {
  local reason=$1
  shift
  if "$@" 2>"$tmp/error" || ! grep -Fq "$reason" "$tmp/error"; then
    cat "$tmp/error" >&2
    echo "Expected refusal: $reason" >&2
    exit 1
  fi
}

git checkout -qb prod
reject "refusing to commit on prod" git commit --allow-empty -m direct
git checkout -q topic
git commit -qm candidate --allow-empty
git push -q origin HEAD:topic
reject "require the full check" git push origin HEAD:prod
reject "require the full check" git push origin HEAD:main
reject "require the full check" git push origin HEAD:master
reject "checks did not pass" git push origin HEAD:staging
mkdir -p .git/harbor-checked
touch ".git/harbor-checked/$(git rev-parse HEAD)"
reject "not on origin/staging" git push origin HEAD:prod
git push -q origin HEAD:staging
git push -q origin HEAD:prod
reject "deleting prod" git push origin :prod
reject "prod can only move forward" git push --force origin HEAD~1:prod
