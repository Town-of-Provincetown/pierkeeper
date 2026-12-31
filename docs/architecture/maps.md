# Maps

> Moved from `AGENTS.md` on October 26, 2026, without changes. `AGENTS.md` keeps
> the rules for every change and an index of these files. Update this file in the same
> change as the code it describes (convention #12).

## Geospatial / maps (built)

PostGIS spatial domain + interactive maps.

### One harbor map (built)

The resident map uses the dynamic viewport height (`100dvh`) minus the environment banner height. This keeps the bottom controls above the mobile browser toolbar.

**ONE component, `HarborMap` (`web/src/map/HarborMap.tsx`), draws every map in the app**, so the
same harbor looks and behaves the same on every page: the harbor page, Apply, Issue a permit,
What's available, the inventory page, the record's placement map and its locator, the harbor
editor, the inventory shape editor, the area permit editor and the apex `LocationPicker`. A page
turns features on with props and never adds a source, a layer, a marker or a control itself.

- **Props:** `brand`, `size`, `height`, `layers` (`"none"` = no harbor data, with `start`),
  `data` (from `useMapData()`; the map waits for it), `focus`, `openMooring` (open the card of
  this mooring once, after the harbor is drawn), `admin`, `places` / `selectedId` /
  `onSelect` (choose an existing place), `onPick` (place something new; crosshair cursor),
  `pin` / `onPinMove`, `onInventoryGroupClick` / `onInventoryUnitClick`, `towns` /
  `onTownClick` / `oneMap` (the frame's map only: "One map", below), `onViewChange`
  (`{ lng, lat, zoom, bounds }`, where `bounds` is `[west, south, east, north]`), `fit` (a box
  to frame once, below), `onReady`, `editingPolygon` (disables right-click coordinate copy while
  editing a polygon), `observedPosition` (separate observed-point marker, link line, and optional
  accuracy ring via `setObservedPositionLayer` in `harborLayers.ts` without modifying `moorings`),
  `children` (overlays), `label`.
- **`fit`:** the map frames the box once, when it first arrives, with `FIT_PADDING` (48 px on
  each side) and `FIT_MAX_ZOOM` (12), and no animation. It never frames again, and it does not
  frame when the person already moved the map (a `dragstart`, or a `movestart` with an
  `originalEvent`: a wheel, a pinch, the zoom buttons). A move by code does not count.
- **Sizes:** `full` fills its positioned parent and the layer panel starts open (folded on a
  phone); `panel` is an embedded rounded box (320 px; `height` changes it) and the panel starts
  folded; `thumb` (240 px) cannot be moved or clicked and has no navigation control.
- **The raster rule:** a map that draws the depth or sonar raster also draws its switch (the layer
  panel), the depth legend and the depth readout. `thumb` has no panel, so it draws the vector
  layers only (`renderHarborLayers(…, {rasters: false})`).
- **One click order** (`clickTarget.ts`, pure, tested): an inventory unit dot, then a group marker
  (not while placing), then a place's area, then placing (`onPick`: a mooring, else the point; a
  survey block only shows its card), then the pop-up (a mooring, then a 3D structure, then a
  block; none on a drawing page), then another linked town (the gentle click: `whichTown` in
  `map/regionClick.ts`), then a town of the region that does not use PierKeeper (its card), then
  the depth at that point (the touch way to read depth). A place's dot is a button.
- **Every map shows the attribution** (compact on `panel` and `thumb`); the OpenStreetMap license
  requires it.
- **The pieces** (each reads its callbacks through refs, so the map is never rebuilt):
  **`useBaseMap`** — the ONLY `new maplibregl.Map`; it creates the map once (the first time its
  start view is known) in flat 2D (`pitch: 0`, `bearing: 0`, `maxPitch: 60`, `dragRotate: false`,
  `touchPitch: false`). On interactive maps, it adds `NavigationControl({ visualizePitch: true })`
  and the 3D view toggle (`view3d.ts`) in `controlsPosition` (`"top-right"` by default, or
  `"bottom-right"` on `MapFrame`), and returns `{ mapRef, ready, is3D }`. It adds the base map control
  (`map/basemap.ts`: one icon button that opens a menu of the base maps) in `controlsPosition`
  and the attribution in `"bottom-right"`, and removes the map on unmount; only `HarborMap` uses it.
  **`view3d.ts`** — `addView3DToggle` mounts a **3D** / **2D** button in the given corner (default `"top-right"`) on
  interactive maps (`thumb` maps stay in 2D without this button). Clicking **3D** tilts the map
  to `55°` (`PITCH_3D`) and enables `dragRotate`, `touchPitch`, and touch rotation (`setMapInput(map, on, allow3D)`
  in `map/mapInput.ts`), and raises spot polygons (`0.3 m` via `setHarbor3D`). Clicking **2D** resets the map to `0°` pitch and `0°` bearing and disables
  orbit and pitch rotation, and flattens spot polygons to `0 m`. Switching base maps or toggling layers keeps the active pitch and bearing.
  **`recenter.ts`** — `addRecenterControl` mounts a **Recenter** button (`data-map-recenter="true"`) on interactive maps.
  The button resets 3D tilt (`view3d.reset()`) and eases the camera to the active `startView` (`bearing: 0`, `pitch: 0`).
  It omits the button on `thumb` maps. It uses `0` ms duration when `prefers-reduced-motion` is set.
  `ready` turns
  true on `style.load`, NOT `load`: `load` waits for every first basemap tile, and one stalled
  tile (OpenStreetMap throttling) kept the harbor from ever drawing. It also calls `map.resize()`
  then: MapLibre skips its first resize check, so a container with no size at creation (the
  400×300 fallback) that had its real size by that check never grew (the permit locator drew
  at 400 px in a 672 px box).
  It also calls `setWorkerUrl` once with the worker's built URL
  (`maplibre-gl/dist/maplibre-gl-worker.mjs?url`). MapLibre 6 otherwise loads
  `./maplibre-gl-worker.mjs` next to its own module, which Vite bundles away. The server then
  sent the SPA HTML, and no map drew its layers ("Worker failed to load"). `internal/webui`
  answers a missing `/assets/…` or `/fonts/…` file with 404, never the SPA HTML; the smoke
  test checks that the worker loads as JavaScript.
  **`basemap.ts`** — chart maps offer Nautical chart, Streets (OpenStreetMap), and Satellite
  (Esri). Non-chart maps offer Streets (OpenStreetMap) and Satellite (Esri). The selector saves
  the choice in browser storage for the next map.
  On a phone (under 768 px) the selector folds into an icon button, like the layer panel, and a
  choice folds it again; the control corner sits at z-index 11, over the side box (z-10).
  OSM stays underneath imagery as the fallback outside coverage. Switching bases only changes visibility;
  harbor overlays, drawing state, pins and the view stay in place. Every provider supplies source attribution.
  **`startView(settings, focus?)`** (pure, tested) — the focus point, else the harbor's center,
  else `DEFAULT_CENTER`; zoom = `defaultZoom`, else `DEFAULT_ZOOM` (13), at least `FOCUS_ZOOM`
  (15) with a focus point. **`harborLayers.ts`** — `renderHarborLayers(map, data, brand,
  {rasters, prefix, is3D})`, `removeHarborLayers(map, prefix)`, `setHarbor3D(map, prefix, is3D)` and the pop-up HTML helpers.
  Spots with polygons draw in `inventory-unit-areas-fill` (`fill-extrusion`, `minzoom: 15`, green `#16a34a` open, blue `#2563eb` taken), `inventory-unit-areas-line` (`minzoom: 15`), and `inventory-unit-areas-label` (`minzoom: 16`, centered on `markerPoint`).
  **Layer ids (`layerIds.ts`, also exported from `harborLayers.ts`):** `layerId(prefix, name)`
  builds every harbor source and layer id. The name is typed (`HARBOR_SOURCE_NAMES`,
  `HARBOR_LAYER_NAMES`, and the raster names `depth-tiles`, `sonar-tiles`, `depth-raster`,
  `sonar-raster`), so a misspelled name does not compile. Prefix `""` (`OWN_PREFIX`) is the
  harbor of an editor map, and its ids are the plain names. Prefix `t:<slug>:` is one town on the
  one map. A town that is not the current town has vector layers only (no rasters) and ignores the
  saved layer choices. When a town stops being current, `demoteHarbor` removes its rasters, shows
  every layer that its layer panel hid and clears its inventory filters; `renderHarborLayers(…, { prefix, current: true })` gives the current town
  its rasters and its saved choices. `removeHarborLayers` removes the layers, then the sources, of
  one prefix. `setHarborStrength(map, prefix, s)` sets the opacity of every layer of one harbor
  with `setPaintProperty`: one table (`OPACITY`) holds each layer's opacity at full strength, and
  both the first draw and the later change read it.
  `applyInventoryFilters` and `applyMooringStatusFilter` take the prefix too (default `""`).
  The layer panel works on one prefix: `""` on an editor map, the current town's prefix on the
  one map (`useLayerPanel` `prefix`). The click order asks the click layers of every other
  town on the map (`REGION_CLICK_NAMES` in `map/regionClick.ts`). Towns draw in the order they
  arrive, each above the towns before it; a town's swing circles stay below its moorings. The
  lists in `layerToggles.ts` and `INVENTORY_CLICK_LAYERS` hold names, not ids. A guard test in
  `harborLayers.test.ts` fails when an app file gives a harbor name to MapLibre as a plain
  string. **`useLayerPanel`** — mounts `addLayerToggles` with
  `startOpen` and the `prefix`, refreshes it on new data or a new viewer, reports Depth on/off
  for the legend. It takes the panel off the map when the prefix changes or the data goes away
  (a town switch).
  **`useMapPin`** — the ONE pin (`MapPin {lng, lat, radiusM?, valid?, draggable?}`, source
  `pin-circle`): green / red / brand (`recolorMarker` repaints the marker in place: MapLibre 5
  carries the color on a `<g fill>`, so the old `path[fill]` recolor never changed the pin);
  while dragged the circle redraws every frame and `onPinMove`
  is called throttled (120 ms), then once with the exact position on drop. **`usePlaces`** — the
  place dots, count pills and areas (the `Place` type). **`useDepthProbe`** — reads
  `GET /map/depth-at` itself (throttled, latest wins). **`usePointerCoords`** (`coordsFormat.ts`) —
  tracks the pointer coordinates on interactive town harbor maps. It shows decimal degrees and
  degrees with decimal minutes inside `DepthReadout`. Right-clicking copies both formats to the
  clipboard and shows confirmation unless `editingPolygon` is true. Regional maps and thumbnail
  maps omit pointer coordinates and right-click copy. **`DepthOverlays.tsx`** — `DepthReadout`,
  `DepthLegend`. **`useMapData()`** — the ONE source of map data: callers mounted at the same
  time share one `GET /map`, `refetch()` / `refetchMapData()` updates every caller, and the data
  is dropped when the last caller unmounts (the admin still gets the admin read: the server
  decides by the session).
- **Drawing:** `useMapEditor` is the ONE drawing controller (see "Reusable map editor" below). A
  drawing page renders `<HarborMap onReady={m.onReady} …/>` with `m = useEditorMap()`
  (`map/useEditorMap.ts`) and passes `m.mapRef` / `m.ready` to `useMapEditor`; `onReady` is the
  ONLY way out to MapLibre. `useMapEditor` has `clear()` and a per-feature `keepOnlyLatest` for
  a draft the page saves with its own form (a finished shape stays and removes every earlier
  shape; each drag of the edited shape reports at once through `onUpdate`) — the area permit
  editor uses it and draws the harbor under the area.
- **Tests:** `map/HarborMap.test.tsx` (sizes, the raster rule, the attribution, the fixed pin,
  the click order), `map/clickTarget.test.ts`, `map/startView.test.ts`, `map/useMapData.test.tsx`,
  `map/useMapPin.test.tsx`, `map/useMapEditor.test.tsx` (a fake Terra Draw).
  `test/maplibreMock.ts` is the ONE fake of maplibre-gl
  (`vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule)`);
  it records each map's options, controls, sources, layers and handlers, the markers and the
  pop-ups. **The guard `map/oneMap.test.ts`** reads every source file and fails on
  `new maplibregl.Map` outside `useBaseMap.ts`, `useBaseMap` used outside `HarborMap.tsx`, a
  runtime maplibre-gl import outside `map/` (`import type` is fine), or a terra-draw import
  outside `useMapEditor.ts`. The test server answers `/map` with 404 by default, so a page test
  that does not look at a map never mounts one. The MapLibre rendering itself stays the jsdom
  carve-out (convention #17).

- **Tables** (tenant-scoped, RLS forced, GiST-indexed, SRID 4326): `harbor_settings`
  (per-tenant: default reserved radius, **`mooring_swing_allowance_m`** [swing-circle allowance,
  default 5 — migration 0034], **`depth_safety_margin_m`** [under-keel margin, default 0.5 —
  migration 0035], `ownership_visibility`, map center/zoom, **`description`**, **`season`**, and
  **`vhf_channel`** [public overview fields — migration 0134]), **depth survey** tables (migration 0035,
  `postgis_raster`): `depth_surveys` (one active per tenant: source_srid, vertical_datum,
  `low_water_offset_m`, depth range, extent), `depth_raster_tiles` (`rast raster`, tiled, native CRS,
  GiST on `ST_ConvexHull(rast)`), and `survey_vector_features` (kind-tagged eelgrass/mooring-block
  display layers, `geom geometry(Geometry,4326)` + `properties jsonb`),
  **`harbors`** (many per tenant: `name` + MultiPolygon — e.g. West Neck, Coecles, Deering;
  migration 0020 replaced the old single `harbor_boundary`), `restricted_areas` (Polygon),
  `moorings` (Point + reserved radius + permit tenure `status` + `physical_state` + optional
  `owner_user_id` + nullable `use_class`, `season`, `rated_capacity_ft`, `transient_use` +
  `field_values jsonb`; `status` is `available`/`applied_for`/`assigned`/`inactive` [0014]
  **plus** `expired_reserved`/`expired`/`removed`/`derelict` [migration 0042]; `physical_state` is
  `unknown`/`planned`/`set_in_service`/`out_of_water`/`damaged`/`derelict`/`removed` [migration 0135]),
  `mooring_fields` (Polygon — renamed from `claim_boxes` in migration 0030). Restricted/moorings/fields are
  tenant-wide (not per-harbor). Both `ListPublicMoorings` (visitor `GET /map`) and `ListMoorings`
  (admin `GET /map` and `/admin/moorings`) keep `expired`, `removed`, and `derelict` moorings
  visible (issue `#159`).
- **Geometry never crosses the sqlc boundary as a Go type** — reads use
  `ST_AsGeoJSON(geom)::text`, writes use `ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(...)),4326)`.
  The API exchanges GeoJSON. No sqlc geometry override needed (no query selects a raw
  geometry column).
- **Authoritative validation** (`internal/spatial`, `ValidateMooringPoint`): a point is
  placeable iff inside **any** mooring field, outside every restricted area, and not within
  any existing mooring's reserved radius (meters, via `geography`). **The mooring field is the
  placement gate** — it replaced the harbor boundary (the boundary now only drives the rendered
  approved-waters layer). Reason codes: `outside_mooring_field`, `in_restricted_area`,
  `too_close_to_mooring`. The server also resolves which field contains the point (oldest wins
  on overlap, via the `FieldContainingPoint` query — sqlc mis-infers an inline subquery as
  NOT NULL, so it's a separate `:one` returning `pgx.ErrNoRows` when outside) and stores it on
  the application (`permit_applications.mooring_field_id`) at submit/grant. Server is the source
  of truth; the client only previews (`POST /api/v1/moorings/validate`). **Admin mooring CRUD
  (`spatial.CreateMooring`/`UpdateMooring`, the `/admin/moorings` path) is EXEMPT** — the HM may
  place a mooring anywhere; the field gate governs only the applicant/HM apply→grant flow.
- **Swing-circle placement (Slice 1, built):** a boat on a mooring swings in a circle of
  **radius** `R_m = LOA_m + swing_allowance_m` (`spatial.SwingRadiusM(loaFt, allowanceM)`, the
  pure server source of truth; `LOA_m = length_ft × 0.3048`, `swing_allowance_m` =
  `harbor_settings.mooring_swing_allowance_m`). Placement is **two-sided**: `ValidateMooringPoint`
  takes a `candidate_radius` param and a candidate at point P with radius R_c is placeable iff
  (1) the block P is inside a mooring field (`ST_Covers`, the gate — the circle may graze the
  edge), (2) P isn't in a restricted area **and**, when sized, its circle clears them
  (`ST_Intersects(r.geom,P) OR (R_c>0 AND ST_DWithin(r.geom::geography,P::geography,R_c))`), and
  (3) its circle doesn't overlap any existing mooring's circle
  (`ST_DWithin(m.geom,P, R_c + COALESCE(m.reserved_radius_m, default))`). **`candidate_radius=0`
  is bit-identical to the legacy point-only check** — the restricted term keeps the planar
  `ST_Intersects` gate and only OR-s the geography circle when `R_c>0` (NOT a blanket
  `ST_DWithin(…,0)`); reason codes are unchanged. R_c is resolved server-side: `Submit` reads the
  chosen vessel **holder-scoped** (`GetVesselForUser(id, user_id)` — NOT the unscoped `GetVessel`,
  so one user can't read another's LOA), snapshots its LOA + name onto the application, and stores
  `permit_applications.vessel_id` (nullable FK, ON DELETE SET NULL — the **seam for the Slice-2
  depth/draft check**, which will read the vessel's `draft_ft`). Submit/propose/grant all size R_c
  the same way (nil LOA → R_c 0, not the bare allowance) via the shared `tenantAllowanceM` helper +
  `spatial.DefaultSwingAllowanceM`. **Grant sets the mooring's `reserved_radius_m`** from the
  application's snapshotted LOA (`CreateAssignedMooring`/`AssignExistingMooring`; nil LOA → left
  NULL → renders at the tenant default). Migration 0034 **backfills** existing assigned moorings'
  `reserved_radius_m` from their snapshotted `vessel_loa_ft` at the default-5 allowance (the ALTER
  adds the column at default 5 before the in-migration backfill reads it, so the one-time backfill
  always uses 5; null-LOA moorings stay null). **Depth-aware swing** (`√(rode²−depth²)+LOA`) is the
  Slice-2 extension once a depth data source exists.
- **`POST /api/v1/moorings/validate`** (`ValidateRequest`) accepts optional nullable fields:
  `vesselId`, `vesselLoaFt`, `draftFt`, `radiusM`, and `excludeMooringId`. When `vesselLoaFt`
  is present, the server checks that it is finite, greater than 0, and at most `1000` ft
  (`400 ErrorResponse { field: "vesselLoaFt" }` otherwise). When `draftFt` is present, the
  server checks that it is finite, at least `0`, and at most `100` ft (`400 { field: "draftFt" }`
  otherwise). When `radiusM` is present, the server checks that it is finite, at least `0`, and
  at most `1000` m (`400 { field: "radiusM" }` otherwise). When an active `vesselId` belongs to
  the authenticated identity, the server resolves its LOA and draft. When no active `vesselId`
  resolves, the server sets `radiusM` from `radiusM` (if greater than 0) or
  `SwingRadiusM(vesselLoaFt, mooringSwingAllowanceM)`. For `too_shallow` checks without a linked
  vessel draft, the server uses `draftFt × 0.3048` when `draftFt` is present, or estimates draft
  from `vesselLoaFt` with `DefaultDraftFtFromLoaFt(loaFt) = clamp(loaFt × 0.15, 1.5, 12.0)` ft.
  When `excludeMooringId` is set, the server excludes that mooring from the `too_close_to_mooring`
  check. When placement is invalid, `ValidationResult` returns `message` and `field: "point"`
  alongside `reasons`.
- **`GET /api/v1/map`** returns the whole harbor (settings + **`harbors`** FeatureCollection
  of named boundaries + approved-waters [`ST_Union(harbors) − ST_Union(restricted)`] +
  restricted + moorings + mooring fields [`mooringFields`] + the survey display layers
  [**`eelgrass`**, **`mooringBlocks`**]) as GeoJSON. It also returns **`permitAreas`** (active
  `area`-mode permit types with `id`, `name`, `slug`, and `areaGeom`, ordered by name) and
  **`waitlistCount`** (the count of `waitlisted` and `offered` permit applications). The `settings` block
  also carries **`description`**, **`season`**, **`vhfChannel`**, **`depthSafetyMarginM`** (under-keel margin, default 0.5), **`hasDepthSurvey`**
  (bool), **`hasSonarSurvey`** (bool — drives the display-only sonar imagery toggle; see the
  sonar-imagery section below), **`depthCoverage`** (the active survey's extent GeoJSON, null when
  none), and **`depthRange`** (`{minM,maxM}` MLLW-relative depths for the depth-tile legend, null
  when no survey).
  **Depth tiles (DB geospatial + Go compositing):** public **`GET /map/depth-tiles/{z}/{x}/{y}`**
  (tenant-required, no auth; `.png` suffix on `y` allowed) serves a 256×256 web-mercator
  color-by-depth PNG for a MapLibre raster layer. **The DB does geospatial work ONLY; Go composites
  all styling** (`spatial.RenderDepthTile` + `internal/spatial/depthrender.go`). The raw
  `depthElevationDumpSQL` (inline, not sqlc — `ST_DumpValues` returns a `double precision[][]` sqlc
  can't model, like `sridIsMetric`; run via the new **`store.WithTenantTxRaw`** so RLS still applies)
  clips the tenant's `depth_raster_tiles` to the tile envelope (transformed to the survey's native
  CRS), reprojects to 3857, `ST_Resample`s onto a **buffered 264×264 grid** (the 256 tile + 4 px each
  side, so the Go hillshade kernel has neighbours at tile edges), `ST_MapAlgebra`s onto a
  sentinel-filled reference (extenttype='FIRST'; uncovered cells = the `-1e6` sentinel, NOT nodata, so
  the dump is a clean `[][]float64`), and dumps band-1 NAVD88 elevations. Then **`compositeDepthTile`
  (pure Go)** turns the grid into RGBA: depth = `lowWaterOffset − elev`; a **non-linear color ramp**
  (palette B, 6 warm→cool stops) allocates the spectrum across FIXED physical depths — `≤1 ft` = the
  shallowest red, `1–5 ft` = first 10%, `5–25 ft` = 85% (the mooring band), `>25 ft` = final 5%
  (clamped at the survey max) — multiplied by a **GDAL/Horn hillshade** (azimuth 315°, altitude 45°,
  ×3 vertical exaggeration, 0.5 blend; cell size = the 3857 px size × cos(lat)); **drying cells
  (depth ≤ 0) render an intertidal tan + dark-brown 45°/−45° crosshatch** instead of a ramp color;
  nodata cells are transparent; the 264 grid is cropped to the centre 256×256 and `png.Encode`d.
  Styling params live as Go constants (no tenant config). A tile outside coverage → **204** (the cheap
  `DepthTileHasContent` intersect-EXISTS still guards it); apex/no-survey → 404/204. (Sonar tiles still
  render in PostGIS via `ST_AsPNG`, so **migration 0036**'s GDAL **PNG output driver**
  [`postgis.gdal_enabled_drivers='GTiff PNG'`, GUC-only, EXCLUDED from `sqlc.yaml`] is still required;
  depth tiles no longer use it.) Rendered PNGs are memoized in a shared
  **`tileCache`** keyed `tenantID|layer|z|x|y` (depth + sonar) — a **byte-budgeted LRU** (128 MB,
  evicts least-recently-used, NOT flush-all, so panning a heavy layer keeps the recent neighborhood
  hot instead of cold-re-rendering every tile), **cleared per-tenant on survey ingest/delete**
  (`clearDepthTileCache`/`clearSonarTileCache`). The HTTP response also sets
  `Cache-Control: public, max-age=3600` on **both** the 200 PNG **and** the 204 (off-coverage)
  so the browser doesn't re-fetch tiles — including empties — while panning. The endpoint is
  hand-mounted (binary `image/png`); the generated strict `GetDepthTile` is NOT wired (a stub
  satisfies the interface).
  **Point depth lookup (live hover readout):** public **`GET /map/depth-at?lng=&lat=`**
  (tenant-required, no auth; a NORMAL strict-gen JSON handler — unlike depth-tiles, which is
  hand-mounted only because it's binary PNG) → **`DepthAtResult {depthM}`** — the conservative
  low-water depth (meters, `low_water_offset − ST_Value(elevation)` in the survey's native CRS over
  the covering tile, same safety-critical convention as `ValidateMooringPoint`). `depthM` is
  **null** when there's no survey OR the point is off-coverage/NODATA; apex (no tenant) → 404.
  Backed by `spatial.DepthAtPoint` + the `DepthAtPoint` query (the `sv LEFT JOIN d` shape is
  deliberate — see the SQL comment: a flat `FROM sv, p LEFT JOIN tiles` puts sv/p out of scope in
  the ON clause AND makes sqlc infer the depth non-nullable). Drives the web depth-on-hover readout.
  **Mooring visibility (server-side):** for **assigned** moorings, the vessel
  (name/type/LOA), **permit-holder name, and permit number are public** to everyone
  (Slice 3 — clicking a mooring shows them; this overrides the `ownership_visibility`
  privacy setting for those fields). Admins additionally get owner email/id. The
  `ownership_visibility` policy still governs the legacy owner-account-name exposure.
  Public (tenant-required, no auth) so visitors can explore.
- **Admin editing** (`auth.RequireAdmin`): `PUT /admin/harbor/settings`, **CRUD
  `/admin/harbors`** (list/create/update[name+geom]/delete named harbors), CRUD
  `/admin/{restricted-areas,mooring-fields,moorings}` (including `GET /api/v1/admin/moorings/{id}` to read one mooring record for the current town, returning `404` when missing or in another town), `GET /admin/harbor/users` (owner picker), and `GET/POST /admin/mooring-field-definitions` plus `PUT /admin/mooring-field-definitions/{id}` to manage custom mooring field definitions. `MooringUpdate` accepts `clearUseClass`, `clearSeason`, `clearRatedCapacityFt`, `clearTransientUse`, and `clearReservedRadiusM` to reset those nullable fields to `NULL`. Updating a mooring validates `fieldValues` against the town's active definitions and records `mooring.update` in `admin_audit_log` alongside the Logbook entry.
  Since migration `0161_soft_delete_spatial_moorings`, `DELETE` on `/admin/harbors/{id}`,
  `/admin/restricted-areas/{id}`, `/admin/mooring-fields/{id}`, and `/admin/moorings/{id}` sets
  `removed_at` instead of removing the row. Withdrawing or rejecting a `point` application also sets
  `removed_at` on its `applied_for` mooring. Active maps, lists, search, and placement validation
  hide archived rows, while historical permits, inspections, threads, and Logbook rows still read
  them. Updating or mutating an archived row returns `404`. `GET` on those four admin collections
  accepts `?archived=true`, and `POST .../restore` (`{name?}` or `{label?}`) restores an item or
  returns `400 ErrorResponse` when an active item uses the same name or label (`AdminHarbor.tsx`
  uses `RestoreConflictDialog`). Tests: `db/migrate_0161_test.go`, `api/soft_delete_spatial_e2e_test.go`,
  and `AdminHarbor.archive.test.tsx`.
  `PUT /admin/harbor/settings` also sets **`depthSafetyMarginM`**, **`description`** (max 400
  characters), **`season`** (max 120 characters), and **`vhfChannel`** (max 40 characters).
  When a request omits one of these fields, the server reads and keeps the saved value.
  `platform.SetLocation` also keeps `description`, `season`, and `vhfChannel`.
- **Depth surveys (bathymetry; `auth.RequireAdmin`):** `POST /admin/depth-survey` ingests a
  GeoTIFF (multipart `file`+`name`+`lowWaterOffsetM`+`verticalDatum`, ≤256 MB → 413, bad/
  geographic-CRS raster → 400; **hand-mounted plain chi handler** `handleDepthSurveyUpload` — the
  generated strict multipart handler is intentionally NOT mounted), `GET /admin/depth-survey`
  (the active `DepthSurvey` summary or 404), `DELETE /admin/depth-survey` (204, sets `removed_at` and
  keeps raster tiles), `GET /admin/depth-survey/archived` (lists archived depth surveys), and
  `POST /admin/depth-survey/{id}/restore` (restores an archived depth survey and archives any active
  survey in the same transaction).
  Backed by `spatial.IngestDepthSurvey`/`GetDepthSurvey`/`DeleteDepthSurvey` (migration 0035,
  `postgis_raster`, plus migration `0162_soft_delete_patons_surveys`). **In-DB GDAL ingest:** the distroless server has no GDAL — the handler shuttles
  the GeoTIFF bytes to the DB, which parses them with `ST_FromGDALRaster` (the `postgis/postgis`
  image bundles GDAL; migration 0035 enables the `GTiff` driver via a dynamic
  `ALTER DATABASE … SET postgis.gdal_enabled_drivers` so it works in prod + each throwaway test DB).
  The raster is stored tiled in its **native projected CRS** (`depth_raster_tiles`, `ST_Tile`); the
  query point is transformed to that CRS (no resampling). **One active survey per tenant** (re-upload
  replaces). **Datum (safety-critical):** survey elevations are referenced to a geodetic datum
  (Provincetown is **NAVD88**), NOT a tidal one, so depth-below-MLLW = **`low_water_offset_m −
  elevation`** where `low_water_offset_m` = MLLW's elevation in the survey datum (per-survey, from
  NOAA VDatum; Ptown ≈ −1.45 m NAVD88) — using `−elevation` directly would overestimate low-tide
  depth and could ground a boat. The survey drives the **`too_shallow`** placement reason + `minDepthM`
  on `POST /moorings/validate` (`ValidationResult.minDepthM`): `ValidateMooringPoint` takes a
  `candidate_draft_m` and computes the **shallowest** depth the boat sweeps over its swing circle
  (`min_depth_m = low_water_offset_m − MAX(elevation)` via `ST_SummaryStats(ST_Union(ST_Clip(rast,
  circle))).max`); `too_shallow` iff `draft_m + depth_safety_margin_m > min_depth_m`. **Gated** on
  `candidate_draft_m > 0 AND candidate_radius > 0 AND a survey exists` — so radius=0 / no-draft /
  no-survey is **bit-identical** to the pre-depth behavior (zero raster work, the other three
  placement booleans untouched). **Allow-on-unknown:** no draft / outside coverage ⇒ `too_shallow`
  false (never blocks; the HM still reviews at grant). Draft comes from the vessel's
  `field_values.draft_ft` (`DraftMetersFromFieldValues`, coerces number/string, absent→0); `Submit`
  snapshots it onto `permit_applications.vessel_draft_ft` (FEET, like `vessel_loa_ft`), and
  propose/grant size the check from that frozen value (no live vessel read).
- **Survey display layers (eelgrass + mooring blocks; `auth.RequireAdmin`):** the same survey
  package imports two **display-only** vector layers (NOT placement gates; distinct from the managed
  `moorings`): **eelgrass** beds (LineStrings) + **mooring blocks** (the survey's detected seafloor
  targets — Points carrying dimensions + a classification in `properties`). `survey_vector_features`
  (tenant-scoped, RLS, kind-tagged `eelgrass|mooring_block`, `geom geometry(Geometry,4326)`,
  `properties jsonb` — migration 0035). Endpoints `POST/GET/DELETE /admin/survey-layer/{kind}`
  (`spatial.IngestSurveyLayer`/`GetSurveyLayer`/`DeleteSurveyLayer`; JSON GeoJSON FeatureCollection
  body, replace-per-kind soft-deletes previous features, `DELETE` sets `removed_at`, empty FC clears,
  bad kind → 400). `GET /admin/survey-layers/archived` lists archived feature snapshots by kind and
  `removedAt`, and `POST /admin/survey-layer/{kind}/restore` restores a removed snapshot. **CRS-safe ingest:** `ST_GeomFromGeoJSON`
  honors an embedded `crs` member (GIS exports often tag the native UTM), so the write branches on the
  parsed SRID — `0`→label 4326, `4326`→as-is, **else `ST_Transform(…,4326)`** (reproject, never
  relabel; verified a 6348 UTM point lands in-harbor, not at 0,0). `GET /map` exposes them as the
  **`eelgrass`** + **`mooringBlocks`** FeatureCollections; the web renders eelgrass as teal lines and
  blocks as slate markers (click → a dimensions/classification popup; blocks are never apply targets).
  **Upload feedback (`AdminHarbor` Survey data):** each uploader shows an in-flight affordance so
  the long POSTs never look frozen — the bathymetry GeoTIFF button reads "Uploading…" + disables
  (the `uploading` state; the ~90 MB POST), and each GeoJSON `SurveyLayerControl` tracks its own
  `busy` boolean → disables the file input + shows "Importing…" while parsing + POSTing, resetting
  on success/error (the existing flashes stay).
  *(Future: eelgrass as a placement restriction; promoting a surveyed block into a managed mooring.)*
- **3D waterfront structures (display-only; `auth.RequireAdmin` CRUD, public read):**
  Migration 0127 adds the `waterfront_structures` table with tenant isolation and forced RLS.
  Each municipality stores its own structure parts (`pier_deck`, `finger_pier`, `floating_dock`,
  `wave_attenuator`, `building`, or `other`).
  Each part stores a name, an optional group name, a Polygon or MultiPolygon shape, base and top
  elevations in meters (`-50` to `200`, with top above base), and an optional `#RRGGBB` color.
  Admin endpoints `GET/POST /admin/structures`, `PUT/DELETE /admin/structures/{id}`,
  `GET /admin/structures?archived=true`, and `POST /admin/structures/{id}/restore` validate
  inputs, soft-delete structures by setting `removed_at`, reject updates to archived rows with 404,
  and record both `admin_audit_log` and `setup.harbor` feed events.
  `GET /map` returns a `structures` FeatureCollection.
  `harborLayers.ts` draws `structures-line` and `structures-3d` (`fill-extrusion` from
  `baseElevationM` to `topElevationM`).
  Clicking a structure opens a card with its name, group, kind, and elevation in the
  municipality's depth unit.
  `layerToggles.ts` adds a **Structures** switch when `structures` has at least one feature.
- **Sonar imagery (side-scan backdrop; `auth.RequireAdmin` upload, public read):** a per-tenant
  uploaded **side-scan sonar RGB mosaic** rendered as a **display-only** map backdrop —
  **parallel to the depth survey but NOT a placement input** (no colormap, no datum/offset/depth-range;
  it never feeds `ValidateMooringPoint`). **Migration 0044**: `sonar_surveys` (one active per tenant:
  `name, source_srid, extent`) + `sonar_raster_tiles` (`rast raster`, tiled native-CRS, GiST on
  `ST_ConvexHull`), both tenant-scoped + RLS forced. The GTiff/PNG GDAL drivers are already enabled
  (0035/0036) so 0044 has **no GUC**. Render/read backed by `spatial.GetSonarSurvey`/
  `DeleteSonarSurvey`/`RenderSonarTile` (`internal/spatial/sonar.go`). **Ingest is ASYNC + windowed**
  (see "Async raster ingest" below — migration 0055): the synchronous in-memory `IngestSonarSurvey`
  was replaced, so a multi-hundred-MB mosaic never sits whole in server **or** DB memory. Endpoints:
  `POST /admin/sonar-survey` (hand-mounted multipart `file`+`name`, **512 MB cap** → 413; **streams**
  the upload to durable staging + enqueues a background ingest job, returns **202 + `IngestJob`**),
  `GET /admin/sonar-survey/job` (the latest sonar `IngestJob` for the upload progress poll, or 404),
  `GET /admin/sonar-survey` (the ACTIVE survey summary or 404 — an inactive or removed one does not appear),
  `DELETE /admin/sonar-survey` (204, sets `removed_at` while keeping tiles and staged GeoTIFF blobs),
  `GET /admin/sonar-survey/archived` (lists archived sonar surveys),
  `POST /admin/sonar-survey/{id}/restore` (restores a removed sonar survey and clears the tile cache),
  and public **`GET /map/sonar-tiles/{z}/{x}/{y}`**
  (tenant-required, no auth; `.png` suffix ok) → a 256×256 web-mercator **RGBA** PNG. **The render
  (`RenderSonarTile`) emits raw RGB + a coverage alpha (no colormap):** the depth clip→reproject→
  resample→FIRST-extent scaffolding, but `ST_MapAlgebra` onto an all-nodata reference uses
  **`nodata1expr='[rast2]'`** so COVERED cells pass through and a binary alpha band (255 covered /
  0 uncovered) makes no-data/black borders transparent; `ST_AsPNG` the RGBA. Outside coverage → 204
  (a `SonarTileHasContent` EXISTS guard); apex/no-survey → 404/204. Tiles are memoized in the shared
  **`tileCache`** (key generalized to **`tenantID|layer|z|x|y`** so depth + sonar coexist), cleared
  per-tenant on sonar ingest/delete. `GET /map` `settings` carries **`hasSonarSurvey`** (bool; drives
  the toggle). **Web:** `addSonarRaster` and `removeSonarRaster` live in `map/sonarRaster.ts`.
  The **"Sonar"** toggle in `layerToggles.ts` appears when `hasSonarSurvey` is true, starts off on every load, and does not save to browser storage.
  When the user turns Sonar on, `addSonarRaster` adds source `sonar-tiles` (from `apiUrl("/map/sonar-tiles/{z}/{x}/{y}.png")`) and layer `sonar-raster` below `depth-raster` (`raster-opacity 0.85`).
  When the user turns Sonar off, `removeSonarRaster` removes `sonar-raster` and `sonar-tiles`, so the browser sends no sonar tile requests; the
  `AdminHarbor` "Survey data" panel gains a **Sonar** uploader (file + name) + **Remove sonar** (no
  datum/offset — it's imagery). The uploader is **async**: POST → 202 `IngestJob`, then the panel
  **polls `GET /admin/sonar-survey/job`** (`pollSonarJob`, every 2 s) showing an **"Ingesting… N of M
  windows"** progress bar, flashing success (reloads the now-active survey + map) or the job's error;
  the poll **resumes on mount** if an ingest is mid-flight (without re-announcing a stale finished
  one). Tests: migration 0044 up/down (`migrate_sonar_test.go`), the RGBA-render/delete service test
  (`spatial/sonar_test.go`, PNG-alpha-decoded: covered opaque + uncovered transparent), the
  **async** upload(202)→poll-job→tiles/`hasSonarSurvey`/404/403/delete-cascade e2e
  (`api/sonar_e2e_test.go`, driving a real `ingest.Worker`), the `layerToggles` Sonar-group unit
  test, and the web `AdminHarbor.sonar.test.tsx` (upload → "Ingesting…" → success summary; bad-CRS
  now fails the **job**, not the upload). The MapLibre raster layer itself is the jsdom carve-out.
  *(Future: LF mosaic; per-contact overlays; configurable opacity.)*
- **Async raster ingest (large uploads; migration 0055, `internal/ingest` + `internal/storage` +
  `internal/raster`):** the engine behind sonar's async upload — a generic, **memory-flat** path for
  ingesting a multi-hundred-MB (→ multi-GB) raster without the server or DB ever holding it whole.
  - **`ingest_jobs`** (tenant-scoped, RLS forced — migration 0055): `kind` (`'sonar'`), `status`
    (`pending|running|succeeded|failed`), `staging_key`, `windows_total`/`windows_done` (progress),
    `error_message`, `survey_id`. Migration 0055 also adds **`sonar_surveys.active`** (default true)
    for an **atomic swap-in**: the windowed ingest builds a survey **inactive**, tiles into it over
    minutes, then flips it active (dropping the prior) only on full success — so `GET /map` +
    tiles + `GetSonarSurveyForTenant`/`SonarTileHasContent`/`RenderSonarTile` (all gated on `active`)
    never show a half-rendered backdrop. (Down: drop column + table.)
  - **`storage.Store`** abstracts durable staging: a **filesystem** store (dev/tests/single-instance
    via `INGEST_STAGING_DIR`, default `$TMPDIR/harbor-ingest`) or an **S3-compatible** store
    (`minio-go`, the Railway bucket — used when a bucket is configured). Config reads **either** our
    `S3_*` names **or** Railway's native bucket vars (`BUCKET`/`ENDPOINT`/`ACCESS_KEY_ID`/
    `SECRET_ACCESS_KEY`/`REGION`), so connecting a Railway Storage Bucket needs no renaming;
    `internal/storage/s3.go` parses the full-URL `ENDPOINT` (scheme→`Secure`, host→endpoint) and forces
    **virtual-hosted (`BucketLookupDNS`)** lookup (Railway buckets are virtual-hosted; minio's "auto"
    would wrongly pick path-style), and `region` `auto`/empty → `us-east-1`. `storage.New(cfg)` picks
    one. The upload handler reads the body with **`MultipartReader`** (NOT `ParseMultipartForm`) and
    **streams the file part straight into the Store** (→ S3 streaming multipart), so a
    multi-hundred-MB upload never touches the container's small ephemeral disk OR server memory; the
    web sends the `name` field **before** the file so it's known when the stream starts.
    `ingest.Service.EnqueueSonar` stages + inserts a `pending` job (RLS) and returns the id (202).
  - **`raster`** wraps the **GDAL CLI** (`gdalinfo -json` + `gdal_translate -srcwin … /vsistdout/`):
    `IngestSonarWindowed` (`internal/ingest/sonar.go`) reads the staged GeoTIFF in **2048²-pixel
    windows** (`raster.Window`, streamed — ≈ one window in memory) and tiles each window into
    `sonar_raster_tiles` via the per-window `ST_FromGDALRaster`+`ST_Tile` (in-DB, one tx per window),
    so the DB never `ST_FromGDALRaster`s the whole file either. Metric/projected-CRS gate →
    `ErrBadRaster` (fails the job). **This needs the GDAL CLI on the server image** — see Deployment
    (the runtime is now `debian:13-slim` + `gdal-bin`, NOT distroless).
  - **Overview pyramid (migration 0056) — the render-scaling fix.** A full-res mosaic tiles into
    *tens of thousands* of 128px native tiles, so a single web-mercator tile render `ST_Union`'d
    hundreds-to-thousands of them live → minutes / OOM → **500s at every zoom** (measured: 93 s @ z14,
    1.6 s @ z18, all erroring). So ingest now also builds **downsampled overview levels**: for each
    factor in **{1, 4, 16, 64}** (1 = full res), `raster.Downsample` (`gdal_translate -outsize -r
    average`) writes a reduced copy, which is windowed + tiled into `sonar_raster_tiles` tagged with
    its **`overview`** factor (migration 0056 adds the column + a `(survey_id, overview)` index, and
    `sonar_surveys.base_pixel_size_m` = the full-res source pixel size). Progress (`windows_total`)
    spans all levels. **At render, `spatial.chooseSonarOverview(z, y, basePixel, availableLevels)`
    picks the coarsest available level whose effective resolution (`basePixel × factor`) still matches
    the tile's ground resolution at that zoom+latitude**, and `SonarTileHasContent`/`RenderSonarTile`
    filter `WHERE overview = $chosen` — so a low-zoom render unions a *handful* of coarse tiles, not
    thousands of full-res ones (sub-second at every zoom). Selection clamps to `ListSonarOverviews`
    (the levels actually ingested), so the legacy sync `IngestSonarSurvey` (full-res only, overview 1)
    and pre-0056 surveys still render (just without the speedup until re-ingested). **NB:
    `ST_Union` cannot combine different-resolution levels — only ever union within one `overview`.**
  - **`ingest.Worker`** is the background side: a single in-process goroutine (started in
    `cmd/server/main.go`, like the expiration sweep) that **claims per tenant** (`ClaimNextIngestJob`
    `FOR UPDATE SKIP LOCKED`, enumerate-tenants → `WithTenantTx` — the `SweepAllTenants` pattern),
    runs the windowed ingest updating `windows_done`, and on success calls `OnComplete` →
    `Server.ClearSonarTileCache`. It **resets stuck `running` jobs to failed on boot** (a crash/deploy
    can't resume), drains on startup + a 30 s poll tick + a **notifier** poke (`Service.SetNotifier(
    worker.Notify)` so an enqueue is picked up immediately). Jobs run **serially** (plenty for
    occasional uploads). Tests: migration 0055 up/down (`db/migrate_ingest_jobs_test.go`),
    `raster` (`gdal_test.go`, skips without GDAL), `ingest` (`sonar_test.go` windowed ingest +
    `worker_e2e_test.go` claim→run→succeed lifecycle), and `storage` (`fs_test.go`). *(Future: the
    same path for the depth GeoTIFF + other large rasters; multi-worker fan-out if volume grows.)*
- **Everything is named.** `restricted_areas.name`, `mooring_fields.name`, `moorings.label`
  (all existed since 0013–0015) are now exposed everywhere: create takes a name (the editor
  prefills the next sequential default — "Restricted area N" / "Mooring field N" / "Mooring N" —
  editable), and **assign-created moorings are auto-labeled** server-side (`CountMoorings`
  → "Mooring N") so nothing is ever blank. The **PUT update endpoints are partial**
  (`AreaUpdate`/`MooringUpdate` schemas → `COALESCE(sqlc.narg(x), x)`): omitted fields are
  left unchanged, so a **rename sends only `{name}`/`{label}`** without disturbing
  geometry/status/owner. (Existing pre-feature rows keep blank names until renamed by hand —
  no backfill.)
- **Web:** MapLibre GL JS + OSM raster basemap with a **satellite toggle** on every map
  (`addSatelliteToggle` in `map/basemap.ts` — Esri World Imagery; swap for a keyed provider
  in prod). The **tenant root** is the **full-bleed public map** (`pages/Harbor.tsx`).
  `/?lng=<lng>&lat=<lat>` starts the map at that point. `/?mooring=<id>` starts on that mooring
  and opens its card (the `HarborMap` prop `openMooring`, once, after the layers draw); the root
  map uses it. An unknown id is ignored. The **admin editor** (`pages/AdminHarbor.tsx`,
  `/console/harbor`) manages multiple named harbors (add/rename/delete + draw each boundary) and
  draws restricted areas, mooring fields, and moorings. When adding or editing an unclaimed mooring,
  the admin can set target boat LOA (`ratedCapacityFt`), an optional draft override (`draftFt`), and
  `reservedRadiusM`. Dragging the pin updates the live swing circle on every frame, calls
  `POST /moorings/validate` with throttling and stale-response guards, and highlights overlapping
  neighbor moorings and shallow water in real time.
- **Depth raster + survey layer toggles + legend (`map/harborLayers.ts`, `map/HarborMap.tsx`):** when
  `settings.hasDepthSurvey`, `renderHarborLayers` adds a MapLibre raster source `depth-tiles`
  (pointing at `apiUrl("/map/depth-tiles/{z}/{x}/{y}.png")`, `tileSize:256`; `lib/appBase.ts`
  builds the absolute URL under the town's path, `/<slug>/api/v1/...`) +
  layer `depth-raster` (`raster-opacity:0.6`) inserted **below** the lowest vector overlay
  via `beforeId` (`addDepthRaster`) so harbor/restricted/mooring markers stay on top;
  guarded so it's added once. A **layer-toggle control** (`map/layerToggles.ts`,
  `addLayerToggles`, mounted top-right like `addSatelliteToggle`) renders a checkbox per
  data-bearing group — **Depth** / **Eelgrass** / **Mooring blocks** (`presentToggleGroups`
  is the pure, unit-tested core: only groups with data render); toggling flips every layer
  in the group via `setLayoutProperty(id,"visibility",…)`, all visible by default. Each
  group's on/off choice is **persisted per-browser** in `localStorage` (`map/layerPrefs.ts` —
  `loadLayerPrefs`/`saveLayerPref`/`layerVisible`, pure + unit-tested; key
  `harbor.mapLayerVisibility:<slug>`, default-visible when unset; every town is a path on one
  host, so the key carries the town slug. A town with no saved choices reads the old key
  `harbor.mapLayerVisibility` once. The basemap choice stays one key for all towns): the control restores saved visibility at mount (applying it to the
  layers + seeding the depth legend via `onDepthToggle`, so a persisted "depth off" survives a
  refresh) and re-saves on every toggle. `HarborMap` mounts it through `useLayerPanel`. The
  **depth legend** (a `DepthLegend` React element, bottom-right; **on a small map, `size` `panel`, it is the short key at the bottom left: "Depth (ft)", the scale and its three ticks only, and the depth readout uses small text**, because the full key covered the map and its controls) shows the warm→blue ramp
  (the 6 `DEPTH_RAMP` palette-B stops / `depthRampGradient` in `featureStyles.ts`, matching the Go
  compositor's `depthPalette`) with **band ticks** at the 10% / 95% spectrum boundaries labeled by
  the fixed mooring-band depths (`DEPTH_BAND_M` 1 / 5 / 25, in the municipality's display unit), a "most detail in the 5–25 ft mooring band" caption, a "Deepest surveyed: N" line from
  `depthRange.maxM` (not on the scale, where it overlapped the 25 tick), and an
  **intertidal crosshatch swatch** (`INTERTIDAL_CROSSHATCH`, matching the drying-area fill baked into
  tiles); shown only when a survey exists AND Depth is on — the imperative control bridges
  to React via an `onDepthToggle(visible)` callback. The MapLibre tile/source/layer
  rendering is the jsdom carve-out (the legend + toggle-checkbox rendering + toggle logic
  are RTL/unit-tested; tile loading is manual-smoke).
- **Measurement units (per-municipality):** all depth + spatial distances are stored/computed in
  METERS server-side (survey, too-shallow check, `depthRange`, `depthSafetyMarginM`,
  `mooringSwingAllowanceM`, `reserved_radius_m`); the **display unit is one per-municipality HM
  setting**, **feet by default**, switchable to meters, applied EVERYWHERE depths/distances show.
  `harbor_settings.depth_unit` (migration 0043, NOT NULL DEFAULT `'ft'` CHECK `ft|m`; the column name
  is historical — it's the general measurement unit) rides on `GET /map` as `settings.depthUnit` and is
  set via `PUT /admin/harbor/settings {depthUnit}` (read-existing-first when omitted, like
  `depthSafetyMarginM`; `spatial.GetDepthUnit`/`depthUnitOr`/`DefaultDepthUnit`; `platform.SetLocation`
  preserves it). The web reads it off the map settings (`web/src/lib/depthUnits.ts` — pure
  `depthUnitOf`/`metersToUnit`/`unitToMeters`/`formatDepth`, unit-tested; no per-browser state) and
  renders the **depth legend**, the apply-flow "shallowest in your swing" readout (`ApplyPanel` — via a
  `depthUnit` prop from `Harbor`), and the HM's **Swing allowance**, **Keel clearance**, and per-mooring
  **Reserved radius** inputs (`AdminHarbor`, converted m↔unit on load/save — a `unitRef` mirror feeds the
  Terra Draw save callbacks) in that unit. `AdminHarbor`'s **Measurement units** Feet/Meters selector
  saves it. (Vessel LOA/draft stay in feet — stored that way.) The Harbor admin nav item + page are
  labeled **"Harbor Settings"** (`/admin/harbor`; `webui` routeTable + `usePageTitle` updated).
- **Reusable map editor — one Terra Draw controller for every feature
  (`web/src/map/useMapEditor.ts`).** ALL draw/edit behavior lives in **one** hook so improving
  it improves every feature at once: the Terra Draw instance, the **per-geometry select-mode
  flags** (polygons drag vertices + pull-and-morph midpoints + right-click delete; **points**
  drag whole-feature — `selectModeFlags` in `featureStyles.ts`), the **"select-mode `finish`
  ignored / drawing-mode `finish` auto-saves"** rule, and the **live lat/long mirror**
  (`draw.on("change")` → text; ring for polygons, single `lat, lng` for points). It's
  parameterized per feature by an `EditableFeature` config (`{ kind, geometry: "polygon"|"point",
  onCreate, onUpdate }`) — the page passes closures that carry the feature-specific PUT/POST
  payload; the hook stays geometry-only. Exposed API: `startDraw(kind)`, `startEdit(kind, id,
  geom)`, `exitEdit()`, `clear()`, `saveDragged()`, `applyCoordText()`,
  `coordText`/`setCoordText`, and the current edit `target`; a feature with `keepOnlyLatest`
  is a draft (see "One harbor map"). It is the ONLY Terra Draw in the app (the guard test). **All four features edit through it:** harbors, restricted areas, and
  mooring fields are polygons (the full gesture set + a lat/long textarea Card); **moorings** edit
  as a **draggable point + a sidebar form** (status / reserved-radius / label, saved together in
  one `PUT /admin/moorings/{id}`; the holder is shown read-only — assigning a mooring to someone is
  done with **Issue a permit**, see that section). Admins are **exempt from placement re-validation**
  on a move (the edit PUTs don't re-validate). **Owner-clear is out of scope** — `UpdateMooring`
  COALESCEs `owner_user_id`, so "— none —" on an owned mooring is a no-op (the form says "to
  remove an owner, contact support"; clearing needs a future backend sentinel/explicit-null). The
  create/draw affordances hide while any feature is being edited (so the edit Card/form is the
  only active panel). Each Moorings / Restricted areas / Mooring fields list row keeps its
  **inline-editable name** (blur → name-only PUT) plus an **edit** button (→ `startEdit`).
- **Moorings use color and shape cues** (`web/src/map/featureStyles.ts` `MOORING_STATUS_COLORS` and
  `MOORING_STATUS_MARKERS`): `available` green open ring (`#22c55e`), `applied_for` amber dot (`#f59e0b`),
  `assigned` blue dot (`#2563eb`), `inactive` slate ring (`#94a3b8`), `expired_reserved` orange dot
  (`#f97316`), `expired` muted gray ring (`#9ca3af`), `removed` small gray ring (`#6b7280`),
  `derelict` dark red-brown dot with a red warning ring (`#7c2d12` / `#dc2626`), and `default`
  slate dot (`#64748b`) when status is absent under `fully_hidden`. `harborLayers`'s
  `moorings-pt` paints `circle-color`, `circle-stroke-color`, `circle-stroke-width`, and `circle-radius`
  via `["match", ["get","status"], …]` expressions. The faint reserved-radius **swing circles stay
  brand-colored** (status-independent) and carry the mooring's `status`. Each dot also carries
  a **two-line text label** (`moorings-label` symbol layer, `minzoom 13`, collision-managed +
  `text-optional`, white halo): line 1 = the mooring `label` (number/name) + the permit-holder
  name, line 2 = the boat name + length — holder/boat only for `assigned` moorings
  (`mooringMarkerText` in `featureStyles.ts` — pure + unit-tested — precomputes each feature's
  `markerText`). Text labels need font glyphs, **self-hosted** from `web/public/fonts/Noto Sans
  Regular/*.pbf` (OFL — `fonts/ATTRIBUTION.md`; ranges `0-255`/`256-511`/`8192-8447` = Latin +
  punctuation) — `osmStyle` (`map/basemap.ts`) sets `glyphs:"/fonts/{fontstack}/{range}.pbf"`
  (same-origin: Vite serves `public/` in dev, the embedded Go webui handler in prod; no external
  CDN). A missing `/fonts/` range **404s** (guard in `internal/webui/embed.go`, so MapLibre
  degrades gracefully instead of parsing the SPA HTML as a glyph PBF — tested in `webui_test.go`).
  Add ranges to `web/public/fonts/` if non-Latin labels become common.
  The label layer is part of the "Moorings" toggle group. The **click popup**
  (`mooringPopupHTML`, exported + unit-tested) renders for **every** mooring: a colored status
  **pill** (`MOORING_STATUS_LABELS`) + the `label` header, the `physicalState` when known, then — for `assigned` — vessel
  (name · type · LOA) · **Owner: {holderName}** · Permit # (+ admin-only `ownerEmail`). The
  **Harbor static legend** (`web/src/pages/Harbor.tsx`, bottom-left) lists all eight statuses
  with matching shape and color swatches from `MOORING_STATUS_MARKERS`. `spatial.ownerProps`
  surfaces `status` and `physicalState` under `occupancy_only` (default) and `owner_names_public`,
  and omits them under `fully_hidden`.
- **Visitor visibility and expired/derelict toggle (updated in issue `#159`).** Both `ListPublicMoorings`
  and `ListMoorings` keep `expired`, `removed`, and `derelict` moorings visible on the map.
  The **"Show expired & derelict"** toggle in `web/src/map/layerToggles.ts` renders when the map
  contains any `expired`, `removed`, or `derelict` mooring. It starts checked (`true`) so visitors
  and Admins see all moorings by default, and unchecking it applies `mooringStatusFilter(false)` to
  `MOORING_FILTER_LAYERS`. `useOneMapLayers.ts` clears any filter when a town stops being current.
- **Physical state, hybrid fields, and tackle ownership (issue `#159`).**
  - **Separate physical state:** `moorings.physical_state` stores one of seven values: `unknown`
    (default), `planned`, `set_in_service`, `out_of_water`, `damaged`, `derelict`, or `removed`.
    Permit tenure stays in `moorings.status` and `permits`. Migration `0135` leaves uncertain legacy
    `status` rows (`available`, `applied_for`, `assigned`, `inactive`, `expired_reserved`, `expired`)
    as `unknown` rather than inventing installed tackle, and maps only `derelict` and `removed`.
  - **Hybrid field storage:** `moorings` stores queryable attributes as nullable fixed columns
    (`use_class`, `season`, `rated_capacity_ft`, `transient_use`) and town-defined fields (such as
    `bottom`) in `field_values jsonb`, validated by `backend/internal/fields/fields.go`
    (`ValidateMooringFieldValues`).
  - **Bounded mooring field definitions (issue `#164`):** Migration
    [`0150_mooring_field_definitions.up.sql`](../../backend/migrations/0150_mooring_field_definitions.up.sql),
    [`queries/mooring_fields.sql`](../../backend/queries/mooring_fields.sql), and
    [`internal/spatial/mooring_fields.go`](../../backend/internal/spatial/mooring_fields.go) store
    and validate custom mooring field schemas per municipality under forced row-level security.
    - Each definition has a unique `key` per municipality, a `label`, `field_type` (`text`,
      `textarea`, `number`, `boolean`, `select`, or `date`), `required`, `options` (non-empty for
      `select`), `sort_order`, and `archived`.
    - Server validation rejects sensitive Social Security number and credit card labels or keys
      via `fields.ValidateCustomFieldName`.
    - `ValidateMooringValuesForTenant` and `ValidateMooringRecord` reject cross-tenant
      definitions, invalid types, unknown `select` options, negative ratings, and missing
      required values.
    - Required boolean `false` and numeric `0` values stay valid and distinct from `nil` or
      missing values, and existing `moorings` IDs stay intact.
  - **Tackle items, placement, and ownership history (issues `#159`, `#207`):**
    - When a permit expires or is revoked, the former permit holder keeps owning the tackle until someone sells or removes it. See [`docs/architecture/applications.md`](applications.md) for the full lifecycle table.
    - Migration [`0179_mooring_tackle_history.up.sql`](../../backend/migrations/0179_mooring_tackle_history.up.sql) adds five tenant-scoped tables under forced row-level security (`RLS`). Those tables are `mooring_tackle_items`, `mooring_tackle_revisions`, `mooring_tackle_placements`, `mooring_tackle_ownerships`, and `mooring_tackle_idempotency_keys`.
    - `mooring_tackle_items` stores the town-scoped item identity, a `version` number for optimistic concurrency, and 23 optional specifications. The specifications cover anchor, buoy, bottom chain, top chain, pennant, and swivel. `mooring_tackle_revisions` stores append-only snapshots per item version.
    - Every measurement column requires a positive finite number (`val > 0 AND val < 'Infinity'::double precision`) and an explicit unit. Allowed units are `lb` or `kg` for weight and `in`, `cm`, `ft`, or `m` for buoy size. Allowed chain, pennant, and swivel units are `in` or `mm` for size and `ft` or `m` for length. The database rejects negative values, zero, `NaN`, `Infinity`, missing units, and units without a measurement.
    - `mooring_tackle_placements` links a tackle item to a mooring over dated intervals. Nullable `started_at` and `ended_at` columns allow unknown dates. Two partial unique indexes (`WHERE ended_recorded_at IS NULL`) enforce one active placement per tackle item and per mooring. Moving or removing tackle closes the old placement and keeps `moorings.id` and placement history intact.
    - `mooring_tackle_ownerships` tracks dated ownership intervals (`unknown`, `person`, `organization`, or `municipal`). No foreign key or trigger connects tackle ownership to `permits` or `mooring_tenure_history`. Person owners reference `users (tenant_id, id)` and organization owners reference `organization_town_records (tenant_id, id)` with `ON DELETE NO ACTION`. Direct deletion of a referenced member or organization fails while tenant deletion cascades cleanly.
    - [`queries/tackle.sql`](../../backend/queries/tackle.sql) holds the tenant-scoped tackle queries. [`queries/documents.sql`](../../backend/queries/documents.sql) (`DocumentReferencedInTenant`) authorizes downloads of active, tenant-matching tackle `report_document_id` files from a recorder, person owner, or mooring holder. [`queries/merge.sql`](../../backend/queries/merge.sql) and [`internal/auth/merge.go`](../../backend/internal/auth/merge.go) reassign the tackle foreign keys for users and identities during an account merge.
- **Color/border live once** in `web/src/map/featureStyles.ts` (`FEATURE_STYLES` — restricted
  red, mooring-field green dashed, + the select-mode handle styling; `MOORING_STATUS_COLORS` for
  the status-coded mooring dots), shared by `useMapEditor` AND `harborLayers.renderHarborLayers` (the
  per-tenant `brand` for harbor/approved-waters stays a parameter, not in the config). Pure
  geom↔text helpers are `web/src/map/geomText.ts` (`firstRing`/`ringToText`/`parseRingText`/
  `pointToText`/`parsePointText`, **unit-tested**). The MapLibre/Terra Draw orchestration is
  **manually smoke-tested** (jsdom can't render a map — convention #17's documented carve-out).
  All edits go through the existing partial-COALESCE PUTs (`HarborUpdate`/`AreaUpdate`/
  `MooringUpdate`) — no backend change.

### Catalog layers (built)

A data catalog publishes map layers, such as eelgrass beds or an aerial photo. PierKeeper shows
them on the chart. Three rules decide how:

1. **A Superuser approves a catalog** (`/console/platform/map-catalogs`) with the `https` address
   of its layer list. The table is `map_catalogs`.
2. **The admins of each organization choose layers** in **Harbor settings**, section
   **Catalog layers** (`map/CatalogLayerPicker.tsx`). The table is `tenant_catalog_layers` (RLS).
   Each change writes the audit log and the Logbook (`setup.map_layer`).
3. **A chosen layer always shows the latest edition.** There is no review step and no pinned
   edition. The server reads each catalog again when its copy is 10 minutes old
   (`mapcatalogs.Service.Run`). When a read fails, the last good copy stays, and the Map catalogs
   page shows the reason (`check_error`). A layer that the catalog removes disappears from the map.

- **The layer list** is a JSON file of the catalog. It names each layer, its group, its colors, its
  legend and the facts to show. So each tool that uses the catalog draws the same picture. The list
  points to the live manifest, which gives the file of the latest edition. `mapcatalogs/list.go`
  reads and checks both. Every address must be `https`, and the reader refuses private network
  addresses (`authorityfacts.Get`).
- **The browser reads the tiles directly from the map server of the catalog.** That server must
  accept requests from the PierKeeper host (CORS).
- **Drawing** (`map/catalogLayers.ts`): vector and raster PMTiles, and XYZ raster tiles. A layer
  starts off, and the browser remembers the choice. Catalog layers draw below the harbor data.
  A raster also draws below the depth layers and below the vector catalog layers.
- **Placing a mooring** (`map/useCatalogSpot.tsx`): an admin sees what the catalog has under the
  pointer before the click, and at the pin after it ("At the pointer", "At the pin"). The readout
  uses every chosen vector layer, also the layers that are off. It reads an invisible copy
  (`probe:catalog:…`) of each layer.
- **Click order:** a catalog feature opens its card only when no harbor feature is there.
- **API:** `GET/POST /admin/map-catalogs`, `DELETE /admin/map-catalogs/{id}` (Superuser),
  `GET /admin/catalog-layers`, `PUT /admin/catalog-layers/{catalogId}/{layerId}` (admin), and
  `catalogLayers` in the map data.
- Tests: `mapcatalogs/list_test.go`, `api/map_catalogs_e2e_test.go`, `map/catalogLayers.test.tsx`,
  `map/CatalogLayerPicker.test.tsx`, `pages/MapCatalogs.test.tsx`.

### Permit type map layers (issue #31)

- **`GET /api/v1/map`:** Returns `permitAreas` with `id`, `name`, `slug`, and `areaGeom` for each active permit type with `spatialMode` set to `area` and a non-null geometry. `ListPermitAreasForMap` runs inside `WithTenantTx` under forced row-level security and sorts rows by `name` and `id`.
- **Map layers (`web/src/map/harborLayers.ts`):** `renderHarborLayers` draws `permitAreas` in the `permit-areas` source using `permit-areas-fill`, `permit-areas-line`, `permit-areas-pt`, and `permit-areas-label`. Polygons and multipolygons use `permit-areas-fill` and `permit-areas-line`; points use `permit-areas-pt`. Clicking a permit area shows `permitAreaPopupHTML` when the viewer is not placing a mooring or drawing a shape.
- **Layer toggles (`web/src/map/layerToggles.ts`):** The layer panel renders one switch per active `area`-mode permit type (`data.permitAreas`) and one switch per active `inventory`-mode permit type (`data.inventoryTypes`), keyed as `permit-type:<id>`. Inventory layers filter features by `typeIds` (`typeIdsMatchFilter`), so hiding one permit type hides only items sold exclusively by that type and keeps shared items visible while another selling type remains on.

### Towns of New England (built)

- **The data.** Table `towns` (migration 0108): every New England town from the Census
  TIGER/Line 2024 county subdivisions, 1,603 rows. Platform data like `tenants`: no
  `tenant_id`, no row-level security. Columns: `geoid` (10 digits, primary key), `name`,
  `state`, `census_kind` (the Census subdivision kind, migration 0130), `suggested_slug` (unique
  slug up to 80 characters, migration 0130), `coastal` (boolean, default `false`, migration 0141),
  `geom` (the 10 m polygon, water included: the files are not clipped at the shore),
  `display_geom` (the pre-built 25 m topology-safe polygon for the region map), `website` (set in
  the console), `hidden` (boolean, default `false`, migration 0125). Migrations 0109, 0125, 0130,
  and 0141 limit `harbor_app`: it reads all columns and updates only `website`, `hidden`, and
  `updated_at` (never `coastal`).
- **Suggested slugs (issue #309).** `internal/towns` computes a unique `suggested_slug` for each
  town during import. Unique towns in a state use `name-st` (for example `provincetown-ma`). Towns
  that share a name in one state use `name-kind-st` (for example `rutland-city-vt`). Towns that
  collide on name, state, and kind append the 10-digit `geoid` (such as the two
  `Penobscot Indian Island, ME` reservations). All slugs pass `tenancy.TownShaped`.
- **The files.** `scripts/towns/build.sh` downloads the six states and the Census TIGER/Line
  `COASTLINE` shapefile, drops rows with `COUSUBFP = 00000`, marks `coastal = true` by spatial
  intersection before cleaning and simplifying, keeps `geoid`, `name`, `state`, `lsad`,
  `namelsad`, and `coastal`, cleans overlaps with `mapshaper` (`pnpm dlx mapshaper@0.7.96`, not a
  project dependency), and writes two files:
  `backend/internal/towns/new-england.geojson.gz` (10 m, limit 5 MB) and
  `backend/internal/towns/new-england-display.geojson.gz` (25 m, limit 2 MB). Run it by hand for
  a new Census year, check the counts it prints, build both three-town test fixtures again (the
  recipe is in the header of the script), and commit all four files.
- **The import.** `internal/towns` embeds both files. `/migrate` calls `towns.SyncURL` after the
  migrations and before the preview seed. It compares the combined SHA-256 of both files with
  `towns_import` and, when they differ, upserts every town (including `coastal`) in one
  transaction. It preserves `website` and `hidden`, and never deletes a town. Tests call
  `towns.SyncPair` with `internal/towns/testdata/three-towns.geojson.gz` and
  `three-towns-display.geojson.gz` (Provincetown, Truro, Wellfleet).
- **The link.** `tenants.town_geoid` (unique, `ON DELETE SET NULL`) points a municipality at its
  town. The console sets it (`docs/architecture/platform-console.md`). The demo seed links
  `provincetown` (2500155500) and `gloucester` (2500926150) when the towns are there.
- **`GET /api/v1/towns`** (public; the root and any town): a GeoJSON FeatureCollection of
  `display_geom`. Hidden unlinked towns stay out of this response (`WHERE NOT t.hidden OR m.id IS NOT NULL`).
  Properties: `geoid`, `name`, `state`, `suggestedSlug`, `censusKind` when set, `center`
  (`[lng, lat]`), `website` when set, and for a linked
  town `slug`, `municipality` and `color`. Hand-mounted (`api/towns_handlers.go`). Each process
  keeps the body (about 3.5 MB raw, 848 KB gzip) and a gzip copy for up to one minute. Each replica has its own
  copy. The server sends gzip when the client accepts it (`gzip;q=0` is a refusal), adds
  `Vary: Accept-Encoding`, and sends `Cache-Control: private, max-age=300`. The value is
  `private` because a session cookie can come with the response. The console clears both town caches on
  its own process when it creates or updates a municipality, links a town, sets a website, or hides
  or shows a town. Another replica shows the change within one minute, a browser within five.
- **`GET /api/v1/towns/{geoid}/facts`** (public; the root and any town, `Cache-Control: private, max-age=60`): returns approved public researched facts for non-customer towns, or `isCustomer: true` with empty groups for customer Authorities. Validates a 10-digit `geoid` (`400` on invalid input) and returns `404` for unknown or hidden unlinked towns. `useChartSelection` in [`web/src/pages/Region.tsx`](../../web/src/pages/Region.tsx) fetches this endpoint only for non-customer towns with a `geoid` using `AbortController` cancellation, and [`TownSheet`](../../web/src/tideline/TownSheet.tsx) renders the grouped links, rate summaries, office contacts, and checked date. When a click opens the town sheet, `selectTownFromMap` frames the town beside the sheet on wide screens. Below 768 px, the chart frames the town above the sheet. For a point, the chart uses `easeTo` at zoom 12. With reduced motion, the move takes 0 ms. While the sheet stays open, another click in the same town preserves the view. A double-click can then zoom in.
- **Super-user town curation on the map.** Super users see **Show hidden towns** on `Region`.
  When active, the map loads `GET /api/v1/admin/towns/geojson` (`RequireSuperAdmin`,
  `Cache-Control: private, no-store`), which includes hidden towns with `hidden: true`.
  In `TownSheet` for an unlinked town, super users can edit the inline **Town website** field, which
  autosaves on blur via `PUT /api/v1/admin/towns/{geoid}/website` (audited as `town.website`),
  or click **Add this to Pierkeeper** (opens
  `AddTownDialog` showing the town name, read-only `suggestedSlug` address, and optional brand
  color picker to call `POST /api/v1/admin/authorities/activate`, then opens `/console/authorities/<slug>`)
  and **Hide from Pierkeeper** or **Show in Pierkeeper**
  (`PUT /api/v1/admin/towns/{geoid}/hidden`). Linking a hidden town unhides it automatically.
- **The map of the towns at the root** (issue #263, updated #414). A signed-in person at `/` sees
  `web/src/pages/Region.tsx`: the one map (`useFrameMap`, `layers: "none"`), a start view on New
  England (center `[-70.9, 43.2]`, zoom 6) and `towns` from `GET /api/v1/towns`, loaded once by the frame (`useFrameTowns`).
  On `/`, `/explore`, and `/<slug>/`, `ResidentBar` renders as a floating glass bar with `ChartSearch` inside. `ChartSearchCtx` in `MapFrame.tsx` routes each town selection to the active page's `selectTownFromSearch` handler. `ResidentBar` calls `useViewerMemberships(floating)` so `GET /auth/memberships` runs only on chart routes for signed-in users. `useViewerMemberships` skips Visitors and clears cached towns on sign-out. Focusing or clicking the empty `ChartSearch` input opens **Your towns** and **Active on PierKeeper**. **Your towns** lists towns where the user holds an Admin role or Customer activity, sorted alphabetically. Rows with an Admin role show an **Admin** pill. **Active on PierKeeper** lists remaining active towns (`slug` present), sorted alphabetically. When both groups are empty, `ChartSearch` shows `"No active harbors yet."`. `ChartControls` shows only the towns load-error alert and `bottomLeftSlot` (`Show hidden towns` for Superusers on `Region`, `About PierKeeper` on `/explore`).
  `Region` and `Harbor` read the shared cached `GET /auth/memberships` from `useViewerMemberships()` inside `FrameMapProvider`. `Region` frames the union of the boundaries of the towns where the person holds an admin grant (`role === "admin"`) or has Customer activity (`hasActivity`):
  `activityBounds` in `web/src/lib/geoBounds.ts`, passed as the `fit` option (max zoom 12,
  once, not after a drag, and only when the root page made the map). With no matching town on the
  map, the map stays on New England. `Harbor` also hides the apply card while a searched town's `TownSheet` is open.
- **The towns layer.** `HarborMap` takes `towns` (a FeatureCollection) and `onTownClick`.
  `map/useTownLayers.ts` draws source `towns` with `towns-fill` and `towns-line`. A linked town
  (it has `slug`) is filled with its `color` and outlined in it (2 px). Its fill is 0.25 to zoom
  10 and fades to 0.06 at zoom 12, where its harbor draws, so the tint does not hide the
  approved waters (a zoom `interpolate` with a `case` in each stop). Every other town
  has a thin slate line and a fill at 0.01, so that it still takes clicks. The look is
  `TOWN_STYLES` in `map/featureStyles.ts`. The pointer shows over a linked town. When `showTownMarks` is true on the public chart, `useTownLayers` draws quiet town boundary outlines (`TIDELINE_TOWN_OUTLINES`), a subtle hover glow (`towns-hover-fill`, `towns-hover-glow`, `towns-hover-line`), and a magenta selection highlight (`towns-selected-fill`, `towns-selected-glow`, `towns-selected-line`).
- **The click on a town.** `clickTarget` gives a linked town ("The gentle click", below) the click
  after the pop-ups, and a town without PierKeeper after that, and never while placing or on a
  drawing page. A town without PierKeeper opens a card (`townPopupHTML`): the name and state,
  "This town does not use PierKeeper yet.", and "Visit the town's website" (a new tab, http or
  https only) when the town has a website. All values are escaped.
- **One map** (issue #263). The town home and the root map are ONE MapLibre map for the whole visit.
  Different people look after different parts of it (each town belongs to its municipality), but
  it is one map.
  - **The frame.** `FrameMapProvider` (`map/MapFrame.tsx`) sits in `tenant/ContextShell.tsx`,
    above the router, so a town switch does not remount it. It renders the one `HarborMap` (the
    only one that gets the `oneMap` prop) into a portal, created when the first page shows the
    map. `pages/Harbor.tsx` and `pages/Region.tsx` create no map. Each calls
    `useFrameMap(options)` (`map/useFrameMap.ts`), which gives the frame the page's options
    (`FrameMapOptions` in `map/frameStore.ts`: the current town's `data`, `brand`, `focus`,
    `openMooring`, `admin`, `onPick`, `pin`, the inventory clicks; and at the root `start`, `fit`
    and `layers: "none"`) and returns a ref for an empty slot. The page renders the slot where the
    map goes, with its panels after it, so the panels sit over the map as before. The options go
    to the store after every render of the page, with the town of the page. The store tells the
    frame only when an option changed (`sameOptions`; the callbacks have a stable identity), so a
    key in a form does not render the map again. After a town switch the frame renders once
    with the new town and the options of the old page: it uses none of them (`town === slug` in
    `MapFrame`), so the old town's data is never drawn as the new town.
  - **Shown and hidden.** `FrameStore` owns one host `<div>` and moves it: into the slot of the
    page that shows the map, else into the park, a hidden box (`visibility: hidden`, the size of
    the window, `data-testid="map-frame-park"`). On every other page the map stays mounted, parked
    and hidden. When it shows again `HarborMap` calls `map.resize()` (the `oneMap.visible` flag).
    Until a page has shown the map once, the frame creates no map and reads no towns.
  - **The view never jumps.** The start view applies only when the frame creates the map. A town
    switch, or a return to the home from another page, keeps the center, zoom, bearing and pitch.
    Only a new deliberate focus moves the map, once: a link with `?mooring=<id>` or
    `?lng=…&lat=…` followed inside the app (the focus the map was made with is the baseline). The
    root map's `fit` (the active towns) applies once and only when the root page made the map
    (`createdAtRoot` in `MapFrame`); it never applies after the person moved the map.
    One more case moves the map, once for each arrival: a town that the person opened without a
    click on the map (chart search, a link, Back) is shown at its start view when
    its boundary is out of view or the zoom is under 11 (`oneMap.byClick` is false). A click on
    the map never moves it.
  - **A town switch does not flash.** The router, `TenantThemeProvider` and `AuthProvider` mount
    again on a switch. `tenant/townCache.ts` keeps the last `GET /tenant` and `GET /auth/me`
    of each town for the page session. Both providers start from these copies and then read
    again, so the first frame has the page. Before a click on the map changes the address,
    `MapFrame` reads both (`preloadTown`, at most 2 seconds). Another identity (sign-in,
    sign-out) drops every copy of the viewer. The server still decides every permission.
  - **Each town has an owner and a prefix.** Every linked town draws with `t:<slug>:`
    (`useOneMapLayers`), the current town (the URL's town) too. The own town is not unprefixed
    here: a town switch would then have to remove and add its layers. The current town draws at
    full strength. Every other town draws at `OTHER_TOWN_FADE` (0.5). At the root every town draws
    at full strength. The current town's harbor comes from the page (`data`, read as the viewer,
    with the inventory). The other towns come from `useRegionTowns` in the frame
    (`exclude` = the current town; zoom 11 or more, a box that meets the view, six at most, one
    `/map` and one `/inventory/available` read for each town and identity). A page-read harbor
    replaces the public one in place (the sources update).
  - **The switch is a fade.** When the current town changes, `useOneMapLayers` calls
    `setHarborStrength` for the two towns: the old town goes to 0.5 and the new town to 1.
    MapLibre animates it over the paint transition of the style (`TOWN_FADE_MS` = 300 in
    `featureStyles.ts`, set as `transition` in `osmStyle`). No layer is removed or added for it.
    A town stays on the map until another town needs its place (`MAX_DRAWN_TOWNS` = 7), so neither
    town disappears while the data of the new town loads. The new current town gets its rasters
    when its page data arrives. `useTownLayers` sets the towns outline for the new current town
    with `setPaintProperty`; the outline is a data-driven value, so it changes at once and does not
    fade.
  - **The panel and the click order act on the current town.** `useLayerPanel` takes the panel off
    the map when the current town changes and mounts it again when the new town's data arrives.
    The pop-ups, the inventory clicks and placing look only at the current town's layers.
  - **The gentle click** (`whichTown` in `map/regionClick.ts`, pure, tested). A click anywhere
    inside another linked town's boundary (the `towns-fill` layer), or on any of that town's harbor
    layers, calls `onTownClick({ slug, name, path: "/" })`, and the frame answers with
    `switchContext("/<slug>/")`. Nothing else happens: no card, no `?mooring`, no move of the
    camera. A mooring, an inventory dot, water or land makes no difference. A click inside the
    current town's boundary works as before. A current-town feature (a mooring, an inventory dot)
    wins over the boundary of another town, so an overlap never takes a click from the current
    town. At the root, a click on a linked town switches to it on the same map; the person clicks a
    mooring a second time to open its card. Placing a mooring turns the gentle click off.
  - **The landing page over the one map, and `/explore`.** A visitor who is not signed in sees
    `pages/Landing.tsx` at `/` over the one map. `/explore` is the same component with `explore`
    (`Root` in `App.tsx` serves both paths, so the page and the map stay mounted on the
    navigation; a signed-in person gets `Region` at both; in a town `/explore` goes to the town
    home). Landing hands the frame `interactive: false` and `drift: true`; at `/explore` it hands
    `interactive: true` and `drift: false`. The frame passes them to `HarborMap` as `locked` and
    `drift`. `locked` turns off every input handler (`map/mapInput.ts`), the click order, the map
    controls (CSS on `data-map-locked`) and the pointer events of the map region, so the page
    scrolls over it; the attribution stays. Landing also sets `inert` on the map box, so the
    keyboard does not stop on the map. `drift` is `map/useMapDrift.ts`: a linear `easeTo`
    from waypoint to waypoint along the coast (`DRIFT_COAST`), and back. The speed is 0.02 degrees
    a second at zoom 6 and changes with the scale of the map, so the pace over the screen is the
    same at the zoom the visitor left at `/explore`. A `moveend` that is not the end of a leg (a
    resize) continues the same leg. It never changes the zoom. It does not run with `prefers-reduced-motion`, stops with
    `map.stop()` while the tab is hidden (and when `drift` turns off, so the map stays where it
    is), and resumes from the nearest waypoint. The map is not made at the first render:
    Landing shows the slot after `requestIdleCallback` (a 200 ms timer without it), or at once at
    `/explore`. The frame makes the map when the slot attaches. A browser without WebGL makes `new maplibregl.Map` throw; `useBaseMap` catches it, logs it and leaves the map empty, so the landing text still works. `useFrameReady()` turns true when
    the style is loaded, and the map layer fades in then (`landing-map-fade-ms`); until then the
    hero shows `marketing-paper`. The slide of the content is a CSS transition on `.landing-content`
    (`landing-slide-ms`). The page sets `data-motion="reduced"` for reduced motion, and the CSS
    turns the slide and the fade off. The first click on the call to action moves the focus to the
    heading of the map panel; a deep link leaves the focus alone. `explore` is a reserved first
    segment (`tenancy/reserved.go`, `tenant/reserved.ts`) and has a `routeTable` entry. Tests:
    `pages/Landing.map.test.tsx`.
  - **Editors, pickers, thumbs and apply maps** keep their own `HarborMap` and never pass `oneMap`.
    Guards in `map/oneMap.test.ts`: only `MapFrame.tsx` passes `oneMap` and renders the big map;
    `Harbor.tsx`, `Region.tsx` and `Landing.tsx` render no `HarborMap`; the frame is above the router.
- **Loading other towns.** `map/useRegionTowns.ts`: at zoom 11 or more, each linked town whose
  boundary box meets the view loads `/<slug>/api/v1/map` and `/<slug>/api/v1/inventory/available`
  (`clientFor(slug)`), merged with `withInventory`. The cache holds each read for the page
  session, by identity and town, so a new identity reads again. At most six towns are drawn; the
  least recently seen is dropped. Below zoom 11 the list does not change. The list keeps its
  identity while its content is the same, so `HarborMap` does not draw every town again on a
  pan. The frame (`MapFrame`) calls it, with the view from `onViewChange` and the identity that
  the page gives (`me.id`, kept while the sign-in check runs); the list goes to the one map as
  `oneMap.harbors`.
- **A town that fails to load.** A failed `/map` read (an error status or no network) is kept
  as `null` and is not asked again until the page loads again. That town draws no harbor. The
  other towns, the towns layer and the click on the town (to `/<slug>/`) work as before. The
  page shows no message. A failed inventory read gives the harbor without its inventory.

### The records of the Console page

The Console floats over the chart. The page in the Console decides what the chart shows.

- **A List Page publishes its records** with `useChartRecords` (`web/src/nav/chartRecords.tsx`). It passes
  the kind, the words for one record and more records, and the records. Each record names its place: a
  point, a shape, a mooring id or an area id. The Console reads the shape of a mooring or an area from
  `GET /map`. Outside the Console the hook does nothing.
- **The chart draws those records** (`web/src/map/recordMarks.ts`) with their own source and layers. They show
  when a person turned that map layer off, and when `GET /map` does not hold the record, such as an
  archived PATON. The other records of the town fade to 30% and lose their labels (`setContextFade`).
- **The records follow the page.** A View Tab, the search or a filter changes the chart at the same time.
  PATONs, Moorings and Fields and areas show every record that matches (at most 1,000 moorings or areas).
  Vessels, People, Permits, Waitlists and Places show the records on the current page of the list.
- **The camera moves only when it must** (`web/src/nav/chartFrame.ts`). The records must be in the part of the
  chart that the Console and **Map Layers** do not cover, and must not be too small. If they are, the
  camera stays. It checks again when the records change or the Console moves to another position.
- **A click on a record opens its Record Page** in the same position. The chart then shows only that
  record, with a magenta halo, and nothing fades.
- **Left side and Right side keep the page.** An index page with `onChart` shows the same title, buttons,
  View Tabs, search, filters, density, columns and rows as in Half down (`useOwnSidePanel`). A change of the
  query keeps the Console there. `ChartNotes` counts the records that have no location.
- **Visor lists the records of the page** that are in view (`ConsoleInView`). The queue and a page with no
  located records use this list in Left side and Right side too. A page with no located records, such as
  the Logbook, lists the moorings, and the chart shows the whole harbor.
- **Retracted keeps the records** of the page on the chart.
- **List and Map** (`web/src/nav/ListMapSwitch.tsx`) is on each list that has locations: PATONs,
  Moorings, Fields and areas, Vessels, People, Permits, the queue, Waitlists and Places. **Map** moves the
  Console to Left side, and the chart highlights the records of the list. **List** brings the page back to
  Half down. The page has no map of its own, and the page address does not keep the choice. The panel
  says when the chart shows only the first records or one page of the list, and offers **Try again** when
  the records did not load. `IndexPage` shows the switch when it has `onChart`.
- A record that a link opened shows on the chart when it is a mooring, a PATON or an area. A person, a
  vessel, a permit or a place shows when its list opened it.
- `mooringId` on a People hold, and `mooringId` and `mooringFieldId` on a Permits directory item, give the place.
  A record at an inventory unit shows only on the Places list.

### Tideline chart tiles (issues #342 and #391)

- **The archives.** `scripts/chart/build.sh` builds three PMTiles files for New England:
  `protomaps-new-england.pmtiles` (base map vectors), `shoals-new-england.pmtiles` (NOAA
  `DEPARE` shoal tint for `z0–z9`), and `noaa-enc-new-england.pmtiles` (NOAA ENC `DEPARE`,
  `DEPCNT`, `SOUNDG`, `SBDARE`, `DRGARE`, and `SNDWAV` layers for `z10–z14` with raw meter
  attributes and `US6 > US5 > US4` footprint clipping).
- **The endpoint.** `GET /tiles/{file}` and `HEAD /tiles/{file}` (`api/chart_tiles.go`) sit
  outside `/api/v1` and accept only those three file names. The server returns `404` for every
  other name.
- **Depth units and zoom progression.** `web/src/map/basemap.ts` keeps raw meter values in the
  vector tiles and formats contour, sounding, and dredged labels with MapLibre expressions for
  the town `depthUnit` (`ft` by default, or `m`). `useBaseMap` and `HarborMap` pass and update
  `depthUnit`. The style renders `shoals` at `z0–z9`, four soft aqua-to-deep `DEPARE` bands at
  `z10+`, `DEPCNT` contours at `z12+`, `SOUNDG` soundings at `z14+`, `SBDARE` `S/M/R` seabed
  labels at `z15+`, plus `DRGARE` and `SNDWAV`.
- **External hosting.** When `CHART_TILES_BASE_URL` is set, the server returns a `302` redirect
  to `<CHART_TILES_BASE_URL>/{file}` with a 5-minute cache header.
- **Object storage.** When `CHART_TILES_BASE_URL` is empty, the server reads `chart-tiles/{file}`
  from `storage.RangeStore` (`storage/store.go`). The server supports `HEAD`, full `GET`, and
  single HTTP `Range` requests (`206 Partial Content` or `416 Range Not Satisfiable`).
- **Fallback base map.** When the `HEAD /tiles/protomaps-new-england.pmtiles` probe fails or returns a non-OK status, `addBaseMapSelector` enables the Satellite (Esri) layer while keeping the Nautical chart choice active.

### Public chart search and bottom-right controls (issue #343)

- **Search endpoint (`GET /api/v1/chart/search`).** Searches named harbors and visible moorings across all active Authorities inside `store.WithTenantTx`. The query excludes `expired`, `removed`, and `derelict` moorings, omits mooring status when `ownership_visibility` is `fully_hidden`, never returns owner or vessel details, and caps each result list at 8 rows.
- **Chart search bar (`web/src/tideline/ChartSearch.tsx`).** Filters towns locally and queries `/api/v1/chart/search` after a 150 ms pause. Picking a harbor or mooring in the current town flies the map or opens the mooring popup; picking a place in another town switches to `/<slug>/?lng=...&lat=...` or `/<slug>/?mooring=<id>&lng=...&lat=...` through `MapFrame`.
- **Bottom-right chart controls.** `MapFrame` passes `controlsPosition="bottom-right"` to `HarborMap`. `web/src/index.css` stacks zoom, `Recenter`, `3D`, base map, and attribution in that corner. It opens the base map menu upward. It shifts `FeedbackButton` and `FullDepthLegend` left (`right: 3.5rem`). It hides interactive controls when `data-map-locked="true"` or `data-console-full="true"`.
- **Persistent Console chart host (`issue #834`).** `FrameStore` (`frameStore.ts`) adds `attachHost`, `setHostOptions`, `getEffectiveOptions`, `controlsHidden`, `selectedMooringId`, `overlapMooringIds`, `onSelectMooring`, and `onEmptyWaterClick`. `useFrameHost` (`useFrameMap.ts`) keeps one `MapFrame` live across `/` and `/console/*` for Admins and Superusers. Console position shifts never call `map.resize()`, `jumpTo()`, or `fitBounds()`. Selecting a mooring on the chart highlights `moorings-selected` and opens `Visor` from `Retracted`. Empty-water clicks with pointer travel at most 6 px retract `Visor` unless live placement is active. `HarborMap.tsx` passes `curPrefix` to `setMooringCircleOverlaps` so overlapping neighbor circles highlight under `oneMap`. `TownConsoleChartHost`, `recordDraftStore.ts`, `placementValidation.ts`, and `ChartPlacementBar.tsx` manage live water placement and **Move mooring** / **Place on chart** drafts scoped by `townSlug` and record ID.

### Mooring inspections, position checks, depth source, and photos (issues #195, #230, #231)

Migration [`0138_mooring_inspections.up.sql`](../../backend/migrations/0138_mooring_inspections.up.sql), [`queries/inspections.sql`](../../backend/queries/inspections.sql), [`internal/spatial/inspections.go`](../../backend/internal/spatial/inspections.go), and [`internal/api/mooring_inspection_handlers.go`](../../backend/internal/api/mooring_inspection_handlers.go) manage physical evidence on moorings.

- **Inspection rules and cadence.** `harbor_settings` stores `mooring_inspection_interval_months` (default `12`, minimum `1`). Each row in `mooring_inspections` requires a non-future `inspected_at`, a non-blank `inspector_name` (maximum `200` characters), and `result` (`pass`, `needs_work`, or `fail`). An optional `report_document_id` must exist in the same municipality and belong to the actor, owner, or active permit holder. Missing or foreign document IDs return `400 ErrorResponse` on `reportDocumentId` without leaking foreign records.
- **Log inspections.** Select moorings across pages in the desktop list. Open
  `/console/moorings/log-inspections` to review shared values and edit each row.
  Removed moorings appear separately. Confirm up to 200 inspections at a time.
  Cancel restores the selection and filters. After a partial save, only failed
  rows remain in the batch. A retry requires confirmation. The directory loads
  fresh rows and view counts on return. Phones show an open review as cards.
  See `web/src/pages/AdminMoorings.test.tsx` and `web/src/moorings/BulkInspectionsPage.test.tsx`.
- **Inspection API endpoints (`auth.RequireAdmin`).**
  - `GET /api/v1/admin/moorings/{id}/inspections` returns `{ summary, inspections }` (`includeSuperseded=true` includes superseded rows).
  - `POST /api/v1/admin/moorings/{id}/inspections` records a new inspection and returns `{ inspection, summary }`.
  - `POST /api/v1/admin/moorings/{id}/inspections/{inspectionId}/correct` supersedes an active inspection for the same mooring and returns `{ inspection, summary }` (`409` if already superseded).
  - `POST /api/v1/admin/moorings/inspections/bulk` (`auth.RequireAdmin`) and `POST /api/v1/moorings/inspections/bulk` (`auth.RequireAuth`, Town Admins or assigned Mooring Servicers via `ServicerAssignmentChecker` `#44` seam) record inspections across up to `200` selected moorings (`#249`, `GH151-I34`). Without an injected `ServicerAssignmentChecker`, non-admins receive `403`. The request supports shared `defaults` and per-mooring overrides in `items` (plus `clearReportDocumentId`). Inside `WithTenantTx`, each mooring runs in a savepoint so invalid inputs, `removed` moorings, unassigned moorings for a servicer, bad `reportDocumentId` values, or missing or foreign mooring IDs return per-mooring errors without rolling back valid moorings or leaking foreign records. Non-admin servicers can attach only their own `reportDocumentId` documents.
  - Mutations write `admin_audit_log` and `activity_feed` (`mooring.inspection_recorded` and `mooring.inspection_corrected`) inside `WithTenantTx`, using `RealIdentityID`, `RealUserID`, and `RealEmail` for Superuser impersonation safety.
- **Incomplete and corrected inspections.** The server rejects incomplete or future inspection inputs with `400 ErrorResponse`. `GetMooringInspectionSummary` returns `uninspected` with `passed = false` and `overdue = true` when a mooring has no active inspection. `CorrectMooringInspection` inserts a replacement row and sets `superseded_at` and `superseded_by_id` on the prior row inside `WithTenantTx`.
- **Observed position checks.** `harbor_settings.mooring_off_position_tolerance_m` sets the off-position limit in meters (default `10`). `RecordPositionCheck` saves a check in `mooring_position_checks` and calculates the geodesic distance in meters from `moorings.geom`. Recording an observed point never moves `moorings.geom`.
- **Position check API endpoints (`auth.RequireAdmin`, `#231`).**
  - `GET /api/v1/admin/moorings/{id}/position-checks` lists recorded `PositionCheck` rows for one mooring and returns `404` for missing or cross-tenant mooring IDs.
  - `POST /api/v1/admin/moorings/{id}/position-checks` validates `observedGeom` (WGS84 GeoJSON `Point`), non-future `observedAt`, finite non-negative or `null` `accuracyM`, `source` (`gps`, `survey`, `dive`, `manual`, or `other`), bounded `notes` (maximum `4000` characters), and optional same-mooring `inspectionId`.
  - The server computes `distanceM` and `offPosition` in PostGIS geography, keeps `moorings.geom` unchanged, and records `admin_audit_log` and `activity_feed` (`mooring.position_checked`) inside `WithTenantTx` with real-actor attribution during impersonation.
- **Admin-only point adoption.** `AdoptObservedPoint` is limited to Town Admins. Inside `WithTenantTx`, the server runs `ValidateMooringPoint` on the observed point with `exclude_mooring_id` set to the mooring. When the check passes, the server copies `observed_geom` onto `moorings.geom`, marks the check as adopted, and writes rows to `admin_audit_log` and `activity_feed`.
- **Depth source readout.** `GetMooringDepthSummary` reads `DepthAtPoint` as the primary `MLLW` depth alongside optional manual `moorings.measured_depth_m`. The server returns `source` as `survey`, `manual`, or `unknown`, with `verticalDatum = "MLLW"`. The server keeps `depthM` as `nil` when both sources are empty.
- **Mooring photos (migrations `0138`, `0160`, issue `#240`).** `mooring_photos` stores `inspection` and `hardware` photos under forced row-level security.
  - **Upload (`POST /api/v1/admin/moorings/{id}/photos`).** Town Admins upload JPEG, PNG, or WebP photos up to `20 MB` with `kind`, optional `caption`, and optional `inspectionId`. The server builds a `480 px` JPEG thumbnail via `internal/images/`, stores both blobs via `internal/storage/`, and deletes new blobs if the database write fails.
  - **Caption updates (`PATCH /api/v1/admin/moorings/{id}/photos/{photoId}`).** Town Admins update the caption on active photos inside `WithTenantTx`, writing `admin_audit_log` and `mooring.photo_updated`.
  - **Metadata and binary reads.** Town Admins and the current permit holder list active photos (`GET /api/v1/admin/moorings/{id}/photos` and `GET /api/v1/moorings/{id}/photos`) and stream bytes (`GET /api/v1/admin/moorings/{id}/photos/{photoId}/image` and `GET /api/v1/moorings/{id}/photos/{photoId}/image` with `?size=thumb|full`). Image responses send `ETag`, `Cache-Control: private, no-cache`, and `X-Content-Type-Options: nosniff`, and return `304` on matching `If-None-Match` after authorization. Non-holders, former permit holders after revocation or expiration, and other municipalities receive `403` or `404`. Public map endpoints never include mooring photo keys or URLs.
  - **Soft delete and restore.** Deleting a photo (`DELETE /api/v1/admin/moorings/{id}/photos/{photoId}`) sets `removed_at = now()`, keeps stored blobs, and records `mooring.photo_removed`. Town Admins view archived photos with `?archived=true` on the list or image route and restore them with `POST /api/v1/admin/moorings/{id}/photos/{photoId}/restore`, which records `mooring.photo_restored`.

### Private aids to navigation (PATON, issue #131)

Migration [`0147_patons.up.sql`](../../backend/migrations/0147_patons.up.sql), [`queries/patons.sql`](../../backend/queries/patons.sql), and [`internal/spatial/patons.go`](../../backend/internal/spatial/patons.go) manage municipal Private Aids to Navigation under forced row-level security.

- **CG-2554 station records.** `patons` stores the 9 core `CG-2554` fields (`aid_name`, `llnr_or_local_id`, `waterway`, `permitted_point` SRID 4326, `structure_type`, `color_and_daymark`, `characteristic_or_signal`, `seasonal_dates`, and `owner_contact`). `GET /api/v1/map` returns a `patons` FeatureCollection and strips `ownerContact` for non-admin callers.
- **Field checks and photo verification.** `POST /api/v1/admin/patons/{id}/checks` stores an observed GPS point, timestamp, status (`on_station`, `off_station`, `missing`, `damaged`), and notes in `paton_checks`, plus optional photos in `paton_check_photos`. The server computes geodesic `distance_m` from `patons.permitted_point` via `ST_Distance` and never alters `patons.permitted_point`.
- **Audit and live feed.** PATON create, update, delete, restore, check, and photo delete or restore actions write `admin_audit_log` rows and `paton.*` entries in `activity_feed` inside `WithTenantTx`.
- **Soft delete and archives (issue #577, migration [`0162_soft_delete_patons_surveys.up.sql`](../../backend/migrations/0162_soft_delete_patons_surveys.up.sql)).** Deleting a waterfront structure, a PATON, a PATON verification photo, a depth survey, a sonar survey, or a survey display layer sets `removed_at = now()` instead of running a hard SQL delete or deleting stored blobs and raster tiles. Active map feeds, public read handlers, field check photo endpoints, and `GET /api/v1/admin/*` endpoints filter `removed_at IS NULL` and return 404 without mutating archived items. Historical `paton_checks` rows remain intact. Staff view removed records with `GET /admin/structures?archived=true`, `GET /admin/patons?archived=true`, `GET /admin/patons/{id}/photos?archived=true` (and `image?archived=true`), `GET /admin/depth-survey/archived`, `GET /admin/sonar-survey/archived`, and `GET /admin/survey-layers/archived`, and restore them via the matching `/restore` endpoints in the harbor editor and PATON console.
- **Printable report and map UI.** `GET /api/v1/admin/patons/{id}/cg-2554` supplies formatted DMS coordinates and latest station verification for `/console/patons/:id/cg-2554`. `harborLayers.ts` draws `patons-pt` diamond/triangle symbols and `patons-label` with Chart magenta (`#C8197C`) for `off_station`, `missing`, and `damaged` alerts, toggled via the **PATONs** switch in `layerToggles.ts`. `/console/harbor` places and edits PATONs; `/console/patons` and `/console/patons/:id` provide the dock-readable field check workflow.
- **PATON list (`/console/patons`, `AdminPatons.tsx`):** A List Page (`IndexPage` with `localDirectory`). The tabs are All, Needs attention, On station, Unchecked and Archived. The Filter Bar searches the name, the LLNR or local ID and the waterway, and filters by structure. The page address keeps the tab, the search, the filter and the sort.

### Moorings directory and the chart (issues #247, #253, #254)

- **Route (`/console/moorings`):** [AdminMoorings.tsx](../../web/src/pages/AdminMoorings.tsx) mounts inside `RequireAdmin` in [App.tsx](../../web/src/App.tsx), matches `routeTable` in [embed.go](../../backend/internal/webui/embed.go), and registers `/console/moorings` in `adminNavigationLinks` ([admin_navigation.go](../../backend/internal/api/admin_navigation.go)). The **Moorings** link sits in `Manifest` inside [navLinks.ts](../../web/src/nav/navLinks.ts) and highlights for `/console/moorings` and `/console/moorings/:id`.
- **Directory API (`GET /api/v1/admin/moorings/directory`):** Implemented by `ListMooringsDirectory` ([directory_moorings.go](../../backend/internal/api/directory_moorings.go)) and [moorings_directory.sql](../../backend/queries/moorings_directory.sql) inside `WithTenantTx` with forced RLS. It returns paged rows (`25` per page by default), derived `tenure` separated from `physicalState`, inspection state and due timestamps, active position alerts, `useClasses`, and view counts for `all`, `assigned`, `available`, `inspection_due`, and `off_position`. Unpaged `GET /api/v1/admin/moorings` and public `GET /api/v1/map` remain unchanged.
- **Synced map API (`GET /api/v1/admin/moorings/directory/map`):** Reuses the exact same search (`q`), `view`, `field`, `useClass`, `status`, `physicalState`, and `inspection` filter predicates to return GeoJSON features for matching moorings. `cap` defaults to `1000` (maximum `2000`) and reports `total`, `cap`, and `truncated` explicitly.
- **CSV export (`POST /api/v1/admin/moorings/directory/export`, issue #254):** [router.go](../../backend/internal/api/router.go) mounts this route behind `auth.RequireAdmin`. [export_moorings.go](../../backend/internal/api/export_moorings.go) streams moorings through `internal/csv.Serve` and [moorings_export.sql](../../backend/queries/moorings_export.sql) inside `WithTenantTx`. The endpoint accepts `CsvExportRequest` with `selectedIds` or directory filters, views, and sorts. It streams all matching rows without a row limit. It keeps tenure separate from physical state and formats depth in the `depth_unit` of the town. It leaves `anchor` blank until tackle storage lands and rejects unknown columns with `400 ErrorResponse`.
- **Table, filters, preferences, and URL state:** The page uses `IndexPage`, `useIndexUrlState`, the `List | Map` switch (`ListMapSwitch`) in `headerActions`, six default columns (`mooring`, `holder`, `vessel`, `useClass`, `nextInspection`, `status`), three optional columns (`depth`, `ratedCapacity`, `anchor`), and persisted preferences under list key `"moorings"` ([table_preferences.go](../../backend/internal/api/table_preferences.go)).

### Mooring details page (issues #186, #476, #479, #250, #481)

- **Route (`/console/moorings/:id`):** `web/src/moorings/MooringPage.tsx` mounts inside `RequireAdmin` in `web/src/App.tsx`, matches `routeTable` in `backend/internal/webui/embed.go`, and marks **Moorings** active in `web/src/nav/navLinks.ts`.
- **Data and layout:** `MooringPage` reads `GET /api/v1/admin/moorings/{id}` inside Tideline `DetailsLayout` and `FactsBox`. It shows separate `status`, `physicalState`, and inspection `StateGlyph` pills (`Current`, `Needs work`, `Failed`, `Overdue`, `Uninspected`) plus `.tideline-tabular` next inspection due date from `GET /api/v1/admin/moorings/{id}/inspections?includeSuperseded=true`, an availability `StateBanner` with Chart magenta `#C8197C` **Issue a permit** and **Offer** actions for unpermitted moorings, a **Move mooring** action that opens `ChartPlacementBar` on the live `MapFrame` chart, and an inline `physicalState` selector that autosaves to `PUT /api/v1/admin/moorings/{id}` with `SaveStatus` and inline `ErrorResponse` handling. `web/src/moorings/MooringFields.tsx` fetches active definitions from `GET /api/v1/admin/mooring-field-definitions` (`#196`), renders them in `FieldsBox` (`#171`) with `FormShell`, `DynamicField`, `useAutosave`, `SaveStatus`, `Unknown · Add`, preserved `false`/`0` values, inline `ErrorResponse` field mapping via `web/src/lib/formErrors.tsx`, `recordDraftStore.ts` draft persistence, and read-only rendering for `Customer` and `Visitor` views. It shows loading, not-found or forbidden, retry, and ready states at `1440 px` and `390 px`, honors safe `?returnTo=` paths back to **Moorings** (`/console/moorings`) or falls back to `/console/harbor`, and opens `/?lng=<lng>&lat=<lat>` from **Open map**.
- **Photos and Logbook (`#250`):** `web/src/moorings/MooringPhotos.tsx` and `web/src/moorings/uploadMooringPhoto.ts` reuse the shared `web/src/ui/PhotoViewer.tsx` and `web/src/lib/photoUrl.ts` helpers. On `MooringPage`, `FactsBox` displays the latest active mooring photo preview and a Chart magenta (`#C8197C`) **+ Add photos** action for Town Admins on active moorings. Admins upload `inspection` or `hardware` photos, retry partial failures inline, edit captions with `useAutosave`, soft-delete active photos, and restore archived photos. Current permit-holder `Customer` views read active photos without edit controls, and non-holders receive an access denial alert. Photo mutations refresh the scoped `Logbook` (`scope={{ kind: "mooring", id }}`) without duplicate rows.
- **Inspections and Logbook (`#481`):** For Authority Admins, `MooringPage` renders `Logbook` (`scope={{ kind: "mooring", id }}`) with `web/src/moorings/MooringLogbookHistory.tsx` and `web/src/moorings/InspectionForm.tsx`. Clicking Chart magenta `#C8197C` **Log inspection** or **Correct** opens `InspectionForm` inside `FormShell` (never nested inside another `<form>`), preserves draft values in `recordDraftStore.ts` and displays inline `ErrorResponse` retry feedback on failure, and refreshes `FactsBox` and `Logbook` immediately on save. `MooringLogbookHistory` displays active and superseded inspection history with `.tideline-tabular` timestamps and Authority-authorized `/admin/documents/{id}` report links (backed by `DocumentReferencedInTenant` in `backend/queries/documents.sql`).
- **Entry links and harbor editor (`#479`, `#219`):** `web/src/pages/AdminHarbor.tsx` renders a `Details` link for each active mooring, reuses `findOverlappingMooringIds` from `web/src/map/placementValidation.ts`, and includes the `MOORING_PHYSICAL_STATE_LABELS` selector in mooring create and edit panels. Mooring `status` / `tenure` in the harbor edit panel is read-only and omitted from `PUT /api/v1/admin/moorings/{id}` writes. When `admin` is true, `web/src/map/HarborMap.tsx` passes an Authority-scoped `detailsHref` using `currentBasePath` (with optional `mooringReturnTo`) to `mooringPopupHTML` in `web/src/map/harborLayers.ts`; `Customer` and `Visitor` popups omit the link.
- **Derived mooring tenure and tenure history reads (`#219`, `#232`):**
  - `Mooring` records and `/map` features expose read-only derived `tenure` alongside the backward-compatible `status` field while obeying `ownership_visibility`.
  - `PUT /api/v1/admin/moorings/{id}` rejects direct `tenure` or `status` overrides with `400 ErrorResponse { message, field }`. Use `physicalState` for physical gear condition and permit flows for assignment.
  - `GET /api/v1/admin/moorings/{id}/tenures` (`internal/api/mooring_tenures.go`, `queries/mooring_tenure.sql`) returns Authority-scoped `current` and `history` tenure intervals (`MooringTenureHistoryResponse`) with holder, optional permit, and Authority-used single-vessel details (`404` for missing or cross-tenant moorings, `unknown` when a backfill source kind is missing).
- **Per-mooring-field waitlists (issue #4; migration 0172):**
  - `mooring_fields.waitlist_open` defaults to `false`. `Area`, `AreaInput`, and `AreaUpdate` carry `waitlistOpen` on `/admin/mooring-fields` writes and reads, and `GET /api/v1/map` returns `waitlistOpen` on each `mooringFields` feature (plus `waitingCount` for authorized Town Admins).
  - `AdminHarbor.tsx` renders `Waitlist open` and `Waitlist closed` badges in the mooring fields list and lets Town Admins toggle `Field waitlist open` on creation and in the `Editing Mooring field` card.

### Fields and areas directory and the chart (issues #185, #204)

- **Route (`/console/areas`):** [AdminAreas.tsx](../../web/src/pages/AdminAreas.tsx) mounts inside `RequireAdmin` in [App.tsx](../../web/src/App.tsx) and matches `routeTable` in [embed.go](../../backend/internal/webui/embed.go). Area row links open `/console/areas/:kind/:id` with `returnTo` preserved, and editor links open `/console/harbor`.
- **Scope (`#185` D1 `C`):** `GET /api/v1/admin/areas/directory` and `GET /api/v1/admin/areas/directory/map` ([directory_areas.go](../../backend/internal/api/directory_areas.go), [areas_directory.sql](../../backend/queries/areas_directory.sql)) run inside `WithTenantTx` with forced RLS and list `mooring_fields` and `restricted_areas` only. They exclude `harbors` and `permit_types` with `spatial_mode = 'area'`, while keeping existing unpaged endpoints unchanged.
- **Counts, geometry, and nulls:** Mooring fields with geometry compute active mooring totals (`assigned` and `available`) via `ST_Covers` (`0` for empty fields) and per-field waitlist counts (`#4`). Mooring fields without geometry show `"No geometry"` with `null` spatial and mooring counts while still reporting `waitingCount` and `waitlistOpen`. Restricted areas return `null` (`—`) for mooring counts, `waitlistOpen`, and `waitingCount`. Surveyed MLLW `minDepthM` and `maxDepthM` calculate only for paged rows with geometry.
- **Table, filters and preferences:** `AdminAreas` uses `IndexPage`, `useIndexUrlState`, the `List | Map` switch (`ListMapSwitch`) at `1440 px` and `390 px`, saved views (`all`, `mooring_fields`, `restricted`, `archived`), filters (`kind`, `waitlist`, `geometry`), missing-geometry notices, `cap` (`1000` default, `2000` max), and table preferences under list key `"areas"` ([table_preferences.go](../../backend/internal/api/table_preferences.go)).
- **CSV export (`POST /api/v1/admin/areas/directory/export`, [#233](https://github.com/Town-of-Provincetown/pierkeeper/issues/233)):** [router.go](../../backend/internal/api/router.go) mounts this handler inside `auth.RequireAdmin` ([export_areas.go](../../backend/internal/api/export_areas.go), [areas_export.sql](../../backend/queries/areas_export.sql)). It streams matching rows through `csv.Serve` ([export.go](../../backend/internal/csv/export.go)) inside `WithTenantTx` with no row cap. The endpoint accepts `CsvExportRequest` (`selectedIds`, `filters`, `columns`). When `selectedIds` has IDs, the query exports only those town areas (including archived rows) and ignores `q`, `view`, and `criteria`. The column allowlist permits only `area`, `kind`, `moorings`, `waiting`, `rules`, `depthRange`, `notices`, and `geometry`. The server rejects `"actions"` and unknown keys with `400`. `rules` and `notices` remain blank because schema support does not exist yet. `depthRange` uses `harbor_settings.depth_unit` and remains blank without a covering depth survey. The export excludes harbors, area-mode permit types, and holder data. Each export writes one audit row and one Logbook row ([conventions](conventions.md), number 26).

### Area Details adapter (`#223`)

- **Route (`/console/areas/:kind/:id`):** [AreaPage.tsx](../../web/src/areas/AreaPage.tsx) mounts inside `RequireAdmin` in [App.tsx](../../web/src/App.tsx) and matches `routeTable` in [embed.go](../../backend/internal/webui/embed.go). [AdminHarbor.tsx](../../web/src/pages/AdminHarbor.tsx) and [AdminAreas.tsx](../../web/src/pages/AdminAreas.tsx) link mooring fields and restricted areas to `/console/areas/:kind/:id`.
- **Endpoint:** `GET /api/v1/admin/areas/{kind}/{id}/detail` ([directory_areas.go](../../backend/internal/api/directory_areas.go), [areas_directory.sql](../../backend/queries/areas_directory.sql)) validates `kind` (`mooring_field` or `restricted_area`) inside `WithTenantTx`. It returns area metadata, GeoJSON polygon, bounds, surveyed MLLW depth range, `mooringCounts`, covered `moorings` (holder fields only when `status = 'assigned'`, email from `identity_emails`), full-queue ranked field `waitlist` entries (`#4`), and area-scoped `activity`.
- **Tideline layout and actions:** `AreaPage` renders `DetailsLayout`, `StateBannerGroup` (`Archived`, `No map geometry`, or `Mooring placement blocked`), `FactsBox` with embedded `HarborMap` preview, `Area details` (`Rules` and `Notices` show `— · Schema pending`), `Field waitlist`, a `"Message holders in this area"` button to `/console/messages/new`, filterable `Moorings in this field`, and scoped `Logbook` entries using the `area` subject pill in [SubjectPills.tsx](../../web/src/activity/SubjectPills.tsx). Non-Admins see an isolated `403` view pointing to `/`.
