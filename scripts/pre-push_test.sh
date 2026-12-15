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

for branch in prod production; do
  git checkout -qb "$branch"
  reject "refusing to commit on $branch" git commit --allow-empty -m direct
  git checkout -q topic
done
git commit -qm candidate --allow-empty
git push -q origin HEAD:topic
for branch in prod production main master; do
  reject "build required" git push origin HEAD:"$branch"
done
mkdir -p .git/harbor-checked
touch ".git/harbor-checked/$(git rev-parse HEAD).alpha"
# A built commit can go straight to production before staging.
git push -q origin HEAD:prod HEAD:production
git push -q origin HEAD:staging HEAD:dev HEAD:development
for branch in dev development staging prod production; do
  reject "deleting $branch" git push origin :"$branch"
  reject "$branch can only move forward" git push --force origin HEAD~1:"$branch"
done
git commit -qm newer --allow-empty
reject "build required" git push origin HEAD:prod
