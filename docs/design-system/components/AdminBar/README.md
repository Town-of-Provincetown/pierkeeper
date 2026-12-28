The Tideline Depth 3 Console header inside the hovering Console sheet (`web/src/nav/AdminNav.tsx`): "{municipality or PierKeeper} · Console", the `+ Issue a permit` (Chart magenta) and `+ Sell a Product` shortcuts, the admin notification bell, the signed-in email, and the `×` ("Return to chart") button.

- The sheet header sits on Paper (`#FBFCFB` at 80% over `.tideline-glass-desk`) with a 1 px Line (`#D9E0E0`) bottom border and Abyss (`#0D1B1E`) text, and hides in print (`print:hidden`).
- The title shows `{tenant.name}` in a town or `PierKeeper` at the root, paired with an Abyss `Console` badge.
- Inside an Authority with an approved `theme.logoUrl`, `AuthorityLogo` renders the logo beside the title. Without an approved logo, it falls back to `PierKeeperMark` and the Authority name. At the root, use the PierKeeper wordmark or just the mark on small screens.
- `+ Issue a permit` (`/console/issue`) uses Chart magenta (`#C8197C`, hover `#A8146A`) with white text. `+ Sell a Product` (`/console/sell`) shows only with the `sales.record` permission and uses a Paper surface with a Line border and Abyss text. Neither shows on the root Console.
- The notification bell (`tone="tideline"`) lists the municipality's action items with Tideline Slate (`#3F5157`) icon ink, Fog (`#EDF0EF`) hover, and a Chart magenta badge.
- Focus rings inside `.tideline-console-sheet` use a 2 px Chart magenta outline offset by 2 px.
- Clicking `×` ("Return to chart"), clicking the frosted `.tideline-veil-desk` margin, or pressing `Esc` returns to `"/"` (the harbor chart or Region chart).
- On a 390 px phone, a menu toggle opens `AdminSidebar` as an overlay drawer inside the sheet with a tap-outside scrim, while the shortcuts and email hide.

Hand-written from `web/src/nav/AdminNav.tsx`, `web/src/nav/AdminNav.css`, `web/src/nav/AppLayout.tsx`, and `web/src/nav/NotificationBell.tsx` (#349).
