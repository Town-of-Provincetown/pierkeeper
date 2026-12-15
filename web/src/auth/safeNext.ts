import type { NavigateFunction } from "react-router";
import { tenantSlugFromPath } from "../tenant/base";
import { canonicalHref, currentSlug, switchContext } from "../tenant/context";

// safeNext accepts only a same-app relative path (starts with a single "/"), guarding
// against open redirects, backslashes ("/\evil.com"), and protocol-relative ("//evil.com") targets;
// anything else becomes "/". Shared by Login and Register so a post-auth detour (e.g. ?next=/invoices/x)
// survives either door.
export function safeNext(raw: string | null): string {
  if (!raw || !raw.startsWith("/") || raw.startsWith("//") || raw.includes("\\")) {
    return "/";
  }
  try {
    const parsed = new URL(raw, "https://pierkeeper.invalid");
    if (parsed.origin !== "https://pierkeeper.invalid") return "/";
  } catch {
    return "/";
  }
  return raw;
}

// leavesRootRouter is true when `next` names a town. A town path is outside the base path
// of the root router.
export function leavesRootRouter(next: string): boolean {
  return tenantSlugFromPath(next) !== null;
}

// goNext sends the person to `next` after sign-in. `next` is a full address: it names its town,
// or it is a root page. A page of another context (a town, from the root sign-in) is a move with
// switchContext, so the app does not load again. A page of this context is a router move.
// With `replace`, the page that sent the person (a used set-password link) leaves the history.
export function goNext(nav: NavigateFunction, next: string, opts?: { replace?: boolean }): void {
  const target = canonicalHref(next);
  const slug = tenantSlugFromPath(target.split(/[?#]/)[0]);
  if (slug !== currentSlug()) {
    switchContext(target, opts);
    return;
  }
  // The router of this town adds the base path again, so it gets the path inside the town.
  nav(slug ? target.slice(slug.length + 1) || "/" : target, opts);
}

// rootAuthHref is the root sign-in page that a town sends its visitor to. The query stays, so a
// set-password link keeps its token. A `next` without a town is a page of this town, so it
// gets the base path of the town. A missing or unsafe `next` becomes the root of the town.
export function rootAuthHref(page: string, search: string, basePath: string): string {
  const q = new URLSearchParams(search);
  const next = q.get("next");
  if (!next || safeNext(next) !== next) q.set("next", basePath + "/");
  else if (!leavesRootRouter(next)) q.set("next", basePath + next);
  return `/${page}?${q.toString()}`;
}

// authPageHref is the root sign-in page ("login" or "register") with `next`. A town's top bar
// uses it in a ContextLink, so the visitor comes back to the page that they were on. The
// guards build the same shape (guards.tsx, loginRedirect).
export function authPageHref(page: "login" | "register", next: string): string {
  return `/${page}?next=${encodeURIComponent(next)}`;
}
