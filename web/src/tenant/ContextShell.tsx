import { useEffect, useLayoutEffect, useSyncExternalStore, type ReactNode } from "react";
import { BrowserRouter } from "react-router";
import { FlashProvider } from "../flash/FlashProvider";
import { ExportProvider } from "../export/ExportProvider";
import { FrameMapProvider } from "../map/MapFrame";
import { RecordDraftProvider } from "../nav/recordDraftStore";
import { ContextSlugCtx, currentSlug, registerShell, subscribeContext, syncContextFromLocation } from "./context";

// ContextShell holds the context above the router (spec 2026-11-06, section 2). FlashProvider is
// above the router, so a flash set before a switch survives it. Each context has its own router,
// keyed by the town: a switch remounts the router, the theme and AuthProvider, which reads
// /auth/me for the new town. The CSRF token is one per session, so it stays. The one map
// (map/MapFrame.tsx) is above the router too, so it stays and keeps its view.
export function ContextShell({ children }: { children: ReactNode }) {
  const slug = useSyncExternalStore(subscribeContext, currentSlug, currentSlug);
  // A layout effect runs before any passive effect of a child (LeaveFor), so a redirect on the
  // first render already finds the shell.
  useLayoutEffect(() => registerShell(), []);
  useEffect(() => {
    syncContextFromLocation(); // the address can change before the shell mounts
    // Back and Forward: the browser sends popstate. switchContext sends it too, after its own
    // sync, so this second sync finds no change.
    const onPop = () => syncContextFromLocation();
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);
  return (
    <FlashProvider>
      {/* An export runs here, above the router, so it goes on when the person opens another page. */}
      <ExportProvider>
        <ContextSlugCtx value={slug}>
          {/* The one map lives here, above the router: a switch of town does not remount it. */}
          <FrameMapProvider>
            <RecordDraftProvider>
              <BrowserRouter key={slug ?? "root"} basename={slug ? `/${slug}` : "/"}>
                {children}
              </BrowserRouter>
            </RecordDraftProvider>
          </FrameMapProvider>
        </ContextSlugCtx>
      </ExportProvider>
    </FlashProvider>
  );
}
