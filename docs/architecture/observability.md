# Error reporting and observability

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Error reporting + observability (the foundation — build ON this, don't start fresh)

Three separate blind spots hid a **two-hour production PostGIS outage** on 2026-09-24 (see
Deployment → Database): `/health` asserted `"ok"` without touching anything, the generated
wrapper's error paths wrote plain text and logged nothing, and handler-level refusals left
no trace at all. The symptom the user saw was "Something went wrong. Please try again."
Every layer below exists because one of them was missing. **Extend these; do not invent a
parallel mechanism.**

1. **`ErrorResponse { message, field }`** (OpenAPI) — the refusal envelope. An endpoint that
   validates a body returns it on 400 with a message safe to show a user and, where
   identifiable, the offending input. `internal/api/permit_handlers.go` is the reference
   (`inputError` + `fieldPtr`). **Never return a bare bool from a validator**: 19 distinct
   rejections once collapsed into one useless sentence.
2. **Generated-wrapper error paths** — `router.go` uses `NewStrictHandlerWithOptions` with
   `RequestErrorHandlerFunc` (body won't bind → 400) and `ResponseErrorHandlerFunc` (handler
   error → 500), plus the path/query `ErrorHandlerFunc`. All log and answer with
   `ErrorResponse` via `writeAPIError`. The generated defaults (`NewStrictHandler(s, nil)`)
   write `err.Error()` as plain text and log nothing — never go back to them. Binding
   failures echo the rejected input (it's the caller's own); handler errors log detail but
   return a generic message so internals don't leak.
3. **`logRefusals`** (chi middleware, `router.go`) — logs EVERY non-2xx **mutation** as
   `api: req=<id> METHOD /path -> status`. GETs are skipped (404 probes are noise). This is
   what makes "the save did nothing" distinguishable from "the request never arrived".
4. **Correlation id** — `middleware.RequestID` was already in the chain and discarded; every
   error log now carries `req=<id>` and `logRefusals` echoes **`X-Request-Id`** on every
   response (success included — a report is often "it did the wrong thing", not "it
   errored"). **This is the seam for automatic error reporting**: a client-side reporter, a
   Sentry-style sink, or a support ticket can all quote the same id and join to the server
   log without correlating by timestamp. Build the reporter against this header.
5. **Client** — `web/src/lib/apiCall.ts` prefers the SERVER's message over the generic line,
   via `serverMessage`/`serverField` (which also handle a plain-text body). It passes the
   **error** body to `onError` (openapi-fetch parses a non-2xx body into `error`, not
   `data`). A caller maps `field` to an inline error (see `AdminPermitTypes`).
6. **`GET /api/v1/health`** — checks the dependencies it cannot serve without (a trivial
   query AND `postgis_version()`), returns **503** `{status, database, postgis, detail}` and
   logs. Point uptime monitoring at it. A check that touches nothing verifies nothing.
   The checks are ONE function, **`db.Store.CheckHealth`** (`internal/db/health.go`); the
   handler and the alert monitor (item 8) both call it, so they can never disagree.
   The [server build](../../backend/Dockerfile) embeds the full Railway Git commit ID. Both HTTP 200 and HTTP 503 include it in `X-PierKeeper-Revision`. A build without a commit ID omits the header. The value identifies the binary even if the runtime environment changes.
7. **Browser error reports** — `web/src/lib/errorReporter.ts`, installed once in
   `main.tsx`, sends every unhandled `error` event and `unhandledrejection` to
   **`POST /api/v1/client-errors`** (`reportClientError`, body `ClientErrorReport {message
   ≤ 500, stack? ≤ 4000, page ≤ 300, requestId? ≤ 100, userAgent? ≤ 300, release? ≤ 64}`).
   The report carries `page` (`location.pathname`), `release` (`VITE_RELEASE`, which the
   Dockerfile sets from Railway's `RAILWAY_GIT_COMMIT_SHA`, else "dev"), and `requestId`: the
   `X-Request-Id` of the last API response that failed (`noteFailedRequestId`, called by the
   shared client's `onResponse` in `auth/csrf.ts`). It sends with `fetch` + `keepalive`. The
   same message goes once in 10 s; at most 10 reports per page load; it never throws and never
   reports its own failure; it is off in tests unless a test passes `{enabled: true}`. The
   root **`ui/ErrorBoundary`** (in `main.tsx`) reports a render error and shows "Something went
   wrong. Reload the page." with a reload button. **The endpoint** (`api/client_errors.go`) is
   public, tenant optional, and exempt from CSRF by its exact path in `auth.CSRF` (an error can
   occur before the CSRF token loads). It is harmless: it stores nothing, caps the body at
   16 KB, allows **30 reports a minute per client address** (`internal/ratelimit`; the address
   is `RemoteAddr` after `middleware.RealIP`, which takes the first `X-Forwarded-For` hop),
   answers 400 `ErrorResponse` with `field` for a field over its limit and 429 over the rate.
   It removes control characters and writes ONE line: `client-error req=<server id>
   host=<host> page=<page> request=<client requestId> release=<release> message=<message>
   stack=<first 3 lines>`. It never logs a cookie or a header.
8. **Alerts** — **`internal/alerts`**. An `Alerter` emails the addresses in **`ALERT_EMAILS`**
   through the normal `Mailer` (Postmark; `EMAIL_ALLOWLIST` still bounds staging), rendered by
   `internal/email`. Subjects are "PierKeeper <environment>: …" (`RAILWAY_ENVIRONMENT_NAME`,
   else `ENVIRONMENT`). **At most one email per alert key per hour** (a repeat inside the hour
   is logged only), and **one recovery email when the condition clears**. `ALERT_EMAILS` empty
   ⇒ every alert is logged only. Sending runs in a goroutine, so a request never waits for
   Postmark. Three sources:
   - **Health monitor** (`alerts.Monitor`, started in `cmd/server/main.go`): runs
     `CheckHealth` every 60 s. After **3 failures in a row** → "health check failing" with the
     detail (database / PostGIS); the first success after that → "health check passing again".
     At the third failure it also logs "alerts: health check failing" once at the Error
     level, so the outage is a Sentry issue and Sentry emails it without `ALERT_EMAILS`.
     The 5xx and browser-error spikes need no such line: each 5xx and each browser error is
     a Sentry issue already.
   - **5xx spike**: `logRefusals` is the one place every response passes through, so it counts
     each status ≥ 500 (`Server.recordServerError`; the health check's own 503 is not counted).
     **10 or more in 5 minutes** → an alert with the count and the 5 most recent `req=` ids,
     methods, paths and statuses.
   - **Browser-error spike**: each accepted client-error report counts. **20 or more in 10
     minutes** → an alert with the count and the 5 most recent messages (cut to 200
     characters) and pages.
   A spike's recovery is checked on each monitor tick (`Alerter.Tick`). `Server.SetAlerter`
   wires it (nil = off). The counters are per process: a restart clears them.

9. **Sentry** (since December 5, 2026). Two projects in the Sentry organization
   `menantic-aviation`: **`pierkeeper-server`** (Go) and **`pierkeeper-frontend`** (React).
   Each event names its environment and its release (the commit). The environment is
   `production`, `staging`, or `preview`: every PR review environment ("harbor-master-pr-12")
   is `preview`, and the tag `railway_environment` names the PR (`errorreport.Environment`,
   `sentryEnvironment` in `lib/sentry.ts`). A PR environment gets staging's variables, so
   Sentry works there with no other step.
   - **Server** — `internal/errorreport`. `cmd/server/main.go` calls `errorreport.Init`, then
     `errorreport.Install`, which sets the default `slog` logger. That logger writes each line
     to standard error as before, sends Info and above to Sentry Logs, and makes **one Sentry
     issue from each record at the Error level**. The issue carries the error, its attributes
     (in the context `log`) and the tag `request_id` (the chi id, the same as `req=` in the log
     line). The standard `log` package writes through the same logger at the Info level, so a
     `log.Printf` line goes to Sentry Logs but never makes an issue.
   - **How to report an error:** `slog.ErrorContext(ctx, "<area>: <what failed>", "err", err)`.
     Never discard an error that the code cannot handle, and never report it only with
     `log.Printf`. An expected refusal (a 400, a 403, a 409) is not an error: do not log it at
     the Error level.
   - The generated wrapper's handler error (a 500) logs at the Error level, so each 500 from a
     generated route is a Sentry issue. **Every other 5xx is an issue too:** `logRefusals`
     marks each request (`errorreport.Track`). When a response is 5xx and no Error record was
     logged during the request, it logs "api: server error without a logged cause" with the
     method, the path and the status. A handler that logs its cause makes exactly one issue.
     The health check's 503 makes none (its monitor emails the alert).
   - A request that the client closed is not a server error (`handlerError` in `router.go`).
     When the handler error is `context.Canceled` and the request's own context is canceled,
     the person left the page before the answer. The server logs an Info line and answers
     499, so it makes no Sentry issue and no 5xx alert. A `context.Canceled` while the
     request is still live stays a 500 issue. A write of the answer that fails with
     "broken pipe" (`EPIPE`) or "connection reset by peer" (`ECONNRESET`) is the same case:
     the client closed the connection. It also gets the Info line and 499 (since
     December 8, 2026).
   - The background work (the sweeps, the ingest worker, the emails after a commit, the
     Stripe and Postmark webhooks) logs each failure with `slog.ErrorContext` too. The message
     is fixed ("bank failure sweep: tenant"), so Sentry groups by the place of the failure;
     the IDs go in the attribute `detail`. The `sentryhttp` middleware (in `router.go`, after `Recoverer`) makes a trace
     for each request and an issue for each panic. It repanics, so `Recoverer` still answers 500.
   - **Browser** — `web/src/lib/sentry.ts`, started by `web/src/instrument.ts`, which
     `main.tsx` imports first. It records each unhandled error, each error that React catches
     (the React 19 root hooks in `createRoot`), a trace of each page load and API call, and a
     Session Replay only of a session that has an error. Replay masks all text and inputs.
     The browser error reporter (item 7) stays: the browser-error alert counts its reports.
   - **No personal data:** the server sets `SendDefaultPII: false`, and `BeforeSend` and
     `BeforeSendLog` (`errorreport/scrub.go`) replace each email address and each secret in a
     `key=value` pair (`token=`, `password=` …) in every message, error and attribute. The
     value of a sensitive attribute key (`to`, `email`, `phone`, `name` …) never leaves. The
     browser turns off the collection of user details, cookies, headers, bodies and URL query
     strings. Session Replay does not use that setting, so `lib/sentry.ts` removes the
     secrets from each recording event and each replay event itself (the set-password and
     verify-email links carry a token in the query).
   - **A fatal error:** use `errorreport.Fatal`, never `log.Fatal`. `log.Fatal` stops the
     process before Sentry sends anything.
   - **Sampling:** production sends 10 percent of the traces. Every other environment sends
     all of them.
   - **Off without a DSN:** without `SENTRY_DSN` (server) or `SENTRY_FRONTEND_DSN` (the web
     build) nothing goes to Sentry. Local development and the tests have no DSN.
   - **Source maps and releases** (`web/vite.config.ts`): a Railway build with
     `SENTRY_AUTH_TOKEN` (a secret: an organization token of `menantic-aviation`)
     makes hidden source maps, uploads them to `pierkeeper-frontend`, and deletes them from
     the output, so no source map is public. It creates the release (the commit) and marks a
     deploy for the environment. Without the token the build is the same and uploads nothing.
   - **Alert rules** (in Sentry, not in the code): "New issue in production", on both
     projects, emails the Sentry project members when an issue in `production` is new or
     comes back after it was resolved (a regression). Sentry's default rule also emails the
     active members for high-priority issues. The organization slug in the web build is
     still `menantic-aviation`. The town decides when to move that Sentry organization.

**When adding a dependency the app can't serve without, add a probe to `CheckHealth`.** When
adding an endpoint that validates, return `ErrorResponse`, not a bare status.

*(Not yet built: shipping logs to a searchable sink (today the logs live only in Railway's
deploy logs); and an **EXTERNAL uptime monitor**. The in-process monitor cannot report its own
crash, a deploy that never starts, or a Railway edge outage. Set up UptimeRobot or Better Stack
(free tier) on `https://pierkeeper.com/api/v1/health` every 5 minutes, alerting on any
non-200, and the same for `https://staging.pierkeeper.com/api/v1/health`. Third-party
console noise — e.g. Chrome Privacy-Sandbox `Permissions-Policy` warnings from Stripe's
iframes — is NOT ours and needs no action.)*

## External health verification (`scripts/monitoring-check.sh`)

The Town of Provincetown owns the PierKeeper software ([`docs/architecture/ownership.md`](ownership.md)).
The in-process monitor (`alerts.Monitor`) cannot report its own crash or a Railway edge outage.
Use [`scripts/monitoring-check.sh`](../../scripts/monitoring-check.sh) to check `/api/v1/health` from outside the server process.

The script supports two modes:

- `--mode probe`: Permits remote read-only health checks against `<base_url>/api/v1/health`. It requires HTTP `200`, `.status == "ok"`, `.database == true`, and `.postgis == true`, records `latency_ms`, and reports the failing component (`network`, `http_status`, `database`, or `postgis`).
- `--mode verify-alerts`: Sends consecutive probes to a loopback target and checks alert hysteresis and recovery.
  It emits one alert payload after `--threshold` consecutive failures and one recovery payload only when a healthy response returns (HTTP `200`, `.status == "ok"`, `.database == true`, and `.postgis == true`).
  To prevent alert floods, `--mode verify-alerts` restricts both `--url` and `--alert-url` to loopback hosts (`127.0.0.1`, `localhost`, `::1`, and `[::1]`).
  For local testing under issue `#773`, use only local loopback mock servers.

Run these commands under `/bin/bash` to verify the script locally:

```bash
/bin/bash scripts/monitoring-check.sh --help
/bin/bash scripts/monitoring-check_test.sh
```

Run this command to probe a live health endpoint in read-only mode:

```bash
/bin/bash scripts/monitoring-check.sh --mode probe --url https://staging.pierkeeper.com --report-file /tmp/pierkeeper-probe.md
```

Run this command to test alert hysteresis locally with dry-run output:

```bash
/bin/bash scripts/monitoring-check.sh --mode verify-alerts --url http://127.0.0.1:8080 --dry-run --threshold 3 --max-probes 7
```

Each generated report omits credentials, tokens, email addresses, and personal data.

## Monitoring coverage across all domains (Issue #773)

This table maps each domain from [`Town-of-Provincetown/pierkeeper#773`](https://github.com/Town-of-Provincetown/pierkeeper/issues/773) to its current signals and gaps:

| Domain | Current signal | Gap or manual step |
|---|---|---|
| Website availability | `GET /api/v1/health` and [`scripts/monitoring-check.sh`](../../scripts/monitoring-check.sh) | Configure an external uptime monitor for production and staging. |
| API and database/PostGIS health | `db.Store.CheckHealth` (`SELECT 1`, `SELECT postgis_version()`) and `alerts.Monitor` | `alerts.Monitor` stops if the `web` process crashes. |
| Response times | Sentry request traces (10 percent in production) and `latency_ms` in probes | Add an alert rule for latency if the Town sets an SLO threshold. |
| Errors | `logRefusals`, `internal/errorreport`, `web/src/lib/sentry.ts`, and `alerts.Spike` | Verify delivery to `ALERT_EMAILS` and Sentry rules in production. |
| Failed background jobs | `slog.ErrorContext` in `ingest.Worker`, `messaging.Worker`, and scheduled sweeps | Add alerts for stuck `ingest_jobs` rows and failed `messages` rows. |
| Storage | `slog.ErrorContext` on `internal/storage` (`s3Store` or `fsStore`) failures | Add an active probe for bucket reads and writes. |
| Payment processing | `slog.ErrorContext` in Stripe webhooks and `financesvc.SweepBankFailures` | Review Stripe Dashboard webhook logs; add alerts for silent webhook drops. |
| Backups | Railway volume snapshots for `harbor-db` (6d daily, 27d weekly, 89d monthly) | Railway sends no backup alerts; continuous WAL archiving stays deferred in [`Town-of-Provincetown/pierkeeper#9`](https://github.com/Town-of-Provincetown/pierkeeper/issues/9). |

## Verified locally vs. verification gaps

Local tests verify these behaviors against an ephemeral loopback mock server in [`scripts/monitoring-check_test.sh`](../../scripts/monitoring-check_test.sh):

- Healthy `200`, database-down `503`, PostGIS-down `503`, and unreachable-port failure detection.
- Alert hysteresis (`2` failures, `1` success, `3` failures, `1` recovery) and failure when recovery does not arrive.
- Loopback guard rejection of live domains in `--url` and `--alert-url` before any network request.
- Secret redaction in JSON and Markdown reports.

These checks require live staging, live production, or Town action:

- External uptime checks against `https://pierkeeper.com/api/v1/health` and `https://staging.pierkeeper.com/api/v1/health`.
- Postmark delivery to `ALERT_EMAILS` on production and staging (`EMAIL_ALLOWLIST` applies on staging).
- Live Sentry alert rules for `pierkeeper-server` and `pierkeeper-frontend` in organization `menantic-aviation` (or a Sentry organization owned by the Town).

## Open operational decisions

The Town of Provincetown and the release owner must decide these items before onboarding another town:

| Decision | Options | Status |
|---|---|---|
| External uptime provider | `UptimeRobot` or `Better Stack` | Open |
| External check cadence | Every `1` minute or every `5` minutes | Open |
| Primary and backup responders | Named addresses in `ALERT_EMAILS` and Sentry project members | Open |
| Escalation SLA | Target time to acknowledge an outage (for example, 15 or 30 minutes) | Open |
| Searchable log sink | Keep Railway deploy logs only, or ship logs to a searchable sink | Open |
| Uptime SLO target | Monthly availability target (for example, `99.9` percent or `99.95` percent) | Open |
