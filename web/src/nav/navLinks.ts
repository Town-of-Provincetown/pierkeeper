// The navigation, defined once. Two areas, kept apart on purpose:
//   resident — what a person does for themselves (the map, applying, their permits and boats);
//   admin    — what a harbormaster does for the municipality.
// An Admin enters the Console from "Manage <Authority>" on TownSheet or on the town's harbor
// card, and the admin area has its own look plus an "Exit admin" link back.

export type NavArea = "resident" | "admin" | "none";

// NavItem is one link. `badge` opts the link into a count: "open" = applications awaiting
// review, "inbox" = unread conversations, "action" = items needing the harbormaster.
// `activeFor` lists extra paths or query patterns that mark the link as the current page.
// `defaultQuery` fills in omitted query parameters when the bare path defaults to one tab.
// `permission` hides the link from an admin who does not hold that permission.
export type NavItem = {
  to: string;
  label: string;
  badge?: "open" | "inbox" | "action";
  defaultQuery?: Record<string, string>;
  activeFor?: string[];
  exclude?: string[];
  permission?: string;
  menuKey?: string;
};

export const RESIDENT_LINKS: NavItem[] = [
  { to: "/", label: "Map" },
  { to: "/available", label: "Available" },
  { to: "/apply", label: "Apply" },
];

// Shown only to a signed-in person.
export const RESIDENT_SIGNED_IN_LINKS: NavItem[] = [
  { to: "/applications", label: "My permits", activeFor: ["/permits/", "/invoices/"] },
  { to: "/account/messages", label: "Messages", badge: "inbox" },
];

// The account menu (a signed-in person on a municipality host).
export const ACCOUNT_LINKS: NavItem[] = [
  { to: "/account", label: "My account" },
  { to: "/account/payments", label: "Payments" },
  { to: "/account/profile", label: "My profile" },
  { to: "/account/vessels", label: "My vessels" },
  { to: "/account/insurance", label: "My insurance" },
  { to: "/account/documents", label: "My documents" },
];

export type AdminSection = "Helm Station" | "Manifest" | "Engine Room" | "Platform" | "Compliance" | "Tracker";
export type AdminNavGroup = { heading: AdminSection; links: NavItem[] };

export const ADMIN_GROUPS: AdminNavGroup[] = [
  {
    heading: "Helm Station",
    links: [
      { to: "/console/activity", label: "Logbook", activeFor: ["/console/incidents"] },
      { to: "/console/desk", label: "Needs you", badge: "action" },
      { to: "/console/issue", label: "Issue a permit" },
      { to: "/console/sell", label: "Sell a Product", permission: "sales.record" },
      {
        to: "/console/permits?tab=queue",
        label: "Review Applications",
        badge: "open",
        defaultQuery: { tab: "queue" },
        activeFor: ["/console/applications/", "/console/invoices/", "/console/permits?tab=payments"],
      },
      { to: "/console/messages", label: "Send Messages", badge: "inbox" },
    ],
  },
  {
    heading: "Manifest",
    links: [
      { to: "/console/accounting", label: "Accounting" },
      { to: "/console/users", label: "People" },
      { to: "/console/vessels", label: "Vessels" },
      { to: "/console/moorings", label: "Moorings" },
      { to: "/console/areas", label: "Fields & areas" },
      { to: "/console/waitlists", label: "Waitlists", activeFor: ["/console/permits?tab=waitlists"] },
      { to: "/console/permits?tab=permits", label: "Permits & applications", activeFor: ["/console/permits/"] },
      { to: "/console/patons", label: "PATONs" },
    ],
  },
  {
    heading: "Engine Room",
    links: [
      { to: "/console/harbor", label: "Harbor settings" },
      { to: "/console/security", label: "Sign-in security" },
      { to: "/console/finances", label: "Finances" },
      // One entry for permits and the locations they sell (issue #279). The Locations tab of
      // the Permits page lives at /console/inventory, so those pages mark this entry too.
      { to: "/console/permit-types", label: "Permits", activeFor: ["/console/inventory"] },
      { to: "/console/products", label: "Manage Products" },
      { to: "/console/vessel-types", label: "Set up Vessels" },
      { to: "/console/profile-fields", label: "Edit Applications" },
      { to: "/console/schema", label: "Schema" },
    ],
  },
];

