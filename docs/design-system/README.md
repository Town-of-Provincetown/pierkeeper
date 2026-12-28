# PierKeeper design system

Read this file before you change any UI. It says how PierKeeper looks, reads and behaves.

## How to use this folder

- **The code is the source of truth.** This folder copies values from `web/src/ui/`, `web/src/nav/`, `web/src/map/featureStyles.ts` and `web/src/pages/Landing.css`. When the code and this folder differ, the code wins. Then fix this folder.
- **Keep it current.** A change to the look of a shared control (`web/src/ui/`, `web/src/nav/`, `web/src/auth/ui.tsx`, the map colors or the public page) updates this folder in the same change. See convention #12 in `AGENTS.md`.
- **Files:**
  - `README.md` (this file): the rules for words, color, type, spacing, states and icons.
  - `brief.md`: the design brief. It says who the app is for, the principles, and the visual language (Tideline) that new designs follow. This README says how the built app looks today.
  - `information-architecture.md`: the nouns, how they connect, and where each one appears; proposed model with "Actual" notes where the code differs.
  - `tokens.json`: every color, type style, spacing step, radius, shadow and size, each with a note that says where it is used.
  - `components/<Name>/README.md`: when to use each shared control and what the caller provides. Each one names its source file.
- **The app uses Tailwind classes, not these tokens.** Use the token names in this folder to choose and discuss values. In code, use the Tailwind class or the shared control that carries the value.

PierKeeper is municipal software for moorings, permits and payments. Each municipality is a tenant under its own path of one host (`pierkeeper.com/provincetown`), with its own name and brand color. The interface is quiet and plain: slate neutrals, white cards on a `slate-50` ground, one brand color, and small pastel status badges. It must read clearly for municipal staff and residents, not only for engineers.

## Content fundamentals

- **Write in Simplified Technical English.** Short sentences (at most 20 words in a step, 25 in a description). Active voice, simple present tense. One word for one meaning: "vessel" stays "vessel", never "boat" in the same view.
- **Say what happened and what to do next.** A refusal names the field and the reason: "Line 2: 9500-OFF is not an active GL code. Choose another one." Never "Something went wrong" when the server gave a reason.
- **Let the user fix a block where it happens.** When the server refuses an action because of something the user can change, the same view offers that change. Do not send the user to another page first. Example: to remove the program's backup, the confirm step asks for the new backup, and one click does both.
- **Address the reader as "you"; the municipality's staff are "the harbormaster".** "The harbormaster raises this fee when your application is approved." Use "You" for the viewer's own actions in a history.
- **There is no "member".** Use four role words: **Superuser** (PierKeeper staff member), **Admin** (control over an Authority), **Customer** (person with an account who interacts with Authorities), and **Visitor** (non-logged-in user who views data). A place is a "town". Never write "member", "membership", or "Boater" as a role.
- **Buttons say what they do, with the amount.** "Issue permit · collect $40.00", "Put $10.00 on account", "Send to 42 people", "Pay $720.00". Not "Submit" or "OK".
- **Sentence case** for headings, buttons and nav ("Make payment"). The Admin menu retains the exact labels confirmed in issue #133. Section labels in DetailGrid and FormStep are set uppercase by style (`section-label`), but are written in sentence case.
- **Money as `$1,234.56`; dates as "Sep 29, 2026".** Never raw ISO dates or seconds. Never show a GL code to a resident.
- **No emoji** as decoration. The only glyphs in use are `✓` ("Saved ✓", "Paid ✓"), `×` (dismiss), `←`/`→` in links ("← Back", "Open it in the admin view →") and `·` as a separator between facts.

## Visual foundations

### Color

