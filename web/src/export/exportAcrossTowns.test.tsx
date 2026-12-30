import { http, HttpResponse } from "msw";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { AuthProvider, useAuth } from "../auth/AuthProvider";
import { signalUnauthorized } from "../auth/csrf";
import { ContextShell } from "../tenant/ContextShell";
import { currentSlug, switchContext, syncContextFromLocation } from "../tenant/context";
import { preloadTown, resetTownCache } from "../tenant/townCache";
import { useStartExport } from "./ExportProvider";
import { defaultMe, server } from "../test/server";

// The person has another Me.id in each town, as the server gives it (membership id).
let who: "pat" | "quinn" | null = "pat";
let record: Record<string, string> = {};
const idOf = (town: string) => record[`${who}-${town}`] ?? `${who}-identity`;
const saved: string[] = [];
let answers: ((r: Response) => void)[] = [];
let posts = 0;
const { createObjectURL, revokeObjectURL } = URL;

function Control() {
  const { me, logout, impersonate, refresh } = useAuth();
  const start = useStartExport()!;
  return (
    <>
      <p>{`${currentSlug()}: ${me ? me.id : "signed out"}`}</p>
      <button onClick={() => start({ path: "/admin/moorings/directory/export", records: "moorings", body: { columns: ["name"], timeZone: "UTC" } as never })}>Start</button>
      <button onClick={() => void logout()}>Sign out</button>
      <button onClick={() => void refresh()}>Refresh</button>
      <button onClick={() => void impersonate("quinn")}>View as Quinn</button>
    </>
  );
}

const me = (town: string) => who ? HttpResponse.json({ ...defaultMe, id: idOf(town) }) : new HttpResponse(null, { status: 401 });

beforeEach(() => {
  who = "pat";
  record = { "pat-alpha": "pat-in-alpha", "pat-beta": "pat-in-beta", "quinn-alpha": "quinn-in-alpha", "quinn-beta": "quinn-in-beta" };
  saved.length = 0; answers = []; posts = 0;
  resetTownCache();
  URL.createObjectURL = () => "blob:x";
  URL.revokeObjectURL = () => {};
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) { if (this.download) saved.push(this.download); });
  server.use(
    http.get("*/:town/api/v1/auth/me", ({ params }) => me(String(params.town))),
    http.get("*/:town/api/v1/auth/csrf", () => HttpResponse.json({ token: "t" })),
    http.get("*/:town/api/v1/tenant", () => HttpResponse.json({ slug: "beta", name: "Beta" })),
    http.post("*/:town/api/v1/auth/logout", () => { who = null; return new HttpResponse(null, { status: 204 }); }),
    http.post("*/:town/api/v1/admin/moorings/directory/export", () => { posts++; return new Promise<Response>((r) => answers.push(r)) as never; }),
  );
});
afterEach(() => { vi.restoreAllMocks(); Object.assign(URL, { createObjectURL, revokeObjectURL }); });

const csv = () => HttpResponse.text("Name\r\nA\r\n", { headers: { "Content-Disposition": 'attachment; filename="a.csv"' } });
const wait = (ms = 120) => act(async () => { await new Promise((r) => setTimeout(r, ms)); });

async function open() {
  window.history.replaceState(null, "", "/alpha/");
  syncContextFromLocation();
  render(<ContextShell><AuthProvider><Control /></AuthProvider></ContextShell>);
  await screen.findByText("alpha: pat-in-alpha");
  return userEvent.setup();
}
async function startOne(user: ReturnType<typeof userEvent.setup>) {
  const n = answers.length;
  await user.click(screen.getByText("Start"));
  await waitFor(() => expect(answers).toHaveLength(n + 1));
}

it("keeps the export after a change of town", async () => {
  const user = await open();
  await startOne(user);
  act(() => switchContext("/beta/"));
  await screen.findByText("beta: pat-in-beta");
  await wait();
  expect(screen.getByText("Exporting moorings…")).toBeInTheDocument();
  answers[0](csv());
  await waitFor(() => expect(saved).toEqual(["a.csv"]));
});

it("keeps the export after a preloaded move and a move back", async () => {
  const user = await open();
  await startOne(user);
  await preloadTown("beta");
  act(() => switchContext("/beta/"));
  await screen.findByText("beta: pat-in-beta");
  act(() => switchContext("/alpha/"));
  await screen.findByText("alpha: pat-in-alpha");
  await wait();
  answers[0](csv());
  await waitFor(() => expect(saved).toEqual(["a.csv"]));
});

it("keeps the export when the person has no record in the new town", async () => {
  delete record["pat-beta"];
  const user = await open();
  await startOne(user);
  act(() => switchContext("/beta/"));
  answers[0](csv());
  await waitFor(() => expect(saved).toEqual(["a.csv"]));
});

it("stops the export of the first town after a sign-out in the second", async () => {
  const user = await open();
  await startOne(user);
  act(() => switchContext("/beta/"));
  await screen.findByText("beta: pat-in-beta");
  await user.click(screen.getByText("Sign out"));
  await screen.findByText("beta: signed out");
  answers[0](csv());
  await wait();
  expect(saved).toEqual([]);
  expect(screen.queryByText("Exporting moorings…")).not.toBeInTheDocument();
});

it("stops the export when the session ended in another tab before a change of town", async () => {
  const user = await open();
  await startOne(user);
  who = null;
  act(() => switchContext("/beta/"));
  await screen.findByText("beta: signed out");
  await wait();
  expect(screen.queryByText("Exporting moorings…")).not.toBeInTheDocument();
  answers[0](csv());
  await wait();
  expect(saved).toEqual([]);
});

