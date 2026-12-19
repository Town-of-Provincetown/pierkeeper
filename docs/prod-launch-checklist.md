# Finance module — production launch checklist

Update this checklist in the same change as each finance feature. See [convention 12](../AGENTS.md#non-negotiable-conventions).

## Finance changes during Alpha

Use this checklist for finance software releases. Town staff can manage their own financial records without a release. See [who handles a finance change](architecture/finance.md#who-handles-a-finance-change).

The [Alpha release procedure](process/git-and-release.md) promotes application changes automatically from `development` through staging to production. Promotion does not wait for a person to approve staging.

1. Before a push or merge into `development`, have a person validate the finance change. Complete section B and the applicable checks for the feature.
2. Use a [review environment](architecture/deployment.md#pr-review-environments-internalpreviewdb) for checks it supports. Record the reviewer, commit, environment and results in the [verification record](process/lifecycle.md#verification-review-environment-staging-or-github-commit).
3. If a required check fails or cannot run on the candidate, stop before it enters `development`. Ask the maintainer how to complete the check.
4. After deployment, verify the commit on staging and repeat the applicable staging checks. Complete section C immediately after production deployment.

**Production verification.** Follow the [verification rules](process/lifecycle.md#verification). Never sign in to production or create a real municipal transaction to test a release. Use staging with test records and approved recipients.

**Preview limits.** Stripe and Postmark send webhooks to staging. A standard preview cannot verify payment settlement through a webhook or email tracking. A staging result for a different commit cannot verify the candidate.

**Two Stripe accounts are in play** — don't mix them up:
| Environment | Account | Key |
|---|---|---|
| staging (+ all local/CLI test work) | `acct_1UGhDCFQEk3MzCyU` — "HMDB Inc. sandbox" | `sk_test_…CFQEk3MzCyU…` |
| production | `acct_1UGhD02ZgohEHDKG` — "HMDB Inc." | `rk_live_…02ZgohEHDKG…` |

The display names on these accounts are the former company's names.
Confirm that the town owns both accounts before you rely on this list.

The Stripe CLI is logged into the **main/live** account, so CLI commands aimed at the
sandbox must pass `--api-key <sandbox sk_test>` (or `stripe login` into the sandbox).
Staging keeps two Stripe event destinations: v1 Connected-accounts payment/refund snapshots
and Accounts v2 Your-account thin events. Their signing secrets are distinct. Staging serves the
app at `https://staging.pierkeeper.com` and each town at `https://staging.pierkeeper.com/<slug>`
(for example `https://staging.pierkeeper.com/provincetown`). The legacy webhook and OIDC issuer
hosts stay on `https://staging.harbormaster.boats` (staging) and `https://harbormaster.boats`
(production) (`docs/architecture/deployment.md`, "The move to pierkeeper.com"). Staging email
tests use the configured provider and approved recipients. Logs omit bodies, token links, and
other message contents. Without a provider, delivery is disabled.

## Security program and 201 CMR 17.00

Issue #10 closed when the Compliance console shipped on production (`0d62290`, November 2, 2026).
Remaining security adoption, reviews, and operational evidence work live in the platform
console's **Compliance Overview** (`/console/compliance`), alongside the
[written security program](security/wisp.md), the
[201 CMR 17.00 assessment](security/201-cmr-17-assessment.md), and the
[incident procedure](security/incident-response.md).

- [ ] Review open adoption, provider, training, device, monitoring, and drill items on the **Compliance Overview** (`/console/compliance`).
- [ ] Keep `EMAIL_CAPTURE_ENDPOINT` unset on all deployed environments. Verify that production configuration rejects capture opt-ins.
- [ ] Use approved test recipients for deployed email tests; confirm provider delivery before testing account recovery.
- [ ] Confirm that the [security scans](../.github/workflows/ci.yml) passed in the full GitHub CI run from section B.

Closing issue #10 is not a compliance claim. Do not publish a compliance claim until every item on the Compliance Overview is complete and counsel agrees.

## Initial Stripe webhook setup

An authorized operator configures each destination once per environment. Check for an existing destination first. Use separate destinations and signing secrets for staging and production. For rotation, follow the [finance guide](architecture/finance.md).

### Staging

- [ ] Configure the sandbox v1 destination for **Connected accounts**. Use the [staging URL](architecture/deployment.md) and the v1 events below. Store its signing secret in the staging variable `STRIPE_WEBHOOK_SECRET`.
- [ ] Configure the Accounts v2 destination for **Your account** with thin payloads. Compare the [documented staging host](architecture/deployment.md) with the destination in Stripe. Confirm the host before making changes. Use the path `/api/v1/webhooks/stripe-v2`. Store the signing secret in the staging variable `STRIPE_V2_WEBHOOK_SECRET`.
- [ ] Subscribe to `v2.core.account.updated`, `v2.core.account[configuration.merchant].capability_status_updated`, `v2.core.account[configuration.merchant].updated`, `v2.core.account[requirements].updated`, `v2.core.account[future_requirements].updated` and `v2.core.account.closed`.

### Production

- [ ] **Live Stripe v1 webhook config**: the endpoint at
      `https://harbormaster.boats/api/v1/webhooks/stripe` must listen to
      **events on Connected accounts** with
      `checkout.session.completed`, `checkout.session.expired`,
      `checkout.session.async_payment_succeeded`, `checkout.session.async_payment_failed`,
      `refund.created`, `refund.updated`, `refund.failed`, and `charge.refunded`.
      (Created manually in the dashboard — NOT yet verified. `STRIPE_WEBHOOK_SECRET` on
      Railway must match its signing secret.) Verify a signed delivery from Stripe as well as the unsigned request.
      **How to verify Connect-scoping via the API** (learned the hard way on staging):
      retrieve the endpoint and check that **`application` is a `ca_…` id** — that is the
      marker of a connected-accounts endpoint. There is NO `connect` field on the
      retrieved object (it's create-only and not echoed back), so don't look for one:
      ```bash
      curl -s https://api.stripe.com/v1/webhook_endpoints/<we_id> -u "$KEY:" \
        | python3 -c "import json,sys; d=json.load(sys.stdin); print('connect-scoped:', bool(d.get('application')), '|', d['status'], '|', d['url'])"
      ```
- [ ] Configure the live Accounts v2 destination at `https://harbormaster.boats/api/v1/webhooks/stripe-v2`. Use the same scope, payload format and events as the staging Accounts v2 destination. Store its unique signing secret in the production variable `STRIPE_V2_WEBHOOK_SECRET`. Verify a signed test delivery from the Stripe dashboard.

### Verify each destination

- [ ] Confirm that the handler returns 401 for an unsigned request. This shows that the handler rejects unsigned requests. It cannot confirm that the secret matches Stripe’s.
- [ ] Confirm that the handler returns 200 for a valid delivery from Stripe. The handler also acknowledges some events it ignores. Verify the expected change separately with sandbox data on staging.

## A. Human validation for the GL registry, Connect and invoices (slices 1 and 2)

- [ ] **Finances page** (`/admin/finances`): GL registry lists `4000-MOORING`; add a code
      via the add-row; rename one and confirm the permit-type builder shows the new text.
- [ ] **GL combobox in the permit-type builder**: pick an existing code; type a new one and
      use the `Create "…"` row; save; reopen the type and confirm it round-trips.
- [ ] **Convenience fee form**: switch to pass-through, set a fee GL code, save, reload.
      (The fee isn't charged until slice 3 — this validates config storage only.)
- [ ] **Accounts v2 availability**: in the sandbox Stripe Dashboard, confirm the platform
      can create Accounts v2 merchants (complete any Connect/Accounts v2 registration Stripe
      presents) before testing PierKeeper's button. This is distinct from configuring the
      webhook destination below.
- [ ] **Stripe contact email is deliberate**: Finances → the Connect form's email field is
      **empty** (never prefilled with your own login) and refuses an empty/malformed address.
      Enter the address the municipality should own — it becomes their Stripe **sign-in
      identity** and cannot be changed from PierKeeper afterward. Use an email that has
      **no existing Stripe account** if you want to exercise the create-a-Stripe-user path;
      an address that already has one shows Stripe's "Welcome back" sign-in wall instead
      (Stripe user authentication is mandatory for these full-Dashboard accounts and cannot
      be disabled — `disable_stripe_user_authentication` is only permitted when
      `requirement_collection` is `application`, which ours is not).
> **Stripe test-mode magic values (use these, or verification never succeeds).** Stripe
> matches specific values only; its docs state that for the date of birth "any other DOB
> results in a no-match", so a realistic birth date leaves the representative stuck at
> Incomplete forever.
>
> | Field | Value | Effect |
> |---|---|---|
> | Date of birth | `1901-01-01` | successful match |
> | Date of birth | `1902-01-01` | successful, returned immediately (no webhook wait) |
> | Date of birth | `1900-01-01` | triggers an OFAC alert (test a failure) |
> | ID number / SSN | `000000000` (or `0000` for last 4) | successful match |
> | ID number | `111111111` | identity mismatch (test a failure) |
> | Identity document | file token `file_identity_document_success` | document accepted |
> | Letterhead / relationship document | file token `file_relationship_document_success` | document accepted |
>
> Bank account: routing `110000000`, account `000123456789`. File tokens are API-level;
> the embedded form takes an upload instead.

- [ ] **Stripe TEST onboarding**: Finances → "Connect bank account" → complete the embedded
      test onboarding (fake data: SSN `000-00-0000`, routing `110000000`, account
      `000123456789`) → close the embedded form; status reaches **"Ready to accept payments"**
      (the Accounts v2 capability + requirements thin events must refresh it). Confirm the
      Stripe account has the **merchant** configuration, **full Dashboard**, card payments
      active, and payouts active; no recipient/transfers configuration should be present.
- [ ] For Accounts v2 changes, verify a signed sandbox account update on the candidate. Confirm that the handler returns 200 and the Finances page shows the expected change.
- [ ] **Invoices**: price a permit type → apply as a test boater → grant → invoice appears
      on "My permits & applications" and at `/invoices/{id}`; the tracked invoice email reaches
      an approved test recipient with a working "View invoice" link.
- [ ] **Console Payments tab**: Invoices section lists it; create an ad-hoc invoice
      (New invoice → boater + GL-coded lines); record a check payment (invoice flips paid,
      lines stamped); void an open invoice; resend an email.

## Finance migration checks

Use each check when testing or applying the corresponding migration. Later releases can add invoices or change town settings. Do not compare current records with the original migration totals or defaults.

### 0061 — General ledger codes

- [ ] Verify that [migration 0061](../backend/migrations/0061_gl_codes.up.sql) imports each town’s distinct nonempty codes from permit types and past charges. Check that each permit type links to the correct code for its town.
- [ ] Confirm that permit types without a code receive `UNASSIGNED`. Verify that existing charges retain their original codes. See the [registry test](../backend/internal/db/migrate_gl_codes_test.go).

### 0062 — Finance settings

- [ ] Use the [migration test](../backend/internal/db/migrate_finance_test.go) to verify the defaults for a new settings record. [Migration 0062](../backend/migrations/0062_finance_settings.up.sql) defines the defaults without creating a record for each town. By default, the town absorbs the fee of 2.9% plus $0.30.
- [ ] Use the [application test](../backend/internal/api/finance_e2e_test.go) to check the defaults when a town has no saved settings. The application supplies those values even without a database record.

### 0063 — Invoices for outstanding balances

- [ ] Before [migration 0063](../backend/migrations/0063_invoices_payments.up.sql), group charges that have status `owed` and no invoice by town and account holder. Record the number of groups and the total owed for each group.
- [ ] Immediately after migration, verify that each group has one new open invoice with the same charges and total. Compare only invoices the migration created. Confirm that paid and void charges remain outside those invoices. See the [invoice test](../backend/internal/db/migrate_invoices_test.go).

## B. Before each finance change enters `development`

- [ ] Run [focused local tests](../CONTRIBUTING.md#test-the-change-locally) for the change.
- [ ] Verify that [full GitHub CI](../CONTRIBUTING.md#submit-and-verify-the-change) passed on the exact candidate commit. Record the run link and commit ID.
- [ ] A person completed section A or the applicable feature checks on this commit and recorded the results.
- [ ] **For changes that affect Stripe**, test the affected payment, refund or account update in the sandbox. Verify both delivery and the resulting record. If the review environment cannot receive the event, follow the [Alpha stopping rule](#finance-changes-during-alpha). Repeat the applicable tests after deployment to staging.
- [ ] **For each new finance migration**, document its [verification checks](#finance-migration-checks) in the same change. Specify what to record before migration and what to expect afterward. Where applicable, verify that financial totals and saved town settings remain intact. Document any intended differences.
- [ ] Review the prerequisites for migrations 0064 and 0065 when they apply. Migration 0065 replaces provisional v1 Connect booleans with fail-closed Accounts v2 state. **Before
      0065, `SELECT count(*) FROM tenant_stripe_accounts` must be `0`; 0065 deliberately
      refuses any legacy account mapping because Express dashboard/liability choices cannot
      be converted in place.** Before
      0064, group pending card payments by tenant + holder; if any holder has more than one,
      identify the Sessions in Stripe and expire/refund/reconcile them first. The migration
      intentionally refuses that ambiguous cutover. A 0064 rollback also refuses any
      session-less pending attempt; resolve or fail it before dropping its recovery fields.
- [ ] **GL code on every active product (the town’s rule).** The maintainer requests a production check only when the change depends on existing GL assignments. For example, check before a migration rejects active permit types with invalid GL codes. An invoice layout change alone needs no production GL check.

      An authorized operator reports the result to the maintainer. The query below checks only active permit types across towns for inactive GL codes or the `UNASSIGNED` placeholder.

      ```sql
      SELECT t.slug, pt.name, g.code, g.active FROM permit_types pt JOIN gl_codes g ON g.id=pt.gl_code_id JOIN tenants t ON t.id=pt.tenant_id WHERE pt.active AND (NOT g.active OR upper(g.code)='UNASSIGNED');
      ```

      Each affected town assigns a valid code to permit types marked “Needs a GL code” before saving them. The operator repeats the check after corrections. When the check applies, the result must be empty before the change enters `development`.

## C. Verify production immediately after deployment

- [ ] `curl https://pierkeeper.com/api/v1/health` → 200; tenant host loads.
- [ ] **For changes that affect Stripe**, have an authorized operator verify the affected [webhook destinations](#initial-stripe-webhook-setup) against the deployed configuration. Check the event types, account scope and URL. Review delivery results for the affected events. Follow the [finance guide](architecture/finance.md) for signing secret changes. Do not create live transactions for verification.
- [ ] If this release applied a finance migration, have an authorized operator verify its [expected results](#finance-migration-checks). Record the outcome without including private municipal data.
- [ ] **For invoice email changes**, have an authorized operator review existing Postmark delivery reports and application errors for the deployed version. If no invoice emails have gone out, record delivery as unverified. Follow up after the next routine invoice email.

## D. Live Stripe account — one-time, before Provincetown connects real banking

- [ ] **Accounts v2 available on the live platform:** confirm Accounts v2 merchant creation
      is enabled for the live Stripe account and complete any registration Stripe presents.
      Do this before a town clicks Connect; sandbox access does not prove live access.
- [ ] **Connect platform profile completed in the LIVE dashboard** (Stripe requires the
      platform questionnaire/branding before live Accounts v2 merchants can be created —
      the first real "Connect bank account" click fails politely until then).
- [ ] **Restricted key permissions**. Before the change enters `development`, an authorized maintainer checks the live key against the [restricted Stripe key permissions](architecture/finance.md#restricted-stripe-key-permissions). If Stripe returns HTTP 403, review the failed operation and the Stripe error before changing permissions.
- [ ] Decide who at the town completes embedded onboarding (real EIN + bank details) and
      when — that action creates the real connected account.
- [ ] **Plan for the organization letterhead (lead time: days, and it is a MANUAL Stripe
      support process).** Choosing **Government entity** as the business type makes Stripe
      ask the account representative to "Submit your organization letterhead" — a document
      that attests to their authority to act for the town. Two things make this worse than
      a normal requirement:
      1. **It is not an upload.** The "Submit letterhead" button opens
         `https://support.stripe.com/government-letterhead`. A human at Stripe reviews it.
      2. **It cannot be satisfied in a sandbox at all**, so it can never be rehearsed. On
         staging (2026-09-24) we had to re-onboard as a **Company** to finish testing; that
         substitution is valid for exercising payments, and NOT valid as evidence that the
         real onboarding works.
      Stripe states a first response within 24 hours and verification 2–3 days after a
      valid letter. Until it clears, card payments and payouts stay **restricted** and the
      town cannot take money. Ask the town to prepare the letter and start the support
      thread BEFORE the onboarding session.

## E. Slice 3a (online invoice payment) — staging validation

**CLOSED 2026-09-28.** Recording the evidence level honestly, because this list decides
whether real municipal money moves. Six items were exercised on staging against a real
Stripe test account; six were accepted without a test rather than run. Nothing below is
marked done that was not actually done.

**Exercised:** paying an invoice by card (two payments, $51.81 and $123.90); the
pass-through convenience fee appearing as its own line at the correct grossed-up amount;
a full card refund ($741.82 — payment, both charge lines, `payment_refunds` and the
invoice all reconciled, with Stripe confirming coverage); webhook health on both
endpoints (unsigned → 401, correctly signed → 200, unknown ids acknowledged not
retried); the payment methods offered (real Checkout Sessions carried `card` + `link`
with ACH, pay-by-bank, BNPL and wallets excluded); and Link being present rather than
excluded.

**Accepted without a test:** the fee restart check (back out, start again, still exactly
one fee line); cancel; an offline refund; a dashboard-initiated refund including the two
partials that add to full; the register detour from a signed-out invoice link; and the
Stripe notification banner. The first four of those are money paths — worth running
before a real town takes its first payment, even though slice 3a is closed.

All of this is test mode on the sandbox account; card `4242 4242 4242 4242`, any future
expiry/CVC. **Section A's Stripe onboarding must be done first** — without it invoices
aren't payable (that's the correct behavior, and worth confirming).

- [ ] **Before onboarding:** open an unpaid invoice → there is NO "Pay online" button, only
      the pay-by-mail card. (If you already onboarded, skip.)
- [ ] **Pay an invoice:** grant something priced → open `/invoices/{id}` → **Pay online** →
      The embedded payment form shows the invoice's lines and final total → pay with the test card → you land on
      "Payment received" → the invoice reads **paid**, every line `paid` by card.
- [ ] **Convenience fee (pass-through):** set pass-through + a fee GL code on
      `/admin/finances`, then start a payment on a fresh invoice → the invoice gains ONE
      "Card processing fee" line and Stripe shows it as its own line item. **Restart check:**
      back out, start again → still exactly ONE fee line, same amount (never a fee on a fee).
      **The fee is grossed up**, so at 2.9% + $0.30 a $350.00 invoice takes a $10.77 fee, not
      $10.45. After the payment settles, open the Stripe dashboard and confirm the
      municipality nets the invoice subtotal: Stripe's own fee should equal the fee line, to
      within a cent.
- [ ] **Restricted payouts still collect:** while the connected account shows card payments
      active and payouts restricted (the normal state for a freshly verified account), the
      invoice must offer Pay online AND complete. A 409 here means the payable check and the
      Checkout gate disagree again.
- [ ] **Cancel:** start a payment, select "Cancel payment" in PierKeeper → "Payment canceled", the
      invoice is **open again at its original balance** (the fee line is gone, the real
      lines still owed), nothing charged.
- [ ] **Refund (card):** console → Payments tab → a paid invoice → **Refund** → confirm →
      the request is accepted; while Stripe reports pending/requires-action the Payments
      tab says so, then the invoice reads refunded only after successful full coverage.
      Confirm the Stripe test dashboard shows the refund on the connected account.
- [ ] **Refund (offline):** record a check payment on another invoice, refund it → ledger
      flips, no Stripe refund appears (record-keeping only).
- [ ] **Dashboard-initiated refund:** refund a test payment directly in the Stripe
      dashboard → our invoice follows to refunded through the `refund.created` /
      `refund.updated` lifecycle. Also issue two partial dashboard refunds that add to the
      full payment: the first must show partial coverage without changing the paid ledger;
      the second must flip the payment/invoice only when their successful total is full.
- [ ] **Webhook health:** Stripe test dashboard → the staging endpoint shows 200s for
      `checkout.session.completed`, `refund.created`, `refund.updated`/`refund.failed`,
      and `charge.refunded`; an unsigned POST to
      `/api/v1/webhooks/stripe` → 401. The v2 destination independently shows 200s for
      merchant capability/requirements changes; unsigned `/api/v1/webhooks/stripe-v2` → 401.
- [ ] **Register detour:** signed out, open an invoice link → login prompt → "create
      account" → after registering you land on the invoice, not the map.
- [ ] **Contributor — automated tests.** Before integration into `development`, add or update tests for changed behavior. Run the [payment method tests](../backend/internal/finance/allowed_methods_test.go) for both card and bank payments. These tests do not require Stripe access.
- [ ] **Authorized reviewer — payment form.** Before integration, verify the candidate commit in an approved [PR preview](architecture/deployment.md#pr-review-environments-internalpreviewdb). Use a demo town that accepts both payment methods in Stripe test mode. Choose **card** on one test invoice. Confirm that the form offers only card payments, including supported card wallets and Stripe Link where available. Choose **bank** on another test invoice. Confirm that the only payment option is **US bank account**. If either check fails or cannot run, stop integration and contact a maintainer. These form checks cannot verify webhook delivery. A maintainer must arrange the required section B checks on the same commit before integration.
- [ ] **Maintainer — staging.** After deployment, confirm that staging runs the reviewed commit. Repeat both form checks. Complete both test payments. Verify that Stripe delivers the webhooks and that each invoice shows **paid** after successful settlement. Alpha promotion does not wait for these checks.
- [ ] **Stripe notification banner:** `/admin/finances` → open bank setup → Stripe's own
      notification banner renders above the onboarding form (it shares the Connect
      instance, so no second Account Session is created).

## E2. Slice 3b (cart + instant purchase) — future, not yet built

- [ ] Instant-purchase permit type end to end (cart → checkout → permit auto-issued).
- [ ] Mixed cart (instant item + owed invoice) settles in ONE payment with separate GL codes.
- [ ] Abandoning a cart releases the reserved spot/capacity.

## E3. Spec slice 4 (refund email + activity record) — staging validation

Built 2026-09-29. Test mode on the sandbox account; card `4242 4242 4242 4242`.

- [ ] **Card refund emails the holder once.** Pay an invoice by card as a boater whose
      address is on `EMAIL_ALLOWLIST`, refund it from the console → ONE "Refund of $X —
      <town>" email arrives, names the invoice and every line, and says the money returns
      to the card in 5 to 10 business days. Refund again → 409 and no second email.
- [ ] **Dashboard refund emails too.** Refund a different card payment from the Stripe
      dashboard (sandbox) → the webhook lands, the ledger flips, ONE email arrives. Try a
      partial refund first: no email until the second partial completes coverage.
- [ ] **Offline refund emails.** Record a check payment on an invoice, refund it → the
      email says the office recorded the refund of the check payment; no card wording.
- [ ] **Activity on the permit page** (`/permits/{number}`) reads newest first: the refund
      email, "Refunded $X", "Paid $X by card" (or "Harbormaster recorded …"), the invoice and
      granted emails, "Permit granted", "Application submitted". Each line is a sentence; no
      database token (`status_granted`, `under_review`) appears.
- [ ] **Admin-only detail.** As the holder, email entries read "Sent to <address>" and
      nothing else, and a rejection note the harbormaster typed does not appear. As an admin
      viewing the same permit, the same entries add "Delivered · Opened · Link clicked" once
      Postmark's webhook has reported them, and the note shows.
- [ ] **A refund shows once.** After a card refund the record has ONE "Refunded" line, not a
      pair from `payments` + `payment_refunds`.
- [ ] **A member's application is confirmed.** Signed in as a boater who already belongs to
      the municipality, apply for a permit → an "… application received" email arrives.
- [ ] **The queue reads at a glance.** On `/admin/permits`: a submitted application sits under
      "Needs your action" with "Next: Decide…"; a granted, unpaid permit sits under "Waiting on
      others" with "$X due"; a paid one under "Done" with "Paid"; a refunded one under "Done"
      with "Refunded", never "Paid". The Queue badge counts only the first column. Clicking
      anywhere on a card opens the application; Approve/Waitlist/Reject act without opening it.
- [ ] **The refund menu fits the method.** Refunding a card payment says Stripe returns the
      money to the card. Refunding a check payment says the office must return the money.
- [ ] **Refund only re-owes the fee.** Refund a paid permit with "Refund only" → the permit
      stays active, the invoice reopens with the fee owed (the card fee is not re-owed), the
      record moves to "Waiting on others" with "$X due", and the refund email says the fee is
      due again. Pay it again by card and by check: both work.
- [ ] **Refund and cancel.** Refund another paid permit with "Refund and cancel the permit" →
      the permit is revoked, the invoice reads refunded, nothing is owed.
- [ ] **Revoke with or without refund.** On a paid permit, Revoke opens a menu. "Revoke
      without refund" → the permit is revoked and the invoice stays paid. On another paid
      permit, "Revoke and refund" → revoked, refunded in full, nothing owed, one refund email.
      On an unpaid permit the menu offers no refund.
- [ ] **Card at a glance.** A permit card shows its fee ("Fee $X", or "Estimated fee $X"
      before approval), what is paid and what is due. An issued, unpaid permit sits under
      "Payment required". A paid permit shows Refund beside Revoke; both open the same menu
      INSIDE the card (no overlap with the next card).
- [ ] **Part-payments.** Record a $100 cash part-payment on a $350 permit → "Fee $350.00 ·
      $100.00 paid · $250.00 due", still under Payment required. As the boater, "Pay part of
      the balance instead", $50 → Stripe shows a $50 line plus the fee on $50; after paying,
      $200 due. Then pay the rest. Refund the permit → every payment refunded, the whole fee
      owed again.
- [ ] **The card that paid.** Pay an invoice by card → the invoice line reads "Paid by Visa ••••
      4242", the console's invoice lists "$X by Visa •••• 4242", and the permit's activity says
      "Paid $X by Visa •••• 4242". Earlier card payments show their card after the deploy.
- [ ] **One record everywhere.** The Permits tab lists every record (in review, rejected,
      withdrawn, active, revoked) with working filters; cards look the same as the queue's;
      Done items are gone from the queue.
- [ ] **The record's own URL.** As an admin, type `/permits/<number>` → the full record page
      (permit & payments, invoices, activity, revoke). As the holder, the same URL → their
      permit page. As another boater → "not found".

## E4. ACH setup (bank payments on each town's Stripe account)

Built 2026-09-29 (ACH plan Task 3). Do this in EACH environment: staging (test mode) first,
then production (live mode). The two Stripe accounts are separate; a change in one does not
reach the other.

- [ ] **Turn on US bank account for the platform.** In the platform's Stripe Dashboard
      (Settings → Payment methods), turn on "US bank account". Without it, Stripe never
      activates bank payments on any town's account. This is an operator step; no code does it.
- [ ] **Deploy migration 0074.** `tenant_stripe_accounts.bank_payments_status` exists, and every
      existing account reads `unknown`.
- [ ] **Request bank payments for each existing town.** As that town's admin, open
      `/admin/finances` → "Bank payments (ACH)" → **Enable bank payments**. The line changes to
      "Stripe is reviewing bank payments" (or straight to active). A town connected after this
      deploy requests the capability at creation, but may still need the button to turn the
      method on (see below).
- [ ] **Deploy migration 0075.** `tenant_stripe_accounts.bank_method_enabled` exists and reads
      `false` until the next status refresh. Load `/admin/finances` once per town to fill it.
- [ ] **The method is ON in the town's own Stripe settings.** A full-Dashboard account owns
      its payment method settings. The capability can be active while "US bank account" is
      off there, and then Stripe refuses every bank payment. If the line reads "Bank payments
      are approved, but they are turned off in the municipality's Stripe settings", press
      **Enable bank payments**. It turns the method on through the API. After it, the line
      reads "Boaters can pay by bank ✓" and `bank_method_enabled` is `true`. If the press
      fails, the page shows an error and the server log says why.
- [ ] **A town that turns it off shows it.** In the town's own Stripe Dashboard (Settings →
      Payment methods), turn "US bank account" off. Reload `/admin/finances`: the line shows
      the "turned off" state, and an invoice's payment options show bank as unavailable.
      Stripe sends no event for this change, so it shows after the next status refresh only.
      Press Enable bank payments to turn it back on.
- [ ] **Confirm Active.** Reload `/admin/finances` after Stripe finishes → "Boaters can pay by
      bank ✓". The v2 webhook also stores the change (check `bank_payments_status='active'`).
      If it reads "Stripe needs more information", the requirements list on the same page says what.
- [ ] **Card readiness is unchanged.** "Ready to accept payments ✓" shows the same before and after.

### Bank payment lifecycle (ACH plan Task 5) — staging (test mode)

Use Stripe's test bank details: routing `110000000`. Each test is on its own invoice.

- [ ] **A bank payment that clears.** Pay an invoice by bank with account `000123456789`.
      At once the invoice reads **paid** and the payment row reads `processing`
      (`SELECT status FROM payments …`). A refund of it is refused with "Wait until the bank
      payment clears before refunding it." When Stripe sends `async_payment_succeeded`
      (test mode: minutes), the payment reads `succeeded` and the invoice stays paid.
- [ ] **A bank payment that fails after it appeared paid.** Pay by bank with the failing
      account `000111111116`. The invoice first reads **paid**; after
      `async_payment_failed` it is **open** again with the fee owed, the bank processing
      fee line void, the payment `failed` with `ach_failed_at` set, and the **permit still
      active**. The holder gets "Your bank payment did not go through — <town>" (one
      `email_messages` row, kind `payment_failed`); every active harbormaster gets "A bank
      payment failed". Nothing is charged again until the holder pays. The record shows
      under **Needs your action** with "Payment failed: follow up or cancel", the record page's
      activity shows "Paid $X by Bank •••• 1116" and "Bank payment of $X failed", and the
      invoice's payments list reads "… · failed <date>". After the holder pays again, the
      record leaves Needs your action.
- [ ] **Re-send each event from the Stripe Dashboard** (Workbench → Events → Resend). Nothing
      changes and no second email arrives.
- [ ] **Only instant verification.** Pay by bank and look at the Stripe form: it offers the
      instant bank login (Financial Connections) only, with no "enter account details
      manually" link that leads to microdeposits. In the Dashboard, the Checkout Session shows
      `payment_method_options.us_bank_account.verification_method = instant`.
- [ ] **A failure while the rest is being paid.** Pay part of an invoice by bank with the
      failing account `000111111116`. Before Stripe fails it, open **Pay online** for the rest
      and leave the Stripe form open. When `async_payment_failed` arrives, the webhook answers
      200 (Workbench → Events shows it delivered once, no retries), the payment reads
      `failed` with `ach_failed_at`, and the open form for the rest is expired. The invoice is
      open with the failed part owed again, and exactly one holder email and one harbormaster
      email arrive. If Stripe could not expire the form (the payer finished it first), the
      part comes back as owed within 10 minutes (the bank-failure sweep), still with one email each.
- [ ] **The payer sees both fees before the payment form.** On an open invoice, click **Pay
      online**. Before any Stripe form opens, the page lists "Pay by card" and "Pay by bank",
      each with its fee, its timing and its total, and the numbers match the fee settings on
      `/admin/finances`. Choose a part amount → both fees change for that amount. On a town
      without bank payments, "Pay by bank" is disabled with its reason and card is selected.
      Choose bank, then **Change payment method** → card: the Stripe form shows the card fee line.

- [ ] **The result shows on the invoice.** From a permit page, click "Open the invoice to pay
      online"; the invoice has "← Back to your permit". Pay part of it by bank. The page stays
      on the invoice, the form closes, and a box reads "Bank payment received. $X." and "It
      clears in up to 4 business days." The invoice shows the payment and the new balance at
      once. × removes the box. Nowhere does the page say "You do not need to pay again."
      Pay by card: the box reads "Payment received. $X." **Cancel payment** closes the form on
      the invoice.

## E5. Insurance certificate reading

- [ ] A Claude Console **service account key** exists with an expiration date, scoped to the
      production workspace. It is set as `ANTHROPIC_API_KEY` on the production `web` service.
      Staging uses a different key.
- [ ] Open `/account/insurance`, then Add a policy. The "Fill from your insurance certificate"
      picker shows.
- [ ] On staging, read one real certificate. The form fills. A row in `insurance_extractions`
      has status `ok` and its token counts.
- [ ] On staging, a sixth read in one day answers 429 with a message.
- [ ] On staging, upload a hostile PDF (thousands of tiny pages, or a decompression bomb) and confirm the read fails within seconds with `readable: false` and no row left `pending`.
- [ ] The Go 1.27 builder image (`golang:1.27-alpine`) builds on Railway.

## E6. Products sold online (migration 0088) — staging (test mode)

- [ ] Setup → Products: set Ice to **Sell online: Anyone with an email**. It shows under
      "What and where" on the home page and on `/apply` beside the permits.
- [ ] As a member: pick Ice, +1, **Pay $10.00** → the pay panel opens in place; pay with a test
      card → "Paid ✓", "Show this to the harbormaster's staff", the reference; ONE receipt
      email with the lines and "Paid by Visa •••• 4242".
- [ ] As a member allowed to buy on account: **Put it on my account** → the confirmation card,
      the receipt at once, the line on My account; over the limit → the 409 text by the radios.
- [ ] In a private window (signed out): Ice is buyable, a members-only product says "Sign in to
      buy"; type an email, **Pay** → the pay panel through the purchase token; pay → the receipt
      carries "Set your password" (untracked).
- [ ] Start a purchase and close the tab; after 2 hours (or `UPDATE sales SET created_at = now()
      - interval '3 hours'` on staging) the sweep voids it; Live activity shows the minor
      "was not paid and was voided" row; Accounts receivable does not list it.

## E7. Production alerts and browser error reports

- [ ] Set `ALERT_EMAILS` on the `web` service in each environment (staging: only addresses
      that `EMAIL_ALLOWLIST` allows). The deploy log says "alerts: emailing N address(es)".
- [ ] Staging: open the browser console on any page and run
      `setTimeout(() => { throw new Error("alert test") })`. The deploy log shows one
      `client-error req=… page=… message=alert test` line.
- [ ] Staging: post 20 reports in 10 minutes (a page load sends at most 10, so use curl):
      `for i in $(seq 1 20); do curl -s -X POST https://staging.pierkeeper.com/api/v1/client-errors -H 'Content-Type: application/json' -d "{\"message\":\"alert test $i\",\"page\":\"/\"}"; done`.
      ONE email "PierKeeper staging: 20 browser errors in 10 minutes" arrives; more
      reports in the hour send no second email.
- [ ] Set up an EXTERNAL uptime monitor (UptimeRobot or Better Stack, free tier) on
      `https://pierkeeper.com/api/v1/health` and
      `https://staging.pierkeeper.com/api/v1/health`, every 5 minutes, alert on any
      non-200. The in-process monitor cannot report its own crash.
- [ ] Run `/bin/bash scripts/monitoring-check_test.sh` locally to verify read-only probes and
      loopback-only alert hysteresis against a local mock server
      ([`scripts/monitoring-check_test.sh`](../scripts/monitoring-check_test.sh)).
- [ ] Run `/bin/bash scripts/monitoring-check.sh --mode probe --url https://staging.pierkeeper.com`
      and `/bin/bash scripts/monitoring-check.sh --mode probe --url https://pierkeeper.com`
      after deploy to verify HTTP `200`, `.status == "ok"`, `.database == true`, and
      `.postgis == true` ([`scripts/monitoring-check.sh`](../scripts/monitoring-check.sh)).
- [ ] Review all monitoring gaps, recovery verification gaps, and open responder decisions in
      [`docs/architecture/observability.md`](architecture/observability.md#monitoring-coverage-across-all-domains-issue-773)
      and [`docs/process/operations-runbook.md`](process/operations-runbook.md)
      before onboarding another town (continuous backups stay deferred in
      [`Town-of-Provincetown/pierkeeper#9`](https://github.com/Town-of-Provincetown/pierkeeper/issues/9)).

## E8. Review environments and smoke tests

### One-time setup by a maintainer

- [ ] Check the [Railway configuration](../.railway/railway.ts) for the selected permanent environment. Follow the [deployment guide](architecture/deployment.md) if the configuration needs a change. Railway manages temporary previews separately.
- [ ] Check who can trigger a [PR preview](architecture/deployment.md#pr-review-environments-internalpreviewdb) before enabling previews. Previews inherit staging credentials. Do not run untrusted code in these environments. Use staging as the base. Keep **Focused PR Environments** off so each preview gets its own database.
- [ ] Limit `PREVIEW_ADMIN_EMAILS` to authorized reviewers. Confirm that they can sign in with approved test addresses. Leave `PREVIEW_SEED_FROM_URL` unset. Use only demo data. Contributors without access can ask an authorized reviewer to check their commit.
- [ ] Use a trusted application PR that targets `development`. Confirm that the preview runs the candidate commit. Verify the four [demo towns](../backend/seed/seed.sql) in the preview database. Open `/provincetown-ma` on the generated web address. Confirm that the Provincetown map loads.
- [ ] Make the staging-only smoke account: create an account on
      `https://staging.pierkeeper.com/provincetown` with a non-personal address on
      `EMAIL_ALLOWLIST`. Add the repository secrets `SMOKE_EMAIL` and `SMOKE_PASSWORD`. Do
      NOT create this account on production.
- [ ] AI review sign-in: create a workload identity federation rule for this repository in
      the Claude Console and set the repository variables `ANTHROPIC_FEDERATION_RULE_ID` and
      `ANTHROPIC_ORGANIZATION_ID` (fallback: the secret `ANTHROPIC_API_KEY`).
- [x] Create the label `large-change` for pull requests over 1,000 non-generated lines. (The old
      `no-issue` exception is retired; every repository change requires a linked GitHub issue.)
- [x] Turn on Dependabot alerts and security updates (Settings → Code security). Done 2026-10-25.

### After a staging deployment that changes application behavior

- [ ] A maintainer confirms the commit on staging and runs the [Smoke tests workflow](../.github/workflows/smoke.yml) with **staging** selected. Check that both public and [signed-in tests](../e2e/tests/signed-in.spec.ts) ran and passed. Missing credentials can cause the workflow to skip signed-in tests. Record skipped tests as incomplete.

## F. Post-launch (first real money)

- [ ] When the town receives its first payment during normal operations, authorized town staff confirm that the payout reaches the town’s bank.
- [x] **DKIM verified in Postmark for all domains and subdomains** (confirmed 2026-09-28
      from the Postmark dashboard). A DNS probe here found nothing, but Postmark's selector
      is per-domain and unguessable, so the dashboard is the authority, not a `dig`.
      Authenticated mail therefore meets the Gmail/Yahoo 2024 requirement.
- [x] **DMARC published on `harbormaster.boats` (2026-09-28):**
      `v=DMARC1; p=none; rua=mailto:dmarc@harbormaster.boats`, verified authoritative at
      name.com. **NB a wildcard CNAME (`*.harbormaster.boats` → Railway, which serves the
      tenant subdomains) swallows every name not explicitly created, including `_dmarc`** —
      a receiver would follow it to a Railway host with no TXT and conclude there was no
      policy. An explicit record beats a wildcard, which is why this one works; remember it
      for any future `_`-prefixed verification record.
      **Still to do, and this is where the value is:** (1) confirm
      `dmarc@harbormaster.boats` actually receives, or the reports go nowhere and `p=none`
      buys nothing; (2) read the reports for a few weeks; (3) move to `p=quarantine` then
      `p=reject` once every legitimate source shows aligned. `p=none` is MONITORING ONLY and
      provides NO anti-spoofing protection — that starts at quarantine/reject.
      **DMARC currently rests on DKIM alone:** SPF is `v=spf1 a mx ~all`, so Postmark's mail
      passes SPF against Postmark's bounce domain, not ours, and is therefore unaligned.
      DKIM aligns, so DMARC passes — but on one leg. A Postmark custom Return-Path (a CNAME)
      would add SPF alignment as the second leg, free.
- [ ] **(superseded, kept for the reasoning) DMARC — free, optional today.** Not in place on
      `harbormaster.boats` or `staging.harbormaster.boats`. Two separate things share the
      name: PUBLISHING the record is a free DNS TXT entry, while Postmark's paid product is
      report AGGREGATION (parsing the raw XML receivers send back). Gmail/Yahoo require
      DMARC only ABOVE 5,000 messages a day, so it does not gate this product's mail. The
      reason to publish `p=none` anyway is spoofing: without it, anyone can forge
      `harbormaster.boats` to residents who are used to receiving permit and money mail from
      it. `p=none` changes no delivery behaviour.
- [ ] Monitor delivery of routine invoice emails through Postmark. Investigate delivery failures and reports that messages went to spam.
- [x] **Rotation procedures documented (2026-09-28).** Postmark's is in AGENTS.md's
      email-tracking section (reset the variable AND update the webhook's `HttpAuth.Password`).
      All four Stripe secrets now have a runbook in AGENTS.md's finance section, including the
      ordering that matters: roll the v1 signing secret at Stripe FIRST with a delayed expiry
      (Stripe signs with both secrets during the overlap and our verifier checks every `v1`
      signature, so the switch is zero-downtime), and revoke a restricted API key only AFTER
      the new one is deployed and verified. Both include a signed-probe check.

### Embedded billing verification (2026-09-22)

Run these checks on staging with Stripe in test mode.

- [ ] Set `STRIPE_PUBLISHABLE_KEY` to the platform key matching the environment's secret key.
- [ ] Confirm bank onboarding opens within Finances, refreshes its Account Session when needed,
      and refreshes readiness when closed. Allow Stripe-required authentication popups.
- [ ] Pay within the invoice using the Payment Element; verify the final total includes any
      convenience fee. Test success, decline, and 3-D Secure challenge cards.
- [ ] Reload an unpaid invoice and reopen payment: the same session resumes without an extra
      payment or fee. Cancel using the app button and verify the invoice becomes payable again.
- [ ] Confirm client secrets appear only in authenticated no-store API responses, never in
      the address bar, application logs, browser storage, or payment rows.

### Emailing invoices (2026-09-30, migration 0077)

Run these checks on staging with test records and approved recipients. Issue or renew a priced test permit. Confirm that the recipient receives the invoice and that the application records delivery in its email history.

- [ ] On an open invoice, open "Email invoice", add a note, and send. The email arrives with the
      note above the lines. The panel then lists it under "Sent before", and the webhook later
      marks it Delivered and Opened.
- [ ] Issue a permit in person to a new customer with "Pay online now". The invoice shows the
      welcome email. Email the invoice again: the button reads "Set your password and pay" and
      opens the invoice, signed in.
- [ ] Press "Email open invoices" twice. The second press skips every invoice the first press
      emailed (on staging, only addresses on `EMAIL_ALLOWLIST` receive mail).
- [ ] Create a manual invoice with "Email it to them now" turned off. Nothing is sent, and the
      row reads "Not emailed yet".
