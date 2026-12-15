# Waitlist Entry Details (Tideline design)

**Date:** Dec 15, 2026
**Status:** Draft for review for [#222](https://github.com/Town-of-Provincetown/pierkeeper/issues/222) (`GH151-N04`). No application code changed.
**Input:** [`web/src/pages/AdminConsole.tsx`](../../../web/src/pages/AdminConsole.tsx), [`web/src/pages/MyApplications.tsx`](../../../web/src/pages/MyApplications.tsx), [`web/src/pages/PublicWaitlist.tsx`](../../../web/src/pages/PublicWaitlist.tsx), [`web/src/record/PermitRecord.tsx`](../../../web/src/record/PermitRecord.tsx), [`backend/internal/applications/waitlist.go`](../../../backend/internal/applications/waitlist.go), [`backend/internal/applications/activity.go`](../../../backend/internal/applications/activity.go), [`backend/queries/waitlist.sql`](../../../backend/queries/waitlist.sql), [`docs/architecture/applications.md`](../../architecture/applications.md), [`docs/designs/details-pages/README.md`](../details-pages/README.md), [`docs/designs/permit-details/README.md`](../permit-details/README.md), and issues [#184](https://github.com/Town-of-Provincetown/pierkeeper/issues/184), [#203](https://github.com/Town-of-Provincetown/pierkeeper/issues/203), and [#222](https://github.com/Town-of-Provincetown/pierkeeper/issues/222).
**Design system:** [`docs/design-system/`](../../design-system/README.md) and [`web/src/tideline/`](../../../web/src/tideline/DetailsLayout.tsx)
**Mockup / editable source:** [`docs/designs/waitlist-entry-details/mockup.html`](./mockup.html)

This folder holds the Tideline design handoff for Waitlist Entry Details ([#222](https://github.com/Town-of-Provincetown/pierkeeper/issues/222)). Admins open it from `/console/waitlists` and Customers open it from `/applications`.

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [`screens/waitlist-admin-desktop.png`](./screens/waitlist-admin-desktop.png) | Waitlist Entry · desktop | 1440 px | Admin · Waitlisted (`2025-0041`, `#6 of 41`) | Depth 3 Desk Console sheet with `Offer spot` banner and `FactsBox`. Column A holds `Entry details` (`Schema pending` fields and HM internal note), `Public waitlist`, `Applicant`, and `Vessel`. Column B holds `Offer history`, `Fees`, and `Logbook`. |
| [`screens/waitlist-admin-phone.png`](./screens/waitlist-admin-phone.png) | Waitlist Entry · phone | 390 px | Admin · Waitlisted (`2025-0041`, `#6 of 41`) | Single-column dock layout with `44 px` touch targets. `StateBannerGroup` and `FactsBox` appear first. Column A stacks above Column B. |
| [`screens/waitlist-offered-desktop.png`](./screens/waitlist-offered-desktop.png) | Waitlist Entry · desktop | 1440 px | Admin · Offered (`2025-0041`, `#2 of 41`, `M-084`) | Active `Offered · Mooring M-084` banner and mini-chart pin preview in `FactsBox`. `Offer history` lists the active offer and one prior declined-stay event. `Logbook` shows email telemetry and the `Internal note:` row. |
| [`screens/waitlist-customer-desktop.png`](./screens/waitlist-customer-desktop.png) | Waitlist Entry · desktop | 1440 px | Customer · Offered (`2025-0041`, `#2 of 41`, `M-084`) | Depth 2 Glass Task sheet (`My permits & applications`) with offer response buttons and `Your offer` card. Shows read-only `Entry details`, `Waitlist fee`, and `Messages & history`. Omits HM notes, email telemetry, and other applicants. |
| [`screens/waitlist-customer-phone.png`](./screens/waitlist-customer-phone.png) | Waitlist Entry · phone | 390 px | Customer · Offered (`2025-0041`, `#2 of 41`, `M-084`) | Zero-margin Task sheet with sticky bar and full-width `44 px` offer buttons. `FactsBox` appears first with the mini-chart. Column A stacks above Column B. |
| [`screens/waitlist-denied-desktop.png`](./screens/waitlist-denied-desktop.png) | Waitlist Entry · desktop | 1440 px | Denied (`403`) | Non-Admin guard view (`403 · Access denied`) without Console chrome or private entry IDs. States that public `/waitlists` omits private record IDs. |

## 2. Main design decisions

1. **Server-computed queue rank and waiting date:** `FactsBox` and `Entry details` show queue rank and `Waiting since` from server queries. The server sorts all `waitlisted` and `offered` entries by `waitlisted_at ASC NULLS LAST, id ASC` before filtering. Missing `waitlisted_at` shows `Unknown`.
2. **Reuse application identifiers with distinct Admin and Customer views:** Waitlist entries reuse `permit_applications` IDs and `YYYY-NNNN` references across `/console/waitlists` and `/applications`. Admin uses Depth 3 Desk Console (`returnTo` keeps filters). Customer uses Depth 2 Glass Task.
3. **Admin `Offer` and `Public waitlist` controls stay inline:** Admin clicks `Offer spot` (`waitlisted` → `offered`) from the top action banner. Admin toggles `Suppress row` or `Redact` checkboxes (`Name`, `Vessel`, `Length`, `Waiting date`) in `Public waitlist`. Public `/waitlists` never links private IDs.
4. **Offer history shows `offered` and declined-stay transitions:** `Offer history` lists transitions from `permit_application_events` in plain English without raw JSON keys. In backend state (`stay: true`), `waitlisted_at` and queue rank stay unchanged (`rejected_mooring_offers` increases by `1`).
5. **Customer view strips Admin-only internals:** Customer views omit internal notes, email telemetry, `Public waitlist` controls, other applicants, and `/console/moorings/:id` pills ([#211](https://github.com/Town-of-Provincetown/pierkeeper/issues/211)). Offer buttons state outcomes for `Accept offer`, `Decline (stay on list)`, and `Decline (remove me)` (`stay: false`).
6. **`Schema pending` fields stay visibly unbuilt (`I38`, `I40`, [#53](https://github.com/Town-of-Provincetown/pierkeeper/issues/53)):** `Rate class` (`I38`) and `This season` (`I40`, [#53](https://github.com/Town-of-Provincetown/pierkeeper/issues/53)) render as `— · Schema pending`. The UI never guesses values from `updated_at` or addresses. `FieldsBox` keeps `No`, `0`, and `Unknown · Add` distinct.

## 3. Tweaks

Open [`docs/designs/waitlist-entry-details/mockup.html`](./mockup.html) in a browser to test interactive states.

- **Toolbar controls:** Switch `Viewport` (`Desktop`, `Phone`), `Viewer` (`Admin`, `Customer`), `Phase`, and `State`.
- **Offer transitions:** Click `Offer spot` as Admin to move the entry to `Offered`. Click Customer offer buttons to test outcomes.
- **Inline edits and logs:** Toggle `Public waitlist` checkboxes to trigger `SaveStatus` (`Saving…` → `Saved ✓`). Edit `Entry details`, expand email telemetry, or send a message.
- **URL parameters:** Pass `?viewport=desktop|phone`, `?viewer=admin|customer`, `?phase=waitlisted|offered`, `?state=normal|loading|error|denied`, and `?chrome=0`.

## 4. Fits with

- **Issues [#184](https://github.com/Town-of-Provincetown/pierkeeper/issues/184), [#203](https://github.com/Town-of-Provincetown/pierkeeper/issues/203), and [#222](https://github.com/Town-of-Provincetown/pierkeeper/issues/222):** Defines the Tideline Details view for single entries from `/console/waitlists` ([#203](https://github.com/Town-of-Provincetown/pierkeeper/issues/203)) and `/applications`. Aligns with [`docs/architecture/applications.md`](../../architecture/applications.md).
- **Design brief ([`docs/design-system/brief.md`](../../design-system/brief.md)):** Uses Tideline colors, `Geist` / `Geist Mono`, and tabular numerals for ranks, dates, and money. `StateGlyph` marks `Waitlisted`, `Offered`, and `Paid` across Depth 3 Desk and Depth 2 Task.
- **Sibling Details pages ([`docs/designs/permit-details/`](../permit-details/README.md), [`docs/designs/details-pages/`](../details-pages/README.md)):** Reuses `DetailsLayout`, `FactsBox`, `FieldsBox`, `StateBannerGroup`, `ApplicantCard`, `VesselCard`, `RecordCost`, and `RecordHistory`.

## 5. Not designed yet

- **Rate class ([#160](https://github.com/Town-of-Provincetown/pierkeeper/issues/160) `I38`):** `Rate class` stays `— · Schema pending` until `rate_classes` tables and assignments ship.
- **Seasonal waitlist renewals ([#160](https://github.com/Town-of-Provincetown/pierkeeper/issues/160) `I40`, [#53](https://github.com/Town-of-Provincetown/pierkeeper/issues/53)):** `This season` renewal status stays `— · Schema pending` until seasonal renewal schema ships.
- **Per-mooring-field queue partitioning ([#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4)):** Waitlist entries currently queue by `permit_type_id`. Field-scoped queue labels appear once [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4) lands.
- **Offer expiration deadline timer:** `permit_applications` has no offer-expiry column today. Offer rows show timestamps and actor history without invented countdown clocks.

## 6. Data in the mockups

All records in [`mockup.html`](./mockup.html) and [`screens/`](./screens/) are synthetic sample data.

- **Authority & staff:** Provincetown Harbor, Dana Reyes.
- **Applicant & vessel:** Maria Costa (`maria.costa@example.com`, `(508) 555-0142`), *Blue Heron* (2019 Sportsman 231, 23 ft, draft `1.8 ft`, `MS 4821 AB`).
- **Identifiers & amounts:** Application `2025-0041`, mooring `M-084` (`42.0484, -70.1842`), and invoice `INV-2025-0091` (`$25.00`, `Paid`). Queue ranks are `#6 of 41` and `#2 of 41`.

## 7. Changes

- Dec 15, 2026: isolated `403` guard view and set `44 px` phone targets for [#222](https://github.com/Town-of-Provincetown/pierkeeper/issues/222). Replaced raw code tokens in UI text and aligned §1 screen notes.
- Dec 15, 2026: created Tideline Waitlist Entry Details design handoff ([`README.md`](./README.md), [`mockup.html`](./mockup.html), and 6 PNGs) for [#222](https://github.com/Town-of-Provincetown/pierkeeper/issues/222) (`GH151-N04`).
