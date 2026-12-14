# Request a mooring (Depth 2 Task)

**Date:** Dec 7, 2026
**Status:** Implementation brief for issue #346. Application code moves `/apply` to `TaskShell`.
**Input:** `docs/designs/tideline/screens/layers-desktop.png` (Depth 2 Task) and `docs/design-system/brief.md` (sections 3 and 4).
**Design system:** `docs/design-system/`.

This folder defines the Depth 2 frosted-glass task layout for requesting a mooring or permit. The visual specification comes from `docs/designs/tideline/README.md` (`screens/layers-desktop.png`).

## 1. Layout and depth

Depth 2 (`Task`) places one focused workflow over a stopped chart:

1. `TaskShell` wraps `<main>` with `.tideline-surface` and `.tideline-type`.
2. `ChartBackdrop` renders the full-bleed Tideline chart behind the task card.
3. `.tideline-veil-task` applies a 10 px blur and a 34% fog veil over the chart.
4. A centered `.tideline-glass-task` card (`max-w-2xl`, `rounded-2xl`, `border-tideline-line`, `p-6 sm:p-8`) holds the workflow.

The chart under Depth 2 does not pan or zoom while the Customer works.

## 2. Header and step indicator

The task card opens with these elements in order:

- **Back link (optional):** `← <backLabel>` (`← Back to harbor` by default) in `text-tideline-slate`, minimum 44 px tall for touch use.
- **Brand and step row:** `PierKeeperMark` on the left, and the step eyebrow on the right.
- **Step eyebrow:** `Step X of 3 · <label>` in `tideline-tabular text-tideline-magenta font-medium`.
- **Title and subtitle:** `<h1>` in `text-2xl font-semibold text-tideline-abyss`, plus an optional subtitle in `text-tideline-slate`.
- **Progress bar (decorative):** Three horizontal bars (`aria-hidden="true"`) below the header. Completed steps use `bg-tideline-magenta` and future steps use `bg-tideline-line`.

## 3. Live step mapping in `Apply`

`Apply` derives the live step from `usePermitChoice` (`c`) without modifying the shared form:

| Step | Label | Condition from `usePermitChoice` |
|---|---|---|
| 1 | `Pick a permit` | `!c.type` (no permit type is selected yet). |
| 2 | `Pick a mooring or spot` | `c.type` is selected and a required mooring or inventory spot is not picked yet. |
| 3 | `Vessel and details` | Spatial selection is complete or not required, so the Customer enters boat and profile details. |

## 4. Accessibility and motion

- `.tideline-glass-task` uses Paper (`#FBFCFB`) at 86% opacity, which maintains WCAG 2.2 AA contrast over chart marks.
- Interactive links use a 2 px `outline-tideline-magenta` focus ring (`focus-visible`).
- `tideline.css` disables backdrop blur under `prefers-reduced-transparency: reduce` and disables transitions under `prefers-reduced-motion: reduce`.
- Deep-link warnings (`unknownSlug`) render inline inside `Notice` with a Tideline border and high-contrast text.

## 5. Fits with

- **Design brief (`docs/design-system/brief.md`):** Follows Depth 2 Frosted glass in section 4 and role terms (**Customer**, **Visitor**, **Admin**) in section 7.
- **Tideline concept (`docs/designs/tideline/README.md`):** Adapts the Depth 2 task card to wrap the shared `ApplyQuickForm`.

## 6. Changes

- Dec 7, 2026: created Depth 2 Task design brief for `#346` from `docs/designs/tideline/` and `docs/design-system/brief.md`.
