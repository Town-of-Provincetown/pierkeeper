import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import type { components } from "@harbor/core";
import { clientFor, csrfToken_, onSessionEnd, signalUnauthorized } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { absoluteUrl, apiPath } from "../lib/appBase";
import { serverMessage } from "../lib/apiCall";
import { currentSlug } from "../tenant/context";
import { cachedViewer } from "../tenant/townCache";

export type ExportBody = components["schemas"]["CsvExportRequest"];

export interface ExportJob {
  /** The API path of the export, such as "/admin/moorings/directory/export". */
  path: string;
  /** What the file holds, for the notice, such as "moorings". */
  records: string;
  body: ExportBody;
}

type Running = ExportJob & {
  id: number;
  key: string;
  url: string;
  /** The town of the page that started the export, and the id of the person in that town. */
  town: string | null;
  viewerId?: string;
  error?: string;
};

const Ctx = createContext<((job: ExportJob) => void) | null>(null);

/** Starts an export in the background. It is null where no ExportProvider is mounted. */
export function useStartExport(): ((job: ExportJob) => void) | null {
  return useContext(Ctx);
}

const FAILED = "The export did not finish. Check your connection and try again.";

/** fileNameOf reads the file name that the server gives in Content-Disposition. */
function fileNameOf(res: Response, records: string): string {
  const name = /filename="([^"]+)"/.exec(res.headers.get("Content-Disposition") ?? "")?.[1];
  return name ?? `${records.toLowerCase().replace(/[^a-z0-9]+/g, "-")}.csv`;
}

function save(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}

/**
 * ExportProvider runs CSV exports in the background (#26). It is above the router, so a person
 * can open any page or switch town, and the file downloads when it is ready. Closing the tab
 * stops an export, so the browser asks first. The end of the session stops each export and
 * clears each Retry, because the next person at the computer must not get the file.
 */
export function ExportProvider({ children }: { children: ReactNode }) {
  const flash = useFlash();
  const [jobs, setJobs] = useState<Running[]>([]);
  const jobsRef = useRef<Running[]>([]);
  const nextId = useRef(0);
  const session = useRef(new AbortController());

  const change = useCallback((next: (cur: Running[]) => Running[]) => {
    jobsRef.current = next(jobsRef.current);
    setJobs(jobsRef.current);
  }, []);

  const stopAll = useCallback(() => {
    session.current.abort();
    session.current = new AbortController();
    change(() => []);
  }, [change]);
  useEffect(() => onSessionEnd(stopAll), [stopAll]);

  const run = useCallback(
    async (job: Running, again = false) => {
      const { signal } = session.current;
      const update = (patch: Partial<Running>) => change((cur) => cur.map((j) => (j.id === job.id ? { ...j, ...patch } : j)));
      const fail = (error: string) => update({ error });
      let starter = job.viewerId;
      // Another tab can end the session or change the person, and this tab does not hear that.
      const starterIsSignedIn = async () => {
        const { data: viewer, response } = await clientFor(job.town).GET("/auth/me", { signal });
        if (signal.aborted) return false;
        if (response.status === 401) {
          signalUnauthorized(job.path);
          stopAll();
          return false;
        }
        if (!viewer) {
          fail(FAILED);
          return false;
        }
        if (!starter) {
          starter = viewer.id;
          update({ viewerId: starter });
        }
        if (viewer.id === starter) return true;
        stopAll();
        return false;
      };
      try {
        if ((again || !starter) && !(await starterIsSignedIn())) return;
        const res = await fetch(job.url, {
          method: "POST",
          credentials: "include",
          headers: { "Content-Type": "application/json", "X-CSRF-Token": await csrfToken_() },
          body: JSON.stringify(job.body),
          signal,
        });
        if (!res.ok) {
          // The session is one for all towns, so a 401 signs the person out everywhere.
          if (res.status === 401) signalUnauthorized(job.path);
          fail(serverMessage(await res.json().catch(() => null)) ?? FAILED);
          return;
        }
        // A connection that breaks before the last row rejects here, so no short file is saved.
        const blob = await res.blob();
        if (!(await starterIsSignedIn())) return;
        save(blob, fileNameOf(res, job.records));
        change((cur) => cur.filter((j) => j.id !== job.id));
        flash.success(`Exported ${job.records}. The file is in your downloads.`);
      } catch {
        fail(FAILED);
      }
    },
    [change, flash, stopAll],
  );

  const start = useCallback(
    (job: ExportJob) => {
      // The address holds the town of the page that started the export.
      const url = absoluteUrl(apiPath(job.path));
      const key = `${url} ${JSON.stringify(job.body)}`;
      const same = jobsRef.current.find((j) => j.key === key);
      if (same && !same.error) return; // the same file is already on its way
      const town = currentSlug();
      const next: Running = { ...job, id: ++nextId.current, key, url, town, viewerId: cachedViewer(town)?.id };
      change((cur) => [...cur.filter((j) => j.key !== key), next]);
      void run(next);
    },
    [change, run],
  );

  const retry = (job: Running) => {
    const next: Running = { ...job, error: undefined };
    change((cur) => cur.map((j) => (j.id === job.id ? next : j)));
    void run(next, true);
  };

  const working = jobs.some((j) => !j.error);
  useEffect(() => {
    if (!working) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [working]);

  return (
    <Ctx value={start}>
      {children}
      {createPortal(
        <div
          role="status"
          aria-label="Exports"
          className="tideline-type fixed bottom-4 left-4 z-90 flex w-[min(92vw,22rem)] flex-col gap-2 empty:hidden"
        >
          {jobs.map((job) => (
            <div
              key={job.id}
              className="flex items-start justify-between gap-3 rounded-xl border border-tideline-line bg-tideline-paper px-3.5 py-2.5 text-sm text-tideline-abyss shadow-lg"
            >
              {job.error ? (
                <>
                  <div>
                    <p className="font-semibold">Could not export {job.records}</p>
                    <p className="text-tideline-slate">{job.error}</p>
                  </div>
                  <div className="flex shrink-0 items-center gap-2">
                    <button type="button" className="min-h-9 font-semibold underline" onClick={() => retry(job)}>
                      Retry
                    </button>
                    <button
                      type="button"
                      aria-label={`Dismiss the export of ${job.records}`}
                      className="min-h-9 px-1 text-tideline-slate hover:text-tideline-abyss"
                      onClick={() => change((cur) => cur.filter((j) => j.id !== job.id))}
                    >
                      ×
                    </button>
                  </div>
                </>
              ) : (
                <div className="flex items-start gap-2.5">
                  <span
                    aria-hidden="true"
                    className="mt-0.5 size-4 shrink-0 animate-spin rounded-full border-2 border-tideline-line border-t-tideline-magenta motion-reduce:animate-none"
                  />
                  <div>
                    <p className="font-semibold">Exporting {job.records}…</p>
                    <p className="text-tideline-slate">You can go to any page. Keep this tab open.</p>
                  </div>
                </div>
              )}
            </div>
          ))}
        </div>,
        document.body,
      )}
    </Ctx>
  );
}
