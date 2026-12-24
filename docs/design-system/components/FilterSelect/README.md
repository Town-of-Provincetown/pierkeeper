# FilterSelect

One drop-down filter in the Filter Bar of a List Page. Source: `web/src/ui/FilterSelect.tsx`.

| Prop | Meaning |
|---|---|
| `label` | The accessible name, such as "Filter incident type" |
| `allLabel` | The first choice, which removes the filter, such as "All types" |
| `value` | The current value. An empty text means no filter |
| `options` | The choices: `value` and `label` |
| `onChange` | Gets the new value, or `null` for no filter |

Paper background, Line border, Abyss text. The control is 44 px high on a phone.
