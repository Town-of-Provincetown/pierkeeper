# Person Details (Tideline design)

**Date:** Dec 8, 2026
**Status:** Design draft approved for #462. No application code changed.
**Issue:** #462
**Input:** `docs/designs/details-pages/`, `docs/design-system/brief.md`, `docs/designs/tideline/`, `docs/designs/console/`, `web/src/people/PersonPage.tsx`
**Design system:** `docs/design-system/` and `web/src/tideline/`
**Interactive mockup:** `docs/designs/person-details/mockup.html`

This folder holds the build copy of the Person Details design in Tideline. Edit here and re-render `screens/` when the design changes.

## 1. The screens

| File | Width | State | What it shows |
| --- | --- | --- | --- |
| `screens/person-desktop.png` | 1440 px | Admin · Active | Depth 3 Desk Console sheet with Facts header, nautical mini-chart, two columns, Billing, MessageComposer, and Logbook. |
| `screens/person-phone.png` | 390 px | Admin · Active (`overview` tab) | Phone layout with sticky header, top `Needs attention` card, 44 px `Call` and `Message` buttons, and `Overview` tab. |
| `screens/person-phone-logbook.png` | 390 px | Admin · Active (`logbook` tab) | Phone `Logbook` tab with MessageComposer, filter controls, and grouped timeline entries. |
| `screens/person-no-account-desktop.png` | 1440 px | Admin · No account | Top banner with `Add email` and `Send an invitation`, plus inline refusal replacing the message box. |
| `screens/person-blocked-desktop.png` | 1440 px | Admin · Blocked | Hatched magenta block banner with `Unblock`, and disabled message composer. |
| `screens/person-customer-desktop.png` | 1440 px | Customer · Active | `/account` view without the Admin sidebar, top `2 items need you` bar, and Customer-visible timeline. |
| `screens/person-superuser-desktop.png` | 1440 px | Superuser · Active | Console sheet with `Platform`, `Compliance`, and `Tracker` sections plus Option A support view banner. |
| `screens/person-auditor-desktop.png` | 1440 px | Auditor · Active | Read-only Console view with hatched audit banner, hidden edit buttons, and disabled composer notice. |

## 2. Main design decisions

1. **Depth 3 Desk shell on desktop.** Admin, Superuser, and Auditor views sit inside the hovering Console sheet over the frozen Tideline chart. Clicking the frosted margin or `×` returns to the chart.
2. **One record, many viewers.** Admin, Customer, Superuser, and Auditor share one record model. Banners (`Support view`, `Auditor · read-only`) and a `Seen as …` footer state the active permissions.
3. **Chart magenta marks actions.** Chart magenta (`#C8197C`) fills primary buttons and marks items that need action (`$25.00 due`, `1 unread reply`). Everything else uses Abyss ink (`#0D1B1E`) on Paper (`#FBFCFB`).
4. **Shape first.** Statuses use Tideline `StateGlyph` SVG shapes (`Held`, `Open`, `Asked for`, `Lapses soon`) beside the state word.
5. **Geist and tabular typography.** Prose uses Geist (`13.5 px` on `1.45`). Locations and spoken identifiers (`M-114`, `K-017`, `INV-2026-0031`) use Geist Mono. Money and dates use tabular figures.
6. **Tideline nautical mini-chart.** The Facts header plots held locations (`M-114`, `K-017`) on `Shoal`, `Deep`, and `Land` tones with an `Open chart →` link.
7. **Two-column desktop layout without `Arrange boxes`.** The left column holds `Person details`, `Permits & waitlists`, `Vessels`, `Related people`, and `Documents`. The right column holds `Billing`, `MessageComposer`, and `Logbook`.
8. **Inline autosave editing.** Clicking `Edit` or `Unknown · Add` on `Person details` opens inline inputs that save with `useAutosave` and `SaveStatus` (`Saved ✓`), with no `Save` button.
9. **Account lifecycle banners.** `No account` offers `Send an invitation` and `Add email`, and replaces the composer with an inline reason. `Blocked` offers `Unblock`.
10. **Dock-first phone layout (390 px).** All interactive targets measure at least 44 px tall. Urgent items sit in a top `Needs attention` card above three tabs (`Overview`, `Logbook`, `Details`).

