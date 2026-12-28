Frame a content page with padding, a centered column, an optional parent link, an Abyss title and a subtitle. Legacy pages may still use the town color.

- `backLink` is only for a real parent (a detail page back to its list). Pages do not link back to the map.
- `maxWidth` defaults to `content-width` (672px); pass a wider value for wide forms.
- Every page also sets a document title (`usePageTitle`).

Hand-written from `web/src/ui/PageShell.tsx`.
