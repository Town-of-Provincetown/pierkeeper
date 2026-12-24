# DisplayModeSwitch

The switch between the ways to show one list. Source: `web/src/ui/DisplayModeSwitch.tsx`.
Moorings and Fields & areas offer **List** and **Map**. Incidents offers **List** and **Kanban**.

| Prop | Meaning |
|---|---|
| `mode` | The current mode |
| `options` | The modes: `value` and `label`. List is always first |
| `onChange` | Gets the new mode. Keep the mode in the page address |

The current mode has an Abyss background and white text, and `aria-pressed`. Other modes use Slate text.
