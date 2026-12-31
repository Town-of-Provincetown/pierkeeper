# Products and sales

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Products and counter sales (built; migration 0082, `internal/sales`)

A town sells more than permits: ice, bait, a pump-out, shower tokens, a day-dock fee. Staff
record each sale at a counter. The customer pays now, or the sale goes on the customer's
account and the town bills the account later. There is no card
reader, no stock count and no sales tax.

- **A sold line is an ordinary charge** (`charges.kind='product'`). So invoices, payments,
  part-payments, refunds, the accounting reports and the resident's charge reads work on it
  with no change. The line keeps `product_id`, `quantity`, `unit_price_cents`, `sale_id`,
  `on_account` and `sold_by_user_id`. `amount_cents = quantity × unit_price_cents`. The
  description is a snapshot, "Ice × 2 (bag @ $5.00)" (`sales.LineDescription`), and
  `gl_code` is the product's code text at the time of the sale (the snapshot rule).
- **Migration 0082** (tenant-scoped, RLS ENABLE+FORCE, `tenant_isolation`): `products`
  (`name` ≤ 100, unique per municipality in any case — `products_tenant_name_key ON
  (tenant_id, lower(name))`; `unit` ≤ 30, default "each"; `price_cents ≥ 0`; `gl_code_id`
  NOT NULL; `active`; `position`) and `sales` (one row per counter sale: customer, seller,
  `settlement` account|paid|pay_on_phone, `method` cash|check, `reference`, `invoice_id`,
  `total_cents`). `charges` gains the columns above, the kind `product`, a CHECK that a
  product line carries its product, quantity and unit price, and the partial index
  `idx_charges_unbilled_account` (owed, on account, no invoice). `users` (the internal town record)
  gains `account_allowed` (default false) and `account_limit_cents` (NULL = no limit). It
  grants `sales.record` to every existing admin. **Down** refuses while a product charge
  exists; otherwise it drops every (unsold) product, the sales rows and the account settings. Test: `db/migrate_products_sales_test.go`.
- **Products** (admin): `GET/POST /admin/products`, `PUT /admin/products/{id}` (partial;
  omitted fields are kept), `DELETE /admin/products/{id}`. Reads return `Product {id, name,
  unit, priceCents, glCodeId, glCode, glCodeUsable, active, position, saleCount}`. Rules:
  - **An active product needs a usable GL code** (`billing.GLCodeUsable`, the same rule as
    permit types) → 400 field `glCodeId` "Choose a GL code before making this product
    active." The service checks the RESULT of the write in the same tx
    (`GetProductGLState`, which reads the code `FOR SHARE` — the locking contract), so a
    refusal writes nothing. An inactive product may keep any GL code.
  - A name that is used (any case) → 409 field `name`. A negative price → 400 field
    `priceCents`. An unknown or cross-tenant GL code → 400 field `glCodeId`.
  - **Delete only a product that was never sold** (`saleCount` 0); a sold product → 409 "Ice
    has been sold, so it cannot be deleted. Make it inactive instead." The charges' RESTRICT
    FK is the backstop. Since migration `0156_soft_delete_config`, `DELETE /admin/products/{id}` sets `removed_at` instead of removing the row. Partial unique index `products_tenant_name_key` (`WHERE removed_at IS NULL`) lets staff reuse archived names. `GET /admin/products?archived=true` lists archived products, and `POST /admin/products/{id}/restore` (`{name?}`) restores a product with a 400 `name` field error on conflict (and clears `active` if its GL code is archived or inactive).
  - Audit `product.create`, `product.update` (from/to), `product.delete`, `product.restore`.
  - The GL registry counts products (`GLCode.productCount`), and deactivating a code that an
    ACTIVE product uses → 409 "Used by Ice. Give it another GL code first." (see "Finance").
