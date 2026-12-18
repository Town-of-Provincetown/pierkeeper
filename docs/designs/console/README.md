# Console shell (Depth 3 Desk)

- **Date:** Dec 16, 2026
- **Status:** Console V2 (Milestones 1–3) active for issue #834. Updates the Dec 9 V1 Desk brief (#349).
- **Input:** `docs/designs/tideline/`, `docs/design-system/brief.md` (sections 3 and 4).
- **Design system:** `docs/design-system/` and `web/src/tideline/`.

This brief defines the Depth 3 Console V2 shell in `web/src/nav/AppLayout.tsx`, `ConsoleTopPill.tsx`, `ConsoleGrip.tsx`, `consoleState.tsx`, `recordDraftStore.ts`, `ChartPlacementBar.tsx`, and `AdminNav.tsx`.

### Interactive studies from December 15

Both studies open in your browser through [HTML Preview](https://htmlpreview.github.io/), a third-party service. Use sample data only. Use this V2 brief for implementation.

- [Console on the chart](https://htmlpreview.github.io/?https://github.com/Town-of-Provincetown/pierkeeper/blob/4f5b6e4ed1ef7795c3117cddb68768125ad60626/docs/designs/console-on-chart/mockup.html) · Select M-115 to open Visor, then drag the Console grip to move the panel over the chart. [Design notes and screenshots](../console-on-chart/README.md) · [Interaction video (WebM)](../console-on-chart/Tideline-Console.webm)
- [Earlier chart-panel study](https://htmlpreview.github.io/?https://github.com/Town-of-Provincetown/pierkeeper/blob/4f5b6e4ed1ef7795c3117cddb68768125ad60626/docs/designs/chart-panel/mockup.html) · Select **Compare** to try the panel alternatives from [#831](https://github.com/Town-of-Provincetown/pierkeeper/issues/831). [Design notes and screenshots](../chart-panel/README.md)

## 1. The screens

| File | Source | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| `screens/retracted-desktop.png` | `AppLayout.tsx` | 1440 px | Retracted | Shows the live harbor chart, floating glass top pill, centered Console grip, and apply card. |
| `screens/visor-desktop.png` | `AppLayout.tsx`, `MooringPage.tsx` | 1440 px | Visor | Shows compact M-114 overview in Visor, top-left breadcrumb, and magenta M-114 selection ring on the chart. |
| `screens/half-desktop.png` | `AppLayout.tsx`, `MooringPage.tsx` | 1440 px | Half down | Shows the 50% Console sheet, admin sidebar, and M-114 details above the exposed chart. |
| `screens/left-desktop.png` | `AppLayout.tsx`, `MooringPage.tsx` | 1440 px | Left side | Shows the 300 px left detail panel beside the live harbor chart with the grip on its edge. |
| `screens/full-desktop.png` | `AppLayout.tsx`, `MooringPage.tsx` | 1440 px | Full down | Shows the full-height Console sheet with background map controls hidden and attribution kept visible. |
| `screens/placement-desktop.png` | `ChartPlacementBar.tsx`, `MooringPage.tsx` | 1440 px | Live move | Shows the Move mooring water preview marker and bottom placement bar with Confirm and Cancel controls. |
| `screens/retracted-mobile.png` | `AppLayout.tsx` | 390 px | Mobile Retracted | Shows the narrow floating top pill, centered Console grip, and compact map controls at 390 px. |
| `screens/visor-mobile.png` | `AppLayout.tsx`, `MooringPage.tsx` | 390 px | Mobile Visor | Shows compact Visor details for M-114 over the touch harbor chart with no horizontal clipping. |
| `screens/half-mobile.png` | `AppLayout.tsx`, `MooringPage.tsx` | 390 px | Mobile Half down | Shows the Half down sheet with mobile drawer toggle and live chart exposed underneath. |
| `screens/placement-mobile.png` | `ChartPlacementBar.tsx`, `MooringPage.tsx` | 390 px | Mobile live move | Shows the mobile water preview marker and placement bar clear of the Half down Console sheet. |
| `screens/console-desktop.png` | `ConsoleNavigationApp.tsx` | 1440 px | Authority Admin | Depth 3 hovering Console sheet over frosted chart (`tideline-veil-desk`), `Provincetown Harbor` + `Console` badge, Chart magenta `+ Issue a permit` action, `×` return to chart button, and Authority sidebar (`Helm Station`, `Manifest`, `Engine Room`). |
| `screens/console-superuser-desktop.png` | `ConsoleNavigationApp.tsx` | 1440 px | Superuser | Unified Console showing `Platform`, `Compliance`, and `Tracker` sections alongside Authority sections and Option A audit notice. |
| `screens/console-blocked-desktop.png` | `ConsoleNavigationApp.tsx` | 1440 px | Blocked (Customer) | Guard card (`Blocked from Console`) on `tideline-glass-desk` over `tideline-veil-desk` with `Return to chart` action. |
| `screens/console-phone.png` | `ConsoleNavigationApp.tsx` | 390 px | Phone default | 390 px hovering Console sheet with hamburger menu button, `Console` badge, `×` return button, and frosted chart margin. |
| `screens/console-drawer-phone.png` | `ConsoleNavigationApp.tsx` | 390 px | Phone drawer open | 390 px phone view with the Console navigation drawer open over the sheet body. |
| `screens/authorities-desktop.png` | `/console/authorities` (`Municipalities.tsx`) | 1440 px | Superuser list | Authorities index with Tideline `Paper` filter and table cards, `StateGlyph` active and research pills, `Geist Mono` slugs, and Chart magenta `Activate` buttons. |
| `screens/authorities-phone.png` | `/console/authorities` (`Municipalities.tsx`) | 390 px | Phone list | Stacked Tideline search, research filter, brand color picker, and scrollable Authorities table at 390 px. |
| `screens/authorities-compare-desktop.png` | `/console/authorities/compare` (`AuthorityCompare.tsx`) | 1440 px | Rate compare | Cross-town fact and rate comparison table with Tideline surfaces, `Geist Mono` slugs and source domains, and tabular rate figures. |
| `screens/authorities-compare-phone.png` | `/console/authorities/compare` (`AuthorityCompare.tsx`) | 390 px | Phone compare | Stacked fact selector, state filter, reference vessel inputs, and horizontally scrollable comparison table at 390 px. |
| `screens/authority-detail-desktop.png` | `/console/authorities/:slug` (`Municipality.tsx`) | 1440 px | Active Authority | Active customer Authority (`Provincetown Harbor`) inside the 3-column workspace with Tideline header summary, `StateGlyph` badges, `Geist Mono` slug/GEOID, and Town Sheet preview. |
| `screens/authority-detail-phone.png` | `/console/authorities/:slug` (`Municipality.tsx`) | 390 px | Phone detail | Stacked active Authority summary and Town Sheet preview at 390 px without clipped header actions. |
| `screens/authority-research-desktop.png` | `/console/authorities/:slug/research` (`Municipality.tsx`) | 1440 px | Research review | Non-customer Authority (`Wellfleet`) showing Chart magenta bulk approve and activate actions, proposed new field card, and left/right suggestion rails around the Town Sheet preview. |
| `screens/authority-research-phone.png` | `/console/authorities/:slug/research` (`Municipality.tsx`) | 390 px | Phone research | Wrapped header actions (`Approve 3 at or above 0.90`, `Research again`, `Activate Authority`) and stacked Town Sheet preview first at 390 px. |

## 2. Layout and depth

Console V2 keeps one live `MapFrame` full-viewport chart mounted underneath `/` and `/console/*` for Admins and Superusers:

1. The outer shell sets `.tideline-surface` (`#EDF0EF` ground, `#0D1B1E` ink) and `.tideline-type` (`Geist` `13.5px`).
2. `ImpersonationBar` renders at the top when active, and `--console-top-offset` subtracts `--env-banner-h` and `--impersonation-bar-h`.
3. `ConsoleTopPill` (`data-console-pill="true"`, `.tideline-glass-place`) stays anchored at the top across all five positions and shows `data-console-selection-actions="true"` when retracted with a selected record.
4. `ConsoleGrip` (`button[data-console-grip="true"]`) has no menu (#843). A click opens or retracts the Console. A pointer drag moves the tab and the top panel with the pointer and snaps on release. `ConsolePositionButtons` (`role="group"`, **Console position**) in the right column of `ConsoleTopPill` choose `Retracted`, `Visor`, `Half down`, `Full down`, `Left side` or `Right side` with one click, as in `docs/designs/console-on-chart/`. The menu button at the left of `ConsoleTopPill` opens `AdminSidebar` in every position. `Half down` and `Full down` show it as a column from 768 px. The other positions show it as a drawer from the left edge, or from the right edge in `Right side`. One search box on the left (`ChartSearch` with `records`) finds places on the chart and records.
5. `Full down` (`data-console-full="true"`) adds a soft fog scrim over the live chart and hides interactive chart controls and `ChartPlacementBar`.
6. The `<Outlet />` pane scrolls inside the `.tideline-glass-desk` sheet and clears print chrome for CG-2554. (V1 `#349` previously used static `ChartBackdrop`, `.tideline-veil-desk`, and `AdminBar`.)

## 3. Main design decisions

1. **One Console V2 shell (#834, updating #349):** Keep the Depth 3 `.tideline-glass-desk` sheet over the live `MapFrame` chart.
2. **Six positions and `Esc` precedence (#843):** Click a top-right position button, drag the **Console** tab, or press `Esc`. `Left side` and `Right side` use 40% of the width. `Esc` closes open modal dialogs, `AccountMenu`, `BaseMap`, `GitHubSyncStatus`, `NotificationBell`, or mid-drag previews before retracting the Console.
3. **Chart selection and empty-water rules:** Clicking a mooring on the chart from `Retracted` opens `Visor` with `moorings-selected` highlighted. Clicking another mooring swaps only the active record. Tapping empty water (drag at most 6 px) retracts `Visor` and clears selection, while `Half down` and `Left side` keep the current record open.
4. **Breadcrumbs and index/detail transitions:** Detail routes show a top-left `Breadcrumb` (`<Index> › <Record>`). `Visor` and `Left side` render compact single-record details without `AdminSidebar`. Clicking the breadcrumb index link moves `Visor` and `Left side` to `Half down`.
5. **Per-record drafts and live-chart placement:** `RecordDraftProvider` sits above `<BrowserRouter>` in `ContextShell.tsx` and scopes `recordDraftStore.ts` drafts by `townSlug` and record key. `FieldsBox`, `InspectionForm`, `AdminReview`, **Move mooring**, and **Place on chart** keep unsaved edits isolated per record across Console moves. `ChartPlacementBar` (`data-chart-placement-bar="true"`) previews candidate points and hazards over the chart without closing the Console.
6. **Tideline palette and type:** Use Abyss (`#0D1B1E`), Slate (`#3F5157`), Muted (`#5F7075`), Paper (`#FBFCFB`), Fog (`#EDF0EF`), Line (`#D9E0E0`), Geist (`.tideline-type`), and Chart magenta (`#C8197C`, hover `#A8146A`) for primary actions (`+ Issue a permit`, `Confirm`, focus rings).
7. **Keep existing navigation groups and permissions:** Preserve `Helm Station`, `Manifest`, and `Engine Room` for town admins and `Platform`, `Compliance`, and `Tracker` for superusers across both town and root Consoles (`#421`), along with `sales.record` gating, `NotificationBell`, `AdminMenu` autosaved ordering, and `--env-banner-h` + `--impersonation-bar-h` offsets.
8. **Phone drawer at 390 px:** Below `md`, `ConsoleTopPill` toggles `AdminSidebar` as an opaque `Paper` drawer in `Half down` and `Full down`. Navigating closes the drawer.
9. **Authorities pages in Tideline (#547):** `/console/authorities`, `/console/authorities/compare`, `/console/authorities/:slug`, and `/console/authorities/:slug/research` wrap `PageShell` in `.tideline-surface.tideline-type` with `Paper` (`#FBFCFB`) cards, `Deep` (`#F6F9F9`) table headers and suggestion rails, `Line` (`#D9E0E0`) hairlines, `Abyss` (`#0D1B1E`) ink, `Geist Mono` for slugs, GEOIDs, source domains, and audit payloads, `tideline-tabular` for rates and dates, `StateGlyph` badges for active/research/source states, and Chart magenta (`#C8197C`) strictly for primary actions (`Activate`, `Activate Authority`, `Confirm activation`, bulk `Approve`, `Approve field`, `Publish fact`, `Save`, `Link`, `Give access`, `Add me as admin`) and action-needed states (`Needs review`, `Source changed`, `Approve field first`, `Pending logo`).
10. **Phased page rollout (D2):** Console shell (`#349`) and Authorities (`#547`) are on Tideline. Accounts (`#418`) and Compliance (`#548`) follow next. Tracker pages (`#314`) already follow Tideline.

## 4. Tweaks

- **Authority vs. root context:** Town routes show `{tenant.name}` and town actions (`+ Issue a permit`, `+ Sell a Product`, `NotificationBell`). Root routes show `PierKeeper` and superuser groups (`Platform`, `Compliance`, `Tracker`).
- **Environment and impersonation bar offsets:** When `--env-banner-h` or `--impersonation-bar-h` is non-zero, the chart layer, pill, grip, and panel subtract both variables.

## 5. Fits with

- `docs/design-system/brief.md`: follows Depth 3 Desk materials, Chart magenta primary actions, and Geist typography.
- `docs/design-system/README.md`: updated in the same change to describe the Console V2 shell over the live chart.

## 6. Not designed yet

- Inner Console page restyling for Accounts (`#418`).

## 7. Compliance section (#548)

All nine Compliance pages render inside the Depth 3 hovering Console sheet using `web/src/compliance/shared.tsx`.

### Screens

| File | Route | Width | What it shows |
| --- | --- | --- | --- |
| `screens/compliance-overview-desktop.png` | `/console/compliance` | 1440 px | Overview summary strip, `StateGlyph` badges (`Late`, `Not done`, `Due soon`, `OK`), mono dates, and `Open` links. |
| `screens/compliance-overview-phone.png` | `/console/compliance` | 390 px | Stacked Overview cards and `StateGlyph` pills inside the 390 px Console sheet. |
| `screens/compliance-program-desktop.png` | `/console/compliance/program` | 1440 px | Security program autosave form, legal applicability, incident contacts, email switch, and yearly reviews. |
| `screens/compliance-program-phone.png` | `/console/compliance/program` | 390 px | Single-column Program form inside the 390 px Console sheet. |
| `screens/compliance-evidence-desktop.png` | `/console/compliance/evidence` | 1440 px | Evidence register with Chart magenta `Add evidence` button, mono dates and filenames, and file download pills. |
| `screens/compliance-evidence-phone.png` | `/console/compliance/evidence` | 390 px | Evidence register cards and file controls stacked for a phone screen. |
| `screens/compliance-providers-desktop.png` | `/console/compliance/providers` | 1440 px | Service provider cards with `Terms in place` and `Action needed` `StateGlyph` pills, action callouts, and links. |
| `screens/compliance-providers-phone.png` | `/console/compliance/providers` | 390 px | Single-column provider cards and action callouts at 390 px. |
| `screens/compliance-devices-desktop.png` | `/console/compliance/devices` | 1440 px | Computer check cards with `Action needed` and `Passed` `StateGlyph` pills, check results, and mono OS/dates. |
| `screens/compliance-devices-phone.png` | `/console/compliance/devices` | 390 px | Device check cards stacked cleanly inside the 390 px Console sheet. |
| `screens/compliance-training-desktop.png` | `/console/compliance/training` | 1440 px | Security briefing card, yearly confirmation box, and super user status list with `StateGlyph` badges. |
| `screens/compliance-training-phone.png` | `/console/compliance/training` | 390 px | Security briefing and super user confirmation list at 390 px. |
| `screens/compliance-offboarding-desktop.png` | `/console/compliance/offboarding` | 1440 px | Offboarding checklists with `Complete` and open-step `StateGlyph` pills, radio steps, and `SaveStatus` autosave. |
| `screens/compliance-offboarding-phone.png` | `/console/compliance/offboarding` | 390 px | Single-column offboarding checklist at 390 px. |
| `screens/compliance-incidents-desktop.png` | `/console/compliance/incidents` | 1440 px | Incidents and drills list with `Drill` and `Incident` `StateGlyph` pills, Chart magenta `Record a drill`, and mono dates. |
| `screens/compliance-incidents-phone.png` | `/console/compliance/incidents` | 390 px | Incidents and drills cards and procedure link at 390 px. |
| `screens/compliance-monitoring-desktop.png` | `/console/compliance/monitoring` | 1440 px | Daily Logbook check thresholds, open finding review form (`Needs review`), monthly records, and `Reviewed` findings. |
| `screens/compliance-monitoring-phone.png` | `/console/compliance/monitoring` | 390 px | Monitoring thresholds and open finding review form at 390 px. |

### Design rules for Compliance

1. **Scoped Tideline surface:** Each page wraps its content in `tideline-surface tideline-type` (`Fog` `#EDF0EF` ground, `Line` `#D9E0E0` border) with `Paper` (`#FBFCFB`) cards and `Abyss` (`#0D1B1E`) ink.
2. **Shape-first state pills:** `StateBadge` and `ComplianceStatusBadge` render `StateGlyph` shapes beside every state word (`Late`, `Not done`, `Due soon`, `OK`, `Action needed`, `Terms in place`, `Passed`, `Complete`, `Drill`, `Incident`, `Needs review`, `Reviewed`).
3. **Geist Mono for dates and identifiers:** Dates, email addresses, filenames, URL inputs, and OS versions use `tideline-mono` and `tideline-tabular`.
4. **Chart magenta for primary actions:** `#C8197C` marks primary actions (`Add evidence`, `Add a provider`, `Add a computer`, `Someone is leaving`, `Record a drill`, `Record a review`, `Confirm`, `Turn on the emails`, `Record the review`) and items that need action.

## 8. Data in the mockups

The Console shell and Authorities screenshots render synthetic fixtures from `web/mock/store.ts` (`Provincetown Harbor`, `Wellfleet`, `Chatham`, `Portland`, `Truro`, `Jane Doe`, `Sam Carter`, `Pat Quinn`, `hm@provincetown-ma.gov`, `pete@pierkeeper.com`). The Compliance screenshots render synthetic fixtures (`Menantic Aviation LLC`, `Arel English`, `Pete Whinn`, `Railway`, `Stripe`, `Seth Webster`, `Casey Lin`) inside the real `AppLayout` shell.

## 9. Changes

- Dec 18, 2026: removed the gray-out of `Visor`, `Left side` and `Right side`. Without a record, these positions list the moorings in view on the chart (`ConsoleInView`), with status counts and filters. Issue #843, third change.
- Dec 18, 2026: merged the chart search and the record search into one search box on the left of the top bar. Added the admin menu as a drawer in `Retracted`, `Visor`, `Left side` and `Right side`. It slides out from the right in `Right side`. Issue #843, second change.
- Dec 18, 2026: moved the position choice to one-click buttons at the top right, removed the grip menu, made the drag follow the pointer, widened `Left side` to 40%, and added `Right side` for issue #843. The screenshots above show the earlier layout.
- Dec 16, 2026: added `10` Console V2 desktop (`1440 px`) and phone (`390 px`) screenshots across all positions and live chart moves for issue #834.
- Dec 16, 2026: added chart selection, empty-water tap rules, unified grip position menu, shared breadcrumbs, compact Visor/Left detail views, `recordDraftStore.ts`, and live `ChartPlacementBar` placement for issue #834.
- Dec 15, 2026: added the 5-position Console V2 shell (`ConsoleTopPill`, `ConsoleGrip`, `consoleState.tsx`) over `MapFrame` and added `Recenter` for issue #834.
- Dec 9, 2026: added 18 Compliance desktop and phone screenshots and Compliance design rules for issue #548.
- Dec 9, 2026: added Tideline Authorities screens (`/console/authorities`, `/console/authorities/compare`, `/console/authorities/:slug`, and `/console/authorities/:slug/research`) at 1440 px and 390 px for issue #547.
- Dec 9, 2026: promoted the `console-navigation` Depth 3 hovering Console shell into `docs/designs/console/` with 5 screenshots for issue #349.
