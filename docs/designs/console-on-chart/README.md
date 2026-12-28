# Tideline Console · desktop and phone motion

**For review.** [Open the standalone mockup](mockup.html) and select **Play tour**. Any manual input interrupts playback. The [Tideline Console brief](../../design-system/components/Console/README.md) defines the design.

**Phone** · Drag down or up, select a position icon or use **1**, **V**, **2**, **3** for Retracted, Visor, Half down and Full down. Click the grip to open or retract. Escape cancels a drag or retracts. Reduced motion skips interpolation.

**Desktop** · Start the tour to see the phone Full down interface descend from either end of Top Nav. Drag toward an edge, choose a side icon or press **L** or **R**. The arrow keys also work with the grip focused. Compare the left and right screenshots with phone Full down.

[Watch desktop](Console-desktop.mp4) · [Watch phone](Console-phone.mp4)

## Compare the same chart at every stop

| Position | Desktop · 1440 px | Phone · 390 px |
| --- | --- | --- |
| Retracted | [Desktop](screens/descent-retracted-desktop.png) | [Phone](screens/descent-retracted-phone.png) |
| Visor | [Desktop](screens/descent-visor-desktop.png) | [Phone](screens/descent-visor-phone.png) |
| Half down | [Desktop](screens/descent-half-desktop.png) | [Phone](screens/descent-half-phone.png) |
| Full down | [Desktop](screens/descent-full-desktop.png) | [Phone](screens/descent-full-phone.png) |
| Left side | [Desktop](screens/descent-left-desktop.png) | Desktop only |
| Right side | [Desktop](screens/descent-right-desktop.png) | Desktop only |

The entire Top Nav stays visible when retracted. Watch the fixed upper corners, the moving lower corners and the mooring markers. Select M-115, switch records, edit a staff note or try moving a mooring. All data are examples. Reload to reset. The tour and compact position buttons are review aids.

## Changes

- December 28, 2026 · Removed phone side positions and reused the phone workspace on both desktop sides.

- December 28, 2026 · Added mirrored side positions, a continuous curved glass join and direct side switching.

- December 28, 2026 · Replaced the December 15 five-position study and grip menu. [Earlier screenshots and video](archive/) are historical and superseded by these frames.

## Check the study

Run `node docs/designs/console-on-chart/check.cjs` from the root with the e2e dependencies and Chromium installed. Set `CHROMIUM_PATH` to use a local browser. Set `STANDALONE_PLAYWRIGHT=1` if only the standalone Playwright package is installed. The check loads only the standalone HTML. It covers both viewport sizes, the tour, Top Nav visibility, edge alignment, keyboard input, cancellation, reduced motion and draft retention.
