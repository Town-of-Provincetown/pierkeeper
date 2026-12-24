import "@testing-library/jest-dom/vitest";
import { cleanup, configure } from "@testing-library/react";
import { server } from "./server";
import { testState } from "./testState";
import { restoreLocation } from "./stubLocation";
import { resetCanonicalSlugs, syncContextFromLocation } from "../tenant/context";
import { resetTownCache } from "../tenant/townCache";
import { resetLinkableRecords } from "../ui/useLinkableRecords";

// ── findBy* budget ─────────────────────────────────────────────────────────
// Testing Library waits 1000ms by default. These are integration tests: each one mounts a
// page with its real providers and waits on an MSW round-trip, and on a quiet machine the
// median already runs ~680ms with a p90 of ~1.4s. The suite therefore sat ON the default,
// and any load — a second suite, a database, a busy laptop — pushed a RANDOM subset over
// it. Failures moved between files run to run and every one passed when run alone, which
// is the signature of a budget that is too tight, not of broken pages.
//
// 5s costs nothing when a test passes: the wait ends as soon as the element appears. It
// only lengthens a genuine failure, which still fails, because an element that never
// renders never renders.
configure({ asyncUtilTimeout: 5000 });

// ── jsdom polyfills for map modules ────────────────────────────────────────
// maplibre-gl calls window.URL.createObjectURL at module-init (to spin up its
// web worker); jsdom doesn't implement it. Pages that import a map editor pull
// maplibre in transitively, so stub it (+ revoke) so those modules load.
if (typeof URL.createObjectURL !== "function") {
  URL.createObjectURL = () => "blob:mock";
  URL.revokeObjectURL = () => {};
}

// Node 26 defines its own global localStorage/sessionStorage, which are undefined unless Node
// starts with --localstorage-file. Vitest does not copy jsdom's storage over a global that
// already exists, so tests saw `undefined`. Put jsdom's storage back.
const jsdomWindow = (globalThis as { jsdom?: { window: Window } }).jsdom?.window;
for (const key of ["localStorage", "sessionStorage"] as const) {
  if (jsdomWindow && (globalThis as Record<string, unknown>)[key] == null) {
    Object.defineProperty(globalThis, key, { value: jsdomWindow[key], configurable: true, writable: true });
  }
}

// jsdom doesn't implement Element.scrollIntoView; pages call it to focus the
// first errored field. No-op it so those code paths don't throw under test.
// jsdom's Blob (and File) has no stream(). Node's fetch reads a file of a FormData body through
// stream(), so without it the body is empty and fetch fails with "Request body length does not
// match content-length header". msw 2 read the form itself; msw 3 lets fetch build the body.
if (typeof Blob.prototype.stream !== "function") {
  Blob.prototype.stream = function stream(this: Blob) {
    const blob = this;
    return new ReadableStream<Uint8Array>({
      async start(controller) {
        controller.enqueue(new Uint8Array(await blob.arrayBuffer()));
        controller.close();
      },
    });
  } as Blob["stream"];
}

if (typeof Element.prototype.scrollIntoView !== "function") {
  Element.prototype.scrollIntoView = () => {};
}

// jsdom doesn't implement window.scrollTo and prints "Not implemented". switchContext calls it
// after a change of town (tenant/context.ts).
window.scrollTo = () => {};

// ── Relative-URL shim ──────────────────────────────────────────────────────
// The app's API client uses a relative base ("/api/v1"). In a browser the
// global Request resolves a bare path against window.location; Node's undici
// Request (which Vitest's fetch uses) rejects it as "Invalid URL". Resolve
// relative request URLs against the jsdom origin so the client works unchanged.
const ORIGIN = window.location.origin;
const RealRequest = globalThis.Request;
class BaseAwareRequest extends RealRequest {
  constructor(input: RequestInfo | URL, init?: RequestInit) {
    if (typeof input === "string" && input.startsWith("/")) {
      input = ORIGIN + input;
    }
    super(input, init);
  }
}
globalThis.Request = BaseAwareRequest as unknown as typeof Request;

// ── MSW must patch fetch BEFORE app modules capture it ─────────────────────
// openapi-fetch captures `globalThis.fetch` at client-creation time (the
// default `baseFetch`). web/src/auth/csrf.ts creates one client per context, at
// the first call for that context. That call can come from a test module's
// top level, so MSW has to be listening before any app module runs. setupFiles
// run before the test module (and its app-module imports) load, so starting the
// server here at top level — not in beforeAll — guarantees the patched fetch is
// the one every client captures.
// ── Unhandled requests never reach the network ─────────────────────────────
// The test server's LAST handler (server.ts) answers every request no other handler takes:
// a 500 naming the missing handler during a test, a 503 after it (testState.running). A page
// can still send a late fire-and-forget read after its test (a badge count, a refetch after
// navigation), and that read can arrive just after the next test began; failing a test for
// it failed the wrong test at random. onUnhandledFrame below is a backstop for a request
// that matches no handler at all, which the catch-all makes rare.
server.listen({
  onUnhandledFrame({ frame, defaults }) {
    if (testState.running || frame.protocol !== "http") {
      defaults.error();
      return;
    }
    const { request } = frame.data as { request: Request };
    console.warn(`[MSW] late request after its test ended (ignored): ${request.method} ${new URL(request.url).pathname}`);
  },
});

// The path where this file's tests start (the project's jsdom URL). A test that moves the
// context (pushState and syncContextFromLocation) is put back here after it ends.
const START_PATH = window.location.pathname;

beforeEach(() => {
  testState.running = true;
});
afterEach(() => {
  testState.running = false;
  server.resetHandlers();
  cleanup();
  resetTownCache();
  resetLinkableRecords();
  resetCanonicalSlugs();
  // After the unmount, so a page never sees the real location while a stub is expected.
  restoreLocation();
  if (window.location.pathname !== START_PATH) window.history.replaceState(null, "", START_PATH);
  syncContextFromLocation();
});
// No afterAll(server.close()): a page can still send a late read after the file's last test,
// and a closed server lets it through to the real network (an unhandled "fetch failed"
// under load). Vitest gives every test file a fresh worker, so nothing outlives the file.
