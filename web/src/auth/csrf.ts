import { createApiClient } from "@harbor/core";
import { getPurchaseToken, tokenRoute } from "./purchaseToken";
import { noteFailedRequestId } from "../lib/errorReporter";
import { SLUG } from "../tenant/base";
import { currentBasePath, currentSlug } from "../tenant/context";

type ApiClient = ReturnType<typeof createApiClient>;

let csrfToken: string | null = null;

async function ensureCsrf(): Promise<string> {
  if (csrfToken) return csrfToken;
  const { data } = await api.GET("/auth/csrf");
  csrfToken = data?.token ?? "";
  return csrfToken;
}

// Call after logout (the session — and its CSRF token — is gone).
export function resetCsrf() {
  csrfToken = null;
}

// Exposes the session's CSRF token for requests the openapi-fetch client can't model
// (e.g. multipart FormData uploads, which must be sent via plain fetch). Fetches/caches
// it the same way the client's onRequest middleware does.
export function csrfToken_(): Promise<string> {
  return ensureCsrf();
}

// ── Signed-out detection ──────────────────────────────────────────────────────
// The signed-in state is read once, when the app loads. If the server session ends while
// the tab stays open (a sign-out elsewhere, the idle timeout), nothing would tell the app
// until a save failed. So every 401 from the API, other than from the endpoints where a 401
// is a normal answer, is reported here; AuthProvider listens and signs the app out, and the
// guards redirect to /login at once.
const EXPECTED_401 = ["/auth/me", "/auth/login", "/auth/csrf"];

const unauthorizedListeners = new Set<() => void>();

/** Register a listener for "the session is gone". Returns the unsubscribe function. */
export function onUnauthorized(fn: () => void): () => void {
  unauthorizedListeners.add(fn);
  return () => unauthorizedListeners.delete(fn);
}

/** Report a 401 from a request made outside the shared client (a multipart upload). */
export function signalUnauthorized(path: string) {
  if (EXPECTED_401.some((p) => path.endsWith(p))) return;
  // A guest paying with a purchase token has no session to lose: an expired token answers
  // 401 on purpose, and the page says "This purchase expired", not "signed out".
  if (getPurchaseToken() && tokenRoute(path)) return;
  for (const fn of unauthorizedListeners) fn();
}

// ── End of a session ──────────────────────────────────────────────────────────
// Work that runs above AuthProvider goes on when the person opens another page or town, such as
// a CSV export. It must stop when that person's session ends: the next person can use the same
// computer. AuthProvider reports a sign-out, an expired session and a change of person here.
const sessionEndListeners = new Set<() => void>();

/** Register a listener for "the session of this person ended". Returns the unsubscribe function. */
export function onSessionEnd(fn: () => void): () => void {
  sessionEndListeners.add(fn);
  return () => sessionEndListeners.delete(fn);
}

/** Report that the session of the person ended. A change of town is not an end. */
export function signalSessionEnd() {
  for (const fn of sessionEndListeners) fn();
}

// ── Two-factor step needed ────────────────────────────────────────────────────
// A request in a place whose policy needs a stronger session answers 403 with field
// "two_factor" (#634). AuthProvider listens, reads /auth/me again, and the layout shows the
// check or the setup in place of the page.
const twoFactorListeners = new Set<() => void>();

/** Register a listener for "this session needs a second factor here". Returns the unsubscribe function. */
export function onTwoFactorRequired(fn: () => void): () => void {
  twoFactorListeners.add(fn);
  return () => twoFactorListeners.delete(fn);
}

function signalTwoFactor(response: Response) {
  void response
    .clone()
    .json()
    .then((body: { field?: string } | null) => {
      if (body?.field === "two_factor") for (const fn of twoFactorListeners) fn();
    })
    .catch(() => undefined);
}

// The backend requires an X-CSRF-Token header (matching the session's token, obtained from
// GET /auth/csrf) on all unsafe methods. Every client below carries this middleware.
const middleware: Parameters<ApiClient["use"]>[0] = {
  async onRequest({ request }) {
    const method = request.method.toUpperCase();
    if (method !== "GET" && method !== "HEAD" && method !== "OPTIONS") {
      request.headers.set("X-CSRF-Token", await ensureCsrf());
    }
    const held = getPurchaseToken();
    if (held && tokenRoute(new URL(request.url).pathname)) {
      request.headers.set("X-Purchase-Token", held.token);
    }
    return request;
  },
  onResponse({ request, response }) {
    // A browser error report quotes the last failed request, so it joins the server log.
    if (!response.ok) noteFailedRequestId(response.headers.get("X-Request-Id"));
    if (response.status === 401) signalUnauthorized(new URL(request.url).pathname);
    if (response.status === 403) signalTwoFactor(response);
    if (response.ok && !["GET", "HEAD", "OPTIONS"].includes(request.method) &&
        new URL(request.url).pathname.startsWith(`${currentBasePath()}/api/v1/admin/inventory`)) {
      window.dispatchEvent(new Event("inventory-updated"));
    }
    return response;
  },
};
// One client for each context, created at its first use, each with the middleware above. The
// base carries the town ("/provincetown/api/v1"); at the root it is "/api/v1". One session
// cookie covers the root and every town, so the cached CSRF token above is valid for each
// client.
const clients = new Map<string, ApiClient>(); // key: the slug, or "" for the root

// clientFor returns the API client of one context: a town (its slug) or the root (null). A
// value that is not a slug gives the root client.
export function clientFor(slug: string | null): ApiClient {
  const key = slug && SLUG.test(slug) ? slug : "";
  let c = clients.get(key);
  if (!c) {
    c = createApiClient(key ? `/${key}/api/v1` : "/api/v1");
    c.use(middleware);
    clients.set(key, c);
  }
  return c;
}

// The shared API client: the client of the current context, chosen again at each call, so a
// change of town never leaves a request on the old town. Most of the app imports it.
export const api: ApiClient = new Proxy({} as ApiClient, {
  get(_target, prop) {
    const c = clientFor(currentSlug());
    const v = Reflect.get(c, prop, c);
    return typeof v === "function" ? v.bind(c) : v;
  },
});

// apiFor returns the API client for one town. The root sign-in page uses it for the test
// sign-in picker when `next` names a town. The picker then lists the accounts of that town, and
// the server audits the selection against that town. Without a valid town, it is the client of
// the current context (the same as `api`).
export function apiFor(town: string | null): ApiClient {
  return clientFor(town && SLUG.test(town) ? town : currentSlug());
}
