# Waitlist Entry Details (Tideline design)

**Date:** Dec 15, 2026
**Status:** Draft for review for [#222](https://github.com/Town-of-Provincetown/pierkeeper/issues/222) (`GH151-N04`). No application code changed.
**Input:** [`web/src/pages/AdminConsole.tsx`](../../../web/src/pages/AdminConsole.tsx), [`web/src/pages/MyApplications.tsx`](../../../web/src/pages/MyApplications.tsx), [`web/src/pages/PublicWaitlist.tsx`](../../../web/src/pages/PublicWaitlist.tsx), [`web/src/record/PermitRecord.tsx`](../../../web/src/record/PermitRecord.tsx), [`backend/internal/applications/waitlist.go`](../../../backend/internal/applications/waitlist.go), [`backend/internal/applications/activity.go`](../../../backend/internal/applications/activity.go), [`backend/queries/waitlist.sql`](../../../backend/queries/waitlist.sql), [`docs/architecture/applications.md`](../../architecture/applications.md), [`docs/designs/details-pages/README.md`](../details-pages/README.md), [`docs/designs/permit-details/README.md`](../permit-details/README.md), and issues [#184](https://github.com/Town-of-Provincetown/pierkeeper/issues/184), [#203](https://github.com/Town-of-Provincetown/pierkeeper/issues/203), and [#222](https://github.com/Town-of-Provincetown/pierkeeper/issues/222).
**Design system:** [`docs/design-system/`](../../design-system/README.md) and [`web/src/tideline/`](../../../web/src/tideline/DetailsLayout.tsx)
**Mockup / editable source:** [`docs/designs/waitlist-entry-details/mockup.html`](./mockup.html)

This folder holds the Tideline design handoff for the Waitlist Entry Details adapter ([`#222`](https://github.com/Town-of-Provincetown/pierkeeper/issues/222)) opened from `/console/waitlists` (Admin) and `/applications` (Customer).

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [`screens/waitlist-admin-desktop.png`](./screens/waitlist-admin-desktop.png) | Waitlist Entry · desktop | 1440 px | Admin · Waitlisted (`2025-0041`, `#6 of 41`) | Depth 3 Desk Console sheet with `StateBannerGroup` (`Offer spot`), `FactsBox` (`#6 of 41`, waiting date, vessel, holder contacts), 1/3 left column (`Entry details` with `Rate class` and `This season` marked `— · Schema pending`, `Public waitlist` suppression/redaction controls, `Applicant`, `Vessel`), and 2/3 right column (`Offer history`, `Fees`, `Logbook` with email telemetry and internal HM note). |
| [`screens/waitlist-admin-phone.png`](./screens/waitlist-admin-phone.png) | Waitlist Entry · phone | 390 px | Admin · Waitlisted (`2025-0041`, `#6 of 41`) | Single-column dock layout: sticky bar (`44 px` touch targets), `StateBannerGroup`, `FactsBox` first, Column A (`Entry details`, `Public waitlist`, `Applicant`, `Vessel`), then Column B (`Offer history`, `Fees`, `Logbook`). |
| [`screens/waitlist-offered-desktop.png`](./screens/waitlist-offered-desktop.png) | Waitlist Entry · desktop | 1440 px | Admin · Offered (`2025-0041`, `#2 of 41`, `M-084`) | Active offer banner (`Offered · Mooring M-084`), mini-chart pin preview in `FactsBox`, `Offer history` showing the current offer and an earlier declined-stay (`stay: true`) event that preserved `waitingSince` and rank, and updated `Declined mooring offers: 1`. |
| [`screens/waitlist-customer-desktop.png`](./screens/waitlist-customer-desktop.png) | Waitlist Entry · desktop | 1440 px | Customer · Offered (`2025-0041`, `#2 of 41`, `M-084`) | Depth 2 Glass Task sheet (`My permits & applications`), Chart magenta `Accept offer` / `Decline (stay on list)` / `Decline (remove me)` actions, `Your offer` card explaining each outcome, read-only `Entry details`, `Waitlist fee`, and customer-safe `Messages & history` without internal HM notes, email telemetry, or other applicants. |
| [`screens/waitlist-customer-phone.png`](./screens/waitlist-customer-phone.png) | Waitlist Entry · phone | 390 px | Customer · Offered (`2025-0041`, `#2 of 41`, `M-084`) | Zero-margin Task sheet with sticky bar, full-width `44 px` offer response buttons, `FactsBox` first with offered mooring mini-chart, Column A, and Column B. |
| [`screens/waitlist-denied-desktop.png`](./screens/waitlist-denied-desktop.png) | Waitlist Entry · desktop | 1440 px | Denied (`403`) | Access refusal card (`403`) for non-owner Customers or unauthorized viewers, stating that personal views show only own entries and public `/waitlists` never links private record IDs. |

## 2. Main design decisions

1. **Server-computed queue rank and waiting date:** `FactsBox` and `Entry details` show the rank (`#6 of 41`) and `Waiting since` date from server queries. The server sorts all `waitlisted` and `offered` entries by `waitlisted_at ASC NULLS LAST, id ASC` before filtering. Missing `waitlisted_at` shows `Unknown`.
2. **Reuse application identifiers with distinct Admin and Customer views:** Waitlist entries reuse `permit_applications` IDs and `YYYY-NNNN` references across `/console/waitlists` and `/applications`. Admin uses Depth 3 Desk Console (`returnTo` preserves filters, and `/console/permits?tab=waitlists` keeps working). Customer uses Depth 2 Glass Task.
3. **Admin `Offer` and `Public waitlist` controls stay inline:** Admin can click `Offer spot` (`waitlisted` → `offered`) from the top action banner. Admin can also toggle `Suppress row` or `Redact` checkboxes (`Name`, `Vessel`, `Length`, `Waiting date`) in the `Public waitlist` card. Public `/waitlists` never exposes or links private IDs.
4. **Offer history shows `offered` and declined-stay transitions:** The `Offer history` card lists transitions from `permit_application_events` with actor labels (`System`, `Harbormaster`, `Applicant`). When an applicant declines with `stay: true`, `waitlisted_at` and queue rank stay unchanged (`rejected_mooring_offers` increases by `1`).
5. **Customer view strips Admin-only internals:** Customer views omit internal harbormaster notes, email telemetry, `Public waitlist` controls, other applicants, and `/console/moorings/:id` pills (`#211`). Offer actions state exact outcomes for `Accept offer`, `Decline (stay on list)`, and `Decline (remove me)` (`stay: false` withdraws and voids owed fees).
6. **`Schema pending` fields stay visibly unbuilt (`I38`, `I40`, `#53`):** `Rate class` (`I38`) and `This season` (`I40`, `#53`) render as `— · Schema pending` in `FieldsBox`. The UI never guesses values from `updated_at` or addresses. `FieldsBox` keeps `false` (`No`), `0` (`0`), and missing values (`Unknown · Add`) distinct.

## 3. Tweaks

Open [`docs/designs/waitlist-entry-details/mockup.html`](./mockup.html) in any browser to test interactive states:

- **Toolbar controls:** Switch `Viewport` (`Desktop (1440 px)`, `Phone (390 px)`), `Viewer` (`Admin`, `Customer`), `Phase` (`Waitlisted (#6)`, `Offered (M-084)`), and `State` (`Normal`, `Loading`, `Error`, `Denied (403)`).
- **Interactive flows:** Click `Offer spot` as Admin to move `#6` to `Offered`. Click `Accept offer`, `Decline (stay on list)`, or `Decline (remove me)` as Customer. Toggle `Suppress row` and `Redact` checkboxes to trigger `SaveStatus` (`Saving…` → `Saved ✓`). Edit `Entry details` (`FieldsBox`), expand email telemetry in Admin `Logbook`, or post a message.
- **URL query parameters:** `?viewport=desktop|phone`, `?viewer=admin|customer`, `?phase=waitlisted|offered`, `?state=normal|loading|error|denied`, and `?chrome=0` (hides the prototype toolbar for screenshots).

## 4. Fits with

- **Issues [`#184`](https://github.com/Town-of-Provincetown/pierkeeper/issues/184), [`#203`](https://github.com/Town-of-Provincetown/pierkeeper/issues/203), and [`#222`](https://github.com/Town-of-Provincetown/pierkeeper/issues/222):** Defines the Tideline Details view for single entries from `/console/waitlists` (`#203`) and `/applications`, aligned with [`docs/architecture/applications.md`](../../architecture/applications.md).
- **Design brief ([`docs/design-system/brief.md`](../../design-system/brief.md)):** Uses Tideline colors, `Geist` / `Geist Mono`, and tabular numerals for ranks, dates, and money. `StateGlyph` marks `Waitlisted` (`open`), `Offered` (`offered` magenta ring), and `Paid` (`held` dot) across Depth 3 Desk and Depth 2 Task.
- **Sibling Details pages ([`docs/designs/permit-details/`](../permit-details/README.md), [`docs/designs/details-pages/`](../details-pages/README.md)):** Reuses `DetailsLayout`, `FactsBox`, `FieldsBox`, `StateBannerGroup`, `ApplicantCard`, `VesselCard`, `RecordCost`, and `RecordHistory`.

## 5. Not designed yet

- **Rate class (`#160` `I38`):** `Rate class` remains `— · Schema pending` until `rate_classes` tables and assignments exist.
- **Seasonal waitlist renewals (`#160` `I40`, `#53`):** `This season` renewal status remains `— · Schema pending` until the seasonal renewal schema ships.
- **Per-mooring-field queue partitioning (`#4`):** Currently all waitlist entries queue by `permit_type_id`; field-scoped queue labels appear once `#4` lands.
- **Offer expiration deadline timer:** `permit_applications` has no offer-expiry column today; offer rows record offer timestamps and actor history without invented countdown clocks.

## 6. Data in the mockups

All records in `mockup.html` and `screens/` are synthetic sample data:

- **Authority & staff:** Provincetown Harbor, Dana Reyes.
- **Applicant & vessel:** Maria Costa (`maria.costa@example.com`, `(508) 555-0142`), *Blue Heron* (2019 Sportsman 231 Heritage, 23 ft, draft `1.8 ft`, `MS 4821 AB`).
- **Identifiers & amounts:** Application `2025-0041`, mooring `M-084` (`42.0484, -70.1842`), waitlist fee invoice `INV-2025-0091` (`$25.00`, `Paid`), queue ranks `#6 of 41` and `#2 of 41`.

## 7. Changes

- Dec 15, 2026: created Tideline Waitlist Entry Details design handoff (`README.md`, `mockup.html`, and 6 PNGs in `screens/`) for `#222` (`GH151-N04`).
