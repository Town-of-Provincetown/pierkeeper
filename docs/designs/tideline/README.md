# Tideline concept archive

Use [Tideline](../../design-system/README.md) for current guidance. The original canvases document exploration only.

**Date:** Dec 7, 2026
**Status:** Decisions confirmed Dec 7, 2026 (#338). No application code changed.
**Input:** Tideline concept export from Notion ("Claude Designs" -> "Harbor Master — Tideline concept"), `docs/design-system/brief.md`, and `docs/design-system/information-architecture.md`.
**Design system:** `docs/design-system/`

## 1. The screens

| File | Width | State | What it shows |
| --- | --- | --- | --- |
| `screens/main-desktop.png` | 1440 px | Default | Admin Desk for Port Sable Harbor. Shows "7 need you" queue, mooring chart with lens toggles and season bar, and live activity feed. |
| `screens/resident-phone.png` | 390 px | Default (`mine` tab) | Customer phone view. Shows mooring `A-07` map, renewal card, vessel *Kestrel*, harbormaster message thread, and timeline story. |
| `screens/language-desktop.png` | 880 px | Default | Visual language reference. Shows Tideline palette, Geist and Geist Mono type scale, state glyph shapes, and surface radii. |
| `screens/assign-desktop.png` | 1440 px | Default (Stage Harbor, day 22) | Assignment season Desk for Chatham. Shows 37 of 96 spots placed, area cards, ranked waitlist matching, season scrubber, and 310 CMR 9.07 rules. |
| `screens/offer-phone.png` | 390 px | Default (`open` offer) | Waitlisted Customer phone view. Shows offer for mooring `SH-680` in Stage Harbor, boat fit check, fee, and accept or skip actions. |
| `screens/ledger-desktop.png` | 1200 px | Default (`full` mode, Stage Harbor) | Append-only assignment ledger for Chatham 2027. Shows proof summaries, area tabs, Public list toggle, and ordered action log. |
| `screens/one-app-desktop.png` | 1440 px | Default (`visitor` view, Chatham) | Interactive role switcher across one app. Shows public Chatham chart, open mooring summary, waitlist entry, and Viewer permissions footer. |
| `screens/one-phone.png` | 390 px | Default | Multi-town Customer phone view. Shows 3 items from Eastham, Chatham, and Provincetown plus shared vessel *Kestrel* records. |
| `screens/viewers-desktop.png` | 1440 px | Default | Side-by-side comparison of one record (`SH-214`) across five viewers: Visitor, Customer, Chatham harbormaster, PierKeeper support, and Auditor. |
| `screens/audit-desktop.png` | 1440 px | Default (`pat` auditor view) | Access rules and audit log under G.L. c. 66, § 10. Shows viewer switcher, field-level visibility matrix, staff grants, and read log. |
| `screens/chart-desktop.png` | 1440 px | Default (`region` view) | Public New England chart. Shows harbors that run on PierKeeper, listed harbors, glass search bar, region chips, and map legend. |
| `screens/layers-desktop.png` | 1440 px | Default (depth 1, Place) | Four-depth glass model over Provincetown Harbor. Lets the viewer switch between depth 0 Chart, depth 1 Place, depth 2 Task, and depth 3 Desk. |
| `screens/claim-desktop.png` | 1440 px | Default (step 0) | Harbor claim flow for Wellfleet Harbor. Shows current public facts with source badges beside the 4-step claim card. |
| `screens/glass-phone.png` | 390 px | Default (Provincetown sheet) | Phone public chart with floating search pill, selected harbor pin, and clear glass bottom sheet. |
| `screens/glass-desktop.png` | 880 px | Default | Material comparison across all four depths with blur and veil specs plus chart marker key. |

## 2. Main design decisions

1. **The chart is home.** Everyone starts on one coastal chart (`Chart.dc.html`, `GlassPhone.dc.html`). Towns that run on PierKeeper show as filled dots; listed towns show as rings.
2. **Four depths over one chart.** Screens sit at one depth (`Layers.dc.html`, `Glass.dc.html`): Chart (depth 0, live map, no glass), Place (depth 1, clear glass), Task (depth 2, frosted glass), and Desk (depth 3, [Console over the live chart](../../design-system/components/Console/README.md)).
3. **One app, one record, many viewers.** Every viewer sees the same underlying record (`OneApp.dc.html`, `Viewers.dc.html`, `Audit.dc.html`). Role, town relationship, and dated grants control which fields and actions appear.
4. **Confirmed role words (Dec 7, 2026).** User-facing copy uses **Superuser**, **Admin**, **Customer**, and **Visitor** (`docs/design-system/brief.md` section 7). Note: the exported concept artboards still contain earlier terms such as "harbormaster" or "Boater" in sample prose.
5. **Primary button color (Dec 7, 2026).** Chart magenta (`#C8197C`, hover `#A8146A`) fills primary buttons across every town and marks items that need a person to act. Note: several earlier concept artboards still render `#0D1B1E` Abyss fills on primary buttons; implementation uses Chart magenta.
6. **Shape first.** Color is never the only signal (`Language.dc.html`). Held, open, asked for, offered, in grace, lapses soon, and owes states each have a distinct glyph shape.
7. **PierKeeper mark (Dec 7, 2026).** Keep the existing pin and waves icon for `#343` and `#345`. Design a new wordmark later.
8. **Mobile apps (Dec 7, 2026).** Build native iOS and Android apps alongside the web app. Design for one-handed phone use on a moving boat.
9. **Rollout order (Dec 7, 2026).** Move the public chart and town page to Tideline first, after the scoped foundation and sign-in proof.
10. **Append-only assignment proof.** Mooring season offers, skips, declines, and removals record a dated reason in an uneditable ledger (`Assign.dc.html`, `Ledger.dc.html`).
11. **Brand rename (#338).** Canvas source files replace `"Harbor Master"` with `"PierKeeper"` and `"harbormaster.boats"` with `"pierkeeper.com"`. Staff role titles (`harbormaster`) remain where they name the harbor office role.

## 3. Tweaks

- `Main.dc.html`: switch chart lens (`Holdings`, `Money`, `Season`, `Depth`), scrub the season week slider (`week`), select any mooring or queue card, and toggle `Ask for a reply` in the composer.
- `Resident.dc.html`: toggle between `Mine` and `Find a place`, switch mooring and slip kinds, open payment or message sheets, and submit a reply.
- `Assign.dc.html`: switch between 8 Chatham mooring areas (`area`), scrub season `day`, review override decisions, and log calls or letters.
- `Offer.dc.html`: inspect `open` offer details, switch payment method (`bank` or card), and open the accept or decline sheet.
- `Ledger.dc.html`: filter by harbor area and toggle between `Full record` (staff) and `Public list` (redacted).
- `OneApp.dc.html`: switch `who` across five personas (`visitor`, `maria`, `rui`, `sam`, `pat`), switch zoom (`Cape Cod` vs `Chatham`), and select any record.
- `OnePhone.dc.html`: open citation, mooring renewal, slip message, or *Kestrel* record sheets.
- `Audit.dc.html`: switch `viewer`, `rec` (record type), `role`, and `filter`, and toggle the timed support access grant.
- `Chart.dc.html`: jump to New England regions, click any customer or listed harbor pin, zoom to Provincetown mooring fields, and pick individual moorings.
- `Layers.dc.html`: step through depths `0` to `3`, switch mooring fields, and answer the request stepper.
- `Claim.dc.html`: step through the 4-step claim wizard (`step`), select staff `role`, and toggle `Free` vs `With PierKeeper`.
- `GlassPhone.dc.html`: tap harbor pins on the phone chart and expand or collapse the glass bottom sheet (`det`).
- `Language.dc.html`, `Viewers.dc.html`, and `Glass.dc.html`: static specification boards with no interactive state.

## 4. Fits with

- **Design brief (`docs/design-system/brief.md`).** Tideline defines the visual language, color tokens, Geist typography, four-depth materials, and chart glyphs in section 4. Decisions from Dec 7, 2026 in section 7 supersede older concept details (Abyss button fills, `"Boater"` label).
- **Information architecture (`docs/design-system/information-architecture.md`).** `OneApp.dc.html`, `Viewers.dc.html`, and `Audit.dc.html` illustrate the single-record model and read-time event timeline. Note: `OneApp.dc.html` displays `chatham.pierkeeper.com` in its prototype address pill, while `information-architecture.md` specifies path-based town URLs (`pierkeeper.com/<slug>`).
- **Existing feature briefs (`docs/designs/vessel-details/`, `docs/designs/details-pages/`).** Built pages keep their current styling until a page-specific brief moves them to Tideline.

## 5. Not designed yet

- The claim verification flow after "Start the claim" (`Claim.dc.html`) to prove town employment.
- The data pipeline behind "every harbor" and aerial-photo mooring estimates.
- A custom nautical base map beyond OpenStreetMap.

## 6. Data in the mockups

All names, harbors, vessels, mooring numbers, amounts, and logs in the mockups are sample data:

- **Harbors and fields:** Port Sable (Inner, West cove, Outer) plus Cape Cod and New England towns (Chatham, Provincetown, Wellfleet, Eastham, Orleans, Gloucester, Marblehead, Camden, Stonington).
- **Records and identifiers:** sample moorings and slips (`A-07`, `A-12`, `B-05`, `C-03`, `SH-211`, `SH-214`, `SH-680`, `D-12`), sample citation `E-2026-0412`, and sample vessel *Kestrel* (22 ft catboat).
- **People:** sample staff and Customers (R. Keane, Maria Chen, Rui Costa, Lena Soto, Sam Okafor, Pat Lindqvist, Kurt Nash, Alex Morgan, Jordan Lee, Casey Taylor, Priya Shah).
- **Geometry and counts:** synthetic harbor coastlines, mooring coordinates, waitlist sizes, and aerial count estimates.

## 7. Changes

- Dec 8, 2026 (#343): keep the marketing page at `/` and the public chart at `/explore`. Keep quiet town outlines without a legend (PR #373). Search towns, harbors, and moorings in `ChartSearch` (`GET /api/v1/chart/search`). Move zoom, `3D`, and base map controls to the bottom right on chart pages.
- Dec 8, 2026: built chart pages (`/`, `/explore`, `/<slug>/`) float `ResidentBar` on Clear glass with `ChartSearch` inside, omit the overview box and region chips from `ChartControls`, and link Admins and Superusers to the Console from `Manage <Authority>` in `TownSheet` or on the harbor card.
- Dec 7, 2026: imported all 16 Tideline screens from Notion, renamed `"Harbor Master"` to `"PierKeeper"` and `"harbormaster.boats"` to `"pierkeeper.com"`, rendered all 15 PNGs into `screens/`, and documented confirmed Dec 7 decisions (#338).
