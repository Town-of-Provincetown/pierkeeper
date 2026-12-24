# Inventory

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Inventory (built; migration 0079, `internal/inventory`, `web/src/inventory/`)

**Manifest record indexes ([issue #133](https://github.com/Town-of-Provincetown/pierkeeper/issues/133), [issue #183](https://github.com/Town-of-Provincetown/pierkeeper/issues/183), [issue #202](https://github.com/Town-of-Provincetown/pierkeeper/issues/202)).**
`/console/inventory-records/:rootId` renders [`AdminInventoryRecords.tsx`](../../web/src/pages/AdminInventoryRecords.tsx) on [`IndexPage`](../../web/src/ui/IndexPage.tsx) with dynamic root tabs and URL state.
It calls [`GET /api/v1/admin/inventory/{rootId}/records`](../../openapi/openapi.yaml) inside `WithTenantTx` with forced RLS and saves column and density preferences under the `"places"` list key.
The server computes views (`all`, `open`, `shared`, `retired`), ancestor retirement, `shares_location` coordinate inheritance, active holder summaries, capacity-1 vessel links, and configured traits (`level`, `width`, `power`).
Management links open the existing tree editor at `/console/inventory/:slug` with `?node=` links, and `GET /api/v1/admin/inventory/{rootId}`, `/inventory/available`, and `/inventory/by-slug/{slug}` remain unchanged.

The places a permit can sell: a kayak-rack slot, a dock space, a parking spot. Spec:
`docs/superpowers/specs/2026-10-01-inventory-design.md` (slice 1 shipped; slices 2–4 remain open).
Active decisions for slices 2–4: applications store ordered ranked choices (exact unit or node plus trait filters), review types hold the best free choice at submit, waitlist offers match first-come-first-served (with upgrade requests for lower choices), instant purchase ("Sell instantly", 30-minute hold, no cart) falls back to review when online payment is off, and moorings keep their own model while accepting ranked choices.
Moorings are NOT inventory; they keep their own model (see "Geospatial / maps").

- **The quantity of a place (issue #276; migration 0115).** `inventory_nodes.capacity integer
  DEFAULT 1` says how many ACTIVE permits a unit holds: 1 (a kayak rack slot), a number (a
  dinghy dock for 12 boats), or **NULL = no limit** (a beach where the town sells any number of
  storage permits for one spot). `CHECK (capacity IS NULL OR capacity >= 1)`. A group does not
  use it. **The quantity of a permit lives here and nowhere else:** a permit type that sells
  places always has `capacity_mode='inventory'` and reads `InventoryCapacityForType` (total =
  the sum of the limited capacities, `unlimited` = some place has no limit, held, open). A type
  with a no-limit place is never full and has `capacityTotal` null.
  - **The guard is a trigger, not a unique index.** 0115 drops `permits_active_unit_key` and adds
    `permits_unit_capacity` (BEFORE INSERT OR UPDATE OF status, inventory_unit_id ON permits →
    `permits_unit_capacity_check()`). It locks the unit row (`FOR UPDATE`), so two grants for one
    place run one after the other, counts the active permits, and refuses a permit over the
    limit with SQLSTATE 23505 and **constraint name `permits_active_unit_key`**. So every
    grant path keeps its mapping to "That spot was just taken." (`mapCreatePermitErr`, the
    renewal mapping). The in-transaction check is `UnitIsFull`; `NextAvailableUnit` takes the
    first unit with room. **Down** refuses while a place holds two active permits.
  - **API.** `InventoryNode` carries `capacity` (0 on a group and on a no-limit unit),
    `unlimited` (a no-limit unit, or a group with an active one under it) and `heldCount` (active
    permits; a group sums its active units). `status: taken` = no room left. `openCount` and
    `totalCount` now count PERMITS over the units that have a limit (a unit of 1 still counts 1).
    `InventoryRoot` carries `unlimited` and `heldCount`. `holder` is sent only for a unit that
    holds one permit; a shared place has many holders, and the permits list names them. Create,
    each bulk row and PATCH take `capacity` (≥ 1, at most 100000) and `unlimited` (true replaces
    capacity); neither = 1. On a group → 400 `field: capacity`. A PATCH below the permits the
    place holds now → **409** `field: capacity` ("This place holds 7 active permits now. …").
    Duplicate copies the quantity; the spreadsheet import makes places of 1. Audit rows carry
    `capacity` and `unlimited`.
  - **A full type names the place.** When a type is full and the request chose a place that has
    no room, apply and issue answer 409 `field: inventoryUnitId`, not "This permit type is full".
  - **Web.** `CapacityField` (`inventory/CapacityField.tsx`: "1 permit" / "A number" / "No
    limit") with `capacityOf`/`capacityBody`/`sameCapacity` in `inventory/admin.ts`. **"+ Add
    location"** on the root asks "What is it?": *It has numbered places* (a group, as before) or
    *It is one shared place* (a unit straight under the root with its quantity, "No limit" first;
    it is open for permits at once). **Add places** has "Each place holds" for all its rows (it
    sends a quantity only when it is not 1). The place panel has "Permits this place holds",
    saved with the same autosave form (`SaveStatus`); its chip says Place, Shared place or Group. `roomText`
    (`inventory/tree.ts`) is the one wording of what a node still sells: "Open"/"Taken", "6 of
    10 open", "No limit · 7 permits", "1 of 2 open, and a place with no limit". The map marker
    of a group with a no-limit place reads "West beach · open" and stays green. The permit-type
    builder shows no Capacity choice for a type that sells places: "The places set the
    quantity."
  Tests: `db/migrate_inventory_place_capacity_test.go`, `api/inventory_capacity_e2e_test.go`,
  `inventory/tree_test.go` (`TestRollUpSharedPlaces`), `pages/AdminInventory.test.tsx` ("the
  quantity of a place"), `inventory/tree.test.ts`, `inventory/admin.test.ts`,
  `inventory/mapLayer.test.ts`.
- **One concept for the admin: permits, locations and spots (issues #276 and #279, decided
  November 10, 2026).** The code, the API and the URLs keep `inventory`, `node`, `group`, `unit`
  and `/admin/inventory`. **The admin screens and the server messages say "location"** (a group
  at any depth, and a shared unit: a rack, a dock, a beach area), **"spot"** (a unit that holds
  one permit) and **"map point"** (the GPS position). They do not say inventory, place or unit.
  The public pages still say "places"; that wording is not changed yet.
  - **Menu.** One entry, **Permits** (`/admin/permit-types`, `activeFor: ["/admin/inventory"]`).
    "Manage Inventory" is gone. `isActive` matches an `activeFor` entry with no trailing "/" by
    whole segments, so the entry is not current on `/admin/inventory-records/…`. A saved
    personal menu that names `/admin/inventory` drops that entry.
  - **Two list tabs** (`inventory/PermitsTabs.tsx`): Permits (`/admin/permit-types`) and
    Locations (`/admin/inventory`). The tabs navigate; each page shows its own tab as selected.
  - **A saved permit has two tabs** (`?tab=locations`): **Settings** (the form) and
    **Locations** (`inventory/PermitLocations.tsx`). The Locations tab shows each top-level
    location the permit sells with the FULL editor, `InventoryTreeEditor`
    (`inventory/InventoryTreeEditor.tsx`: the tree list and the node panel, also used by
    `/admin/inventory/:slug`), so the admin sets up a permit and what it sells on one page.
    With no location it says that a permit for an action (driving on the beach) needs none.
    **"Add locations"** makes a top-level location named after the permit (`POST
    /admin/inventory`) and links it; **"Use locations that exist"** links one that another
    permit may sell too. **"Stop selling X"** asks once more, then removes the links with
    `DELETE /admin/inventory/nodes/{id}/permit-types/{permitTypeId}` (`Service.UnlinkPermitType`,
    audit and feed `inventory.node.unlink`; the permits sold there stand; when the last link
    goes the type becomes `spatial_mode='none'`, `capacity_mode='unlimited'`; a link that is not
    there → 404). A mooring permit and a permit with a drawn area add no location. After a
    change the page reads the permit again and takes only `spatialMode`, `capacityMode`,
    `capacity` and the node ids, so unsaved edits in Settings stay. A new permit has no tabs:
    "Save the permit first."
  - **A location inside a location** has the same "What is it?" choice as one under the top
    level (numbered spots, or one shared location). "Add group" is now "Add location".
  Tests: `pages/AdminInventory.test.tsx` ("PermitLocations", "a location inside a location"),
  `pages/AdminPermitTypes.test.tsx` (the tabs), `nav/AppLayout.test.tsx` (`isActive`),
  `api/inventory_link_e2e_test.go` (unlink).
- **Sold by: link or create a permit in the place panel (issue #275).** `InventorySoldBy`
  (`inventory/InventorySoldBy.tsx`, in `InventoryNodePanel`) lists the permits that sell the
  node (its own links and the links of the groups above it) and has two actions, so the admin
  does not go to the permit builder. **Link a permit** → `POST
  /admin/inventory/nodes/{id}/permit-types {permitTypeId}` → `InventoryTree`
  (`Service.LinkPermitType`): a type with `spatial_mode='none'` starts to sell places
  (`SetPermitTypeSellsPlaces`: `inventory`/`inventory`/0, so its own quantity goes); an
  inventory type gets one more link; a type with a mapped area, the mooring type and an
  unknown type → 400 `field: permitTypeId` with the reason; a link that exists is not an error.
  Audit and feed: `inventory.node.link` ("… started to sell West beach with the permit Beach
  storage"). The select leaves out the mooring permit and the permits that sell the node
  already. **Create a permit** → the existing `POST /admin/permit-types` with the name (it
  starts as the name of the place), the price for one year, the GL code (`GLCodeSelect`),
  `active: true`, `billingPeriod: "annual"`, `spatialMode: "inventory"` and
  `inventoryNodeIds: [node]`. It asks for no quantity. The section is not a `<form>`
  (convention #19). Tests: `api/inventory_link_e2e_test.go`, `pages/AdminInventory.test.tsx`
  ("Sold by").
- **A tree of any depth** (Town Beach → Rack 3 → Bottom row → Slot 7). A node is a **group**
  or a **unit**; only a unit holds a permit, a unit has no children, a root is always a group.
  A permit type links to nodes (`permit_type_inventory`) and **sells every active unit under
  them**. Two types may share units (resident and non-resident parking). **A unit holds at most
  its `capacity` in active permits (1 by default), whichever type sold them** — the trigger
  `permits_unit_capacity` is the backstop (it replaced the unique index in migration 0115).
- **Migration 0079** (tenant-scoped, RLS `ENABLE`+`FORCE`, `tenant_isolation` on all three):
  `inventory_nodes` (`parent_id` RESTRICT FK, `root_id`, **`path uuid[]`** = ancestors from the
  root then itself, GIN index; `kind`, `name`, `position`, `active`, `geom geometry(Geometry,4326)`
  GiST, `traits jsonb`), `inventory_trait_defs` (`root_id`, `key`, `label`,
  `field_type text|number|select|boolean`, `options`, `position`, `UNIQUE(root_id,key)`), and
  `permit_type_inventory` (PK `(permit_type_id, node_id)`, node RESTRICT). It renames
  `permits`/`permit_applications.permit_spot_id` → **`inventory_unit_id`** (FK →
  `inventory_nodes ON DELETE SET NULL`), replaces `spatial_mode='spots'` with **`'inventory'`**
  (`capacity_mode='inventory'` = one per active unit under the linked nodes), and **moves every
  `permit_spots` row into a tree with the same id** (one root per spots type, named after it;
  blank label → "Spot N"), so each existing permit keeps its spot; then drops `permit_spots`. It
  refuses to run when two active permits share a spot. **Down** rebuilds `permit_spots` from the
  linked trees (refuses when a unit sits under two linked types), and nulls — with a warning —
  any `inventory_unit_id` whose unit is not under a linked tree. Known limit: it cannot restore
  the spots of an unlinked (orphan) root. `PermitLocation.kind` keeps `spot` (its `point` comes
  from the unit's shape, else the nearest group's — `unit_point_json` in the three
  `GetPermitViewBy*` queries); `spotLabel` keeps its name but reads the unit's path ("Town
  Beach › Rack 3 › Slot 7").
- **Server.** `tree.go` is pure (`RollUp` open/total counts, `Prune`; unit-tested). `service.go` reads (`ListRoots`, `Tree(forAdmin)`,
  `Available`); **`LoadSnapshot` reads the inventory ONCE per request** and `Snapshot.ForType`
  serves the permits apply read from it. `mutate.go`: `CreateRoot`,
  `CreateNode`, `BulkCreateUnits` (prefix + start + count, **≤ 500**), `Duplicate` (copies the
  subtree with new ids, no permits), `UpdateNode` (name, position, geom, traits, active, move),
  `DeleteNode`, `SaveTraitDefs`. Rules:
  - **Locks.** Every structural mutation takes a per-root `FOR UPDATE` lock
    (`LockInventoryRoot`); root-level ordering takes a tenant advisory lock
    (`LockInventoryRootOrder`). **Delete locks the subtree rows** (`LockInventorySubtree`) before
    its in-use check, because the SET NULL FK would otherwise drop the unit of a racing grant.
  - **Retire vs delete.** Retire (`active=false`) flips ONLY that node; every sell query checks
    **all ancestors** with an inline `NOT EXISTS` over `path`, and the roll-up does the same in Go,
    so retiring a group retires its subtree. (`InventoryHasRetiredAncestor` is only the restore
    check.) Retire is allowed with an active permit — the permit stays valid. Restore under a
    retired parent → 400 "Restore its parent first." **Delete** only when no unit in the subtree
    is on any permit or application (any status) and no type links into it; else **409** "…
    Retire it instead."
  - **Move** (`parentId`): the new parent must be a group, not the node or a descendant; a root
    cannot move. `path`/`root_id` are rewritten in one statement (`MoveInventorySubtree`). A move
    to another root re-validates the traits against that root's schema (400 on failure).
  - **Traits** are validated with `internal/fields` (no trait is required; unknown key → 400).
    Removing a trait key that a unit still uses → **409** naming the trait (`ErrTraitInUse`).
  - **Geometry is checked in the DB** inside a savepoint (`CheckGeoJSON`): valid, non-empty,
    Point/Polygon/MultiPolygon, inside lng/lat bounds; other SRIDs are reprojected, an unknown
    `crs` is refused, CRS84 is accepted. **Length limits:** name 200, prefix 100, text trait 200.
  - **Unlink** (a permit-type save drops a node) is allowed with permits under it: they stand and
    stop counting toward that type's capacity.
  - Admin mutations write `admin_audit_log` (`inventory.root.create`, `inventory.node.create|
    bulk|duplicate|update|delete`, `inventory.traits.save`). Refusals are `ErrorResponse` with
    `field` (`inventory.FieldError`).
- **Selling** (see "Applications / lifecycle"): `UnitSoldByType` (active, no retired ancestor,
  under a linked node; else `ErrUnitNotSold` 400 `field: inventoryUnitId`) and
  `UnitHasActivePermit` run at submit AND grant; a taken unit → **409 "That spot was just
  taken. Choose another."** `field: inventoryUnitId` on apply, grant, issue, accept-offer and
  accept-proposal (the unique-index violation maps through `mapCreatePermitErr`). A waitlisted
  application gets a unit at grant (`NextAvailableUnit`). Capacity counts with
  `CountUnitsForType`/`CountTakenUnitsForType`.
- **API.** Admin (`RequireAdmin`; apex → 404 on every route): `GET/POST /admin/inventory`
  (`InventoryRoot`: id, name, slug, openCount, totalCount), `GET /admin/inventory/{rootId}`
  (`InventoryTree`: root, traitDefs, flat `nodes[]` with `parentId`, counts, unit `status`, the
  admin-only `holder`, `linkedTypes`), `PUT /admin/inventory/{rootId}/traits`,
  `POST /admin/inventory/nodes`, `POST …/nodes/bulk`, `POST …/nodes/{id}/duplicate`,
  `PATCH …/nodes/{id}` (`clearGeom: true` clears the shape, since the generator cannot tell an
  explicit null from a missing field), `DELETE …/nodes/{id}`. Public (`RequireTenant`, auth
  optional): **`GET /inventory/available?permitTypeId=`** → `[AvailableInventory]` per active
  inventory type (traitDefs per root, active nodes with counts, unit `status open|taken`,
  traits, geom, `markerPoint` = where a map draws the node). **The public read never carries a
  holder.** Also `ApplyPermitType.inventory`, `PermitType.inventoryNodeIds`,
  `ApplyRequest`/`IssueRequest.inventoryUnitId`.
- **Unit codes (migration 0080, `inventory/codes.go`).** `inventory_nodes.code text NOT NULL
  DEFAULT ''` is the town's own identity for a unit (the sticker number, "097"). The partial
  unique index **`inventory_nodes_tenant_code_key ON (tenant_id, code) WHERE code <> ''`** keeps a
  non-empty code unique in a municipality; empty codes repeat. A code is trimmed, at most 50
  characters, and on units only (a group code → 400 `field: code`). Create, bulk and PATCH accept
  `code` (PATCH `""` removes it); `InventoryNode.code` is always sent and REQUIRED in the contract (admin and public reads). A
  used code → **409** `field: code` "Code 097 is already used by Ryder St. › 097." (a pre-check
  `FirstInventoryCodeTaken` names the holder through `InventoryNodeLabels`; a race maps the
  unique violation by the index name). Duplicate gives the copies EMPTY codes. **The permit
  `spotLabel` uses a unit's code for the unit segment** ("Town Beach › Rack 2 › 097") in every
  `granted_permits.sql` label; `name` is unchanged. **The label is live, not a snapshot:** it is
  read from the unit at each request, so changing a unit's code (PATCH) renames it on existing
  permits too. The change is audited (`inventory.node.update` carries `code`). The self check
  in `FirstInventoryCodeTaken` excludes the node itself in SQL (`id <> self`).
- **Multi-row bulk.** `POST …/nodes/bulk` takes `rows: [{prefix, start, count, codeStart?,
  traits?}]` (the old single-row body, plus an optional `codeStart`, still works). All rows run in
  one tx, **≤ 500 units in total**, positions continue across rows. `codeStart` is digits only
  (else 400 `field: codeStart`) and keeps its width: "0097" → "0098", "240" → "241", "99" →
  "100" (`codeSequence`, pure, `math/big`). A code given twice in the request, or already used,
  → 409 `field: code`; nothing is written. With several rows a 400 message starts "Row N: ".
  `rows` present but empty → 400 `field: rows` "Add at least one row.".
  **A row may omit `prefix` (and `start`) when it has a `codeStart`: each unit's name is then its
  code.** A row with neither → 400 `field: prefix` "Give a code start or a name." (in a
  `rows` row only `count` is required in the contract).
  **Web (the builder says "places", never "units"; code and API keep `unit`).** A group row in
  `InventoryTreeList` has a visible **"+ Add places"** button (the root row: **"+ Add
  location"**, which adds a group); an empty group shows "No places yet · + Add places". The
  outlined **"⋯"** ("More actions for X") keeps the rarer actions: Add group (Add places on the
  root), Duplicate, Move to…, Retire/Restore, Delete. `InventoryNodeActions` takes
  `initialStep` so a row button opens its form at once. The **Add places** form is ONE grid with
  a label row (labels never wrap): How many · Codes from · [Name prefix · Start] · each select
  trait ("(optional)") · a preview ("→ 241 · 242 · 243", or "241 … 250" over 4,
  `codePreview`) · ✕. Nothing is cut: the preview sits in the row only with names closed and
  at most one select trait; otherwise it is a line under the row ("Makes 241 · 242 · 243 —
  named Slot 1 to Slot 3"). With names open and two or more select traits, the selects also
  go on a line under the fields ("Level (optional)"). "Codes from" starts at the next free code (`nextCode`); a row the admin
  did not type continues from the row above (`chainCodes`, pure, tested), also after a count
  change or a removed row. **"Give them names too (optional)"** is folded when the tree has a
  numeric code: then no prefix is sent and each place is named by its code. The button says
  "Add N places". The tree and detail panels are half and half (`md:grid-cols` 1fr/1fr) so
  the form fits on one line.
- **Tree slugs (migration 0081, `inventory/slugs.go`).** Every tree (a root) has a URL slug,
  like a permit type: "Kayak racks" → `kayak-racks`. `inventory_nodes.slug text NOT NULL
  DEFAULT ''`; roots only (a group or a unit keeps ''). The partial unique index
  **`inventory_nodes_tenant_slug_key ON (tenant_id, slug) WHERE slug <> ''`** is the backstop.
  0081 backfills every root from its name with 0031's dedupe loop (`-2`, `-3`, …; a name with
  no letter or digit gives `inventory`). Format: the shared `internal/slug.Valid`, at most 80
  characters. **Create** (`POST /admin/inventory {name, slug?}`), **Duplicate of a root**
  (`{name, slug?}`) and the **import's new root** (`rootSlug`, with `rootName` only) derive an
  omitted slug from the name (`slug.Slugify`, then `-2`, `-3`, … under the root-order lock,
  cut to 80 characters with the suffix). A supplied slug is trimmed and lowercased; malformed
  → 400 `field: slug` (`rootSlug` on the import); taken → **409** "kayak-racks is already used
  by Kayak racks." (a pre-check `InventorySlugTaken` names the holder; a race maps the unique
  violation by the index name, `mapSlugViolation`). `PATCH …/nodes/{id} {slug}` changes a
  root's slug (a non-root → 400; `""` → 400). **Renaming a root never changes its slug.** A
  copy of a group gets no slug. Audit: the slug rides on `inventory.root.create`,
  `inventory.node.duplicate`, `inventory.node.update` and `inventory.import` (`rootSlug`).
  `InventoryRoot.slug` and `InventoryNode.slug` are REQUIRED in the contract ('' on
  non-roots). Reads: admin **`GET /admin/inventory/by-slug/{slug}`** → `InventoryTree` (404
  unknown; a retired root still reads); public **`GET /inventory/by-slug/{slug}`** (tenant
  required, auth optional, apex 404) → **`PublicInventory {root: {id, name, slug}, traitDefs,
  nodes, permitTypes: [{id, name, slug, nodeIds}]}`** (`Service.PublicBySlug` →
  `Snapshot.forRoot`): the union of the active types' links into the tree, active nodes only,
  counts over those units, never a holder; each type lists its linked node ids in the tree (only
  active ones), so the web knows which types sell a unit. Unknown slug, a retired root, or no
  active type selling an active node of the tree → 404. Tests:
  `db/migrate_inventory_slugs_test.go`, `inventory/slugs_test.go`,
  `api/inventory_slugs_e2e_test.go`. A taken-slug message drops one trailing "." from the
  holder's name, so "Ryder St." does not end in "..".
  **Web.** The builder is at **`/admin/inventory/:slug`**: `AdminInventoryTree` reads by slug;
  a UUID in the path (old links) reads by id and `navigate(replace)`s to the slug URL (query
  kept). A reload of the same tree reads by id, so a slug change keeps working and moves the
  page to the new URL. Every in-app link to a tree uses the slug (list rows, New inventory, the
  import result, which reads the list back because the server may add `-2`). The root's panel
  (`InventoryNodePanel`) has a **Link** field that autosaves in place (`SaveStatus`; 400/409
  inline) and "Public page: /inventory/{slug}" with a **Copy** button. New inventory and the
  import wizard's new root fill the slug from the name (`lib/slugify`) until the admin edits
  it (`slug` / `rootSlug`). The public page **`/inventory/:slug`** (`pages/InventoryPage.tsx`,
  title = the root name, "Places" while loading and in the webui `routeTable`) shows the
  `InventoryBrowser` (public mode, harbor map) and, on an open unit, one link per permit type
  that sells it (`typesForUnit` in `inventory/tree.ts`: the type links the unit or a group
  above it): "Apply for this" for one type, "Apply · {type}" for several → `/apply/{typeSlug}?unit={id}`.
  404 → "We could not find these places" with a link to `/available`. `/available` links each
  tree of the chosen type to its page ("Each place has its own page"). Tests:
  `pages/AdminInventory.test.tsx` (slug + UUID redirect, link save + 409, New inventory slug),
  `pages/InventoryPage.test.tsx`, `pages/Available.test.tsx`, `pages/AdminInventoryImport.test.tsx`,
  `internal/webui/embed_test.go`.
- **Spreadsheet import (`inventory/import.go`).** **`POST /admin/inventory/import`** (admin)
  takes `InventoryImportRequest {rootId | rootName (exactly one), traitDefs, units: [{code,
  group?, traits?, point?: [lng, lat]}]}` (≤ **5000** units; the web parses the CSV and sends
  only these place columns). ONE `WithTenantTx`: a new root under `LockInventoryRootOrder`, an
  existing one under its root lock. Trait defs MERGE into the root's schema (`mergeTraitDefs`: a
  new key is added, an existing key keeps its label and type — a different type → 400 `field:
  traitDefs` — and new select choices are appended; choices are trimmed, empty and repeated
  ones dropped, and a NEW select key with no choice left is refused). Each group is found by its trimmed name
  among the root's direct child groups (an active one first), else created last. **A retired
  group takes no new unit and no moved unit** → row error `field: group` "Ryder St. is
  retired. Restore it or use another group name." (its own units still update). Each unit is found by `code` in the
  municipality (`ListInventoryNodesByCodes`): new → created last in its group (or straight under
  the root when no group), `name = code`; under THIS root → traits merged (the file's non-empty
  values win), point set when given, moved when a different group is named (no group named = it
  stays); under ANOTHER root → a row error. Rows are written in two set statements
  (`InsertInventoryUnits` / `UpdateInventoryUnits`, parallel arrays over `generate_series` —
  sqlc does not take a multi-argument `unnest`); 2000 units take well under a second. A point is
  checked in Go (`pointGeoJSON`: finite, inside lng ±180 / lat ±90), which is the same check
  `CheckGeoJSON` makes for a Point, without a round trip per unit. **All or nothing:** any row
  problem (no code, a code twice in the request, a code of another inventory, a bad group name,
  a bad point, a trait value that does not fit the merged schema) → **400 `InventoryImportError`
  = `{message, field?, rowErrors: [{index, code, field, message}]}`** (at most 100 rows listed,
  the message counts them all), nothing written. The cheap row problems (code, duplicate,
  group name, point) are returned BEFORE the transaction: no lock, no root, no trait defs. Request-level refusals (`rootId`/`rootName`,
  `units`, `traitDefs`) use the same body with `field`. Success → `{rootId, created, updated,
  groupsCreated}` and one `admin_audit_log` row `inventory.import` with the counts, the root's real name and
  `newRoot`.
  `cleanTraitDefs`/`writeTraitDefs` (in `mutate.go`) are shared with `SaveTraitDefs`.
- **Import wizard (web, `/admin/inventory/import`, "Import places",
  `pages/AdminInventoryImport.tsx`; an "Import places" link on `/admin/inventory`).** One page,
  four numbered sections that appear once a file is loaded: **Upload** (CSV) → **Rows** (header
  row, auto-found under title rows; an optional "column = value" filter with the distinct values)
  → **Columns** (an existing inventory or a new name, the code column + "take the code before
  ' - '", the group: none / a column / the code without its number, the GPS column, and trait
  rows: name, type, and "the whole cell" or "find one of these choices" — the admin types the
  choices, nothing is preset) → **Preview** (unit and group counts, the first units, and the
  problems: duplicate codes and two traits with the same key BLOCK the Import button; "Check the
  group name: X (N places)" for a small group (`smallGroups`: under half the median group size,
  or 1), rows left out, no trait found, GPS not read — each list capped at 50 lines + "and N
  more"; with an existing inventory, how many codes it will update). A mapped column whose header
  looks like a person field (`looksPersonal`: owner, name, email, phone, address, balance,
  occupant) gets a warning, not a block. **Lines are the SPREADSHEET's line numbers:** `parseCsv`
  keeps blank rows (`skipEmptyLines: false`; only trailing blank rows go), and only
  `detectHeaderRow`/`buildImport` skip them. A 400 with `rowErrors` lists each with its line
  (`ImportPreview.unitRows` maps a unit index back to its data row); any change to the request
  clears old row errors; success shows the counts and a link to the tree. The first guesses come
  from `guessMapping` (columns named Type, Location and GPS) and `guessCode` (the first column
  whose cells mostly look like "001 - …"); **`guessCode` runs again on the FILTERED rows when the
  filter changes**, because a sheet mixes places with different codes (docks and moorings have no
  " - "). Choice regexes are built once per mapping (`choiceMatcher`). `buildImport` drops a trait
  that has no value in any row (the server refuses a select trait with no choices). The preview
  shows each trait's values with counts (`traitValueCounts`). "Find one of these choices" is
  offered only for a Choice or Text trait. The request
  type is the generated `InventoryImportRequest` (the 400 body is `InventoryImportError`). No `<form>` on the page.
- **Add units (web) is rows.** `InventoryNodeActions` → "Add units" shows one fieldset per row
  (Name prefix · First number · How many · First code · one select per SELECT trait of the
  tree) and "+ Add another row"; it always sends `rows`. The first code is pre-filled with the
  code after the highest digits-only code in the tree (`nextCode` in `inventory/admin.ts`, width
  kept); a new row starts after the last row's codes (`codeAfter`). Rows whose code ranges
  overlap are refused before sending (`overlappingRows`). A server message "Row N: …" shows under
  that row's field (`code` → the First code field); a code clash with no row number goes to the
  row whose range holds the named code (`rowForCode`). **Codes in the builder:** the tree
  list, `BrowserList` (so `/available` and Apply), the panel heading and breadcrumb, and
  `pathLabel` (so Apply's "Chosen" line) name a unit by `unitTitle` (the code, else the name).
  The node panel has a **Code** input for units, which autosaves in place (`SaveStatus`; `""` removes
  it); a 409 shows under the field.
- **Web.** `inventory/tree.ts` (pure: build tree, counts under a trait filter, path) +
  **`InventoryBrowser`** (`BrowserList` drill-down with breadcrumb + per-level open counts, a
  trait filter row, and a `HarborMap` panel; `mode public|apply|admin`) — the ONE browser, used by
  `/available`, Apply and Issue a permit. **`/available`** (`pages/Available.tsx`, "What's
  available", resident bar) — permit-type chips + the browser; "Apply for this" →
  `/apply/{slug}?unit={id}`. **Apply** (`PermitChoice`) preselects `?unit=` and says so when the
  linked unit is gone; a 409 reloads the types so the taken unit shows as taken. **Harbor map:**
  the inventory layers (`inventory/mapLayer.ts`) are added when
  `/inventory/available` answers (the map does not wait for it). They have one count marker
  ("Washington Ave · 11 open"; green with something open, **red `#dc2626` with nothing open**) per group that has its own place (`groupMarkerAt`): a group with its
  own Point → that point; with its own Polygon/MultiPolygon → its `markerPoint`; with no own geom
  but a DIRECT unit child that has its own point → its `markerPoint`. Any other group, a root with
  no own geom included, has no marker, so each location in a tree shows on its own. (It once made
  one for the whole tree.) **The layer panel has one row per active permit type** (`inventoryTypes` -> `MapData.inventoryTypes` -> `inventoryTypeRows`), added late via `addLayerToggles().refresh`, right after Moorings, even when two permit types share one inventory tree. There is no single "Available" row. Every group and unit feature carries its tree's `rootId`, `treeSlug` (the slug of the tree's root node, `""` when the root is not in the list; the root map uses it to open the tree's page), and `typeIds` (comma-separated selling permit type IDs). `withInventory(data, list)` merges `/inventory/available` into the `/map` data (the harbor page uses it; with no inventory it returns the data unchanged); because all types share the `inventory-*` layers, a row filters the layers by `typeIds` (`inventoryLayerFilters`), combined with `"all"` with the group layers' zoom rule `INVENTORY_GROUP_ZOOM_FILTER`, so hiding one type hides only features sold exclusively by that type. Every permit type is on by default for everyone, admins included; each choice is saved per browser as `permit-type:<id>` in `layerPrefs` (a saved choice wins). `renderHarborLayers` re-applies the filters from the saved choices on every data change (`hiddenInventoryTypeIds`), and the panel re-applies its own on `refresh`. **Picking on the
  map:** units with their own point (`geom` a Point) draw as dots (`inventoryUnitFeatures`; layer
  `inventory-units-pt`, green open / red taken, from zoom 16; the code label from zoom 17;
  `unitTitle` in `tree.ts` = the code, else the name). Units with a polygon or multipolygon shape
  draw as colored slip shapes from zoom 15 (`inventoryUnitAreaFeatures` in `inventory-unit-areas-fill`
  and `inventory-unit-areas-line`, green `#16a34a` when open, blue `#2563eb` when taken) with
  centered code labels from zoom 16 (`inventoryUnitAreaLabelFeatures` in `inventory-unit-areas-label`,
  placed at each polygon's `markerPoint`). In 3D view, spot polygons rise `0.3 m` (`1 ft`) above
  the water (`setHarbor3D`). Clicking a spot polygon starts the same spot selection flow as clicking
  a spot dot. A group whose units ALL have points or polygons hides
  its marker from zoom 16 (`pointed`, from `pointedNodes`: one pass over the units with a parent
  index, linear in the units — the public map must not freeze on a 5000-unit tree; + a zoom filter); any other group keeps it. Each feature
  carries `typeIds` (comma-joined; MapLibre returns arrays as text — `parseTypeIds`). `HarborMap`
  calls `onInventoryGroupClick(nodeId, typeIds)` / `onInventoryUnitClick(unitId, typeIds,
  status)`. `Harbor` opens the side box's form through `usePermitChoice.choose(typeId,
  {levelId|unitId})` (the browser remounts on `focus.seq` and opens at `initialLevelId`); two
  selling types → "Which permit?" chips first; a taken dot flashes "097 · Taken"; an unknown
  type (types not loaded) flashes "Loading permits…". A click with no unit clears the chosen
  unit; `focus.seq` grows only when the type, level or unit changes (a repeat click keeps the
  filter). **While a mooring is being placed, the inventory layers do not answer** (no click,
  no pointer cursor), and `choose` to another type clears the mooring state. Test:
  `pages/Harbor.inventory.test.tsx` (HarborMap stubbed). **Admin:**
  `/admin/inventory` (`AdminInventory.tsx`, page title "Locations", the Locations tab of the Permits page) lists the trees;
  `/admin/inventory/:slug` (`AdminInventoryTree.tsx`, tabs **Places · Traits**, `?node=` opens
  a node) has the tree (`InventoryTreeList`, `InventoryNodeActions`: Add group, Add units,
  Duplicate, Move to…, Retire/Restore, Delete), the detail panel (`InventoryNodePanel`: name,
  traits via `DynamicField`, `InventoryShapeEditor` via `useMapEditor`, `SaveStatus`, a holder
  link for a taken unit; retiring a held unit warns first) and `InventoryTraitsEditor`; API
  helpers in `inventory/admin.ts`. The permit-type builder's **Sells from** tree is
  `InventoryTreePicker` (see "Permit types").
- **Shared GPS + the missing-GPS flag (migration 0089, `shares_location`).** A node's
  **effective GPS** is its own point, else the point of the nearest ancestor group whose
  `inventory_nodes.shares_location` flag is on and that has its own point. The flag is a flag,
  never a copy: the places beneath keep no point of their own, so moving the group's point moves
  them with it, and a place with its own point overrides. A kayak rack (a group) places one
  point and shares it with its spots; a floating dock leaves sharing off and each slip keeps its
  own point. `UpdateInventoryNode` COALESCE-sets `shares_location`; `UpdateNode` allows turning
  it **on** only for a **group that has its own geom** (else 400, field `sharesLocation`); it
  rides the existing `inventory.node.update` audit (no new feed kind). `ListInventoryNodes`
  selects it; the `Node`/`InventoryNode` contract carries `sharesLocation`. **Web:** the pure
  `effectiveGps`/`gpsMissing`/`canShareLocation`/`gpsText` helpers (`inventory/tree.ts`); a small
  amber **"GPS missing"** button on a tree row with no effective GPS (a **unit** nags when it has
  no effective point; a **group** nags only when it has no own point, inherits none, **and** no
  place beneath it is placed — so a dock whose slips are all placed never nags). **A click on
  "GPS missing" selects the node and starts a point at once** (`onPlace` → `placeToken` on
  `InventoryShapeEditor`): the next click on the map saves the point. No other step. The shape
  editor offers two buttons for every location and spot: **"Place a point"** and **"Draw an area"**
  (**"Place a new point"** / **"Draw a new area"** when a shape exists). A
  blue status line says what to click while a drawing is in progress. A drawn shape saves at
  once; only a dragged shape needs "Save shape". Also: the kebab
  **"Spots inherit this location's GPS"** / **"Stop sharing GPS"** on a group that has its own
  point (`InventoryNodeActions`); and the effective coordinates near the map in the detail pane
  (`InventoryNodePanel` → `GpsLine`, e.g. `42.0506, -70.1831 (inherited from Washington Ave)`).
  Tests:
  `db/migrate_inventory_shares_location_test.go`, the share rule in `inventory/*_test.go`, web
  `inventory/tree.test.ts` + the badge/toggle cases in `pages/AdminInventory.test.tsx`.
- **Known limits:** the builder's Move is same-tree only (the API allows a move to another
  root); the builder map draws only the shape being edited, not the other nodes' shapes; the web
  suite under heavy parallel load runs 10–25× slower than alone (convention #17's wait budget
  covers it).
- **Tests:** `db/migrate_inventory_test.go` (up/down, spot ids and permit links survive, RLS, the
  pre-check, the down warning), `db/migrate_inventory_codes_test.go` (0080 index, empty codes
  repeat, down), `inventory/{tree,service,service_rules,codes,codes_service}_test.go`,
  `api/inventory_import_e2e_test.go` (import a made-up sheet, re-import updates + moves without
  duplicates, other-root code / duplicate code / bad choice / type clash / > 5000 refusals with
  nothing written, 2000 units, resident 403, audit), `inventory/import_test.go`,
  `api/inventory_e2e_test.go` (build, bulk, duplicate, traits, move, codes + the code in
  `spotLabel`, multi-row bulk with codes, code 409, retire/delete rules, no
  holder on the public read, 403/apex 404) + `inventory_sell_e2e_test.go` (two types on
  overlapping nodes, exact-unit apply + grant, cross-type double sale → 409, the waitlisted auto-assign in tree order), `permit_renewal_e2e_test.go`
  (a revoked permit does not renew: 409, stays revoked), the moved
  capacity/apply/revoke/issue e2e tests, `applications/create_permit_err_test.go`; web
  `inventory/{tree,mapLayer,admin}.test.ts`, `pages/{Available,AdminInventory,AdminInventoryImport,Apply,AdminPermitTypes,Harbor.inventory}.test.tsx`, `inventory/importParse.test.ts`,
  `issue/IssuePermitPage.test.tsx`.
- **Place photos (issue #7, issue #576; migrations `0153`, `0160`, `internal/attachments`).** Staff can attach photos to any
  inventory group or unit without a 10-photo cap. Migration `0153_attachments` creates the
  tenant-scoped `attachments` table with forced RLS, indexed by `(tenant_id, entity_type, entity_id)`.
  Each photo stores a scope (`group`, `unit`, or `both`), a caption, and image dimensions. Migration
  `0160_soft_delete_media` adds `removed_at` to `attachments`. Removing a photo sets
  `removed_at = now()`, keeps stored image files intact, and writes an `admin_audit_log` entry plus a
  `setup.inventory` entry in `activity_feed`. Public routes (`/available`, `/inventory/:slug`, and
  `/inventory/photos/{photoId}/image`) hide removed photos. Staff view archived photos with
  `GET /api/v1/admin/inventory/nodes/{id}/photos?archived=true` and
  `GET /api/v1/admin/inventory/photos/{photoId}/image?archived=true`, and restore them with
  `POST /api/v1/admin/inventory/photos/{photoId}/restore` from the **Archived** tab in
  `InventoryPhotoManager` inside `InventoryNodePanel` without nested forms. Public pages render an
  inline thumbnail strip and an accessible lightbox (`InventoryPhotoStrip`) inside
  `InventoryBrowser` and `BrowserList`.
  Tests: `db/migrate_0153_attachments_test.go`, `db/migrate_0160_test.go`, `api/inventory_photos_e2e_test.go`, and
  `web/src/inventory/InventoryPhotos.test.tsx`.
- **Soft delete and restore (issue #574; migration 0158).** `DeleteNode` sets `removed_at = now()` on
  the node and its non-archived subtree instead of deleting SQL rows. Active trees, pickers, imports,
  and capacity queries filter `removed_at IS NULL`, while historical permits and audit logs keep their
  links and labels. Partial unique indexes on `code` and `slug` filter `removed_at IS NULL`, so staff
  can reuse codes and slugs from removed nodes. `GET /admin/inventory/archived` lists archived nodes
  and `POST /admin/inventory/nodes/{id}/restore` restores a node with its matching descendants,
  refusing archived ancestors (`field: parentId`) or active code/slug conflicts with 400 so
  `AdminInventory` can prompt for a new link or code in `RestoreConflictDialog`. Both `delete` and
  `restore` write `admin_audit_log` and Logbook `setup.inventory` rows.
  Tests: `db/migrate_0158_test.go`, `api/inventory_soft_delete_e2e_test.go`, and `pages/AdminInventory.test.tsx`.
- **Place details (issue #221).** Staff open spots and shared locations at
  `/console/inventory-records/:rootId/:unitId` (`PlacePage.tsx` on `DetailsLayout`, registered in
  `webui/embed.go` `routeTable` and `App.tsx`). `GET /api/v1/admin/inventory/nodes/{id}/detail`
  (`directory_inventory.go`) returns the unit hierarchy, own or inherited map point, traits,
  photos (`attachments.EntityInventoryNode`), active and past permits with holders, pending
  applications, linked vessels, and `activity_feed` entries. The back link keeps directory filters
  via `returnTo`. Staff edit traits inline with `FieldsBox` autosave (`PATCH /admin/inventory/nodes/{id}`)
  while keeping `0` and `false` values, and send messages when one active holder exists. A `403`
  response shows an isolated `Access denied` view linking `/available`. Public routes stay free of
  holder data.
  Tests: `api/directory_inventory_e2e_test.go` (`TestInventoryPlaceDetailPreDBGuards`,
  `TestInventoryPlaceDetailE2E`) and `web/src/inventory/PlacePage.test.tsx`.
- **CSV export for inventory records ([issue #234](https://github.com/Town-of-Provincetown/pierkeeper/issues/234)).**
  `POST /api/v1/admin/inventory/{rootId}/records/export`
  ([`export_inventory.go`](../../backend/internal/api/export_inventory.go), query `ExportInventoryRecords` in
  [`backend/queries/inventory_export.sql`](../../backend/queries/inventory_export.sql)) streams unit records
  through [`internal/csv.Serve`](../../backend/internal/csv/export.go) inside `WithTenantTx`. The handler
  checks administrator permissions and verifies the root in the current municipality before streaming. The
  handler returns `400` with `field: "rootId"` for an invalid `rootId`. The handler returns `404` for a
  foreign or non-root `rootId` and does not expose other records. When `selectedIds` is non-empty, the
  query exports only those units under the root and ignores search, view, and criteria filters. When
  `selectedIds` is empty, the query applies the same filters, views, and sort order as
  `GET /admin/inventory/{rootId}/records` without a row limit. The allowlist covers `place`, `status`,
  `holder`, `term`, `vessel`, `permitTypes`, `level`, `width`, and `power`. The `level`, `width`, and
  `power` columns read only the traits in `inventory_trait_defs` for that root. They keep `0` and `false`
  distinct from blank cells, and ignore unconfigured JSONB keys and private notes. 
  Each export writes one audit row and one Logbook row ([conventions](conventions.md), number 26).
  Tests: [`backend/internal/api/export_inventory_e2e_test.go`](../../backend/internal/api/export_inventory_e2e_test.go).

