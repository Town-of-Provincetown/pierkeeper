# Permit Details (Tideline design)

**Date:** Dec 14, 2026
**Status:** Draft for review for #241 (`GH151-N01`). No application code changed.
**Input:** `web/src/record/PermitRecord.tsx` and child panels (`RecordDetails.tsx`, `RecordHistory.tsx`, `RecordPermitPanel.tsx`, `AdminReview.tsx`, `ApplicantCard.tsx`, `RecordCost.tsx`, `ThreadComposer.tsx`), `web/src/tideline/{DetailsLayout,FactsBox,StateBanner,FieldsBox}.tsx`, `web/src/activity/SubjectPills.tsx`, `docs/designs/details-pages/`, `docs/designs/vessel-details/`, `docs/designs/person-details/`, and `docs/design-system/brief.md`.
**Design system:** `docs/design-system/` and `web/src/tideline/`
**Mockup / editable source:** `docs/designs/permit-details/mockup.html`

This folder holds the Tideline design handoff for moving `PermitRecord` (`/console/permits/:key`, `/console/applications/:id`, and `/permits/:key`) onto the shared `DetailsLayout` pattern (`#241`).

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| `screens/permit-admin-desktop.png` | Admin permit record · desktop | 1440 px | Admin · Application (`2026-0005`, `Awaiting applicant`) | Depth 3 Desk Console sheet with `StateBannerGroup`, full-width `FactsBox` + nautical mini-chart, 1/3 left column (`FieldsBox` with `No`/`0`/`Unknown · Add`, `RecordConditions`, `ApplicantCard`, `VesselCard`), and 2/3 right column (`OutstandingRequirements`, `AdminReview` + draggable pin `Placement` map, `RecordPermitPanel`, `RecordHistory` Logbook with `#211` `SubjectPills`, `EmailStatusTimeline`, and `ThreadComposer`). |
| `screens/permit-admin-phone.png` | Admin permit record · phone | 390 px | Admin · Application (`2026-0005`, `Awaiting applicant`) | Dock-first single-column reading order: sticky bar (`44 px` touch targets), `StateBannerGroup`, `FactsBox` first with mini-chart, Column A (`FieldsBox`, `RecordConditions`, `ApplicantCard`, `VesselCard`), then Column B (`OutstandingRequirements`, `AdminReview`, `RecordPermitPanel`, `RecordHistory` Logbook). |
| `screens/permit-customer-desktop.png` | Customer permit record · desktop | 1440 px | Customer · Granted (`#M-114`, `Lapses soon` + `$420.00 due`) | Depth 2 Glass Task sheet (`ResidentBar` with `$420.00 due` pill), `StateBannerGroup`, `FactsBox` + `LocationMap`, 1/3 left column (`FieldsBox` read-only, `RecordConditions`, `InsuranceSection`), and 2/3 right column (`RenewPanel`, `RecordCost` with pay action, `RecordHistory` with customer-scoped `#211` `SubjectPills` omitting `/moorings/:id`, and `ThreadComposer`). |
| `screens/permit-customer-phone.png` | Customer permit record · phone | 390 px | Customer · Granted (`#M-114`, `Lapses soon` + `$420.00 due`) | Zero-margin Task sheet with sticky header, full-width `StateBannerGroup` actions (`44 px` height), `FactsBox` first, Column A (`FieldsBox`, `RecordConditions`, `InsuranceSection`), then Column B (`RenewPanel`, `RecordCost`, `RecordHistory` + `ThreadComposer`). |

## 2. Main design decisions

