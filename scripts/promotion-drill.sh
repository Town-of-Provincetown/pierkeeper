#!/usr/bin/env bash
# All branches and files live in a temporary repository with no remote.
set -euo pipefail
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cd "$dir"
git init -q -b production
git config user.name "Release drill"
git config user.email "drill@example.invalid"
git commit --allow-empty -qm base
git branch staging
git branch development
for n in 1 2 3 4 5; do
  git switch -qc "feature-$n" production
  echo "$n" > "experiment-$n"
  git add "experiment-$n"
  git commit -qm "Experiment $n"
  git switch -q development
  git merge --no-ff -qm "Try $n" "feature-$n"
done
test "$(git ls-files | wc -l)" -eq 5
git revert --no-edit feature-4 >/dev/null
test ! -e experiment-4 && test -f experiment-5 || exit 1
git switch -q feature-5
echo more >> experiment-5
git commit -qam "Continue 5"
git switch -q staging
for n in 1 2 3; do git merge --no-ff -qm "Select $n" "feature-$n"; done
test "$(git ls-files)" = "$(printf 'experiment-%s\n' 1 2 3)"
candidate=$(git rev-parse HEAD)
previous=$(git rev-parse production)
git switch -q production
# Simulate a failed gate and then an approved, healthy candidate.
promote() {
  test "$1" = healthy && test "$2" = "$(git rev-parse staging)" && git merge --ff-only -q "$2"
}
if promote failed "$candidate" || promote healthy "$previous"; then exit 1; fi
test "$(git rev-parse HEAD)" = "$previous"
promote healthy "$candidate"
test "$(git rev-parse HEAD)" = "$candidate"
git switch -q --detach "$previous"
test -z "$(git ls-files)"
echo "Passed: five trials, three selected, one retired, one continued, failed gate, stale approval, fast-forward and previous version."
