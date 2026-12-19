# Finance, invoices and payments

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Who handles a finance change?

| Task | Who acts | Why the scope matters |
|---|---|---|
| Change a town’s settings or records | An authorized town administrator uses PierKeeper to set a permit price, assign a general ledger (GL) code or issue an invoice. | The application works in one town at a time. The town can manage its own finances without a software release. |
| Change shared software | A contributor changes the application and tests it with test data. A maintainer verifies the required checks. | A change to fee calculations can affect every town that uses the calculation. The [finance checklist](../prod-launch-checklist.md#finance-changes-during-alpha) applies to software releases. |
| Verify a condition in production | The maintainer identifies the required check. An operator with access to the relevant production data performs it and reports the result. | Tests can verify a rule. Only a check of existing records can establish whether those records meet it. |

[Application permissions](auth.md) and database access serve different purposes. Maintaining the software or holding a PierKeeper Superuser account does not grant direct access to the production database. PostgreSQL uses row-level security to limit the application to the selected town.

For example, migration 0061 assigned `UNASSIGNED` to permit types that lacked a GL code. A test can show that the server rejects that placeholder when someone saves an active permit type. It cannot tell whether any town still has an older active permit type with that placeholder.

For a check across towns, the maintainer needs the result. The operator checks the required records. Each affected town chooses its own accounting code.

## Finance — GL registry + Stripe Connect (finance module, slices 1–3a built; `internal/finance`)

The Stripe billing module (unshipped Slice 3b spec:
`docs/superpowers/specs/2026-09-17-finance-stripe-design.md`) includes the strict GL-code
registry, per-tenant convenience-fee settings, Stripe Connect Accounts v2 onboarding,
invoices/offline settlement, embedded online invoice payment, whole-payment refunds,
and accounting reports (earned, owed, CSV).
Instant purchase (`pending_payment`) and pay-at-apply (`SetupIntent`) remain future work;
the earlier cart concept was dropped ("There is no cart").

- **`gl_codes` registry (migration 0061; tenant-scoped, RLS forced):** `code, description,
  active`, `UNIQUE(tenant_id, code)` — the strict list every accounting code comes from.
  0061 seeded it from all distinct free-text codes (permit types AND charge-only snapshots),
  swapped `permit_types.gl_code` (text) → **`gl_code_id` FK NOT NULL**, and dropped the text
  column. **The snapshot rule is unchanged:** charges still carry `gl_code` TEXT copied at
  raise time (stable history) — every raise-time read (`GetPermitTypeGrantInfo`,
  `GetPermitTypeWaitlistFee`, `GetPermitForRenewal`) JOINs `gl_codes` and aliases
  `g.code AS gl_code`, so the generated row field names (and all consumers) stayed put.
  Renaming a registry code propagates to the permit types referencing it; past charges keep
  their snapshotted text. Endpoints (`auth.RequireAdmin`): `GET/POST /admin/gl-codes`
  (POST is a **find-or-create upsert** — an existing code returns the existing row,
  reactivated, description updated only when non-empty; empty → 400) and
  `PUT /admin/gl-codes/{id}` (partial: code/description/active; rename collision → 409,
  unknown → 404) and **`DELETE /admin/gl-codes/{id}`** (204). **Delete only works for a code
  that nothing uses**: no permit type (`gl_code_id`), no product (`products.gl_code_id`,
  active or not), not the fee setting
  (`convenience_fee_gl_code_id`), and no charge (charges keep the code TEXT, so they match by
  code — a code with billing history stays, so the accounting reports keep a registry entry).
  A code in use → **409** `ErrorResponse` that says what uses it ("It is in use by 2 permit
  types and 1 charge. Deactivate it instead."; `finance.GLCodeInUseMessage`, pure + tested);
  unknown → 404. The row is locked (`GetGLCodeForDelete … FOR UPDATE`) and the FKs are the
  backstop for a race. Each deletion writes `admin_audit_log` (`action='gl_code.delete'`).
  Every `GLCode` read carries its usage (`permitTypeCount`, `usedByFee`, `chargeCount`,
  `productCount`, the `GLCodeUsage` query), so `AdminFinances` shows "Used by …" on a code in use and a
  **Delete** (click twice) on one that is not. Since migration `0156_soft_delete_config`, `DELETE /admin/gl-codes/{id}` sets `removed_at` instead of removing the row, and `GLCodeUsage` ignores archived permit types and products. Partial unique index `gl_codes_tenant_id_code_key` (`WHERE removed_at IS NULL`) lets staff reuse archived codes. `GET /admin/gl-codes?archived=true` lists archived entries, and `POST /admin/gl-codes/{id}/restore` (`{code?}`) restores an entry with a 400 `code` field error on conflict (`RestoreConflictDialog` in `AdminFinances.tsx`). `ListAllGLCodes` keeps descriptions for historical accounting reports. Test: `api/gl_code_delete_e2e_test.go`, `api/soft_delete_config_e2e_test.go`. A permit-type
  create/update with an unknown/cross-tenant `glCodeId` → 400 (`ErrGLCodeUnknown`;
  RLS-scoped `GetGLCode` pre-check in the same tx).
- **The town's rule: every active product or service has a real GL code. GL codes are
  internal, and residents never see them.** One pure test decides "real":
  **`billing.GLCodeUsable(code, active)`** — the registry entry is active AND its code is
  not the 0061 placeholder `UNASSIGNED` (any case). The web mirror is `lib/glCode.ts`
  (`glCodeUsable`). The rule applies in five places:
  - **Permit types.** A create or update that leaves a type `active=true` with an unusable
    GL code → **400** `ErrorResponse` field `glCodeId`, "Choose a GL code before making this
    permit type active." (`permits.ErrGLCodeNotUsable`). When the type was ALREADY active
    before the save, the message is "This active permit type needs a real GL code. Choose
    one, or turn Active off." (`permits.ErrActiveTypeNeedsGLCode`; `Update` reads the prior
    state first). The HTTP PUT leaves the stored `active` unchanged when the body omits it
    (create still defaults it to `true`); the builder always sends it. The service checks the RESULTING
    row after the write, in the same tx (`requireUsableGLCode` → `GetPermitTypeGLState`,
    which reads the GL code `FOR SHARE`), so a refusal rolls the write back. An inactive
    type may keep any existing GL code; deactivating is always allowed. The built-in mooring
    type follows the same rule.
  - **Deactivating a GL code.** `PUT /admin/gl-codes/{id} {active:false}` → **409**
    `ErrorResponse` field `active` when a permit type that uses it is active, OR has an
    active permit (a renewal charges the code, even on an inactive type) OR an open
    application (`submitted`, `under_review`, `awaiting_applicant`, `approved`, `proposed`,
    `waitlisted`, `offered` — a grant charges it): "Used by Kayak Rack (12 active permits,
    3 open applications). Give it another GL code first." (`PermitTypeUsesOfGLCode`;
    `GLCodeTypeUse`). Or when an ACTIVE product books to it (a counter sale charges it;
    `ActiveProductsUsingGLCode`; an inactive product does not hold the code). The message
    labels each user with its kind: "Used by Ice (product) and Kayak Rack (permit type, 12
    active permits). Give it another GL code first." (`GLCodeTypeUse.Kind`). Or when the fee setting uses it while a payer may pay a
    fee (pass_through, or absorb with a cap — `payerMayPayFee`, the rule that makes the fee
    GL code required): "Used as the processing-fee GL code. Choose another fee GL code
    first." (`finance.GLCodeNeededError` / `GLCodeNeededMessage`, pure + tested). A code used
    only by inactive types with nothing open may go. A rename collision is also a 409, with
    a message (field `code`). `UNASSIGNED` is fully reserved: renaming a code to it, or
    creating it with the find-or-create POST (any case) → 400 field `code`, "UNASSIGNED is
    reserved." (`finance.GLCodeInputError`). Only migration 0061 made such entries. Delete keeps its stricter
    rule (nothing may use the code).
  - **Locking contract.** A deactivation locks the entry `FOR UPDATE` before its checks.
    Every write that points at or charges an entry reads it `FOR SHARE`: the permit-type
    write (`GetPermitTypeGLState`), the finance-settings save and each manual invoice line
    (`GetGLCodeForShare`). So no such write slips in between the check and the update.
  - **Finance settings.** A required fee GL code that is not usable → 400
    (`SettingsError`, field `convenienceFeeGlCodeId`).
  - **Manual invoice lines.** A line with an unusable GL code → 400 `ErrorResponse`, field
    `lines[<0-based index>].glCodeId`, "Line 2: 9500-OFF is not an active GL code. Choose
    another one." (`billing.ManualLineError`; nothing is written).
  - **Resident reads omit `glCode`.** `Charge.glCode` is optional in the contract.
    `chargeToAPI(c, withGLCode)` and `invoiceToAPI(…, forAdmin)` leave the field OUT (not
    `""`) for `GET /charges/mine`, `GET /invoices/mine`, `GET /invoices/{id}` and the charges
    on `GET /permits/view/{key}` when the viewer is not an admin (`IsAdminHere()`). Admin
    reads keep it. Existing permit types that were active on `UNASSIGNED` or on an inactive
    code stay active, but the next save refuses until the admin picks a real code.
  - **Web.** The permit-type builder disables **Active** with the hint "Choose a GL code
    first." until a usable code is chosen (Active can always be turned off). A NEW type turns
    Active on by itself when a usable code is chosen, until the admin sets it by hand (it
    reads the code the find-or-create returned, not the stale list entry). A new type saved
    inactive flashes "Saved as inactive: choose a GL code to put it on sale." (or "Saved as
    inactive." when its code is usable). The list shows a **"Needs a GL code"** badge on an
    active type whose code is unusable. [Section B of the finance checklist](../prod-launch-checklist.md#b-before-each-finance-change-enters-development) includes the query for these permit types. A 400
    on `glCodeId` shows under the GL code input. `AdminFinances` and `AdminInvoices` show the
    server's 409/400 message. Tests: `api/gl_code_active_rule_e2e_test.go`,
    `billing/glcode_test.go`, `finance/gl_code_usage_test.go`, web `AdminPermitTypes`,
    `AdminFinances`, `AdminInvoices`, `lib/glCode.test.ts`.
- **`finance_settings` (migration 0062; tenant-scoped, RLS forced, one row per tenant):**
  `convenience_fee_mode` (`absorb`|`pass_through`), `convenience_fee_percent_bp` (default
  290 = 2.9%), `convenience_fee_fixed_cents` (default 30), `convenience_fee_gl_code_id`
  (nullable FK). `GET/PUT /admin/finance-settings` (admin): GET returns the defaults when no
  row exists; PUT validates (bad enum / negatives / **`percentBp >= 10000`** → 400;
  **`pass_through` requires an existing registry `glCodeId`** → 400) and upserts, echoing
  the resolved fee GL text. The fee itself is charged at online checkout — slice 3.
  **Per-method fees + the contribution cap (migration 0073).** `finance_settings` also
  carries the bank (ACH) fee — `ach_fee_percent_bp` (default 80 = 0.8%),
  `ach_fee_fixed_cents` (0), `ach_fee_cap_cents` (500 = Stripe's $5.00 cap; 0 = no cap) —
  and **`contribution_cap_cents`**, the most the municipality covers per payment in
  `absorb` mode. **NULL = it covers the whole fee (the old absorb); 0 = it covers
  nothing. Never collapse them** (the web sends a blank input as null, "0" as 0).
  ONE rule serves both modes and both methods: pure **`finance.PayerFeeCents(method,
  subtotal, FeePolicy)`** (`fee.go`; `FinanceSettings.Policy()` builds the policy). The
  municipality contributes C (pass_through → 0; absorb with a cap → the cap; absorb with
  no cap → the payer pays 0), and the payer pays `T − S` for the smallest total T that
  nets the town at least `S − C` after Stripe's fee on T (card `ceil(T·r)+fixed`; bank
  the same, capped). A capped bank fee is flat and is NOT grossed up (a $5,000 ACH payment
  in pass-through carries exactly $5.00). `ConvenienceFeeCents` is the card, C = 0 case
  (a test pins them equal). The PUT is a full overwrite (absent `contributionCapCents` =
  null); validation returns `ErrorResponse` with the `field` (`SettingsError`), and a
  **fee GL code is required whenever the payer may pay a fee** — pass_through, or absorb
  with a cap. **Checkout prices every fee with this rule** (see "The payer chooses card or bank").
  On the $720.00 example (card 2.9% + $0.30, bank 0.8% capped $5.00, cap $10.00) the payer
  pays $0.00 for bank and **$11.52** for card — not the spec table's $11.82, which
  subtracts $10 from the fee on a larger total and overcharges by $0.30.
- **`tenant_stripe_accounts` (migration 0062 + Accounts v2 migration 0065; NON-RLS
  platform table, like `tenants`):** `tenant_id PK, stripe_account_id UNIQUE,
  card_payments_status, payouts_status, requirements_due, future_requirements_due,
  closed`. Capability states are `unknown|active|pending|restricted|unsupported`; `unknown`
  is the fail-closed local state for a missing include-dependent Stripe field. Requirement
  counts include only municipality-action items that can restrict the merchant's card or
  payout capability. The table is non-RLS because webhooks resolve connected account →
  tenant before tenant context exists. Only ever read via `store.Queries()`. Migration 0065
  is intentionally **greenfield-only** and refuses to run if an account mapping already
  exists: a v1 Express account's immutable dashboard/liability choices cannot be silently
  converted to this full-Dashboard v2 model. The companion tenant-scoped, RLS-forced
  `tenant_stripe_account_creation_intents` table freezes the municipality name and contact
  email before the external create call and is deleted once the account mapping commits.
  Intent reads/writes use short `WithTenantTx` transactions; the Stripe call never occurs
  inside a database transaction. An unresolved intent at least 30 days old fails closed for
  operator reconciliation because its API v2 idempotency key is no longer safe to reuse.
- **Bank (ACH) payments on the connected account (migration 0074, ACH plan Task 3).**
  The Accounts v2 merchant capability is **`ach_debit_payments`** (v1 name
  `us_bank_account_ach_payments`). `CreateAccount` requests it beside `card_payments`; an
  account made earlier gets it through **`POST /admin/finance/bank-payments`** (tenant
  admin): `PaymentProvider.RequestBankPayments` sends one Accounts v2 update that asks
  for the capability, then the endpoint refreshes and returns the `FinanceStatus`. Stripe
  treats a repeat request as a no-op, so the button is safe to press again. No
  connected account → **409** (`ErrNotConnected`); no Stripe keys → **503**. The action
  is logged (convention #11). `GetAccount` parses the capability with the same
  `normalizeCapabilityStatus` as cards into **`tenant_stripe_accounts.bank_payments_status`**
  (same vocabulary; default and missing field = `unknown`, fail closed; a closed account
  stores `restricted`). Every writer of the card status writes it too: the status
  refresh, the v2 webhook refresh (`UpdateStripeAccountStatus`) and `CloseStripeAccount`.
  **The capability is not enough (migration 0075, found on staging 2026-09-30).** A
  full-Dashboard account OWNS its payment method settings; the platform's "payment methods
  for connected accounts" setting does not reach it. An account had `ach_debit_payments`
  active while its own default Payment Method Configuration (`is_default`, listed with
  `Stripe-Account`) had `us_bank_account` display value `off`. A bank session excludes
  every other method, so Stripe refused every bank Checkout with 400 "No valid payment
  method types". So **Enable bank payments ALSO switches the method on**:
  `StripeProvider.RequestBankPayments` requests the capability, then lists the account's
  configurations, picks the default one, and — only if the value is not `on` — updates it
  with `us_bank_account[display_preference][preference]=on` (both calls carry
  `Stripe-Account`; the platform key may do this). A failed update is returned to the
  admin (after the capability request). `GetAccount` reads the same setting on every
  status refresh and v2 webhook refresh into
  **`tenant_stripe_accounts.bank_method_enabled`** (bool, default false). A failed read is
  `false` (fail closed) and does NOT fail the refresh; a closed account stores false.
  Stripe sends no v2 event when a town changes this in its own Dashboard, so the change
  shows after the next status refresh (loading `/admin/finances`).
  **ONE rule, `CanAcceptBankPaymentsWith(bankStatus, methodEnabled, closed)`** = capability
  active AND method on AND not closed (payouts not required, as for cards). The checkout
  gate and payment-options both use it through `methodAvailable`. `FinanceStatus` carries
  `bankPaymentsStatus` + `bankMethodEnabled` + `canAcceptBankPayments`. **Bank status never
  changes `readiness`**: "ready" still means cards, and bank is an extra. The Finances page
  shows a "Bank payments (ACH)" line (active + method on → "Customers can pay by bank";
  active + method off → "approved, but turned off in the municipality's Stripe settings"
  with the **Enable bank payments** button; pending → "Stripe is reviewing"; restricted →
  "Stripe needs more information"; unknown → the **Enable bank payments** button).
  **A definitive Stripe refusal at checkout start is a 409, not a bare 500:**
  `StartInvoiceCheckout` fails the attempt, voids its fee, and returns
  `ErrCheckoutRejected` (wrapping Stripe's error); the handler logs `req=<id>` + Stripe's
  reason and answers "The harbor's Stripe account cannot take this payment method yet.
  Choose another method or contact the harbor office." **Operator
  step (not code):** the PLATFORM account must have "US bank account" turned on in its
  Stripe Dashboard (Settings → Payment methods), in each environment, or Stripe never
  activates the capability.
- **`internal/finance`:** `Service{store, provider}` + the **`PaymentProvider`** interface
  (`CreateAccount`/`RequestBankPayments`/`CreateAccountSession`/`GetAccount`/`CreateCheckoutSession`/
  `RetrieveCheckoutSession`/
  `ExpireCheckoutSession`/`CreateRefund`). Implementations: `StripeProvider`
  (stripe-go v87.0.0 through `stripe.NewClient`; API `2026-09-30.endive` since 2026-10-26; Accounts v2 plus Account Sessions/Checkout/
  Refunds v1) and **`FakeProvider`** — automated flows use the fake; provider contract
  tests target an in-process HTTP server, never Stripe.
- **Connect onboarding (the passthrough money flow — decision: direct charges, municipality
  = merchant of record):** admin `POST /admin/finance/connect` creates one **Accounts v2
  merchant** (`dashboard=full`, card payments requested, Stripe collects fees/losses,
  country US, municipality name + the **administrator-entered municipal contact email** +
  tenant metadata) and returns an embedded Account Session client secret plus the platform
  publishable key. **The contact email is supplied in the request body
  (`ConnectRequest.contactEmail`), never inferred from the signed-in admin** — it becomes the
  town's Stripe **sign-in identity**, is frozen onto the creation intent, and PierKeeper
  offers no way to change it afterward (Stripe also locks the field once it resolves to an
  existing Stripe user). Inferring it silently tied a town's payment account to whichever
  admin happened to click first. It is required **only while creating the account** (missing/
  malformed → **400**, `ErrContactEmailRequired`; validated by `validContactEmail` — one plain
  address, dotted domain, no display-name or multi-address form); once the account exists the
  body is ignored, so the embedded component's session-refresh POSTs an empty body.
  **NB the generated `openapi_types.Email` unmarshals via `mail.ParseAddress` and stores
  `m.Address`**, so an unparseable value 400s in the framework before the handler, and a
  display-name form (`Town <finance@town.gov>`) arrives already normalized to the bare
  address — the service's own display-name rejection only guards direct (non-HTTP) callers.
  The dotted-domain rule is the one that does real work over HTTP: `a@b` parses fine and
  would otherwise become a town's permanent sign-in identity. The web
  form (`ConnectForm` in `AdminFinances`) starts **empty by design** and tells the admin to use
  a shared municipal address rather than a personal one. Creation uses **`hm-connect-account:<attempt UUID>`** idempotency (migration 0067) plus the
  durable frozen creation intent, closing the provider-create/local-insert lost-response gap
  even if the municipality name or retrying admin changes. **The key identifies the ATTEMPT,
  not the municipality.** A retry reads the same intent row and sends the same key, so Stripe
  replays the first account instead of creating a second one; a NEW attempt (the intent is
  deleted on success and on disconnect) gets a new key, so Stripe creates a new account. A
  key fixed per municipality could not do both — after a disconnect, the same key carried a
  different email and Stripe answered `idempotency_error` ("Idempotency keys can only be
  reused with the same parameters they were first used with"), so the municipality could
  never connect again. Embedded onboarding collects eventually-due
  and future requirements, and the Account Session also enables the
  **`notification_banner`** component (features left at their defaults — these are
  full-Dashboard accounts where Stripe collects requirements, so Stripe user
  authentication stays enabled). `BankOnboarding` mounts the banner above
  `ConnectAccountOnboarding` on the SAME Connect instance, so Stripe's own
  "action required" prompts cost no extra Account Session — but **only when
  `showNotifications` is set** (the account is already connected). Stripe renders the
  banner ONLY for an account that has finished onboarding; during first-time setup it
  renders nothing and logs "The account has not been onboarded yet" on every query, so
  mounting it there is dead UI plus console noise. Connect.js refreshes expired Account Sessions via the authenticated
  endpoint; closing the component refreshes readiness and preserves Stripe authentication.
  AuthProvider retains Connect instances and logs them out on PierKeeper sign-out or
  an identity change detected by auth refresh, including already-closed components.
  Stripe-required authentication remains enabled and may open a popup.
  **`POST /admin/finance/disconnect`** removes the link between the municipality and its
  Stripe account, so an administrator who connected with the wrong contact email can start
  again. Without it the only repair is a manual change to the database, because the email
  is the Stripe sign-in identity, Stripe locks the field, and the account is created once.
  The Stripe account is NOT deleted; it stays at Stripe and a new connect creates a new
  account. Two guards return **409** (`ErrAccountInUse`): the account is live (card
  payments AND payouts are both `active`, and it is not closed), or the municipality has
  taken any payment (`CountPaymentsForTenant`, RLS-scoped). The action also deletes any
  creation intent, and it is logged (convention #11). Reconnecting works at any time,
  because each attempt carries its own idempotency key (see above). The web offers the action in every
  connected state — a municipality that cannot finish onboarding is the one that needs it. No recipient/
  transfers configuration is requested because payments are direct charges.
  `StartInvoiceCheckout` sets `payment_intent_data[application_fee_amount]` on the Checkout
  Session from `PlatformFeeCents(totalCents, tenant.TransactionFeeCents)` (#269, default
  `100` cents on the free tier, capped at the charge total, omitted when `0`). `GET
  /admin/finance/status` refreshes an include-complete v2 account snapshot best-effort and
  returns `{configured, connected, readiness, canAcceptPayments, cardPaymentsStatus,
  payoutsStatus, requirementsDue, futureRequirementsDue, closed}`. `readiness` drives admin
  action; **`canAcceptPayments` requires card payments active + not closed, NOT payouts.**
  Stripe enables the two capabilities independently and a newly verified account commonly
  sits at card `active` / payouts `restricted`; these are direct charges, so the money
  lands in the municipality's OWN Stripe balance and payouts only decide when Stripe
  sweeps it to the bank. Requiring both held a town up in a state Stripe considers normal.
  The Finances page warns whenever `canAcceptPayments && payoutsStatus !== "active"`, so
  nobody believes the takings are reaching the bank. A grace-period requirement can still
  ask for action without stopping checkout. **Order matters in `connectStatus`: `pending` is tested BEFORE `restricted`.**
  Stripe restricts a capability *while it works*, so a freshly onboarded account sits at
  card `restricted` + payouts `pending` + **0 requirements** — reporting that as
  `restricted` told the administrator to "review the Stripe setup for next steps" when
  there were none, and sent them looking for a form that did not exist. A due requirement
  still outranks both. `canAcceptPayments` is unaffected, so the reorder never lets a town
  take money early; it only changes what we ask of them. A genuine `restricted` with
  `requirementsDue === 0` offers no form either — it says to contact Stripe. The status also carries **`requirements`** — WHAT Stripe still needs, taken from
  each `V2CoreAccountRequirementsEntry`'s `description` plus its `errors[].description`
  (Stripe's own human-readable reason). The Finances page shows them under "Stripe still
  needs N things from the municipality", translated into plain words by
  **`web/src/lib/stripeRequirements.ts`** (`friendlyRequirements`, pure + unit-tested).
  **Accounts v2 codes do NOT match Accounts v1 names** — v2 sends
  `person.date_of_birth.day` where v1 sent `individual.dob.day` — so the table was built
  from a real municipality account, not from memory. It also **collapses codes into human
  tasks**: a birth date arrives as three codes (day, month, year) and a terms acceptance as
  two (date, ip), but a person does one thing each. An unknown code still renders as a
  sentence, never a dotted path. The reader is a treasurer, not an engineer. Counting the entries and discarding the text left an administrator whose
  embedded onboarding stalls with a number and a Continue button that does nothing, and
  **we cannot read the validation error inside Stripe's iframe** — the account-level
  requirement is the same information from the other side. Present only after a live
  refresh; the stored snapshot keeps counts, not text.
- **Two Stripe event destinations, two signing secrets:** `POST /api/v1/webhooks/stripe`
  verifies `STRIPE_WEBHOOK_SECRET` and receives v1 Checkout/refund snapshots scoped to
  **Connected accounts**. `POST /api/v1/webhooks/stripe-v2` verifies
  `STRIPE_V2_WEBHOOK_SECRET`, parses Accounts v2 thin notifications with
  `Client.ParseEventNotification`, and is scoped to **Your account**. Subscribe the v2
  destination to merchant capability/configuration, requirements/future-requirements,
  account-updated, and account-closed events. Recognized changes retrieve one authoritative
  include-complete Account while preserving the notification's Stripe context; closure is
  terminal and recorded directly. Unknown signed events/accounts are
  200-acked; storage/provider failures return 500 for retry. Never feed a thin notification
  to the v1 snapshot parser.
- **Config:** `STRIPE_PUBLISHABLE_KEY`, `STRIPE_SECRET_KEY`, `STRIPE_WEBHOOK_SECRET`, and
  `STRIPE_V2_WEBHOOK_SECRET` are environment-specific. Either API key empty ⇒ payment features
  report not configured and offline flows still work. Empty signing secret makes only its
  webhook return 503; bad signatures return 401. Never share test/live keys or destination
  secrets between staging and production.
- **Rotating the Stripe secrets (runbook).** All four are read **at boot**
  (`cmd/server/main.go` builds the provider from config), so a Railway variable change needs a
  redeploy — setting the variable triggers one. Do these one at a time and verify between.
  **Every step is per-environment: production and staging have their own values, and a
  rotation in one must never touch the other.**
  - **`STRIPE_SECRET_KEY`**. Check the [restricted Stripe key permissions](#restricted-stripe-key-permissions). Prefer **Roll key** on the existing key
    (it keeps the permissions; set the old key to expire in 1 hour) → set the variable →
    wait for the deploy → check `/admin/finances` still reports the account's status. If
    you create a new key instead, revoke the old one only after the deploy. Revoking first breaks Connect status, checkout and
    refunds until the deploy lands. A wrong or empty key degrades rather than breaks: payment
    features report not configured and offline settlement still works.
  - **`STRIPE_PUBLISHABLE_KEY`** is not secret; it only ever changes to stay MATCHED to the
    secret key's account and mode. A mismatch fails in the browser, not the server, so it
    shows up as Stripe.js refusing to mount rather than as a server error.
  - **`STRIPE_WEBHOOK_SECRET` (v1, Connected accounts).** Stripe supports a zero-downtime
    roll and we can use it: Workbench → Webhooks → the endpoint → ⋯ → **Roll secret**, and
    choose to **delay the old secret's expiry by up to 24 hours**. During the overlap Stripe
    signs each delivery with BOTH secrets, one `v1=` signature per secret in the same
    `Stripe-Signature` header, and `webhook.ConstructEventWithOptions` checks EVERY `v1`
    signature against our single secret — so old and new both verify while we switch.
    **Order: roll with a delay FIRST, then set the variable, then let the old expire.**
    Setting the variable first means every event 401s until the roll, and Stripe retries
    into a wall.
  - **`STRIPE_V2_WEBHOOK_SECRET` (v2, thin, Your account).** If the destination offers a
    secret roll, use it exactly as above. If it does not, create a SECOND destination on the
    same URL with the same events, set the variable, deploy, verify, then delete the old one.
    No event is lost, because the new destination delivers everything the old one does; the
    old one's deliveries simply 401 until it is removed. Duplicates are safe — ingestion is
    idempotent by design (see the settlement re-delivery and refund-lifecycle tests).
  - **Verify a rotation before walking away.** Send a correctly signed probe and expect
    **200**, and an unsigned one and expect **401** (a 503 means the variable is empty):
    build `t=<unix>.<raw body>`, HMAC-SHA256 it with the secret, and POST with
    `Stripe-Signature: t=<unix>,v1=<hex>`. An unknown account or id is fine — the handler
    200-acks it deliberately so Stripe does not retry-storm. Failures are visible as
    `api: req=… POST /api/v1/webhooks/stripe -> 401` in the deploy logs (`logRefusals`).
- **Web — the Online payments card (`AdminFinances`, `statusLine`):** a **status pill** (Ready /
  Action needed / Checking / Payouts on hold / Stopped / Closed) + one summary sentence, then a
  **"Payment setup" checklist** (Card payments · Bank payments (ACH) · Payouts to the
  municipality's bank, each with its state; "Enable bank payments" is a small inline button on
  its row), then — ONLY while Stripe needs something (`action_required`, or `restricted` with
  requirements due) — **one task box with the page's one main button inside it, named after the
  task**: "Answer Stripe's question" when every item is a Stripe support inquiry
  (`inquiry.…` → "Answer a question from Stripe" in `stripeRequirements.ts`), else "Give Stripe
  the missing details". No main button in any other state (future requirements get a secondary
  "Review future Stripe requirements"). The "US bank account in the platform's Stripe Dashboard"
  note is an operator's concern and shows to a platform admin only.
- **Web:** **`/admin/finances`** ("Finances", Engine Room nav group) — Stripe connection status/CTA
  (Connect → embedded `BankOnboarding`; action-required/review/restricted/closed states; "Ready to
  accept payments"), the GL registry
  (inline add row, blur-to-save description, Active toggle), and the convenience-fee form
  (absorb vs pass-through; %/$ inputs stored as bp/cents; fee GL via the combobox). The
  shared **`GLCodeSelect`** (`web/src/ui/GLCodeSelect.tsx`) is the **find-or-create
  combobox** over the registry (type-to-filter; no exact active match → a `Create "X"` row
  that POSTs and selects; typing an inactive code exactly offers Create, and the upsert
  reactivates it). The **permit-type builder** uses it in place of the old free-text GL
  input (drafts carry `glCodeId`).
- **Tests:** migrations 0061/0062/0065 up/down (`migrate_gl_codes_test.go`,
  `migrate_finance_test.go`); the registry/settings/connect e2e (`finance_e2e_test.go`:
  find-or-create identity, rename propagation onto permit types, 409/404/400/403, settings
  defaults + validation + round-trip, connect-once + status refresh via the fake); the
  signed-payload webhook e2e (`stripe_webhook_e2e_test.go`: separate v1/v2 503/401/200,
  account refresh/closure/retry + payment ingest) and provider contract tests
  (`stripe_v2_test.go`: create/Account Session payload, idempotency, includes, capability/requirement
  parsing; `stripe_v1_contract_test.go`: connected-account Checkout/expire/refund wire
  contracts); `finance/connect_test.go` (nil provider, readiness table, lost account-create
  response); web `AdminFinances.test.tsx` + the updated `AdminPermitTypes.test.tsx`.

### Restricted Stripe key permissions

Staging and production use separate restricted keys for `STRIPE_SECRET_KEY`. Apply these settings to each key. Set all other permissions to **None**.

| Stripe Dashboard column | Resource | Access |
| --- | --- | --- |
| Permissions | Accounts (v2) | Write |
| Permissions | Account Sessions | Write |
| Connect permissions | Checkout Sessions | Write |
| Connect permissions | Charges and Refunds | Write |
| Connect permissions | PaymentIntents | Read |
| Connect permissions | Payment Method Configurations | Write |

## Online invoice payment (finance slice 3a, built; `internal/finance`)

A boater pays an outstanding invoice by card through **Stripe Payment Element inside the invoice page**, with Checkout Sessions
on the municipality's own connected account (a *direct charge*: the town is merchant of record,
its balance pays the Stripe fee, funds settle to its bank — the platform never touches the
money). Migration 0063 shipped invoices/payments; **0064 hardens Checkout integrity** with
`payments.checkout_invoice_id`, the frozen provider request (the old nullable URL column is unused),
one-pending-session/unique-intent indexes, tenant/holder/invoice composite FKs, and the
pending-Checkout charge-mutation guard. It refuses to migrate when one holder has multiple
ambiguous legacy pending sessions; reconcile/expire those at Stripe first.
Instant purchase (Slice 3b) and pay-at-apply (`SetupIntent`) are future work (`permit_types.instant_purchase` was omitted from 0061 until Slice 3b adds `pending_payment` applications).
When Slice 3b adds `pending_payment`, `permitTypeFull` and `UnitHasActivePermit` must count `pending_payment` applications alongside active permits so a slot is not double-sold during checkout, and auto-grant runs with a `system` actor.

- **`PaymentProvider` grew three methods** — `CreateCheckoutSession`,
  `ExpireCheckoutSession`, `CreateRefund` — implemented by `StripeProvider` (stripe-go
  v87 `V1CheckoutSessions.Create/Expire` and `V1Refunds.Create`; every call carries ctx,
  sets `params.SetStripeAccount(acct)`, and Session creation sets a durable local-attempt
  idempotency key) and by
  `FakeProvider`, which records sessions/refunds so **every automated test drives the full
  money loop without Stripe**.
- **Who can pay:** the invoice's **holder only** (an HM records offline payments instead).
  Unknown invoice or not yours → **404**, the no-leak rule. Payable iff `status='open'`,
  `balanceCents > 0`, and the municipality can accept cards — surfaced as
  **`Invoice.payable`** so the web shows the button without a second round-trip.
  **"Can accept cards" is ONE rule, stated once, in `finance.CanAcceptPaymentsWith(
  cardPaymentsStatus, closed)`:** card payments active AND the account not closed.
  **Payouts are NOT required** (see the Connect section). `Account.CanAcceptPayments()`
  delegates to it, the status read uses that, and the Checkout gate calls the predicate
  directly on its database row. They were once two hand-written copies and they drifted —
  the status read dropped the payouts requirement while the Checkout gate kept it, so a
  municipality with card payments active and payouts restricted (the normal state for a
  freshly verified account) saw a Pay-online button that answered **409** on every click.
  `FakeProvider.SetFlags` sets both capabilities together, which is why no test caught it;
  `checkout_e2e_test.go` now drives a session with payouts explicitly `restricted`. **`Invoice.payments[]`** carries
  payment-scoped refund summaries (actual amount/method/status plus every covered invoice
  line); `Charge.paymentId` remains the line-level allocation source.
- **Convenience fee is a real invoice line.** In `pass_through` mode session creation raises
  ONE `convenience_fee` charge on the invoice (GL = the configured fee code, description
  "Card processing fee", **`payment_id` = that session's payment**) so the invoice always
  states what's being charged. Math is the pure `ConvenienceFeeCents`, and the fee is
  **GROSSED UP, not added**: Stripe charges its percentage on the total the payer pays, and
  that total includes the fee line, so `percent × subtotal` leaves the municipality short by
  a percentage of the fee itself ($0.15 on a $170 invoice at 2.9% + $0.30, and it grows with
  the amount). It solves `T = (subtotal + fixed) ÷ (1 − percent)` and returns `T − subtotal`,
  **rounding UP at the cent** so a rounding difference never leaves the municipality short
  (at worst the payer pays one cent more than Stripe charges). `fee_test.go` asserts the
  invariant directly — across a range of rates and amounts, the municipality nets at least
  the subtotal after Stripe's cut, and never more than a cent over. A rate of **100% or more
  cannot be recovered at all** (every cent added is taken again, so no finite total nets the
  subtotal): `SaveSettings` rejects `percentBp >= 10000` with 400, and the pure function
  falls back to the additive fee rather than divide by zero.
  **Restart safety:** invoice + owed lines are locked while pricing; the payment attempt,
  fee, original URLs/email/account, and UUID idempotency key commit before the Stripe call.
  A lost Stripe response or failed session-attachment commit is resumed with that same key,
  while an attached pending attempt retrieves its client secret from Stripe, so only one externally chargeable Session
  exists. Creation clears any terminal stale fee before pricing. Abandonment voids only the fee
  **belonging to that payment**.
  (This diverges from the spec's "fee raised at success time" — deliberately, so the
  invoice never lies about the amount.)
- **The payer chooses card or bank, and sees each fee first (ACH plan Task 4).**
  **`GET /invoices/{id}/payment-options?amountCents=`** (holder only; not yours → 404) returns
  one `PaymentOption` per method, card first: `{method: card|us_bank_account, available,
  unavailableReason?, feeCents, totalCents, settles: "immediately"|"in up to 4 business days"}`.
  It is read-only: it creates no attempt, no fee line, makes no Stripe call, and takes no
  row locks (`GetInvoiceForPaymentOptions`, `ListOwedLinesForAllocationRead`). A method
  whose fee is above zero but has no existing fee GL row is unavailable, the same rule as
  the checkout's `ErrFeeNotBookable`. `available`
  comes from the stored account row through the ONE rule per method
  (`CanAcceptPaymentsWith` / `CanAcceptBankPaymentsWith`; for bank that includes
  `bank_method_enabled`, the method being ON in the town's own Stripe settings — see the
  Connect "Bank (ACH) payments" bullet). `amountCents` omitted = the whole
  balance; a part amount is checked by the same `billing.PlanAllocation` rules and 400
  messages as the checkout (`paymentAmountError`). **`POST /invoices/{id}/checkout {method?,
  amountCents?}`** — `method` defaults to `card`, so every older caller keeps working. A bank
  choice when the account cannot take bank payments → **409** "This harbor cannot take bank
  payments yet." Every checkout 409 now carries an `ErrorResponse` message (`checkoutRefusal`).
  A definitive Stripe refusal to open the session (`ErrCheckoutRejected`) is a 409 too, with
  "The harbor's Stripe account cannot take this payment method yet…", never a bare 500.
  **Every fee is priced by `finance.PayerFeeCents(method, subtotal, settings.Policy())`**, in
  the options AND the checkout, so the page never states a fee the checkout would not charge.
  This changed ONE existing behaviour on purpose: absorb with a contribution cap now charges
  the payer the fee above the cap (absorb with no cap still charges nothing). A fee > 0 with
  no fee GL code is refused (**409**, `ErrFeeNotBookable`), never booked nowhere. The fee line
  reads "Card processing fee" or "Bank processing fee" (`feeDescription(method)`), and the
  attempt stores the method in `payments.method` (`card`/`us_bank_account`;
  `finance.MethodBank` is the Stripe name `us_bank_account`). **The session offers the chosen
  method only** — `allowedMethodsFor(method)` → `allowed_payment_method_types` (API
  2026-09-30.endive): card → `card`, `link`; bank → `us_bank_account`. Settlement still
  records what actually paid. **A different METHOD than the open attempt is a change, like a different amount:**
  the new request is checked first (availability, amount, fee GL), then the old session is
  expired and failed (its fee voided) and a new one opens. **Resume rebuilds the identical
  request** for both methods and both whole and part amounts: the part-payment fee line uses
  the STORED attempt's method, and the whole-balance rebuild reads the stored fee charge. The
  payment UUID is the Stripe idempotency key, so a different request under it would be
  refused; `FakeProvider` now refuses a reused key with different parameters too, so a test
  catches a drifting rebuild. Bank settlement is the next bullet. Tests:
  `checkout_e2e_test.go` section 15, `finance/exclusions_test.go`.
- **The bank (ACH) lifecycle (ACH plan Task 5).** The harbormaster's rules: a bank payment
  counts as PAID when the debit is authorized; if the bank later returns it, the permit stays
  issued, the fee is owed again on the same invoice, the holder and the harbormasters are
  emailed, and NOTHING is charged again automatically. Payment statuses:
  `pending → processing → succeeded`, or `processing → failed` (with `ach_failed_at`).
  - **Authorized:** a bank attempt (`method='us_bank_account'`) completes Checkout with
    `payment_status=unpaid`. `SettleCheckout(…, paymentStatus)` settles the LEDGER exactly as a
    paid session does (same amount/currency/owed-total checks, part-payments through
    `settlePartialTx`, fee line paid, lines carry method `us_bank_account`), but the gate is
    **`MarkPaymentProcessing`** (guarded `status='pending'`) instead of `MarkPaymentSucceeded`
    (`markSettledTx` picks one). A CARD attempt that completes unpaid still stays pending. The
    invoice reads paid, so no second payment can start while the debit clears.
    **Only an instantly verified account counts as paid:** a bank session sends
    `payment_method_options.us_bank_account.verification_method=instant`
    (`CheckoutRequest.BankVerificationMethod`, set by the pure `bankVerificationFor(method)`
    from the STORED method, so a resume rebuilds the identical request). Stripe's default
    falls back to microdeposits; that payer completes Checkout `unpaid` with the intent in
    `requires_action` and nothing authorized, which settlement would count as paid. When a
    bank attempt settles with a non-bank method (no longer possible with the allowlist, but
    kept as a guard), the server logs one line (`a bank attempt was paid by "link"`).
  - **Cleared:** a `paid` event (`async_payment_succeeded`) on a processing payment →
    **`MarkPaymentCleared`** (guarded `status='processing'`, sets `succeeded_at`); the ledger
    does not change (`clearBankPaymentTx` still checks the intent + amount). If the success
    arrives while the attempt is still `pending` (the completion was lost or comes later),
    it settles straight to succeeded by the normal paid path. **Clearing reconciles
    refunds:** a refund Stripe recorded while the debit was processing is stored but cannot
    apply (only a succeeded payment is refunded), so after `MarkPaymentCleared` changes the
    row, `SettleCheckout` runs `reconcileRefundCoverageTx` and, when it flips the payment to
    refunded, sends the refund email.
  - **Returned:** `async_payment_failed` → **`FailAsyncPayment`**, in TWO steps so the
    failure can never be lost. **Step 1 (durable, cannot be blocked):** its own tenant tx,
    **`MarkBankPaymentFailed`** (guarded `status='processing'`, sets `ach_failed_at`); the
    webhook then acks 200 for good. **Step 2, the reversal (`reverseBankFailure` in
    `finance/bank_failure.go`), its own tx, idempotent:** `LockBankFailureForReversal` locks
    the failed payment; **`ReowePaymentCharges`**
    puts every paid non-fee line of that payment back to `owed` (clears method/reference/
    paid_at, **keeps `payment_id`** — the link from the owed line to the failed payment that
    the queue flag reads; a later payment overwrites it). A line of a permit the harbormaster
    REVOKED meanwhile becomes `void` instead, because revoking clears what a permit owes;
    **`VoidPaidFeeChargeForPayment`** voids its processing fee; every invoice is re-derived.
    **A blocked reversal completes later, never lost.** If another online payment is pending
    on the invoice (`PaymentHasPendingCheckout`, or the `charges_no_active_checkout` trigger
    for a legacy attempt), its amount is fixed and the lines cannot change.
    `completeBankReversal` then expires each blocking attempt that HAS a session id at
    Stripe and fails it locally (`expireBlockingCheckouts` → `FailCheckout`, as the
    cancel-return does), and tries once more. An attempt with NO session id is never failed
    locally (Stripe may hold a session we do not know, and failing it could lose a real
    payment); it is left to finish. Still blocked → it logs and returns; the webhook still
    acks. **`SweepBankFailures`** (every 10 minutes in `cmd/server/main.go`, per tenant)
    lists `ListUnreversedBankFailures` (`status='failed' AND ach_failed_at IS NOT NULL` with
    a still-`paid` line) and runs `completeBankReversal` on each. A re-delivered failure
    event runs it too. On a still-`pending` attempt it does what it always did (fail + void
    the fee; nothing was paid).
    `checkout.session.expired` still calls `FailCheckout` (pending only).
  - **Emails, after the commit, once:** `finance.Service.SetBankFailureNotifier` (wired in
    `main.go` and `setupMapAPI` to `applications.Service.SendBankPaymentFailedEmails`) fires
    only when THIS reversal re-owed lines (`ReowePaymentCharges` rows > 0), never on the
    status flip, so the webhook, its re-deliveries and the sweep email once between them. The holder gets a tracked email (kind
    `payment_failed`, "Your bank payment did not go through — <town>", "View invoice"
    button via `tenantHost`); the active harbormasters get an untracked notice ("A bank
    payment failed"). Copy is pure in `bank_failure_email.go` (`bankFailedHolderBody`,
    `bankFailedAdminLine`); when nothing is owed again (the permit was revoked) the copy
    says so instead of "your permit stays active", and an invoice with no permit line (a
    manual or waitlist invoice) names no permit at all. **The permit is never revoked by any of this.**
  - **Refunds wait:** a `processing` payment cannot be refunded (Stripe cannot refund an
    uncleared debit). `RefundPayment`, `PermitsForRefund` and `PaymentsForPermitRefund` return
    **`ErrPaymentClearing`** → 409 "Wait until the bank payment clears before refunding it."
    on both `/admin/payments/{id}/refund` (whose 409 now carries an `ErrorResponse` message
    for every refusal) and the permit refund/revoke-and-refund endpoints.
    `ListRefundablePaymentsForPermit` lists processing payments too, so the permit refund
    refuses them instead of skipping them.
  - **What paid:** `StripeProvider.PaymentCard` reads `payment_method_details.us_bank_account`
    (brand `us_bank_account`, the account's last four); `FakeProvider.SetBankPayment` fakes it.
    The details are recorded after the processing settlement too, and the startup fill is
    `ListOnlinePaymentsMissingDetails` (processing, succeeded or refunded online payments).
  - `CheckoutStatus.status` gained `processing`; the payment result then says "Bank payment
    received. $X." + "It clears in up to 4 business days." and polling stops. **Never write
    "You do not need to pay again."**: after a part-payment, money is still due.
  - **Shown honestly everywhere (Task 6):** an owed line whose `payment_id` names a payment
    with `ach_failed_at` is the queue's "Payment failed: follow up or cancel" signal (see the
    console). `Invoice.payments[]` (`ListPaymentCoverage`) lists `processing` and failed bank
    payments too, with `createdAt` + `achFailedAt` (`InvoicePayment.status` enum gained
    `processing`/`failed`; a failed one's `charges` are the lines still linked to it, or none
    once a later payment took them). `InvoicePage` shows "Bank payment clearing — started
    <date>. Usually up to 4 business days."; the HM payments
    list (`InvoiceRow`, `paymentStateSuffix`) reads "$X by Bank •••• 6789 · clearing" /
    "· failed <date>". The refund action is offered only on `succeeded` payments, and the
    refund 409 shows the server's message. The charge lists read the paying card/bank only
    for a `paid`/`refunded` line (the JOIN condition), so a re-owed line never names the
    failed account.
    Tests: `checkout_e2e_test.go` section 16 (whole balance, re-deliveries, refund refusal,
    clearing, the failure after appearing paid, pay-again, part-payment failure, failure
    before completion, 16e a failure blocked by a checkout for the rest that the sweep
    completes, 16f a blocking session expired at once, 16g a refund recorded while clearing),
    `bank_failure_email_test.go`, the bank case of `TestStripePaymentCardContract`, the
    bank-session verification in `TestStripeV1CheckoutAndRefundContracts` and
    `TestCheckoutRequestBankVerification`.
- **The channel says HOW a payment arrived; the method says only the instrument.**
  `payments.channel` (`online|offline`, migration 0071) says HOW a payment arrived; `method`
  says only the instrument (`card|us_bank_account|cash|check|other`). Every query and guard
  that means "the online Stripe attempt" (the one-pending-attempt index, the pending-checkout
  charge guard, the pending lookups, the refund routing) tests `channel='online'`, never
  `method='card'`. `method='card'` once meant both, and a bank debit is an online attempt
  that is not a card. The online attempt is created by `CreatePendingOnlinePayment`, which
  takes the method; settlement writes the payment's own method onto the lines it pays
  (`MarkPaymentChargesPaid`, `MarkPaymentFeePaid`, `AllocatePaymentTx`). Display code
  (`activity.go`, `refund_email.go`) still tests `method == "card"`, because there it means
  the instrument. 0071 also adds the `processing` status and `ach_failed_at` for
  bank settlement. Its
  down migration refuses while a `us_bank_account` or `processing` row exists.
  Post-settlement ACH returns that arrive as Stripe disputes are deferred (log and handle manually).
  Pay-at-apply (`SetupIntent`, `saved_payment_methods`, off-session charge at grant) remains future work (spec: `docs/superpowers/specs/2026-09-28-payment-methods-and-activity-design.md`, Slice 3).
  **Migration 0072 adds a `BEFORE INSERT OR UPDATE OF method, channel` trigger
  (`payments_channel_from_method()`) that sets the channel from the method** (`card` or
  `us_bank_account` → online, otherwise offline).
- **Settled allocation remains charge-based** (`charges.payment_id`), so a future cart payment
  can still span invoices. `payments.checkout_invoice_id` is deliberately narrower: it links
  the current single-invoice payment attempt while pending. Session metadata remains a
  pre-0064 compatibility check; cancellation resolves the exact `(invoice, holder)` attempt,
  never the holder's newest payment.
- **Idempotency + frozen pricing:** session id, pending invoice, and payment intent have DB
  uniqueness backstops. Provider creation is two-phase: a durable attempt commits first,
  Stripe is called outside the DB transaction with `hm-checkout-session:<payment UUID>`, and
  a second short transaction attaches the returned Session. Definitive provider rejection
  fails the attempt + voids its fee immediately; an ambiguous transport/5xx result remains
  resumable, and signed `metadata.paymentId` lets a terminal webhook bind the Session even
  if the browser never retries. Settlement verifies
  `payment_status=paid` (or `unpaid` on a bank attempt, which settles as processing), USD, Stripe total = stored amount = the current locked owed-line
  total, and the affected row count before commit. While pending, offline payment, void,
  withdrawal/rejection cleanup, and permit revocation roll back with 409; the guard also
  freezes a legacy pending holder's lines until reconciliation. Cancellation records failure
  only after Stripe confirms expiration.
- **Webhook** (`/api/v1/webhooks/stripe`) handles —
  `checkout.session.completed`/`async_payment_succeeded` → `SettleCheckout` with the session's
  `payment_status` (paid → settle; a bank attempt completing unpaid → processing; a paid
  event on a processing payment → cleared), `async_payment_failed` → `FailAsyncPayment`
  (pending → fail + fee void; processing → the bank reversal above),
  `checkout.session.expired` → fail + fee void,
  and `refund.created`/`refund.updated`/`refund.failed` → persist the authoritative refund
  lifecycle. `charge.refunded` remains a compatibility snapshot and only forwards embedded
  identified refund objects; it never invents successful coverage. Each
  resolves the tenant from `event.Account` via the non-RLS `GetTenantForStripeAccount`
  (its first consumer); unknown account/session → 200 ack, account-lookup or persistence
  failure → 500 so Stripe retries. Checkout never sends `payment_method_types`
  (removed in API 2026-09-30.endive: a 400). It names the methods a session may offer with
  endive's **`allowed_payment_method_types`** — `allowedMethodsFor(method)` in
  `internal/finance/checkout.go`: a card session allows `card` and `link` (Link pays with a
  saved card and settles like one), a bank session allows `us_bank_account` only. Every other
  method stays out because of (1) **settlement** (the ledger knows card and bank only; another
  delayed method would leave it wrong) and (2) **cost** (the fee line is priced for the chosen
  method before the session opens). The list is CLOSED: a method a municipality turns on in
  its own Stripe Dashboard never appears in our sessions. (Before endive this was an open
  `excluded_payment_method_types` denylist, which a new Dashboard method slipped past.)
  A card attempt's unpaid completion remains pending. Every Session carries a stable
  **`integration_identifier`** (`harbor-invoice-…`, required on API 2026-03-25.dahlia+)
  so the Stripe Dashboard can group this integration's sessions; the 8-letter suffix is
  a one-time tag, never regenerated. Stripe does not guarantee event order, so processing is keyed
  by immutable refund id and recomputes cumulative successful coverage on every transition.
- **The admin refund action is whole-payment, full-amount.** Card refunds first commit an
  RLS-scoped `payment_refunds` attempt, then call Stripe outside the DB transaction with the
  attempt UUID as a stable v1 idempotency key. Definitive rejection releases the attempt;
  ambiguous transport/5xx results remain resumable with the same key and fail closed after
  24 hours. The paid ledger flips only after authoritative successful coverage equals the
  payment amount. Dashboard partial components are persisted and surfaced as partial but do
  not alter the paid ledger until cumulatively full; a later failed/canceled component
  recomputes coverage so a stale failure cannot undo a different successful full refund.
  Offline (cash/check/other) refunds remain record-keeping only. Every affected invoice is
  re-derived from its lines. **A refund NEVER revokes a permit** — that stays an explicit HM
  action.
- **A full refund emails the holder, once.** `finance.Service` reports the guarded
  `succeeded → refunded` flip (`applyRefundTx` returns whether THIS call made it) to an
  injected notifier (`SetRefundNotifier`, wired in `main.go` and in the e2e environment to
  `applications.Service.SendRefundEmail`) AFTER the transaction commits. The flip is the only
  trigger. A pending, `requires_action`, failed, canceled or partial refund sends nothing. A
  re-delivered webhook updates 0 rows and sends nothing. A ledger that was restored after a
  failed refund and then refunded again sends again, which is correct. Offline refunds email
  too. If the notifier fails, nothing re-sends it: the ledger is the record. The email reads
  the payment with `GetPaymentForRefundEmail`, which requires `status='refunded'`, so a
  refund-failed webhook that restores the ledger between the commit and the read makes the
  sender say nothing. The link host is the tenant's primary domain (`tenantHost` →
  `GetTenantPrimaryHost`), not the request: a dashboard refund arrives through the webhook
  with no tenant host. No domain ⇒ no button. Kind `refund`, tracked. Copy lives in
  `refund_email.go` (`refundEmailLines`, pure); the e2e counts `email_messages` rows through
  the whole card lifecycle and the offline path (`checkout_e2e_test.go`,
  `permit_activity_e2e_test.go`). **The refund is a drop-down menu, not a confirm dialog** (`RefundMenu` in
  `invoice/InvoiceAdminActions.tsx`, wording in the pure `refundMenuText`). It states the amount, every line
  the payment covered, and what happens to the money for THAT method (card → "Stripe returns
  $X to the card that paid"; offline → "This records the refund only. No money moves by
  itself: the office must return $X"), then asks whether the permit continues:
  - **Refund and cancel the permit** → `POST /admin/payments/{id}/refund {cancelPermit: true}`.
    The handler first checks the payment can be refunded (`finance.PermitsForRefund`: 404/409/
    503 BEFORE anything changes), revokes every permit the payment paid for, THEN refunds. The
    fee lines stay refunded and nothing is owed.
  - **Refund only** → `{cancelPermit: false}` (also the default with no body). The permit stays
    active and, once the refund is complete, **its fee goes back on the same invoice as owed**,
    so the holder or the harbormaster can pay it again by any method.
  **The re-owe rule lives where the ledger flips** (`applyRefundTx` →
  `ReraiseRefundedPermitFees`): every refunded permit-fee line of a still-ACTIVE permit gets a
  new owed copy on the same invoice, linked by **`charges.reraised_from`** (migration 0068). The
  card processing fee is never re-raised (a new payment prices its own), and a line with no
  permit (a manual invoice) stays refunded. Because the rule is at the flip, a refund issued
  from the Stripe dashboard follows it too. "Refund and cancel" works by revoking first. If
  Stripe later moves the refund to failed, `restoreRefundTx` voids the re-raised owed lines
  (`VoidReraisedChargesForPayment`) so the fee is not owed twice; a re-raised line already paid
  again stays paid. The refund email adds "Your permit stays active, so its fee of $X is due
  again." when it re-owed something (`SumReraisedOwedForPayment`). Tests: `checkout_e2e_test.go`
  (refund-only reopens the invoice, a failed refund voids the re-owed line, refund-and-cancel
  revokes and leaves nothing owed, a refused refund-and-cancel revokes nothing),
  `permit_activity_e2e_test.go` (the due-again email line), `AdminInvoices.test.tsx`.
- **Endpoints:** boater `GET /invoices/{id}/payment-options?amountCents=` (card + bank, each
  with its fee), `POST /invoices/{id}/checkout {method?, amountCents?}` (→ `{clientSecret, publishableKey, accountId, sessionId}`; 409 with a message when
  nothing owed / the town can't take the chosen method / no fee GL code), `GET /checkout/status?session=` (holder-scoped
  poll, no PII), `POST /checkout/cancel {invoiceId}`; admin `POST /admin/payments/{id}/refund`
  (404 unknown / 409 not refundable / 503 unconfigured). Note `ErrNotConfigured` maps to
  **409** on the per-invoice action but **503** on `ConnectFinance` — both intentional.
- **Web — ONE payment panel, paid in place:** the whole pay flow below lives in
  **`web/src/invoice/InvoicePayPanel.tsx`** (`invoiceId`, optional `invoice`, `returnTo`,
  `onChanged`), used by the invoice page, a permit's card on **My permits** (the card's **Make payment**
  button opens it inside the card; the amount due is on the card's badge; "Close payment" folds it; "Open the full invoice" links out),
  and the permit page's **Cost** section (one panel per invoice with money owed, under the
  charges). Paying part is not hidden behind a link: the panel shows **"Pay it all"** and **"Or
  pay part of it"** side by side. The panel stays open after a payment settles so the result
  stays on screen; it reads the invoice again and calls `onChanged` (the caller reloads) and
  `actionItemsChanged()` (the bell). Never write a second payment flow.
- **Web:** **Pay online** (or "Pay this amount online" for a part amount) first opens
  **`PaymentMethodChooser`** (`web/src/ui/PaymentMethodChooser.tsx`). It fetches
  `GET /invoices/{id}/payment-options` for the amount being paid (the whole balance, or the
  part amount with `amountCents`, fetched again when the payer changes it) and lists card and
  bank, each with the SERVER's fee, timing and total ("Pay by bank — $0.00 fee · clears in up
  to 4 business days", "Total $400.00"). The page never calculates a fee. An unavailable method
  is a disabled radio with its `unavailableReason`; when only one is available it is
  pre-selected, but the payer still sees its fee before paying. "Continue to payment" POSTs
  checkout with `{method, amountCents?}` and then `InvoicePage` opens **`InvoicePayment`**.
  **Change payment method** closes the form and reopens the chooser; a new choice POSTs again
  and the server restarts the attempt. Test: `invoice/InvoicePage.test.tsx`.
  `CheckoutElementsProvider` initializes Stripe.js on the connected account with `ui_mode=elements`;
  the form displays authoritative line items and the fee-inclusive total and calls
  `checkout.confirm({redirect: "if_required"})`. **A payment that finishes in the page stays
  on the invoice:** `InvoicePayment` calls `onDone(sessionId)` (and `onCancel`, which posts
  `POST /checkout/cancel` from the invoice and closes the form; a failure flashes the server
  message). `InvoicePage` then shows a persistent, dismissible `role="status"` result notice
  (× Dismiss; convention #14) and quietly reloads the invoice, so the payment and the
  remaining balance show at once. The result comes from the shared
  **`web/src/lib/useCheckoutStatus.ts`** (polls `GET /checkout/status`, 1.5 s, up to 20 times)
  and the shared words from **`web/src/ui/CheckoutResult.tsx`**: "Bank payment received. $X."
  + "It clears in up to 4 business days." / "Payment received. $X." / "Payment submitted.
  Your invoice updates when it clears." (poll window ran out) / "That payment didn't
  complete. Nothing was charged." $X is `amountCents` (what was charged, fee included).
  **Where the payer came from:** links into `/invoices/:id` from the permit page (an owed
  fee's "Open the invoice to pay online") and My permits (`ChargeLines`, the balance banner)
  pass `state={{ from }}`; `InvoicePage` turns it into the back link ("Back to your permit").
  Before `confirm` (Stripe may leave the page for bank sign-in or 3D Secure), `InvoicePayment`
  saves `from` (else the invoice path) in `sessionStorage` `harbor.checkoutReturnTo`
  (`web/src/lib/checkoutReturn.ts`, try/catch, `safeNext`-checked), and clears it when the
  payment finishes in the page.
  Client secrets stay in React memory, never URLs, logs, browser storage, or the database.
  Authenticated credential responses use `Cache-Control: no-store`. The pay-by-mail copy
  stays visible; **`/checkout/return`** (`CheckoutReturn.tsx`, "Payment",
  `RequireAuth`) is the landing only for a payment that LEFT the app — it shows the same
  `CheckoutResult` words and a **Done** button that goes to the saved return path (else the
  invoice, else `/applications`) and clears it; it polls status every 1.5s up to ~30s, and on
  `?cancel=1&invoice=` posts the teardown and only claims cancellation after a successful
  response; the console Payments tab renders one **Refund** action per succeeded payment,
  with the true payment amount and every covered line in the confirmation.
  `Register` now honors `?next=` via the shared `web/src/auth/safeNext.ts` (extracted from
  `Login`), so a guard-driven detour survives the "create account" door.
- **Tests:** `finance/fee_test.go` (pure math); `api/checkout_e2e_test.go` — the full loop
  against the fake: connected-account session creation, absorb vs pass-through lines, the
  idempotent restart + lost-provider-response/browser-no-retry recovery, definitive provider
  rejection cleanup, locked-ledger/amount/payment-status guards, exact cancellation +
  provider-failure race, settlement re-delivery, concurrent offline-settlement rollback,
  card/partial/offline/multi-payment refunds,
  real admin-list refund summaries, and 404/403 scoping; web `CheckoutReturn.test.tsx`,
  `InvoicePage` pay-online cases, `AdminInvoices` refund case.

## Invoices (finance slice 2, built; `internal/billing` + `internal/applications`)

Invoices are the presentment layer over the charges ledger: **charges stay the atomic
money rows; an invoice's line items ARE its charges** (`charges.invoice_id`); the new
**`payments`** table records settlement events (slice 2 = offline cash/check/other,
status `succeeded`; card via Stripe Checkout is slice 3). Layering: **`billing` owns the
invoice/payment domain** (imports only db/gen — `CreateInvoiceTx` + `SyncInvoiceStatusTx`
are tx-scoped package funcs callers run inside their own `WithTenantTx`); **`applications`
owns the invoice EMAIL** (`SendInvoiceEmail` — it has the tracked-mail chokepoint) and now
takes a `*billing.Service` in `NewService`.

- **Migration 0063:** `invoices` (tenant-scoped RLS; `invoice_number` per-tenant monotonic
  MAX+1 with `UNIQUE(tenant_id, invoice_number)` backstop — the `application_number`
  pattern; status `open|paid|void|refunded`; `created_by_user_id` NULL = system) +
  `payments` (RLS; method `card|cash|check|other`, status `pending|succeeded|failed|
  refunded`, partial-unique `stripe_checkout_session_id`, `recorded_by`/`refunded_by`) +
  charges evolution (`invoice_id`, `payment_id`, `refunded_at`; kind CHECK += `manual`,
  `convenience_fee`; status CHECK += `refunded` — slice 3 writes those last two) + a
  **backfill** wrapping every pre-existing OWED un-invoiced charge into one open invoice
  per (tenant, holder). **Migration 0064** adds Checkout/invoice integrity, composite
  tenant+holder FKs (FK checks bypass RLS), and the RLS-forced `payment_refunds` lifecycle
  table with unique provider ids and one-live-admin-attempt enforcement. Slice 3b still needs
  its own migration for
  `permit_applications.status += pending_payment`.
- **Locked semantics:** reference = `"{issued_year}-{NNNN}"` (`billing.InvoiceReference`;
  display-only, UUID routes). Stored status derives from lines via the pure
  `invoiceStatusFor` (all-void → void; any owed → open; otherwise any paid → paid;
  otherwise refunded → refunded) applied by
  `SyncInvoiceStatusTx` after every line mutation — including the four VOID paths
  (revoke `VoidOwedChargesForPermit` + the waitlist-fee voids on withdraw/reject/
  decline-offer-leave; those queries are now `:many RETURNING invoice_id`).
  **A grant with a fee due sends ONE email, not two** (`sendGrantEmails` in
  `applications/grant_email.go`, used by the grant arm of `transition` and the freed-mooring
  accept): "Your {type} permit is granted — $X due", the invoice lines, the total due, how to pay,
  and ONE button, **"View your permit and pay"** → `/permits/{id}` (the permit page's Cost section
  takes the payment). Kind `status_granted`, recorded with the permit AND the invoice id. A holder
  with no password gets "Set your password and pay" (claim link, untracked). Nothing due → the
  plain granted email; a skipped part (`SkipStatusEmail`/`SkipInvoiceEmail`) is not merged in.
  The copy is the pure `grantedWithFeeBody`. **No email or page says "they'll mark it paid"**:
  paying at the office is stated plainly ("You can also pay by check or cash at the
  harbormaster's office.").
  **One lifecycle event → one invoice → one email:** grant (`transition`), renewal
  (`RenewPermit`, which gained a `host` param), waitlist join (`raiseWaitlistFee`, now
  returning the invoice id to both callers), and the freed-mooring accept each wrap their
  single charge via `invoiceForCharge` (`applications/invoices.go`) in-tx and post-commit
  send the invoice email (best-effort). $0 event → no charge → no invoice → no email.
- **Email:** kind `invoice`, `Track:true` (billing evidence in the email-activity audit),
  body = line paragraphs + "Total due" + pay-by-mail sentence, CTA **"View invoice"** →
  `/invoices/{id}`. `email_messages` has NO invoice FK — the audit row links via the first
  line's application/permit id (documented limitation).
- **Part-payments (migration 0069).** A payment can pay PART of an invoice — the typical case
  is a fisherman who gets the permit in January and pays through the season. The harbormaster
  records one with `record-payment {amountCents}`; a boater pays one online with
  `POST /invoices/{id}/checkout {amountCents}` (one "Part payment toward your balance" line
  plus the card fee priced on the part). Minimum $1.00; above the balance → 400 with a reason.
  **Every line stays wholly paid or wholly owed:** `billing.PlanAllocation` (pure) spreads the
  amount over the owed non-fee lines oldest first, and `AllocatePaymentTx` SPLITS the line it
  only partly covers — `InsertPaidPortion` adds the paid part as its own line on the payment,
  `ShrinkOwedCharge` leaves the rest owed. Refund, re-owe and restore therefore work unchanged
  on a part-payment. The payment records `applied_cents` (NULL = the whole balance, every older
  payment); **card settlement reads it and never infers a part-payment from a mismatch**
  (`settlePartialTx`: verify Stripe total = applied + fee and owed ≥ applied, mark the payment
  succeeded FIRST so the pending-checkout guard allows the split, allocate, mark the fee paid).
  Splits happen only at settlement, so an abandoned part-payment session changes no line. A
  session already open for the invoice is resumed as it is, whatever amount is asked for.
  **Guards (from a money-path review):** every payment path locks the INVOICE first, then its
  lines (`RecordInvoicePayment` takes `GetInvoiceForCheckout`; the per-charge paths call
  `lockChargeInvoice` before `GetChargeForPayment`, which is also `FOR UPDATE`). A part-payment
  changes a line's AMOUNT without changing the number of owed lines, so an unlocked read let a
  full payment record more money than it settled. A refund is refused (409) BEFORE Stripe is
  called when a card checkout is open on the invoice (`PaymentHasPendingCheckout`): the guard
  would otherwise refuse the ledger change after the money had gone back. A permit-level
  refund is refused when a payment also paid another permit (`PaymentCoversOtherPermit`) —
  refund that from the invoice. A part-payment may not leave less than $1.00 owed
  (`ErrRemainderTooSmall`), since no card can be charged a few cents. Asking checkout for a
  different amount than the open session expires that session and starts the new amount, but
  only after the new amount is checked. Known limits: a part-paid invoice cannot be voided
  whole (void its owed line instead); a new amount while an attempt is still UNATTACHED (an
  ambiguous Stripe error) waits for that attempt to resolve.
  **Nothing ever charges a boater without their action** (applying, paying, renewing, or a
  future card-on-file the harbormaster uses deliberately). A refund-only or a failed ACH payment
  puts the fee back as a balance owed — a bill, never a debit.
- **The card that paid (migration 0070).** `payments.card_brand` + `card_last4`. Stripe returns
  them only when asked, so after a checkout settles, `finance.recordPaymentCard` reads the payment
  intent's `latest_charge.payment_method_details` (`PaymentProvider.PaymentCard`, expand
  `latest_charge`, on the connected account) and stores them — AFTER the commit and best-effort:
  the payment is already correct, and a failed read is filled by `BackfillPaymentCards`, which
  `main.go` runs once at start (it also covers payments taken before 0070). A Link payment stores
  brand `link` and no digits. Charges (every charge list joins its payment) and invoice payments
  return `cardBrand`/`cardLast4`; the activity reads "Paid $50.00 by Visa •••• 4242" and "Returned
  to Visa •••• 4242". Web: `cardLabel`/`paymentMethodLabel` in `lib/format.ts` (mirrors Go
  `CardLabel`), used on the invoice lines, the permit page, My permits, the console's charges and
  invoice payments, and the refund menu ("Refund the $51.81 Visa •••• 4242 payment?").
- **Rules:** VOID requires zero paid lines (`ErrInvoiceHasPayments` → 409) and voids the
  owed lines; **invoice-level record-payment** (method cash/check/other) requires ≥1 owed
  line (`ErrNoOwedLines` → 409), mints ONE `payments` row (amount = owed total,
  `succeeded`), stamps every owed line paid (+`payment_id`) → invoice `paid` (+`paid_at`).
  The **per-charge** record-payment/void (existing endpoints) now also mint a
  single-charge payments row / sync the charge's invoice — unknown/settled charges stay
  the historical silent-204 no-op. Both offline settlement paths verify the guarded charge
  update count so a concurrent losing request rolls its new payment row back. Every competing
  mutation returns 409 while the invoice has a pending Checkout. Manual invoices
  (`kind='manual'` lines) first verify the
  holder through tenant-scoped RLS, then validate each
  line (description, amount > 0, registry `glCodeId` resolved under RLS → 400; an inactive
  or placeholder GL code → 400 field `lines[i].glCodeId`) and snapshot the GL code text.
  The holder's invoice and charge reads omit `glCode` (internal); admin reads keep it.
- **Endpoints:** boater `GET /invoices/mine` + `GET /invoices/{id}` (**holder-or-admin;
  anything else 404 — the permit-show no-leak rule**); admin `GET /admin/invoices`
  (`?status=`), `POST /admin/invoices` (manual, creates + emails),
  `POST /admin/invoices/{id}/{resend,void,record-payment}`. `Charge` DTO/schema gained
  nullable `invoiceId`.
- **Emailing invoices (migration 0077).** `email_messages.invoice_id` links each email to the
  invoice it delivered (0077 backfills older invoice emails by their "Invoice {ref} — " subject).
  ONE sender, **`applications.Service.SendInvoice(tid, invoiceID, host, note)`**
  (`SendInvoiceEmail` = no note, used by every lifecycle flow). The copy is the pure
  `invoiceEmailBody` (the harbormaster's note first, then the lines, the total due and how to
  pay). **The button opens the PERMIT page when the invoice is for a permit** (`invoicePayPath`:
  the first line's permit, else its application, which `/permits/{id}` also resolves) — "View your
  permit and pay", because the permit page shows the permit and takes its fee in its Cost section.
  Only a manual invoice with no permit opens `/invoices/{id}` ("View invoice"). A void invoice is
  refused (`ErrInvoiceVoid` → 409). **Stripe gets no `customer_email` when the payer has no email** (`StripeProvider.CreateCheckoutSession` sets it only when it is not empty; it never sends `receipt_email`; `stripe_no_email_test.go`). **A holder with no email address** (a person added with a
  phone only) gets nothing: `SendInvoice` returns `ErrNoRecipient`. The invoice stays open and
  staff see it. "Resend" answers 409 "This person has no email address, so the invoice cannot be
  sent."; "Send to every open invoice" and "Bill the accounts" count these invoices in
  `notEmailed`. **A holder with no password**
  (`memberUnclaimed`) gets "Set your password and pay" — a claim link that signs them in and
  opens the invoice — and that email is NOT tracked (single-use token), but it is recorded.
  The in-person welcome email is recorded too (kind `welcome`, with the permit and the
  invoice). Endpoints (admin): `POST /admin/invoices/{id}/resend {note?}` (204; note ≤ 2000 →
  else 400), **`POST /admin/invoices/send-open {note?, skipSentWithinDays=7}`** →
  `{sent, skipped}` (every open invoice with money due; one emailed inside the window is
  skipped so a second press does not email a person twice; 0 = send all), **`POST /admin/invoices/send-selected/preview`** and **`POST /admin/invoices/send-selected`** (issue #218: admin-only; accepts either `personIds` or `permitIds` inside `WithTenantTx`, `skipSentWithinDays=7`, `overrideResendWindow=false`, and optional `note`; deduplicates invoices shared by selected permits; preview returns eligible, unique-recipient, balance, exclusion, and resend-skip counts; send rechecks state and reports `sent`, `skipped`, `failed`, `notEmailed`, `excludedZeroBalance`, and `excludedVoided`), and
  `POST /admin/invoices {…, sendEmail=true, note?}` (false = create it, send it later). Reads:
  the admin `Invoice` carries **`lastEmailedAt`** (list + detail) and, on the detail read only,
  **`emails[]`** (`InvoiceEmail`: to, sent, tracked, delivered/opened/clicked/bounced). The
  holder's read carries neither. **Web:** `invoice/SendInvoice.tsx` — `SendInvoicePanel`
  ("Email invoice" in `InvoiceAdminActions`, so everywhere an invoice is managed: who it goes
  to, an optional note, Send, and "Sent before" with each email's state in words, `emailState`)
  + "Emailed {date}" / "Not emailed yet" beside it; `SendOpenInvoicesPanel` ("Email open
  invoices" on the Payments tab); the New invoice form has "Email it to them now" (default on)
  + a note. **`/console/invoices/send-selected`** (`invoice/SendSelectedInvoicesPage.tsx`,
  `RequireAdmin`, webui `routeTable` entry, issue `#239`) reviews selected invoices. Staff open it
  from desktop `Send invoices` selection in People (`AdminUsers.tsx`) and Permits
  (`AdminPermits.tsx`). Selection handoff and Cancel restoration use `web/src/lib/bulkSelection.ts`
  with `tenantSlug`-scoped router state and `sessionStorage`. Permits selection maps each row to its
  granted `permitId` and lists ungranted applications as excluded. When no granted permit is
  selected, the page skips the preview call and disables Send. The review page previews on load and
  invalidates the preview when resend options or rows change. Staff must complete two-step
  confirmation before calling `POST /admin/invoices/send-selected`. The result view shows all six
  delivery counts. Cancel restores directory selection with zero sends. Failure retry protects
  already-sent invoices by forcing a resend window when any invoice succeeded. Tests:
  `invoice_send_e2e_test.go`, `selected_invoice_send_e2e_test.go`, `migrate_email_invoice_test.go`,
  `TestInvoiceEmailBody`, `AdminInvoices.test.tsx`, `invoice/InvoicePage.test.tsx`,
  `invoice/SendSelectedInvoicesPage.test.tsx`, `lib/bulkSelection.test.ts`, `AdminUsers.test.tsx`,
  `AdminPermits.test.tsx`.
- **Web:** **`/invoices/:id`** (`invoice/InvoicePage.tsx`, "Invoice", `RequireAuth`; webui
  routeTable entry) — the branded invoice document (lines + `ChargeStatusBadge`, total,
  amber balance-due + pay-by-mail card, green settled, void note; exported
  `InvoiceStatusBadge`). `MyApplications`'s `ChargeLines` links a charge to its invoice
  first (`invoiceId` → `/invoices/{id}`). The console **Payments tab** renders
  **`InvoicesView`** (`pages/AdminInvoices.tsx`) above the charges: list + status filter,
  per-open-invoice Record payment (method+reference)/Void (confirm)/Resend, and the "New
  invoice" form (boater picker from `/admin/harbor/users`, memo, dynamic GL-coded lines
  via `GLCodeSelect`).
- **Tests:** migration 0063 up/down + backfill (`migrate_invoices_test.go`); pure
  reference/status unit tests (`billing/invoices_test.go`); the full lifecycle e2e
  (`invoices_e2e_test.go`: grant/renewal/waitlist auto-invoice + tracked email +
  `email_messages` row, 404 scoping, manual + validation, invoice payment → payments row →
  409 re-pay, void rules, resend, per-charge upgrade settling its invoice, decline-offer
  teardown); web `invoice/InvoicePage.test.tsx` + `AdminInvoices.test.tsx` + the MyApplications
  invoice-link case.

## Payments page — one view of everything a person owes (built; `web/src/payments/`)

A resident sees what they owe here in ONE place, whatever it is for: permit fees, counter
sales (ice, bait), waitlist fees, manual invoices. Every one of them is an invoice, so the
page is built on invoices; nothing new is stored.

- **`GET /me/account`** (`MyAccount`) also returns **`dueCents`** and **`openInvoiceCount`**:
  every owed line except an unbilled account purchase (`HolderDueTotals` in
  `queries/sales.sql`), the same rule as `GET /charges/mine` `balanceCents`. Unbilled account
  purchases stay apart (`unbilledCents`): they are not due until the harbormaster bills them.
- **The balance button** in the resident bar (`ResidentBar`, every width, beside the bell):
  "$42.00 due" (amber) when money is due, else "$10.00 on account" (slate) when only unbilled
  purchases exist, else no button (`balanceButton` in `payments/balanceText.ts`, pure +
  tested). It links to `/account/payments`. `nav/useMyBalance.ts` reads `/me/account` and
  reads again on navigation, on window focus and on `ACTION_ITEMS_CHANGED` (a payment sends
  it), like the bell.
- **`/account/payments`** ("Payments", `payments/MyPayments.tsx`, `RequireAuth`; in the
  account menu and the webui `routeTable`): the balance due and how many invoices carry it;
  **Due now** — each open invoice with a balance, oldest first, as a card with its owed lines
  (from `GET /charges/mine`, grouped by `invoiceId`), what is paid so far, a **"Pay $X"**
  button that opens the shared `InvoicePayPanel` in the card (card or bank, whole or part),
  and "View invoice". A card whose panel is open stays on the page after it is paid ("Paid ✓",
  "Done"), so the result stays in view. Then **On account** (the shared `MyAccountSection`,
  which now takes the page's `account`), then **Paid** (paid and refunded invoices, newest
  first, linked to `/invoices/:id`). The My permits balance banner links here ("See
  everything you owe →").
- Tests: the `/me/account` totals in `api/sales_e2e_test.go`, `payments/MyPayments.test.tsx`,
  `payments/balanceText.test.ts`, the balance button cases in `nav/AppLayout.test.tsx`.

## Accounting reports (built; `internal/billing/accounting.go`, `pages/AdminAccounting.tsx`)

The admin **Accounting** page (`/admin/accounting`, "Accounting", Work group) has two tabs
(`?tab=earned|owed`): **Revenue** and **Accounts receivable**. Both read the charges ledger LINE
by line, because the GL code is snapshotted on the line. Nothing is stored.

- **Revenue** — `GET /admin/accounting/earned?from=&to=&tz=` (admin; `from`/`to` are
  inclusive calendar days; `tz` is the IANA zone that sets the day boundaries, default UTC;
  reversed range or unknown zone → 400 `ErrorResponse`). A line counts as **collected on the
  day it was paid** (`status IN (paid, refunded)` by `paid_at`) and as **refunded on the day it
  was refunded** (`status='refunded'` by `refunded_at`). So a report for a closed month never
  changes when a later refund happens. Returns totals (collected, refunded, net, and
  `clearingCents` — bank payments still `processing`), `byGlCode`, `byMethod`, and every line.
  The web sends the viewer's time zone and offers This month / Last month / This year / Last
  year plus From/To inputs. `time/tzdata` is embedded, because the runtime image may lack
  zoneinfo.
- **Accounts receivable** — `GET /admin/accounting/owed` (admin): every `owed` line, aged from its
  invoice's `issued_at` (else the line's `created_at`): total, aging buckets (0–30, 31–60,
  61–90, over 90 days), `byGlCode`, `byHolder` (largest first; links to `/admin/users/{id}`),
  and every line (links to `/admin/invoices/{id}`).
- **CSV export** — "Download CSV" on each tab, built in the browser by the pure
  `lib/accounting.ts` (`earnedCsv`: payments positive, refunds negative; `owedCsv`). `csvCell`
  quotes and puts a `'` before a value that starts with `= + - @`, so a name a resident typed
  cannot run as a spreadsheet formula.
- **Known limit:** a PARTIAL dashboard refund does not flip a line (the ledger flips only on a
  full refund), so it is not in "Refunded" until the payment is refunded in full.
- Grouping is pure (`SummarizeEarned`, `SummarizeOwed`, `ReportRange`, unit-tested in
  `billing/accounting_test.go`). Queries: `queries/accounting.sql`. Tests:
  `api/accounting_e2e_test.go`, web `pages/AdminAccounting.test.tsx`, `lib/accounting.test.ts`.

## Billing — charges ledger / offline payments (Slice 3, built; `internal/billing`)

The money ledger: a per-tenant list of what each boater **owes/paid**. Offline-only (no
Stripe yet) — the HM lists charges and records a cash/check/other payment or voids a charge;
the boater sees their charges + outstanding balance.

- **Table** (tenant-scoped, RLS forced — migration 0027): `charges` (`id, tenant_id,
  holder_user_id, kind` [`permit_fee`/`waitlist_fee`], `permit_id?, application_id?,
  description, amount_cents int, gl_code, status` [`owed`/`paid`/`void`], `method, reference,
  paid_at?, recorded_by?, created_at`). Money is integer cents end-to-end. The same migration
  added `permit_types.waitlist_fee_cents`.
- **Lifecycle raising (B1, `internal/applications`):** granting a **priced** permit type
  raises one `owed` `permit_fee` (snapshotting the type's price + GL code; $0 type → none);
  auto-joining a waitlist with a `waitlist_fee_cents` raises one `owed` `waitlist_fee`; an
  application leaving the waitlist (withdraw/reject) **voids** its owed waitlist fee. All in
  the same `WithTenantTx` as the transition.
- **Service (B2, `internal/billing/service.go`):** `Service{store}` + `NewService(store)`; a
  `Charge` DTO. All methods run inside `store.WithTenantTx` (RLS): `List(tid, status*)`
  (`ListChargesForTenant`, nullable status filter), `ListMine(tid, holder)`
  (`ListChargesByHolder`), `RecordPayment(tid, id, method, reference, adminID)` — validates
  `method ∈ {cash,check,other}` (else `ErrInvalidMethod`→400), `RecordChargePayment` is guarded
  to `status='owed'` (re-recording a paid/void charge is a safe no-op) and stamps `recorded_by`;
  `Void(tid, id)` (`VoidCharge`, also `owed`-guarded).
- **Endpoints (B2):** admin (`auth.RequireAdmin`): `GET /admin/charges?status=…`,
  `POST /admin/charges/{id}/record-payment {method, reference?}` (204/400),
  `POST /admin/charges/{id}/void` (204). Boater (`RequireTenant`+`RequireAuth`):
  `GET /charges/mine` → `{ charges: [Charge], balanceCents }` (balance = Σ amountCents over
  `owed`), holder-scoped to the current user. Non-admin → 403 (gate: `charges_e2e_test.go`).
- **Web (C1 — built):** the boater's **balance + charges** section lives on
  `pages/MyApplications.tsx` (`GET /charges/mine`, fetched in parallel with permits/apps).
  A **Balance** card shows **Balance due: $X.XX** (amber when >0, else "You're all paid up —
  $0.00") over a list of charges — each row: `description` · `$amount` · a `ChargeStatusBadge`
  (owed=amber, paid=green, void=slate/strikethrough). `owed` rows show "Pay your harbormaster
  directly (check or cash)." (no online pay button — online is a future
  slice); `paid` rows show method/date; empty → "No charges." Cents→dollars via local `money()`.
- **Web (C2 — built):** a **Payments** section on the console Payments tab (`pages/AdminConsole.tsx`,
  `ChargesView`/`ChargeRow`) consumes the admin endpoints: a status filter (All/Owed/Paid/Void →
  `?status=`), each row showing `description` · `$amount` · `ChargeStatusBadge` (reused from
  `MyApplications`) · kind; `paid` rows show method/reference/date. Each **owed** charge has an
  inline **Record payment** control (method select cash/check/other + optional reference →
  `record-payment`) and a **Void** button, both refreshing on 204; empty → "No charges." Reachable
  from the harbor admin overlay (`Harbor.tsx`) via a **Payments** link (`/admin/applications#payments`).
  Also adds the **Waitlist fee** field to the permit-type builder (see "Configurable waitlist fee" above).
