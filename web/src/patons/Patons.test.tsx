import { describe, it, expect, beforeEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";
import AdminPatons from "./AdminPatons";
import AdminPatonDetail from "./AdminPatonDetail";
import AdminPatonReport from "./AdminPatonReport";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import type { Paton, PatonCheck, PatonDetail } from "./shared";

const paton1: Paton = {
  id: "paton-1",
  aidName: "West End Channel Buoy 1",
  llnrOrLocalId: "LLNR-13245",
  waterway: "Provincetown Harbor",
  permittedPoint: { type: "Point", coordinates: [-70.18, 42.05] },
  permittedLng: -70.18,
  permittedLat: 42.05,
  structureType: "Can",
  colorAndDaymark: "Green with SG daymark",
  characteristicOrSignal: "Fl G 4s",
  seasonalDates: "May 1 – Oct 31",
  ownerContact: "Harbormaster (508-555-0140)",
  latestStatus: "on_station",
  latestCheckedAt: "2026-12-08T10:00:00Z",
  latestDistanceM: 1.5,
  checkCount: 1,
  createdAt: "2026-12-01T10:00:00Z",
  updatedAt: "2026-12-08T10:00:00Z",
};

const paton2: Paton = {
  ...paton1,
  id: "paton-2",
  aidName: "Breakwater Light 2",
  llnrOrLocalId: "LLNR-13249",
  latestStatus: "missing",
  latestDistanceM: 0,
  checkCount: 1,
};

const check1: PatonCheck = {
  id: "chk-1",
  patonId: "paton-1",
  observedPoint: { type: "Point", coordinates: [-70.18001, 42.05001] },
  observedLng: -70.18001,
  observedLat: 42.05001,
  distanceM: 1.5,
  checkedAt: "2026-12-08T10:00:00Z",
  status: "on_station",
  notes: "Light flashing cleanly",
  checkedByName: "Boss Admin",
  photos: [
    {
      id: "photo-1",
      patonId: "paton-1",
      checkId: "chk-1",
      storageKey: "k1",
      thumbStorageKey: "t1",
      contentType: "image/jpeg",
      sizeBytes: 1200,
      width: 200,
      height: 150,
      caption: "Daymark intact",
      createdAt: "2026-12-08T10:01:00Z",
    },
  ],
  createdAt: "2026-12-08T10:00:00Z",
};

describe("PATON list, mobile field check, and printable CG-2554 report", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("lists, filters, searches, validates, and creates PATONs on /console/patons", async () => {
    let items: Paton[] = [paton1, paton2];
    server.use(
      http.get("*/api/v1/admin/patons", ({ request }) =>
        HttpResponse.json(new URL(request.url).searchParams.get("archived") === "true" ? [] : items),
      ),
      http.post("*/api/v1/admin/patons", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        if (!String(body.aidName ?? "").trim()) {
          return HttpResponse.json({ message: "Enter an aid name.", field: "aidName" }, { status: 400 });
        }
        const created: Paton = {
          ...paton1,
          id: "paton-3",
          aidName: String(body.aidName),
          llnrOrLocalId: String(body.llnrOrLocalId ?? ""),
          waterway: String(body.waterway ?? ""),
          latestStatus: "unchecked",
          latestCheckedAt: null,
          latestDistanceM: null,
          checkCount: 0,
        };
        items = [...items, created];
        return HttpResponse.json(created);
      }),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/patons" element={<AdminPatons />} />
      </Routes>,
      { route: "/console/patons" },
    );

    expect(await screen.findByText("West End Channel Buoy 1")).toBeInTheDocument();
    expect(screen.getByText("Breakwater Light 2")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    // Filter by Needs attention.
    await user.click(screen.getByRole("tab", { name: /Needs attention/ }));
    expect(screen.queryByText("West End Channel Buoy 1")).toBeNull();
    expect(screen.getByText("Breakwater Light 2")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: /^All/ }));
    await user.type(screen.getByLabelText("Search PATONs"), "LLNR-13245");
    expect(screen.getByText("West End Channel Buoy 1")).toBeInTheDocument();
    expect(screen.queryByText("Breakwater Light 2")).toBeNull();
    await user.clear(screen.getByLabelText("Search PATONs"));

    // The structure filter works with the tabs, and each row links to its report.
    await user.selectOptions(screen.getByLabelText("Filter by structure"), "Nun");
    expect(screen.getByText("No PATONs match these filters.")).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Filter by structure"), "Can");
    expect(screen.getAllByRole("link", { name: "CG-2554" })).toHaveLength(2);
    expect(screen.getByRole("link", { name: "Breakwater Light 2" })).toHaveAttribute("href", expect.stringContaining("/console/patons/paton-2"));
    await user.selectOptions(screen.getByLabelText("Filter by structure"), "");

    // Open Add PATON form, verify inline 400 error, then create.
    await user.click(screen.getByRole("button", { name: "Add PATON" }));
    await user.type(screen.getByLabelText("Permitted latitude (WGS84)"), "42.055");
    await user.type(screen.getByLabelText("Permitted longitude (WGS84)"), "-70.185");
    await user.click(screen.getByRole("button", { name: "Create PATON" }));
    const errs = await screen.findAllByText("Enter an aid name.");
    expect(errs.length).toBeGreaterThanOrEqual(1);

    await user.type(screen.getByLabelText("Aid name"), "South Marker 3");
    await user.click(screen.getByRole("button", { name: "Create PATON" }));
    expect(await screen.findByText("South Marker 3")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Create PATON" })).toBeNull();
  });

  it("logs a mobile GPS field check with photo upload without mutating permitted coordinates", async () => {
    let detail: PatonDetail = { paton: paton1, checks: [check1] };
    let uploadedPhotoCount = 0;

    // Mock browser geolocation.
    Object.defineProperty(navigator, "geolocation", {
      configurable: true,
      value: {
        getCurrentPosition: (success: (pos: { coords: { latitude: number; longitude: number; accuracy: number } }) => void) => {
          success({ coords: { latitude: 42.0512, longitude: -70.1785, accuracy: 6 } });
        },
      },
    });

    server.use(
      http.get("*/api/v1/admin/patons/:id", () => HttpResponse.json(detail)),
      http.put("*/api/v1/admin/patons/:id", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        detail = { ...detail, paton: { ...detail.paton, aidName: String(body.aidName) } };
        return HttpResponse.json(detail.paton);
      }),
      http.post("*/api/v1/admin/patons/:id/checks", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        const newCheck: PatonCheck = {
          id: "chk-2",
          patonId: "paton-1",
          observedPoint: body.observedPoint as Record<string, unknown>,
          observedLat: 42.0512,
          observedLng: -70.1785,
          distanceM: 182.4,
          checkedAt: String(body.checkedAt ?? "2026-12-09T12:00:00Z"),
          status: body.status as PatonCheck["status"],
          notes: String(body.notes ?? ""),
          checkedByName: "Boss Admin",
          photos: [],
          createdAt: "2026-12-09T12:00:00Z",
        };
        detail = {
          paton: {
            ...detail.paton,
            latestStatus: newCheck.status,
            latestDistanceM: newCheck.distanceM,
            latestCheckedAt: newCheck.checkedAt,
            checkCount: detail.checks.length + 1,
          },
          checks: [newCheck, ...detail.checks],
        };
        return HttpResponse.json(newCheck);
      }),
      http.post("*/api/v1/admin/patons/:id/checks/:checkId/photos", () => {
        uploadedPhotoCount++;
        const newPhoto = {
          id: `photo-${uploadedPhotoCount + 1}`,
          patonId: "paton-1",
          checkId: "chk-2",
          storageKey: "k2",
          thumbStorageKey: "t2",
          contentType: "image/png",
          sizeBytes: 512,
          width: 100,
          height: 100,
          caption: "Tilted buoy",
          createdAt: "2026-12-09T12:01:00Z",
        };
        detail = {
          ...detail,
          checks: detail.checks.map((c) => (c.id === "chk-2" ? { ...c, photos: [...c.photos, newPhoto] } : c)),
        };
        return HttpResponse.json(newPhoto);
      }),
      http.delete("*/api/v1/admin/patons/:id/checks/:checkId/photos/:photoId", ({ params }) => {
        detail = {
          ...detail,
          checks: detail.checks.map((c) =>
            c.id === params.checkId ? { ...c, photos: c.photos.filter((ph) => ph.id !== params.photoId) } : c,
          ),
        };
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/patons/:id" element={<AdminPatonDetail />} />
      </Routes>,
      { route: "/console/patons/paton-1" },
    );

    expect(await screen.findByRole("heading", { name: "West End Channel Buoy 1" })).toBeInTheDocument();
    expect(screen.getByText("42.050000, -70.180000")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    // Click Use current GPS.
    await user.click(screen.getByRole("button", { name: "Use current GPS" }));
    expect(await screen.findByText(/GPS captured/)).toBeInTheDocument();
    expect(screen.getByLabelText("Observed latitude")).toHaveValue(42.0512);
    expect(screen.getByLabelText("Observed longitude")).toHaveValue(-70.1785);

    // Pick Off station status, enter notes, attach photo, and record.
    await user.click(screen.getByRole("button", { name: /Off station/ }));
    await user.type(screen.getByLabelText("Notes"), "Dragged east by swell");
    const fileInput = screen.getByLabelText(/Verification photos/);
    await user.upload(fileInput, [
      new File(["png"], "buoy.png", { type: "image/png" }),
      new File(["png"], "extra.png", { type: "image/png" }),
    ]);
    const removeButtons = screen.getAllByRole("button", { name: "Remove" });
    await user.click(removeButtons[1]);
    await user.type(screen.getByLabelText(/Photo caption/), "Tilted buoy");
    await user.click(screen.getByRole("button", { name: "Record field check" }));

    await waitFor(() => expect(uploadedPhotoCount).toBe(1));
    const offsets = await screen.findAllByText(/182\.4 m/);
    expect(offsets.length).toBeGreaterThanOrEqual(1);
    // Permitted coordinates MUST stay unchanged.
    expect(screen.getByText("42.050000, -70.180000")).toBeInTheDocument();

    // Open photo lightbox dialog and close it.
    await user.click(screen.getByRole("button", { name: "Daymark intact" }));
    expect(await screen.findByRole("dialog", { name: "Daymark intact" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    // Edit station details via autosave (including coordinates).
    await user.click(screen.getByRole("button", { name: "Edit station details" }));
    const editAid = screen.getByLabelText("Aid name");
    await user.clear(editAid);
    await user.type(editAid, "West End Channel Buoy 1B");
    const editLat = screen.getByLabelText("Permitted latitude");
    await user.clear(editLat);
    await user.type(editLat, "42.0510");
    const editLng = screen.getByLabelText("Permitted longitude");
    await user.clear(editLng);
    await user.type(editLng, "-70.1810");
    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(await screen.findByRole("heading", { name: "West End Channel Buoy 1B" })).toBeInTheDocument();
  });

  it("renders the printable CG-2554 report and calls window.print()", async () => {
    const printSpy = vi.spyOn(window, "print").mockImplementation(() => {});
    server.use(
      http.get("*/api/v1/admin/patons/:id/cg-2554", () =>
        HttpResponse.json({
          municipalityName: "Provincetown",
          paton: { ...paton1, latestStatus: "off_station" },
          permittedDms: `42°03'00.0"N, 070°10'48.0"W`,
          latestCheck: { ...check1, status: "off_station", distanceM: 22.5 },
          generatedAt: "2026-12-09T14:00:00Z",
        }),
      ),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/patons/:id/cg-2554" element={<AdminPatonReport />} />
      </Routes>,
      { route: "/console/patons/paton-1/cg-2554" },
    );

    expect(await screen.findByText("U.S. Coast Guard Form CG-2554 Summary")).toBeInTheDocument();
    const crumbNav = screen.getByRole("navigation", { name: "Breadcrumb" });
    expect(within(crumbNav).getByRole("link", { name: "West End Channel Buoy 1" })).toHaveAttribute(
      "href",
      "/console/patons/paton-1",
    );
    expect(screen.getAllByText("West End Channel Buoy 1")).toHaveLength(3);
    expect(screen.getByText("LLNR-13245")).toBeInTheDocument();
    expect(screen.getByText("Provincetown Harbor")).toBeInTheDocument();
    expect(screen.getByText(`42°03'00.0"N, 070°10'48.0"W`)).toBeInTheDocument();
    expect(screen.getByText("Green with SG daymark")).toBeInTheDocument();
    expect(screen.getByText("Fl G 4s")).toBeInTheDocument();
    expect(screen.getByText("May 1 – Oct 31")).toBeInTheDocument();
    expect(screen.getByText("Harbormaster (508-555-0140)")).toBeInTheDocument();
    expect(screen.getByText(/22\.5 m/)).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    await user.click(screen.getByRole("button", { name: "Print CG-2554" }));
    expect(printSpy).toHaveBeenCalledTimes(1);
  });

  it("handles GPS failure, photo delete, and PATON deletion on detail page", async () => {
    let detail: PatonDetail = {
      paton: paton1,
      checks: [check1],
    };
    let deleted = false;
    Object.defineProperty(navigator, "geolocation", {
      configurable: true,
      value: {
        getCurrentPosition: (_ok: PositionCallback, err?: PositionErrorCallback) =>
          err?.({ message: "GPS signal lost" } as GeolocationPositionError),
      },
    });

    server.use(
      http.get("*/api/v1/admin/patons/:id", () =>
        deleted ? new HttpResponse(null, { status: 404 }) : HttpResponse.json(detail),
      ),
      http.delete("*/api/v1/admin/patons/:id/checks/:checkId/photos/:photoId", () => {
        detail = {
          ...detail,
          checks: detail.checks.map((c) => ({ ...c, photos: [] })),
        };
        return new HttpResponse(null, { status: 204 });
      }),
      http.post("*/api/v1/admin/patons/:id/checks", () =>
        HttpResponse.json({ message: "Observed point is outside bounds", field: "observedPoint" }, { status: 400 }),
      ),
      http.delete("*/api/v1/admin/patons/:id", () => {
        deleted = true;
        return new HttpResponse(null, { status: 204 });
      }),
      http.get("*/api/v1/admin/patons", () => HttpResponse.json([])),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/patons/:id" element={<AdminPatonDetail />} />
        <Route path="/console/patons" element={<div>PATON List Landing</div>} />
      </Routes>,
      { route: "/console/patons/paton-1" },
    );

    expect(await screen.findByRole("heading", { name: "West End Channel Buoy 1" })).toBeInTheDocument();

    // GPS error message displays inline.
    await user.click(screen.getByRole("button", { name: "Use current GPS" }));
    expect(await screen.findByText("GPS signal lost")).toBeInTheDocument();

    // Invalid coordinates trigger inline error; server 400 field error renders inline.
    const latInput = screen.getByLabelText("Observed latitude");
    const lngInput = screen.getByLabelText("Observed longitude");
    await user.clear(latInput);
    await user.click(screen.getByRole("button", { name: "Record field check" }));
    expect(await screen.findByText("Enter valid observed GPS latitude and longitude.")).toBeInTheDocument();

    await user.type(latInput, "42.0500");
    await user.type(lngInput, "-70.1800");
    await user.click(screen.getByRole("button", { name: "Record field check" }));
    expect((await screen.findAllByText("Observed point is outside bounds")).length).toBeGreaterThanOrEqual(1);

    // Delete verification photo from check history (header has the first Delete button).
    const deleteButtons = screen.getAllByRole("button", { name: "Delete" });
    expect(deleteButtons.length).toBeGreaterThanOrEqual(2);
    await user.click(deleteButtons[1]);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Daymark intact" })).toBeNull());

    // Delete PATON returns to list.
    await user.click(screen.getAllByRole("button", { name: "Delete" })[0]);
    expect(await screen.findByText("PATON List Landing")).toBeInTheDocument();
  });

  it("shows not-found and error states on PATON detail and CG-2554 report", async () => {
    server.use(
      http.get("*/api/v1/admin/patons/:id", () => new HttpResponse(null, { status: 404 })),
      http.get("*/api/v1/admin/patons/:id/cg-2554", ({ params }) =>
        params.id === "missing"
          ? new HttpResponse(null, { status: 404 })
          : HttpResponse.json({ message: "Database unavailable" }, { status: 500 }),
      ),
    );

    renderWithProviders(
      <Routes>
        <Route path="/console/patons/:id" element={<AdminPatonDetail />} />
      </Routes>,
      { route: "/console/patons/missing" },
    );
    expect(await screen.findByText("We did not find that PATON.")).toBeInTheDocument();

    renderWithProviders(
      <Routes>
        <Route path="/console/patons/:id/cg-2554" element={<AdminPatonReport />} />
      </Routes>,
      { route: "/console/patons/missing/cg-2554" },
    );
    expect(await screen.findByText("We did not find that PATON.")).toBeInTheDocument();

    renderWithProviders(
      <Routes>
        <Route path="/console/patons/:id/cg-2554" element={<AdminPatonReport />} />
      </Routes>,
      { route: "/console/patons/paton-1/cg-2554" },
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("Database unavailable");
  });

  it("rejects non-finite coordinates and preserves photoFiles/caption on upload failure for retry", async () => {
    let uploadAttempt = 0;
    let checkCalls = 0;
    const detail: PatonDetail = {
      paton: paton1,
      checks: [],
    };
    server.use(
      http.get("*/api/v1/admin/patons/:id", () => HttpResponse.json(detail)),
      http.post("*/api/v1/admin/patons/:id/checks", () => {
        checkCalls += 1;
        return HttpResponse.json({
          ...check1,
          id: "chk-retry",
          photos: [],
        });
      }),
      http.post("*/api/v1/admin/patons/:id/checks/:checkId/photos", () => {
        uploadAttempt += 1;
        if (uploadAttempt === 1) {
          return HttpResponse.json({ message: "That photo is too large.", field: "file" }, { status: 413 });
        }
        return HttpResponse.json({
          id: "ph-retry",
          patonId: "paton-1",
          checkId: "chk-retry",
          storageKey: "paton-photos/retry.png",
          thumbStorageKey: "paton-photos/retry.thumb.jpg",
          contentType: "image/png",
          sizeBytes: 100,
          width: 16,
          height: 16,
          caption: "Retained caption",
          createdAt: "2026-12-09T12:01:00Z",
        });
      }),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/patons/:id" element={<AdminPatonDetail />} />
      </Routes>,
      { route: "/console/patons/paton-1" },
    );

    expect(await screen.findByRole("heading", { name: "West End Channel Buoy 1" })).toBeInTheDocument();

    // Out-of-range / Infinity ("1e500") fails client validation and never calls POST /checks.
    const latInput = screen.getByLabelText("Observed latitude");
    const lngInput = screen.getByLabelText("Observed longitude");
    await user.type(latInput, "1e500");
    await user.type(lngInput, "-70.18");
    await user.click(screen.getByRole("button", { name: "Record field check" }));
    expect(await screen.findByText("Enter valid observed GPS latitude and longitude.")).toBeInTheDocument();
    expect(checkCalls).toBe(0);

    // Valid coordinates + photo that fails on first upload preserves photoFiles and photoCaption.
    await user.clear(latInput);
    await user.type(latInput, "42.05");
    await user.upload(screen.getByLabelText(/Verification photos/), new File(["png"], "buoy.png", { type: "image/png" }));
    await user.type(screen.getByLabelText(/Photo caption/), "Retained caption");
    await user.click(screen.getByRole("button", { name: "Record field check" }));

    expect((await screen.findAllByText("That photo is too large.")).length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("buoy.png")).toBeInTheDocument();
    expect(screen.getByLabelText(/Photo caption/)).toHaveValue("Retained caption");

    // Retry photo upload uploads the preserved photo + caption without creating a second check.
    await user.click(screen.getByRole("button", { name: "Retry photo upload" }));
    await waitFor(() => expect(uploadAttempt).toBe(2));
    expect(checkCalls).toBe(1);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Retry photo upload" })).toBeNull());
  });

  it("lists archived PATONs in the Archived tab and restores one back to active", async () => {
    let activeList: Paton[] = [paton1];
    let archivedList: Paton[] = [{ ...paton2, removedAt: "2026-12-09T18:00:00Z" }];
    let restoredId: string | null = null;
    server.use(
      http.get("*/api/v1/admin/patons", ({ request }) => {
        const archived = new URL(request.url).searchParams.get("archived") === "true";
        return HttpResponse.json(archived ? archivedList : activeList);
      }),
      http.post("*/api/v1/admin/patons/:id/restore", ({ params }) => {
        restoredId = String(params.id);
        const target = archivedList.find((p) => p.id === restoredId);
        if (!target) return HttpResponse.json({ message: "Not found." }, { status: 404 });
        const restored: Paton = { ...target, removedAt: null };
        archivedList = archivedList.filter((p) => p.id !== restoredId);
        activeList = [...activeList, restored];
        return HttpResponse.json(restored);
      }),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/patons" element={<AdminPatons />} />
      </Routes>,
      { route: "/console/patons" },
    );

    expect(await screen.findByText("West End Channel Buoy 1")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: /Archived/i }));
    expect(await screen.findByText("Breakwater Light 2")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Restore" }));
    await waitFor(() => expect(restoredId).toBe("paton-2"));
    expect(await screen.findByText("Restored PATON Breakwater Light 2.")).toBeInTheDocument();
    expect(await screen.findByText("No archived PATONs.")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: /^All/ }));
    expect(await screen.findByText("Breakwater Light 2")).toBeInTheDocument();
  });

  it("shows archived verification photos on PATON detail and restores a removed photo", async () => {
    let detail: PatonDetail = {
      paton: paton1,
      checks: [check1],
    };
    let archivedPhotos = [
      {
        id: "photo-arch-1",
        patonId: "paton-1",
        checkId: "chk-1",
        storageKey: "paton-photos/arch.jpg",
        thumbStorageKey: "paton-photos/arch.thumb.jpg",
        contentType: "image/jpeg",
        sizeBytes: 2048,
        width: 32,
        height: 32,
        caption: "Archived buoy lamp",
        createdAt: "2026-12-09T12:01:00Z",
        removedAt: "2026-12-09T13:00:00Z",
      },
    ];
    let restoredPhotoId: string | null = null;
    server.use(
      http.get("*/api/v1/admin/patons/:id", () => HttpResponse.json(detail)),
      http.get("*/api/v1/admin/patons/:id/photos", ({ request }) => {
        const archived = new URL(request.url).searchParams.get("archived") === "true";
        return HttpResponse.json(archived ? archivedPhotos : []);
      }),
      http.post("*/api/v1/admin/patons/:id/checks/:checkId/photos/:photoId/restore", ({ params }) => {
        restoredPhotoId = String(params.photoId);
        const found = archivedPhotos.find((ph) => ph.id === restoredPhotoId);
        if (!found) return HttpResponse.json({ message: "Not found." }, { status: 404 });
        const restored = { ...found, removedAt: null };
        archivedPhotos = archivedPhotos.filter((ph) => ph.id !== restoredPhotoId);
        detail = {
          ...detail,
          checks: detail.checks.map((c) => (c.id === found.checkId ? { ...c, photos: [...c.photos, restored] } : c)),
        };
        return HttpResponse.json(restored);
      }),
    );

    const { user } = renderWithProviders(
      <Routes>
        <Route path="/console/patons/:id" element={<AdminPatonDetail />} />
      </Routes>,
      { route: "/console/patons/paton-1" },
    );

    expect(await screen.findByRole("heading", { name: "West End Channel Buoy 1" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Archived photos" }));

    expect(await screen.findByText("Archived verification photos")).toBeInTheDocument();
    expect(await screen.findByText("Archived buoy lamp")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Restore" }));
    await waitFor(() => expect(restoredPhotoId).toBe("photo-arch-1"));
    expect(await screen.findByText("Restored verification photo.")).toBeInTheDocument();
    expect(await screen.findByText("No archived verification photos.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Archived buoy lamp" })).toBeInTheDocument();
  });
});