it("clears Retry when the session ended in another tab before a change of town", async () => {
  const user = await open();
  await startOne(user);
  answers[0](HttpResponse.json({ message: "No." }, { status: 400 }));
  await screen.findByRole("button", { name: "Retry" });
  who = null;
  act(() => switchContext("/beta/"));
  await screen.findByText("beta: signed out");
  await wait();
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
});

it("sends nothing when the next person presses Retry", async () => {
  const user = await open();
  await startOne(user);
  answers[0](HttpResponse.json({ message: "No." }, { status: 400 }));
  await screen.findByRole("button", { name: "Retry" });
  who = "quinn";
  act(() => switchContext("/beta/"));
  await screen.findByText("beta: quinn-in-beta");
  await wait();
  // This tab did not see the end of the first session, so Retry can still show.
  await user.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(screen.queryByText("Could not export moorings")).not.toBeInTheDocument());
  await wait();
  expect(screen.queryByText("Exporting moorings…")).not.toBeInTheDocument();
  expect(saved).toEqual([]);
  expect(posts).toBe(1);
});

it("finds a change of person when the page had no copy of the viewer", async () => {
  const user = await open();
  await preloadTown("beta"); // drops the copy of alpha; the move is not done yet
  await startOne(user);
  who = "quinn"; // another tab
  answers[0](csv());
  await wait();
  expect(saved).toEqual([]);
});

it("saves no file while the sign-out waits for the server", async () => {
  const user = await open();
  await startOne(user);
  let done!: () => void;
  server.use(http.post("*/:town/api/v1/auth/logout", async () => { await new Promise<void>((r) => { done = r; }); who = null; return new HttpResponse(null, { status: 204 }); }));
  await user.click(screen.getByText("Sign out"));
  answers[0](csv());
  await wait();
  const during = [...saved];
  done();
  await screen.findByText("alpha: signed out");
  expect(during).toEqual([]);
});

it("keeps the export after a 401 for a page that the person cannot open", async () => {
  const user = await open();
  await startOne(user);
  act(() => signalUnauthorized("/admin/x"));
  await wait();
  answers[0](csv());
  await waitFor(() => expect(saved).toEqual(["a.csv"]));
});

it("stops the export when a Superuser starts to view as another person", async () => {
  server.use(http.post("*/:town/api/v1/admin/platform/people/:id/impersonate", () => {
    who = "quinn";
    return HttpResponse.json({ ...defaultMe, id: idOf("alpha") });
  }));
  const user = await open();
  await startOne(user);
  await user.click(screen.getByText("View as Quinn"));
  await screen.findByText("alpha: quinn-in-alpha");
  expect(screen.queryByText("Exporting moorings…")).not.toBeInTheDocument();
  answers[0](csv());
  await wait();
  expect(saved).toEqual([]);
});

it("keeps the export when the server cannot give the viewer at a change of town", async () => {
  const user = await open();
  await startOne(user);
  server.use(http.get("*/beta/api/v1/auth/me", () => new HttpResponse(null, { status: 503 }), { once: true }));
  act(() => switchContext("/beta/"));
  await wait();
  answers[0](csv());
  await waitFor(() => expect(saved).toEqual(["a.csv"]));
});

it("keeps the export when the connection breaks at a change of town", async () => {
  const user = await open();
  await startOne(user);
  server.use(http.get("*/beta/api/v1/auth/me", () => HttpResponse.error(), { once: true }));
  act(() => switchContext("/beta/"));
  await wait();
  answers[0](csv());
  await waitFor(() => expect(saved).toEqual(["a.csv"]));
});

it("clears Retry of an export that starts while the sign-out waits", async () => {
  const user = await open();
  let done!: () => void;
  server.use(http.post("*/:town/api/v1/auth/logout", async () => { await new Promise<void>((r) => { done = r; }); who = null; return new HttpResponse(null, { status: 204 }); }));
  await user.click(screen.getByText("Sign out"));
  await wait();
  await startOne(user);
  answers[0](HttpResponse.json({ message: "No." }, { status: 400 }));
  await screen.findByRole("button", { name: "Retry" });
  done();
  await screen.findByText("alpha: signed out");
  await wait();
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
});

it("stops an export that starts while the sign-out waits", async () => {
  const user = await open();
  let done!: () => void;
  server.use(http.post("*/:town/api/v1/auth/logout", async () => { await new Promise<void>((r) => { done = r; }); who = null; return new HttpResponse(null, { status: 204 }); }));
  await user.click(screen.getByText("Sign out"));
  await wait();
  await startOne(user);
  done();
  await screen.findByText("alpha: signed out");
  await wait();
  expect(screen.queryByText("Exporting moorings…")).not.toBeInTheDocument();
  answers[0](csv());
  await wait();
  expect(saved).toEqual([]);
});

it("keeps the export when the server cannot give the viewer after a preloaded move", async () => {
  const user = await open();
  await startOne(user);
  await preloadTown("beta");
  server.use(http.get("*/beta/api/v1/auth/me", () => new HttpResponse(null, { status: 503 }), { once: true }));
  act(() => switchContext("/beta/"));
  await wait();
  answers[0](csv());
  await waitFor(() => expect(saved).toEqual(["a.csv"]));
});

it("keeps the export when the server cannot give the viewer in the same town", async () => {
  const user = await open();
  await startOne(user);
  server.use(http.get("*/alpha/api/v1/auth/me", () => new HttpResponse(null, { status: 503 }), { once: true }));
  await user.click(screen.getByText("Refresh"));
  await wait();
  answers[0](csv());
  await waitFor(() => expect(saved).toEqual(["a.csv"]));
});
