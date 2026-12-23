import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall, serverField, serverMessage } from "../lib/apiCall";
import { FieldError, useFormErrors } from "../lib/formErrors";
import { formatMoment } from "../lib/format";
import { useAutosave } from "../lib/useAutosave";
import { PageShell } from "../ui/PageShell";
import { Button } from "../ui/Button";
import { SaveStatus } from "../ui/SaveStatus";
import { TextField } from "../ui/TextField";
import { ItemFields, draftBody, draftErrors, draftOf, useMunicipalities, type ItemDraft } from "./ItemFields";
import { Markdown } from "./Markdown";
import { Timeline } from "./Timeline";
import { AttachmentList, FilePicker, uploadFiles } from "./Attachments";
import {
  AreaBadges, BOARD_COLUMNS, GitHubStateBadge, KindBadge, PriorityBadge, PullRequestBadge,
  STATUSES, StatusBadge, selectClass,
  tidelineCardClass, tidelinePrimaryButtonClass, tidelineSecondaryButtonClass, tidelineSurfaceClass,
  type TrackerBoardColumn, type TrackerItem, type TrackerSourceItem, type TrackerStatus,
} from "./shared";

type Edit = ItemDraft & { status: TrackerStatus; duplicateOf: string; verified: boolean; partlyBuilt: boolean };

const editOf = (it: TrackerItem): Edit => ({
  ...draftOf(it), status: it.status, duplicateOf: it.duplicateOf ? String(it.duplicateOf) : "",
  verified: it.verified, partlyBuilt: it.partlyBuilt,
});

const DISCRETE_FIELDS = new Set<string>([
  "kind",
  "priority",
  "municipalityId",
  "areas",
  "status",
  "verified",
  "partlyBuilt",
]);

function boardColumnOf(status: TrackerStatus): TrackerBoardColumn {
  return BOARD_COLUMNS.some((c) => c.value === status) ? (status as TrackerBoardColumn) : "backlog";
}

