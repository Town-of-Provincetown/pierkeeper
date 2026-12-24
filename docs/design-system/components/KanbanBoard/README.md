# KanbanBoard

One column for each status, in order. Source: `web/src/ui/KanbanBoard.tsx`. Incidents uses it.
Use it only when the values of the status exclude one another and follow one another.
The status of a private aid to navigation does not qualify.

| Prop | Meaning |
|---|---|
| `label` | The accessible name of the board |
| `columns` | The statuses, in order: `value` and `label` |
| `items` | Every record that matches the Filter Bar, not one page |
| `getColumn`, `getRowId` | The status and the id of a record |
| `renderCard` | The same card that the list shows on a phone |

A column has a Deep background, a Line border and a count. An empty column says "None".
The columns are side by side on a wide screen and stacked on a phone.
A person cannot drag a card. The status changes on the page of the record.
