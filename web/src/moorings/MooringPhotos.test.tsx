import { useState } from "react";
import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, fireEvent, waitFor } from "@testing-library/react";
import { controlledPhotoUploads } from "../test/photoUploads";
import { logbookItem } from "../test/logbook";
import { renderWithProviders, screen, within } from "../test/renderWithProviders";
import { defaultMe, server } from "../test/server";
import * as transport from "../lib/uploadForm";
import MooringPage from "./MooringPage";
import { MooringPhotos } from "./MooringPhotos";
import { mooringPhotoUrl, uploadMooringPhoto, type MooringPhoto } from "./uploadMooringPhoto";

const MOORING_ID = "11111111-1111-1111-1111-111111111111";
const MOORING_ID_2 = "33333333-3333-3333-3333-333333333333";

const sampleMooring = {
  id: MOORING_ID,
  geom: { type: "Point", coordinates: [-70.18456, 42.05123] },
  reservedRadiusM: 15,
  status: "assigned",
  physicalState: "set_in_service",
  ownerUserId: "22222222-2222-2222-2222-222222222222",
  label: "M-114",
  useClass: "Commercial",
  season: "Apr 15 – Nov 15",
  ratedCapacityFt: 36,
  transientUse: false,
  fieldValues: {},
  removedAt: null,
};

const inspectionPhoto: MooringPhoto = {
  id: "photo-1",
  mooringId: MOORING_ID,
  inspectionId: null,
  kind: "inspection",
  caption: "Top swivel check",
  contentType: "image/jpeg",
  sizeBytes: 2048,
  width: 1200,
  height: 900,
  uploadedByName: "Harbormaster Dana",
  createdAt: "2026-10-12T14:30:00Z",
  removedAt: null,
};

const hardwarePhoto: MooringPhoto = {
  id: "photo-2",
  mooringId: MOORING_ID,
  inspectionId: null,
  kind: "hardware",
  caption: "New bottom chain",
  contentType: "image/png",
  sizeBytes: 4096,
  width: 1600,
  height: 1200,
  uploadedByName: "Harbormaster Dana",
  createdAt: "2026-10-10T09:15:00Z",
  removedAt: null,
};

const archivedPhoto: MooringPhoto = {
  id: "photo-3",
  mooringId: MOORING_ID,
  inspectionId: null,
  kind: "hardware",
  caption: "Old pennant",
  contentType: "image/jpeg",
  sizeBytes: 1500,
  width: 800,
  height: 600,
  uploadedByName: "Harbormaster Dana",
  createdAt: "2026-09-01T10:00:00Z",
  removedAt: "2026-10-11T11:00:00Z",
};

function makeFile(name: string, type = "image/jpeg"): File {
  return new File(["photo-bytes"], name, { type });
}

