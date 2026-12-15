import type { components } from "@harbor/core";
import { StateGlyph } from "../tideline/StateGlyph";
import { TIDELINE_COLORS } from "../tideline/tokens";

// Shared parts of the tracker (#301, #353, #314): the lists of values, their words, and Tideline shape-plus-word badges.

export type TrackerItem = components["schemas"]["TrackerItem"];
export type TrackerSummary = components["schemas"]["TrackerItemSummary"];
export type TrackerKind = components["schemas"]["TrackerKind"];
export type TrackerStatus = components["schemas"]["TrackerStatus"];
export type TrackerBoardColumn = components["schemas"]["TrackerBoardColumn"];
export type TrackerPriority = components["schemas"]["TrackerPriority"];
export type TrackerArea = components["schemas"]["TrackerArea"];
export type TrackerSourceFilter = components["schemas"]["TrackerSourceFilter"];
export type TrackerGitHubState = components["schemas"]["TrackerGitHubState"];
export type TrackerGitHubPullRequest = components["schemas"]["TrackerGitHubPullRequest"];
export type TrackerGitHubStatus = components["schemas"]["TrackerGitHubStatus"];
export type TrackerLinkedGitHubIssue = components["schemas"]["TrackerLinkedGitHubIssue"];
export type TrackerSourceItem = components["schemas"]["TrackerSourceItem"];
export type TrackerApiKeyScope = components["schemas"]["TrackerApiKeyScope"];

export const KEY_SCOPES: { value: TrackerApiKeyScope; label: string }[] = [
  { value: "tracker", label: "Tracker" },
  { value: "research", label: "Research" },
];

export const KINDS: { value: TrackerKind; label: string }[] = [
  { value: "bug", label: "Bug" },
  { value: "feature", label: "Feature" },
];

/** The five columns of the board. */
export const BOARD_COLUMNS: { value: TrackerBoardColumn; label: string }[] = [
  { value: "backlog", label: "Backlog" },
  { value: "ready", label: "Ready" },
  { value: "in_progress", label: "In progress" },
  { value: "in_review", label: "In review" },
  { value: "done", label: "Done" },
];

/** The columns of the board, then the two ways to close an item without the work. */
export const STATUSES: { value: TrackerStatus; label: string }[] = [
  ...BOARD_COLUMNS,
  { value: "will_not_do", label: "Will not do" },
  { value: "duplicate", label: "Duplicate" },
];

export const SOURCES: { value: TrackerSourceFilter; label: string }[] = [
  { value: "all", label: "All items" },
  { value: "github", label: "GitHub issues" },
  { value: "other", label: "Ideas and feedback" },
];

/** The value of the Source filter that shows only the open pull requests. The web reads the
 * pull requests from their own endpoint, so this value never goes to the items endpoint. */
export const PULLS_SOURCE = "pulls";

/** The Source filter of the page: the item sources, then the pull requests. */
export const SOURCE_OPTIONS: { value: string; label: string }[] = [
  SOURCES[0], SOURCES[1], { value: PULLS_SOURCE, label: "Pull requests" }, SOURCES[2],
];

/** The words for the target branch of a pull request. */
export function branchHeading(baseRef: string): string {
  if (baseRef === "staging") return "Waiting for staging";
  if (baseRef === "master") return "Waiting for master";
  return `Into ${baseRef}`;
}

/** Waiting for staging first, then master, then other branches by name. */
export function sortPullRequests(prs: TrackerGitHubPullRequest[]): TrackerGitHubPullRequest[] {
  const rank = (b: string) => (b === "staging" ? 0 : b === "master" ? 1 : 2);
  return [...prs].sort((a, b) => rank(a.baseRef) - rank(b.baseRef) || a.baseRef.localeCompare(b.baseRef) || a.number - b.number);
}

export const PRIORITIES: { value: TrackerPriority; label: string }[] = [
  { value: "P1", label: "P1 needed to launch" },
  { value: "P2", label: "P2 soon after launch" },
  { value: "P3", label: "P3 nice to have" },
];

/** The area labels of the repository. */
export const AREAS: TrackerArea[] = ["security", "data", "billing", "permits", "maps", "messaging", "vessels", "inventory", "accounts", "mobile", "platform"];

