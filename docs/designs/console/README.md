# Console shell (Depth 3 Desk)

- **Date:** Dec 9, 2026
- **Status:** Implementation brief for issue #349 (D1/D2 confirmed). Replaces legacy blue `AdminBar` and white `AdminSidebar` in `web/src/nav/`.
- **Input:** `docs/designs/tideline/`, `docs/design-system/brief.md` (sections 3 and 4).
- **Design system:** `docs/design-system/` and `web/src/tideline/`.

This brief defines the Depth 3 hovering Console shell in production navigation (`web/src/nav/AppLayout.tsx`, `web/src/nav/AdminNav.tsx`, `web/src/nav/AdminNav.css`, `web/src/nav/AdminMenu.tsx`).

## 1. The screens

| File | Source | Width | State | What it shows |
| --- | --- | --- | --- | --- |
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

Depth 3 (`Desk`) places the Console in a hovering sheet over a static frosted chart:

1. The outer wrapper sets `.tideline-surface` (`#EDF0EF` Fog ground, `#0D1B1E` Abyss ink) and `.tideline-type` (Geist `13.5px`, `1.45` line height), renders `ImpersonationBar` above when active, and offsets the shell by `--env-banner-h` and `--impersonation-bar-h`.
2. `ChartBackdrop` renders the full-bleed nautical chart (`#F6F9F9` Deep ground) below `--env-banner-h` and `--impersonation-bar-h` (`print:hidden`).
3. `.tideline-veil-desk` (`45%` Paper veil, `14px` blur, `0.85` saturation) frosts the chart behind the sheet.
4. A `.tideline-glass-desk` sheet (`rounded-2xl`, `border-t-[3px] border-t-tideline-abyss`) fills the available viewport width and height inside the clickable frosted margin, holding `AdminBar`, `AdminSidebar`, and the `<Outlet />` scroll pane (`bg-tideline-fog/60`), clearing print layout for CG-2554.

## 3. Main design decisions

1. **One hovering Console shell (#349, D1):** Use the Depth 3 hovering Console sheet instead of the legacy ocean-blue `AdminBar` and white `AdminSidebar`.
2. **Three ways back to the chart:** Clicking the frosted chart margin outside the sheet, clicking `×` (`Return to chart`), or pressing `Esc` navigates back to `"/"` (the harbor chart in a town, or the Region chart at the root). Open modal dialogs (`[role="dialog"][aria-modal="true"]`), open `NotificationBell` popovers, and open phone drawers close on `Esc` before dismissing the Console.
3. **Tideline palette and type:** Use Abyss (`#0D1B1E`), Slate (`#3F5157`), Muted (`#5F7075`), Paper (`#FBFCFB`), Fog (`#EDF0EF`), Line (`#D9E0E0`), Geist (`.tideline-type`), and Chart magenta (`#C8197C`, hover `#A8146A`) for primary actions (`+ Issue a permit`, `Save order`, focus rings).
4. **Keep existing navigation groups and permissions:** Preserve `Helm Station`, `Manifest`, and `Engine Room` for town admins and `Platform`, `Compliance`, and `Tracker` for superusers across both town and root Consoles (`#421`), along with `sales.record` gating, `NotificationBell`, `AdminMenu` autosaved ordering, and `--env-banner-h` + `--impersonation-bar-h` offsets.
5. **Phone drawer at 390 px:** Below `md`, `AdminBar` toggles `AdminSidebar` as an overlay drawer inside the sheet with a tap-outside scrim. Navigating closes the drawer automatically.
6. **Authorities pages in Tideline (#547):** `/console/authorities`, `/console/authorities/compare`, `/console/authorities/:slug`, and `/console/authorities/:slug/research` wrap `PageShell` in `.tideline-surface.tideline-type` with `Paper` (`#FBFCFB`) cards, `Deep` (`#F6F9F9`) table headers and suggestion rails, `Line` (`#D9E0E0`) hairlines, `Abyss` (`#0D1B1E`) ink, `Geist Mono` for slugs, GEOIDs, source domains, and audit payloads, `tideline-tabular` for rates and dates, `StateGlyph` badges for active/research/source states, and Chart magenta (`#C8197C`) strictly for primary actions (`Activate`, `Activate Authority`, `Confirm activation`, bulk `Approve`, `Approve field`, `Publish fact`, `Save`, `Link`, `Give access`, `Add me as admin`) and action-needed states (`Needs review`, `Source changed`, `Approve field first`, `Pending logo`).
7. **Phased page rollout (D2):** Console shell (`#349`) and Authorities (`#547`) are on Tideline. Accounts (`#418`) and Compliance (`#548`) follow next. Tracker pages (`#314`) already follow Tideline.

## 4. Tweaks

- **Authority vs. root context:** Town routes show `{tenant.name}` and town action links (`+ Issue a permit`, `+ Sell a Product`, `NotificationBell`). Root routes show `PierKeeper` and superuser groups (`Platform`, `Compliance`, `Tracker`).
- **Environment and impersonation bar offsets:** When `--env-banner-h` or `--impersonation-bar-h` is non-zero, the backdrop, veil, and sheet height subtract both variables.

## 5. Fits with

- `docs/design-system/brief.md`: follows Depth 3 Desk materials, Chart magenta primary actions, and Geist typography.
- `docs/design-system/README.md`: updated in the same change to replace the legacy ocean-blue `AdminBar` description with the Tideline Console shell.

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

- Dec 15, 2026: added the 5-position Console V2 shell (`ConsoleTopPill`, `ConsoleGrip`, `consoleState.tsx`) over the persistent `MapFrame` live chart and added the `Recenter` map control for issue #834.
- Dec 9, 2026: added 18 Compliance desktop and phone screenshots and Compliance design rules for issue #548.
- Dec 9, 2026: added Tideline Authorities screens (`/console/authorities`, `/console/authorities/compare`, `/console/authorities/:slug`, and `/console/authorities/:slug/research`) at 1440 px and 390 px for issue #547.
- Dec 9, 2026: promoted the `console-navigation` Depth 3 hovering Console shell into `docs/designs/console/` with 5 screenshots for issue #349.
