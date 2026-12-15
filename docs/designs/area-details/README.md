# Area Details (Tideline design)

**Date:** Dec 15, 2026
**Status:** Draft for review for [#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223) (`GH151-N05`). No application code changed.
**Input:** [`web/src/pages/AdminHarbor.tsx`](../../../web/src/pages/AdminHarbor.tsx), [`web/src/map/HarborMap.tsx`](../../../web/src/map/HarborMap.tsx), [`web/src/map/featureStyles.ts`](../../../web/src/map/featureStyles.ts), [`backend/queries/spatial.sql`](../../../backend/queries/spatial.sql), [`backend/internal/spatial/service.go`](../../../backend/internal/spatial/service.go), [`docs/architecture/maps.md`](../../architecture/maps.md), [`docs/designs/details-pages/README.md`](../details-pages/README.md), [`docs/designs/permit-details/README.md`](../permit-details/README.md), and issues [#4](https://github.com/Town-of-Provincetown/pierkeeper/issues/4), [#185](https://github.com/Town-of-Provincetown/pierkeeper/issues/185), [#204](https://github.com/Town-of-Provincetown/pierkeeper/issues/204), and [#223](https://github.com/Town-of-Provincetown/pierkeeper/issues/223).
**Design system:** [`docs/design-system/`](../../design-system/README.md) and [`web/src/tideline/`](../../../web/src/tideline/DetailsLayout.tsx)
**Mockup / editable source:** [`docs/designs/area-details/mockup.html`](./mockup.html)

This folder holds the Tideline design handoff for Area Details ([`#223`](https://github.com/Town-of-Provincetown/pierkeeper/issues/223)), covering `mooring_fields` and `restricted_areas` opened from `/console/areas`.

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [`screens/area-field-desktop.png`](./screens/area-field-desktop.png) | Area Details · desktop | 1440 px | Mooring field (`Inner Harbor Mooring Field`) | Depth 3 Desk Console sheet with prominent `HarborMap` polygon and mooring preview in `FactsBox`, `ST_Covers` mooring breakdown (`48 moorings`), `#4` per-field `18 waiting` (`Waitlist: Open`), MLLW `Depth range` (`4.2 ft – 14.8 ft`), `Schema pending` `Rules` and `Notices`, `"Message holders in this area"` link, and Admin-only mooring and holder links. |
| [`screens/area-field-phone.png`](./screens/area-field-phone.png) | Area Details · phone | 390 px | Mooring field (`Inner Harbor Mooring Field`) | Single-column dock layout: sticky bar (`44 px` touch targets), `FactsBox` first with full-width map preview, Column A (`Area details`, `Waitlist`), then Column B (`Moorings in this field`, `Logbook`). |
| [`screens/area-restricted-desktop.png`](./screens/area-restricted-desktop.png) | Area Details · desktop | 1440 px | Restricted area (`MacMillan Pier Approach`) | Red-outlined restricted polygon on `HarborMap`, `—` for moorings and waiting counts, info banner explaining `ValidateMooringPoint` (`in_restricted_area`) exclusion, and `Schema pending` `Rules` and `Notices`. |
| [`screens/area-missing-geom-desktop.png`](./screens/area-missing-geom-desktop.png) | Area Details · desktop | 1440 px | Missing geometry (`No map geometry`) | Hatched warning banner and `"No map geometry"` empty chart state explaining that `ST_Covers` mooring counts and depth range wait for a valid polygon in Harbor settings. |
| [`screens/area-retired-desktop.png`](./screens/area-retired-desktop.png) | Area Details · desktop | 1440 px | Archived (`removed_at IS NOT NULL`) | Hatched neutral banner showing `Archived · Removed on Nov 2, 2026`, explaining that archived areas hide from the public map and placement checks while keeping historical records and Restore in `/console/harbor`. |
| [`screens/area-denied-desktop.png`](./screens/area-denied-desktop.png) | Area Details · desktop | 1440 px | Denied (`403`) | Access refusal card (`403`) stating that Admin authorization is required for `/console/areas/:kind/:id` and related holder links, while the public chart stays at `/`. |

## 2. Main design decisions

1. **Strictly `mooring_fields` and `restricted_areas` only (`#185` D1 `C`):** Per [`#185`](https://github.com/Town-of-Provincetown/pierkeeper/issues/185) refinement decision D1 (`C`), Area Details covers only `mooring_fields` and `restricted_areas`. It excludes `harbors` and `permit_areas`, which supersedes the older `Other` tab draft in [`docs/designs/details-pages/README.md`](../details-pages/README.md) §4.7.
2. **Prominent `HarborMap` preview in `FactsBox`:** An area has no holder, so the map preview takes a wide `380 px` slot in `FactsBox`. On `390 px` phones, the map spans full width. It renders the area polygon (`green` dashed for mooring fields, `red` for restricted areas), covered moorings by status, and `"Open chart →"`.
3. **Mooring breakdown (`ST_Covers`), `#4` waiting counts, and MLLW depth range:** A `Mooring field` shows the `ST_Covers` mooring count by status (keeping `0` distinct from `—`). It also shows MLLW depth range from `depth_surveys` (`ft` or `m`), plus `#4` `18 waiting` and open/closed status. A `Restricted area` displays `—` for moorings and waiting counts, and explains `ValidateMooringPoint` (`in_restricted_area`).
4. **No inline `MessageComposer`:** Matches [`docs/designs/details-pages/README.md`](../details-pages/README.md). Messaging every holder in an area is a group action, so `"Message holders in this area"` links to `/console/messages/new`.
5. **Admin-only holder links and `returnTo` filter preservation:** Mooring rows link to `/console/moorings/:id` and current holder names link to `/console/users/:id` for authorized Admins only. Top back navigation returns to `/console/areas` while preserving URL filter, search, list/map mode, and selection parameters (`returnTo`).
6. **Setup edits stay on `/console/harbor`:** Drawing polygons, editing vertices, restoring archived areas, and changing `#4` waitlist open/closed toggles remain inside `/console/harbor` via `"Edit in Harbor settings →"`.
7. **Archived (`removed_at IS NOT NULL`) vs. `active` boolean and `mooring_field_definitions`:** `mooring_fields` and `restricted_areas` use `removed_at IS NOT NULL` rather than an `active` boolean column (`0161`). `mooring_field_definitions` (`0150`) defines custom fields on individual `moorings`, not attributes on `mooring_fields` polygon areas.
8. **`Rules` (`I41`) and `Notices` (`I42`) stay `— · Schema pending`:** Both `FieldsBox` rows stay visibly `— · Schema pending` until area rules and harbor notices schemas land.

## 3. Tweaks

Open [`docs/designs/area-details/mockup.html`](./mockup.html) in any browser to test interactive states:

- **Toolbar controls:** Switch `Viewport` (`Desktop (1440 px)`, `Phone (390 px)`), `Scenario` (`Mooring field`, `Restricted area`, `Missing geometry`, `Archived`), and `State` (`Normal`, `Loading`, `Error`, `Denied (403)`).
- **Interactive flows:** Filter moorings inside the field (`All`, `Assigned`, `Available`, `Other`), toggle `#4` `Waitlist open` vs. `Waitlist closed` preview state, filter `Logbook` (`All`, `Moorings`, `Waitlist`, `Setup`), and inspect preserved `returnTo` URL toast previews.
- **URL query parameters:** `?viewport=desktop|phone`, `?scenario=field|restricted|missing-geom|retired`, `?waitlist=open|closed`, `?state=normal|loading|error|denied`, and `?chrome=0` (hides the prototype toolbar for screenshots).

## 4. Fits with

- **Issues [`#4`](https://github.com/Town-of-Provincetown/pierkeeper/issues/4), [`#185`](https://github.com/Town-of-Provincetown/pierkeeper/issues/185) D1 (`C`), [`#204`](https://github.com/Town-of-Provincetown/pierkeeper/issues/204), and [`#223`](https://github.com/Town-of-Provincetown/pierkeeper/issues/223):** Defines Area Details for `/console/areas` (`#204`). Follows `#4` and `#185`, and supersedes the `Other` tab in `details-pages/README.md` §4.7.
- **Design brief ([`docs/design-system/brief.md`](../../design-system/brief.md)):** Uses the Tideline palette, `Geist` and `Geist Mono`, tabular numerals, `StateGlyph` shapes, and Depth 3 Desk Console. Chart magenta (`#C8197C`) marks only primary actions (`Message holders in this area`, `Edit in Harbor settings`).
- **Sibling Details pages ([`docs/designs/permit-details/`](../permit-details/README.md), [`docs/designs/details-pages/`](../details-pages/README.md)):** Uses `DetailsLayout`, `StateBannerGroup`, `FactsBox`, `FieldsBox`, `DetailsCard`, and scoped `Logbook`.

## 5. Not designed yet

- **Harbors and permit areas (`#185` D1 `C`):** Excluded from `/console/areas` and Area Details by `#185` D1 `C`.
- **Structured area `Rules` (`#160` `I41`) and `Harbor notices` (`#160` `I42`):** Remain `— · Schema pending` until dedicated tables land.
- **Dedicated `area` subject pill icon:** [`SubjectPills`](../../../web/src/activity/SubjectPills.tsx) currently handles `person`, `vessel`, `mooring`, `permit`, `application`, and `invoice`. Adding an `area` pill is deferred to `#223` implementation.

## 6. Data in the mockups

All records in `mockup.html` and `screens/` are synthetic sample data:

- **Authority & staff:** Provincetown Harbor, Dana Reyes.
- **Areas & harbor:** *Inner Harbor Mooring Field* (`Main Harbor`, `48 moorings`, `18 waiting`, `4.2 ft – 14.8 ft MLLW`), *MacMillan Pier Approach* (`Restricted area`).
- **Moorings, vessels & people:** `M-114` (Maria Costa, *Blue Heron*, `23 ft`), `M-115` (`Available`), `M-118` (Robert Silva, *Sea Mist*, `26 ft`), `M-121` (`Expired`), `M-124` (`Derelict`).

## 7. Changes

- Dec 15, 2026: created Tideline Area Details design handoff (`README.md`, `mockup.html`, and 6 PNGs in `screens/`) for `#223` (`GH151-N05`).
