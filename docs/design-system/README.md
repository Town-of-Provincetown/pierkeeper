# PierKeeper design system

Read this file before you change any UI. It says how PierKeeper looks, reads and behaves.

## How to use this folder

- **The code is the source of truth.** This folder copies values from `web/src/ui/`, `web/src/nav/`, `web/src/map/featureStyles.ts` and `web/src/pages/Landing.css`. When the code and this folder differ, the code wins. Then fix this folder.
- **Keep it current.** A change to the look of a shared control (`web/src/ui/`, `web/src/nav/`, `web/src/auth/ui.tsx`, the map colors or the marketing page) updates this folder in the same change. See convention #12 in `AGENTS.md`.
- **Files:**
  - `README.md` (this file): the rules for words, color, type, spacing, states and icons.
  - `brief.md`: the design brief. It says who the app is for, the principles, and the visual language (Tideline) that new designs follow. This README says how the built app looks today.
  - `information-architecture.md`: the nouns, how they connect, and where each one appears; proposed model with "Actual" notes where the code differs.
  - `tokens.json`: every color, type style, spacing step, radius, shadow and size, each with a note that says where it is used.
  - `components/<Name>/README.md`: when to use each shared control and what the caller provides. Each one names its source file.
  - `components/<Name>/preview.html`, `components/bundle.js`, `components/bundle.css`, `components/index.d.ts`: hand-written copies of the controls, used for the live previews. They are not the app's code. Do not import them into `web/`.
