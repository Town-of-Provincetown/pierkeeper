# Place Details (Tideline design)

**Date:** Dec 15, 2026
**Status:** Draft for review for [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221) (`GH151-N03`). No application code changed.
**Input:** [`web/src/pages/AdminInventoryRecords.tsx`](../../../web/src/pages/AdminInventoryRecords.tsx), [`web/src/inventory/InventoryNodePanel.tsx`](../../../web/src/inventory/InventoryNodePanel.tsx), [`web/src/inventory/tree.ts`](../../../web/src/inventory/tree.ts), [`backend/internal/inventory/tree.go`](../../../backend/internal/inventory/tree.go), [`backend/queries/inventory.sql`](../../../backend/queries/inventory.sql), [`docs/architecture/inventory.md`](../../architecture/inventory.md), [`docs/designs/details-pages/README.md`](../details-pages/README.md), [`docs/designs/permit-details/README.md`](../permit-details/README.md), [`docs/design-system/brief.md`](../../design-system/brief.md), and issues [#183](https://github.com/Town-of-Provincetown/pierkeeper/issues/183), [#202](https://github.com/Town-of-Provincetown/pierkeeper/issues/202), and [#221](https://github.com/Town-of-Provincetown/pierkeeper/issues/221).
**Design system:** [`docs/design-system/`](../../design-system/README.md) and [`web/src/tideline/`](../../../web/src/tideline/DetailsLayout.tsx)
**Mockup / editable source:** [`docs/designs/place-details/mockup.html`](./mockup.html)

This folder holds the Tideline design handoff for the dedicated location and spot Details page ([`#221`](https://github.com/Town-of-Provincetown/pierkeeper/issues/221)) opened from `/console/inventory-records/:rootId`.

## 1. The screens

| File | Artboard | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [`screens/place-desktop.png`](./screens/place-desktop.png) | Spot Details · desktop | 1440 px | Occupied (`097`, 1 permit) | Depth 3 Desk Console sheet with breadcrumb path (`Kayak racks › Ryder St. › 097`), `FactsBox` photo and mini-chart, `Manage in Inventory →`, 1/3 left column (`FieldsBox`, `Photos`, `Linked vessels`), and 2/3 right column (`Holders & permits`, `Message holder`, `Logbook`). |
| [`screens/place-phone.png`](./screens/place-phone.png) | Spot Details · phone | 390 px | Occupied (`097`, 1 permit) | Single-column phone reading order: sticky bar (`44 px` touch targets), `FactsBox` first with photo and map preview, Column A (`Spot details`, `Photos`, `Linked vessels`), then Column B (`Holders & permits`, `Message holder`, `Logbook`). |
| [`screens/place-shared-desktop.png`](./screens/place-shared-desktop.png) | Shared Location · desktop | 1440 px | Shared (`4 of 10 open`) | Shared location (`Town Beach › West Beach › Dinghy area B`) with capacity `4 of 10 open`, inherited `shares_location` map point (`inherited from Town Beach`), Chart magenta `+ Issue a permit` banner, and multi-holder permit list linking to Admin person and permit pages. |
| [`screens/place-retired-desktop.png`](./screens/place-retired-desktop.png) | Spot Details · desktop | 1440 px | Retired ancestor (`Ryder St.`) | Hatched neutral banner showing `Retired with a group above it`. The active permit `#KR-097` remains valid while `+ Issue a permit` stays blocked until staff restore the parent group in Inventory. |
| [`screens/place-empty-desktop.png`](./screens/place-empty-desktop.png) | Spot Details · desktop | 1440 px | Open & empty (`098`) | Open spot (`Kayak racks › Ryder St. › 098`) with missing map point (`No map point yet`), empty photo placeholder, zero permits, Chart magenta `Issue a permit` banner, and disabled `Message holder` card. |
| [`screens/place-denied-desktop.png`](./screens/place-denied-desktop.png) | Spot Details · desktop | 1440 px | Denied (`403`) | Access refusal card (`403`) explaining that holder and permit details require an Admin role, with a link to public availability at `/available` and `/inventory/kayak-racks`. |

## 2. Main design decisions

1. **Admin screens use "location" and "spot" wording:** Following [`docs/design-system/README.md`](../../design-system/README.md), Admin labels call a single-permit unit a **spot** and a group or multi-permit unit a **location**. The folder keeps `place-details` to match the roadmap index. The setup button keeps `"Manage in Inventory →"` (`/console/inventory/:slug?node=<unitId>`).
2. **Depth 3 Desk Console layout without `Arrange boxes`:** The page uses [`DetailsLayout`](../../../web/src/tideline/DetailsLayout.tsx) inside the Depth 3 Desk Console shell (`1360 px` sheet over a frozen chart). Desktop shows `StateBannerGroup`, full-width `FactsBox`, a 1/3 left column, and a 2/3 right column. Phone (`390 px`) stacks `StateBannerGroup`, `FactsBox`, Column A, and Column B with `44 px` targets.
3. **Preserve directory filters with `returnTo`:** The top breadcrumb returns to `/console/inventory-records/:rootId` and keeps the URL filter, search, and page parameters via `returnTo`. Inside `FactsBox`, the full hierarchy (`Kayak racks › Ryder St. › 097`) uses `pathLabel` formatting.
4. **Setup edits stay in `/console/inventory`:** Structural changes (`Name`, `Code`, `Capacity`, `Map point`, moving groups, and retiring nodes) remain inside `/console/inventory/:slug?node=<unitId>` via `"Manage in Inventory →"`. `FieldsBox` displays configured traits (`inventory_trait_defs`) with `false` as `No`, numeric `0` as `0`, and missing values as `Unknown · Add`.
5. **Open, occupied, shared, and retired states use shape-first `StateGlyph` badges:** Single spots show `Open` (`open` ring) or `Occupied` (`held` dot). Shared locations show `"4 of 10 open"` or `"No limit · 3 permits"` (`unlimited` mode in `mockup.html`). Retired nodes show `Retired` or `Retired with a group above it` in a hatched neutral banner, keep existing active permits valid, and block new permit issuance.
6. **Inherited GPS vs. own point vs. missing map point:** `FactsBox` resolves the effective map point from the node's geometry or nearest ancestor with `shares_location = true` (`inherited from Town Beach`). When neither exists, the chart zone shows `"No map point yet"` with a link to place the point in Inventory.
7. **Admin-only holder and permit links keep public views PII-free:** `Holders & permits` links to `/console/users/:id` and `/console/permits/:key` for Admins only. Public `/available` and `/inventory/:slug` pages continue to omit all holder names, emails, and permit records.

## 3. Tweaks

Open [`docs/designs/place-details/mockup.html`](./mockup.html) in any browser to test interactive states:

- **Toolbar controls:** Switch `Viewport` (`Desktop (1440 px)`, `Phone (390 px)`), `Scenario` (`Occupied (097)`, `Shared (4 of 10)`, `No limit (3 permits)`, `Retired ancestor`, `Open · missing GPS`), and `State` (`Normal`, `Loading`, `Error`, `Denied`).
- **Interactive flows:** Click `Edit` or `Unknown · Add` in `Spot details` (`FieldsBox`) to test `FormShell` autosave (`Saving…` → `Saved ✓`). Filter `Logbook` by `All`, `Permits`, `Setup`, or `Messages`. Send a message when one active holder exists.
- **URL query parameters:** `?viewport=desktop|phone`, `?scenario=occupied|shared|unlimited|retired|empty`, `?state=normal|loading|error|denied`, and `?chrome=0` (hides the prototype toolbar for screenshots).

## 4. Fits with

- **Issues [`#183`](https://github.com/Town-of-Provincetown/pierkeeper/issues/183), [`#202`](https://github.com/Town-of-Provincetown/pierkeeper/issues/202), and [`#221`](https://github.com/Town-of-Provincetown/pierkeeper/issues/221):** Defines the Tideline page design for the Place Details adapter. Follows paged directory reads (`#183`) and the `AdminInventoryRecords` `IndexPage` update (`#202`).
- **Design brief ([`docs/design-system/brief.md`](../../design-system/brief.md)):** Uses Tideline colors, `Geist` and `Geist Mono` typography, tabular numerals, and `StateGlyph` badges. Chart magenta (`#C8197C`) marks only primary actions (`Issue a permit` and `Send`).
- **Sibling Details pages ([`docs/designs/permit-details/`](../permit-details/README.md), [`docs/designs/details-pages/`](../details-pages/README.md)):** Matches `DetailsLayout` and `DetailsCard` (`web/src/tideline/DetailsLayout.tsx`). Note that live `DetailsCard` renders 16 px sentence-case headings in `#0D1B1E`. The static mockup uses compact uppercase headings like `permit-details/mockup.html`.

## 5. Not designed yet

- **`ListInventoryNodes` `Capacity != 1` gap:** On `origin/staging`, [`ListInventoryNodes`](../../../backend/queries/inventory.sql) joins at most one active permit. [`loadNodes`](../../../backend/internal/inventory/tree.go) omits `Holder` whenever `Capacity != 1`, and `InventoryHolder` lacks `holderUserId`. No endpoint lists historical permits or pending applications for a unit yet. `#183` or `#221` must add a unit query for multi-holder links and history.
- **Unit setup editing in Details:** Structural tree edits, capacity changes, code renames, map shapes, and retirement stay on `/console/inventory/:slug?node=<unitId>`.
- **Dedicated `place` subject pill icon:** [`SubjectPills`](../../../web/src/activity/SubjectPills.tsx) supports `person`, `vessel`, `mooring`, `permit`, `application`, and `invoice`. Adding a `place` glyph waits for `#221` implementation.
- **Public spot detail page:** Public `/available` and `/inventory/:slug` views keep their existing `InventoryBrowser` flow without holder data.

## 6. Data in the mockups

All records in `mockup.html` and `screens/` are synthetic sample data:

- **Authority & staff:** Provincetown Harbor, Dana Reyes.
- **People:** Maria Costa (`maria.costa@example.com`, `(508) 555-0142`), Robert Silva (`robert.silva@example.com`, `(508) 555-0188`), and Ana Souza (`ana.souza@example.com`, `(508) 555-0164`).
- **Vessels:** *Sea Wren* (14 ft Kayak) and *Piping Plover* (12 ft Dinghy).
- **Locations & permits:** `Kayak racks › Ryder St. › 097`, `Kayak racks › Ryder St. › 098`, `Town Beach › West Beach › Dinghy area B`, permits `#KR-097`, `#KR-2025-041`, `#DB-204`, `#DB-209`, and synthetic coordinates near `42.0506, -70.1831`.

## 7. Changes

- Dec 15, 2026: created Tideline Place Details design handoff (`README.md`, `mockup.html`, and 6 PNGs in `screens/`) for `#221` (`GH151-N03`).
