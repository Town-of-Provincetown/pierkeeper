import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import VesselPage from "./VesselPage";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import * as draftTransport from "./uploadPhotoDraft";
import { ACTION_ITEMS_CHANGED } from "../nav/useActionItems";

const adminVessel = {
  id: "v1",
  userId: "ident-1",
  ownerMemberId: "m1",
  ownerEmail: "jane@x.test",
  ownerName: "Jane Doe",
  vesselTypeId: "vt-power",
  typeName: "Powerboat",
  name: "Sea Breeze",
  lengthFt: 24,
  commercial: false,
  insurancePolicyId: null,
  fieldValues: {},
  heroPhotoId: null,
  removedAt: null,
  insurance: null,
};

const ownerVessel = {
  id: "v1",
  vesselTypeId: "vt-kayak",
  typeName: "Kayak",
  name: "Sea Breeze",
  lengthFt: 12,
  commercial: false,
  insurancePolicyId: null,
  fieldValues: {},
  heroPhotoId: null,
};

const kayakType = { id: "vt-kayak", name: "Kayak", slug: "kayak", insuranceShow: "never", insuranceRequired: "optional", fields: [] };

function photo(id: string, extra: Record<string, unknown> = {}) {
  return {
    id,
    vesselId: "v1",
    source: "harbormaster",
    sharedWithOwner: false,
    caption: "",
    width: 800,
    height: 600,
    sizeBytes: 500,
    createdAt: "2026-10-18T12:00:00Z",
    isHero: false,
    ...extra,
  };
}

function thread(extra: Record<string, unknown> = {}) {
  return {
    id: "t1",
    vesselId: "v1",
    vesselName: "Sea Breeze",
    ownerMemberId: "m1",
    ownerName: "Jane Doe",
    removedAt: null,
    awaitingOwner: false,
    readAt: null,
    canSend: true,
    cannotSendReason: null,
    messages: [],
    ...extra,
  };
}

const staffMessage = {
  id: "msg1",
  authorRole: "staff",
  authorName: "Boss Admin",
  body: "Your bow line is chafed.",
  asksReply: true,
  createdAt: "2026-10-18T14:00:00Z",
  unread: false,
  photos: [photo("p-sent", { sharedWithOwner: true, caption: "Chafed line" })],
};

const timeline = (privatePhoto: boolean) => [
  {
    at: "2026-10-17T10:00:00Z",
    kind: "application",
    event: "applied",
    title: "Applied for a Mooring permit",
    link: privatePhoto ? "/console/permits/a1" : "/permits/a1",
  },
  ...(privatePhoto
    ? [{ at: "2026-10-18T09:00:00Z", kind: "photos", photosSource: "harbormaster", uploadedBy: "Boss Admin", photos: [photo("p-private", { caption: "Hull damage" })] }]
    : []),
  { at: "2026-10-18T14:00:00Z", kind: "message", message: staffMessage },
  {
    at: "2026-10-18T15:00:00Z",
    kind: "message",
    message: { id: "sys1", authorRole: "system", authorName: "", body: "The harbormaster shared 1 photo", asksReply: false, createdAt: "2026-10-18T15:00:00Z", unread: true, photos: [] },
  },
];

const draftUploads: string[] = [];
const discarded: string[] = [];
beforeEach(() => {
  draftUploads.length = 0;
  discarded.length = 0;
  server.use(
    http.put("*/api/v1/*/photo-drafts/:draftId", ({ params }) => {
      const id = String(params.draftId);
      draftUploads.push(id);
      return HttpResponse.json({ id, status: "ready", expiresAt: "2099-01-01T00:00:00Z" }, { status: 201 });
    }),
    http.delete("*/api/v1/*/photo-drafts/:draftId", ({ params }) => {
      discarded.push(String(params.draftId));
      return new HttpResponse(null, { status: 204 });
    }),
  );
});
afterEach(() => vi.restoreAllMocks());

function adminPage() {
  return renderWithProviders(<VesselPage mode="admin" />, { route: "/console/vessels/v1", path: "/console/vessels/:id" });
}

function ownerPage() {
  return renderWithProviders(<VesselPage mode="personal" />, { route: "/account/vessels/v1", path: "/account/vessels/:id" });
}

