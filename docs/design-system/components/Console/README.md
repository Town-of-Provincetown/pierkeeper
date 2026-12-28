# Tideline · Console V2

**The Top Nav is always visible.** Retraction hides only the workspace. Keep the full glass bar, identity, navigation controls and grip visible at rest and throughout motion. Pulling its lower edge down opens the workspace over the same live chart. This applies to the platform Console and every Authority.

**Design review · December 28, 2026.** The continuous descent is proposed. The released UI still positions the nav and panel separately. [Play the interactive study](../../../designs/console-on-chart/mockup.html) or [compare desktop and phone](../../../designs/console-on-chart/README.md). The tour control belongs only to the study.

## Available positions

Phones have four positions. Offer Retracted, Visor, Half down and Full down through buttons, gestures, keyboard input and the tour. Omit side controls and drag targets. Desktop adds Left side and Right side.

The study uses phone behavior below 768 px wide and on short touch screens up to 500 px high in landscape. If a side is open when the viewport becomes a phone, switch to Full down with the same record and draft. A side link on a phone opens Full down too.

## The vertical positions

Measure from the top of the available viewport after the environment and impersonation bars. Count the Top Nav in the height. The bottom of Visor lands at a quarter of that viewport.

| Position | Lower edge | What the person sees |
| --- | --- | --- |
| Retracted | Bottom of Top Nav | Chart, navigation, grip and available record actions |
| Visor | 25% | Selected record at a glance or records in view |
| Half down | 50% | Scrollable workspace with usable chart below |
| Full down | Bottom inset | Full workspace, a narrow rim of chart, chart controls hidden and inactive |

Use one contour, one outer rim and one shadow. Keep the top corners and both sides fixed. Round the two moving bottom corners. The nav and body meet at a one-pixel Line divider. No chart gap, second outline, heavy top border, independent shadow or inner corner radius at the join. Keep the body clipped inside the contour. Reserve space for the grip and scroll the content independently.

The study uses a 16 px radius, a 12 px inset and a 60 px nav. Below 1024 px it uses 8 px and 56 px. Preserve safe areas and allow compact content to scroll when space runs out. Use Tideline Desk glass over the live chart and solid Paper when transparency is reduced. In Full down keep the chart mounted behind soft fog.

## Desktop only · Left side and Right side

Keep Top Nav at full width. Pull the selected outer edge down to the bottom inset. The opposite edge draws inward beneath the bar. Round the inside corner where the bar turns into the workspace. Continue one glass surface around that turn. Limit the divider to the width of the workspace.

Each side uses the phone Full down interface inside the desktop shell. Share the same single column, breadcrumb, touch targets, record order, forms and navigation drawer. Use one copy of Top Nav. The study matches the 390 px phone with 8 px margins, giving the workspace a fixed width of 374 px. Extra screen width belongs to the chart.

Keep the record at its final width as the glass opens. Place the grip inside the lower edge, centered on the workspace. Switching sides slides the workspace across the underside of Top Nav. Preserve the active record, scroll position, draft and chart camera. Keep zoom controls on the exposed chart.

## Motion and input

- Animate the lower edge and grip together for **380 ms** with `cubic-bezier(.2,.8,.2,1)`. The grip rides just inside the edge. Keep the chart center, scale and nav stationary. Reveal content by clipping, without scaling text.
- A direct choice travels to its destination in one movement. Only the review tour pauses at intermediate stops. Reverse from the current height if interrupted. Keep the surface present through the last frame of retraction.
- Drag with a finger or pointer without easing. Show the proposed stop, snap on release and restore the starting position on cancellation. A drag must never trigger a second click.
- Click the grip to open Visor with a selected record or Half down otherwise. Click again to retract. Position buttons give direct access. Provide keyboard equivalents and announce the position. Keep focus visible and move focus out of hidden content.
- With reduced motion, change position immediately. Explicit dragging still follows the pointer. Never start the tour automatically.
- On desktop, drag toward the left or right edge below Top Nav to preview that side. Release to dock. With focus on the grip, Left and Right choose a side. From either side, Up retracts and Down opens Full down.

## Interaction with the chart and records

**Navigation.** From 1024 px the retracted tab sits in the empty middle column of `ConsoleTopPill`. Page actions stay in the left column. `Half down` and `Full down` show `AdminSidebar` as a column in the panel from 768 px. In every other position, the menu button in `ConsoleTopPill` opens the same `AdminSidebar` as a drawer (`data-admin-menu-drawer`). Use opaque Paper for the phone drawer and account menu. The drawer slides out from the left edge, or from the right edge in `Right side`. Escape or a new position closes it.

**Selection.** Clicking a mooring on the chart opens it in `Visor` from `Retracted` or swaps the active record in place. Tapping empty water retracts `Visor` and clears selection unless placement is active. Clicking the `Breadcrumb` parent link moves `Visor`, `Left side` and `Right side` to `Half down`. `DetailsLayout` renders compact single-record views in `Visor`, `Left side` and `Right side` without `AdminSidebar`.

**Lists.** Every position offered on the device works with or without a selection. An index page with locations (`IndexPage` with `onChart`) keeps its controls and rows in `Left side` and `Right side`. In `Visor`, and on every other page without a selected record, the compact positions show `ConsoleInView`: the records of the page that the chart shows beside the panel (`useFrameView`), with status chips that count and filter them, a text filter, and a link to the whole list, such as **All PATONs**.

A page with no located records lists moorings. Hide status chips in Visor below 768 px. Show one row of cards. A row opens in place. **In view on the chart** returns to the list. Keep the underlying page mounted and hidden.

Escape cancels a drag or dismisses the topmost open control before retracting the Console. Preserve unsaved drafts per town and record across moves. During placement, empty water previews the proposed location. Show Confirm and Cancel over the chart. Hide the placement bar in Full down and preserve the proposal until the chart is visible again.

## Implementation and review

Start with [AppLayout](../../../../web/src/nav/AppLayout.tsx), [Top Nav](../../../../web/src/nav/ConsoleTopPill.tsx), [grip](../../../../web/src/nav/ConsoleGrip.tsx), [state](../../../../web/src/nav/consoleState.tsx) and [position CSS](../../../../web/src/index.css). Keep print output free of Console controls. See the [feature handoff](../../../designs/console/README.md) for permissions, pages and historical captures.

At 1440 px and 390 px, inspect each stop and a frame between stops. Compare both edges with the retracted nav. Reverse mid-motion, cancel a drag, change record, and return to a draft. Check that the map stays put, the grip clears the last field and the folded body cannot take focus.