- **Record a sale** — **`POST /admin/sales`** (`auth.RequirePermission(sales.record)`):
  `SaleRequest {customerUserId, lines: [{productId, quantity}] (1–50 lines, quantity 1–999),
  settlement: account|paid|pay_on_phone, method?: cash|check, reference?, note?}` →
  `SaleResult {saleId, totalCents, settlement, method?, invoiceId?, payment?: recorded,
  message?, customerUserId, customerName, accountUnpaidCents? (account only), lines:
  [{chargeId, productId, description, quantity, amountCents}]}`. ONE `WithTenantTx`
  (`sales.Service.RecordSale`):
  1. Lock the town record of the customer `FOR UPDATE` (`LockMemberAccount`), so two sales on
     account for one customer cannot both pass the limit. An unknown customer → 400 field
     `customerUserId`; a deactivated one → 400.
  2. Read every product `FOR SHARE` with its GL code. Unknown, inactive, or a GL code that is
     not usable → 400 field `lines[i].productId` ("Line 1: Bait is not on sale."). A $0.00
     sale → 400 field `lines`.
  3. **account:** the customer must have `account_allowed` → else 409 field `settlement`
     "Jane Doe cannot buy on account. Ask an admin to allow it, or take payment now." With a
     limit, the unpaid account total + this sale must not exceed it → else 409 "Jane Doe's
     account is at $280.00 of $300.00. This sale would make it $310.00." **The unpaid total
     counts every owed `on_account` product line, billed or not** (`AccountTotals`). The
     lines are written owed, `on_account`, with no invoice.
  4. **paid:** one invoice (`billing.CreateInvoiceTx`, memo "Counter sale"), then
     **`billing.RecordInvoicePaymentTx`** (cash|check + reference) in the SAME tx — the tx
     form of `RecordInvoicePayment`, so the sale and its payment are written together or not
     at all. `method` is required (400 field `method`). `payment` is `recorded`.
  5. **pay_on_phone:** the invoice stays open. AFTER the commit the handler emails it
     (`applications.Service.SendInvoice` with the note — `sales` does not import
     `applications`). A failed email still answers 200, with `message`. **A customer with no
     email address** (a person added with a phone only) cannot take this settlement: 400 field
     `settlement`, "This customer has no email address, so the invoice cannot be sent. Put it on
     account or take payment now." The Sell page disables the choice with "This customer has no
     email."
  6. Write the `sales` row and `admin_audit_log` `sale.record` (target = the customer).
  A pending online checkout of the customer (the `charges_no_active_checkout` trigger) → 409.
- **Find a customer.** The customer search (`web/src/people/CustomerPicker.tsx`) matches the name,
  the email, and the digits of the phone (3 digits or more). A typed phone or email with no match
  offers "+ New customer". A person with no email shows the phone as the label.
- **Void an account line:** the existing `POST /admin/charges/{id}/void`. For a product
  line the handler calls `sales.Service.VoidLine` first, which voids it with
  **`billing.VoidChargeTx`** (the tx form of `billing.Void`) and audits `sale.void_line` from
  the LOCKED row's values. An unbilled line has no invoice to sync; a billed line follows the
  invoice rules. Any other kind of charge is voided as before.
- **Lock order: invoice, then line.** `VoidChargeTx` and the per-charge `RecordPayment` read
  the line's invoice without a lock, lock that invoice, then lock the line. If a billing run
  put the line on an invoice in between, they return **`billing.ErrLockOrderChanged`** and
  the caller runs the whole tx again (**`billing.RetryOnLockOrder`**, up to 3 runs), so the
  new invoice is locked first.
- **A split product line stays a whole product line.** A part-payment splits an owed line
  (`InsertPaidPortion` + `ShrinkOwedCharge`). The paid portion copies `product_id`,
  `quantity`, `unit_price_cents`, `sale_id`, `on_account` and `sold_by_user_id`, so
  `charges_product_line_check` holds (`ReraiseRefundedPermitFees` copies them too). On a
  split line, `quantity` and `unit_price_cents` describe the ORIGINAL sale line and
  `amount_cents` is that portion only; the CHECK does not tie the amount to quantity × unit
  price. Before this, every part-payment of an invoice with a product line failed (a 500
  offline; on the card path, after Stripe had taken the money).
- **Customer accounts** (admin): `GET /admin/users/{id}/account` and `PUT
  /admin/users/{id}/account {allowed, limitCents?}` → `CustomerAccount {allowed,
  limitCents, unbilledCents, unbilledCount, unpaidCents, lines: [AccountLine {id (the charge
  id), description, amountCents, quantity, unitPriceCents, productId, createdAt}]}` (lines =
  the unbilled purchases, oldest first). An absent or null `limitCents` = no limit; a
  negative one → 400 field `limitCents`; unknown person → 404. A lower limit changes no
  purchase already made. Audit `member.account` (from/to).