export const statusLabel = (s: TrackerStatus) => STATUSES.find((x) => x.value === s)?.label ?? s;
export const kindLabel = (k: TrackerKind) => KINDS.find((x) => x.value === k)?.label ?? k;
export const isBoardColumn = (s: TrackerStatus): s is TrackerBoardColumn => BOARD_COLUMNS.some((c) => c.value === s);

/** Scoped Tideline wrapper for tracker pages while PageShell and other console pages keep legacy tokens (#349). */
export const tidelineSurfaceClass = "tideline-surface tideline-type rounded-xl border border-tideline-line p-3 sm:p-5";
export const tidelineCardClass = "rounded-xl border border-tideline-line bg-tideline-paper";
export const tidelinePrimaryButtonClass =
  "bg-tideline-magenta! hover:bg-tideline-magenta-hover! text-white border border-transparent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-60";
export const tidelineSecondaryButtonClass =
  "border-tideline-line! bg-tideline-paper text-tideline-abyss! hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50";

// Tideline badge surfaces: Paper/Fog/Shoal with Abyss/Slate ink, and Chart magenta only where a person must act.
export const STATUS_CLASS: Record<TrackerStatus, string> = {
  backlog: "border border-tideline-line bg-tideline-paper text-tideline-slate",
  ready: "border border-tideline-line bg-tideline-paper text-tideline-abyss",
  in_progress: "border border-tideline-line bg-tideline-shoal/50 text-tideline-abyss",
  in_review: "border border-tideline-magenta/55 bg-tideline-paper text-tideline-magenta",
  done: "border border-tideline-line bg-tideline-fog text-tideline-abyss",
  will_not_do: "border border-tideline-line bg-tideline-fog text-tideline-muted",
  duplicate: "border border-tideline-line bg-tideline-fog text-tideline-muted",
};

const badge = "inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-xs font-medium whitespace-nowrap";

function BadgeSvg({ shape, children }: { shape: string; children: React.ReactNode }) {
  return (
    <svg
      width="12"
      height="12"
      viewBox="0 0 12 12"
      aria-hidden="true"
      focusable="false"
      data-glyph-shape={shape}
      className="shrink-0"
    >
      {children}
    </svg>
  );
}

export function StatusBadge({ status }: { status: TrackerStatus }) {
  const label = statusLabel(status);
  const pillClass = `${badge} ${STATUS_CLASS[status]}`;

  if (status === "backlog") {
    return (
      <span className={pillClass}>
        <StateGlyph state="open" label={label} size="sm" className="text-tideline-slate!" />
      </span>
    );
  }
  if (status === "in_progress") {
    return (
      <span className={pillClass}>
        <StateGlyph state="in_grace" label={label} size="sm" className="text-tideline-abyss!" />
      </span>
    );
  }
  if (status === "in_review") {
    return (
      <span className={pillClass}>
        <StateGlyph state="asked_for" label={label} size="sm" />
      </span>
    );
  }
  if (status === "done") {
    return (
      <span className={pillClass}>
        <StateGlyph state="held" label={label} size="sm" className="text-tideline-abyss!" />
      </span>
    );
  }
  if (status === "ready") {
    return (
      <span className={pillClass}>
        <BadgeSvg shape="target-dot">
          <circle cx="6" cy="6" r="4.5" fill={TIDELINE_COLORS.paper} stroke={TIDELINE_COLORS.abyss} strokeWidth="1.4" />
          <circle cx="6" cy="6" r="1.8" fill={TIDELINE_COLORS.abyss} />
        </BadgeSvg>
        <span>{label}</span>
      </span>
    );
  }
  if (status === "will_not_do") {
    return (
      <span className={pillClass}>
        <BadgeSvg shape="slashed-ring">
          <circle cx="6" cy="6" r="4.3" fill="none" stroke={TIDELINE_COLORS.muted} strokeWidth="1.4" />
          <line x1="3" y1="9" x2="9" y2="3" stroke={TIDELINE_COLORS.muted} strokeWidth="1.4" />
        </BadgeSvg>
        <span>{label}</span>
      </span>
    );
  }
  return (
    <span className={pillClass}>
      <BadgeSvg shape="double-ring">
        <circle cx="4.8" cy="6" r="3.2" fill="none" stroke={TIDELINE_COLORS.muted} strokeWidth="1.3" />
        <circle cx="7.4" cy="6" r="3.2" fill="none" stroke={TIDELINE_COLORS.muted} strokeWidth="1.3" />
      </BadgeSvg>
      <span>{label}</span>
    </span>
  );
}

