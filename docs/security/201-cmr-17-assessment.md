# 201 CMR 17.00 assessment

**October 26, 2026 (updated December 9, 2026). Refs #10 (closed when the Compliance console shipped in production release `0d62290`, November 2, 2026). Compliance is not established; remaining adoption and evidence work lives in the Compliance Overview (`/console/compliance`).**

The Town of Provincetown now operates PierKeeper. Counsel must review the sentences below
that describe a private operator and municipal customers. Those sentences stay until counsel decides.

**Update, November 2, 2026.** The application fixes for SEC-01, SEC-08 and SEC-09 are on production
(release `bbc1b20`, October 28, 2026). Their live check on staging is still open.
Scope decision (Arel): build only what the regulation requires, unless a change also improves the users' experience.
The only remaining application gap was 17.04(4). The Logbook now records staff document downloads and account locks.

Review baseline: staging commit `7ae7774b6173cb1c2b7a2e32ffc93b8489f6b138` and the local changes described below.
This assessment reviews source code and test definitions.
It does not establish production settings, provider practices, signed contracts, staff practices, or legal certification.
Named tests below are evidence to inspect and run; their presence alone does not establish a passing result.

## Sources and applicability

- [Official regulation page supplied in issue #10](https://www.mass.gov/regulations/201-CMR-1700-standards-for-the-protection-of-personal-information-of-residents-of-the-commonwealth).
- [Official regulation text, sections 17.01–17.05](https://www.mass.gov/regulations/201-CMR-1700-standards-for-the-protection-of-personal-information-of-ma-residents).
- [Official downloadable regulation](https://www.mass.gov/doc/201-cmr-1700-standards-for-the-protection-of-personal-information-of-residents-of-the-1/download).
- [M.G.L. c. 93H, section 3](https://malegislature.gov/Laws/GeneralLaws/PartI/TitleXV/Chapter93H/Section3).
- [State breach notification requirements](https://www.mass.gov/info-details/requirements-for-data-breach-notifications).

The source service returned indexed official text for the definitions and requirements during this review.
Direct Mass.gov page and PDF opens returned HTTP 403; the direct chapter 93H open timed out.
Recheck the current official text with counsel before adoption and before an actual notice decision.
No commercial compliance guide supplies the control requirements in this assessment.

Section 17.02 excludes Commonwealth agencies and political subdivisions from the definition of a person.
PierKeeper's private operator must assess its own role; a municipal customer does not automatically exempt the vendor.
Receiving, processing, storing, or accessing covered information can meet the regulation's ownership or licensing definition.
Management must confirm the legal entity, actual covered data, and applicable duties.
Include employee records if the operator handles them outside this application.
The WISP's designated employee serves the company operating PierKeeper.
Each town should have a separate security contact and recorded service responsibilities.
The town's contact does not replace the company's owner or backup, whose names remain unassigned.

Names and addresses alone do not meet this regulation's personal information definition.
A resident's name combined with a driver's license number can meet it.
Uploads and arbitrary fields therefore prevent an assumption that using Stripe removes all covered information.
Chapter 93H has its own scope and notice roles, including duties for agencies.

Security applicability and lawful public-record disclosure are separate questions.
This work does not change public waitlist fields, vessel UI, publication settings, or issue #36's disclosure policy.
Review intended disclosure against actual fields and the municipality's authority.

## Data inventory

This inventory describes code paths, not measured production contents or record counts.
The designated employee must record actual volumes, retention, access groups, and provider locations in the restricted evidence register.

| Data and purpose | Code location and flow | Exposure and required review |
| --- | --- | --- |
| Credentials and account recovery | `backend/internal/auth/{password,tokens,session,handoff}.go`; PostgreSQL identities, sessions, and token tables | Passwords use argon2id. Authentication links use hashes, expiry, and consumption checks. Review sessions, staff provider access, and reset email handling. |
| Applicant names, contact details, custom fields | `backend/queries/identities.sql`; `backend/internal/profile/`; `backend/internal/fields/` | Global identity data can be visible through authorized municipal usage. Custom fields can collect covered identifiers. Review enabled schemas and collection purpose. |
| License scans and other documents | `backend/internal/documents/service.go`; `backend/queries/documents.sql`; `backend/internal/storage/` | Files go to the configured bucket or filesystem; metadata goes to PostgreSQL. A license scan may contain covered information. Review encryption, retention, and deletion. |
| Vessels, photographs, insurance | `backend/internal/vessels/`; `backend/internal/insurance/{service,claude}.go` | Global owner records have municipal usage links. Certificate extraction sends document content to Anthropic. Review provider terms, content, and retention. |
| Invoices and payments | `backend/internal/finance/{checkout,stripe}.go`; migration `0070_payments_card_details.up.sql` | Stripe collects payment credentials. The ledger keeps provider references and limited payment details. Review actual metadata and avoid assuming all uploads exclude account numbers. |
| Messages and email | `backend/internal/messaging/`; `backend/internal/auth/{postmark,logmailer,allowlist}.go` | Postmark receives message content. Arbitrary text can contain personal information. Local fallback and blocked-mail changes omit contents and token links; historical logs need review. |
| Logs, audits, errors, and support | `backend/internal/api/{router,client_errors}.go`; `backend/internal/feed/`; `backend/internal/alerts/` | Browser messages and error details can contain submitted data. Review provider logs, access, retention, and redaction. |
| Exports, backups, devices, and paper | Operational evidence required | No reviewed code proves their inventory or controls. Include provider backups, downloaded documents, and staff records. |
| Development and previews | `backend/internal/previewdb/previewdb.go`; `backend/seed/`; `backend/cmd/server/main.go` | Current preview seeding uses demo data. Preview storage can share staging's bucket and disables deletion. Do not treat this as complete isolation of bucket data. |

## Control matrix

**Code** means the named source demonstrates a mechanism, not verified operation in production.
**Partial** means a mechanism or draft exists but important evidence or implementation remains missing.
**Gap** means the review found a missing application control.
**Owner evidence** means source review cannot establish implementation.
All evidence must identify the environment, date, reviewer, result, and next review date.

| Requirement | State and evidence | Work needed; accountable role |
| --- | --- | --- |
| 17.03(1): program proportional to business and data risks | Partial: [WISP draft](wisp.md), this inventory, and risk register | Confirm entity, resources, volumes, related laws, adoption, and operation; management. |
| 17.03(2)(a): designated employees | Owner evidence: no accepted appointment reviewed | Name the responsible employee and backup; management. |
| 17.03(2)(b), including 1–3: risks, training, policy compliance, failure detection | Partial: risk register; CI security scans; `backend/internal/alerts/` | Measure risks and controls; record training and compliance reviews; security lead. |
| 17.03(2)(c): employee records outside premises | Owner evidence: WISP procedures are drafts | Inventory remote work, downloads, transport, paper, and approved channels; personnel lead. |
| 17.03(2)(d): discipline for violations | Owner evidence: WISP describes measures | Adopt and communicate applicable measures; personnel lead. |
| 17.03(2)(e): termination of employee access | Partial: `auth/middleware.go` checks identity and the status of the town record on requests | Prove staff offboarding across providers, sessions, devices, exports, and shared secrets; personnel and operations leads. |
| 17.03(2)(f)1: capable providers | Owner evidence: integrations identify providers, not diligence | Complete provider reviews, including Anthropic and support tools; vendor lead. |
| 17.03(2)(f)2: safeguards required by contract | Owner evidence: no executed provider agreements reviewed | Retain applicable terms and contract evidence for each provider; vendor lead and counsel. |
| 17.03(2)(g): physical restrictions and locked storage | Owner evidence | Verify paper, devices, transport, and provider physical responsibilities; personnel and operations leads. |
| 17.03(2)(h): regular monitoring and safeguard improvements | Partial: audit/feed and availability alerts exist | Assign review, detect unauthorized access, verify alert delivery, and track improvements; security lead. |
| 17.03(2)(i): annual and material-change reviews | Partial: WISP defines review triggers | Set the first review date and retain completed reviews; designated employee. |
| 17.03(2)(j): incident actions and mandatory post-breach review | Partial: [incident procedure](incident-response.md); secret rotation runbook in AGENTS.md | Name contacts, exercise response, and retain incident decisions and reviews; incident lead. |
| 17.04 introduction: electronic and wireless systems; technical feasibility | Owner evidence | Inventory all relevant systems and record feasibility with remediation, not assumed waivers; operations lead. |
| 17.04(1)(a): control of user identifiers | Code: global identity and per-town record resolution in `auth/middleware.go`; `TestAuthMatrix`; a super user has town admin power only with a grant | Verify actual accounts and provider identities; operations lead. |
| 17.04(1)(b): secure password assignment and selection | Partial: argon2id; local fix enforces the existing 10-character API minimum | Run regression tests and verify after staging deployment. Review credential policy and recovery; engineering. |
| 17.04(1)(c): secure password storage | Code: `auth/password.go`, `TestPasswordHashVerify`; local mailer changes omit message contents and token links | Review secret storage, historical logs, and deployed behavior under SEC-02; engineering and operations. |
| 17.04(1)(d): active users and accounts only | Code: `LoginIdentity` and `resolveIdentity` reject inactive identities; blocked town records lose local roles | Verify offboarding and provider access; operations lead. |
| 17.04(1)(e): failed-attempt blocking or system access limitation | Code, on production since October 28, 2026: migration 0097 stores an account limit; `LoginIdentity` serializes attempts with a row lock | Five failures within 15 minutes lock the identity for 15 minutes. Successful login or verified reset clears it. Verify deployment and broader request abuse controls; engineering. |
| 17.04(2)(a): access limited to job needs | Code: admin permissions, tenant transactions, RLS, document owner and usage checks | Review global records and actual grants. Inspect `TestCrossTenantIsolation`, `TestDocumentsE2E`, and `TestAdminDocumentReviewE2E`; engineering and operations. |
| 17.04(2)(b): unique accounts and non-default passwords | Partial: global individual identities and password setup flows | Review staff accounts, demo credentials, provider accounts, shared access, and actual defaults; operations lead. |
| 17.04(3): encryption across public networks and wireless links | Partial: HTTPS links depend on `ENVIRONMENT`; S3 transport depends on endpoint/configuration. Checked on staging, November 2, 2026: the bucket `ENDPOINT` is `https`, `DATABASE_URL` uses the Railway private network (no public network), Postmark is `https://api.postmarkapp.com`. Production's `ENDPOINT` is set in the dashboard (`preserve()` in `.railway/railway.ts`) and was not read | Verify every actual network path, certificates, maintenance connections, and wireless use; operations lead. |
| 17.04(4): monitoring for unauthorized access or use | Code: the Logbook records staff document downloads and account locks; a daily automatic check looks for bulk access and repeated locks, records a monthly entry, and emails findings (decision November 2, 2026) | Assign the reviewer and keep review evidence. No alerts by decision (November 2, 2026); security lead. |
| 17.04(5): encryption on laptops and portable devices | Owner evidence | Verify device encryption and approved exports, including backups on portable media; operations lead. |
| 17.04(6): current firewall and OS patches | Partial: Docker image and dependency CI are source evidence only | Verify deployed images, patch process, exposed services, and provider responsibilities; operations lead. |
| 17.04(7): supported security agents, malware protection, and updates | Owner evidence: upload MIME checks are not malware protection | Verify endpoint agents and provider responsibilities; assess uploaded-file risks; operations lead. |
| 17.04(8): employee system-security education | Owner evidence | Train all applicable workers and retain acknowledgements and exercises; personnel lead. |
| 17.05: compliance deadline | Existing legal obligation, not a new implementation grace period | Do not use this draft or an open issue as an extension; management and counsel. |

## Risk register

Priority reflects this review's exposure assessment, not a statutory severity label.
Responsible names and target dates require management assignment before adoption.
No unresolved item below is accepted merely because it appears in this document.

| ID / priority | Finding and concrete next action | Role / completion evidence |
| --- | --- | --- |
| SEC-01 / addressed locally | Migration 0097 adds bounded failure state to each existing global identity. Login serializes verification and updates in one transaction. Five failures within 15 minutes trigger a 15-minute lock. Expiry, successful login, or verified password reset recover access. Failed-login state commits before the generic refusal returns. | Engineering; auth integration, parallel-attempt, cross-host HTTP, expiry, recovery, and migration up/down tests pass. On production since October 28, 2026; live check on staging open. |
| SEC-02 / application fix local; operational review open | `LogMailer.Send` and blocked `AllowlistMailer.Send` now record safe events without message contents, recipients, subjects, token links, or attachment details. Missing Postmark configuration still disables delivery. Automated tests use synthetic capture; deployed tests need a configured provider and approved recipient. Historical log access, retention, and exposed credentials require review. | Engineering and operations; mail-log regression tests, deployment verification, provider-readiness evidence, and historical log review. No real mail or provider configuration change is authorized here. |
| SEC-03 / high | Source defaults do not prove edge, database, bucket, wireless, or backup encryption. Verify actual routes and certificate validation. Record storage encryption and key access separately; server storage encryption is a program risk control, not a blanket claim about 17.04(5). | Operations; sanitized configuration and provider evidence for each environment. |
| SEC-04 / high | Provider capability, contracts, model retention, and incident contacts are unverified. Complete due diligence and contractual safeguards before approving covered data flows. | Vendor lead and counsel; restricted provider register. |
| SEC-05 / high | No adopted program, accepted owner, training evidence, device evidence, or tested incident process was reviewed. Complete adoption and demonstrate operation. | Management and personnel lead; signed program, training, devices, and exercise records. |
| SEC-06 / high | Document deletion ignores bucket errors after deleting metadata. Finalized files have no reviewed disposal schedule. Define lawful retention, retryable deletion, backup expiry, and restoration handling. Do not remove retained municipal records without authority. | Engineering, operations, municipality; disposal policy and failure/retry tests. |
| SEC-07 / high; application part addressed November 2, 2026 | The Logbook now records staff document downloads and account locks (record only, no alerts). Still open: the reviewer assignment, log access and retention. Existing monitoring emphasizes availability and selected mutations. Define detection for abuse and unauthorized personal-information access, including provider access. Review generated binding errors and browser reports for sensitive values. | Security lead; detection exercise, reviewer assignments, log access and retention evidence. |
| SEC-08 / addressed locally | Password creation accepted values shorter than the API's declared minimum, including empty strings. `auth.Hash` now rejects fewer than 10 Unicode characters before persistence or token consumption. Existing short credentials can still authenticate. | Engineering; `password_policy_test.go`, `auth_password_policy_test.go`; on production since October 28, 2026. |
| SEC-09 / application fix on production since October 28, 2026; live check open | Documents use `strict-origin` to identify legitimate map requests while excluding URL paths and query tokens from referrers. Auth API responses retain `no-referrer`. Auth API responses and password/reset/verification pages use `no-store`. `nosniff` remains global. | Engineering; `security_headers_test.go` tests normal pages, token pages, refusals, redirects, and caching. Validate the updated preview after deployment. |
| SEC-10 / medium | Global documents, arbitrary fields, and shared staging bucket access increase the impact of excessive access or unnecessary collection. Review data minimization, actual schemas, access grants, and environment separation. | Designated employee and engineering; approved inventory and access review. |
| SEC-11 / medium; not a legal requirement | 17.04(1)(e) asks for blocking after repeated failed attempts, and the account lock meets it. By decision (November 2, 2026), request limits are not built under #10. Account lockouts limit known-account guesses but do not bound request floods, unknown-email traffic, registration hashing, or reset-email abuse. The current in-memory error-report limiter does not protect these flows. Assess shared request limits and trusted proxy handling without treating account locks as complete abuse protection. | Engineering and operations; bounded load and abuse tests, configuration review, and staging evidence. |

## Validation for this change

The password rejection test failed before the implementation because the server hashed an empty password.
New tests cover empty and short passwords, Unicode character counts, the minimum boundary, and existing short credentials.
Service tests prove rejection occurs before storage access or reset-token consumption.
Handler tests check structured 400 responses that identify the password field.
Router tests check CSRF tokens, anonymous identity responses, CSRF refusals, token pages, redirects, and retained public-image caching.
The preview reported blocked OSM tiles after the initial global `no-referrer` change.
That header suppressed the browser identification required by the [official OSM tile policy](https://operations.osmfoundation.org/policies/tiles/).
The regression test reproduced the map document's incorrect policy without making tile requests.
The fix uses [strict-origin](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Referrer-Policy#strict-origin) on documents, including token pages.
This sends only the origin, never paths or query strings, and omits referrers on HTTPS-to-HTTP downgrades.
Using the same document policy preserves map requests after client-side navigation from reset or verification pages.
Auth API responses keep `no-referrer`; sensitive pages keep `no-store`.
No requests to the denied tile service, provider changes, spoofed identification, or proxies were used for validation.
Executed checks passed: nine selected backend tests, including race detection, and `go vet` for the auth and API packages.
All 742 frontend tests passed across 98 files, with coverage above every configured floor.
The web TypeScript check and production build passed.
Local diff coverage passed at 92.4%, above the 80% requirement.
Local document links and all 25 requirement references in the matrix passed validation.

The PostGIS regression case `TestAuthMatrix/password_minimum_and_reset_token_preserved` passed in a disposable test database.
It checks HTTP responses, successful registration after refusals, reset-token reuse after a refusal, and login with the new password.

The user separately approved isolated temporary-database tests for this task.
Tests used a disposable PostGIS container, bound only to loopback, with a separate database per test and cleanup afterward.
The full auth package passed with race detection, including the mail logging regression and unchanged allowed-message delivery.
Before the mail fix, the regression reproduced a raw reset token in both fallback and blocked-recipient logs.
The complete configuration tests and scoped capture tests passed with race detection.
They verify production rejection, loopback-only targets, URL validation, redirect refusal, preserved allowlists, and unchanged default provider behavior.
Scoped API tests passed with race detection, including authentication, cross-host limits, document authorization, and password recovery.
The migration up/down test and cross-tenant isolation test passed.
No test accessed staging or production data. HTTP servers existed only inside tests; no development server was started.
The original local database connection on port 5544 was unavailable; the tests used a separate disposable server.
The test databases were removed, and the disposable container was stopped and removed afterward.
Live staging validation and the complete CI gate remain required before promotion.
No production or staging deployment is part of this change.

## Environment friction and coordination

The empty-password acceptance, missing account limit, and mail-content logging were application defects addressed in this local change.
The unavailable saved database and unwritable pnpm state directory were environment problems.
The standing repository preference required separate approval for disposable database tests; that approval was obtained.
The selected tests passed without retries for flaky assertions.

The managed network policy remained restricted to its allowed GitHub and package-manager hosts.
Initial sandboxed network commands could not reach the proxy; per-command network permission allowed the required dependency and Git operations.
No shared network policy, credentials, or security settings changed.
The source service's Mass.gov 403 responses are a separate source-access limitation, recorded above.

Go 1.27.3, Node 26.12.1, and pnpm 11.5.0 matched the repository toolchain.
The latest staging dependency set needed additional cached Go modules.
pnpm's workspace command attempted automatic setup under an unwritable home directory.
The installed generator and web binaries completed the required checks directly.
Reusable improvements: provide writable pnpm state, cache dependencies after updating staging, and preflight an isolated disposable test database.
Use exact test filters to distinguish unit checks from database integration tests.
The managed Docker daemon was ready; no daemon changes were needed.

The app supports Postmark-compatible HTTP mail, not SMTP.
`EMAIL_CAPTURE_ENDPOINT` explicitly enables a local capture URL, with `ENVIRONMENT=development` and no `POSTMARK_API_TOKEN`.
The URL must be `http://127.0.0.1:PORT/email` or `http://[::1]:PORT/email`, with an explicit valid port.
Validation rejects Railway deployment markers, other environments, remote targets, DNS names, URL credentials, query strings, fragments, and other paths.
The capture client bypasses proxies only for this validated literal loopback target and refuses redirects.
Invalid capture configuration stops startup before the application opens its database connection.
The JSON request includes `From`, `To`, `Subject`, `HtmlBody`, `TextBody`, `MessageStream`, and optional `Attachments`.
The response provides `MessageID`. Automated tests already use synthetic in-memory capture.
This work does not create a capture service or configure a provider.

Migration `0097_identity_login_limits` is used by this change and must remain unique across concurrent tasks.
The assigned integration order is #134's 0096, then this issue's 0097, then #36's 0098.
This feature branch does not import other branches or add placeholder migrations.
The isolated migration test verifies that migration 0097 applies after 0095 when 0096 is absent from the source.
That gap supports standalone review only. Integrate 0096 before applying 0097 in a deployed database.
Applying 0097 first would cause a later normal migration run to skip newly introduced lower-numbered migrations.
Shared conflict surfaces include `openapi/openapi.yaml`, `backend/internal/api/router.go`, and the generated Go and TypeScript API files.
SQL changes also regenerate `backend/internal/db/gen/identities.sql.go` and `models.go`.
AGENTS.md and the production checklist can conflict with documentation updates for issues #36 and #134.
Reconcile these files by intent and regenerate the API and SQL outputs after integrating concurrent changes.

## Adoption and evidence conditions (Compliance Overview)

- [ ] Management confirms legal applicability and the actual information inventory.
- [ ] Management adopts the WISP and names the responsible employee and backup.
- [ ] Each applicable matrix row has dated operating evidence, an accountable person, and a review date.
- [ ] Engineering resolves the open technical gaps and runs meaningful regression and tenant isolation tests.
- [ ] Operations verifies encryption, device protection, patching, access, backup recovery, and monitoring in each relevant environment.
- [ ] The vendor lead records provider capability reviews and contractual safeguards.
- [ ] Personnel complete training, offboarding verification, and policy acknowledgement.
- [ ] The incident lead completes an exercise and verifies municipal and legal contact methods.
- [ ] Management and counsel review remaining risks and requirements without treating exceptions as legal waivers.
- [ ] The authorized changes pass local checks, staging validation, approval, and the repository's production release process.

**Where each condition lives:** the platform console's **Compliance Overview** (`/console/compliance`).
1: Program, "Legal applicability". 2: Program (adoption, responsible person, backup). 3: the Overview lists
every requirement; the ones no page covers need an Evidence entry each year. 4: software done (#10, #266).
5: Devices, Evidence (encryption in transit, secure sign-in, backup restore test), Monitoring.
6: Providers. 7: Training, Offboarding. 8: Incidents and drills; Program, "Incident contacts".
9: the yearly review on the Program page (its checklist includes the risk register). 10: the release process.

Issue #10 closed when the Compliance console shipped on production (`0d62290`, PR #267 and #268,
November 2, 2026). From then on, the Compliance Overview tracks these remaining adoption and
evidence conditions, emails super users before each due date, and stays open for yearly reviews.
Closing issue #10 is not a compliance claim. Do not publish a compliance claim until every item
on the Compliance Overview is complete and counsel agrees.
