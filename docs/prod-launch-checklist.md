# Finance module — production launch checklist

A living checklist of everything that must be validated before (and right after) each
finance push to production. **Keep this current: every slice adds its items here in the
same change that builds them** (AGENTS.md convention #12 applies to this file too).

Promotion flow (documented in AGENTS.md → Deployment): push `staging` → validate below →
push `master` → verify prod.

**Two Stripe accounts are in play** — don't mix them up:
| Environment | Account | Key |
|---|---|---|
| staging (+ all local/CLI test work) | `acct_1UGhDCFQEk3MzCyU` — "HMDB Inc. sandbox" | `sk_test_…CFQEk3MzCyU…` |
| production | `acct_1UGhD02ZgohEHDKG` — "HMDB Inc." | `rk_live_…02ZgohEHDKG…` |

The Stripe CLI is logged into the **main/live** account, so CLI commands aimed at the
sandbox must pass `--api-key <sandbox sk_test>` (or `stripe login` into the sandbox).
Staging keeps two Stripe event destinations: v1 Connected-accounts payment/refund snapshots
and Accounts v2 Your-account thin events. Their signing secrets are distinct. Staging: apex
`https://web-staging-9cb1.up.railway.app`, tenant
`https://provincetown-staging.harbormaster.boats`. Staging email tests use the configured provider and approved recipients.
Logs omit bodies, token links, and other message contents. Without a provider, delivery is disabled.

## Security program — issue #10 remains open

Use the [201 CMR 17.00 assessment](security/201-cmr-17-assessment.md) for the complete control matrix and completion conditions.
The [written security program](security/wisp.md) and [incident procedure](security/incident-response.md) remain drafts until adoption.

- [ ] Confirm the operator's legal role and actual covered information with management and counsel.
- [ ] Adopt the program and name the responsible employee, backup, and incident contacts.
- [ ] Resolve open technical gaps and retain operational evidence for each applicable control.
- [ ] Verify provider contracts, encryption, staff training, devices, monitoring, and incident exercises.
- [ ] After an authorized staging deployment, verify password rejection and security headers on the deployed commit.
- [ ] Verify that rejected short passwords do not consume a reset token or create an account.
- [ ] Check auth responses, token pages, redirects, and refusals for the documented cache and referrer headers.
- [ ] Confirm document referrers contain only the origin, including after reset or verification returns to the map.
- [ ] Confirm auth API responses retain `no-referrer` and sensitive pages retain `no-store`.
- [ ] Apply migration 0097 through the normal release process; verify shared login limits and password-reset recovery on staging.
- [ ] Integrate #134's migration 0096 before 0097, and #36's migration 0098 afterward. Do not deploy the standalone gap.
- [ ] Keep `EMAIL_CAPTURE_ENDPOINT` unset on all deployed environments. Verify that production configuration rejects capture opt-ins.
- [ ] Verify that five failed logins across different hosts trigger one 15-minute account lock.
- [ ] Confirm that blocked requests do not extend the lock or grant a new session.
- [ ] Verify that fallback and blocked mail logs contain no message contents or usable tokens.
- [ ] Use approved test recipients for deployed email tests; confirm provider delivery before testing account recovery.
- [ ] Review historical mail logs and their access, retention, and any exposed token lifetime.
- [ ] Complete CI and the normal staging approval process before production promotion.

These application fixes do not complete issue #10 or establish a compliance claim.

## A0. Account model release (issue #263) — run BEFORE the promotion to `master`

After this release a super user has no town admin power without an admin grant in that town.
Check the data first, so that no town and no person loses the last way in. Run the SQL as the
database owner, not as `harbor_app`: `users` forces RLS, and the app role reads one town only.

```sql
-- A. Towns with no active admin. Fix each one before the release.
SELECT t.slug FROM tenants t
WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.tenant_id = t.id AND u.role = 'admin' AND u.status = 'active');

-- B. Active super users with no admin row in a town. This is the access that goes away.
SELECT i.email, t.slug
FROM identities i CROSS JOIN tenants t
WHERE i.is_platform_admin AND i.status = 'active'
  AND NOT EXISTS (SELECT 1 FROM users u WHERE u.identity_id = i.id AND u.tenant_id = t.id
                  AND u.role = 'admin' AND u.status = 'active');

-- C. Where a super user acted as staff without a record. This is evidence of real use.
SELECT t.slug, f.actor_name, count(*) AS rows, max(f.occurred_at) AS last_seen
FROM activity_feed f JOIN tenants t ON t.id = f.tenant_id
WHERE f.actor_kind = 'staff' AND f.actor_user_id IS NULL
GROUP BY 1, 2 ORDER BY 1, 2;
```

- [ ] Staging first: run A, B and C.
- [ ] Confirm which users need town administrator access with the Town.
- [ ] Grant only the approved roles in the console. Check each town separately.
- [ ] Run A again. Verify the results against the approved list on staging and production.
- [ ] Validate on staging: sign in as the super user at `/ptown` without a grant (resident view,
      no "Manage harbor"). Grant. Sign in again (admin menu, no Platform group). Open the root
      (the console, with the quick link to the town).
- [ ] Put A, B and the grants in the body of the promotion pull request as a production step.
- [ ] After the release, run A again on production.
- [ ] Rollback: redeploy the previous build in Railway. No data changed except the grants,
      and the old code ignores them.

## A. Staging validation — slices 1+2 (GL registry, Connect, invoices) — BEFORE the next prod push

A Town reviewer checks the following on staging.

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
- [ ] **Accounts v2 event destination**: create a test-mode **Your account** destination
      with **thin** payloads at
      `https://web-staging-9cb1.up.railway.app/api/v1/webhooks/stripe-v2`; subscribe to
      `v2.core.account.updated`,
      `v2.core.account[configuration.merchant].capability_status_updated`,
      `v2.core.account[configuration.merchant].updated`,
      `v2.core.account[requirements].updated`,
      `v2.core.account[future_requirements].updated`, and `v2.core.account.closed`.
      Put that destination's secret in staging `STRIPE_V2_WEBHOOK_SECRET`. An unsigned POST
      returns 401; a delivered account event returns 200 and updates the Finances page.
- [ ] **Invoices**: price a permit type → apply as a test boater → grant → invoice appears
      on "My permits & applications" and at `/invoices/{id}`; the tracked invoice email reaches
      an approved test recipient with a working "View invoice" link.
- [ ] **Console Payments tab**: Invoices section lists it; create an ad-hoc invoice
      (New invoice → boater + GL-coded lines); record a check payment (invoice flips paid,
      lines stamped); void an open invoice; resend an email.

## B. Prod push preflight — every finance push

- [ ] Full gate green on the exact merge commit (`go test ./... -timeout 1500s` — the
      `internal/ingest` `TestOverviewRenderE2E` failure is a known local-GDAL issue, not a
      blocker; `pnpm --filter web test` + `build`).
- [ ] Staging deployed the same commit and section-A (or the current slice's) validation done.
- [ ] Migrations reviewed for prod data: 0061 (GL seed + FK swap), 0062, 0063 (invoice
      backfill wraps any existing owed charges — expected on prod: Provincetown's real
      owed charges become open invoices; verify counts after deploy), 0064, and 0065
      (replaces provisional v1 Connect booleans with fail-closed Accounts v2 state). **Before
      0065, `SELECT count(*) FROM tenant_stripe_accounts` must be `0`; 0065 deliberately
      refuses any legacy account mapping because Express dashboard/liability choices cannot
      be converted in place.** Before
      0064, group pending card payments by tenant + holder; if any holder has more than one,
      identify the Sessions in Stripe and expire/refund/reconcile them first. The migration
      intentionally refuses that ambiguous cutover. A 0064 rollback also refuses any
      session-less pending attempt; resolve or fail it before dropping its recovery fields.
- [ ] **GL code on every active product (the town's rule).** Before promoting: on each
      production municipality, find active permit types on the `UNASSIGNED` placeholder or an
      inactive GL code (the permit-type list shows "Needs a GL code"), and give each a real
      GL code. Until then, the next save of such a type is refused. Run as superuser to list
      them across tenants:

      ```sql
      SELECT t.slug, pt.name, g.code, g.active FROM permit_types pt JOIN gl_codes g ON g.id=pt.gl_code_id JOIN tenants t ON t.id=pt.tenant_id WHERE pt.active AND (NOT g.active OR upper(g.code)='UNASSIGNED');
      ```

      The result must be empty before the push.

## C. Prod verification — immediately AFTER the next prod push

- [ ] `curl https://pierkeeper.com/api/v1/health` → 200; tenant host loads.
- [ ] **Live Stripe v1 webhook config**: the endpoint at
      `https://harbormaster.boats/api/v1/webhooks/stripe` must listen to
      **events on Connected accounts** with
      `checkout.session.completed`, `checkout.session.expired`,
      `checkout.session.async_payment_succeeded`, `checkout.session.async_payment_failed`,
      `refund.created`, `refund.updated`, `refund.failed`, and `charge.refunded`.
      (Created manually in the dashboard — NOT yet verified. `STRIPE_WEBHOOK_SECRET` on
      Railway must match its signing secret.) Unsigned POST to the endpoint → 401 proves
      the secret is loaded.
      **How to verify Connect-scoping via the API** (learned the hard way on staging):
      retrieve the endpoint and check that **`application` is a `ca_…` id** — that is the
      marker of a connected-accounts endpoint. There is NO `connect` field on the
      retrieved object (it's create-only and not echoed back), so don't look for one:
      ```bash
      curl -s https://api.stripe.com/v1/webhook_endpoints/<we_id> -u "$KEY:" \
        | python3 -c "import json,sys; d=json.load(sys.stdin); print('connect-scoped:', bool(d.get('application')), '|', d['status'], '|', d['url'])"
      ```
- [ ] **Live Accounts v2 destination**: create the same Your-account/thin subscription from
      section A at `https://harbormaster.boats/api/v1/webhooks/stripe-v2`, store its unique
      secret as production `STRIPE_V2_WEBHOOK_SECRET`, and verify unsigned → 401 plus a
      dashboard test delivery → 200. Never reuse the staging destination or secret.
- [ ] `/admin/finances` on the prod tenant: GL registry shows codes seeded from real
      permit types; convenience-fee defaults present.
- [ ] Invoice backfill sanity: `SELECT count(*) FROM invoices` matches the number of
      (tenant, holder) pairs that had owed charges.
- [ ] Prod invoice email: grant (or renew) something real/priced → Postmark sends the
      invoice email with tracking; check the email-activity audit on the application.

## D. Live Stripe account — one-time, before Provincetown connects real banking

- [ ] **Accounts v2 available on the live platform:** confirm Accounts v2 merchant creation
      is enabled for the live Stripe account and complete any registration Stripe presents.
      Do this before a town clicks Connect; sandbox access does not prove live access.
- [ ] **Connect platform profile completed in the LIVE dashboard** (Stripe requires the
      platform questionnaire/branding before live Accounts v2 merchants can be created —
      the first real "Connect bank account" click fails politely until then).
- [ ] **Restricted key permissions** (`rk_live…`) — **now required for the next push**,
      which includes slice 3a: **Accounts v2 (read/write)**,
      **Account Sessions (write)**, **Checkout Sessions (read/write)**, **Refunds (write)**. A 403 from Stripe on Connect or
      Pay-online means the key is too narrow.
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
- [ ] **Payment methods shown (the `excluded_payment_method_types` swap):** choose **card**
      in the method chooser, then confirm the embedded form offers **card** (plus Apple/Google
      Pay and Link where the browser supports them) and **NOT** "US bank account", pay-by-bank,
      Klarna/Affirm/Afterpay, Cash App, Amazon Pay or PayPal. Choose **bank** on another
      invoice and confirm the form offers **only** "US bank account" (Link may still appear;
      Stripe cannot exclude it). A Stripe **400 naming `excluded_payment_method_types`**
      means an identifier in `excludedMethodsFor` is wrong: checkout would be fully broken,
      so exercise both methods on staging before any prod push.
- [ ] **Link is present, not excluded:** Link appearing is expected and correct — it is not
      an excludable type and settles like the card behind it.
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

## E8. Automated checks, review environments and smoke tests (one-time setup)

- [ ] Apply the Railway config in BOTH environments (it adds Wait for CI and keeps every
      variable): `railway link --environment staging` → `railway config plan` (expect 0 to
      destroy) → `railway config apply`; then the same for `production`.
- [ ] Turn on PR environments in the Railway project settings, with `staging` as the base
      environment.
- [ ] Set `PREVIEW_SEED_FROM_URL` on the staging `web` service to staging's superuser URL
      through its public TCP proxy (`altaria.proxy.rlwy.net:32689`). PR environments inherit
      it; staging itself ignores it. NEVER point it at production.
- [ ] Open a test PR into staging. Its environment deploys, the deploy log says
      "preview seed: copy done", and the PR's generated host shows the Provincetown map.
- [ ] Make the staging-only smoke account: create an account on
      `https://staging.pierkeeper.com/provincetown` with a non-personal address on
      `EMAIL_ALLOWLIST`. Add the repository secrets `SMOKE_EMAIL` and `SMOKE_PASSWORD`. Do
      NOT create this account on production.
- [ ] AI review sign-in: create a workload identity federation rule for this repository in
      the Claude Console and set the repository variables `ANTHROPIC_FEDERATION_RULE_ID` and
      `ANTHROPIC_ORGANIZATION_ID` (fallback: the secret `ANTHROPIC_API_KEY`).
- [x] Create the labels `no-issue` and `large-change` (the PR hygiene check reads them). Done 2026-10-25.
- [x] Turn on Dependabot alerts and security updates (Settings → Code security). Done 2026-10-25.
- [ ] After the next staging deploy, the Actions tab shows a green "Smoke tests" run.

## F. Post-launch (first real money)

- [ ] First live payment end-to-end with a real card for a small amount; confirm payout
      settles to the town's bank; refund it if it was a test transaction.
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
- [ ] Postmark invoice emails delivering (not spam-foldered) for real boaters.
- [x] **Rotation procedures documented (2026-09-28).** Postmark's is in AGENTS.md's
      email-tracking section (reset the variable AND update the webhook's `HttpAuth.Password`).
      All four Stripe secrets now have a runbook in AGENTS.md's finance section, including the
      ordering that matters: roll the v1 signing secret at Stripe FIRST with a delayed expiry
      (Stripe signs with both secrets during the overlap and our verifier checks every `v1`
      signature, so the switch is zero-downtime), and revoke a restricted API key only AFTER
      the new one is deployed and verified. Both include a signed-probe check.

### Embedded billing verification (2026-09-22)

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
