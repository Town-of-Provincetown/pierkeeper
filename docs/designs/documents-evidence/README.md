# Document Evidence Verification (Tideline design)

**Date:** Dec 16, 2026
**Status:** Draft for review for [#243](https://github.com/Town-of-Provincetown/pierkeeper/issues/243) (`GH151-X06`). No application code changed.
**Input:** [`web/src/tideline/DocumentsBox.tsx`](../../../web/src/tideline/DocumentsBox.tsx), [`web/src/tideline/StateGlyph.tsx`](../../../web/src/tideline/StateGlyph.tsx), [`web/src/tideline/FactsBox.tsx`](../../../web/src/tideline/FactsBox.tsx), [`web/src/tideline/DetailsLayout.tsx`](../../../web/src/tideline/DetailsLayout.tsx), [`web/src/ui/DocumentField.tsx`](../../../web/src/ui/DocumentField.tsx), [`web/src/people/PersonPage.tsx`](../../../web/src/people/PersonPage.tsx), [`web/src/vessels/VesselPage.tsx`](../../../web/src/vessels/VesselPage.tsx), [`backend/migrations/0137_typed_evidence.up.sql`](../../../backend/migrations/0137_typed_evidence.up.sql), [`backend/internal/documents/evidence.go`](../../../backend/internal/documents/evidence.go), [`docs/designs/details-pages/README.md`](../details-pages/README.md), [`docs/designs/person-details/README.md`](../person-details/README.md), [`docs/designs/permit-details/README.md`](../permit-details/README.md), [`docs/design-system/brief.md`](../../design-system/brief.md), and issues [#174](https://github.com/Town-of-Provincetown/pierkeeper/issues/174), [#193](https://github.com/Town-of-Provincetown/pierkeeper/issues/193), [#229](https://github.com/Town-of-Provincetown/pierkeeper/issues/229), [#243](https://github.com/Town-of-Provincetown/pierkeeper/issues/243), and [#473](https://github.com/Town-of-Provincetown/pierkeeper/issues/473).
**Design system:** [`docs/design-system/`](../../design-system/README.md) and [`web/src/tideline/`](../../../web/src/tideline/DetailsLayout.tsx)
**Mockup / editable source:** [`docs/designs/documents-evidence/mockup.html`](./mockup.html)

This folder holds the Tideline design handoff for Document Evidence Verification ([#243](https://github.com/Town-of-Provincetown/pierkeeper/issues/243)). It defines verification state badges, inline `FormShell` actions, supersession history, error recovery, and viewer isolation.

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [`screens/documents-admin-desktop.png`](./screens/documents-admin-desktop.png) | DocumentsBox · Admin desktop | 1440 px | Overview | Depth 3 Desk Console with `FactsBox` pills, all four states (`Checked`, `Unverified`, `Missing`, `Expired`), blank dates, long filename wrap, and source pills. |
| [`screens/documents-admin-phone.png`](./screens/documents-admin-phone.png) | DocumentsBox · Admin phone | 390 px | Overview | Single-column dock layout with `44 px` touch targets, `FactsBox` summary pills, wrapped long filename, and zero horizontal overflow. |
| [`screens/documents-add-desktop.png`](./screens/documents-add-desktop.png) | Add evidence · Admin desktop | 1440 px | Inline `Add evidence` | Depth 2 frosted `FormShell` panel with kind selector, finalized file attachment, blank optional dates, `"Mark as checked now"`, and `Add evidence` CTA. |
| [`screens/documents-check-desktop.png`](./screens/documents-check-desktop.png) | Check evidence · Admin desktop | 1440 px | Inline `Check` | Depth 2 frosted `FormShell` panel under the `Unverified` registration row with blank effective date, compliance note, and `Mark as checked` CTA. |
| [`screens/documents-correct-desktop.png`](./screens/documents-correct-desktop.png) | Correct evidence · Admin desktop | 1440 px | Inline `Correct` + history | Depth 2 frosted `FormShell` correction panel with immutability note, `Clear date`, `Replace file`, `Record correction` CTA, and read-only `Superseded` history. |
| [`screens/documents-correct-phone.png`](./screens/documents-correct-phone.png) | Correct evidence · Admin phone | 390 px | Inline `Correct` + history | Stacked `390 px` correction panel with `44 px` date and `Clear date` controls, full-width actions, and read-only supersession history below. |
| [`screens/documents-customer-desktop.png`](./screens/documents-customer-desktop.png) | DocumentsBox · Customer desktop | 1440 px | Customer read-only | Depth 2 Glass Task shell without Console chrome. Shows read-only `StateGlyph` badges and `/documents/{id}` links while hiding all Admin controls. |
| [`screens/documents-customer-phone.png`](./screens/documents-customer-phone.png) | DocumentsBox · Customer phone | 390 px | Customer read-only | Single-column `390 px` Customer view with `44 px` touch targets, wrapped long filename, and zero Admin add, check, or correct controls. |
| [`screens/documents-error-desktop.png`](./screens/documents-error-desktop.png) | DocumentsBox · Admin desktop | 1440 px | Inline error + `Retry` | Hatched magenta alert inside `DocumentsBox` with `"Documents could not be loaded."` and `Retry` button while header `FactsBox` stays visible. |
| [`screens/documents-denied-desktop.png`](./screens/documents-denied-desktop.png) | Access guard · desktop | 1440 px | Denied (`403`) | Isolated Depth 2 Task guard view without Console chrome or Admin links. Shows `StateGlyph` (`403 · Permission required`) and `← Back to harbor chart`. |

## 2. Main design decisions

1. **Shape-first `StateGlyph` mapping:** Every document row pairs a [`StateGlyph`](../../../web/src/tideline/StateGlyph.tsx) icon with text so color is never the only signal:
   - `Checked` uses `held` (`dot`, solid `#0D1B1E`).
   - `Unverified` uses `asked_for` (`halo-dot`, `#C8197C`, needs action).
   - `Missing` uses `open` (`open-ring`, `#0D1B1E` stroke on `#FBFCFB`).
   - `Expired` uses `lapses_soon` (`ringed-dot`, `#0D1B1E` dot inside `#C8197C` ring, needs action).
   - Superseded records show a neutral `Superseded` pill with zero action buttons.
2. **All four evidence kinds in one deduplicated list:** `DocumentsBox` displays `residency`, `registration`, `insurance`, and `inspection_report`. One file shared across multiple sources renders as one row with all authorized source pills (`Permit 2026-0042` in `.tideline-mono`, `Vessel profile`, `Insurance policy`). Long unbroken filenames wrap with `.wrap-anywhere` at `1440 px` and `390 px`.
3. **Blank unknown dates and strict date order:** Unknown `effective_on` and `expires_on` dates display as `—`. The interface never invents default dates or parses plain text into dates. Both `Add evidence` and `Correct` require expiration dates on or after effective dates. `Correct` puts a `Clear date` button beside each date input so staff can clear a date to blank.
4. **Inline Depth 2 `FormShell` panels:** `Add evidence`, `Check`, and `Correct` open inline `.tideline-glass-task` panels rendered through `FormShell` (`embedded`). Every state keeps zero nested `<form>` elements (`document.querySelectorAll("form form").length === 0`). Primary Chart magenta buttons name the exact action (`Add evidence`, `Mark as checked`, `Record correction`) instead of `Save`. File pickers accept finalized files only (`finalized_at` present and not removed).
5. **Immutable read-only supersession history:** Recording a correction supersedes the earlier record atomically. The earlier record stays in a read-only history list below the active row. Each history item shows a `Superseded` pill, prior file link, issuer, dates (`—` when unknown), actors, and `.tideline-tabular` timestamps. History items expose zero edit, check, or delete controls.
6. **Immediate `FactsBox` and `DocumentsBox` refresh:** Saving an add, check, or correction action immediately updates the `FactsBox` status pills. The same save refreshes the `DocumentsBox` row badge, verification line, and Logbook activity without a page reload.
7. **Role permissions and viewer isolation:**
   - **Admin** and **Superuser:** View, add, check, and correct all four kinds (`residency`, `registration`, `insurance`, `inspection_report`), including `"Mark as checked now"`.
   - **Assigned Mooring Servicer seam ([#44](https://github.com/Town-of-Provincetown/pierkeeper/issues/44)):** View, add, and check `inspection_report` records on assigned moorings only. The server denies all other kinds and unassigned moorings.
   - **Customer:** Renders inside the Depth 2 Glass Task shell with zero Console sidebar or Admin links. Views read-only verification `StateGlyph` badges, blank dates, and own-document downloads. Own uploads start as `Unverified`. All Admin add, check, and correct controls stay hidden.
   - **Visitor or unauthorized Customer (`403`):** Sees an isolated Depth 2 Task guard sheet without Console chrome or Admin links.
8. **Inline error recovery and download authorization:** Failed document loads display an inline alert with `Retry` inside `DocumentsBox` while header facts stay visible. Admin views link to `/admin/documents/{id}` and Customer views link to `/documents/{id}`. User preferences never store file payloads or document contents.
9. **Compliance separation:** Checking a document records evidence verification only. The check panel states `"Checking verifies this document record. Permit approval stays separate."` Verification never approves, grants, or revokes a permit automatically.
10. **Dock-first `390 px` targets and column placement:** Every interactive control on `390 px` screens measures at least `44 px` high with zero horizontal overflow. In live [`PersonPage`](../../../web/src/people/PersonPage.tsx) and [`VesselPage`](../../../web/src/vessels/VesselPage.tsx), `DocumentsBox` mounts in Column A and stacks like the `390 px` view. This mockup places `DocumentsBox` in Column B on desktop so inline `FormShell` panels read clearly at `1440 px`.

## 3. Tweaks

Open [`docs/designs/documents-evidence/mockup.html`](./mockup.html) in a browser to test every interactive state.

- **Toolbar controls:** Switch `Viewport` between `Desktop (1440 px)` and `Phone (390 px)`. Switch `Viewer` between `Admin`, `Customer`, and `Denied (403)`. Switch `Action` between `Overview`, `Add evidence`, `Check`, `Correct`, `Saved ✓`, and `Error`.
- **Add flow:** Click `+ Add evidence` or `Add residency`. Test date-order validation and add a finalized record.
- **Check flow:** Click `Check` on the `Unverified` registration row. Click `Mark as checked` to refresh `FactsBox`, the row badge, and the Logbook.
- **Correct flow:** Click `Correct` on the `Insurance` row. Test `Clear date`, `Replace file`, `Record correction`, and read-only `Superseded` history.
- **Error and viewer checks:** Click `Error` then `Retry` to test inline recovery. Switch `Viewer` to `Customer` or `Denied (403)` to check isolation.
- **URL query parameters:** Pass `?viewport=desktop|phone`, `?viewer=admin|customer|denied`, `?action=none|add|check|correct|saved|error`, and `?chrome=0` to hide the toolbar.

## 4. Fits with

- **Document evidence issues ([#174](https://github.com/Town-of-Provincetown/pierkeeper/issues/174), [#193](https://github.com/Town-of-Provincetown/pierkeeper/issues/193), [#229](https://github.com/Town-of-Provincetown/pierkeeper/issues/229), [#243](https://github.com/Town-of-Provincetown/pierkeeper/issues/243), [#473](https://github.com/Town-of-Provincetown/pierkeeper/issues/473)):** Resolves the Rule 6 design requirement for interactive add, check, and correct controls in [#243](https://github.com/Town-of-Provincetown/pierkeeper/issues/243). Builds on the combined evidence API in [#229](https://github.com/Town-of-Provincetown/pierkeeper/issues/229) and `DocumentsBox` in [#473](https://github.com/Town-of-Provincetown/pierkeeper/issues/473).
- **Design brief ([`docs/design-system/brief.md`](../../design-system/brief.md)):** Uses the 11 Tideline hex tokens, `Geist` and `Geist Mono`, tabular numerals, and shape-first `StateGlyph` icons. Uses Depth 3 Desk Console, Depth 2 Task Glass, Chart magenta (`#C8197C`), and the four role words (`Superuser`, `Admin`, `Customer`, `Visitor`).
- **Sibling handoffs ([`person-details`](../person-details/README.md), [`permit-details`](../permit-details/README.md), [`details-pages`](../details-pages/README.md)):** Resolves `+ Add a document` and document edit flows listed under `Not designed yet`. Note that live [`DetailsCard`](../../../web/src/tideline/DetailsLayout.tsx) renders `16 px` sentence-case headings while static mockups use `12 px` uppercase labels.

## 5. Not designed yet

- **Assigned Mooring Servicer portal ([#44](https://github.com/Town-of-Provincetown/pierkeeper/issues/44)):** This handoff defines the servicer permission seam for `inspection_report` on assigned moorings. A dedicated servicer workspace waits on [#44](https://github.com/Town-of-Provincetown/pierkeeper/issues/44).
- **Automated text extraction from uploaded files:** Unknown dates stay blank until staff enter or verify them manually.
- **Bulk verification across multiple people or vessels:** Staff check or correct one document record at a time inside `DocumentsBox`.
- **Legacy evidence backfill migration ([#210](https://github.com/Town-of-Provincetown/pierkeeper/issues/210)):** Conditional and skipped unless [#229](https://github.com/Town-of-Provincetown/pierkeeper/issues/229) proves a stored legacy row is required.

## 6. Data in the mockups

All records in [`mockup.html`](./mockup.html) and [`screens/`](./screens/) are synthetic sample data.

- **Authority and staff:** Provincetown Harbor, Dana Reyes.
- **Customer and contact:** Maria Costa (`maria.costa@example.com`, `(508) 555-0142`).
- **Vessel, mooring, and permit:** *Blue Heron* (2019 Sportsman 231 Heritage, `23 ft`, `MA 4821 AB`), mooring `M-114` (Inner Harbor Mooring Field), permit `2026-0042`.
- **Issuers:** Harborline Mutual (`CM-88492014`, `$300,000` liability), Massachusetts Environmental Police, Town of Provincetown, and Outer Cape Marine Services.
- **Sample files:** `2026_Provincetown_Marine_Liability_Certificate_Policy_CM-88492014-REV4-FINAL.pdf`, `2026_Harborline_Marine_Binder_Draft_CM-88492014.pdf`, `ma-env-police-vessel-registration-MA4821AB.pdf`, `M114-mooring-tackle-inspection-2024.pdf`, and `provincetown-excise-tax-receipt-2026.pdf`.

## 7. Changes

- Dec 16, 2026: created Tideline Document Evidence Verification design handoff ([`README.md`](./README.md), [`mockup.html`](./mockup.html), and 10 PNGs in [`screens/`](./screens/)) for [#243](https://github.com/Town-of-Provincetown/pierkeeper/issues/243).
