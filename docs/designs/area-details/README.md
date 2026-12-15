# Area Details (Tideline design)

**Date:** Dec 15, 2026
**Status:** Draft for review for [#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223) (`GH151-N05`). No application code changed.
**Input:** [`web/src/pages/AdminHarbor.tsx`](../../../web/src/pages/AdminHarbor.tsx), [`web/src/map/HarborMap.tsx`](../../../web/src/map/HarborMap.tsx), [`web/src/map/featureStyles.ts`](../../../web/src/map/featureStyles.ts), [`backend/queries/spatial.sql`](../../../backend/queries/spatial.sql), [`backend/internal/spatial/service.go`](../../../backend/internal/spatial/service.go), [`docs/architecture/maps.md`](../../architecture/maps.md), [`docs/designs/details-pages/README.md`](../details-pages/README.md), [`docs/designs/permit-details/README.md`](../permit-details/README.md), and issues [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4), [#185](https://github.com/Town-of-Provincetown/pierkeeper/issues/185), [#204](https://github.com/Town-of-Provincetown/pierkeeper/issues/204), and [#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223).
**Design system:** [`docs/design-system/`](../../design-system/README.md) and [`web/src/tideline/`](../../../web/src/tideline/DetailsLayout.tsx)
**Mockup / editable source:** [`docs/designs/area-details/mockup.html`](./mockup.html)

This folder holds the Tideline design handoff for Area Details ([#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223)). It covers `mooring_fields` and `restricted_areas` opened from `/console/areas`.

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [`screens/area-field-desktop.png`](./screens/area-field-desktop.png) | Area Details · desktop | 1440 px | Mooring field (`Inner Harbor Mooring Field`) | Depth 3 Desk Console sheet with wide `HarborMap` preview in `FactsBox`. Shows `48 moorings`, `18 waiting`, `4.2 ft – 14.8 ft` MLLW depth range, and `Schema pending` rows. Includes `"Message holders in this area"` and Admin mooring and holder links. |
| [`screens/area-field-phone.png`](./screens/area-field-phone.png) | Area Details · phone | 390 px | Mooring field (`Inner Harbor Mooring Field`) | Single-column dock layout with `44 px` touch targets and `44 px` subject pills. `FactsBox` appears first with full-width map preview. Column A stacks above Column B. |
| [`screens/area-restricted-desktop.png`](./screens/area-restricted-desktop.png) | Area Details · desktop | 1440 px | Restricted area (`MacMillan Pier Approach`) | Red-outlined polygon on `HarborMap` with centered label inside borders. Shows `—` for moorings and waiting counts, info banner, and `Schema pending` `Rules` and `Notices`. |
| [`screens/area-missing-geom-desktop.png`](./screens/area-missing-geom-desktop.png) | Area Details · desktop | 1440 px | Missing geometry (`No map geometry`) | Action banner and `"No map geometry"` empty chart state. Explains that drawing a boundary in Harbor settings calculates moorings and depth. |
| [`screens/area-retired-desktop.png`](./screens/area-retired-desktop.png) | Area Details · desktop | 1440 px | Archived (`Nov 2, 2026`) | Hatched neutral banner showing `Archived on Nov 2, 2026` and `Restore area`. Archived areas hide from public maps and placement checks while keeping historical records intact. |
| [`screens/area-denied-desktop.png`](./screens/area-denied-desktop.png) | Area Details · desktop | 1440 px | Denied (`403`) | Non-Admin guard view (`403 · Access denied`) without Console chrome or `/console/areas` links. Points to the public chart at `/`. |

## 2. Main design decisions

1. **Strictly `mooring_fields` and `restricted_areas` only ([#185](https://github.com/Town-of-Provincetown/pierkeeper/issues/185) D1 `C`):** Per [#185](https://github.com/Town-of-Provincetown/pierkeeper/issues/185) refinement decision D1 (`C`), Area Details covers only `mooring_fields` and `restricted_areas`. It excludes `harbors` and `permit_areas`, which supersedes [`docs/designs/details-pages/README.md`](../details-pages/README.md) §4.7.
2. **Prominent `HarborMap` preview in `FactsBox`:** An area has no holder, so the map preview uses a `380 px` slot in `FactsBox`. On `390 px` phones, the map spans full width. It draws polygons (`green` dashed for mooring fields, `red` for restricted areas), covered moorings, and `"Open chart →"`.
3. **Mooring counts (`ST_Covers`), [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4) waitlists, and depth:** A `Mooring field` shows `ST_Covers` mooring counts by status (`0` distinct from `—`). It also shows MLLW depth range from `depth_surveys` (`ft` or `m`), plus [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4) `18 waiting`. A `Restricted area` shows `—` for counts and enforces `ValidateMooringPoint` (`in_restricted_area`).
4. **No inline `MessageComposer`:** Matches [`docs/designs/details-pages/README.md`](../details-pages/README.md). Messaging every holder in an area is a group action, so `"Message holders in this area"` opens `/console/messages/new`.
5. **Admin-only holder links and `returnTo` filter preservation:** Mooring rows link to `/console/moorings/:id` and holder names link to `/console/users/:id` for Admins only. Top back navigation returns to `/console/areas` with saved `returnTo` filters and selection.
6. **Setup edits stay on `/console/harbor`:** Drawing polygons, editing vertices, restoring archived areas, and changing [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4) waitlist toggles stay inside `/console/harbor`. UI controls use plain language and avoid exposing SQL, Go, or issue tokens.
7. **Archived column and custom fields:** `mooring_fields` and `restricted_areas` use `removed_at IS NOT NULL` instead of an `active` boolean column (`0161`). `mooring_field_definitions` (`0150`) defines custom fields on individual `moorings`, not on `mooring_fields` areas.
8. **Rules (`I41`) and Notices (`I42`):** Both `FieldsBox` rows stay `— · Schema pending` until area rules and harbor notices schemas land.

## 3. Tweaks

Open [`docs/designs/area-details/mockup.html`](./mockup.html) in a browser to test interactive states.

- **Toolbar controls:** Switch `Viewport` (`Desktop`, `Phone`), `Scenario`, and `State` (`Normal`, `Loading`, `Error`, `Denied`).
- **Waitlist and filters:** Toggle [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4) `Waitlist` (`Open` vs. `Closed`), filter moorings, and filter `Logbook`.
- **URL parameters:** Pass `?viewport=desktop|phone`, `?scenario=field|restricted|missing-geom|retired`, `?waitlist=open|closed`, `?state=normal|loading|error|denied`, and `?chrome=0`.

## 4. Fits with

- **Issues [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4), [#185](https://github.com/Town-of-Provincetown/pierkeeper/issues/185) D1 (`C`), [#204](https://github.com/Town-of-Provincetown/pierkeeper/issues/204), and [#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223):** Defines Area Details for `/console/areas` ([#204](https://github.com/Town-of-Provincetown/pierkeeper/issues/204)). Follows [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4) and [#185](https://github.com/Town-of-Provincetown/pierkeeper/issues/185), and supersedes [`docs/designs/details-pages/README.md`](../details-pages/README.md) §4.7.
- **Design brief ([`docs/design-system/brief.md`](../../design-system/brief.md)):** Uses Tideline palette, `Geist` and `Geist Mono`, tabular numerals, `StateGlyph` shapes, and Depth 3 Desk Console. Chart magenta (`#C8197C`) marks only primary actions and action-needed states.
- **Sibling Details pages ([`docs/designs/permit-details/`](../permit-details/README.md), [`docs/designs/details-pages/`](../details-pages/README.md)):** Uses `DetailsLayout`, `StateBannerGroup`, `FactsBox`, `FieldsBox`, `DetailsCard`, and scoped `Logbook`.

## 5. Not designed yet

- **Harbors and permit areas ([#185](https://github.com/Town-of-Provincetown/pierkeeper/issues/185) D1 `C`):** Excluded from `/console/areas` and Area Details by [#185](https://github.com/Town-of-Provincetown/pierkeeper/issues/185) D1 (`C`).
- **Structured area `Rules` ([#160](https://github.com/Town-of-Provincetown/pierkeeper/issues/160) `I41`) and `Harbor notices` ([#160](https://github.com/Town-of-Provincetown/pierkeeper/issues/160) `I42`):** Stay `— · Schema pending` until dedicated tables land.
- **Dedicated `area` subject pill icon:** [`SubjectPills`](../../../web/src/activity/SubjectPills.tsx) handles `person`, `vessel`, `mooring`, `permit`, `application`, and `invoice`. Adding an `area` pill waits for [#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223) implementation.

## 6. Data in the mockups

All records in [`mockup.html`](./mockup.html) and [`screens/`](./screens/) are synthetic sample data.

- **Authority & staff:** Provincetown Harbor, Dana Reyes.
- **Areas & harbor:** *Inner Harbor Mooring Field* (`Main Harbor`, `48 moorings`, `18 waiting`, `4.2 ft – 14.8 ft MLLW`). Also *MacMillan Pier Approach* (`Restricted area`).
- **Moorings, vessels & people:** `M-114` (Maria Costa, *Blue Heron*, `23 ft`), `M-115` (`Available`), and `M-118` (Robert Silva, *Sea Mist*, `26 ft`). Also includes `M-121` (`Expired`) and `M-124` (`Derelict`).

## 7. Changes

- Dec 15, 2026: isolated `403` guard view, set `44 px` phone targets, and centered restricted-area SVG text for [#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223). Replaced SQL and issue tokens in UI text and aligned §1 banner wording.
- Dec 15, 2026: created Tideline Area Details design handoff ([`README.md`](./README.md), [`mockup.html`](./mockup.html), and 6 PNGs) for [#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223) (`GH151-N05`).