- **`brand` is data, never code.** It comes from the municipality (`tenants.primary_color`) and is set as `--brand` on the root at runtime. Never hardcode a municipality's color in a component. With no municipality the brand is `brand-fallback` (`slate-900`).
- Use `brand` for exactly these: the primary button fill, the active tab text and underline, the selected Segmented choice, the PageShell title, person avatars, and a RecordCard's "Next:" line when the harbormaster must act. Other controls use slate or the navigation palette.
- **Contrast caveat:** white text on the default Provincetown brand (`#0ea5e9`) is 2.8:1 and fails WCAG AA. When a municipality chooses a brand, recommend one at least as dark as `#0369a1`.
- Page ground is `slate-50`; surfaces (cards, inputs, the admin sidebar) are `white` with a `border-default` hairline.
- Text: `slate-900` for values and headings, `slate-700` for labels and body, `slate-500` for secondary text, `slate-400` for small labels and back links. `slate-400` on white is 2.6:1 and fails AA; it is exact from the source, so do not use it for anything a person must read to act.
- **The areas use distinct shells.** The resident banner uses `OceanBar` on non-chart pages (`bg-tideline-paper` on Customer glass task sheets) and Clear glass (`tideline-glass-place`) on `/` and `/explore`. For Admins and Superusers, `ConsoleTopPill` (`data-console-pill="true"`) stays mounted as one Clear glass pill across `/` and `/console/*`. `ConsoleGrip` (`button[data-console-grip="true"]`) sits below that pill. The Console (`/console/*` and legacy `/admin/*`) uses a 5-position Tideline Depth 3 overlay. The positions are `Retracted`, `Visor`, `Half down`, `Full down`, and `Left side`. The Console floats over the live full-viewport chart without a static `ChartBackdrop`. Click the **Console** grip, drag it, use the **Console position** menu, or press `Esc` to move the Console. The Console side menu colors its section headings by intent: `admin-section-work` (Helm Station), `admin-section-setup` (Engine Room and Manifest), `admin-section-platform`. An admin always knows whether they act for themselves or for the municipality.
- **Email** has one design: `backend/internal/email` (`email.Render`), a 600px table layout with inline styles, the brand color and one button. Every email uses it; a guard test enforces this. `Message.Unsubscribe` adds an "Unsubscribe" link to the footer (the tracker emails).
- **Status badges** are a 100-tint ground with 800 text (`amber-100`/`amber-800` money due or under review, `green-100`/`green-800` active, granted, paid, `red-100`/`red-700` rejected or revoked, `violet-100` waitlisted, `emerald-100` offered, `sky-100` proposed, `blue-100` approved, `slate-100` neutral). Every badge carries a word, so color is never the only signal. Compliance pages (`web/src/compliance/`) use Tideline surfaces (`.tideline-surface`, `.tideline-type`), `Paper` cards, `Geist Mono` dates and identifiers, Chart magenta (`#C8197C`) for primary actions, and `StateGlyph` shape-plus-word pills (`Late`, `Not done`, `Due soon`, `OK`, `Action needed`, `Terms in place`, `Passed`, `Complete`, `Drill`, `Incident`, `Needs review`, `Reviewed` in `compliance/shared.tsx`). Tracker pages (`web/src/tracker/`, `docs/designs/tracker/`) use the Tideline look inside `PageShell` (keeping `PageShell` and other console pages unchanged until `#349`). Each tracker page wraps its workspace in `.tideline-surface` (`#EDF0EF` Fog ground, `#0D1B1E` Abyss ink) and `.tideline-type`, with `Paper` (`#FBFCFB`) cards, `Line` (`#D9E0E0`) hairlines, and `Deep` (`#F6F9F9`) board columns. Item numbers, area names, GitHub links, pull request branches, and API key tokens use `.tideline-mono`; counts and timestamps use `.tideline-tabular`. Every tracker badge in `tracker/shared.tsx` pairs a Tideline `StateGlyph` or SVG shape with its visible word: `In review`, `P1`, stale age limits, one-time API key notices, and primary action buttons use Chart magenta (`#C8197C`), while all other badges and secondary buttons stay on `Paper`, `Fog`, `Shoal`, and `Abyss`/`Slate` ink. `TrackerUnsubscribe` uses Tideline `AuthShell` and `Notice`. The tracker header has a GitHub sync indicator (`tracker/GitHubPanel.tsx`): a `Paper` pill with a glyph and a word, a filled abyss dot when synced, a magenta ring when a person must sync, and a dashed ring when sync is off. `PageShell` takes `actions` to put such a control at the top right of the title. The tracker board (`tracker/TrackerList.tsx`) keeps each of its five columns at least 15rem wide on every screen. When the columns do not fit, the board scrolls sideways. The columns never stack and never get narrower than 15rem. A pull request label wraps cleanly inside narrow cards and shortens long branch names with an ellipsis. `TrackerList.tsx` also renders a compact Tideline summary strip above the `List | Board` views, with `P1` launch progress and stale column rings in Chart magenta (`#C8197C`). The **Progress** page (`tracker/TrackerProgress.tsx`, `/console/tracker/progress`) uses Tideline surfaces, tabular numerals, shape plus color, no emoji, and Chart magenta only for items or columns past an age limit.
- **Counts** on nav links are `red-600` with white bold text, a full pill. Nothing shows for 0; over 999 reads "999+".
- **Map colors and shapes live once** (`web/src/map/featureStyles.ts`): mooring status markers (`MOORING_STATUS_COLORS` and `MOORING_STATUS_MARKERS` — open green ring for `available`, filled dots for `applied_for`/`assigned`, rings for `inactive`/`expired`, small ring for `removed`, and dark red-brown dot with red stroke for `derelict`; all visible on visitor and admin maps), PATON status markers (`PATON_STATUS_MARKERS` — diamond and triangle symbols distinct from circular moorings, using Chart magenta `#C8197C` for `off_station`, `missing`, and `damaged` alerts and Tideline Abyss/Slate for `on_station`/`unchecked`), spot polygons (`SPOT_POLYGON_COLORS`: `#16a34a` green when open, `#2563eb` blue when taken), `permit-area` (`#7c3aed` violet), `map-restricted`, `map-mooring-field` (dashed), `map-eelgrass`, and the 6-stop depth ramp `depth-1` (shallow, red) to `depth-6` (deep, indigo) with an `intertidal` crosshatch. The map legend, the popup pill and the dots read from the same values.
- **The towns on the map of the region** (`TOWN_STYLES` in `featureStyles.ts`): a town that uses PierKeeper is filled with its own brand color and outlined in it at 2 px (`map-town-linked`). The fill is 25% to zoom 10 and fades to 6% at zoom 12, where the town's harbor draws, so the tint does not hide its approved waters. Every other town has a 0.75 px `map-town-line` (`slate-400`) and a `slate-500` fill at 1%, which the eye does not see but which takes clicks. The pointer shows only over a town that uses PierKeeper. The card of another town says "This town does not use PierKeeper yet." and links to the town's website.
- **Another town on a town's own map** (`OTHER_TOWN_FADE` = 0.5 in `featureStyles.ts`): the harbor of every other town in view draws at half the opacity of the own harbor, for fills, lines, circles, labels and halos. The own harbor is full strength, so it reads brighter. The outline of the current town is 3 px and opaque in its brand color (`map-town-current`). The outlines of the other towns are 1.5 px at 50%. No town tint covers the water. The pointer shows over a faded feature that opens its town. **A switch of town is a fade** (`TOWN_FADE_MS` = 300 in `featureStyles.ts`, the paint transition of the map style): the old town goes to `OTHER_TOWN_FADE` and the new town to full strength, with no layer removed and no move of the camera. A click anywhere inside another linked town does only this (the gentle click). The town outline (3 px for the current town) changes at once; it does not fade. At the root every town is full strength.
- **The public page** (the logged-out apex) has its own small palette: `marketing-ink` on `marketing-paper`, `marketing-muted`, and `marketing-accent` for one italic serif word. Do not use it inside the app.
- **The public page over the map** (issue #263): for a visitor who is not signed in, the one map of the towns fills the screen behind the landing page. The wordmark and navigation share a frosted panel. The hero copy and desktop side caption use the same surface (`marketing-veil`, blur 8px) to keep text legible over satellite imagery. The map drifts slowly along the coast (`landing-drift-speed`; it stops with reduced motion and while the tab is hidden) and nobody can use it: no pan, zoom or click, and the page scrolls over it. The first call to action is "Explore the harbors" (`landing-button`, links to `/explore`). The chart continues behind the “Inside PierKeeper” panel. The solid `marketing-paper` background begins at the services section below it. Until the map is ready the hero shows `marketing-paper`; then the map fades in (`landing-map-fade-ms`). On a click, the content slides left and fades (`landing-slide-ms`, with reduced motion at once), and the same map becomes the page. A small white panel (like the panel of the root map) says "Zoom in on a colored town to see its harbor. Click a town to open it." and links to "About PierKeeper" and "Sign in". The hero shows its own "Map data © OpenStreetMap contributors" line, because the map attribution lies under the solid sections.

#### Tideline (scoped foundation)

New pages that follow the Tideline direction (`brief.md`, section 4) opt in through `web/src/tideline/tideline.css` and `web/src/tideline/tokens.ts`. Built pages keep the legacy colors until they migrate.

- **Colors (`@theme` `--color-tideline-*`):** `abyss` (`#0D1B1E`), `magenta` (`#C8197C`), `magenta-hover` (`#A8146A`), `slate` (`#3F5157`), `muted` (`#5F7075`), `paper` (`#FBFCFB`), `fog` (`#EDF0EF`), `line` (`#D9E0E0`), `shoal` (`#D2E4EB`), `deep` (`#F6F9F9`), and `land` (`#E8EAE4`).
- **Scoped ground:** `.tideline-surface` sets the `#EDF0EF` ground and `#0D1B1E` ink without changing `body`.
- **Glass materials:**
  - `.tideline-glass-place` (depth 1 Clear glass): `rgba(251, 252, 251, 0.66)`, `blur(26px) saturate(1.7)`, and `1px solid rgba(217, 224, 224, 0.85)`.
  - `.tideline-glass-task` and `.tideline-veil-task` (depth 2 Frosted glass): `rgba(251, 252, 251, 0.86)` panel with `blur(10px)` and `1px solid #D9E0E0` over a `rgba(237, 240, 239, 0.34)` chart veil.
  - `.tideline-glass-desk` and `.tideline-veil-desk` (depth 3 Frozen): `rgba(251, 252, 251, 0.92)` panel with `blur(26px)` and `1px solid #D9E0E0` over a `rgba(251, 252, 251, 0.45)` (`blur(14px) saturate(0.85)`) chart veil.
- **Accessibility fallbacks:** Unsupported `backdrop-filter` environments use solid `rgba(251, 252, 251, 0.96)` panels. `prefers-reduced-transparency: reduce` switches to solid `#FBFCFB` panels and `#EDF0EF` veils. `prefers-reduced-motion: reduce` disables transitions and animations inside `.tideline-*` classes.
- **Console V2 shell (`#834`):** `AppLayout`, `ConsoleTopPill`, `ConsoleGrip`, `consoleState.tsx`, and `AdminNav` keep one `MapFrame` mounted across `/` and `/console/*`. The Console snaps between `Retracted`, `Visor`, `Half down`, `Full down`, `Left side`, and `Right side` (#843). `Left side` and `Right side` each use 40% of the width from 768 px. `ConsolePositionButtons` in the right column of `ConsoleTopPill` move the Console with one click from 1024 px. The Console tab (`ConsoleGrip`, Abyss pill) has no menu. A click opens or retracts the Console. A drag moves the tab and the top panel with the pointer and shows the target in a magenta outline. From 1024 px the retracted tab sits in the empty middle column of `ConsoleTopPill`. Page actions stay in the left column. `Half down` and `Full down` show `AdminSidebar` as a column in the panel from 768 px. In every other position, the menu button in `ConsoleTopPill` opens the same `AdminSidebar` as a drawer (`data-admin-menu-drawer`). The drawer slides out from the left edge, or from the right edge in `Right side`. Escape or a new position closes it. Clicking a mooring on the chart opens it in `Visor` from `Retracted` or swaps the active record in place. Tapping empty water retracts `Visor` and clears selection unless placement is active. Clicking the `Breadcrumb` parent link moves `Visor`, `Left side` and `Right side` to `Half down`. `DetailsLayout` renders compact single-record views in `Visor`, `Left side` and `Right side` without `AdminSidebar`. No position is ever disabled (#843). An index page with locations (`IndexPage` with `onChart`) keeps its controls and rows in `Left side` and `Right side`. In `Visor`, and on every other page without a selected record, the compact positions show `ConsoleInView`: the records of the page that the chart shows beside the panel (`useFrameView`), with status chips that count and filter them, a text filter, and a link to the whole list, such as **All PATONs**. A page with no located records lists the moorings. The chart shows the records of the page in every position, at full strength with a label, and fades the other records (`docs/architecture/maps.md`, "The records of the Console page"). The status chips hide in `Visor` below 768 px. `Visor` shows the list as one row of cards. A row opens the record in the same position. A record in a compact position shows **← In view on the chart** to return to the list. The page under the list stays mounted and hidden. `recordDraftStore.ts` keeps unsaved form and placement drafts isolated per town and per record. `ChartPlacementBar` (`data-chart-placement-bar="true"`) floats over the chart with `Confirm` and `Cancel` during live placement. Mobile `AdminSidebar` and `AccountMenu` panels use opaque `bg-tideline-paper` instead of nested glass. `AppLayout` keeps `--env-banner-h` and `--impersonation-bar-h` offsets and `print:hidden` chrome for CG-2554. See `docs/designs/console/README.md`.
- **Public chart overlays and towns:** `ConsoleTopPill` or `ResidentBar` floats as a Clear glass bar (`tideline-glass-place`, 12 px inset) on `/`, `/explore`, and `/<slug>/`. It holds `ChartSearch`. `MapFrame` mounts zoom, `Recenter`, `3D`, and base map controls in the bottom-right corner (`data-controls-position="bottom-right"`). The base map menu opens upward. `FeedbackButton` and `FullDepthLegend` shift left (`right: 3.5rem`) to clear the bottom-right control column. `Full down` (`data-console-full="true"`) hides interactive chart controls and `FeedbackButton` while keeping attribution visible. `ChartControls` omits the overview box, region chips, and `/towns` link, and renders only the towns load-error alert and `bottomLeftSlot`. `TownSheet` sits on the left on wide screens (`md:top-20 md:left-3 md:max-h-[calc(100%-9.75rem)]`). It shifts below `ConsoleGrip` when `[data-console-shell="true"]` is active. It uses a bounded `flex flex-col` container with an `overflow-y-auto` body. It clears the bottom-right controls and bottom-left pills while keeping its header and close button visible. Public Harbor overlays (`Apply` card, `TownSheet`, mooring legend, and `ChartControls`) hide while the Console is open. Its sticky header shows the town kicker, the Authority heading, named harbors, and the season. For customer towns, its scrollable body shows the harbor overview, live `Moorings`, `Open`, and `Waitlist` counts, `Request a mooring`, `Show the moorings`, and **Manage `<Authority>`** for that town's Admins and Superusers, without fetching researched facts. On narrow viewports, an active `TownSheet` shows `Harbormaster on VHF Ch …` below `"Show the moorings"`, and `TownSheet` and `DepthReadout` call `useBottomSheetObstacle` so the Feedback button clears them. For non-customer towns, `TownSheet` shows an inline loading state while facts load, an inline error with **Try again** on failure, or grouped approved public facts (`Moorings`, `Slips`, `Transient`, `Launch ramp`, `Office`, `Links`, omitting empty groups) with `"From the town's website, checked <date>"`, rate summaries in `.tideline-tabular`, `tel:` phone links, `mailto:` email links, VHF channels in `.tideline-mono`, and external links (`target="_blank" rel="noopener noreferrer"`). When no approved public facts exist, it shows `"This harbor is listed on the chart and does not run on PierKeeper yet."`, a compact `Public facts` list (from `U.S. Census Bureau`, `Chart boundary`, `NOAA ENC`, and `Town directory`), a **Visit town website** link when not already shown in researched links, and an inline autosaved **Town website** field for Superusers. `DepthReadout` sits below the floating bar (`top: 5rem`) on wide screens. It clears `ConsoleGrip` below `Retracted`, `Visor`, and `Half down`, sits right of `Left side`, or sits left of `Right side`. `Right side` also moves the chart controls, legend and `FeedbackButton` left of the panel. On narrow viewports, `DepthReadout` clears `FeedbackButton`, hides during `Left side` and `Right side`, and `FullDepthLegend` sits at `bottom-32`. `useTownLayers` draws quiet town boundary outlines with a hover glow and magenta selection highlight, with no chart legend. `Region` places **Show hidden towns** in `bottomLeftSlot`, and `Landing` places **About PierKeeper** in `bottomLeftSlot`.
- **Tideline NOAA chart layers (`web/src/map/basemap.ts`):** The chart uses a quiet zoom progression and shows depths in the town unit (`ft` by default, or `m`).
  - **Shoals (`z0–z9`):** `shoals-new-england.pmtiles` fills shallow water in `Shoal` (`#D2E4EB`).
  - **Depth bands (`DEPARE`, `z10+`):** Four soft aqua-to-deep tints fill `0–2 m` (`#D2E4EB`), `2–5 m` (`#DFECF1`), `5–10 m` (`#ECF4F6`), and deeper (`#F6F9F9`).
  - **Depth contours (`DEPCNT`, `z12+`):** Thin `Muted` (`#5F7075`) lines at 45% opacity carry `Slate` (`#3F5157`) depth labels with a `Deep` (`#F6F9F9`) halo.
  - **Soundings (`SOUNDG`, `z14+`):** Compact depth numbers draw in `Slate` (`#3F5157`) at 85% opacity with a `Deep` halo.
  - **Seabed type (`SBDARE`, `z15+`):** Short bottom letters (`S` sand, `M` mud, `R` rock) draw in `Muted` (`#5F7075`) with a `Deep` halo.
  - **Dredged areas (`DRGARE`, `z10+`):** Maintained channels fill in pale aqua (`#E7F0F3` at 45% opacity), outline in dashed `Muted` lines (`z12+`), and label maintained depth (`z13+`).
  - **Sand waves (`SNDWAV`, `z12+`):** Dashed sea-slate lines (`#7E959C` at 55% opacity) mark sand wave features.
  - **Attribution:** NOAA layers display `"NOAA ENC"`.
- **Catalog layers (`web/src/map/catalogLayers.ts`):** Colors, legends and names come from the data catalog, not from PierKeeper. The **Map layers** panel lists them below the harbor rows, under the name of the catalog, with the same checkbox rows. The panel scrolls and ends above the bottom-right map controls. The "At the pointer" and "At the pin" readout sits below the depth readout.
- **Chart search list:** Focusing or clicking the empty `ChartSearch` input opens a scrollable listbox on an opaque Tideline paper surface (`bg-tideline-paper`, `border-tideline-line`) rather than nested `tideline-glass-place`, so harbor cards, `DepthReadout`, and map controls never bleed through. Signed-in users see **Your towns** first for towns where they hold an Admin role or Customer activity. Rows with an Admin role show an **Admin** pill. Remaining active towns appear under **Active on PierKeeper**. Visitors see only **Active on PierKeeper**. When both groups are empty, the listbox shows `"No active harbors yet."`. Typing text filters towns locally and queries `GET /api/v1/chart/search` to show **Towns**, **Harbors**, and **Moorings** groups. Picking a harbor or mooring opens that town at the harbor coordinates or mooring card. For a signed-in person, `ChartSearch` (`records`) is the one search box in the top bar over the chart (#843). It also queries `GET /api/v1/search` and adds **People**, **Vessels**, **Mooring records**, **Slips**, and **Permits** groups below the chart groups, with the same rows and quick actions as `UniversalSearch`. `Cmd/Ctrl+K` moves focus to the box. The first Escape closes the list only.
- **Universal search (`web/src/nav/UniversalSearch.tsx`):** Signed-in users open `UniversalSearch` via `Cmd/Ctrl+K` or the top search pill in `ResidentBar` on pages with no chart. The bar over the chart has no pill: its one `ChartSearch` box finds records too (#843). Both use `web/src/nav/recordSearch.tsx` for the query, the groups and the rows. It opens a Depth 2 Frosted glass modal dialog (`tideline-surface`, `tideline-type`, `tideline-veil-task`) on a `Paper` (`#FBFCFB`) panel with `Line` (`#D9E0E0`) borders. Typing queries `GET /api/v1/search` and shows role-scoped results grouped under **People**, **Vessels**, **Moorings**, **Slips**, and **Permits**. Person rows show authorized contacts and a sub-line emergency contact `tel:` chip. Each row provides direct record navigation and one Chart magenta (`#C8197C`) quick-action button.
- **Tracker pages (`docs/designs/tracker/`):** All five tracker pages (`TrackerList`, `TrackerNew`, `TrackerItemPage`, `TrackerApiKeys`, `TrackerUnsubscribe`) and `TrackerProgress` follow Tideline colors, `Geist`/`Geist Mono` typography, shape-first `StateGlyph` badges, and Chart magenta (`#C8197C`) only where a person must act.
- **PATON management (`web/src/patons/`, `web/src/pages/AdminHarbor.tsx`):** `/console/patons`, `/console/patons/:id`, and `/console/patons/:id/cg-2554` use `.tideline-surface` and `.tideline-type`, `Geist Mono` for LLNR IDs and coordinates, shape-plus-color `PatonStatusBadge` pills, Chart magenta (`#C8197C`) for `off_station`/`missing`/`damaged` alerts and primary actions, 44 px+ dock-readable controls at 390 px, and `print:hidden` navigation chrome for clean CG-2554 printing. The PATON placement and editing panels on `/console/harbor` use `.tideline-glass-place`.
- **Shared sortable table (`web/src/ui/SortableTable.tsx`):** Long lists use Tideline colors (`Paper`, `Deep`, `Fog`, `Line`, `Abyss`, and Chart magenta `#C8197C` for active tabs, sort indicators, and `Done`), `tideline-tabular` for numeric and date cells, single-line cell discipline (`whitespace-nowrap`), sticky header and primary column, `Comfortable`/`Compact` density persisted in `localStorage`, saved-view tabs, search and filters, an accessible desktop `Columns` chooser, optional desktop row selection and bulk status bar, and stacked cards below `768 px` (`390 px`). See `docs/design-system/components/SortableTable/README.md`.
- **List Page (`web/src/ui/IndexPage.tsx`):** Every list of records uses this one page: the title, the main action, the View Tabs with counts, the full Filter Bar, the table and the pages. A phone shows cards. Every list gets the full Filter Bar, also a short list. Do not make a second list layout.
  - **Filter Bar:** the search, one or more `FilterSelect` drop-downs, and the display controls. When the server returns the whole list, `localDirectory` (`web/src/lib/localDirectory.ts`) does the search, the filters, the counts, the sort and the pages.
  - **Export (`exportCsv`):** the Export button is before the main action. It opens the column chooser (`ExportDialog`) with the columns that the list shows. A list with selection also has **Export selected**. A phone has no export. The notice of a running export (`ExportProvider`) sits at the bottom left on every page. It shows **Retry** after a failure.
  - **Display mode (`DisplayModeSwitch`):** List is always present and is the default. Add **Kanban** (`KanbanBoard`) only when the record has a status whose values exclude one another and follow one another, such as Draft and then Filed. Add **Cards** only where a photo helps. Add **Map** only for records with a position.
- **Schema page (`web/src/schema/SchemaPage.tsx`):** `/console/schema` shows how the parts of PierKeeper work together. A script draws it from the database schema (`web/schema-map/`, `docs/architecture/conventions.md` #2). Boxes use `Deep` with `Muted` borders, and the selected box uses `Shoal` with an `Abyss` border. The selected box keeps its lines and its neighbors strong and fades the rest. Its meaning, its links and its connections show below. A narrow Console and a phone show the same parts as a list. Each box shows how many records the authority in the address has, from `GET /admin/schema/counts`, and shows examples when the numbers are not there. Superusers also have `/console/platform/schema` (Platform, "Schema"): the same page with the records of all authorities together, and the parts that only Superusers have (Compliance, Research, Tracker item). The page shows only what is built now.
- **Console Authorities pages (`web/src/pages/Municipalities.tsx`, `web/src/pages/Municipality.tsx`, `web/src/pages/MunicipalityTown.tsx`, `web/src/pages/AuthorityCompare.tsx`, `web/src/authorities/`):** `/console/authorities`, `/console/authorities/compare`, `/console/authorities/:slug`, and `/console/authorities/:slug/research` wrap `PageShell` (`max-w-full` on `actions`) in `.tideline-surface` and `.tideline-type` inside the hovering Console shell (`#349`), using `Paper` (`#FBFCFB`) cards, `Deep` (`#F6F9F9`) rails and headers, `Line` (`#D9E0E0`) hairlines, `Geist Mono` for slugs, GEOIDs, source domains, and audit payloads, `tideline-tabular` for rates and dates, `StateGlyph` badges for active, research, and source states, and Chart magenta (`#C8197C`) only for primary actions and action-needed states. See `docs/designs/console/README.md`.
- **Customer pages (`docs/designs/resident-pages/README.md`):** `/account`, `/account/*`, `/applications`, `/permits/:key`, and `/invoices/:id` render inside a Tideline Depth 2 Glass Task sheet (`data-resident-sheet="1"`) over `ChartBackdrop` (`data-resident-veil="1"`) with fine desktop margins, zero mobile margins, swipe-to-chart dismissal, a Paper `ResidentBar`, `Paper` cards on `Fog`, `StateGlyph` badges, and Chart magenta (`#C8197C`) only where the Customer must act.
- **Administrator's Desk (`docs/designs/desk/README.md`, `web/src/pages/AdminDesk.tsx`):** `/console/desk` renders `"Needs you · N"` inside the Depth 3 hovering Console sheet, aggregating applications, unread messages/vessel threads, PATON alerts, and overdue invoices with inline history next to each action and a one-click **Return to live chart** button.
- **Mooring details (`web/src/moorings/MooringPage.tsx`, `web/src/moorings/MooringFields.tsx`, `web/src/moorings/MooringPhotos.tsx`, `web/src/moorings/InspectionForm.tsx`, `web/src/moorings/MooringLogbookHistory.tsx`, `web/src/moorings/PositionCheckForm.tsx`):** `/console/moorings/:id` renders inside Tideline `DetailsLayout` (`.tideline-surface` and `.tideline-type`). `FactsBox` shows the lead photo (`MooringPhotos`), the mooring label in `.tideline-mono`, coordinates, reserved radius, next inspection due date, and latest observed offset in `.tideline-tabular`, and separate `status`, `physicalState`, inspection (`Current`, `Needs work`, `Failed`, `Overdue`, `Uninspected`), and position-check (`On position`, `Off position`, `Position: Unchecked`) pills with `StateGlyph` plus text. Unpermitted moorings show an availability `StateBanner` with Chart magenta (`#C8197C`) **Issue a permit** and **Offer** actions. Column A holds `Mooring details` and `MooringFields` (`FieldsBox` with `Unknown · Add`, `FormShell`, `DynamicField`, `useAutosave`, `SaveStatus`, and inline `ErrorResponse` field errors). Column B holds `MooringPhotos`, **Position checks** (with a Chart magenta **Record position check** button opening an inline `tideline-glass-task` `FormShell` panel with `Geist Mono` coordinates, nullable `accuracyM`, and inline error recovery, plus `HarborMap` with a toggleable observed-point marker layer that never alters `moorings.geom`), and the mooring-scoped `Logbook` (`MooringLogbookHistory` with inline `InspectionForm` and `mooring.position_checked` entries formatted in `.tideline-tabular` in the Authority's unit). Admins click **Move mooring** in `FactsBox` to start a placement draft on the live `MapFrame` chart. Both `MooringFields` and `InspectionForm` keep unsaved drafts in `recordDraftStore.ts` across position switches and record changes. `Customer` and `Visitor` views omit Admin edit, inspection, position-check, and Logbook controls. The primary **Open map** action uses Chart magenta (`#C8197C`).
- **Person details (`docs/designs/person-details/README.md`, `web/src/people/PersonPage.tsx`):** `/console/users/:id` and `/account` render inside Tideline `DetailsLayout` with `StateBannerGroup`, `FactsBox`, `DocumentsBox` (`web/src/tideline/DocumentsBox.tsx`), `PermitsBox` (`web/src/tideline/PermitsBox.tsx`), `VesselsBox` (`web/src/tideline/VesselsBox.tsx`), and a `Seen as …` permission footer (no auditor role). On `390 px` screens, `PersonPage` shows a sticky summary bar, a top **Needs attention** card, `44 px` touch targets (`Call`, `Message`, and primary actions in Chart magenta `#C8197C`), and `Overview`, `Logbook` (or `Messages`), and `Details` tabs. Child cards under `web/src/people/` use Tideline ink, `StateGlyph`, `useAutosave` with `SaveStatus`, and inline `ErrorResponse` messages, and the person `Logbook` adds `All`, `Messages`, `Permits`, and `Payments` tabs. `DocumentsBox` lists deduplicated authorized files with source labels, `StateGlyph` states (`held`, `lapses_soon` in `#C8197C`, or `open`), `.tideline-mono` policy and permit identifiers, `.tideline-tabular` sizes and dates, and inline **Retry** on errors. Both `PersonPage` and `VesselPage` mount the shared Tideline `PermitsBox` (`Permits & waitlists`) using `DetailsCard`, `RecordCard`, `StateGlyph`, `.tideline-mono`, `.tideline-tabular`, Chart magenta (`#C8197C`) for actionable records and `+ Issue a permit`, and inline loading, empty, missing-owner, and retry states. `VesselsBox` and `VesselCard` render verified `Manager` and `Associate` role badges (never `Owner`), `Tender to <Parent>` badges, `.tideline-mono` registration numbers, `.tideline-tabular` dates and lengths, and `FormShell` tender-link pickers in Chart magenta (`#C8197C`) for admins.
- **Permit details (`docs/designs/permit-details/README.md`, `web/src/record/PermitRecord.tsx`):** `/console/permits/:key`, `/console/applications/:id`, and `/permits/:key` render inside Tideline `DetailsLayout` with `StateBannerGroup`, full-width `FactsBox` (permit number or application reference in `.tideline-mono`, `StateGlyph` status/conditional/payment/renewal badges, holder/vessel/location links, and `LocationMap` mini-preview), a 1/3 left column (`FieldsBox` keeping `false` as `No`, `0` as `0`, and absent values as `Unknown`, `RecordConditions`, `ApplicantCard` / `VesselCard` for Admin or `InsuranceSection` / `ReviewYourInfo` for Customer), and a 2/3 right column (`AdminReview` + `RecordPermitPanel` for Admin, or `OutstandingRequirements` + `RenewPanel` + `RecordCost` for Customer, followed by `RecordHistory` with `#211` `SubjectPills`, `ThreadComposer`, and `EmailStatusTimeline`). Inside the Console, `AdminReview` hides its embedded map, adds a **Place on chart** button that uses `ChartPlacementBar`, and keeps unsaved review inputs in `recordDraftStore.ts`. On `390 px` phones, `FactsBox` sits first above the stacked left and right columns with `44 px` (`min-h-11`) touch targets and zero nested `<form>` elements.

### Type

- Legacy pages use the system sans stack (`sans`, Tailwind's default). The map labels use self-hosted Noto Sans glyph ranges (PBF), which are not a CSS font.
- Tideline pages opt in to self-hosted variable web fonts in `web/src/tideline/fonts.css` (`Geist` via `.tideline-type` and `Geist Mono` via `.tideline-mono`, licensed under SIL OFL 1.1).
- The `.tideline-type` class sets `13.5px` body text on a `1.45` line height. The `.tideline-tabular` class sets `tabular-nums` for money amounts and dates.
- Default size is `body` (14px/20px). Page titles are `page-title` (24px bold, brand color). Facts use `detail-label` above a `body-strong` value.
- Use `tabular-nums` for money columns and fee lines.
- The public page sets `hero` in `marketing` (Inter, with system fallback) and one accent word in `hero-accent` (Georgia italic).

### Spacing and layout

- A 4px scale (`space-1` … `space-12`). Buttons pad `space-2` × `space-4` (small: `space-1` × `space-2.5`). Cards pad `space-4` (RecordCard) or `space-5` (DetailGrid, FormStep). Pages pad `space-6`.
- Content sits in one centered column, `content-width` (672px) by default, `content-width-wide` (768px) for wide forms. Bars are `bar-height` (56px). The admin side menu is `sidebar-width` (240px) and becomes a drawer on a phone.
- The map page fills the space under the bar. Maps have no page padding.

### Vessel details

The vessel page uses the shared Tideline Details shell (`DetailsLayout`, `FactsBox`, `StateBanner` in `web/src/tideline/`), with a full-width `FactsBox` header and persistent state banners above it.
Facts sit in the left third column and history sits in the right two-thirds column from the large breakpoint (`1440 px`), with no `Arrange boxes` control.
Below that breakpoint (`390 px`), the left column stacks above the right column in reading order. Both columns allow long values to wrap.
The header stacks its photo and facts on phones. Add photos sits below the photo at the same width.
The owner's camera action sits inside the photo, clear of the button below.
Both actions open one Add photos dialog without moving the Logbook. The camera preselects the profile-photo option.
Choose photos, add an optional caption, then confirm Add photos. Staff retain their sharing choice.
The modal and Logbook composer use `PhotoDropzone`: **Drop photos here** with a keyboard-accessible **or choose photos** action.
File drags highlight the dashed target and show **Release to add photos**. Leaving or cancelling clears the highlight.
Both selection methods accept JPEG, PNG and WebP, up to 20 MB per file. Invalid selections keep the current draft.
Dropping outside the target does not navigate away. Busy controls do not accept files.
The composer previews small thumbnails immediately and privately stages up to ten attachments, two at a time.
Each card shows real byte progress when available, or an indeterminate bar, then Processing photo and Ready to send.
`PhotoUploadList` supplies the same thumbnails and explicit track/fill bars in the Add photos modal and both profile pickers.
The modal starts its upload only after Add photos. Profile pickers keep their existing file-picker confirmation and show a busy progress dialog.
Staff batches show an accurate shared batch bar; individual cards show indeterminate transfer and processing states until the response.
Cancel stops one upload; Remove also clears its preview. Retry keeps the draft and reuses successful uploads.
Send stays disabled while uploads need attention. Only explicit Send publishes or shares message attachments.
The standalone Add photos modal retains its explicit publication action.
The dialog stacks actions on phones, fits the viewport, and scrolls inside when needed.
Close receives focus; Tab stays inside; Escape or Cancel closes and restores focus. Uploading temporarily disables closing.
Cancel discards the draft. A failed upload keeps its caption and unsaved files; retry skips photos already saved.
Use the configured vessel field labels, including their units. Labels use at least slate-500.
Owners read facts before opening the existing form with Edit vessel details. Edits autosave with SaveStatus, and Done returns to facts.
Staff see a read-only explanation for the global vessel record.
A dated removal banner explains retained records. An unavailable composer shows its reason in place of the form.
The history column has one Logbook with the composer first, local-day headings and newest entries first.
All, Photos and Messages filters use the same visible records; Photos counts distinct photos, including message attachments.
Staff retain date, search, minor-event and order filters, live state, pause controls and older-page controls.
The combined vessel view replaces activity categories and person selection with its own three history filters.
Owner history never reads the admin activity feed.
Header and history thumbnails open the same labeled modal viewer. Close receives focus; Escape closes it and restores focus.
Upload and viewer dialogs share `ui/Dialog`: a portal, inert background, scroll lock and contained keyboard focus.
A block asks first. "Block in my towns" opens `people/BlockPersonDialog` (on `ui/Dialog`). It names the towns where the admin is an admin and says what a block does. Cancel changes nothing.
Deletion returns focus to Add photos. Existing caption, sharing, deletion and profile-photo permissions remain in effect.
Related people shows the authorized owner contacts and the linked policy agent, with the source stated.
Documents shows the linked insurance policy and `DocumentsBox` (`web/src/tideline/DocumentsBox.tsx`) inside one shared `DetailsCard`. Insurance and permit summaries describe recorded facts. Missing reads have retry states rather than empty-data claims.
Several current permits or locations receive count summaries; only a single distinct location receives a map preview.
See `docs/designs/vessel-details/README.md` for action flows and the remaining work under #134.

### Shape, borders and shadows

- Radii: `radius-lg` (8px) for buttons, inputs, notices and menus; `radius-xl` (12px) for cards; `radius-full` for badges and pills; `radius-md` (6px) for nav links.
- Borders do most of the work. Cards are a 1px `border-default` hairline on white. Shadows are rare: `shadow-sm` on a RecordCard and a FormStep, `shadow-md` on RecordCard hover, `shadow-lg` on flashes, `shadow-xl` on the sign-in card.
- Tailwind 4 renamed the small shadows and radii, so two token names differ from the class
  that carries them: token `shadow-sm` is the class `shadow-xs`, and token `shadow-md` is the
  class `shadow-sm`. The radius tokens match the Tailwind 4 classes (`radius-sm` 4px is
  `rounded-sm`, which Tailwind 3 called `rounded`).
- Gradients appear in the app icon and both navigation bars. Do not add others.

### States and feedback

- **Transient results flash** (top center): success and info disappear after about 4 seconds; errors stay until dismissed.
- **Persistent states stay inline** (`Notice`): confirmations that replace a form, not-found bodies, drawing instructions.
- **An address that no route matches** shows "Page not found" (`pages/NotFound.tsx`, the `*` route in `App.tsx`) inside the navigation of its area. It has a link to the home page, and under `/console` also a link to the console. The server still answers 200 with the app.
- **Field errors** turn the input border `red-400` and put a `caption` message in `red-600` under it. On submit, scroll to the first error and also flash a summary.
- **A saved form must show it.** Edit panels save automatically with `SaveStatus` (`web/src/ui/SaveStatus.tsx`) in a polite live region. It shows `Changes waiting to be saved`, `Saving…`, `Saved ✓`, or an inline error message with `Retry`. A create form collapses and shows the new item, and uses an action button not named `Save`.
- **Consequential money and permit actions** (refund, revoke) open an `ActionMenu` in the page flow, never a floating popover, and each choice says what it will do.
- **A row with many actions opens an inline management panel on row selection (`onRowOpen`).** On desktop it opens in the page flow below the table; on a phone (`390 px`) it opens inside the card. The panel groups the actions under small headings ("Sign-in help", "Access"). Each action is a text button with one line beside it that says what it does. An action the user cannot take stays visible, disabled, and its line says who can. Primary confirmation actions use Chart magenta (`#C8197C`). Choosing an action opens the confirm step. Example: the User Accounts page (`web/src/compliance/PlatformPeople.tsx`).
- Focus: inputs show a 2px `slate-400` ring. On both navigation bars, links and buttons show a 2px `sky-100` outline offset 3px. Elsewhere buttons use the browser default focus outline. The public page uses a 3px `marketing-focus` outline offset 5px.
- Disabled controls drop to 50% opacity.
- No motion beyond hover color changes.
- **The feedback button** (`feedback/FeedbackButton.tsx`) is the one floating control. It is a
  white pill, 40 px high, with a speech-bubble icon and the word "Feedback" in `slate-700`, a
  `slate-300` border and a medium shadow. It sits 48 px above the bottom and 12 px (16 px from
  `sm`) from the right, so the map's attribution under it stays visible. From `md`, a map legend
  in the lower right corner pushes it up: the legend calls `useCornerObstacle`
  (`lib/cornerInset.ts`), and the button sits 12 px above the top of the legend. Under 768 px, an open
  `TownSheet` calls `useBottomSheetObstacle`, and the button sits 12 px above the sheet. Never move the
  legend for the button. It is not the accent
  color: it never asks a person to act. Only a signed-in person sees it, and it hides in print
  and while its dialog is open. The dialog shows the picture of the page across its full width,
  at most 192 px high, with "Draw on it" and "Remove" under it. Added images stay small, in two columns.

### Imagery

- Product screenshots (`Imagery` group) show the real pages with fictional data. The map screenshot shows Gloucester's inner harbor on an OpenStreetMap basemap: keep the OSM attribution when you show it.
- Every map shows its basemap attribution.
- Every map has a **Base map** control in the upper right, including embedded and locator maps.
  It is one icon button (a folded map, 18 px, slate-700) in a standard map control group, the
  same size as a zoom button, on every screen size. A click opens a menu to the left of the
  button, so the controls under it do not move. The menu is a solid white card like the
  **Map layers** panel: 12 px corners and the same shadow, 12 px text, one row for each base map
  (28 px high, 8 px corners, slate-100 on hover). The chosen row is slate-900, weight 600, with a
  check mark in the brand color. A choice, Escape, a second click or a click outside closes the
  menu. The arrow keys move in the menu.
  Choices are Nautical chart (on chart pages), Streets (OpenStreetMap), and Satellite (Esri).
  The browser saves the choice for the next map.
  The map's control corner sits at z-index 11, just above the side box
  and the legends (z-10), so an open menu or panel is never behind the side box. On a phone the side box
  leaves 4.5 rem on the right for the control column.
  Switching bases preserves the view, harbor overlays and drawing state. Streets remains underneath imagery outside its coverage.
- Every interactive map shows a **3D** button in the upper right (`web/src/map/view3d.ts`).
  It matches the 29 px square control buttons (`#334155` text, `#f1f5f9` hover).
  Every map starts in 2D at `0°` pitch and `0°` bearing.
  Click **3D** to tilt the map to `55°` pitch, unlock dragging to orbit and pitch rotation, and raise spot polygons `1 ft` (`0.3 m`) above the water.
  When the 3D view is active, the button uses the brand color (`var(--brand, #0f172a)`), white text, and the **2D** label.
  Click **2D** to return the map to `0°` pitch and `0°` bearing.
  Small thumbnail maps (`size="thumb"`) stay in 2D and do not show the button.
- Physical waterfront structures render in 3D from `baseElevationM` to `topElevationM` (`structures-3d` in `web/src/map/harborLayers.ts`).
  Default colors by kind live in `STRUCTURE_KIND_COLORS` (`web/src/map/featureStyles.ts`), and each part may override its fill color.
  Clicking a structure opens a popup card with its name, optional group, kind, and elevation in the municipality unit.
  The map layer panel shows a **Structures** switch when the municipality has at least one structure.
- The depth legend's scale shows only the three band ticks (1, 5 and 25 ft). The deepest surveyed
  depth is its own line ("Deepest surveyed: 57 ft"), never a fourth label on the scale, where it collides
  with the 25 tick.
- On a small map (a panel in a page) the depth legend is a short key at the bottom left: "Depth (ft)",
  the scale and its three ticks. The full key covers a small map and its controls.

### Admin menu and inventory records

Default sections are Helm Station, Manifest, Engine Room and Platform (platform admins only).
Headings keep the existing uppercase styling. Helm Station starts with Logbook.
Manifest uses a list-on-paper icon and names the records directory without describing people as cargo.
The stored `section:cargo` marker stays unchanged, preserving existing personal layouts.
Exact destination labels and order are recorded in `information-architecture.md` and `nav/navLinks.ts`.
Arrange menu changes only the signed-in person's profile. Existing customization survives the renamed sections.
Manifest starts with one link per current municipality inventory tree, using its configured name.
Tree links keep their identity through renames. New trees appear here; removed trees disappear.
One menu entry, Permits, in Engine Room opens the permits. Its Locations tab opens creation, configuration and import of locations, even with no location.
The admin screens say "location" (a rack, a dock, a beach area) and "spot" (one numbered unit in a location). They do not say "inventory", "place" or "unit".
The map position of a location or a spot is its "map point". "GPS missing" stays as the flag on a row.
A saved permit has two tabs: Settings and Locations. The Locations tab holds the full location editor.
An inventory record index shows all units, including those nested inside groups, in a responsive card list.
Each row shows its path and an Open, Occupied or Retired word badge. Holder names link to admin permit records.
A shared place shows what it still sells in place of the badge words: "6 of 10 open" or "No limit · 7 permits".
The quantity of a place is one small select ("1 permit", "A number", "No limit") with a number field beside it.
Search matches item names, codes, paths and holders. Item links open the existing editor at the selected item.
No new visual values are introduced. Cards, input fields, spacing and status colors follow the existing system.

### Logbook

The Helm Station menu calls the event feed **Logbook** (`/console/activity`). It is one timeline of staff entries and system activity.
The design brief is [`docs/designs/logbook/`](../designs/logbook/README.md).

- **Entry box:** always at the top, with the prompt "What happened?". It is one row when empty: the note, a slim drop area and **Log it**. The other choices open when a person starts to write or adds a file. Then two tiles sit beside the note: **Place** (a pin over a short text) and the dashed drop area. One row below holds the types, the time ("Now" until a person changes it), the link search and **Log it**. The linked records show below that row. The width of the box decides the layout (`@container`), so a narrow Console puts the tiles below the note. **Camera** shows on a phone only.
- **Staff entry:** a white card with the time and a checkbox on the left. It shows the full note, large photos, the links and the incident numbers.
- **Corrected:** a dotted text button beside the name. It opens the earlier text, struck through.
- **System activity:** one plain line with an icon, no card. Two or more routine lines fold into "3 routine events" with **Show**.
- **Filters:** one search box, one date choice and one row of groups. On a phone, the row scrolls sideways and the page does not.
- **Ticked bar:** Abyss, sticky at the top. It replaces the hint and the live status. **Add to incident** is the one Chart magenta action in it.
- **Held entries:** a white pill, "2 new entries", floats under the bar while the page is scrolled down.

**Choose on Chart:** a pin on a map (`MapPinIcon`), in the **Place** tile of the entry box and at the right end of the **Place** box in the edit window. With no point it is Slate with a plus in the pin ("Add a pin on Chart"). With a point it is Chart magenta with a dot ("Move the pin on Chart"). While a person
chooses, the Console stays in view and one glass bar shows at the bottom of the open part of Chart (`ChartPickBar`): the point, **Use this place** and **Cancel**. In the edit window the coordinates show below the box with **Remove**. In the entry box the tile shows "Pin placed" and a × that removes the pin.

The `@` list (`web/src/ui/MentionTextarea.tsx`) mixes people and vessels, best match first. `RecordTile` starts each row:
a vessel has a boat in a `tideline-shoal` square, and a person has initials in a `tideline-slate` circle. The word **Vessel** or **Person** ends the row.
The letters that match are bold with a magenta line. In a saved text, `MentionParts` shows the name as a link with a small boat on `tideline-shoal`
or a small person on `tideline-fog`. Color is never the only sign.
Record pages show the same entries in `web/src/activity/Logbook.tsx`, without checkboxes.
The section locks reads to its record and hides that record's picker. Other filters stay inside the section.
Person details show a **Logbook** section below their existing content. Vessel details combine these activity rows with their conversation and photos.
The `before` and `renderItems` slots keep the vessel composer and combined rows inside the shared admin feed.
The activity feed appears only in the admin area. The owner's vessel Logbook uses only authorized owner history.

### Incident page

`/console/incidents/:id` uses `DetailsLayout` with `wide="left"`. The wide column has **Narrative** first, then **Associated logbook entries**.
The narrow column has **Details**, **People involved** and **Vessels**. Evidence, filed reports and sharing are below, at full width.
**Draft** or **Filed** is a label, not a menu. **Add a person** searches PierKeeper people and offers the typed name when there is no record.
A record shows as a link to the person page. The page saves by itself and shows `SaveStatus`.

### Add vessel

The Vessels page uses a brand-colored **Add vessel** link above the search box.
`/admin/vessels/new` uses PageShell with **All vessels** back navigation and one centered form.
Choose an existing customer with CustomerSearch. A white card names the selected customer and offers **Change customer**.
The **Owner unknown** secondary button sits below customer search. It opens the same form without a customer.
The selected state says **Owner unknown**, explains the owner-document and insurance limits, and offers **Choose customer instead**.
Switching clears the draft. The list and detail label unknown ownership explicitly; the timeline stays visible without a message composer.
The photo gallery explains town-only visibility and omits sharing controls for unknown owners.
The shared VesselForm supplies type-dependent fields, field errors, document uploads, insurance selection, Add vessel and Cancel.
In the Management Panel, insurance controls refer to the selected customer. No personal account links appear.
Save returns to the list and shows the new vessel. Loading and missing-setup states remain inline, with retry after a load failure.
The form and customer card fit a phone without horizontal scrolling. No new tokens or shared control styles are added.

### New person

The People page (`/admin/users`) has a **New person** form above the list: `people/NewPersonForm.tsx`.
It uses `TextField`, `Button` and `FormShell`, and adds no new tokens or styles. The fields are
**Name**, **Phone**, **Email** and a **May buy on account** checkbox. **Account limit (dollars,
optional)** shows only when the box is on. **Send a link to set a password** shows only when an
email is typed, and it is on by default. A person needs a phone or an email.
The server decides what is valid. A field error sits under its field. A phone that another
person in the town already has shows the message and an **Add anyway** button.
The form is open on a wide screen. After a save it folds into a **New person** button, the new
person shows first in the list, and a flash says "Added <name>." The form takes `embedded`
(a div, saved from its button) so another form can hold it. On a phone it starts folded.
A person with no email shows the phone as the second line and **no sign-in yet** in the status
line, in place of "verified" and "unverified". A phone reads `(508) 555-0142` (`formatPhone`).
`personLabel` names a person by name, then email, then phone. Never show a blank label.
The profile field **Phone** is the same value: it shows as `(508) 555-0142` in the profile card
and in the profile form. The Contact card on the person page hides **Add email** and **Edit phone**
when only the person can change the details, and shows the reason in a plain sentence. **Issue a
permit** opens this form inside its own form (`embedded`, without the account box), filled with
the phone or email typed in the search.

## Images

The images are in `web/public/`. This folder does not copy them.

- `web/public/favicon.svg`: the app icon. Use it as it is. Do not recolor it to a municipality's brand.
- `web/public/og-image.png`: the 1200 × 630 link preview for the apex. Each municipality's preview is generated at request time from its name and brand color.
- `web/public/product/*.jpg`: product screenshots for the public page, with fictional data. `harbor.jpg` shows an OpenStreetMap basemap: keep its attribution visible. Refresh them with `scripts/capture-product.cjs`.

## Iconography

- There is no icon library. The app uses words, a few text glyphs (`✓ × ← → ·`), the bell for action items, and four small line icons (16px, 1.7 stroke) beside the admin side menu's Helm Station, Manifest, Engine Room and Platform headings.
- Faint wave lines run across both navigation bars.
- The mark is the keeper: a dock cleat for the body and a striped mooring ball for the head. Together they show a person with open arms. `PierKeeperMark` draws it in Tideline abyss and magenta, without a tile. Use it on light surfaces. The stripe is a gap, so the surface shows through it.
- The app icon (`web/public/favicon.svg`) shows the keeper on an abyss tile: a paper cleat and a `logo-magenta-night` ball. Its stripe is wider, so that it stays open at 16 px.
- Use the outlined horizontal wordmark for PierKeeper on the public page, in root navigation and in sign-in and task headers. Compact navigation shows the mark below 640 px. Keep the town name as text and preserve approved town logos.
- Town link previews use the mark with the town name and brand color. The root preview uses the wordmark in `web/public/og-image.png`.

The two masters are [keeper.svg](../../web/src/tideline/keeper.svg) and [wordmark.svg](../../web/src/tideline/wordmark.svg). After changing them, run `node scripts/render-brand.cjs` from the repository root with the workspace dependencies and Playwright Chromium installed. Set `CHROMIUM_PATH` to use an existing Chromium. Commit the generated browser and touch icons, root preview and `backend/internal/webui/keeper.png` together. Check that the stripe stays open at 16 px.

## Components

Every component README documents the matching file in `web/src/ui/`, `web/src/nav/`, `web/src/tideline/`, or `web/src/auth/ui.tsx`. The props match the source. Components read the brand from `var(--brand)`; set it on the root for a municipality.

## Not synced

- **Components were hand-written, not built.** The repository's own build was not run. Each component README names its source file. Router `Link`s are plain `<a href>` here.
- Not included: map components (`HarborMap` and its hooks need MapLibre), Stripe payment components, form helpers that need the API (`GLCodeSelect`, `DocumentField`, `DynamicField`, `PhotoPicker`), and page-level views.
- The default border color `border-default` (`#e5e7eb`, Tailwind's gray-200) is not written in the code; it comes from Tailwind's defaults behind the bare `border` class.
- No dark theme: the app has none.

### Public waitlists

`/waitlists` uses `PageShell`, a labeled waitlist selector, and `DetailGrid` cards.
Each card has a position heading and shows `Applicant name`, `Vessel name`,
`Vessel length (ft)`, and `Waiting since`.
Missing and redacted fields show `—`. Disabled publication, loading, failures, and
empty lists each have separate inline states. The layout uses existing tokens and fits one
column on a phone.

## Preview sign-in

A pull request preview shows four full-width secondary buttons in AuthShell (`web/src/auth/PreviewSignIn.tsx`).
They use the role words Visitor, Customer, Admin and Superuser, each with one line that says what the role is.
The preview banner has a "Switch user" link. The error is inline, and all choices are disabled during a sign-in.

## Test sign-in

The optional nonproduction picker stays inside AuthShell and uses existing TextField, Button, and Notice controls.
A visible Test sign-in notice names the mode. The reviewer unlock form precedes any account list.
People, Admins, and Platform admins have separate headings. Each full-width user button includes the name and email.
Emails wrap at narrow widths, including duplicate or long names. Accessible button names state the sign-in action.
Loading, empty, and recoverable error states remain inline. All sign-in choices are disabled while selection runs.
Use email and password keeps the real credential form available. No new design tokens or shared-control styles are introduced.

## Two-factor sign-in

The second step of sign-in stays inside AuthShell with the title "Two-step sign-in". It uses
`TwoFactorCodeForm` (`web/src/auth/TwoFactorCodeForm.tsx`): a radio choice when the person has
more than one method, one hint line, a `Send a code` button for email codes, and one `Code`
TextField with the field error under it. "Start again" goes back to the password.

My profile has a "Two-factor sign-in" card (`web/src/account/TwoFactorCard.tsx`) in the same
card style as the email card. It lists the factors with the kind and dates, and a two-step
`Remove` (the second button names the factor). When the server asks for a recent check, the card
shows "Confirm it is you to …" in place, then runs the action again. Recovery codes show once in
an amber panel with `Copy codes` and `I saved my codes`. No new tokens or shared controls.

When a place needs a stronger session (#634), the layout shows `TwoFactorGate`
(`web/src/auth/TwoFactorGate.tsx`) in place of the page, inside the normal navigation. It is one
card, "Confirm it is you", with one line that says why. It offers the check with the factors that
are strong enough, or, when there are none, the two-factor card for the setup. After a setup that
makes the session strong enough, the step shows `Continue`, so new recovery codes stay in view
until the person moves on. The card has `Sign out`.

The town page "Sign-in security" (`/console/security`, `web/src/pages/AdminSecurity.tsx`) has two
checkboxes with a bold label and a plain line under each, in one surface card, and `SaveStatus`
under them. Each checkbox saves at once.

The console page "Two-factor sign-in" (`/console/platform/two-factor`, #635) is one surface list
with a row for each town: the name, the `/<slug>` in mono, the checkboxes "Staff" and "Customers",
and a `SaveStatus` for that row. A people list shows the kinds of factor as plain text in the
quiet meta line ("Two-factor: Passkey, Authenticator app" or "No two-factor"), from
`web/src/auth/factorKinds.ts`. "Remove two-factor" on User Accounts is a danger action that opens a
form in place with one field for the reason.

Passkeys (#633) use the same controls. The sign-in page has a secondary full-width
`Sign in with a passkey` button under the password form (a sibling, never inside it). In
`TwoFactorCodeForm`, the `Passkey` method is first; it shows a hint line and a `Use a passkey`
button instead of the `Code` field, and a browser error shows as an alert line. My profile shows
`Add a passkey` as the primary button (the authenticator app becomes secondary). The passkey form
has an optional `Name` field and `Create the passkey`. After a recent check, the form shows again
with the name, because the browser needs a new click. Every passkey control is hidden when the
browser has no `window.PublicKeyCredential`.

## Town palette
The eight common Tideline colors in `web/src/tideline/town.ts` and `town.css` are generated together from the Town Design System's published tokens. From a reviewed Design System checkout run `python3 scripts/consumer_assets.py pierkeeper ../pierkeeper --check`. Omit `--check` to refresh and review both files. Shoal, deep, land, tenant identity and chart materials remain specific to PierKeeper. The app needs no runtime call to a different origin.
