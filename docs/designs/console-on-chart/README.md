# Tideline Console · six-position motion study

**December 28, 2026 · For review.** [Open the standalone mockup](mockup.html) and select **Play tour**. Watch Left side descend, retract, then watch Right side descend. The workspace switches sides before the tour continues through Visor, Half down and Full down. Any manual input interrupts the tour. The [Tideline Console brief](../../design-system/components/Console/README.md) defines the design.

Drag the grip or choose a position icon. Click the grip to open or retract. Drag toward either side below Top Nav or use **L** and **R**. The arrow keys also work with the grip focused. Use **1**, **V**, **2**, **3** for the vertical stops. Escape cancels a drag or retracts. Reduced motion skips interpolation.

[Watch desktop](Console-desktop.mp4) · [Watch phone](Console-phone.mp4)

## Compare the same chart at every stop

| Position | Desktop · 1440 px | Phone · 390 px |
| --- | --- | --- |
| Retracted | [Desktop](screens/descent-retracted-desktop.png) | [Phone](screens/descent-retracted-phone.png) |
| Visor | [Desktop](screens/descent-visor-desktop.png) | [Phone](screens/descent-visor-phone.png) |
| Half down | [Desktop](screens/descent-half-desktop.png) | [Phone](screens/descent-half-phone.png) |
| Full down | [Desktop](screens/descent-full-desktop.png) | [Phone](screens/descent-full-phone.png) |
| Left side | [Desktop](screens/descent-left-desktop.png) | [Phone](screens/descent-left-phone.png) |
| Right side | [Desktop](screens/descent-right-desktop.png) | [Phone](screens/descent-right-phone.png) |

The entire Top Nav stays visible when retracted. Watch the fixed upper corners, the moving lower corners and the mooring markers. Select M-115, switch records, edit a staff note or try moving a mooring. All data are examples. Reload to reset. The tour and compact position buttons are review aids. On phones, the wider side workspace leaves a narrow chart strip. Retract to start a mooring move there.

## Changes

- December 28, 2026 · Added mirrored side positions, a continuous curved glass join and direct side switching.

- December 28, 2026 · Replaced the December 15 five-position study and grip menu. [Earlier screenshots and video](archive/) are historical and superseded by these frames.

## Check the study

Run `node docs/designs/console-on-chart/check.cjs` from the root with the e2e dependencies and Chromium installed. Set `CHROMIUM_PATH` to use a local browser. Set `STANDALONE_PLAYWRIGHT=1` if only the standalone Playwright package is installed. The check loads only the standalone HTML. It covers both viewport sizes, the tour, Top Nav visibility, edge alignment, keyboard input, cancellation, reduced motion and draft retention.