describe("MooringPhotos and MooringPage photo actions", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    server.use(
      http.get("*/api/v1/admin/moorings/:id", ({ params }) =>
        HttpResponse.json({ ...sampleMooring, id: String(params.id) }),
      ),
      http.get("*/api/v1/admin/users", () => HttpResponse.json([])),
      http.get("*/api/v1/admin/vessels", () => HttpResponse.json([])),
    );
  });

  it("builds admin and holder photo URLs and preserves ErrorResponse field on uploadMooringPhoto", async () => {
    expect(mooringPhotoUrl("admin", MOORING_ID, "p1", "thumb")).toBe(
      `/provincetown/api/v1/admin/moorings/${MOORING_ID}/photos/p1/image?size=thumb`,
    );
    expect(mooringPhotoUrl("admin", MOORING_ID, "p1", "full", true)).toBe(
      `/provincetown/api/v1/admin/moorings/${MOORING_ID}/photos/p1/image?size=full&archived=true`,
    );
    expect(mooringPhotoUrl("personal", MOORING_ID, "p1", "thumb", true)).toBe(
      `/provincetown/api/v1/moorings/${MOORING_ID}/photos/p1/image?size=thumb`,
    );

    server.use(
      http.post("*/api/v1/admin/moorings/:id/photos", () =>
        HttpResponse.json(
          { message: "kind must be inspection or hardware", field: "kind" },
          { status: 400 },
        ),
      ),
    );

    const res = await uploadMooringPhoto(MOORING_ID, makeFile("shackle.jpg"), {
      kind: "hardware",
      caption: "Shackle",
    });
    expect(res).toEqual({
      ok: false,
      message: "kind must be inspection or hardware",
      field: "kind",
      status: 400,
      aborted: undefined,
    });
  });

  it("wires FactsBox preview, Chart-magenta + Add photos, kind upload, and duplicate-free Logbook refresh", async () => {
    let activePhotos: MooringPhoto[] = [hardwarePhoto];
    let activityCalls = 0;
    const uploadedBodies: string[] = [];

    server.use(
      http.get("*/api/v1/admin/moorings/:id/photos", () => HttpResponse.json(activePhotos)),
      http.post("*/api/v1/admin/moorings/:id/photos", async ({ request }) => {
        const raw = await request.text();
        uploadedBodies.push(raw);
        const created: MooringPhoto = {
          ...inspectionPhoto,
          id: "photo-new",
          kind: "inspection",
          caption: "Buoy top chain",
          createdAt: "2026-10-14T15:00:00Z",
        };
        activePhotos = [created, ...activePhotos];
        return HttpResponse.json(created, { status: 201 });
      }),
      http.get("*/api/v1/admin/activity", () => {
        activityCalls += 1;
        if (activityCalls === 1) {
          return HttpResponse.json({
            items: [
              logbookItem(10, {
                kind: "mooring.update",
                category: "setup",
                mooringId: MOORING_ID,
                summary: "Updated mooring M-114",
                occurredAt: "2026-10-10T09:00:00Z",
                recordedAt: "2026-10-10T09:00:00Z",
              }),
            ],
            latestRecordedAt: "2026-10-10T09:00:00Z",
          });
        }
        return HttpResponse.json({
          items: [
            logbookItem(11, {
              kind: "mooring.photo_added",
              category: "setup",
              mooringId: MOORING_ID,
              summary: "added an inspection photo to mooring M-114",
              occurredAt: "2026-10-14T15:00:00Z",
              recordedAt: "2026-10-14T15:00:00Z",
            }),
          ],
          latestRecordedAt: "2026-10-14T15:00:00Z",
        });
      }),
      http.get("*/api/v1/admin/activity/counts", () =>
        HttpResponse.json({ counts: { setup: activityCalls === 1 ? 1 : 2 } }),
      ),
    );

    const { user } = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${MOORING_ID}`,
      path: "/console/moorings/:id",
    });

    const factsBox = await screen.findByRole("banner", { name: "Mooring overview" });
    const addBtn = within(factsBox).getByRole("button", { name: "+ Add photos" });
    expect(addBtn).toHaveClass("bg-tideline-magenta", "min-h-11", "text-white");

    // FactsBox preview renders active photo and gallery uses .tideline-tabular date
    expect(
      await within(factsBox).findByRole("button", { name: "Open mooring photo: New bottom chain" }),
    ).toBeInTheDocument();

    const photosRegion = screen.getByRole("region", { name: "Photos" });
    const listDate = within(photosRegion).getByText("Oct 10, 2026");
    expect(listDate).toHaveClass("tideline-tabular");

    const logbook = screen.getByRole("region", { name: "Logbook" });
    expect(await within(logbook).findByText("Updated mooring M-114")).toBeInTheDocument();

    // Open upload dialog and upload an inspection photo
    await user.click(addBtn);
    const dialog = screen.getByRole("dialog", { name: "Add photos" });
    expect(dialog.querySelector(".tideline-type")).not.toBeNull();

    await user.upload(
      within(dialog).getByLabelText("Choose photos to upload"),
      makeFile("inspection-buoy.jpg"),
    );
    await user.selectOptions(within(dialog).getByLabelText("Photo type"), "inspection");
    await user.type(within(dialog).getByLabelText("Caption (optional)"), "Buoy top chain");
    await user.click(within(dialog).getByRole("button", { name: "Add photos" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(uploadedBodies).toHaveLength(1);
    expect(uploadedBodies[0]).toContain('name="kind"');
    expect(uploadedBodies[0]).toContain("inspection");
    expect(uploadedBodies[0]).toContain("Buoy top chain");
    expect(uploadedBodies[0]).toContain("inspection-buoy.jpg");

    // FactsBox preview updates to the newly uploaded photo, and focus returns to + Add photos
    expect(
      await within(factsBox).findByRole("button", { name: "Open mooring photo: Buoy top chain" }),
    ).toBeInTheDocument();
    expect(addBtn).toHaveFocus();

    // Logbook refreshes with one mooring.photo_added entry and no duplicates on subsequent visibility refresh
    expect(
      await within(logbook).findByText("added an inspection photo to mooring M-114"),
    ).toBeInTheDocument();
    expect(within(logbook).getAllByTestId("activity-11")).toHaveLength(1);

    fireEvent(document, new Event("visibilitychange"));
    await waitFor(() => expect(activityCalls).toBeGreaterThanOrEqual(3));
    expect(within(logbook).getAllByTestId("activity-11")).toHaveLength(1);
  });

  it("handles partial upload failures and inline ErrorResponse retry without duplicating saved photos", async () => {
    const uploads = controlledPhotoUploads();
    let activePhotos: MooringPhoto[] = [];

    server.use(
      http.get("*/api/v1/admin/moorings/:id/photos", () => HttpResponse.json(activePhotos)),
    );

    const onPhotosLoaded = vi.fn();
    const onChanged = vi.fn();
    const { user } = renderWithProviders(
      <MooringPhotos
        mooringId={MOORING_ID}
        mode="admin"
        onPhotosLoaded={onPhotosLoaded}
        onChanged={onChanged}
      />,
      { route: `/console/moorings/${MOORING_ID}`, path: "/console/moorings/:id" },
    );

    await user.click(await screen.findByRole("button", { name: "+ Add photos" }));
    const dialog = screen.getByRole("dialog", { name: "Add photos" });

    const files = [makeFile("first.jpg"), makeFile("second.jpg")];
    await user.upload(within(dialog).getByLabelText("Choose photos to upload"), files);
    await user.selectOptions(within(dialog).getByLabelText("Photo type"), "hardware");
    await user.click(within(dialog).getByRole("button", { name: "Add photos" }));

    await waitFor(() => expect(uploads.calls).toHaveLength(1));
    expect(uploads.calls[0].form.get("kind")).toBe("hardware");

    activePhotos = [{ ...hardwarePhoto, id: "saved-1", caption: "First saved" }];
    await uploads.complete(0, activePhotos[0]);

    await waitFor(() => expect(uploads.calls).toHaveLength(2));
    await act(async () => {
      uploads.calls[1].resolve({
        ok: false,
        status: 415,
        message: "Use a JPEG, PNG, or WebP photo.",
        field: "file",
      });
    });

    // Dialog stays open, first is saved, second shows inline ErrorResponse + Retry
    const alerts = await within(dialog).findAllByRole("alert");
    expect(alerts.some((el) => el.textContent?.includes("Use a JPEG, PNG, or WebP photo."))).toBe(true);
    expect(within(dialog).getByLabelText("Upload status for first.jpg")).toHaveTextContent("Photo added");
    expect(within(dialog).getByLabelText("Upload status for second.jpg")).toHaveTextContent("Upload failed");
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1));
    expect(onPhotosLoaded).toHaveBeenLastCalledWith([
      expect.objectContaining({ id: "saved-1", caption: "First saved" }),
    ]);

    // Retrying second.jpg uploads ONLY second.jpg (never duplicates first.jpg)
    await user.click(within(dialog).getByRole("button", { name: "Retry upload second.jpg" }));
    await waitFor(() => expect(uploads.calls).toHaveLength(3));
    expect((uploads.calls[2].form.get("file") as File).name).toBe("second.jpg");

    activePhotos = [
      { ...hardwarePhoto, id: "saved-2", caption: "Second saved" },
      ...activePhotos,
    ];
    await uploads.complete(2, activePhotos[0]);

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.getByRole("button", { name: "Open photo: First saved" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Open photo: Second saved" })).toBeInTheDocument();
  });

  it("maps ErrorResponse field errors in upload dialog (kind/caption) and clears them on edit", async () => {
    vi.spyOn(transport, "uploadForm").mockResolvedValueOnce({
      ok: false,
      status: 400,
      message: "caption must be 300 characters or fewer",
      field: "caption",
    });

    server.use(http.get("*/api/v1/admin/moorings/:id/photos", () => HttpResponse.json([])));

    const { user } = renderWithProviders(
      <MooringPhotos mooringId={MOORING_ID} mode="admin" />,
      { route: `/console/moorings/${MOORING_ID}`, path: "/console/moorings/:id" },
    );

    await user.click(await screen.findByRole("button", { name: "+ Add photos" }));
    const dialog = screen.getByRole("dialog", { name: "Add photos" });
    await user.upload(within(dialog).getByLabelText("Choose photos to upload"), makeFile("chain.jpg"));
    await user.type(within(dialog).getByLabelText("Caption (optional)"), "Too long");
    await user.click(within(dialog).getByRole("button", { name: "Add photos" }));

    const captionInput = within(dialog).getByLabelText("Caption (optional)");
    await waitFor(() => expect(captionInput).toHaveAttribute("aria-invalid", "true"));
    expect(within(dialog).getAllByText("caption must be 300 characters or fewer").length).toBeGreaterThanOrEqual(1);

    await user.type(captionInput, " fixed");
    expect(captionInput).toHaveAttribute("aria-invalid", "false");
  });

  it("edits caption inline with ErrorResponse retry, soft-deletes, and restores from Archived tab", async () => {
    let activeList: MooringPhoto[] = [inspectionPhoto];
    let archivedList: MooringPhoto[] = [archivedPhoto];
    let patchAttempts = 0;
    const onChanged = vi.fn();

    server.use(
      http.get("*/api/v1/admin/moorings/:id/photos", ({ request }) => {
        const archived = new URL(request.url).searchParams.get("archived") === "true";
        return HttpResponse.json(archived ? archivedList : activeList);
      }),
      http.patch("*/api/v1/admin/moorings/:id/photos/:photoId", async ({ request, params }) => {
        patchAttempts += 1;
        if (patchAttempts === 1) {
          return HttpResponse.json(
            { message: "Remove invalid characters from the caption.", field: "caption" },
            { status: 400 },
          );
        }
        const body = (await request.json()) as { caption: string };
        activeList = activeList.map((p) =>
          p.id === params.photoId ? { ...p, caption: body.caption } : p,
        );
        return HttpResponse.json(activeList[0]);
      }),
      http.delete("*/api/v1/admin/moorings/:id/photos/:photoId", ({ params }) => {
        const removed = activeList.find((p) => p.id === params.photoId);
        activeList = activeList.filter((p) => p.id !== params.photoId);
        if (removed) {
          archivedList = [{ ...removed, removedAt: "2026-10-15T10:00:00Z" }, ...archivedList];
        }
        return new HttpResponse(null, { status: 204 });
      }),
      http.post("*/api/v1/admin/moorings/:id/photos/:photoId/restore", ({ params }) => {
        const target = archivedList.find((p) => p.id === params.photoId)!;
        archivedList = archivedList.filter((p) => p.id !== params.photoId);
        const restored = { ...target, removedAt: null };
        activeList = [restored, ...activeList];
        return HttpResponse.json(restored);
      }),
    );

    const { user } = renderWithProviders(
      <MooringPhotos mooringId={MOORING_ID} mode="admin" onChanged={onChanged} />,
      { route: `/console/moorings/${MOORING_ID}`, path: "/console/moorings/:id" },
    );

    const thumbBtn = await screen.findByRole("button", { name: "Open photo: Top swivel check" });
    await user.click(thumbBtn);

    const dialog = screen.getByRole("dialog", { name: "Top swivel check" });
    const captionInput = within(dialog).getByLabelText("Caption");
    await user.clear(captionInput);
    await user.type(captionInput, "Updated swivel");
    await user.tab();

    await waitFor(() => expect(captionInput).toHaveAttribute("aria-invalid", "true"));
    expect(within(dialog).getAllByText("Remove invalid characters from the caption.").length).toBeGreaterThanOrEqual(1);
    expect(captionInput).toHaveValue("Updated swivel");

    await user.click(within(dialog).getByRole("button", { name: "Retry" }));
    expect(await within(dialog).findByText("Saved ✓")).toBeInTheDocument();
    expect(captionInput).toHaveAttribute("aria-invalid", "false");

    // Soft-delete photo
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    expect(within(dialog).getByText("Delete this photo?")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("No photos yet.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "+ Add photos" })).toHaveFocus();

    // Switch to Archived tab and restore
    await user.click(screen.getByRole("tab", { name: /Archived/ }));
    const archivedListEl = await screen.findByRole("list", { name: "Archived mooring photos" });
    expect(within(archivedListEl).getByText(/Updated swivel/)).toBeInTheDocument();

    const restoreButtons = within(archivedListEl).getAllByRole("button", { name: "Restore" });
    await user.click(restoreButtons[0]);

    await waitFor(() =>
      expect(within(archivedListEl).queryByText(/Updated swivel/)).not.toBeInTheDocument(),
    );
    await user.click(screen.getByRole("tab", { name: /Active/ }));
    expect(await screen.findByRole("button", { name: "Open photo: Updated swivel" })).toBeInTheDocument();
    expect(onChanged).toHaveBeenCalled();
  });

  it("supports keyboard navigation and restores focus to FactsBox preview or thumbnail on Escape", async () => {
    server.use(
      http.get("*/api/v1/admin/moorings/:id/photos", () =>
        HttpResponse.json([inspectionPhoto, hardwarePhoto]),
      ),
    );

    const { user } = renderWithProviders(<MooringPage />, {
      route: `/console/moorings/${MOORING_ID}`,
      path: "/console/moorings/:id",
    });

    // Trigger from FactsBox preview button
    const factsBox = await screen.findByRole("banner", { name: "Mooring overview" });
    const previewTrigger = await within(factsBox).findByRole("button", {
      name: "Open mooring photo: Top swivel check",
    });
    await user.click(previewTrigger);

    let dialog = screen.getByRole("dialog", { name: "Top swivel check" });
    expect(within(dialog).getByRole("button", { name: "Close" })).toHaveFocus();

    // ArrowRight navigates to next photo; ArrowLeft navigates back
    await user.keyboard("{ArrowRight}");
    dialog = await screen.findByRole("dialog", { name: "New bottom chain" });
    await user.keyboard("{ArrowLeft}");
    dialog = await screen.findByRole("dialog", { name: "Top swivel check" });

    // Typing ArrowLeft inside Caption input stays inside input without switching photos
    const captionInput = within(dialog).getByLabelText("Caption");
    await user.click(captionInput);
    await user.keyboard("{ArrowLeft}");
    expect(screen.getByRole("dialog", { name: "Top swivel check" })).toBeInTheDocument();

    // Escape closes viewer and restores focus to FactsBox preview button
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(previewTrigger).toHaveFocus();

    // Trigger from gallery thumbnail and close with Escape -> restores focus to thumbnail
    const thumbTrigger = screen.getByRole("button", { name: "Open photo: New bottom chain" });
    await user.click(thumbTrigger);
    expect(screen.getByRole("dialog", { name: "New bottom chain" })).toBeInTheDocument();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(thumbTrigger).toHaveFocus();
  });

  it("drops stale responses when mooringId changes mid-flight", async () => {
    let resolveFirst!: (res: Response) => void;
    server.use(
      http.get("*/api/v1/admin/moorings/:id/photos", ({ params }) => {
        if (params.id === MOORING_ID) {
          return new Promise<Response>((resolve) => {
            resolveFirst = resolve;
          });
        }
        return HttpResponse.json([
          { ...hardwarePhoto, id: "photo-m2", mooringId: MOORING_ID_2, caption: "Second mooring photo" },
        ]);
      }),
    );

    function MooringSwitcher() {
      const [id, setId] = useState(MOORING_ID);
      return (
        <div>
          <button type="button" onClick={() => setId(MOORING_ID_2)}>
            Switch mooring
          </button>
          <MooringPhotos mooringId={id} mode="admin" />
        </div>
      );
    }

    const { user } = renderWithProviders(<MooringSwitcher />, {
      route: `/console/moorings/${MOORING_ID}`,
      path: "/console/moorings/:id",
    });

    expect(await screen.findByText("Loading photos…")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Switch mooring" }));
    expect(
      await screen.findByRole("button", { name: "Open photo: Second mooring photo" }),
    ).toBeInTheDocument();

    // Late resolution for first mooring must be ignored
    await act(async () => {
      resolveFirst(HttpResponse.json([{ ...inspectionPhoto, caption: "Stale first mooring photo" }]));
    });

    expect(screen.queryByText("Stale first mooring photo")).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Open photo: Second mooring photo" }),
    ).toBeInTheDocument();
  });

  it("allows current permit-holder Customers read-only access and denies non-holders cleanly", async () => {
    server.use(
      http.get("*/api/v1/auth/me", () => HttpResponse.json({ ...defaultMe, role: "user" })),
      http.get("*/api/v1/moorings/:id/photos", () =>
        HttpResponse.json([inspectionPhoto, hardwarePhoto]),
      ),
    );

    const holderView = renderWithProviders(
      <MooringPhotos mooringId={MOORING_ID} mode="personal" />,
      { route: `/permits/P-100`, path: "/permits/:key" },
    );

    const opener = await screen.findByRole("button", { name: "Open photo: Top swivel check" });
    expect(screen.getByRole("button", { name: "Open photo: New bottom chain" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "+ Add photos" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /Archived/ })).not.toBeInTheDocument();
    expect(holderView.container.querySelectorAll("input, select, textarea, form")).toHaveLength(0);

    await holderView.user.click(opener);
    const dialog = screen.getByRole("dialog", { name: "Top swivel check" });
    expect(within(dialog).queryByLabelText("Caption")).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    expect(within(dialog).getByText("Top swivel check")).toBeInTheDocument();
    await holderView.user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(opener).toHaveFocus();
    holderView.unmount();

    // Non-holder Customer or other-Authority caller gets 403 access denial without Retry
    server.use(
      http.get("*/api/v1/moorings/:id/photos", () =>
        HttpResponse.json(
          { message: "You do not have permission to view this mooring photo." },
          { status: 403 },
        ),
      ),
    );

    renderWithProviders(<MooringPhotos mooringId={MOORING_ID} mode="personal" />, {
      route: `/permits/P-100`,
      path: "/permits/:key",
    });

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("You do not have permission to view this mooring photo.");
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Mooring photos" })).not.toBeInTheDocument();
  });

  it("offers inline Retry when active photos fail with 500 and recovers on retry", async () => {
    let attempts = 0;
    server.use(
      http.get("*/api/v1/admin/moorings/:id/photos", () => {
        attempts += 1;
        if (attempts === 1) {
          return HttpResponse.json({ message: "Temporary database error." }, { status: 500 });
        }
        return HttpResponse.json([inspectionPhoto]);
      }),
    );

    const { user } = renderWithProviders(
      <MooringPhotos mooringId={MOORING_ID} mode="admin" />,
      { route: `/console/moorings/${MOORING_ID}`, path: "/console/moorings/:id" },
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("Temporary database error.");
    await user.click(screen.getByRole("button", { name: "Retry" }));

    expect(
      await screen.findByRole("button", { name: "Open photo: Top swivel check" }),
    ).toBeInTheDocument();
  });

  it("renders MooringPage photos and Logbook cleanly at 1440 px and 390 px with 44 px targets and no nested forms", async () => {
    server.use(
      http.get("*/api/v1/admin/moorings/:id/photos", () =>
        HttpResponse.json([inspectionPhoto, hardwarePhoto]),
      ),
    );

    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        Object.defineProperty(window, "innerWidth", {
          value: width,
          writable: true,
          configurable: true,
        });
        window.dispatchEvent(new Event("resize"));

        const view = renderWithProviders(<MooringPage />, {
          route: `/console/moorings/${MOORING_ID}`,
          path: "/console/moorings/:id",
        });

        const addBtn = await screen.findByRole("button", { name: "+ Add photos" });
        expect(addBtn).toHaveClass("bg-tideline-magenta", "min-h-11");

        const thumbBtn = await screen.findByRole("button", {
          name: "Open photo: Top swivel check",
        });
        expect(thumbBtn).toHaveClass("min-h-11");

        expect(screen.getByRole("region", { name: "Logbook" })).toBeInTheDocument();
        expect(document.querySelectorAll("form form")).toHaveLength(0);

        view.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", {
        value: prevWidth,
        writable: true,
        configurable: true,
      });
      window.dispatchEvent(new Event("resize"));
    }
  });
});