1. **One record, two contexts on `DetailsLayout`:** `/console/permits/:key` and `/console/applications/:id` render inside the Depth 3 Desk Console shell; `/permits/:key` renders inside the Depth 2 Glass Task sheet. Both use `DetailsLayout` with `StateBannerGroup` above a full-width `FactsBox`, a 1/3 left column, and a 2/3 right column (`lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]`) with no `Arrange boxes` control.
2. **Facts first on 390 px phones:** On `390 px` screens, `StateBannerGroup` and `FactsBox` appear immediately below the sticky bar, followed by Column A (`FieldsBox`, `RecordConditions`, related record cards) and Column B (action panels, payments, and `Logbook`) in reading order. All interactive buttons, inputs, selects, and filter pills meet the `44 px` (`min-h-11`) dock touch target.
3. **Chart magenta (`#C8197C`) marks only what needs a person to act:** Primary decision and payment actions (`Approve & place mooring`, `Request reply`, `Record payment`, `Pay $420.00`, `Renew`, `Submit requirements`), `StateGlyph` action states (`Awaiting applicant`, `Lapses soon`, `$420.00 due`, `Asked for a reply`), and urgent banner left borders use `#C8197C`. Everything else stays Abyss (`#0D1B1E`) and Slate (`#3F5157`) ink on Paper (`#FBFCFB`).
4. **Shape-first `StateGlyph` badges:** Statuses pair SVG glyph shapes (`held` dot, `open` ring, `asked_for` halo dot, `lapses_soon` ringed dot) with their visible text words.
5. **`FieldsBox` null/boolean/zero fidelity:** `FieldsBox` keeps boolean `false` (`No`), numeric `0` (`0`), and missing values (`Unknown`, or `Unknown · Add` when editable) visually distinct. Inline `Edit` and `Add` open `FormShell` autosave (`useAutosave` + `SaveStatus`).
6. **Preserved Admin & Customer workflows:** Admin retains `AdminReview` (permit number, `Approve & place mooring` / `Approve & issue permit`, `Grant conditionally` prompt for incomplete profiles, `Propose changes`, `Waitlist`, `Reject`, HM-assigned fields, special conditions, and draggable-pin `Placement` map), `RecordPermitPanel` (`Assign #`, inline `PermitActions` `Refund`/`Revoke` `ActionMenu`, `InvoiceRow`), `ApplicantCard` (with inline `ProfileForm`), and `VesselCard`. Customer retains `OutstandingRequirements` (`DynamicField` + `Submit requirements`), `ReviewYourInfo`, `RenewPanel`, `RecordCost` (with inline `InvoicePayPanel`), and `InsuranceSection`.
7. **Unified `RecordHistory` Logbook with `#211` `SubjectPills` and `ThreadComposer`:** `Logbook` places `ThreadComposer` (`MessageComposer` with `Ask for a reply` for Admin and emphasized reply prompt for `awaiting_applicant` Customers) above local-day grouped entries (newest first). `#211` `SubjectPills` omit self-scope IDs (`permit`/`application`) and hide `mooring` pills in Customer mode (`PERSONAL_ROUTE_PATTERNS.mooring = null`). Admin messages preserve expandable `EmailStatusTimeline` telemetry.
8. **Explicit non-normal states:** `mockup.html` models `Loading`, `Error` (`Try again`), and `Denied` (not found for Admin, or non-holder Admin notice with `Open it in the admin view →`).

## 3. Tweaks

Open `docs/designs/permit-details/mockup.html` in any browser to test interactive states:

- **Toolbar controls:** Switch `Viewport` (`Desktop (1440 px)`, `Phone (390 px)`), `Viewer` (`Admin`, `Customer`), `Phase` (`Application (2026-0005)`, `Granted (M-114)`), and `State` (`Normal`, `Loading`, `Error`, `Denied`).
- **Interactive flows:** Click `Edit` or `Unknown · Add` on `Permit details` (`FieldsBox`) to test inline autosave (`Saving…` → `Saved ✓`), click `Approve & place mooring` or `Grant conditionally` in `AdminReview`, toggle `Revoke permit` inline `ActionMenu` in `RecordPermitPanel`, click `Pay $420.00` or `Renew` in Customer view, filter the `Logbook`, expand `Opened · Oct 20, 2026` email telemetry, or send a reply in `ThreadComposer`.
- **URL query parameters:** `?viewport=desktop|phone`, `?viewer=admin|customer`, `?phase=application|granted`, `?state=normal|loading|error|denied`, and `?chrome=0` (hides the prototype toolbar for clean screenshots).

## 4. Fits with

- **Issue `#241` (`GH151-N01`):** Provides the Tideline page design required before migrating `web/src/record/PermitRecord.tsx` onto `DetailsLayout` after `#161` (`U01`), `#171` (`U05`), and `#211` (`C05`).
- **Design brief (`docs/design-system/brief.md`):** Uses Tideline colors (`Abyss`, `Slate`, `Muted`, `Paper`, `Fog`, `Line`, `Shoal`, `Deep`, `Land`, `Chart magenta`), `Geist` / `Geist Mono` typography, tabular figures, shape-first `StateGlyph` pills, Depth 3 Desk (Admin) and Depth 2 Task (Customer) surfaces, and role terminology (`Admin`, `Customer`, `Authority`).
- **Sibling Details pages (`docs/designs/vessel-details/`, `docs/designs/person-details/`, `docs/designs/details-pages/`):** Matches `DetailsLayout` (`FactsBox` full-width header, 1/3 left / 2/3 right desktop grid, `FactsBox` first on phone, `FieldsBox` null/zero rules, `StateBannerGroup`, and `Logbook` composer-first ordering).

## 5. Not designed yet

- New backend payment or refund flows beyond existing `InvoiceRow` / `InvoicePayPanel` / `PermitActions`.
- Multi-location or multi-vessel split permits (single permit location in `FactsBox` matches current `PermitView` schema).
- Configured SMS channel controls (`#70`).

## 6. Data in the mockups

All records in `mockup.html` and `screens/` are synthetic sample data:

- **People & staff:** Maria Costa, Dana Reyes.
- **Vessel & mooring:** *Blue Heron* (2019 Sportsman 231 Heritage, 23 ft, `MS 4821 AB`), mooring `M-114` (`42.04912, -70.18345`), Harborline Mutual policy `HL-2208841`.
- **Identifiers & amounts:** Application `2026-0005`, permit `#M-114`, invoices `INV-2026-0018` (`$25.00`) and `INV-2026-0042` (`$420.00`), `555` phone numbers, and `example.com` emails.

## 7. Changes

- Dec 14, 2026: created Tideline Permit Details design handoff (`README.md`, `mockup.html`, and 4 PNGs in `screens/`) for `#241`.
