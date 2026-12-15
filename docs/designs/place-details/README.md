# Place Details (Tideline design)

**Date:** Dec 15, 2026
**Status:** Draft for review for [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221) (`GH151-N03`). No application code changed.
**Input:** [`web/src/pages/AdminInventoryRecords.tsx`](../../../web/src/pages/AdminInventoryRecords.tsx), [`web/src/pages/AdminInventory.tsx`](../../../web/src/pages/AdminInventory.tsx), [`web/src/inventory/InventoryNodePanel.tsx`](../../../web/src/inventory/InventoryNodePanel.tsx), [`web/src/inventory/tree.ts`](../../../web/src/inventory/tree.ts), [`backend/internal/inventory/tree.go`](../../../backend/internal/inventory/tree.go), [`backend/queries/inventory.sql`](../../../backend/queries/inventory.sql), [`docs/architecture/inventory.md`](../../architecture/inventory.md), [`docs/designs/details-pages/README.md`](../details-pages/README.md), [`docs/designs/permit-details/README.md`](../permit-details/README.md), [`docs/design-system/brief.md`](../../design-system/brief.md), and issues [#183](https://github.com/Town-of-Provincetown/pierkeeper/issues/183), [#202](https://github.com/Town-of-Provincetown/pierkeeper/issues/202), and [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221).
**Design system:** [`docs/design-system/`](../../design-system/README.md) and [`web/src/tideline/`](../../../web/src/tideline/DetailsLayout.tsx)
**Mockup / editable source:** [`docs/designs/place-details/mockup.html`](./mockup.html)

This folder holds the Tideline design handoff for the location and spot Details page ([#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221)). Admins open it from `/console/inventory-records/:rootId`.

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [`screens/place-desktop.png`](./screens/place-desktop.png) | Spot Details · desktop | 1440 px | Occupied (`097`, 1 permit) | Depth 3 Desk Console sheet with path `Kayak racks › Ryder St. › 097`. `FactsBox` shows photo, mini-chart, and `Manage in Locations →`. Left column holds `Spot details`, `Photos`, and `Linked vessels`. Right column holds `Holders & permits`, `Message holder`, and `Logbook`. |
| [`screens/place-phone.png`](./screens/place-phone.png) | Spot Details · phone | 390 px | Occupied (`097`, 1 permit) | Single-column dock layout with `44 px` touch targets. `FactsBox` appears first with photo and map preview. Column A stacks above Column B. |
| [`screens/place-shared-desktop.png`](./screens/place-shared-desktop.png) | Shared Location · desktop | 1440 px | Shared (`4 of 10 open`) | Shared location `Town Beach › West Beach › Dinghy area B`. Shows `4 of 10 open` badge, inherited map point, and `Issue a permit` banner. `Linked vessels` matches all 6 active permits. |
| [`screens/place-retired-desktop.png`](./screens/place-retired-desktop.png) | Spot Details · desktop | 1440 px | Retired ancestor (`Ryder St.`) | Hatched neutral banner shows `Retired with a group above it`. Active permit `#KR-097` stays valid. New permit issuance stays blocked until staff restore the group in Locations. |
| [`screens/place-empty-desktop.png`](./screens/place-empty-desktop.png) | Spot Details · desktop | 1440 px | Open & empty (`098`) | Open spot `098` with `Open` badge and `GPS missing` badge. Shows `No map point yet`, `Issue a permit` banner, and disabled `Message holder` card. |
| [`screens/place-denied-desktop.png`](./screens/place-denied-desktop.png) | Spot Details · desktop | 1440 px | Denied (`403`) | Non-Admin guard view (`403 · Access denied`) without Console chrome or private record IDs. Links to public availability at `/available`. |

## 2. Main design decisions

1. **Admin screens use "location" and "spot" wording:** Following [`docs/design-system/README.md`](../../design-system/README.md), Admin screens call a single-permit unit a **spot** and a multi-permit unit a **location**. The folder keeps [`docs/designs/place-details/`](./README.md) to match the roadmap index. Setup actions read `"Manage in Locations →"` to match [`AdminInventory.tsx`](../../../web/src/pages/AdminInventory.tsx).
2. **Depth 3 Desk Console layout without `Arrange boxes`:** The page uses [`DetailsLayout`](../../../web/src/tideline/DetailsLayout.tsx) inside the Depth 3 Desk Console shell (`1360 px` sheet). Desktop shows `StateBannerGroup`, `FactsBox`, a 1/3 left column, and a 2/3 right column. Phone (`390 px`) stacks those sections with `44 px` touch targets.
3. **Preserve directory filters with `returnTo`:** The top breadcrumb returns to `/console/inventory-records/:rootId` and keeps filter, search, and page parameters via `returnTo`. Inside `FactsBox`, the full hierarchy (`Kayak racks › Ryder St. › 097`) uses `pathLabel` formatting.
4. **Setup edits stay in `/console/inventory`:** Structural edits (`Name`, `Code`, `Capacity`, `Map point`, group moves, and retirement) stay in `/console/inventory/:slug?node=<unitId>`. `FieldsBox` shows configured traits (`inventory_trait_defs`). It keeps `false` as `No`, `0` as `0`, and missing values as `Unknown · Add`.
5. **States use shape-first `StateGlyph` badges:** Single spots show `Open` (`open` ring) or `Occupied` (`held` dot). Shared locations show `4 of 10 open` or `No limit · 3 permits`. Retired units keep active permits valid and block new issuance.
6. **Map point resolution:** `FactsBox` resolves the map point from the unit geometry or an ancestor with `shares_location = true`. When neither exists, the chart zone shows `"No map point yet"` with a link to Locations.
7. **Admin-only holder and permit links keep public views PII-free:** `Holders & permits` links to `/console/users/:id` and `/console/permits/:key` for Admins only. Denied (`403`) screens render a clean Task/Public guard shell without Admin chrome.

## 3. Tweaks

Open [`docs/designs/place-details/mockup.html`](./mockup.html) in a browser to test interactive states.

- **Toolbar controls:** Switch `Viewport` (`Desktop`, `Phone`), `Scenario`, and `State` (`Normal`, `Loading`, `Error`, `Denied`).
- **Trait editing:** Click `Edit` or `Unknown · Add` in `Spot details` to test autosave (`Saving…` → `Saved ✓`).
- **Logbook and messaging:** Filter `Logbook` by `All`, `Permits`, `Setup`, or `Messages`. Send a message when one holder exists.
- **URL parameters:** Pass `?viewport=desktop|phone`, `?scenario=occupied|shared|unlimited|retired|empty`, `?state=normal|loading|error|denied`, and `?chrome=0`.

## 4. Fits with

- **Issues [#183](https://github.com/Town-of-Provincetown/pierkeeper/issues/183), [#202](https://github.com/Town-of-Provincetown/pierkeeper/issues/202), and [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221):** Defines the Tideline page design for the Place Details adapter. Follows paged directory reads ([#183](https://github.com/Town-of-Provincetown/pierkeeper/issues/183)) and `AdminInventoryRecords` ([#202](https://github.com/Town-of-Provincetown/pierkeeper/issues/202)).
- **Design brief ([`docs/design-system/brief.md`](../../design-system/brief.md)):** Uses Tideline colors, `Geist` and `Geist Mono` typography, tabular numerals, and `StateGlyph` badges. Chart magenta (`#C8197C`) marks only primary actions (`Issue a permit`, `Send`) and action-needed states (`GPS missing`).
- **Sibling Details pages ([`docs/designs/permit-details/`](../permit-details/README.md), [`docs/designs/details-pages/`](../details-pages/README.md)):** Matches [`DetailsLayout`](../../../web/src/tideline/DetailsLayout.tsx). Live `DetailsCard` renders 16 px sentence-case headings in `#0D1B1E`. The static mockup uses compact uppercase headings like [`docs/designs/permit-details/mockup.html`](../permit-details/mockup.html).

## 5. Not designed yet

- **`ListInventoryNodes` `Capacity != 1` gap:** On `origin/staging`, [`ListInventoryNodes`](../../../backend/queries/inventory.sql) joins at most one active permit. [`loadNodes`](../../../backend/internal/inventory/tree.go) omits `Holder` when `Capacity != 1`, and `InventoryHolder` lacks `holderUserId`. No endpoint lists historical permits or pending applications for a unit yet. Issue [#183](https://github.com/Town-of-Provincetown/pierkeeper/issues/183) or [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221) must add a multi-holder unit query.
- **Unit setup editing in Details:** Structural tree edits, capacity changes, code renames, map shapes, and retirement stay on `/console/inventory/:slug?node=<unitId>`.
- **Dedicated `place` subject pill icon:** [`SubjectPills`](../../../web/src/activity/SubjectPills.tsx) handles `person`, `vessel`, `mooring`, `permit`, `application`, and `invoice`. Adding a `place` glyph waits for [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221) implementation.
- **Public spot detail page:** Public `/available` and `/inventory/:slug` views keep their existing `InventoryBrowser` flow without holder data.

## 6. Data in the mockups

All records in [`mockup.html`](./mockup.html) and [`screens/`](./screens/) are synthetic sample data.

- **Authority & staff:** Provincetown Harbor, Dana Reyes.
- **People:** Maria Costa (`maria.costa@example.com`, `(508) 555-0142`), Robert Silva (`robert.silva@example.com`), and Ana Souza (`ana.souza@example.com`).
- **Additional shared holders:** Thomas Baker, Claire Mendes, and Paul Cabral.
- **Vessels:** *Sea Wren* (14 ft Kayak), *Piping Plover* (12 ft Dinghy), *Sandpiper* (11 ft Dinghy), and *Tern* (13 ft Dinghy). Shared scenarios also list *Gull*, *Minnow*, and *Skiff 5*.
- **Locations:** `Kayak racks › Ryder St. › 097` and `098`. Also `Town Beach › West Beach › Dinghy area B` and `East Beach Storage`.
- **Permits:** `#KR-097`, `#KR-2025-041`, `#DB-204`, `#DB-209`, and `#EB-101` near `42.0506, -70.1831`.

## 7. Changes

- Dec 15, 2026: isolated `403` shell, set `44 px` phone targets, and updated `open` badges for [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221). Switched UI text to `Locations` and `Beach vessel storage`, and reconciled linked vessels.
- Dec 15, 2026: created Tideline Place Details design handoff ([`README.md`](./README.md), [`mockup.html`](./mockup.html), and 6 PNGs) for [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221) (`GH151-N03`).