- **Bill the accounts** (admin) — **`POST /admin/sales/bill-accounts?dryRun=`
  `{throughDate?, note?, chargeIds?, customerUserId?}`** → `BillAccountsResult {invoices,
  customers, totalCents, invoiceIds, items, dryRun, notEmailed}`. ONE tx: every unbilled owed
  `on_account` product line with `created_at <` the start of the next day (optionally narrowed
  to `chargeIds` and/or `customerUserId`), locked `FOR UPDATE` (a second run at the same
  time waits, then finds the lines on an invoice), grouped by customer → ONE invoice per
  customer (`CreateInvoiceTx`, memo "Account purchases through Oct 8, 2026"). An explicitly
  empty `chargeIds` array, a `uuid.Nil` identifier, or an unknown `customerUserId` returns
  400 (`ErrorResponse {message, field}`); already-billed, voided, or cross-tenant `chargeIds`
  are skipped by the locked RLS-scoped query.
  **`throughDate` is a calendar day in the `tz` query time zone** (IANA, default UTC, like
  `GET /admin/accounting/earned`; unknown → 400 field `tz`); default day = today in that
  zone. The result echoes `throughDate` and `timeZone`. After the commit the handler emails
  each invoice with the note **in a goroutine** (`context.WithoutCancel`; best-effort,
  failures logged), so the request returns at once. The invoice of a customer with no email
  address is made and not emailed; `notEmailed` counts those invoices (`BillResult.ToEmail`
  lists the others). Audit `sale.bill_accounts` (with `target_user_id` set when
  `customerUserId` is provided) and Logbook `sale.accounts_billed`. A run that
  finds nothing returns zeros and writes nothing (no audit row). `dryRun=true` counts and
  populates `items` (`BillAccountsItem {chargeId, customerUserId, customerName, description,
  amountCents, createdAt}`) with a read that takes NO lock (`ListUnbilledAccountLinesThroughForRead`),
  writes nothing and sends nothing.
- **Resident read, no record** — a signed-in person with no record in the town gets the zero account from **`GET /me/account`** (not 401). The read creates no record.
- **Resident read** — **`GET /me/account`** → `MyAccount {unbilledCents, unbilledCount,
  lines: [{description, amountCents, createdAt}]}` (no GL code). Billed purchases are on the
  person's invoices, as any other invoice. **`GET /charges/mine`'s `balanceCents` leaves out
  UNBILLED account lines** (`on_account` and no invoice): they are not due until billed.
  Each such line carries `Charge.onAccount: true` (set only on that read).
- **GL codes stay out of resident reads:** a product line goes through `chargeToAPI`, which
  omits `glCode` for a resident (see "Finance").
- **Errors:** `sales.Error {Status, Field, Message}`; the handlers turn it into
  `ErrorResponse`. Pure helpers (`Money`, `LineDescription`, `LimitMessage`,
  `NotAllowedMessage`, the request checks) are unit-tested in `sales/sales_test.go`.
- **Tests:** `api/sales_e2e_test.go` (products + GL rule + unique name + delete-in-use, GL
  deactivation refused by an active product + `productCount`, the permission gate, on
  account refused / allowed / over the limit / the limit counting billed lines, paid by
  check → paid invoice, pay on the phone → open invoice + email with the note, an inactive
  product refused, `/me/account` and the resident reads without GL codes, void an unbilled
  line + audit, bill accounts dry run / cut-off / one invoice per customer / emails / second
  run zero, audit rows), `db/migrate_products_sales_test.go`, `sales/sales_test.go`,
  `finance/gl_code_usage_test.go`.
