# Build context is the repo root (Railway default). Builds the SPA, embeds it into the
# Go server, and produces a distroless image with the server + migrate binaries.

# 1. Build the SPA
FROM node:26-alpine AS web
# Install pnpm via npm (NOT corepack — corepack's signature verification is broken on
# some Node builds: "Cannot find matching keyid"). Pin to match the lockfile writer.
RUN npm install -g pnpm@12
WORKDIR /app
COPY pnpm-workspace.yaml package.json pnpm-lock.yaml ./
COPY packages/core/package.json packages/core/
COPY web/package.json web/
# Every workspace package must be present for a frozen install (the smoke tests are not built).
COPY e2e/package.json e2e/
COPY tools/codegen/package.json tools/codegen/
# Railway keeps cache mounts between builds of this service (id = s/<service id>-<path>;
# https://docs.railway.com/builds/dockerfiles#cache-mounts). The id is the `web` service, which is
# the same in every environment. Outside Railway the id is only a name, so a local build works too.
RUN --mount=type=cache,id=s/625b52e1-de12-48fd-9ce0-ef5060dab2c3-/pnpm/store,target=/pnpm/store \
    pnpm install --frozen-lockfile --store-dir /pnpm/store
COPY openapi/ openapi/
COPY packages/ packages/
COPY web/ web/
# Railway passes the commit as a build argument; the browser error reports carry it as
# their release (web/src/lib/errorReporter.ts). Empty outside Railway → "dev".
ARG RAILWAY_GIT_COMMIT_SHA=""
ENV VITE_RELEASE=$RAILWAY_GIT_COMMIT_SHA
# Sentry in the browser (web/src/lib/sentry.ts). SENTRY_FRONTEND_DSN is a Railway variable of
# the service; the DSN is public (it is in the bundle). Empty: Sentry is off in the browser.
ARG SENTRY_FRONTEND_DSN=""
ARG RAILWAY_ENVIRONMENT_NAME=""
ENV VITE_SENTRY_DSN=$SENTRY_FRONTEND_DSN
ENV VITE_SENTRY_ENVIRONMENT=$RAILWAY_ENVIRONMENT_NAME
# Source map upload and the release (web/vite.config.ts). SENTRY_AUTH_TOKEN is a secret Railway
# variable: an organization token of menantic-aviation. It is only in this build stage; the
# runtime image does not contain this stage. Empty: no upload, and the build is the same.
# An ARG is already in the environment of each RUN. NEVER write $SENTRY_AUTH_TOKEN in a RUN
# line: BuildKit then prints its value in the build log (errorreport/dockerfile_test.go).
ARG SENTRY_AUTH_TOKEN=""
# Alpha bundles the app here. The optional CI suite checks types.
RUN pnpm --filter web exec vite build

# 2. Build the Go binaries with the SPA embedded
# Go 1.27 (the go.mod toolchain is go1.27.3; keep this tag on the same minor version).
FROM golang:1.27-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY backend/go.mod backend/go.sum ./
RUN --mount=type=cache,id=s/625b52e1-de12-48fd-9ce0-ef5060dab2c3-/go/pkg/mod,target=/go/pkg/mod \
    go mod download
COPY backend/ ./
# Compile everything once BEFORE the SPA arrives. This step does not need the web stage, so
# BuildKit runs it at the same time as the SPA build. The Go build cache is a cache mount, so a
# build after a small change recompiles only the changed packages (a cold compile took 3 min).
RUN --mount=type=cache,id=s/625b52e1-de12-48fd-9ce0-ef5060dab2c3-/go/pkg/mod,target=/go/pkg/mod \
    --mount=type=cache,id=s/625b52e1-de12-48fd-9ce0-ef5060dab2c3-/root/.cache/go-build,target=/root/.cache/go-build \
    go build ./cmd/server ./cmd/migrate
# Place the built SPA where go:embed expects it (overwrites the committed placeholder).
COPY --from=web /app/web/dist/ ./internal/webui/public/
ARG RAILWAY_GIT_COMMIT_SHA=""
# Now only internal/webui (the embedded files) and the two main packages change: seconds.
RUN --mount=type=cache,id=s/625b52e1-de12-48fd-9ce0-ef5060dab2c3-/go/pkg/mod,target=/go/pkg/mod \
    --mount=type=cache,id=s/625b52e1-de12-48fd-9ce0-ef5060dab2c3-/root/.cache/go-build,target=/root/.cache/go-build \
    case "$RAILWAY_GIT_COMMIT_SHA" in *[!0-9a-f]*) exit 1 ;; esac && \
    { test -z "$RAILWAY_GIT_COMMIT_SHA" || test "${#RAILWAY_GIT_COMMIT_SHA}" -eq 40; } && \
    go build -ldflags "-X github.com/Town-of-Provincetown/pierkeeper/backend/internal/api.buildRevision=$RAILWAY_GIT_COMMIT_SHA" -o /out/server ./cmd/server && \
    go build -o /out/migrate ./cmd/migrate

# 3. Runtime with both binaries + the GDAL CLI.
# NOTE: this is debian:13-slim, NOT distroless-static. The async sonar-ingest worker shells out
# to the GDAL CLI (gdalinfo / gdal_translate) to read the large mosaic in constant-memory windows,
# so the runtime image needs the GDAL binaries on PATH. ca-certificates replaces the CA bundle
# distroless used to provide (for the Postmark / S3 HTTPS calls). The Go binaries are static
# (CGO_ENABLED=0), so nothing else is required.
FROM debian:13-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends gdal-bin ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/server  /server
COPY --from=build /out/migrate /migrate
EXPOSE 8080
ENTRYPOINT ["/server"]