// Shows one tracker item (#301, #353, #441, #314). For a GitHub item, shows the read-only
// GitHub description, related local items, pull requests, and moves the column on GitHub. For a
// local item, edits in place with files, links, comments, and history.
export default function TrackerItemPage() {
  usePageTitle("Tracker item");
  const { number } = useParams();
  const n = Number(number);
  const [item, setItem] = useState<TrackerItem | null>(null);
  const [missing, setMissing] = useState(false);

  const load = useCallback(async () => {
    if (!Number.isInteger(n) || n < 1) {
      setMissing(true);
      return;
    }
    const { data, response } = await api.GET("/admin/tracker/items/{number}", { params: { path: { number: n } } });
    if (data) setItem(data);
    else if (response.status === 404) setMissing(true);
  }, [n]);

  useEffect(() => {
    setItem(null);
    setMissing(false);
    void load();
  }, [load]);

  const back = { to: "/console/tracker", label: "Tracker" };
  if (missing) {
    return (
      <PageShell title="Item not found" breadcrumb={{
          parent: back,
          current: `#${number || "Item"}`,
        }} maxWidth="max-w-none">
        <div className={tidelineSurfaceClass}>
          <p className="text-sm text-tideline-slate">There is no tracker item {number}.</p>
        </div>
      </PageShell>
    );
  }
  if (!item) {
    return (
      <PageShell title="Tracker item" breadcrumb={{
          parent: back,
          current: `#${number || "Item"}`,
          loading: true,
        }} maxWidth="max-w-none">
        <div className={tidelineSurfaceClass}>
          <p className="text-sm text-tideline-muted">Loading…</p>
        </div>
      </PageShell>
    );
  }
  const isGitHub = item.source === "github";

  return (
    <PageShell title={`#${item.number} ${item.title}`} breadcrumb={{
          parent: back,
          current: `#${item.number} ${item.title}`,
        }} maxWidth="max-w-none">
      <div className={tidelineSurfaceClass}>
        <div className="mb-4 flex flex-wrap items-center gap-1.5 text-xs text-tideline-muted">
          <KindBadge kind={item.kind} />
          <GitHubStateBadge state={item.githubState} />
          <StatusBadge status={item.status} />
          <PriorityBadge priority={item.priority} />
          <AreaBadges areas={item.areas} verified={item.verified} partlyBuilt={item.partlyBuilt} />
          {item.assignees.length > 0 && <span>Assigned to {item.assignees.join(", ")}</span>}
          <span className="tideline-tabular ml-1">
            Filed by {item.reporterName} on {formatMoment(item.createdAt)} · changed {formatMoment(item.updatedAt)}
            {item.closedAt ? ` · closed ${formatMoment(item.closedAt)}` : ""}
          </span>
        </div>
        {item.duplicateOf && (
          <p className="mb-4 rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-sm text-tideline-slate">
            A duplicate of <Link className="tideline-mono text-tideline-abyss underline decoration-tideline-line underline-offset-2 hover:text-tideline-magenta" to={`/console/tracker/${item.duplicateOf}`}>item {item.duplicateOf}</Link>.
          </p>
        )}
        {isGitHub ? (
          <div data-testid="tracker-item-layout" className="grid min-w-0 items-start gap-6 lg:grid-cols-12">
            <div className="min-w-0 space-y-6 lg:col-span-6 xl:col-span-7">
              <GitHubDescription item={item} />
              {item.sourceItems.length > 0 && <RelatedTrackerItems items={item.sourceItems} />}
              <GitHubColumnForm key={item.number} item={item} onMoved={setItem} />
              <GitHubPullRequests item={item} />
              {item.links.length > 0 && <Links item={item} onChanged={setItem} />}
            </div>
            <div className="min-w-0 space-y-6 lg:col-span-6 xl:col-span-5">
              <Timeline item={item} onItemChanged={setItem} />
            </div>
          </div>
        ) : (
          <div
            data-testid="tracker-item-layout"
            className="grid min-w-0 items-start gap-6 lg:grid-cols-12 lg:grid-rows-[auto_1fr] min-[1800px]:grid-rows-none"
          >
            <div className="min-w-0 space-y-6 lg:col-span-7 lg:row-span-2 min-[1800px]:col-span-5 min-[1800px]:row-span-1">
              <ItemEditor key={item.number} item={item} onSaved={setItem} />
            </div>
            <div className="min-w-0 space-y-6 lg:col-span-5 lg:col-start-8 min-[1800px]:col-span-3 min-[1800px]:col-start-auto">
              {item.sender && <Sender item={item} sender={item.sender} />}
              <GitHubIssues key={item.number} item={item} onChanged={setItem} reload={load} />
              <Files item={item} onChanged={setItem} />
              <Links item={item} onChanged={setItem} />
            </div>
            <div className="min-w-0 space-y-6 lg:col-span-5 lg:col-start-8 min-[1800px]:col-span-4 min-[1800px]:col-start-auto">
              <Timeline item={item} onItemChanged={setItem} />
            </div>
          </div>
        )}
      </div>
    </PageShell>
  );
}

const SENDER_ROLES: Record<NonNullable<TrackerItem["sender"]>["role"], string> = {
  superuser: "Superuser", admin: "Town admin", customer: "Customer",
};

// The person who sent the feedback. It stays in PierKeeper: the GitHub repository is public.
function Sender({ item, sender }: { item: TrackerItem; sender: NonNullable<TrackerItem["sender"]> }) {
  const rows = [
    ["Name", sender.name || "No name on the account"],
    ["Email", sender.email ? <a href={`mailto:${sender.email}`} className="underline decoration-tideline-line underline-offset-2 hover:text-tideline-magenta">{sender.email}</a> : "No email on the account"],
    ["Role", SENDER_ROLES[sender.role]],
    ...(item.municipality ? [["Municipality", item.municipality.name]] : []),
  ] as const;
  return (
    <section aria-label="Sent by" className={`${tidelineCardClass} p-5`}>
      <h2 className="font-semibold text-tideline-abyss">Sent by</h2>
      <p className="mb-3 text-xs text-tideline-muted">Only superusers see this. PierKeeper never copies it to GitHub.</p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-sm">
        {rows.map(([label, value]) => (
          <div key={String(label)} className="contents">
            <dt className="text-tideline-muted">{label}</dt>
            <dd className="min-w-0 wrap-break-word text-tideline-abyss">{value}</dd>
          </div>
        ))}
      </dl>
    </section>
  );
}