function adminHandlers(extra: Parameters<typeof server.use> = []) {
  server.use(
    ...extra,
    http.get("*/api/v1/admin/vessels/v1", () => HttpResponse.json(adminVessel)),
    http.get("*/api/v1/admin/vessels/v1/photos", () => HttpResponse.json([])),
  );
}

function ownerHandlers(extra: Parameters<typeof server.use> = []) {
  server.use(
    ...extra,
    http.get("*/api/v1/vessel-types", () => HttpResponse.json([kayakType])),
    http.get("*/api/v1/vessels/v1", () => HttpResponse.json(ownerVessel)),
    http.get("*/api/v1/insurance-policies/mine", () => HttpResponse.json([])),
    http.get("*/api/v1/vessels/v1/photos", () => HttpResponse.json([])),
  );
}

describe("vessel conversation — admin", () => {
  it("uploads photos as NOT shared, sends their ids with Ask the owner to reply, then clears and reloads", async () => {
    const sent: unknown[] = [];
    const reads: string[] = [];
    let timelineReads = 0;
    let changed = 0;
    window.addEventListener(ACTION_ITEMS_CHANGED, () => changed++);
    adminHandlers([
      http.get("*/api/v1/admin/vessels/v1/messages", () => HttpResponse.json(thread())),
      http.get("*/api/v1/admin/vessels/v1/timeline", () => {
        timelineReads++;
        return HttpResponse.json(timelineReads > 1 ? [{ at: "2026-10-19T09:00:00Z", kind: "message", message: { ...staffMessage, body: "Please check it." } }] : []);
      }),
      http.post("*/api/v1/admin/vessels/v1/messages/read", () => {
        reads.push("admin");
        return new HttpResponse(null, { status: 204 });
      }),
      http.post("*/api/v1/admin/vessels/v1/messages", async ({ request }) => {
        sent.push(await request.json());
        return HttpResponse.json(staffMessage, { status: 201 });
      }),
    ]);
    const { user } = adminPage();
    await screen.findByRole("heading", { name: "Sea Breeze" });
    await waitFor(() => expect(reads).toEqual(["admin"]));
    await waitFor(() => expect(changed).toBeGreaterThan(0));

    const composer = await screen.findByRole("group", { name: "Write to the owner" });
    expect(within(composer).getByText("Photos you send are shared with the owner and emailed to them.")).toBeInTheDocument();
    const files = [new File(["a"], "a.jpg", { type: "image/jpeg" }), new File(["b"], "b.jpg", { type: "image/jpeg" })];
    await user.upload(within(composer).getByLabelText("Add photos to the message"), files);
    await waitFor(() => expect(draftUploads).toHaveLength(2));
    const strip = await within(composer).findByRole("list", { name: "Photos to send" });
    expect(within(strip).getByText("a.jpg")).toBeInTheDocument();
    expect(within(strip).getByText("b.jpg")).toBeInTheDocument();

    await user.click(within(strip).getByRole("button", { name: "Remove photo 1" }));
    await user.type(within(composer).getByLabelText("Message"), "Your bow line is chafed.");
    await user.click(within(composer).getByRole("checkbox", { name: "Ask the owner to reply" }));
    await waitFor(() => expect(within(composer).getByRole("button", { name: "Send to Jane Doe" })).toBeEnabled());
    await user.click(within(composer).getByRole("button", { name: "Send to Jane Doe" }));
    await waitFor(() => expect(sent).toEqual([{ body: "Your bow line is chafed.", photoDraftIds: [draftUploads[1]], asksReply: true }]));
    await waitFor(() => expect(discarded).toContain(draftUploads[0]));
    // The composer empties, and the timeline reads again with the new message.
    await waitFor(() => expect(within(composer).getByLabelText("Message")).toHaveValue(""));
    expect(within(composer).queryByRole("list", { name: "Photos to send" })).toBeNull();
    expect(within(composer).getByRole("checkbox", { name: "Ask the owner to reply" })).not.toBeChecked();
    expect(await screen.findByText("Please check it.")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("replaces the composer with the server's reason", async () => {
    adminHandlers([
      http.get("*/api/v1/admin/vessels/v1/messages", () =>
        HttpResponse.json(thread({ canSend: false, cannotSendReason: "The owner removed this vessel." })),
      ),
    ]);
    adminPage();
    expect(await screen.findByText("The owner removed this vessel.")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Write to the owner" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Send to Jane Doe" })).toBeNull();
  });

  it("offers supported email choices and keeps in-app and SMS availability explicit", async () => {
    let sent: unknown;
    adminHandlers([
      http.get("*/api/v1/admin/vessels/v1/messages", () => HttpResponse.json(thread({ emailAvailable: true }))),
      http.post("*/api/v1/admin/vessels/v1/messages", async ({ request }) => { sent = await request.json(); return HttpResponse.json(staffMessage, { status: 201 }); }),
    ]);
    const { user } = adminPage();
    const composer = await screen.findByRole("group", { name: "Write to the owner" });
    expect(within(composer).getByRole("checkbox", { name: "Email" })).toBeChecked();
    expect(within(composer).getByRole("checkbox", { name: "In app" })).toBeDisabled();
    expect(within(composer).getByRole("checkbox", { name: "SMS · not set up" })).toBeDisabled();
    // The checkboxes show the delivery. The note does not repeat them (#827).
    expect(within(composer).getByText("Photos you add go with it.")).toBeInTheDocument();
    await user.click(within(composer).getByRole("checkbox", { name: "Email" }));
    expect(within(composer).getByText("Photos you add go with it.")).toBeInTheDocument();
    await user.type(within(composer).getByLabelText("Message"), "In-app update");
    await user.click(within(composer).getByRole("button", { name: "Send to Jane Doe" }));
    await waitFor(() => expect(sent).toEqual({ body: "In-app update", photoDraftIds: [], asksReply: false, notifyEmail: false }));
  });

  it("keeps a failed draft for retry and does not label a failed email as sent", async () => {
    let posts = 0;
    adminHandlers([
      http.get("*/api/v1/admin/vessels/v1/messages", () => HttpResponse.json(thread({ emailAvailable: false }))),
      http.get("*/api/v1/admin/vessels/v1/timeline", () => HttpResponse.json([
        { kind: "message", at: staffMessage.createdAt, message: { ...staffMessage, photos: [], emailRequested: true, emailStatus: "failed" } },
        { kind: "message", at: "2026-10-17T10:00:00Z", message: { ...staffMessage, id: "historic", body: "Historical", photos: [] } },
      ])),
      http.post("*/api/v1/admin/vessels/v1/messages", () => {
        posts++;
        return posts === 1 ? HttpResponse.json({ message: "Please retry this message." }, { status: 503 }) : HttpResponse.json(staffMessage, { status: 201 });
      }),
    ]);
    const { user } = adminPage();
    const composer = await screen.findByRole("group", { name: "Write to the owner" });
    expect(within(composer).getByRole("checkbox", { name: "Email · unavailable" })).toBeDisabled();
    expect(await screen.findByText("Email failed")).toBeInTheDocument();
    expect(screen.queryByText("Email sent")).toBeNull();
    await user.type(within(composer).getByLabelText("Message"), "Keep my draft");
    await user.click(within(composer).getByRole("button", { name: "Send to Jane Doe" }));
    expect(await within(composer).findByRole("alert")).toHaveTextContent("Please retry this message.");
    expect(within(composer).getByLabelText("Message")).toHaveValue("Keep my draft");
    await user.click(within(composer).getByRole("button", { name: "Send to Jane Doe" }));
    await waitFor(() => expect(within(composer).getByLabelText("Message")).toHaveValue(""));
    expect(posts).toBe(2);
  });

  it("shows the timeline with day headings, linked records, muted system entries and a private photo marked", async () => {
    adminHandlers([
      http.get("*/api/v1/admin/vessels/v1/messages", () => HttpResponse.json(thread())),
      http.get("*/api/v1/admin/vessels/v1/timeline", () => HttpResponse.json(timeline(true))),
    ]);
    adminPage();
    const tl = await screen.findByRole("list", { name: "Logbook history" });
    expect(await within(tl).findByRole("link", { name: "Applied for a Mooring permit" })).toHaveAttribute("href", "/console/permits/a1");
    expect(await within(tl).findByText("Oct 18, 2026")).toBeInTheDocument();
    expect(within(tl).getByText("Boss Admin added 1 photo.")).toBeInTheDocument();
    expect(within(tl).getByText("Not shared")).toBeInTheDocument();
    expect(within(tl).getByText("Your bow line is chafed.")).toBeInTheDocument();
    expect(within(tl).getByText("Asked for a reply")).toBeInTheDocument();
    expect(within(tl).getByText("The harbormaster shared 1 photo")).toBeInTheDocument();
    // A message photo opens the full image in the admin's own area.
    const img = within(tl).getByRole("img", { name: "Chafed line" });
    expect(img).toHaveAttribute("src", "/provincetown/api/v1/admin/vessels/v1/photos/p-sent/image?size=thumb");
    expect(img.closest("button")).toHaveAccessibleName("Open photo: Chafed line");
  });
});

describe("vessel conversation — owner", () => {
  it("shows the owner's timeline with no private photo, and replies with an owner photo", async () => {
    const sent: unknown[] = [];
    const reads: string[] = [];
    ownerHandlers([
      http.get("*/api/v1/vessels/v1/messages", () => HttpResponse.json(thread({ awaitingOwner: true }))),
      http.get("*/api/v1/vessels/v1/timeline", () => HttpResponse.json(timeline(false))),
      http.post("*/api/v1/vessels/v1/messages/read", () => {
        reads.push("owner");
        return new HttpResponse(null, { status: 204 });
      }),
      http.post("*/api/v1/vessels/v1/messages", async ({ request }) => {
        sent.push(await request.json());
        return HttpResponse.json({ ...staffMessage, authorRole: "owner" }, { status: 201 });
      }),
    ]);
    const { user } = ownerPage();
    const tl = await screen.findByRole("list", { name: "Logbook history" });
    expect(await within(tl).findByRole("link", { name: "Applied for a Mooring permit" })).toHaveAttribute("href", "/permits/a1");
    expect(within(tl).queryByText("Not shared")).toBeNull();
    expect(within(tl).getByRole("img", { name: "Chafed line" })).toHaveAttribute("src", "/provincetown/api/v1/vessels/v1/photos/p-sent/image?size=thumb");
    await waitFor(() => expect(reads).toEqual(["owner"]));

    const composer = screen.getByRole("group", { name: "Reply" });
    expect(within(composer).queryByRole("checkbox", { name: "Ask the owner to reply" })).toBeNull();
    await user.upload(within(composer).getByLabelText("Add photos to the message"), new File(["a"], "a.jpg", { type: "image/jpeg" }));
    await within(composer).findByRole("list", { name: "Photos to send" });
    await waitFor(() => expect(draftUploads).toHaveLength(1));
    await user.type(within(composer).getByLabelText("Message"), "Fixed it.");
    await user.click(within(composer).getByRole("button", { name: "Send reply" }));
    await waitFor(() => expect(sent).toEqual([{ body: "Fixed it.", photoDraftIds: [draftUploads[0]] }]));

    // The owner's page holds the vessel form too: the composer is never a nested form.
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });
});


function image(name: string) { return new File([name], name, { type: "image/jpeg" }); }
// A drop starts async work (the previews, the upload queue). Wait inside act until it has run, so
// the next check sees its result. A check right after a bare fireEvent failed at random.
async function drop(composer: HTMLElement, files: File[]) {
  await act(async () => {
    fireEvent.drop(within(composer).getByRole("region", { name: "Drop photos here" }), { dataTransfer: { types: ["Files"], files } });
  });
}
// The queue starts an upload in an effect after a state change, and the next one in a promise
// callback. A check right after the action can run before them, so wait for the positive signal.
const uploadsStarted = (upload: { calls: unknown[] }, n: number) => waitFor(() => expect(upload.calls).toHaveLength(n));
function controlledUploads() {
  const calls: { id: string; file: File; options: draftTransport.DraftUploadOptions; resolve: (value: draftTransport.DraftUploadResult) => void }[] = [];
  vi.spyOn(draftTransport, "uploadPhotoDraft").mockImplementation((_mode, _vessel, id, file, options) => new Promise((resolve) => { calls.push({ id, file, options, resolve }); }));
  const complete = async (index: number) => { await act(async () => { calls[index].resolve({ ok: true, draft: { id: calls[index].id, status: "ready", expiresAt: "2099-01-01T00:00:00Z" } }); }); };
  return { calls, complete };
}

it("immediately previews eight photos, uploads two at a time and shows real or indeterminate progress without sending", async () => {
  const upload = controlledUploads();
  ownerHandlers();
  ownerPage();
  const composer = await screen.findByRole("group", { name: "Reply" });
  await drop(composer, Array.from({ length: 8 }, (_, i) => image(`boat${i}.jpg`)));
  await waitFor(() => expect(within(composer).getAllByRole("img")).toHaveLength(8));
  await uploadsStarted(upload, 2);
  expect(within(composer).getByRole("button", { name: "Send reply" })).toBeDisabled();
  expect(within(composer).getByRole("button", { name: "Choose photos" })).toBeEnabled();
  act(() => upload.calls[0].options.onProgress({ loaded: 25, total: 100 }));
  await waitFor(() => expect(within(composer).getByRole("progressbar", { name: "Upload progress for boat0.jpg" })).toHaveAttribute("aria-valuenow", "25"));
  expect(within(composer).getByRole("progressbar", { name: "Upload progress for boat1.jpg" })).not.toHaveAttribute("aria-valuenow");
  act(() => upload.calls[0].options.onProcessing());
  await waitFor(() => expect(within(composer).getByRole("status", { name: "Upload status for boat0.jpg" })).toHaveTextContent("Processing photo"));
  await upload.complete(0);
  await uploadsStarted(upload, 3);
  for (let i = 1; i < 8; i++) {
    await waitFor(() => expect(upload.calls.length).toBeGreaterThan(i)); // the queue starts upload i
    await upload.complete(i);
  }
  await waitFor(() => expect(within(composer).getAllByText("Ready to send")).toHaveLength(8));
  expect(within(composer).getByText("Photos are ready. Send the message to share them.")).toBeInTheDocument();
  await waitFor(() => expect(within(composer).getByRole("button", { name: "Send reply" })).toBeEnabled());
});

it("retains thumbnails and message text through upload and send retries, reusing successful drafts", async () => {
  const upload = controlledUploads();
  const sent: unknown[] = [];
  adminHandlers([http.get("*/api/v1/admin/vessels/v1/messages", () => HttpResponse.json(thread())), http.post("*/api/v1/admin/vessels/v1/messages", async ({ request }) => {
    sent.push(await request.json());
    return sent.length === 1 ? HttpResponse.json({ message: "Retry this message." }, { status: 503 }) : HttpResponse.json(staffMessage, { status: 201 });
  })]);
  const { user } = adminPage();
  const composer = await screen.findByRole("group", { name: "Write to the owner" });
  await user.type(within(composer).getByLabelText("Message"), "My draft");
  await drop(composer, [image("a.jpg"), image("b.jpg")]);
  await uploadsStarted(upload, 2);
  await upload.complete(0);
  await act(async () => upload.calls[1].resolve({ ok: false, status: 503, message: "Retry this photo." }));
  expect(await within(composer).findByRole("alert")).toHaveTextContent("Retry this photo.");
  await user.click(await within(composer).findByRole("button", { name: "Retry upload b.jpg" }));
  await uploadsStarted(upload, 3);
  expect(upload.calls[2].id).toBe(upload.calls[1].id);
  expect(upload.calls[2].options.retry).toBe(true);
  await upload.complete(2);
  await user.click(within(composer).getByRole("button", { name: "Send to Jane Doe" }));
  expect(await within(composer).findByRole("alert")).toHaveTextContent("Retry this message.");
  await waitFor(() => expect(within(composer).getByLabelText("Message")).toHaveValue("My draft"));
  expect(within(composer).getAllByRole("img")).toHaveLength(2);
  await user.click(within(composer).getByRole("button", { name: "Send to Jane Doe" }));
  await waitFor(() => expect(within(composer).getByLabelText("Message")).toHaveValue(""));
  expect(upload.calls).toHaveLength(3);
  expect(sent).toEqual(Array(2).fill({ body: "My draft", photoDraftIds: [upload.calls[0].id, upload.calls[1].id], asksReply: false }));
});

it("cancels and retries with a fresh reservation and ignores stale completion after removal", async () => {
  const upload = controlledUploads();
  const revoke = vi.spyOn(URL, "revokeObjectURL");
  ownerHandlers();
  const { user, unmount } = ownerPage();
  const composer = await screen.findByRole("group", { name: "Reply" });
  await drop(composer, [image("cancel.jpg"), image("remove.jpg")]);
  await uploadsStarted(upload, 2);
  await user.click(await within(composer).findByRole("button", { name: "Cancel upload cancel.jpg" }));
  await waitFor(() => expect(upload.calls[0].options.signal.aborted).toBe(true));
  await act(async () => upload.calls[0].resolve({ ok: false, status: 0, message: "Cancelled", aborted: true }));
  await user.click(await within(composer).findByRole("button", { name: "Retry upload cancel.jpg" }));
  await uploadsStarted(upload, 3);
  expect(upload.calls[2].id).not.toBe(upload.calls[0].id);
  await user.click(within(composer).getByRole("button", { name: "Remove photo 2" }));
  await waitFor(() => expect(upload.calls[1].options.signal.aborted).toBe(true));
  await upload.complete(1);
  await waitFor(() => expect(within(composer).queryByText("remove.jpg")).toBeNull());
  await waitFor(() => expect(discarded).toContain(upload.calls[1].id));
  unmount();
  await waitFor(() => expect(upload.calls[2].options.signal.aborted).toBe(true));
  expect(revoke).toHaveBeenCalledTimes(2);
  await upload.complete(2);
  await waitFor(() => expect(discarded).toContain(upload.calls[2].id));
});

it("preserves message drafts and selections after invalid or too many dropped files", async () => {
  controlledUploads();
  ownerHandlers();
  const { user } = ownerPage();
  const composer = await screen.findByRole("group", { name: "Reply" });
  await user.type(within(composer).getByLabelText("Message"), "My reply draft");
  await drop(composer, [image("keep.jpg")]);
  await waitFor(() => expect(within(composer).getAllByRole("img")).toHaveLength(1));
  await drop(composer, [new File(["pdf"], "bad.pdf", { type: "application/pdf" })]);
  await waitFor(() => expect(within(composer).getByRole("alert")).toHaveTextContent("bad.pdf: use a JPEG, PNG or WebP photo."));
  await drop(composer, Array.from({ length: 50 }, (_, i) => image(`${i}.jpg`)));
  await waitFor(() => expect(within(composer).getByRole("alert")).toHaveTextContent("Attach at most 50 photos to one message."));
  expect(within(composer).getAllByRole("img")).toHaveLength(1);
  expect(within(composer).getByLabelText("Message")).toHaveValue("My reply draft");
  await user.click(within(composer).getByRole("button", { name: "Remove photo 1" }));
  await waitFor(() => expect(within(composer).queryByRole("list", { name: "Photos to send" })).toBeNull());
});

it("blocks attachment changes while explicitly sending and preserves the standalone modal draft", async () => {
  const upload = controlledUploads();
  let finish!: () => void;
  const pending = new Promise<void>((resolve) => { finish = resolve; });
  const sent: unknown[] = [];
  ownerHandlers([http.post("*/api/v1/vessels/v1/messages", async ({ request }) => { sent.push(await request.json()); await pending; return HttpResponse.json(staffMessage, { status: 201 }); })]);
  const { user } = ownerPage();
  const composer = await screen.findByRole("group", { name: "Reply" });
  await drop(composer, [image("message.jpg")]);
  await uploadsStarted(upload, 1);
  await upload.complete(0);
  await waitFor(() => expect(within(composer).getByRole("button", { name: "Send reply" })).toBeEnabled());
  await user.click(within(composer).getByRole("button", { name: "Send reply" }));
  // The send reads the CSRF token, then posts. Under the load of the whole suite that can take
  // more than the default second, so this wait allows more.
  await waitFor(() => expect(sent).toHaveLength(1));
  await waitFor(() => expect(within(composer).getByRole("button", { name: "Remove photo 1" })).toBeDisabled());
  expect(within(composer).getByRole("button", { name: "Choose photos" })).toBeDisabled();
  await drop(composer, [image("blocked.jpg")]);
  expect(within(composer).queryByText("blocked.jpg")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Add photos" }));
  const dialog = await screen.findByRole("dialog", { name: "Add photos" });
  await user.type(within(dialog).getByLabelText("Caption (optional)"), "Keep this modal draft");
  await drop(dialog, [image("standalone.jpg")]);
  await waitFor(() => expect(within(dialog).getByText("standalone.jpg")).toBeInTheDocument());
  finish();
  await waitFor(() => expect(within(composer).queryByRole("list", { name: "Photos to send" })).toBeNull());
  expect(screen.getByRole("dialog", { name: "Add photos" })).toBe(dialog);
  await waitFor(() => expect(within(dialog).getByLabelText("Caption (optional)")).toHaveValue("Keep this modal draft"));
  expect(within(dialog).getByText("standalone.jpg")).toBeInTheDocument();
  expect(upload.calls).toHaveLength(1);
});

it("retries expired drafts with a new identity and cancels queued files without starting them", async () => {
  const upload = controlledUploads();
  ownerHandlers();
  const { user } = ownerPage();
  const composer = await screen.findByRole("group", { name: "Reply" });
  await drop(composer, [image("expired.jpg"), image("active.jpg"), image("queued.jpg")]);
  await uploadsStarted(upload, 2);
  await user.click(await within(composer).findByRole("button", { name: "Cancel upload queued.jpg" }));
  await act(async () => upload.calls[0].resolve({ ok: false, status: 410, expired: true, message: "Expired upload" }));
  await user.click(await within(composer).findByRole("button", { name: "Retry upload expired.jpg" }));
  // The retry starts the upload after the click's state update, so wait for it.
  await uploadsStarted(upload, 3);
  expect(upload.calls[2].id).not.toBe(upload.calls[0].id);
  expect(upload.calls[2].options.retry).toBe(false);
  await upload.complete(1);
  await upload.complete(2);
  expect(within(composer).getByRole("button", { name: "Send reply" })).toBeDisabled();
  expect(await within(composer).findByText("Retry failed or cancelled photos, or remove them before sending.")).toBeInTheDocument();
  await user.click(within(composer).getByRole("button", { name: "Remove photo 3" }));
  await waitFor(() => expect(within(composer).getByRole("button", { name: "Send reply" })).toBeEnabled());
});

it("attaches and sends more than ten photos (12 and up to 50) in one vessel message", async () => {
  const sent: unknown[] = [];
  adminHandlers([
    http.get("*/api/v1/admin/vessels/v1/messages", () => HttpResponse.json(thread())),
    http.post("*/api/v1/admin/vessels/v1/messages", async ({ request }) => {
      sent.push(await request.json());
      return HttpResponse.json(staffMessage, { status: 201 });
    }),
  ]);
  const { user } = adminPage();
  const composer = await screen.findByRole("group", { name: "Write to the owner" });
  const files = Array.from({ length: 12 }, (_, i) => image(`hull-${i}.jpg`));
  await drop(composer, files);
  await waitFor(() => expect(draftUploads).toHaveLength(12));
  await waitFor(() => expect(within(composer).getAllByText("Ready to send")).toHaveLength(12));
  await user.type(within(composer).getByLabelText("Message"), "Twelve inspection photos");
  await user.click(within(composer).getByRole("button", { name: "Send to Jane Doe" }));
  await waitFor(() => expect(sent).toHaveLength(1));
  expect(sent[0]).toEqual({
    body: "Twelve inspection photos",
    photoDraftIds: expect.any(Array),
    asksReply: false,
  });
  const sentIds = (sent[0] as { photoDraftIds: string[] }).photoDraftIds;
  expect(sentIds).toHaveLength(12);
  expect([...sentIds].sort()).toEqual([...draftUploads].sort());
});

it("shares SubjectPills in VesselHistory for admin and owner without exposing vessel scope or unauthorized links", async () => {
  adminHandlers([
    http.get("*/api/v1/admin/vessels/v1/messages", () => HttpResponse.json(thread())),
    http.get("*/api/v1/admin/vessels/v1/timeline", () =>
      HttpResponse.json([
        {
          at: "2026-10-17T10:00:00Z",
          kind: "permit",
          event: "granted",
          title: "Granted, permit M-114",
          link: "/admin/permits/M-114",
          permitId: "p-1",
          permitNumber: "M-114",
        },
      ]),
    ),
    http.get("*/api/v1/admin/activity", () =>
      HttpResponse.json({
        items: [
          {
            id: 77,
            occurredAt: "2026-10-18T11:00:00Z",
            recordedAt: "2026-10-18T11:00:00Z",
            kind: "mooring.inspection_recorded",
            category: "permits",
            prominence: "major",
            actorKind: "staff",
            actorName: "Boss Admin",
            subjectUserId: "m1",
            subjectName: "Jane Doe",
            vesselId: "v1",
            vesselName: "Sea Breeze",
            mooringId: "moor-1",
            summary: "Boss Admin recorded a pass inspection on mooring M-114",
            link: "/console/moorings/moor-1",
            detail: { mooringLabel: "M-114" },
            subjects: [
              { kind: "vessel", id: "v1", link: "/console/vessels/v1" },
              { kind: "person", id: "m1", link: "/console/users/m1" },
              { kind: "mooring", id: "moor-1", link: "/console/moorings/moor-1" },
              { kind: "person", id: "hidden-1", link: "" },
            ],
          },
        ],
        latestRecordedAt: new Date().toISOString(),
      }),
    ),
    http.get("*/api/v1/admin/activity/counts", () => HttpResponse.json({ counts: { permits: 1 } })),
  ]);

  adminPage();
  const tl = await screen.findByRole("list", { name: "Logbook history" });
  const activityRow = await within(tl).findByTestId("activity-77");
  // Vessel pill for v1 is omitted on the v1 vessel page; person & mooring pills render cleanly.
  expect(within(activityRow).queryByRole("link", { name: /Vessel/ })).toBeNull();
  expect(within(activityRow).getByRole("link", { name: /Person.*Jane Doe/ })).toHaveAttribute("href", "/console/users/m1");
  const mooringPill = within(activityRow).getByRole("link", { name: /Mooring.*M-114/ });
  expect(mooringPill).toHaveAttribute("href", "/console/moorings/moor-1");
  expect(within(mooringPill).getByText("M-114")).toHaveClass("tideline-mono");
  expect(activityRow.querySelector("time")).toHaveClass("tideline-tabular");

  const permitPill = within(tl).getByRole("link", { name: /Permit.*M-114/ });
  expect(permitPill).toHaveAttribute("href", "/console/permits/M-114");
  expect(within(permitPill).getByText("M-114")).toHaveClass("tideline-mono");
});

it("omits admin routes and hidden records from owner VesselHistory SubjectPills", async () => {
  ownerHandlers([
    http.get("*/api/v1/vessels/v1/messages", () => HttpResponse.json(thread())),
    http.get("*/api/v1/vessels/v1/timeline", () =>
      HttpResponse.json([
        {
          at: "2026-10-17T10:00:00Z",
          kind: "permit",
          event: "granted",
          title: "Granted, permit M-114",
          link: "/permits/M-114",
          permitId: "p-1",
          permitNumber: "M-114",
        },
        {
          at: "2026-10-18T10:00:00Z",
          kind: "application",
          event: "applied",
          title: "Restricted application",
          link: "/console/permits/secret-app",
          applicationId: "secret-app",
          reference: "2026-9999",
        },
      ]),
    ),
  ]);

  ownerPage();
  const tl = await screen.findByRole("list", { name: "Logbook history" });
  const permitPill = await within(tl).findByRole("link", { name: /Permit.*M-114/ });
  expect(permitPill).toHaveAttribute("href", "/permits/M-114");
  expect(within(permitPill).getByText("M-114")).toHaveClass("tideline-mono");
  // Unauthorized admin route is omitted in personal mode; title stays plain text without a link.
  expect(within(tl).queryByRole("link", { name: /2026-9999/ })).toBeNull();
  expect(within(tl).queryByRole("link", { name: "Restricted application" })).toBeNull();
  expect(within(tl).getByText("Restricted application")).toBeInTheDocument();
});