export function ScopeBadge({ scope }: { scope: TrackerApiKeyScope }) {
  if (scope === "research") {
    return (
      <span className={`${badge} border border-tideline-slate/45 bg-tideline-shoal/45 text-tideline-abyss`}>
        <BadgeSvg shape="scope-research">
          <circle cx="6" cy="6" r="4.2" fill="none" stroke={TIDELINE_COLORS.abyss} strokeWidth="1.4" />
          <circle cx="6" cy="6" r="1.6" fill={TIDELINE_COLORS.abyss} />
        </BadgeSvg>
        <span>Research</span>
      </span>
    );
  }
  return (
    <span className={`${badge} border border-tideline-line bg-tideline-paper text-tideline-slate`}>
      <BadgeSvg shape="scope-tracker">
        <rect x="2.2" y="2.2" width="7.6" height="7.6" rx="1.5" fill={TIDELINE_COLORS.paper} stroke={TIDELINE_COLORS.slate} strokeWidth="1.4" />
      </BadgeSvg>
      <span>Tracker</span>
    </span>
  );
}

export function KindBadge({ kind }: { kind: TrackerKind }) {
  const label = kindLabel(kind);
  if (kind === "bug") {
    return (
      <span className={`${badge} border border-tideline-line bg-tideline-paper text-tideline-abyss`}>
        <BadgeSvg shape="triangle">
          <polygon points="6,1.6 10.8,10.2 1.2,10.2" fill={TIDELINE_COLORS.paper} stroke={TIDELINE_COLORS.abyss} strokeWidth="1.4" />
        </BadgeSvg>
        <span>{label}</span>
      </span>
    );
  }
  return (
    <span className={`${badge} border border-tideline-line bg-tideline-paper text-tideline-slate`}>
      <BadgeSvg shape="square-diamond">
        <rect x="2.2" y="2.2" width="7.6" height="7.6" rx="1.5" fill={TIDELINE_COLORS.paper} stroke={TIDELINE_COLORS.slate} strokeWidth="1.4" />
      </BadgeSvg>
      <span>{label}</span>
    </span>
  );
}

export function PriorityBadge({ priority }: { priority?: TrackerPriority }) {
  if (!priority) return null;
  if (priority === "P1") {
    return (
      <span className={`${badge} tideline-tabular border border-tideline-magenta bg-tideline-paper font-semibold text-tideline-magenta`}>
        <StateGlyph state="lapses_soon" label="P1" size="sm" />
      </span>
    );
  }
  if (priority === "P2") {
    return (
      <span className={`${badge} tideline-tabular border border-tideline-line bg-tideline-paper text-tideline-abyss`}>
        <StateGlyph state="in_grace" label="P2" size="sm" className="text-tideline-abyss!" />
      </span>
    );
  }
  return (
    <span className={`${badge} tideline-tabular border border-tideline-line bg-tideline-fog text-tideline-slate`}>
      <StateGlyph state="open" label="P3" size="sm" className="text-tideline-slate!" />
    </span>
  );
}

export function GitHubStateBadge({ state }: { state?: TrackerGitHubState }) {
  if (!state) return null;
  const open = state === "open";
  return (
    <span className={`${badge} border border-tideline-line ${open ? "bg-tideline-paper text-tideline-abyss" : "bg-tideline-fog text-tideline-muted"}`}>
      <StateGlyph
        state={open ? "open" : "held"}
        label={open ? "Open on GitHub" : "Closed on GitHub"}
        size="sm"
        className={open ? "text-tideline-abyss!" : "text-tideline-muted!"}
      />
    </span>
  );
}