function GitHubDescription({ item }: { item: TrackerItem }) {
  const hasBody = item.githubBody.trim().length > 0;
  return (
    <section aria-label="Description" className={`min-w-0 ${tidelineCardClass} p-5`}>
      <div className="mb-3 flex flex-wrap items-start justify-between gap-2 border-b border-tideline-line pb-3">
        <div>
          <h2 className="font-semibold text-tideline-abyss">Description</h2>
          <p className="text-xs text-tideline-muted">Read-only from GitHub. Open the issue on GitHub to edit or comment.</p>
        </div>
        {item.githubUrl && (
          <a href={item.githubUrl} target="_blank" rel="noreferrer" className="tideline-mono shrink-0 text-sm font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-4 hover:text-tideline-magenta">
            Open issue #{item.githubIssueNumber} on GitHub →
          </a>
        )}
      </div>
      {hasBody ? (
        <Markdown text={item.githubBody} />
      ) : (
        <p className="text-sm text-tideline-muted">This issue has no description on GitHub.</p>
      )}
    </section>
  );
}

function RelatedTrackerItems({ items }: { items: TrackerSourceItem[] }) {
  return (
    <section aria-label="Related tracker items" className={`min-w-0 ${tidelineCardClass} p-5`}>
      <h2 className="mb-2 font-semibold text-tideline-abyss">Related tracker items</h2>
      <ul className="divide-y divide-tideline-line text-sm">
        {items.map((src) => (
          <li key={src.number} className="py-2.5 first:pt-0 last:pb-0">
            <Link to={`/console/tracker/${src.number}`} className="font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-2 hover:text-tideline-magenta wrap-break-word">
              <span className="tideline-mono tideline-tabular">#{src.number}</span> {src.title}
            </Link>
            <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-tideline-muted">
              <KindBadge kind={src.kind} />
              <StatusBadge status={src.status} />
              {src.source === "feedback" && (
                <span className="inline-block rounded-full border border-tideline-line bg-tideline-paper px-2 py-0.5 text-xs font-medium whitespace-nowrap text-tideline-slate">
                  Feedback
                </span>
              )}
              <span className="wrap-break-word">Filed by {src.reporterName}</span>
            </div>
          </li>
        ))}
      </ul>
    </section>
  );
}

function GitHubColumnForm({ item, onMoved }: { item: TrackerItem; onMoved: (it: TrackerItem) => void }) {
  const initialCol = boardColumnOf(item.status);
  const [column, setColumn] = useState<TrackerBoardColumn>(initialCol);
  const columnRef = useRef<TrackerBoardColumn>(initialCol);
  const savedRef = useRef<TrackerBoardColumn>(initialCol);

  const saveColumn = useCallback(async () => {
    const nextCol = columnRef.current;
    if (nextCol === savedRef.current) return { ok: true };
    try {
      const res = await api.PUT("/admin/tracker/items/{number}/column", {
        params: { path: { number: item.number } },
        body: { status: nextCol },
      });
      if (!res.response.ok || !res.data) {
        return { ok: false, error: serverMessage(res.error) ?? "Could not change the GitHub project status." };
      }
      const kept = boardColumnOf(res.data.status);
      savedRef.current = kept;
      if (columnRef.current === nextCol) {
        columnRef.current = kept;
        setColumn(kept);
      }
      onMoved(res.data);
      return { ok: true };
    } catch {
      return { ok: false, error: "Could not change the GitHub project status." };
    }
  }, [item.number, onMoved]);

  const autosave = useAutosave({ save: saveColumn });

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        void autosave.flush();
      }}
      aria-label="Change GitHub project status"
      className={`${tidelineCardClass} p-5`}
    >
      <label className="mb-3 block max-w-xs">
        <span className="mb-1 block text-sm font-medium text-tideline-slate">GitHub project status</span>
        <select
          className={selectClass}
          value={column}
          onChange={(e) => {
            const next = e.target.value as TrackerBoardColumn;
            columnRef.current = next;
            setColumn(next);
            void autosave.saveNow();
          }}
        >
          {BOARD_COLUMNS.map((c) => <option key={c.value} value={c.value}>{c.label}</option>)}
        </select>
      </label>
      <p className="mb-2 text-sm text-tideline-muted">
        Done means merged into development. Changing the status leaves the issue open or closed as it is.
      </p>
      <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
    </form>
  );
}

