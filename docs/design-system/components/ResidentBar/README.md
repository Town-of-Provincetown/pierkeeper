`ResidentBar` renders the top navigation bar for Visitors and Customers (`web/src/nav/ResidentBar.tsx`).

## Floating chart bar and solid bar

- On chart routes (`/` and `/explore` inside a town or at the root), `AppLayout` enables `floating`.
- The floating bar uses `.tideline-glass-place` and `.tideline-type`, fixed 12 px from the edges, with `ChartSearch` between the nav links and right-side controls.
- The floating bar sets Abyss and Slate ink on Clear glass, uses a magenta pill for **Create account**, passes `dark={false}` to `NotificationBell`, and renders a light mobile menu (`bg-tideline-paper/95`).
- On non-chart pages, `ResidentBar` renders the solid sea-green `OceanBar` without `ChartSearch`.

## Navigation and actions

- Inside an Authority with an approved `theme.logoUrl`, the brand link renders the Authority Logo with accessible alt text.
- Without an approved logo, the brand link shows `PierKeeperMark` and the Authority name. At the root, it shows the PierKeeper wordmark, or just the mark on small screens.
- Clicking the top-bar brand link returns to `/` across contexts (via `ContextLink` when inside a town).
- Desktop town links are Map · Available · Apply · My permits (when signed in).
- The balance pill shows only when money is owed.
- `ResidentBar` and the account menu show no **Manage harbor**, **Platform admin**, or Console links. Admins and Superusers open the Console from **Manage `<Authority>`** in `TownSheet` or on the town's harbor card.
- Below 1024 px, links and account actions move into the mobile menu.

Hand-written from `web/src/nav/ResidentBar.tsx`, `web/src/nav/OceanBar.tsx`, and `web/src/tideline/ChartSearch.tsx`.