export function PullRequestBadge({ pr }: { pr: TrackerGitHubPullRequest }) {
  const branch = pr.headRef === "staging" && pr.baseRef === "master" ? "staging → master" : `→ ${pr.baseRef}`;
  const stateLabel = pr.state === "merged" ? "merged" : pr.state === "closed" ? "closed" : pr.draft ? "draft" : "open";
  const cls = pr.state === "merged"
    ? "border-tideline-line bg-tideline-fog text-tideline-abyss"
    : pr.state === "open"
      ? "border-tideline-slate/45 bg-tideline-shoal/45 text-tideline-abyss"
      : "border-tideline-line bg-tideline-fog text-tideline-muted";
  return (
    // On wide views the label stays on one line; in a narrow card it wraps cleanly between parts,
    // and long branch names shorten with an ellipsis.
    <a href={pr.url} target="_blank" rel="noreferrer" title={`PR #${pr.number} ${branch} · ${stateLabel}`}
      className={`inline-flex max-w-full min-w-0 flex-wrap items-center gap-x-1 rounded-xl border px-2 py-0.5 text-xs font-medium hover:underline ${cls}`}>
      <BadgeSvg shape={pr.state === "merged" ? "pr-merged" : pr.draft ? "pr-draft" : pr.state === "open" ? "pr-open" : "pr-closed"}>
        {pr.state === "merged" ? (
          <circle cx="6" cy="6" r="4" fill={TIDELINE_COLORS.abyss} />
        ) : pr.state === "open" ? (
          <circle
            cx="6"
            cy="6"
            r="4"
            fill={TIDELINE_COLORS.paper}
            stroke={TIDELINE_COLORS.abyss}
            strokeWidth="1.5"
            strokeDasharray={pr.draft ? "2 1.8" : undefined}
          />
        ) : (
          <>
            <circle cx="6" cy="6" r="4" fill="none" stroke={TIDELINE_COLORS.muted} strokeWidth="1.4" />
            <line x1="3.2" y1="8.8" x2="8.8" y2="3.2" stroke={TIDELINE_COLORS.muted} strokeWidth="1.4" />
          </>
        )}
      </BadgeSvg>
      <span className="tideline-mono tideline-tabular whitespace-nowrap">PR #{pr.number}</span>
      <span className="tideline-mono min-w-0 truncate">{branch}</span>
      <span className="whitespace-nowrap">· {stateLabel}</span>
    </a>
  );
}

export function AreaBadges({ areas, verified, partlyBuilt }: { areas: TrackerArea[]; verified?: boolean; partlyBuilt?: boolean }) {
  return (
    <>
      {areas.map((a) => (
        <span key={a} className={`${badge} border border-tideline-line bg-tideline-paper text-tideline-slate`}>
          <BadgeSvg shape="area-tag">
            <rect x="2" y="3" width="8" height="6" rx="1.2" fill="none" stroke={TIDELINE_COLORS.muted} strokeWidth="1.3" />
            <line x1="4.5" y1="6" x2="7.5" y2="6" stroke={TIDELINE_COLORS.slate} strokeWidth="1.2" />
          </BadgeSvg>
          <span className="tideline-mono">{a}</span>
        </span>
      ))}
      {verified && (
        <span className={`${badge} border border-tideline-line bg-tideline-shoal/60 text-tideline-abyss`}>
          <BadgeSvg shape="check">
            <circle cx="6" cy="6" r="4.5" fill={TIDELINE_COLORS.abyss} />
            <path d="M3.8 6.1 5.3 7.6 8.3 4.5" fill="none" stroke={TIDELINE_COLORS.paper} strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
          </BadgeSvg>
          <span>verified</span>
        </span>
      )}
      {partlyBuilt && (
        <span className={`${badge} border border-tideline-line bg-tideline-fog text-tideline-abyss`}>
          <StateGlyph state="in_grace" label="partly built" size="sm" className="text-tideline-abyss!" />
        </span>
      )}
    </>
  );
}

export const selectClass =
  "w-full rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-tideline-abyss outline-hidden focus:ring-2 focus:ring-tideline-slate";

/** Empty-circle Tideline alert glyph: Chart magenta when past an age limit, muted slate otherwise. */
export function AlertRing({ active, label }: { active: boolean; label?: string }) {
  return (
    <svg
      width="12"
      height="12"
      viewBox="0 0 12 12"
      aria-label={label}
      aria-hidden={label ? undefined : true}
    >
      <circle
        cx="6"
        cy="6"
        r="4.2"
        fill="none"
        stroke={active ? TIDELINE_COLORS.magenta : TIDELINE_COLORS.muted}
        strokeWidth={active ? 2 : 1.5}
      />
    </svg>
  );
}
