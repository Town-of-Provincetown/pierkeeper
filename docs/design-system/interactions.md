# Tideline controls and motion

Use these defaults across PierKeeper. Each [component](components/) adds its own state, input and layout details. The [foundations](brief.md) define the palette and type.

## Choose a control

| Intent | Component | Behavior |
| --- | --- | --- |
| Commit a change | [Button](components/Button/README.md) | Name the outcome, show the amount when money moves, allow one primary action per panel. |
| Navigate | Link or breadcrumb | Use a real destination and preserve browser Back. Mark the current page. |
| Change a view | [Tabs](components/Tabs/README.md) or [Segmented](components/Segmented/README.md) | Tabs change panels. A radio group selects one value. Show selection with shape and an accessible state. |
| Enter or narrow data | [TextField](components/TextField/README.md), [FilterSelect](components/FilterSelect/README.md) | Keep the label visible, explain errors beside the field and preserve input on failure. |
| Offer additional actions | [ActionMenu](components/ActionMenu/README.md) | Open from a named button. Escape closes the menu and restores focus. |
| Ask for a decision | [Dialog](components/Dialog/README.md) | Name the dialog, keep focus inside, make cancellation clear and restore focus on close. |
| Show progress or a result | [SaveStatus](components/SaveStatus/README.md), [Flash](components/Flash/README.md), [Notice](components/Notice/README.md) | Announce changes without moving focus. Keep errors available until resolved or dismissed. |
| Compare or inspect records | [SortableTable](components/SortableTable/README.md), [RecordCard](components/RecordCard/README.md) | Announce sort direction. Keep row navigation distinct from embedded actions. |
| Work over the chart | [Console](components/Console/README.md) | Move one edge, preserve map and draft state and provide a button alternative to dragging. |

## States and motion

Use Paper, Line and Abyss for ordinary controls. Use Chart magenta for primary actions and visible focus. Use a 2 px focus outline with 2 px offset. Show a selected or pressed state with an icon, underline or shape and its corresponding native or ARIA state. Hover can add emphasis. Every action must also work with touch and keyboard.

Keep the label readable while busy. Prevent duplicate submissions. Explain unavailable actions. Empty results offer a way to change filters. On failure identify the problem and a recovery action. Avoid moving the page or stealing focus for background updates.

Use immediate feedback for presses and validation. Animate only to explain where an element came from or where it went. Keep the origin anchored, allow interruption, reverse from the current position and honor reduced motion. Drag tracks input directly. Component-specific timings live with the component, including [Console motion](components/Console/README.md#motion-and-input).

## Adding or revising a control

Document its purpose, anatomy, tokens, variants, state transitions, timing, focus order and keyboard, pointer and touch behavior. Include narrow and wide layouts, reduced motion, failure and recovery where relevant. Link its implementation and tests. Add the entry to the [catalog](components/README.md) before introducing a second pattern for the same task. Identify proposals and legacy exceptions explicitly.