- **Web (`web/src/sales/`).**
  - **Setup → Products** (`/admin/products`, "Products", `AdminProducts.tsx`): a List Page
    (`IndexPage` with `localDirectory`; tabs All, Active, Inactive and Archived; search by name or GL code;
    a filter for online sale; status Active, Inactive or "Needs a GL code") and one
    `ProductForm`, above the list, for create and edit. A click on a row opens the edit form.
    Create collapses into the list; edit autosaves with `useAutosave`
    and `SaveStatus`, and closes on `Done` (convention #18). **Active** is disabled with "Choose a GL code first."
    until a usable code is chosen (`glCodeUsable`); a new product turns Active on by itself
    when one is chosen. A field error shows under its input; a 409 with no field is a flash
    and an inline alert. Delete shows only on an unsold product.
  - **Work → Sell** (`/admin/sell`, "Sell", `SellPage.tsx`): behind
    `RequirePermission(sales.record)`; the nav item carries `permission: "sales.record"`
    and sits right after Issue a permit; the dark admin bar shows **"+ Sell"** beside
    "+ Issue a permit" only with the permission (`can(me, PERMISSION_RECORD_SALES)`).
    `?customer=` pre-fills the customer. Steps: Customer (the shared
    **`people/CustomerPicker.tsx`** — `CustomerSearch` + `ChosenCustomer`, extracted from
    Issue a permit, which uses it too; Sell passes no `onNew`, because a sale needs an
    existing customer), the account line from `GET /admin/users/{id}/account`
    (`accountLine`: "On account: $42.00 of $300.00" / "(no limit)" / "Cannot buy on
    account"); Products (active, GL-usable products as buttons with − / + and a quantity box staff can also type into — digits only, empty = 0, at most 999 — and a live total);
    Payment (radio: **Put on account** — disabled with "Jane Doe cannot buy on account." when
    not allowed, and the default when allowed; **Paid now** · Cash/Check + reference; **Pay
    on your phone** + an optional note). The button says what happens ("Put $10.00 on
    account", "Record sale · collect $10.00 check", "Email the invoice · $10.00"). The
    result panel states the outcome and the lines, watches a pay-on-phone invoice with the
    shared **`invoice/InvoiceWatch.tsx`** (moved out of Issue a permit), and offers "Another
    sale for Jane" / "New customer" / the customer / the invoice.
  - **Admin person page:** `CustomerAccountSection` (`AccountSections.tsx`): "May buy on
    account", the limit in dollars (empty = no limit), `SaveStatus`, the unpaid and the
    unbilled totals, and the unbilled lines each with a selection checkbox and **Void** (`POST
    /admin/charges/{id}/void`). Staff choose whether to leave items for batch billing or
    click **Bill now · $X.XX** to send one invoice for the checked items right away (with an
    optional note) and refresh the person's invoices. A **Sell** button (`/admin/sell?customer=`)
    shows with the permission.
  - **Payments tab:** "Bill account purchases" opens `BillAccountsPanel` (through date, note).
    "Check what will be billed" posts `?dryRun=true` → lists each unbilled purchase with a
    checkbox (all checked by default, plus **Clear all** / **Select all**) and updates the
    live summary ("This creates N invoices for M customers, $X.XX total.") → "Create and email N
    invoices" sends only the checked `chargeIds` and leaves unchecked items unbilled. Both
    calls send `tz=Intl.DateTimeFormat().resolvedOptions().timeZone`.
  - **Resident:** My account shows `MyAccountSection` ("On account: $42.00 · 3 purchases" +
    the lines) when something is unbilled; it is NOT in "Balance due". My permits leaves an
    unbilled `onAccount` charge out of "Other charges".
  - Tests: `sales/{AdminProducts,SellPage,AccountSections,BillAccountsPanel}.test.tsx`, the
    Sell nav cases in `nav/AppLayout.test.tsx`, the on-account case in
    `pages/MyApplications.test.tsx`; `internal/webui` routeTable has `/admin/sell` +
    `/admin/products`.

`SetAccountTx` (`sales/accounts.go`) holds the account-settings write (validate the limit, lock,
update, audit `member.account`) so that `SetAccount` and `auth.CreatePerson` share it inside
their own transactions.

## Products sold online (built; migration 0088, `internal/sales/shop.go`, `web/src/permitform/`)

A product the harbormaster marks **Sell online** shows under "What and where" beside the permits,
on the harbor map's side box and on `/apply` (the shared `ApplyQuickForm`). A signed-in customer pays now or
puts it on their account; a guest pays now with only an email.

- **The setting:** `products.online_sale` = `off` (default) | `members` (a signed-in customer) |
  `anyone` (anyone with an email). A product shows online only when it is ALSO active with a
  usable GL code (the counter rule). `Product`/`ProductInput`/`ProductUpdate.onlineSale`; the
  product form has a **Sell online** select and the list an **Online** badge.
- **The shop read:** public **`GET /shop/products`** (tenant host, sign-in optional, apex 404) →
  `[ShopProduct {id, name, unit, priceCents, buyers}]`. Never a GL code.
- **The purchase is recorded first, then paid.** **`POST /shop/purchases {lines, settlement:
  pay_now|account, email?}`** → 201 `PurchaseResult`. `sales.Service.RecordOnlinePurchase` runs
  the counter sale's transaction core (`recordSaleTx`, shared with `RecordSale`; the feed write
  stays with each caller): a `sales` row with settlement **`online`** (no seller) and an open
  invoice (memo "Online purchase"), or `account` lines under the counter rules (allowed, within
  the limit, the same 409 texts). A guest must give an email (400 `field: email`), may only pay
  now (400 `field: settlement`), and may buy only `anyone` products (400 `lines[i].productId`,
  "sign in to buy X" for a `members` one). The handler runs the cheap checks first, THEN mints
  the unclaimed account and town record of the guest (`auth.GetOrCreateMembershipCreated`; its `person.account_created`
  row is written in its own tx by `RecordGuestAccount`, so a purchase refused later keeps it).
  A signed-in identity with no record here gets one on the first purchase (`auth.EnsureTownRecordTx`). Feed `sale.purchased_online`
  (major, the resident as an explicit actor: `RecordActing` would name the system for a guest).
- **A guest pays through a purchase token.** `purchase_tokens` (tenant-scoped, RLS; invoice,
  holder, `token_hash`, `expires_at` = +2 h; the raw token lives only in the response and the
  browser). The five holder payment routes — `GET /invoices/{id}`, `/payment-options`,
  `POST /invoices/{id}/checkout`, `GET /checkout/status`, `POST /checkout/cancel` — sit in a
  group under **`auth.RequireAuthOrPurchaseToken(store)`**: a session as before, else a live
  **`X-Purchase-Token`** header puts a `PurchaseGrant {InvoiceID, HolderID, Email}` in the
  context (401 `ErrorResponse` "This purchase expired. Start again." otherwise). The handlers
  resolve the holder through ONE helper, `invoiceHolder(ctx, invoiceID)`: a grant acts for its
  ONE invoice and answers **404** for any other; status and cancel check the grant's invoice
  against the session's / the body's. Nothing else accepts the header. **A guest never learns
  who owns an email:** a guest's email may find an existing account, so the token's invoice read
  carries no holder fields (`invoiceToAPI(…, includeHolder=false)`), and a blocked person's
  email gets a general 400 `field: email` that does not name them. The web keeps the token
  in `sessionStorage` (`auth/purchaseToken.ts`), sends it on those five routes from the api
  client, and does not treat their 401 as a lost session.
- **Abandoned purchases:** `SweepAbandonedPurchases` (every 10 min per tenant from `main.go`;
  `ListAbandonedOnlinePurchases` + `InvoiceHasPendingCheckout`) voids an online purchase still
  open after 2 hours that **no payment ever touched** and that has no checkout pending, deletes
  its tokens, feed `sale.purchase_abandoned` (minor, system). An account purchase is never swept.
  "Touched" (`InvoiceTouchedByPayment`, checked again under the invoice lock) = a non-fee line
  that is paid or refunded or carries a `payment_id`, or an online payment on the invoice that
  succeeded, is processing, was refunded or has `ach_failed_at`. So an offline part-payment
  and a returned bank payment (its lines are owed again but keep `payment_id`) stay owed: the
  sweep once voided them, and forgave the debt the holder was just asked to pay.
- **The receipt:** ONE email kind `purchase` (`applications/purchase_email.go`, pure
  `purchaseEmailLines`): the lines, the total, "Paid by Visa •••• 4242" / the bank-clearing
  line / "This is on your account…", **"Show this email to the harbormaster's staff to collect
  your purchase."** and the invoice reference. An account purchase is emailed at once; a pay-now
  purchase when its invoice becomes PAID (`finance.SetPurchaseNotifier` →
  `SendPurchaseEmailForPayment`, called after the settlement commit and the card read, once per
  flip; `GetOnlineSaleForPayment` answers only for a paid online purchase, so a permit fee or a
  part-payment sends nothing). A holder with no password gets a claim link, untracked.
- **Web:** `useShop` (the basket; pure `shopLines`/`shopTotal`/`purchaseBody`/`shopGap`),
  `ShopSection` (`ProductsRow` under the permit chips via `PermitChoice.afterTypes` + `heading`
  "Permits", `Basket` over the shared `sales/ProductQuantityList`, `PurchaseDone`). Picking a
  product clears the permit and opens the basket; picking a permit clears the basket. Step 2
  asks a guest for an email only. A customer who may buy on account gets **Pay now · Put it on my
  account** radios with their account line (`GET /me/account` now carries `accountAllowed` +
  `limitCents`); the button says "Pay $10.00" or "Put $10.00 on my account". Pay opens the
  `InvoicePayPanel` in place (`purchase` prop → the result adds "Show this to the harbormaster's
  staff." + the reference and clears the token on dismiss). `/checkout/return` admits a guest
  holding a token (`RequireAuth allowPurchaseToken`) and sends them home.
- **Tests:** `db/migrate_online_products_test.go`, `sales/shop_test.go`,
  `auth/purchase_token_test.go`, `applications/purchase_email_test.go`,
  `api/shop_e2e_test.go` (the whole walk-through), the two kinds in `activity_feed_e2e_test.go`;
  web `permitform/{Shop.test.tsx,useShop.test.ts}`, `auth/purchaseToken.test.ts`,
  `sales/AdminProducts.test.tsx`, `pages/Harbor.test.tsx`.