## 3. Tweaks

Open `docs/designs/person-details/mockup.html` in any browser to test interactive states:

- **Toolbar controls:** Switch `Viewport` (`Desktop (1440 px)`, `Phone (390 px)`), `Viewer` (`Admin`, `Customer`, `Superuser`, `Auditor`), and `Account` (`Active`, `No account`, `Blocked`).
- **Interactive flows:** Edit `Person details` with live autosave, pay or reset the `$25.00` balance, filter the Logbook, send a message, open the vessel photo viewer, or open `Tideline changes`.
- **URL query parameters:** `mockup.html` accepts `?viewport=desktop|phone`, `?viewer=admin|customer|superuser|auditor`, `?account=active|no-account|blocked`, `?tab=overview|logbook|details`, and `?chrome=0` (hides the toolbar for clean screenshots).

## 4. Fits with

- **Previous details-pages draft (`docs/designs/details-pages/`):** Replaces the retired Oct 27 Person page draft for Tideline.
- **Design brief (`docs/design-system/brief.md`):** Follows the Tideline color tokens, Geist typography, four-depth glass model, shape-first glyphs, and role words (`Superuser`, `Admin`, `Customer`, `Visitor`, `Authority`).
- **Console shell (`docs/designs/console/`):** Uses the hovering Depth 3 Console sheet, `Helm Station`, `Manifest`, and `Engine Room` navigation, and Option A Superuser audit rules. Note: `#462` refinement dropped the Auditor role (`person-auditor-desktop.png` is not built by `#462`).
- **Information architecture (`docs/design-system/information-architecture.md`):** Keeps one shared Person page across `/console/users/:id` and `/account`. Features that need new backend models (`RelatedPeopleBox`, organizations `#242`, general documents, and SMS `#70`) remain separate slices unless built first.
- **Autosave convention (`AGENTS.md` #18):** Replaces the manual `Save` button on `Person details` with `useAutosave` and `SaveStatus`.
- **Related issues:** Replaces the pre-Tideline layout in `#151` and `#191` for Person Details, and aligns with `#347` and `#348`.

## 5. Not designed yet

Completed sibling Tideline handoffs now cover these items:

- Organization details and creation ([#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242), [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475)): [`docs/designs/organization-details/README.md`](../organization-details/README.md).
- Document evidence verification, add, check, and correction flows ([#243](https://github.com/Town-of-Provincetown/pierkeeper/issues/243)): [`docs/designs/documents-evidence/README.md`](../documents-evidence/README.md).

These controls remain undesigned:

- Vessel edit forms and inline Add or End forms for related people.
- Payment entry dialog (`Record a payment`) and photo upload dialog (`Add photo`).
- Configured SMS channel behavior ([#70](https://github.com/Town-of-Provincetown/pierkeeper/issues/70)).

## 6. Data in the mockups

All records in `mockup.html` and `screens/` are synthetic sample data:

- **People and staff:** Maria Costa, Ana Costa, Luis Costa, Flyer's Mooring Service, Dana Reyes, Sam Okafor, and Pat Lindqvist.
- **Identifiers and amounts:** `M-114`, `K-017`, `W-0341`, `2026-0005`, `2026-0003`, `INV-2026-0031`, `INV-2026-0029`, `HL-2208841`, `MS 4821 AB`, `$25.00`, `$24.00`, and `$420.00`.
- **Contact values and map:** `555` phone numbers, `example.com` emails, and synthetic Provincetown Harbor chart geometry.

## 7. Changes

- Dec 8, 2026: created Tideline Person Details design handoff (`mockup.html`, `README.md`, and 8 PNGs in `screens/`) for `#462`.
- Dec 16, 2026: linked completed Tideline handoffs for organizations ([#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242), [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475)) and document evidence ([#243](https://github.com/Town-of-Provincetown/pierkeeper/issues/243)) in `Not designed yet`.
- Dec 16, 2026: added `Send an invitation` in the `No account` banner (`#169`) with 15-minute cooldown feedback and inline ineligible messages. Added inline retry on failure and 44 px (`min-h-11`) mobile banner actions.