function GitHubPullRequests({ item }: { item: TrackerItem }) {
  return (
    <section aria-label="Pull requests" className={`${tidelineCardClass} p-5`}>
      <h2 className="mb-2 font-semibold text-tideline-abyss">GitHub pull requests</h2>
      {item.pullRequests.length === 0 ? (
        <p className="text-sm text-tideline-muted">No linked pull requests.</p>
      ) : (
        <ul className="space-y-2 text-sm">
          {item.pullRequests.map((pr) => (
            <li key={pr.number} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-tideline-line bg-tideline-deep px-3 py-2">
              <div className="min-w-0">
                <a href={pr.url} target="_blank" rel="noreferrer" className="font-medium text-tideline-abyss hover:text-tideline-magenta hover:underline">
                  <span className="tideline-mono tideline-tabular">#{pr.number}</span> {pr.title}
                </a>
                <p className="tideline-mono text-xs text-tideline-muted">{pr.headRef} → {pr.baseRef}{pr.authorLogin ? ` · by ${pr.authorLogin}` : ""}</p>
              </div>
              <PullRequestBadge pr={pr} />
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function GitHubIssues({ item, onChanged, reload }: { item: TrackerItem; onChanged: (it: TrackerItem) => void; reload: () => Promise<void> }) {
  const flash = useFlash();
  const navigate = useNavigate();
  const [issueNum, setIssueNum] = useState("");
  const [error, setError] = useState<string>();
  const [creating, setCreating] = useState(false);
  const [projectError, setProjectError] = useState<string>();
  const [linking, setLinking] = useState(false);

  async function createIssue() {
    setCreating(true);
    let navigated = false;
    await apiCall(() => api.POST("/admin/tracker/items/{number}/github-issues/create", {
      params: { path: { number: item.number } },
    }), {
      flash,
      onSuccess: (next) => {
        if (!next) return;
        const created = next.githubIssues.at(-1);
        flash.success(created ? `Created GitHub issue #${created.githubIssueNumber}.` : "Created GitHub issue.");
        if (created?.trackerNumber) {
          navigated = true;
          navigate(`/console/tracker/${created.trackerNumber}`);
          return;
        }
        onChanged(next);
      },
      onError: (_status, err) => {
        if (serverField(err) !== "projectStatus") return false;
        setProjectError(serverMessage(err) ?? "The issue exists. Set its status in GitHub and sync.");
        void reload();
        return true;
      },
    });
    if (!navigated) setCreating(false);
  }

  async function linkIssue(e: FormEvent) {
    e.preventDefault();
    setError(undefined);
    const parsed = Number(issueNum.trim().replace(/^#/, ""));
    if (!Number.isInteger(parsed) || parsed < 1) {
      setError("Enter a GitHub issue number.");
      return;
    }
    setLinking(true);
    await apiCall(() => api.POST("/admin/tracker/items/{number}/github-issues", {
      params: { path: { number: item.number } },
      body: { githubIssueNumber: parsed },
    }), {
      flash,
      success: `Linked GitHub issue #${parsed}.`,
      onSuccess: (next) => {
        setIssueNum("");
        if (next) onChanged(next);
      },
      onError: (_status, err) => {
        if (serverField(err) === "githubIssueNumber") {
          setError(serverMessage(err));
          return true;
        }
        return false;
      },
    });
    setLinking(false);
  }

  async function unlinkIssue(githubIssueNumber: number) {
    await apiCall(() => api.DELETE("/admin/tracker/items/{number}/github-issues/{issueNumber}", {
      params: { path: { number: item.number, issueNumber: githubIssueNumber } },
    }), {
      flash,
      success: `Removed GitHub issue #${githubIssueNumber}.`,
      onSuccess: (next) => next && onChanged(next),
    });
  }

  return (
    <section aria-label="GitHub issues" className={`${tidelineCardClass} p-5`}>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="font-semibold text-tideline-abyss">GitHub issues</h2>
          <p className="text-xs text-tideline-muted">Turn this idea into one or more GitHub issues, or link existing issues to track their progress. GitHub is public: a new issue gets the title, the text and the page address, so remove any names from the text first. The sender and the files stay here.</p>
        </div>
        <Button type="button" size="sm" className={tidelinePrimaryButtonClass} disabled={creating || !!projectError} onClick={() => void createIssue()}>
          {creating ? "Creating…" : "Create GitHub issue"}
        </Button>
      </div>
      {projectError && <p role="alert" className="mb-3 text-sm text-tideline-magenta">{projectError}</p>}
      {item.githubIssues.length === 0 ? (
        <p className="mb-3 text-sm text-tideline-muted">No GitHub issues linked yet.</p>
      ) : (
        <ul className="mb-4 divide-y divide-tideline-line text-sm">
          {item.githubIssues.map((gi) => (
            <li key={gi.githubIssueNumber} className="flex flex-wrap items-start justify-between gap-2 py-2.5">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                  <a href={gi.url} target="_blank" rel="noreferrer" className="tideline-mono tideline-tabular font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-2 hover:text-tideline-magenta">
                    GitHub #{gi.githubIssueNumber}
                  </a>
                  {gi.title && <span className="font-medium text-tideline-abyss">{gi.title}</span>}
                  {gi.trackerNumber && (
                    <Link to={`/console/tracker/${gi.trackerNumber}`} className="tideline-mono tideline-tabular text-xs text-tideline-slate underline decoration-tideline-line underline-offset-2 hover:text-tideline-magenta">
                      Tracker #{gi.trackerNumber}
                    </Link>
                  )}
                </div>
                <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-tideline-muted">
                  <GitHubStateBadge state={gi.githubState} />
                  {gi.status && <StatusBadge status={gi.status} />}
                  <PriorityBadge priority={gi.priority} />
                  {gi.assignees.length > 0 && <span>Assigned to {gi.assignees.join(", ")}</span>}
                  {gi.pullRequests.map((pr) => <PullRequestBadge key={pr.number} pr={pr} />)}
                  {!gi.inMirror && <span>Not in mirror yet</span>}
                </div>
              </div>
              <Button type="button" size="sm" variant="secondary" className={tidelineSecondaryButtonClass} onClick={() => void unlinkIssue(gi.githubIssueNumber)}>
                Remove <span className="sr-only">GitHub issue #{gi.githubIssueNumber}</span>
              </Button>
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={linkIssue} aria-label="Link a GitHub issue" className="flex flex-wrap items-start gap-2">
        <div className="min-w-0 flex-1">
          <TextField label="Existing GitHub issue number" inputMode="numeric" placeholder="353"
            value={issueNum} onChange={(e) => { setError(undefined); setIssueNum(e.target.value); }} error={error} />
        </div>
        <Button type="submit" variant="secondary" className={`mt-6 ${tidelineSecondaryButtonClass}`} disabled={linking}>{linking ? "Linking…" : "Link issue"}</Button>
      </form>
    </section>
  );
}

function ItemEditor({ item, onSaved }: { item: TrackerItem; onSaved: (it: TrackerItem) => void }) {
  const fe = useFormErrors();
  const municipalities = useMunicipalities();
  const initialEdit = editOf(item);
  const [edit, setEdit] = useState<Edit>(initialEdit);
  const editRef = useRef<Edit>(initialEdit);
  const savedRef = useRef<Edit>(initialEdit);

  const validateEdit = useCallback((): boolean => {
    const cur = editRef.current;
    const errs = draftErrors(cur);
    if (cur.status === "duplicate") {
      const raw = cur.duplicateOf.trim().replace(/^#/, "");
      const dup = Number(raw);
      if (!raw || !Number.isInteger(dup) || dup < 1) {
        errs.duplicateOf = "Enter the number of the item that this item duplicates.";
      }
    }
    if (Object.keys(errs).length > 0) {
      fe.setErrors(errs);
      return false;
    }
    return true;
  }, [fe]);

  const saveEdit = useCallback(async () => {
    const snap = editRef.current;
    if (JSON.stringify(snap) === JSON.stringify(savedRef.current)) return { ok: true };
    fe.clearAll();
    const dup = Number(snap.duplicateOf.trim().replace(/^#/, ""));
    try {
      const res = await api.PUT("/admin/tracker/items/{number}", {
        params: { path: { number: item.number } },
        body: {
          ...draftBody(snap),
          areas: snap.areas,
          status: snap.status,
          verified: snap.verified,
          partlyBuilt: snap.partlyBuilt,
          ...(snap.status === "duplicate" && Number.isInteger(dup) ? { duplicateOf: dup } : {}),
        },
      });
      if (!res.response.ok || !res.data) {
        const msg = serverMessage(res.error) ?? "Could not save item.";
        const field = serverField(res.error);
        if (field && msg) {
          fe.setFieldError(field, msg);
          return { ok: false, error: "Could not save item." };
        }
        return { ok: false, error: msg };
      }
      const kept = editOf(res.data);
      savedRef.current = kept;
      if (JSON.stringify(editRef.current) === JSON.stringify(snap)) {
        editRef.current = kept;
        setEdit(kept);
      }
      onSaved(res.data);
      return { ok: true };
    } catch {
      return { ok: false, error: "Could not save item." };
    }
  }, [fe, item.number, onSaved]);

  const autosave = useAutosave({
    save: saveEdit,
    validate: validateEdit,
  });

  const applyChange = (patch: Partial<Edit>, field: keyof Edit) => {
    fe.clearField(field);
    const next = { ...editRef.current, ...patch };
    editRef.current = next;
    setEdit(next);
    if (DISCRETE_FIELDS.has(field)) {
      void autosave.saveNow();
    } else {
      autosave.schedule();
    }
  };

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        void autosave.flush();
      }}
      aria-label="Edit the item"
      className={`${tidelineCardClass} p-5`}
    >
      <div className="grid gap-x-4 sm:grid-cols-2">
        <label className="mb-4 block">
          <span className="mb-1 block text-sm font-medium text-tideline-slate">Status</span>
          <select
            className={selectClass}
            value={edit.status}
            onChange={(e) => applyChange({ status: e.target.value as TrackerStatus }, "status")}
          >
            {STATUSES.map((s) => <option key={s.value} value={s.value}>{s.label}</option>)}
          </select>
          <FieldError msg={fe.errors.status} />
        </label>
        {edit.status === "duplicate" && (
          <TextField
            label="A duplicate of item"
            inputMode="numeric"
            placeholder="12"
            value={edit.duplicateOf}
            onChange={(e) => applyChange({ duplicateOf: e.target.value }, "duplicateOf")}
            onBlur={() => void autosave.flush()}
            error={fe.errors.duplicateOf}
          />
        )}
      </div>
      <ItemFields
        draft={edit}
        errors={fe.errors}
        municipalities={municipalities}
        onChange={(next, field) => applyChange(next, field)}
        onBlur={() => void autosave.flush()}
        tuckEmpty={item.source === "feedback"}
      />
      <fieldset className="mb-4">
        <legend className="mb-1 text-sm font-medium text-tideline-slate">Labels</legend>
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm text-tideline-abyss">
          <label className="flex items-center gap-1.5">
            <input
              type="checkbox"
              checked={edit.verified}
              onChange={(e) => applyChange({ verified: e.target.checked }, "verified")}
              className="accent-tideline-abyss"
            />
            verified
          </label>
          <label className="flex items-center gap-1.5">
            <input
              type="checkbox"
              checked={edit.partlyBuilt}
              onChange={(e) => applyChange({ partlyBuilt: e.target.checked }, "partlyBuilt")}
              className="accent-tideline-abyss"
            />
            partly built
          </label>
        </div>
      </fieldset>
      <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
    </form>
  );
}

// The links are a separate form, after the item form (a form never goes inside a form).
function Links({ item, onChanged }: { item: TrackerItem; onChanged: (it: TrackerItem) => void }) {
  const flash = useFlash();
  const [url, setUrl] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const path = { params: { path: { number: item.number } } };

  async function add(e: FormEvent) {
    e.preventDefault();
    setError(undefined);
    if (!url.trim()) {
      setError("Enter the address of a pull request or a commit.");
      return;
    }
    setBusy(true);
    await apiCall(() => api.POST("/admin/tracker/items/{number}/links", { ...path, body: { url: url.trim() } }), {
      flash,
      success: "Link added.",
      onSuccess: (next) => {
        setUrl("");
        if (next) onChanged(next);
      },
      onError: (_status, err) => {
        if (serverField(err) === "url") {
          setError(serverMessage(err));
          return true;
        }
        return false;
      },
    });
    setBusy(false);
  }

  async function remove(linkId: string) {
    await apiCall(() => api.DELETE("/admin/tracker/items/{number}/links/{linkId}", { params: { path: { number: item.number, linkId } } }), {
      flash,
      success: "Link removed.",
      onSuccess: (next) => next && onChanged(next),
    });
  }

  return (
    <section aria-label="Links" className={`${tidelineCardClass} p-5`}>
      <h2 className="mb-2 font-semibold text-tideline-abyss">Pull requests and commits</h2>
      {item.links.length === 0 ? (
        <p className="mb-3 text-sm text-tideline-muted">No links yet.</p>
      ) : (
        <ul className="mb-3 divide-y divide-tideline-line text-sm">
          {item.links.map((l) => (
            <li key={l.id} className="flex items-center justify-between gap-2 py-2">
              <span className="min-w-0">
                <span className="mr-2 text-xs text-tideline-muted">{l.kind === "pull_request" ? "Pull request" : "Commit"}</span>
                <a href={l.url} target="_blank" rel="noreferrer" className="tideline-mono break-all text-tideline-abyss underline decoration-tideline-line underline-offset-2 hover:text-tideline-magenta">{l.url.replace("https://github.com/", "")}</a>
              </span>
              <Button type="button" size="sm" variant="secondary" className={tidelineSecondaryButtonClass} onClick={() => void remove(l.id)}>Remove <span className="sr-only">{l.url}</span></Button>
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={add} aria-label="Add a link" className="flex flex-wrap items-start gap-2">
        <div className="min-w-0 flex-1">
          <TextField label="Address on github.com" type="url" maxLength={2000} placeholder="https://github.com/Town-of-Provincetown/pierkeeper/pull/12"
            value={url} onChange={(e) => { setError(undefined); setUrl(e.target.value); }} error={error} />
        </div>
        <Button className={`mt-6 ${tidelinePrimaryButtonClass}`} disabled={busy}>{busy ? "Adding…" : "Add the link"}</Button>
      </form>
    </section>
  );
}

// The files of the item (not of a comment), and a form to attach more (#304).
function Files({ item, onChanged }: { item: TrackerItem; onChanged: (it: TrackerItem) => void }) {
  const flash = useFlash();
  const [files, setFiles] = useState<File[]>([]);
  const [busy, setBusy] = useState(false);
  const own = item.attachments.filter((f) => !f.commentId);

  async function attach(e: FormEvent) {
    e.preventDefault();
    if (files.length === 0) return;
    setBusy(true);
    const { item: next, errors } = await uploadFiles(item.number, files);
    if (next) onChanged(next);
    if (errors.length) flash.error(errors.join(" "));
    else flash.success(files.length === 1 ? "File attached." : `${files.length} files attached.`);
    setFiles([]);
    setBusy(false);
  }

  return (
    <section aria-label="Files of the item" className={`${tidelineCardClass} p-5`}>
      <h2 className="mb-2 font-semibold text-tideline-abyss">Files</h2>
      {own.length === 0 ? <p className="mb-3 text-sm text-tideline-muted">No files yet.</p> : (
        <div className="mb-3"><AttachmentList number={item.number} files={own} onChanged={onChanged} /></div>
      )}
      <form onSubmit={attach} aria-label="Attach files">
        <FilePicker files={files} onChange={setFiles} />
        {files.length > 0 && (
          <Button className={tidelinePrimaryButtonClass} disabled={busy}>
            {busy ? "Attaching…" : files.length === 1 ? "Attach the file" : `Attach ${files.length} files`}
          </Button>
        )}
      </form>
    </section>
  );
}
