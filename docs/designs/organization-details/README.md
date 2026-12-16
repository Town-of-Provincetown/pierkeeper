# Organization Details and Creation (Tideline design)

**Date:** Dec 16, 2026
**Status:** Draft for review for [#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242) (`GH151-N02`) and [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475) (`GH151-P10`). No application code changed.
**Input:** [`web/src/people/NewPersonForm.tsx`](../../../web/src/people/NewPersonForm.tsx), [`web/src/people/CustomerPicker.tsx`](../../../web/src/people/CustomerPicker.tsx), [`web/src/people/PersonPage.tsx`](../../../web/src/people/PersonPage.tsx), [`web/src/pages/AdminUsers.tsx`](../../../web/src/pages/AdminUsers.tsx), [`backend/migrations/0176_organizations_foundation.up.sql`](../../../backend/migrations/0176_organizations_foundation.up.sql), [`backend/queries/organizations.sql`](../../../backend/queries/organizations.sql), [`docs/superpowers/specs/2026-12-09-contact-organization-credential-adr.md`](../../superpowers/specs/2026-12-09-contact-organization-credential-adr.md), [`docs/designs/details-pages/README.md`](../details-pages/README.md), [`docs/designs/person-details/README.md`](../person-details/README.md), [`docs/designs/area-details/README.md`](../area-details/README.md), [`docs/design-system/brief.md`](../../design-system/brief.md), and issues [#158](https://github.com/Town-of-Provincetown/pierkeeper/issues/158), [#168](https://github.com/Town-of-Provincetown/pierkeeper/issues/168), [#225](https://github.com/Town-of-Provincetown/pierkeeper/issues/225), [#226](https://github.com/Town-of-Provincetown/pierkeeper/issues/226), [#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242), and [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475).
**Design system:** [`docs/design-system/`](../../design-system/README.md) and [`web/src/tideline/`](../../../web/src/tideline/DetailsLayout.tsx)
**Mockup / editable source:** [`docs/designs/organization-details/mockup.html`](./mockup.html)

This folder holds the Tideline design handoff for Organization Details ([#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242)) and Organization Creation ([#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475)). It covers the organization record page, the People directory `Organizations` tab, and the `NewPersonForm` organization workflow.

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [`screens/org-desktop.png`](./screens/org-desktop.png) | Organization Details · desktop | 1440 px | Active · Normal | Depth 3 Desk Console sheet at `/<slug>/console/organizations/:id` with no-login banner, square initials `FactsBox`, and two-column Tideline cards. |
| [`screens/org-phone.png`](./screens/org-phone.png) | Organization Details · phone | 390 px | Active · Normal | Single-column dock layout with `44 px` touch targets. `FactsBox` stacks above Column A and Column B with zero horizontal overflow. |
| [`screens/org-no-email-desktop.png`](./screens/org-no-email-desktop.png) | Organization Details · desktop | 1440 px | Missing contact email | Stacked no-login and missing-email banners with an inline `Add contact email` action. Omits invitation, login-block, and staff-role controls. |
| [`screens/org-denied-desktop.png`](./screens/org-denied-desktop.png) | Organization Details · desktop | 1440 px | Denied (`403`) | Isolated Depth 2 Task guard view without Console chrome or Admin links. Shows `StateGlyph` (`403 · Permission required`) and `← Back to harbor chart`. |
| [`screens/people-organizations-desktop.png`](./screens/people-organizations-desktop.png) | People directory · desktop | 1440 px | `Organizations` tab | Existing `AdminUsers` index with `Organizations 14` tab active, square initials avatars, `Organization` badges, `No sign-in`, and `Open →` links. |
| [`screens/new-org-lookup-desktop.png`](./screens/new-org-lookup-desktop.png) | New organization form · desktop | 1440 px | Lookup · Normal | Inline `FormShell` card above the People table with `Individual`/`Organization` toggle, 7-field cross-town lookup, and suppressed password-link checkbox. |
| [`screens/new-org-duplicate-desktop.png`](./screens/new-org-duplicate-desktop.png) | New organization form · desktop | 1440 px | Duplicate warning | Blank-state duplicate warning banner with `Use matching organization` and `Add new organization anyway`, plus an already-in-town match link. |
| [`screens/new-org-lookup-phone.png`](./screens/new-org-lookup-phone.png) | New organization form · phone | 390 px | Lookup · Normal | Single-column creation form with full-width `Individual`/`Organization` toggle, stacked lookup matches, and `44 px` buttons and inputs. |

## 2. Main design decisions

1. **Coordinated organization route (`/<slug>/console/organizations/:id`):** [#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242) and [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475) use `/<slug>/console/organizations/:id` for town organization records. Never route an organization identifier through `/console/users/:id`. Register `/console/organizations/:id` in [`web/src/App.tsx`](../../../web/src/App.tsx) and [`backend/internal/webui/embed.go`](../../../backend/internal/webui/embed.go) `routeTable`, and call `usePageTitle`.
2. **Square initials avatar distinguishes organizations from people:** Organization records render a rounded-square initials mark (`10 px` radius, Abyss `#0D1B1E` fill, Paper `#FBFCFB` ink). Individual records keep the circular [`PersonAvatar`](../../../web/src/people/PersonAvatar.tsx).
3. **Strict no-login and no-staff-role separation:** Every organization page displays the `Organization record · No sign-in` banner. Organization pages and directory rows omit `Send an invitation`, `Block login`, `Block in my towns`, and staff-role selectors. `NewPersonForm` hides `Send a link to set a password` in `Organization` mode and displays a concise no-sign-in note.
4. **In-place fix for missing contact email:** When an organization lacks a contact email, a Chart magenta action banner explains that emailed invoices and group messages skip the organization. Clicking `Add contact email` opens an inline `FormShell` editor in the same step.
5. **Single People directory with `Organizations` tab:** Organizations appear inside `/<slug>/console/users` under the `Organizations` saved view and `Kind` filter. Staff use one People directory instead of a separate Organizations index. Each organization row links to `/<slug>/console/organizations/:id` via `Open →`.
6. **Privacy-bounded cross-town lookup and duplicate warning:** The global lookup returns only seven fields: `id`, `Legal name`, `State`, `Entity kind`, `Registration number`, `Already in this town`, and `localRecordId`. It hides contact details and other towns' records. Leaving `State` blank on a matching legal name shows a hatched warning with `Use matching organization` and `Add new organization anyway`.
7. **Individual-only protection in embedded `CustomerPicker`:** Embedded forms inside individual-only pickers (such as [`CustomerPicker`](../../../web/src/people/CustomerPicker.tsx) on counter issue pages) keep individual creation only until those flows support organization holders. This prevents an organization record from entering an individual-only lookup.
8. **Shared Tideline cards, read-only `RelatedPeopleBox`, and zero nested forms:** Organization Details uses `DetailsLayout` (`1fr 2fr` desktop, single-column `390 px` phone), `FactsBox`, and autosaved `Organization details` (`useAutosave` and `SaveStatus`). Column A includes read-only `RelatedPeopleBox` (`Manager` and `Associate` roles only, zero `Owner`, zero inline Add/End forms per [#225](https://github.com/Town-of-Provincetown/pierkeeper/issues/225) D1 `A`), `Vessels`, and `Documents`. Column B includes `Serviced moorings`, `Permits`, `Billing`, and `Logbook`. Every view renders zero nested `<form>` elements.
9. **Isolated `403` guard view and `44 px` phone targets:** Unauthorized Customers and Visitors see an isolated Depth 2 Task guard sheet without Console chrome, sidebar navigation, or Admin links. Every interactive target at `390 px` measures at least `44 px` high.

## 3. Tweaks

Open [`docs/designs/organization-details/mockup.html`](./mockup.html) in a browser to test interactive states.

- **Toolbar controls:** Switch `Viewport` between `Desktop (1440 px)` and `Phone (390 px)`. Switch `Screen` between `Organization details`, `People · Organizations`, and `New organization form`. Switch `State` between `Normal`, `No email`, `Duplicate warn`, `403 Denied`, `Loading`, and `Error`.
- **Interactive flows:** Click `Edit` on `Organization details` to preview autosave (`Saved ✓` and `Done`). Click `Add contact email` in `No email` state to open the inline editor. Switch `Individual` and `Organization` in `New organization form` to verify password-link suppression. Switch `Permits` tabs and `Logbook` filters.
- **URL query parameters:** Pass `?viewport=desktop|phone`, `?screen=detail|directory|new-org`, `?state=normal|no-email|denied|duplicate-warn|loading|error`, and `?chrome=0` to hide the prototype toolbar.

## 4. Fits with

- **ADR [#158](https://github.com/Town-of-Provincetown/pierkeeper/issues/158) and migration `0176` ([#168](https://github.com/Town-of-Provincetown/pierkeeper/issues/168)):** Matches global `organizations`, tenant-scoped `organization_town_records`, the 7-field `SearchGlobalOrganizations` projection, and zero-credential enforcement.
- **Issues [#225](https://github.com/Town-of-Provincetown/pierkeeper/issues/225), [#226](https://github.com/Town-of-Provincetown/pierkeeper/issues/226), [#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242), and [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475):** Resolves the Rule 6 organization design requirement for [#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242) and coordinates the destination route and creation flow with [#226](https://github.com/Town-of-Provincetown/pierkeeper/issues/226) and [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475).
- **Design brief ([`docs/design-system/brief.md`](../../design-system/brief.md)):** Uses the 11 Tideline hex tokens, `Geist` and `Geist Mono`, tabular numerals, and shape-first `StateGlyph` icons. Uses Depth 3 Desk Console, Depth 2 Task guard sheet, and the four role words (`Superuser`, `Admin`, `Customer`, `Visitor`).
- **Sibling Details pages ([`docs/designs/person-details/`](../person-details/README.md), [`docs/designs/area-details/`](../area-details/README.md), [`docs/designs/details-pages/`](../details-pages/README.md)):** Completes the Organization page listed under `Not designed yet` in both sibling READMEs. Note that live [`DetailsCard`](../../../web/src/tideline/DetailsLayout.tsx) renders `16 px` sentence-case headings while static Tideline mockups use compact `12 px` uppercase section labels.

## 5. Not designed yet

- **Inline Add and End forms for `RelatedPeopleBox`:** Remains a separate UI follow-up after [#224](https://github.com/Town-of-Provincetown/pierkeeper/issues/224) and [#225](https://github.com/Town-of-Provincetown/pierkeeper/issues/225) D1 `A`.
- **Organization deactivation confirmation dialog:** Deactivating or reactivating a town organization record waits for a dedicated inline `ActionMenu` confirmation slice.
- **Customer portal view for organization Managers:** Only the Admin Console view and the `403` non-Admin guard view are designed here.
- **Configured SMS channel controls ([#70](https://github.com/Town-of-Provincetown/pierkeeper/issues/70)):** Out of scope for [#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242) and [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475).

## 6. Data in the mockups

All records in [`mockup.html`](./mockup.html) and [`screens/`](./screens/) are synthetic sample data.

- **Authority and staff:** Provincetown Harbor, Dana Reyes.
- **Organizations:** Outer Cape Marine Services, LLC (`MA`, `LLC`, `001482910`), Outer Cape Shellfish Co-op (`MA`, `Nonprofit`, `001893412`), Harbor Marine Supply LLC (`MA`, `LLC`, `001674205`), Flyer's Mooring Service, Provincetown Charter Fishing, Bayview Boatyard Trust, Cape End Marine Conservation, and Schooner Wharf Ferry Corp.
- **People, vessels, and moorings:** Elena Costa (`Manager`), Tomas Duarte (`Associate`), Nora Breen (former `Associate`), Maria Costa (*Blue Heron*, `M-114`), Robert Silva (*Sea Mist*, `M-118`), *Cape Hauler* (`MA 4821 ZP`), and *Shoal Runner* (`MA 6104 ZP`).
- **Identifiers and contacts:** Permits `CM-2026-004`, `WS-2026-019`, application `2026-0091`, invoices `INV-2026-0118` (`$1,420.00`) and `INV-2026-0044` (`$850.00`), `555` phone numbers, and `example.com` emails.

## 7. Changes

- Dec 16, 2026: created Tideline Organization Details and Creation design handoff ([`README.md`](./README.md), [`mockup.html`](./mockup.html), and 8 PNGs in [`screens/`](./screens/)) for [#242](https://github.com/Town-of-Provincetown/pierkeeper/issues/242) and [#475](https://github.com/Town-of-Provincetown/pierkeeper/issues/475).
