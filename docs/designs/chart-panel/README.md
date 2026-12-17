**Date** · Dec 15, 2026<br>
**Status** · Draft for review. No application code changed.<br>
**Input** · [Issue #831](https://github.com/Town-of-Provincetown/pierkeeper/issues/831), [Mooring details](https://github.com/Town-of-Provincetown/pierkeeper/blob/c35060ef/web/src/moorings/MooringPage.tsx) and [Area details](https://github.com/Town-of-Provincetown/pierkeeper/tree/c35060ef/docs/designs/area-details)<br>
**Design system** · [Tideline](https://github.com/Town-of-Provincetown/pierkeeper/tree/c35060ef/docs/design-system)<br>
**Mockup / editable source** · [Open the standalone HTML](./mockup.html)<br>

# Staff tools over the harbor chart

**[Try the interactive mockup](https://htmlpreview.github.io/?https://github.com/Town-of-Provincetown/pierkeeper/blob/4f5b6e4ed1ef7795c3117cddb68768125ad60626/docs/designs/chart-panel/mockup.html)** via HTML Preview, a third-party service. Use sample data only.

The dark bar at the bottom controls the demonstration.
Select **Compare** to see the alternatives. Select a picture to try that version.

1. Select **Entry**. Try the attached tab or the dedicated button.
2. Select **M-115** on the chart. The panel replaces M-114 and stays half open.
3. Pull down on the handle or select **Full record**. Edit the draft staff note.
4. Select **Move on chart**. Try **Left**, **Top** and **Float**. Drag the floating heading.
5. Select open water. Check the proposed point and distance. Select **Move M-115** or **Cancel**.
6. Open the record again to check the draft and logbook.

## 1. The screens

[Entry](./screens/compare-entry-desktop.png) · [Browse and work](./screens/compare-flow-desktop.png) · [Return](./screens/compare-exit-desktop.png) · [Placement](./screens/compare-place-desktop.png) · [Outcomes](./screens/compare-end-desktop.png)

| Screen | View | Width | State | What it shows |
| --- | --- | --- | --- | --- |
| [entry-attached-desktop.png](./screens/entry-attached-desktop.png) | Chart | 1440 px | Attached tab | Pull the tab under the bar to open M-114. |
| [entry-button-desktop.png](./screens/entry-button-desktop.png) | Chart | 1440 px | Dedicated button | Select Staff tools to open M-114. |
| [browse-114-desktop.png](./screens/browse-114-desktop.png) | Browse | 1440 px | M-114 | Check the holder, vessel and position of the assigned mooring. |
| [browse-115-desktop.png](./screens/browse-115-desktop.png) | Browse | 1440 px | M-115 | The available mooring replaces M-114 in the same panel. |
| [work-desktop.png](./screens/work-desktop.png) | Work | 1440 px | Top bar | Read the logbook or edit the draft. Use Back to chart in the top bar. |
| [work-strip-desktop.png](./screens/work-strip-desktop.png) | Work | 1440 px | Return strip | Select the labeled strip to return to the chart. |
| [chart-return-desktop.png](./screens/chart-return-desktop.png) | Chart | 1440 px | After work | M-115 stays selected. |
| [place-left-desktop.png](./screens/place-left-desktop.png) | Placement | 1440 px | Left | The panel leaves the full height of the chart on the right. |
| [place-top-desktop.png](./screens/place-top-desktop.png) | Placement | 1440 px | Top | The panel keeps the full width of the chart below. |
| [place-floating-desktop.png](./screens/place-floating-desktop.png) | Placement | 1440 px | Floating | Drag the heading to move the panel. |
| [place-preview-desktop.png](./screens/place-preview-desktop.png) | Placement | 1440 px | Preview | Compare the proposed point with the current position. |
| [place-invalid-desktop.png](./screens/place-invalid-desktop.png) | Placement | 1440 px | Invalid point | Choose open water after selecting the shore or a pier. |
| [position-saved-desktop.png](./screens/position-saved-desktop.png) | Browse | 1440 px | Confirmed | The chart shows the new position. The draft stays with M-115. |
| [position-cancelled-desktop.png](./screens/position-cancelled-desktop.png) | Browse | 1440 px | Canceled | M-115 keeps its original position and the draft. |
| [browse-index-desktop.png](./screens/browse-index-desktop.png) | Browse | 1440 px | Moorings | Choose either record from the list. |
| [browse-loading-desktop.png](./screens/browse-loading-desktop.png) | Browse | 1440 px | Loading | The chart stays visible while the record loads. |
| [browse-empty-desktop.png](./screens/browse-empty-desktop.png) | Browse | 1440 px | Unavailable | The panel invites staff to choose a different mooring. |
| [browse-error-desktop.png](./screens/browse-error-desktop.png) | Browse | 1440 px | Error | Retry without leaving the chart. |
| [work-long-note-desktop.png](./screens/work-long-note-desktop.png) | Work | 1440 px | Long draft | Scroll within the staff note to review the full draft. |
| [entry-attached-phone.png](./screens/entry-attached-phone.png) | Chart | 390 px | Attached tab | Pull the tab under the bar to open M-114. |
| [entry-button-phone.png](./screens/entry-button-phone.png) | Chart | 390 px | Dedicated button | Select Staff tools to open M-114. |
| [browse-114-phone.png](./screens/browse-114-phone.png) | Browse | 390 px | M-114 | Check the holder, vessel and position of the assigned mooring. |
| [browse-115-phone.png](./screens/browse-115-phone.png) | Browse | 390 px | M-115 | The available mooring replaces M-114 in the same panel. |
| [work-phone.png](./screens/work-phone.png) | Work | 390 px | Top bar | Read the logbook or edit the draft. Use Back to chart in the top bar. |
| [work-strip-phone.png](./screens/work-strip-phone.png) | Work | 390 px | Return strip | Select the labeled strip to return to the chart. |
| [chart-return-phone.png](./screens/chart-return-phone.png) | Chart | 390 px | After work | M-115 stays selected. |
| [place-left-phone.png](./screens/place-left-phone.png) | Placement | 390 px | Left | The panel leaves the full height of the chart on the right. |
| [place-top-phone.png](./screens/place-top-phone.png) | Placement | 390 px | Top | The panel keeps the full width of the chart below. |
| [place-floating-phone.png](./screens/place-floating-phone.png) | Placement | 390 px | Floating | Drag the heading to move the panel. |
| [place-preview-phone.png](./screens/place-preview-phone.png) | Placement | 390 px | Preview | Compare the proposed point with the current position. |
| [place-invalid-phone.png](./screens/place-invalid-phone.png) | Placement | 390 px | Invalid point | Choose open water after selecting the shore or a pier. |
| [position-saved-phone.png](./screens/position-saved-phone.png) | Browse | 390 px | Confirmed | The chart shows the new position. The draft stays with M-115. |
| [position-cancelled-phone.png](./screens/position-cancelled-phone.png) | Browse | 390 px | Canceled | M-115 keeps its original position and the draft. |
| [browse-index-phone.png](./screens/browse-index-phone.png) | Browse | 390 px | Moorings | Choose either record from the list. |
| [browse-loading-phone.png](./screens/browse-loading-phone.png) | Browse | 390 px | Loading | The chart stays visible while the record loads. |
| [browse-empty-phone.png](./screens/browse-empty-phone.png) | Browse | 390 px | Unavailable | The panel invites staff to choose a different mooring. |
| [browse-error-phone.png](./screens/browse-error-phone.png) | Browse | 390 px | Error | Retry without leaving the chart. |
| [work-long-note-phone.png](./screens/work-long-note-phone.png) | Work | 390 px | Long draft | Scroll within the staff note to review the full draft. |
| [compare-entry-desktop.png](./screens/compare-entry-desktop.png) | Entry | 1440 px | Comparison | Compare the attached tab and dedicated button. |
| [compare-flow-desktop.png](./screens/compare-flow-desktop.png) | Browse | 1440 px | Comparison | Follow M-114 and M-115 from browsing through work and back. |
| [compare-exit-desktop.png](./screens/compare-exit-desktop.png) | Return | 1440 px | Comparison | Compare the labeled strip with the top bar control. |
| [compare-place-desktop.png](./screens/compare-place-desktop.png) | Placement | 1440 px | Comparison | Compare three positions for the same panel. |
| [compare-end-desktop.png](./screens/compare-end-desktop.png) | Outcome | 1440 px | Comparison | Compare a preview with the results of confirming and canceling. |

## 2. Main design decisions

1. **Try the dedicated button first.** Staff tools and Back to chart occupy the same spot. The attached tab shows how to pull down but covers more water.
2. **Keep one selection.** In the half-open view, a mooring changes the record. Empty chart space closes it. Dragging pans the chart.
3. **Keep the lower strip.** In the full view, select the strip to return. Compare a label on the strip with a label in the bar.
4. **Change the click during placement.** Open water previews a point. The original point stays visible until staff confirm. A drag still pans.
5. **Keep the draft.** Confirm and Cancel both return to the half-open record. Only confirmation moves the marker and adds a logbook entry.
6. **Try the top panel first on phones.** It leaves room for the chart across the screen. The left panel crowds the two markers.
7. **Compare working space on desktop.** At 1440 × 900, the left panel leaves 72% of the screen uncovered. The top panel leaves 73%. The floating panel leaves 80%. These estimates subtract the bar and panel rectangles. They include space under the small chart controls. A floating panel can still cover the target.

## 3. Tweaks

- Select the dark bar's **Browse**, **Work** or **Place** shortcut to start a step. Use **Compare** for the alternatives.
- Use the mouse wheel or the zoom buttons. The arrow button recenters the moorings. Press Escape to cancel a move or close a record.
- Open the HTML with `?scene=attached` or `?scene=button`. Use `?scene=browse&id=115` to show the second record.
- Use `?scene=work&exit=strip` or `?scene=work&exit=bar` to compare ways to return.
- Other scenes include `left`, `top`, `float`, `preview`, `invalid`, `placed`, `cancelled`, `index`, `empty`, `loading` and `error`.
- Append `&clean=1` to hide the review bar. Reload to restore the sample data.

## 4. Fits with

The study keeps the chart active under the record while browsing. The [current desk](https://github.com/Town-of-Provincetown/pierkeeper/tree/c35060ef/docs/designs/console) uses a still chart.
The [Tideline components](https://github.com/Town-of-Provincetown/pierkeeper/tree/c35060ef/web/src/tideline) supply the mark, state glyphs, facts, detail layout, type and colors.
The [navigation files](https://github.com/Town-of-Provincetown/pierkeeper/tree/c35060ef/web/src/nav) supply the section headings and staff labels.
The HTML includes their rendered markup. The drawer, placement controls, chart and review bar are specific to this study.

## 5. Not designed yet

The study covers two moorings. Other staff pages appear only as navigation labels.
It does not connect to accounts, a live chart or town records. An implementation needs permission checks and server validation of positions.
The exercise tests interaction choices. It does not establish which option staff prefer.

## 6. Data in the mockups

The harbor drawing, positions, distances, depths, names and histories are illustrative. Do not use the chart for navigation.
The records reuse the M-114 and M-115 examples from Area details. All edits stay in memory until reload.

## 7. Changes

- Dec 15, 2026 · Version 1. Added the interactive study, five comparison boards and nineteen views at each width.
