#!/usr/bin/env bash
# Use committed files only. Build the UI, server and migration tool.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
sha=$(git rev-parse --verify --end-of-options "${1:-HEAD}^{commit}")
records="$(git rev-parse --git-common-dir)/harbor-checked"
mkdir -p "$records"
rm -f "$records/$sha.alpha"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git archive --format=tar "$sha" | tar -xf - -C "$tmp"
(
  cd "$tmp"
  unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
  pnpm install --frozen-lockfile
  VITE_RELEASE="$sha" VITE_SENTRY_ENVIRONMENT=production pnpm --filter web exec vite build
  cp -R web/dist/. backend/internal/webui/public/
  cd backend
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o "$tmp/" ./cmd/server ./cmd/migrate
)
date -u +%FT%TZ > "$records/$sha.alpha"
echo "Production build passed for $sha"