- **The live previews** run in the published design system artifact: https://claude.ai/artifact/HE3JmkK3ETxKqyQEja5N3D (private: the owner shares it). The preview files expect the artifact's runtime, which supplies the token CSS and React. They do not open on their own in a browser.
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
- **The areas use distinct colors.** The user banner has a sea-green gradient (`resident-sea-start` → `resident-sea-end`). The Management Panel keeps its ocean blue gradient (`admin-ocean-start` → `admin-ocean-end`). `OceanBar` shares the static waves. The resident bar has white municipality text, light links and a translucent active link. Below 1024px, links and account actions move into the mobile menu. Both use white and `sky-100` text. The admin area adds its Management Panel chip and a white side menu. The side menu colors its section headings by intent: `admin-section-work` (Helm Station), `admin-section-setup` (Engine Room and Manifest), `admin-section-platform`. An admin always knows whether they act for themselves or for the municipality.
- **Email** has one design: `backend/internal/email` (`email.Render`), a 600px table layout with inline styles, the brand color and one button. Every email uses it; a guard test enforces this. `Message.Unsubscribe` adds an "Unsubscribe" link to the footer (the tracker emails).
- **Status badges** are a 100-tint ground with 800 text (`amber-100`/`amber-800` money due or under review, `green-100`/`green-800` active, granted, paid, `red-100`/`red-700` rejected or revoked, `violet-100` waitlisted, `emerald-100` offered, `sky-100` proposed, `blue-100` approved, `slate-100` neutral). Every badge carries a word, so color is never the only signal. Compliance states use the same rule: `red-100`/`red-800` Late, `amber-100`/`amber-800` Not done, `sky-100`/`sky-800` Due soon, `emerald-100`/`emerald-800` OK (`compliance/shared.tsx`). Tracker items (`tracker/shared.tsx`) use the same rule: a status badge for each column of the board (`slate-100` backlog, `violet-100` refinement, `sky-100` ready, `amber-100` in progress, `blue-100` in review, `emerald-100` done; will not do and duplicate are `slate-100` with `slate-600` text), `red-100`/`red-700` Bug and P1, `green-100`/`green-800` Feature, and white outlined area badges. The tracker header has a GitHub sync indicator (`tracker/GitHubPanel.tsx`): a white pill with a glyph and a word, a filled abyss dot when synced, a magenta ring when a person must sync, and a dashed ring when sync is off. It follows Tideline "shape first" and "magenta only for what needs you". `PageShell` takes `actions` to put such a control at the top right of the title. The tracker board (`tracker/TrackerList.tsx`) keeps each of its seven columns at least 15rem wide on every screen. When the columns do not fit, the board scrolls sideways. The columns never stack and never get narrower than 15rem. A pull request label wraps cleanly inside narrow cards and shortens long branch names with an ellipsis.
- **Counts** on nav links are `red-600` with white bold text, a full pill. Nothing shows for 0; over 999 reads "999+".
- **Map colors live once** (`web/src/map/featureStyles.ts`): mooring status dots (`mooring-available`, `mooring-applied-for`, `mooring-assigned`, …), spot polygons (`SPOT_POLYGON_COLORS`: `#16a34a` green when open, `#2563eb` blue when taken), `map-restricted`, `map-mooring-field` (dashed), `map-eelgrass`, and the 6-stop depth ramp `depth-1` (shallow, red) to `depth-6` (deep, indigo) with an `intertidal` crosshatch. The map legend, the popup pill and the dots read from the same values.
- **The towns on the map of the region** (`TOWN_STYLES` in `featureStyles.ts`): a town that uses PierKeeper is filled with its own brand color and outlined in it at 2 px (`map-town-linked`). The fill is 25% to zoom 10 and fades to 6% at zoom 12, where the town's harbor draws, so the tint does not hide its approved waters. Every other town has a 0.75 px `map-town-line` (`slate-400`) and a `slate-500` fill at 1%, which the eye does not see but which takes clicks. The pointer shows only over a town that uses PierKeeper. The card of another town says "This town does not use PierKeeper yet." and links to the town's website.
- **Another town on a town's own map** (`OTHER_TOWN_FADE` = 0.5 in `featureStyles.ts`): the harbor of every other town in view draws at half the opacity of the own harbor, for fills, lines, circles, labels and halos. The own harbor is full strength, so it reads brighter. The outline of the current town is 3 px and opaque in its brand color (`map-town-current`). The outlines of the other towns are 1.5 px at 50%. No town tint covers the water. The pointer shows over a faded feature that opens its town. **A switch of town is a fade** (`TOWN_FADE_MS` = 300 in `featureStyles.ts`, the paint transition of the map style): the old town goes to `OTHER_TOWN_FADE` and the new town to full strength, with no layer removed and no move of the camera. A click anywhere inside another linked town does only this (the gentle click). The town outline (3 px for the current town) changes at once; it does not fade. At the root every town is full strength.
- **The marketing page** (the logged-out apex) has its own small palette: `marketing-ink` on `marketing-paper`, `marketing-muted`, and `marketing-accent` for one italic serif word. Do not use it inside the app.
- **The marketing page over the map** (issue #263): for a visitor who is not signed in, the one map of the towns fills the screen behind the landing page. The hero is transparent over it, and the hero text sits on a frosted panel (`marketing-veil`, blur 8px) so it stays readable on a phone. The map drifts slowly along the coast (`landing-drift-speed`; it stops with reduced motion and while the tab is hidden) and nobody can use it: no pan, zoom or click, and the page scrolls over it. The first call to action is "Explore the harbors" (`landing-button`, links to `/explore`). Every section after the hero is solid `marketing-paper` and covers the map. Until the map is ready the hero shows `marketing-paper`; then the map fades in (`landing-map-fade-ms`). On a click, the content slides left and fades (`landing-slide-ms`, with reduced motion at once), and the same map becomes the page. A small white panel (like the panel of the root map) says "Zoom in on a colored town to see its harbor. Click a town to open it." and links to "About PierKeeper" and "Sign in". The hero shows its own "Map data © OpenStreetMap contributors" line, because the map attribution lies under the solid sections.

#### Tideline (scoped foundation)

New pages that follow the Tideline direction (`brief.md`, section 4) opt in through `web/src/tideline/tideline.css` and `web/src/tideline/tokens.ts`. Built pages keep the legacy colors until they migrate.

- **Colors (`@theme` `--color-tideline-*`):** `abyss` (`#0D1B1E`), `magenta` (`#C8197C`), `magenta-hover` (`#A8146A`), `slate` (`#3F5157`), `muted` (`#5F7075`), `paper` (`#FBFCFB`), `fog` (`#EDF0EF`), `line` (`#D9E0E0`), `shoal` (`#D2E4EB`), `deep` (`#F6F9F9`), and `land` (`#E8EAE4`).
- **Scoped ground:** `.tideline-surface` sets the `#EDF0EF` ground and `#0D1B1E` ink without changing `body`.
- **Glass materials:**
  - `.tideline-glass-place` (depth 1 Clear glass): `rgba(251, 252, 251, 0.66)`, `blur(26px) saturate(1.7)`, and `1px solid rgba(217, 224, 224, 0.85)`.
  - `.tideline-glass-task` and `.tideline-veil-task` (depth 2 Frosted glass): `rgba(251, 252, 251, 0.86)` panel with `blur(10px)` and `1px solid #D9E0E0` over a `rgba(237, 240, 239, 0.34)` chart veil.
  - `.tideline-glass-desk` and `.tideline-veil-desk` (depth 3 Frozen): `rgba(251, 252, 251, 0.92)` panel with `blur(26px)` and `1px solid #D9E0E0` over a `rgba(251, 252, 251, 0.70)` chart veil.
- **Accessibility fallbacks:** Unsupported `backdrop-filter` environments use solid `rgba(251, 252, 251, 0.96)` panels. `prefers-reduced-transparency: reduce` switches to solid `#FBFCFB` panels and `#EDF0EF` veils. `prefers-reduced-motion: reduce` disables transitions and animations inside `.tideline-*` classes.
- **Public chart overlays and towns:** On `/`, `/explore`, and `/<slug>/`, `ResidentBar` floats as a Clear glass bar (`tideline-glass-place`, 12 px inset) with `ChartSearch` inside. `ChartControls` omits the overview box, region chips, and `/towns` link, and renders only the towns load-error alert and `bottomLeftSlot`. `TownSheet` sits on the left on wide screens (`md:top-20 md:left-3`) and shows **Manage `<Authority>`** to that town's Admins and to Superusers. On narrow viewports, `TownSheet` calls `useBottomSheetObstacle` so the Feedback button clears the sheet. `DepthReadout` sits below the floating bar (`top: 5rem`) on wide screens and bottom-left on narrow viewports, and `FullDepthLegend` sits at `bottom-24` on narrow viewports. `useTownLayers` draws quiet town boundary outlines with a hover glow and magenta selection highlight. `Region` places **Show hidden towns** in `bottomLeftSlot`, and `Landing` places **About PierKeeper** in `bottomLeftSlot`.

### Type

- Legacy pages use the system sans stack (`sans`, Tailwind's default). The map labels use self-hosted Noto Sans glyph ranges (PBF), which are not a CSS font.
- Tideline pages opt in to self-hosted variable web fonts in `web/src/tideline/fonts.css` (`Geist` via `.tideline-type` and `Geist Mono` via `.tideline-mono`, licensed under SIL OFL 1.1).
- The `.tideline-type` class sets `13.5px` body text on a `1.45` line height. The `.tideline-tabular` class sets `tabular-nums` for money amounts and dates.
- Default size is `body` (14px/20px). Page titles are `page-title` (24px bold, brand color). Facts use `detail-label` above a `body-strong` value.
- Use `tabular-nums` for money columns and fee lines.
- The marketing page sets `hero` in `marketing` (Inter, with system fallback) and one accent word in `hero-accent` (Georgia italic).

### Spacing and layout

- A 4px scale (`space-1` … `space-12`). Buttons pad `space-2` × `space-4` (small: `space-1` × `space-2.5`). Cards pad `space-4` (RecordCard) or `space-5` (DetailGrid, FormStep). Pages pad `space-6`.
- Content sits in one centered column, `content-width` (672px) by default, `content-width-wide` (768px) for wide forms. Bars are `bar-height` (56px). The admin side menu is `sidebar-width` (240px) and becomes a drawer on a phone.
- The map page fills the space under the bar. Maps have no page padding.

### Vessel details

The vessel page uses PageShell at `max-w-7xl`, with a shared full-width header.
Facts sit on the left and history on the right from the extra-large breakpoint.
Below that breakpoint, facts come first. Both columns allow long values to wrap.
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
Documents shows the linked insurance policy. Insurance and permit summaries describe recorded facts. Missing reads have retry states rather than empty-data claims.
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
- **A row with many actions shows one "Manage" button.** It opens a panel under the row, in the page flow. The panel groups the actions under small headings ("Sign-in help", "Access"). Each action is a text button with one line beside it that says what it does. An action the user cannot take stays visible, disabled, and its line says who can. A risky action (block) is red. Choosing an action closes the panel and opens the confirm step. Example: the Accounts page.
- Focus: inputs show a 2px `slate-400` ring. On both navigation bars, links and buttons show a 2px `sky-100` outline offset 3px. Elsewhere buttons use the browser default focus outline. The marketing page uses a 3px `marketing-focus` outline offset 5px.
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
  and while its dialog is open.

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

The Helm Station menu calls the event feed **Logbook**. Its address stays `/admin/activity` for existing bookmarks.
`web/src/activity/Logbook.tsx` supplies the same feed on the main page and admin vessel and user details.
Person details show a **Logbook** section below their existing content. Vessel details combine these activity rows with their conversation and photos.
The section locks reads to its record and hides that record's picker. Other filters stay inside the section.
Date ranges, category counts, search, minor events, order, live updates and paging use the existing feed controls.
The main page saves filters in its URL. Detail pages keep them local.
The activity feed appears only in the admin area. The owner's vessel Logbook uses only authorized owner history.
The `before` and `renderItems` slots keep the vessel composer and combined rows inside the shared admin feed.
It uses existing cards, type, spacing and colors.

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
- `web/public/product/*.jpg`: product screenshots for the marketing page, with fictional data. `harbor.jpg` shows an OpenStreetMap basemap: keep its attribution visible. Refresh them with `scripts/capture-product.cjs`.

## Iconography

- There is no icon library. The app uses words, a few text glyphs (`✓ × ← → ·`), the bell for action items, and four small line icons (16px, 1.7 stroke) beside the admin side menu's Helm Station, Manifest, Engine Room and Platform headings.
- The wave from the app icon returns as faint wave lines across both navigation bars.
- The app icon (`Logos/favicon.svg`) is a white location pin over two white waves on a rounded sky-blue square (`logo-sky-top` → `logo-sky-bottom`). There is no separate wordmark: set "PierKeeper" (apex) or the municipality name in `nav-brand`.
- The per-municipality link-preview image is generated at request time (name + brand color); `Logos/og-image.png` is the apex version.

## Components

Every component here is hand-written from the matching file in `web/src/ui/`, `web/src/nav/` or `web/src/auth/ui.tsx`, with the Tailwind classes turned into token-based CSS (`components/bundle.css`). The props match the source. Components read the brand from `var(--brand)`; set it on the root for a municipality.

## Not synced

- **Components were hand-written, not built.** The repository's own build was not run. Each component README names its source file. Router `Link`s are plain `<a href>` here.
- Not included: map components (`HarborMap` and its hooks need MapLibre), Stripe payment components, form helpers that need the API (`GLCodeSelect`, `DocumentField`, `DynamicField`, `PhotoPicker`), and page-level views.
- The default border color `border-default` (`#e5e7eb`, Tailwind's gray-200) is not written in the code; it comes from Tailwind's defaults behind the bare `border` class.
- No dark theme: the app has none.

### Public waitlists

`/waitlists` uses PageShell, a labeled waitlist selector, and DetailGrid cards.
Each card has a position heading and the approved public fields. Units appear in field labels.
The entry timestamp includes time, seconds and UTC because the timestamp is a public queue fact.
Missing and redacted fields say **Not published**. Disabled publication, loading, failures and
empty lists each have separate inline states. The layout uses existing tokens and fits one
column on a phone. No navigation link is added before rollout approval.

## Test sign-in

The optional nonproduction picker stays inside AuthShell and uses existing TextField, Button, and Notice controls.
A visible Test sign-in notice names the mode. The reviewer unlock form precedes any account list.
People, Admins, and Platform admins have separate headings. Each full-width user button includes the name and email.
Emails wrap at narrow widths, including duplicate or long names. Accessible button names state the sign-in action.
Loading, empty, and recoverable error states remain inline. All sign-in choices are disabled while selection runs.
Use email and password keeps the real credential form available. No new design tokens or shared-control styles are introduced.