export const menuDestination = (link: NavItem) => link.menuKey ?? link.to;
export const inventoryMenuKey = (municipality: string, rootId: string) => `inventory:${municipality}:${rootId}`;
export const inventoryMenuEntry = (entry: string) => /^inventory:[a-z0-9][a-z0-9-]*:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(entry);

export const PLATFORM_GROUP: AdminNavGroup = {
  heading: "Platform",
  links: [
    { to: "/console/authorities", label: "Authority" },
    { to: "/console/platform/schema", label: "Schema" },
    { to: "/console/platform/people", label: "User Accounts" },
    { to: "/console/platform/two-factor", label: "Two-factor sign-in" },
    { to: "/console/platform/map-catalogs", label: "Map catalogs" },
  ],
};

// The town's security program (201 CMR 17.00, #266). Super users only, like Platform.
export const COMPLIANCE_GROUP: AdminNavGroup = {
  heading: "Compliance",
  links: [
    { to: "/console/compliance", label: "Overview" },
    { to: "/console/compliance/program", label: "Program" },
    { to: "/console/compliance/evidence", label: "Evidence" },
    { to: "/console/compliance/providers", label: "Providers" },
    { to: "/console/compliance/devices", label: "Devices" },
    { to: "/console/compliance/training", label: "Training" },
    { to: "/console/compliance/offboarding", label: "Offboarding" },
    { to: "/console/compliance/incidents", label: "Incidents and drills" },
    { to: "/console/compliance/monitoring", label: "Monitoring" },
  ],
};

// The tracker of bugs and feature requests about PierKeeper (#301, #491). Super users only.
export const TRACKER_GROUP: AdminNavGroup = {
  heading: "Tracker",
  links: [
    { to: "/console/tracker", label: "Items", exclude: ["/console/tracker/progress"] },
    { to: "/console/tracker/progress", label: "Progress" },
  ],
};

// navAreaForPath gives the area for a path. The URL decides the context, never who the
// viewer is: /console/* (and legacy /admin/*) is console work, everything else is resident.
export function navAreaForPath(pathname: string): NavArea {
  return pathname === "/console" || pathname.startsWith("/console/") ||
    pathname === "/admin" || pathname.startsWith("/admin/")
    ? "admin"
    : "resident";
}

function matchesPattern(
  pattern: string,
  pathname: string,
  search: string,
  defaultQuery?: Record<string, string>,
  exactRoot = false,
): boolean {
  const qIdx = pattern.indexOf("?");
  if (qIdx >= 0) {
    const patPath = pattern.slice(0, qIdx);
    const patQuery = new URLSearchParams(pattern.slice(qIdx + 1));
    if (pathname !== patPath) return false;
    const actual = new URLSearchParams(search);
    for (const [k, v] of patQuery.entries()) {
      if (actual.has(k)) {
        if (actual.get(k) !== v) return false;
      } else if (defaultQuery?.[k] !== v) {
        return false;
      }
    }
    return true;
  }
  if (exactRoot && pattern === "/") return pathname === "/";
  if (pattern.endsWith("/")) return pathname.startsWith(pattern);
  return pathname === pattern || pathname.startsWith(pattern + "/");
}

// isActive tells if a link names the current page. When a pattern includes a ?query, it
// compares those query values (using defaultQuery when omitted from the URL). Otherwise it
// matches whole segments so /console/permits is not active on /console/permit-types.
export function isActive(item: NavItem, pathname: string, search = ""): boolean {
  if ((item.exclude ?? []).some((p) => matchesPattern(p, pathname, search))) return false;
  if (matchesPattern(item.to, pathname, search, item.defaultQuery, true)) return true;
  return (item.activeFor ?? []).some((p) => matchesPattern(p, pathname, search));
}
