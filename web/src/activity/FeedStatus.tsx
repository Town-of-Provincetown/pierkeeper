import { useBrand } from "../auth/ui";
import type { ActivityFeed } from "./useActivityFeed";

/** Says whether the feed is live, or why it is paused. */
export function FeedStatus({ feed }: { feed: ActivityFeed }) {
  const brand = useBrand();
  return (
    <div role="status" aria-label="Feed status" aria-live="polite" className="text-sm">
      {feed.loading ? (
        <span className="text-tideline-muted">Loading…</span>
      ) : feed.paused ? (
        <span className="text-tideline-slate">
          Paused —{" "}
          {feed.pausedReason ? (
            feed.pausedReason
          ) : (
            <>
              <span className="tideline-tabular">{feed.pending.length}</span> new ·{" "}
              <button type="button" className="font-medium underline" style={{ color: brand }} onClick={feed.showNow}>
                Show
              </button>
            </>
          )}
        </span>
      ) : (
        <span className="flex items-center gap-2 font-medium text-green-700">
          <span className="relative flex h-2.5 w-2.5" aria-hidden="true">
            <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-green-500 opacity-75 motion-reduce:animate-none" />
            <span className="relative inline-flex h-2.5 w-2.5 rounded-full bg-green-600" />
          </span>
          Live
        </span>
      )}
    </div>
  );
}
