**Date** · Dec 15, 2026<br>
**Status** · Draft for review. No application code changed.<br>
**Input** · The Console proposal with Visor after the [first study](../chart-panel/README.md) for [issue #831](https://github.com/Town-of-Provincetown/pierkeeper/issues/831)<br>
**Design system** · [Tideline](../../design-system/brief.md)<br>
**Mockup / editable source** · [Console on the chart](./mockup.html)

# One Console over one chart

**[Try the interactive mockup](https://htmlpreview.github.io/?https://github.com/Town-of-Provincetown/pierkeeper/blob/4f5b6e4ed1ef7795c3117cddb68768125ad60626/docs/designs/console-on-chart/mockup.html)** via HTML Preview, a third-party service. Use sample data only.

Start with the Console in the menu bar. Watch the mooring markers as you move the Console.

1. Select **M-115** on the chart. The glass Console extends from the menu pill to **Visor**.
2. Click empty water. Visor retracts and clears the selection.
3. Select **M-114** on the chart. Drag the **Console** grip to the left third.
4. Click empty water. The Console stays on the left with M-114 selected.
5. Pull the grip to **Half down**, then **Full down**. Type a staff note.
6. Return to **Visor** and switch between moorings. Each keeps its own draft.
7. Select **Move mooring** on the chart. Choose open water and confirm or cancel the move there.

## 1. The screens

[Compare the five positions](./screens/positions-desktop.png) · [No selection](./screens/cleared-desktop.png) · [Choose a mooring](./screens/chooser-phone.png) · [Drag preview](./screens/drag-desktop.png) · [Phone placement](./screens/preview-phone.png)

| File | View | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [retracted-desktop.png](./screens/retracted-desktop.png) | Console | 1440 px | Retracted | Select a mooring on the chart to open Visor. |
| [visor-desktop.png](./screens/visor-desktop.png) | Console | 1440 px | Visor | Show the selected mooring in the top quarter. Switch moorings without expanding the Console. |
| [half-desktop.png](./screens/half-desktop.png) | Console | 1440 px | Half down | Read the record above the chart. Choose another mooring on the chart. |
| [full-desktop.png](./screens/full-desktop.png) | Console | 1440 px | Full down | Edit the note with the logbook in view. The chart stays underneath. |
| [left-desktop.png](./screens/left-desktop.png) | Console | 1440 px | Left side | The Console covers the left third of the full chart. Both moorings stay in place. |
| [cleared-desktop.png](./screens/cleared-desktop.png) | Console | 1440 px | No selection | Clicking empty water retracts Visor and clears the selected mooring. |
| [chooser-desktop.png](./screens/chooser-desktop.png) | Console | 1440 px | Moorings | Open the Console again to choose a mooring. |
| [drag-desktop.png](./screens/drag-desktop.png) | Console | 1440 px | Dragging | The grip names the destination. The outline marks the area the Console will cover. |
| [menu-desktop.png](./screens/menu-desktop.png) | Console | 1440 px | Position picker | Click the grip to choose any of the five positions. |
| [move-desktop.png](./screens/move-desktop.png) | Chart | 1440 px | Choose a point | Select open water to propose a new position for M-115. |
| [preview-desktop.png](./screens/preview-desktop.png) | Chart | 1440 px | Review | Compare the current position with the new point. Confirm or cancel on the chart. |
| [invalid-desktop.png](./screens/invalid-desktop.png) | Chart | 1440 px | Invalid position | The chart asks for a different point. The Console stays in place. |
| [cancel-desktop.png](./screens/cancel-desktop.png) | Chart | 1440 px | Cancel | The chart shows the original position. The note stays in the Console. |
| [confirm-desktop.png](./screens/confirm-desktop.png) | Chart | 1440 px | Confirm | The chart moves the marker. The record and logbook reflect the move. |
| [retracted-phone.png](./screens/retracted-phone.png) | Console | 390 px | Retracted | Select a mooring on the chart to open Visor. |
| [visor-phone.png](./screens/visor-phone.png) | Console | 390 px | Visor | Show the selected mooring in the top quarter. Switch moorings without expanding the Console. |
| [half-phone.png](./screens/half-phone.png) | Console | 390 px | Half down | Read the record above the chart. Choose another mooring on the chart. |
| [full-phone.png](./screens/full-phone.png) | Console | 390 px | Full down | Edit the note with the logbook in view. The chart stays underneath. |
| [left-phone.png](./screens/left-phone.png) | Console | 390 px | Left side | The Console covers the left third of the full chart. Both moorings stay in place. |
| [cleared-phone.png](./screens/cleared-phone.png) | Console | 390 px | No selection | Clicking empty water retracts Visor and clears the selected mooring. |
| [chooser-phone.png](./screens/chooser-phone.png) | Console | 390 px | Moorings | Open the Console again to choose a mooring. |
| [drag-phone.png](./screens/drag-phone.png) | Console | 390 px | Dragging | The grip names the destination. The outline marks the area the Console will cover. |
| [menu-phone.png](./screens/menu-phone.png) | Console | 390 px | Position picker | Click the grip to choose any of the five positions. |
| [move-phone.png](./screens/move-phone.png) | Chart | 390 px | Choose a point | Select open water to propose a new position for M-115. |
| [preview-phone.png](./screens/preview-phone.png) | Chart | 390 px | Review | Compare the current position with the new point. Confirm or cancel on the chart. |
| [invalid-phone.png](./screens/invalid-phone.png) | Chart | 390 px | Invalid position | The chart asks for a different point. The Console stays in place. |
| [cancel-phone.png](./screens/cancel-phone.png) | Chart | 390 px | Cancel | The chart shows the original position. The note stays in the Console. |
| [confirm-phone.png](./screens/confirm-phone.png) | Chart | 390 px | Confirm | The chart moves the marker. The record and logbook reflect the move. |
| [positions-desktop.png](./screens/positions-desktop.png) | Console | 1440 px | Overview | Compare the five positions with M-115 selected. |

## 2. Main design decisions

1. The frosted menu pill floats above the chart in all five positions. The Console extends from the pill. The grip follows the exposed edge.
2. When a mooring is selected, the pill shows the record number, staff note and logbook actions. Selecting a mooring opens Visor from the retracted position. An open Console stays in place.
3. Visor covers the top quarter, including the menu bar. It shows key facts and arrows for switching records. Half down covers the upper half of the screen. Left side covers the left third. Full down fills the screen inside a narrow glass rim.
4. The chart owns panning, zooming, recentering, selecting a point, reviewing the move, confirming and canceling.
5. Clicking or tapping empty water retracts Visor and clears the selection. In all other positions the Console keeps its position and record. During a move, the same click previews a point. Dragging pans the chart.
6. Full down hides every chart control. A proposed position waits until the chart is visible again.
7. The chart fills the screen behind the Console. Opening, closing or dragging the Console keeps the chart center and scale fixed. Pan or zoom the chart to see a covered area.
8. After deselection, the pill shows Moorings. Open the Console to choose a record. The chart keeps both mooring markers and hides the move action.
9. The pill and Console use the Tideline [glass styles](../../../web/src/tideline/tideline.css) over a live chart. A white rim separates the glass from the chart. The mockup respects reduced motion and reduced transparency.

## 3. Tweaks

Click the grip to pick a position. Desktop users can also use the five icons in the bar.
Press **V** for Visor. Staff note and Logbook open at half height from Visor.
Keys **1**, **2**, **3** and **4** select retracted, half down, full down and left side.
Escape cancels a drag. Each mooring keeps its own draft. Reload to reset the demonstration.

Use `?dock=visor&id=115` or `?dock=left&id=115&move=1` for a specific view.
Other positions are `retracted`, `half` and `full`.

## 4. Fits with

The [record layout](../../../web/src/tideline/DetailsLayout.tsx), [facts](../../../web/src/tideline/FactsBox.tsx), [mark](../../../web/src/tideline/PierKeeperMark.tsx) and [status symbols](../../../web/src/tideline/StateGlyph.tsx) supply the rendered markup.
The [town menu](../../../web/src/nav/navLinks.ts) supplies navigation labels. This study replaces the placement windows in the first study with one Console.

## 5. Not designed yet

The mockup covers two mooring records. Other town pages appear as labels.
A production version needs live chart data, permissions, spatial validation and a decision about remembering positions between visits.

## 6. Data in the mockup

The chart, moorings, coordinates, depths, people, notes and activity are examples. Do not use the chart for navigation.
Changes last only for this page session. The mockup does not contact a server.

## 7. Changes

- Dec 15, 2026 · The Console opens and closes over a stationary chart. The moorings and chart controls keep their screen positions.
- Dec 15, 2026 · Added the floating menu pill and glass Console. An empty-water click in Visor now clears the selection.
- Dec 15, 2026 · Clicking empty water now retracts Visor unless a mooring move is in progress.
- Dec 15, 2026 · Selecting a mooring opens Visor from the menu bar. An open Console stays in place. Left side now uses one third of the screen.
- Dec 15, 2026 · Added Visor at 25% height. Kept the existing number keys.
- Dec 15, 2026 · Second study. Added four positions, mouse and touch dragging, keyboard controls and placement on the chart.
