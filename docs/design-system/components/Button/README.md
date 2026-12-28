# Tideline button

Primary uses Chart magenta (#C8197C), white text and #A8146A on hover. Secondary uses Paper, a Line border and Abyss text. Follow [interaction states](../../interactions.md#states-and-motion).

**Implementation gap.** The legacy shared Button still reads the municipality color. Use the Tideline primary treatment for new designs.

- Use **one primary** per form or panel, for the action that moves the person forward. Use secondary for Cancel and side actions.
- Label it with what happens, with the amount when money moves: "Issue permit · collect $40.00".
- `size="sm"` for dense panels (the admin side menu, card action rows).
- The consumer provides the label (children), `onClick` or `type="submit"`, and any native button props.
- A React `ref` reaches the native button for focus restoration, including the vessel photo viewer.
- Check contrast in every state, including legacy callers.

Hand-written from `web/src/ui/Button.tsx`.
