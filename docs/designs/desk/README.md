# Administrator's Desk: "Needs you"

**Date:** Dec 9, 2026
**Status:** Implementation brief for issue #348.
**Input:** `docs/designs/tideline/screens/layers-desktop.png` (Depth 3 Desk) and `docs/design-system/brief.md`.

This folder defines the contents of the Administrator’s Desk inside the [Tideline Console](../../design-system/components/Console/README.md).

## 1. Layout and depth

- Keep the existing chart mounted and render the Desk in the scrolling Console body.
- The page header shows **"Needs you · N"** with `.tideline-tabular` count in Chart magenta (`#C8197C`) when items need a decision, and a **Return to live chart** button that opens `/` in one click.

## 2. Aggregated sources and inline history

`GET /api/v1/admin/action-items` aggregates four sources for the active town:

1. **Applications:** Applications awaiting review, permits missing a permit number, and failed bank payments.
2. **Messages:** Unread applicant messages and unread vessel threads.
3. **PATON alerts:** Private aids to navigation whose latest check is `off_station`, `missing`, or `damaged`.
4. **Invoices:** Open invoices issued more than 30 days ago with a positive balance due.

Each item card uses Paper (`bg-tideline-paper`) on Fog (`bg-tideline-fog`) with a `1 px` Line (`border-tideline-line`) border:

- The left column shows `StateGlyph`, category label, title, detail, and the primary action link (`Open →`).
- The right column (stacked below on `390 px` phones) shows the item's recent history next to the action without a search.

## 3. Filtering

Category filter chips (`All`, `Applications`, `Messages`, `PATON alerts`, `Invoices`) let the harbormaster narrow the list by source, each showing its count in `.tideline-tabular`.

## 4. Changes

- Dec 9, 2026: created design brief for `#348`.
