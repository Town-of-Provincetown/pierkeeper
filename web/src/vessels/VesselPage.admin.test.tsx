import { controlledPhotoUploads } from "../test/photoUploads";
import * as photoTransport from "../lib/uploadForm";
import { afterEach, describe, it, expect, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, fireEvent } from "@testing-library/react";
import { Link } from "react-router";
import { POLL_MS } from "../activity/useActivityFeed";
import { logbookItem } from "../test/logbook";
import VesselPage from "./VesselPage";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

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
  commercial: true,
  insurancePolicyId: "pol1",
  fieldValues: { registration_number: "MA123" },
  heroPhotoId: null,
  removedAt: null,
  insurance: { id: "pol1", insuredName: "Doe Marine LLC", provider: "Marine Mutual", policyNumber: "P-1", effectiveDate: null, expiryDate: null },
};

const ownerPhoto = {
  id: "p1",
  vesselId: "v1",
  source: "owner",
  sharedWithOwner: true,
  caption: "At the dock",
  width: 1600,
  height: 900,
  sizeBytes: 1000,
  createdAt: "2026-10-10T12:00:00Z",
  isHero: false,
};

const privatePhoto = {
  id: "p2",
  vesselId: "v1",
  source: "harbormaster",
  sharedWithOwner: false,
  caption: "Hull damage, port side",
  width: 800,
  height: 600,
  sizeBytes: 500,
  createdAt: "2026-10-11T12:00:00Z",
  isHero: false,
  municipalityName: "Provincetown",
  uploadedByName: "Boss Admin",
};

function mountHandlers(vessel: Record<string, unknown>, extra: Parameters<typeof server.use> = []) {
  server.use(
    ...extra,
    http.get("*/api/v1/admin/vessels/v1", () => HttpResponse.json(vessel)),
    http.get("*/api/v1/admin/vessels/v1/photos", () => HttpResponse.json([ownerPhoto, privatePhoto])),
  );
}

function renderPage() {
  return renderWithProviders(<VesselPage mode="admin" />, { route: "/console/vessels/v1", path: "/console/vessels/:id" });
}

describe("VesselPage — admin", () => {
  it("links the owner to their admin page and shows the details and insurance", async () => {
    mountHandlers(adminVessel);
    renderPage();
    expect(await screen.findByRole("heading", { name: "Sea Breeze" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Jane Doe" })).toHaveAttribute("href", "/console/users/m1");
    expect(within(screen.getByRole("region", { name: "Vessel details" })).getByText("MA123")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Related people" })).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "Documents" })).getByText("Marine Mutual")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: "No photo of Sea Breeze" })).toBeInTheDocument();
  });

  it("names the owner without a link when they have no record here", async () => {
    mountHandlers({ ...adminVessel, ownerMemberId: null });
    renderPage();
    await screen.findByRole("heading", { name: "Sea Breeze" });
    expect(screen.queryByRole("link", { name: "Jane Doe" })).not.toBeInTheDocument();
    expect(within(screen.getByRole("banner", { name: "Vessel overview" })).getByText("Jane Doe")).toBeInTheDocument();
  });

  it("uploads several gallery photos in one batch request (one entry, one owner email)", async () => {
    let batches = 0;
    let singles = 0;
    mountHandlers(adminVessel, [
      http.post("*/api/v1/admin/vessels/v1/photos/batch", () => {
        batches++;
        return HttpResponse.json({ photos: [{ ...privatePhoto, id: "n1" }, { ...privatePhoto, id: "n2" }] }, { status: 201 });
      }),
      http.post("*/api/v1/admin/vessels/v1/photos", () => {
        singles++;
        return HttpResponse.json(privatePhoto, { status: 201 });
      }),
    ]);
    const { user } = renderPage();
    await screen.findByRole("heading", { name: "Sea Breeze" });
    await user.click(screen.getByRole("button", { name: "Add photos" }));
    const files = [new File(["a"], "a.jpg", { type: "image/jpeg" }), new File(["b"], "b.jpg", { type: "image/jpeg" })];
    await user.upload(screen.getByLabelText("Choose photos to upload"), files);
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Add photos" }));
    expect(await screen.findByText("2 photos added.")).toBeInTheDocument();
    expect(batches).toBe(1);
    expect(singles).toBe(0);
  });

  it("says when the owner removed the vessel", async () => {
    mountHandlers({ ...adminVessel, removedAt: "2026-10-10T15:00:00Z" });
    renderPage();
    await screen.findByRole("heading", { name: "Sea Breeze" });
    expect(screen.getByText("Removed by the owner on Oct 10, 2026")).toBeInTheDocument();
    expect(screen.getByRole("note", { name: "Removed vessel" })).toHaveTextContent("The owner no longer sees this vessel.");
    expect(screen.getByText("The owner removed this vessel. You cannot send a message.")).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Write to the owner" })).toBeNull();
    expect(screen.getByRole("region", { name: "Logbook" })).toBeInTheDocument();
  });

  it("uses configured labels and keeps header identifiers and Add photos connected", async () => {
    mountHandlers({ ...adminVessel, fieldValues: { make: "Acme", model: "Pilot", year: 1998, registration_number: "MA123", documentation_number: "1234567", hull_id: "HIN123", serial_number: "SN-9", beam_ft: 8, custom_field: "Saved fact" } }, [
      http.get("*/api/v1/vessel-types", () => HttpResponse.json([{
        id: "vt-power", fields: [
          { key: "registration_number", label: "Registration #" },
          { key: "hull_id", label: "Hull ID (HIN)" },
          { key: "beam_ft", label: "Beam (ft)" },
          { key: "custom_field", label: "Municipal description" },
        ],
      }])),
    ]);
    const { user } = renderPage();
    const header = await screen.findByRole("banner", { name: "Vessel overview" });
    expect(within(header).getByText("Acme · Pilot · 1998")).toBeInTheDocument();
    expect(within(header).getByText("Registration #:")).toBeInTheDocument();
    for (const number of ["1234567", "MA123", "HIN123", "SN-9"]) expect(within(header).getByText(number)).toBeInTheDocument();
    const facts = screen.getByRole("region", { name: "Vessel details" });
    expect(within(facts).getByText("Beam (ft)")).toBeInTheDocument();
    expect(within(facts).getByText("Municipal description")).toBeInTheDocument();
    expect(within(facts).queryByRole("button", { name: "Edit vessel details" })).toBeNull();
    await user.click(within(header).getByRole("button", { name: "Add photos" }));
    expect(within(screen.getByRole("dialog", { name: "Add photos" })).getByRole("button", { name: "Close" })).toHaveFocus();
    await user.keyboard("{Escape}");
    // DOM order also supplies the mobile and keyboard reading order.
    expect(facts.compareDocumentPosition(screen.getByRole("heading", { name: "Logbook" })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("keeps sparse records usable when no field schema is available", async () => {
    mountHandlers({ ...adminVessel, name: "", insurance: null, insurancePolicyId: null, fieldValues: { stored_fact: false, year: null } });
    renderPage();
    await screen.findByRole("heading", { name: "(unnamed)" });
    const header = screen.getByRole("banner", { name: "Vessel overview" });
    expect(within(header).queryByText(/Registration|Hull/)).toBeNull();
    const facts = screen.getByRole("region", { name: "Vessel details" });
    expect(within(facts).getByText("Stored Fact")).toBeInTheDocument();
    expect(within(facts).getByText("No")).toBeInTheDocument();
    expect(screen.getByText("No insurance policy linked.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Vessels" })).toHaveAttribute("href", "/console/vessels");
  });

  it("marks an unshared photo, offers the share toggle, and never a profile-photo button", async () => {
    let patched: unknown = null;
    mountHandlers(adminVessel, [
      http.patch("*/api/v1/admin/vessels/v1/photos/p2", async ({ request }) => {
        patched = await request.json();
        return HttpResponse.json({ ...privatePhoto, sharedWithOwner: true });
      }),
    ]);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Photos (2)" }));
    const gallery = await screen.findByRole("list", { name: "Photos" });
    expect(within(gallery).getByText(/Not shared with the owner/)).toBeInTheDocument();
    expect(within(gallery).getByText("Added by the owner")).toBeInTheDocument();
    await user.click(within(gallery).getByRole("button", { name: /Hull damage/ }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).queryByRole("button", { name: "Make profile photo" })).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("checkbox", { name: "Share with the owner" }));
    await waitFor(() => expect(patched).toEqual({ sharedWithOwner: true }));
    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    await user.click(screen.getByRole("button", { name: "Add photos" }));
    expect(screen.getByRole("checkbox", { name: "Share these with the owner" })).toBeChecked();
  });

  it("opens the shared viewer with keyboard focus and returns focus to the thumbnail", async () => {
    mountHandlers(adminVessel);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Photos (2)" }));
    const opener = screen.getByRole("button", { name: "Open photo: Hull damage, port side" });
    await user.click(opener);
    const dialog = screen.getByRole("dialog");
    const close = within(dialog).getByRole("button", { name: "Close" });
    expect(close).toHaveFocus();
    await user.tab({ shift: true });
    expect(within(dialog).getByRole("button", { name: "Delete" })).toHaveFocus();
    await user.tab();
    expect(close).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(opener).toHaveFocus();
  });

  it("autosaves captions, keeps draft after refusal, retries, and refreshes history on deletion", async () => {
    let list = [ownerPhoto, privatePhoto];
    let patches = 0;
    mountHandlers(adminVessel, [
      http.get("*/api/v1/admin/vessels/v1/photos", () => HttpResponse.json(list)),
      http.patch("*/api/v1/admin/vessels/v1/photos/p2", async ({ request }) => {
        patches++;
        if (patches === 1) return HttpResponse.json({ message: "Caption could not be saved." }, { status: 503 });
        const body = await request.json() as { caption: string };
        list = list.map((p) => p.id === "p2" ? { ...p, caption: body.caption } : p);
        return HttpResponse.json(list[1]);
      }),
      http.delete("*/api/v1/admin/vessels/v1/photos/p2", () => { list = list.filter((p) => p.id !== "p2"); return new HttpResponse(null, { status: 204 }); }),
    ]);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Photos (2)" }));
    await user.click(screen.getByRole("button", { name: "Open photo: Hull damage, port side" }));
    const dialog = screen.getByRole("dialog");
    expect(within(dialog).queryByRole("button", { name: /^Save$/ })).toBeNull();
    const caption = within(dialog).getByLabelText("Caption");
    await user.clear(caption);
    await user.type(caption, "Repaired hull");
    await user.tab();
    await within(dialog).findByText("Caption could not be saved.");
    expect(caption).toHaveValue("Repaired hull");
    await user.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByText("Saved ✓");
    expect(patches).toBe(2);
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    expect(within(dialog).getByText("Delete this photo?")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await screen.findByRole("button", { name: "Photos (1)" });
    expect(screen.getByRole("button", { name: "Add photos" })).toHaveFocus();
    expect(screen.queryByRole("button", { name: "Open photo: Repaired hull" })).toBeNull();
  });

  it("debounces photo caption typing and resets SaveStatus when reopening a photo", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const patches: Array<{ caption: string }> = [];
    let list = [ownerPhoto, privatePhoto];
    mountHandlers(adminVessel, [
      http.get("*/api/v1/admin/vessels/v1/photos", () => HttpResponse.json(list)),
      http.patch("*/api/v1/admin/vessels/v1/photos/p2", async ({ request }) => {
        const body = (await request.json()) as { caption: string };
        patches.push(body);
        list = list.map((p) => (p.id === "p2" ? { ...p, caption: body.caption } : p));
        return HttpResponse.json(list[1]);
      }),
    ]);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Photos (2)" }));
    await user.click(screen.getByRole("button", { name: "Open photo: Hull damage, port side" }));
    const dialog = screen.getByRole("dialog");
    const caption = within(dialog).getByLabelText("Caption");
    await user.clear(caption);
    await user.type(caption, "Starboard check");
    expect(within(dialog).getByRole("status")).toHaveTextContent("Changes waiting to be saved");
    expect(patches).toHaveLength(0);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(850);
    });
    expect(patches).toEqual([{ caption: "Starboard check" }]);
    expect(await within(dialog).findByText("Saved ✓")).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    await user.click(screen.getByRole("button", { name: "Open photo: Starboard check" }));
    expect(within(screen.getByRole("dialog")).queryByText("Saved ✓")).toBeNull();
  });

  it("retries an unavailable vessel read without calling it a missing vessel", async () => {
    let reads = 0;
    mountHandlers(adminVessel, [
      http.get("*/api/v1/admin/vessels/v1", () => ++reads === 1 ? HttpResponse.json({ message: "Unavailable" }, { status: 503 }) : HttpResponse.json(adminVessel)),
    ]);
    const { user } = renderPage();
    await screen.findByText("Vessel details could not be loaded.");
    expect(screen.queryByText("We could not find this vessel.")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("heading", { name: "Sea Breeze" })).toBeInTheDocument();
    expect(reads).toBe(2);
  });

  it("clears the previous vessel's photos when navigating to another record", async () => {
    mountHandlers(adminVessel, [
      http.get("*/api/v1/admin/vessels/v2", () => HttpResponse.json({ ...adminVessel, id: "v2", name: "Second vessel" })),
      http.get("*/api/v1/admin/vessels/v2/photos", () => HttpResponse.json([])),
    ]);
    const { user } = renderWithProviders(<><Link to="/console/vessels/v2">Next vessel</Link><VesselPage mode="admin" /></>, { route: "/console/vessels/v1", path: "/console/vessels/:id" });
    await screen.findByRole("button", { name: "Photos (2)" });
    await user.click(screen.getByRole("link", { name: "Next vessel" }));
    await screen.findByRole("heading", { name: "Second vessel" });
    expect(screen.queryByRole("img", { name: "Hull damage, port side" })).toBeNull();
    expect(screen.getByRole("button", { name: "Photos (0)" })).toBeInTheDocument();
  });

  it("offers no profile-photo overlay to the harbormaster", async () => {
    mountHandlers(adminVessel);
    renderPage();
    await screen.findByRole("heading", { name: "Sea Breeze" });
    expect(screen.queryByRole("button", { name: /profile photo/ })).not.toBeInTheDocument();
  });

  it("renders vessel facts through read-only FieldsBox without Add or Edit controls and uses staff document routes", async () => {
    mountHandlers(
      {
        ...adminVessel,
        commercial: false,
        fieldValues: {
          registration_number: "MA123",
          hull_id: "HIN-77",
          beam_ft: 0,
          winterized: false,
          survey_doc: "doc-staff-1",
        },
      },
      [
        http.get("*/api/v1/vessel-types", () =>
          HttpResponse.json([
            {
              id: "vt-power",
              name: "Powerboat",
              slug: "powerboat",
              insuranceShow: "always",
              insuranceRequired: "optional",
              fields: [
                { key: "registration_number", label: "Registration #", type: "text", show: "always", requirement: "required_to_submit" },
                { key: "hull_id", label: "Hull ID (HIN)", type: "text", show: "always", requirement: "optional" },
                { key: "beam_ft", label: "Beam (ft)", type: "number", show: "always", requirement: "optional" },
                { key: "winterized", label: "Winterized", type: "boolean", show: "always", requirement: "optional" },
                { key: "color", label: "Color", type: "text", show: "always", requirement: "optional" },
                { key: "survey_doc", label: "Survey", type: "document", show: "always", requirement: "optional" },
              ],
            },
          ]),
        ),
      ],
    );

    renderPage();
    const facts = await screen.findByRole("region", { name: "Vessel details" });
    expect(within(facts).queryByText(/owner manages/)).toBeNull();
    expect(within(facts).getByText("HIN-77")).toHaveClass("tideline-mono");
    expect(within(facts).getByText("24 ft")).toHaveClass("tideline-tabular");
    expect(within(facts).getByText("0")).toHaveClass("tideline-tabular");
    // Boolean false for Commercial and Winterized render as "No", not "Unknown".
    expect(within(facts).getAllByText("No")).toHaveLength(2);
    // Missing configured field "Color" renders Unknown without an Add button for staff.
    expect(within(facts).getByText("Color")).toBeInTheDocument();
    expect(within(facts).getByText("Unknown")).toBeInTheDocument();
    expect(within(facts).queryByRole("button", { name: /^Add/i })).toBeNull();
    expect(within(facts).queryByRole("button", { name: /Edit/i })).toBeNull();
    // Document field routes through /admin/documents/:id for staff.
    expect(within(facts).getByRole("link", { name: "View document" })).toHaveAttribute(
      "href",
      "/provincetown/api/v1/admin/documents/doc-staff-1",
    );
    // Single Logbook, single composer, and no duplicate gallery list in All view.
    expect(screen.getAllByRole("region", { name: "Logbook" })).toHaveLength(1);
    expect(await screen.findAllByRole("group", { name: "Write to the owner" })).toHaveLength(1);
    expect(screen.queryByRole("list", { name: "Photos" })).toBeNull();
  });
});

it("shows an unknown owner, keeps the timeline and uploads photos privately", async () => {
  let form: FormData | undefined;
  mountHandlers({ ...adminVessel, userId: null, ownerMemberId: null, ownerEmail: "", ownerName: null, insurance: null }, [
    http.get("*/api/v1/admin/vessels/v1/messages", () => HttpResponse.json({ vesselId: "v1", vesselName: "Sea Breeze", ownerEmail: "", ownerName: "", messages: [] })),
    http.get("*/api/v1/admin/vessels/v1/timeline", () => HttpResponse.json([])),
    http.post("*/api/v1/admin/vessels/v1/photos", () => HttpResponse.json(privatePhoto, { status: 201 })),
  ]);
  const { user } = renderPage();
  await screen.findByText("Unknown");
  expect(await screen.findByText("The owner is unknown. You cannot send owner messages.")).toBeInTheDocument();
  expect(screen.getByRole("heading", { name: "Logbook" })).toBeInTheDocument();
  expect(screen.queryByRole("checkbox", { name: /Share.*owner/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Send to/ })).not.toBeInTheDocument();
  // jsdom multipart bodies cannot be parsed back by undici. Capture the actual FormData.
  const realUpload = photoTransport.uploadForm;
  const spy = vi.spyOn(photoTransport, "uploadForm").mockImplementation((path, body, options, method) => {
    if (body instanceof FormData) form = body;
    return realUpload(path, body, options, method);
  });
  try {
    await user.click(screen.getByRole("button", { name: "Add photos" }));
    await user.upload(screen.getByLabelText("Choose photos to upload"), new File(["photo"], "discovery.jpg", { type: "image/jpeg" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Add photos" }));
    await screen.findByText("Photo added.");
    expect(form?.get("shared")).toBe("false");
  } finally { spy.mockRestore(); }
});


afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

it("keeps vessel scope for initial rows, counts, filters, paging and live updates", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const reads: URLSearchParams[] = [];
  const counts: URLSearchParams[] = [];
  let liveId = 3;
  mountHandlers({ ...adminVessel, userId: null, ownerMemberId: null, ownerName: null, ownerEmail: "" }, [
    http.get("*/api/v1/admin/activity", ({ request }) => {
      const q = new URL(request.url).searchParams;
      reads.push(q);
      const entry = q.has("since")
        ? logbookItem(liveId, { summary: `New vessel event ${liveId}`, vesselId: "v1" })
        : q.has("before")
          ? logbookItem(1, { summary: "An older vessel event", vesselId: "v1" })
          : logbookItem(2, { summary: "Staff photographed Sea Breeze", vesselId: "v1", vesselName: "Sea Breeze" });
      return HttpResponse.json({ items: [entry], latestRecordedAt: new Date().toISOString(), nextBefore: q.has("before") ? undefined : 2 });
    }),
    http.get("*/api/v1/admin/activity/counts", ({ request }) => {
      counts.push(new URL(request.url).searchParams);
      return HttpResponse.json({ counts: { vessels: 3 } });
    }),
  ]);
  renderWithProviders(<VesselPage mode="admin" />, {
    route: "/console/vessels/v1?vessel=another-vessel&person=another-person",
    path: "/console/vessels/:id",
  });
  const book = await screen.findByRole("region", { name: "Logbook" });
  expect(within(book).queryByRole("group", { name: "Categories" })).toBeNull();
  expect(within(book).queryByLabelText("Search customers")).toBeNull();
  await within(book).findByText("Staff photographed", { exact: false });
  expect(within(book).queryByRole("combobox", { name: "Vessel" })).toBeNull();
  expect(within(book).queryByRole("button", { name: "Sea Breeze" })).toBeNull();
  expect(screen.getAllByRole("heading", { name: "Logbook" })).toHaveLength(1);
  expect(document.title).toContain("Sea Breeze");
  await act(async () => { await vi.advanceTimersByTimeAsync(POLL_MS); });
  await within(book).findByText("New vessel event 3");
  expect(reads.some((q) => q.has("since"))).toBe(true);
  // The embedded feed pauses relative to its section and returns there when rows are shown.
  liveId = 4;
  vi.spyOn(book, "getBoundingClientRect").mockReturnValue({ top: -200 } as DOMRect);
  const scroll = vi.spyOn(book, "scrollIntoView");
  fireEvent.scroll(window);
  await act(async () => { await vi.advanceTimersByTimeAsync(POLL_MS); });
  await waitFor(() => expect(within(book).getByRole("status")).toHaveTextContent("Paused — 1 new"));
  expect(within(book).queryByText("New vessel event 4")).toBeNull();
  fireEvent.click(within(book).getByRole("button", { name: "Show" }));
  expect(within(book).getByText("New vessel event 4")).toBeInTheDocument();
  expect(scroll).toHaveBeenCalledWith({ block: "start" });
  fireEvent.click(within(book).getByRole("button", { name: "Load older" }));
  await within(book).findByText("An older vessel event");
  expect(reads.some((q) => q.get("before") === "2")).toBe(true);
  fireEvent.click(within(book).getByRole("checkbox", { name: "Hide minor" }));
  await waitFor(() => expect(reads.at(-1)!.get("minor")).toBe("false"));
  expect(reads.every((q) => q.get("vessel") === "v1" && !q.has("person"))).toBe(true);
  expect(counts.length).toBeGreaterThan(0);
  expect(counts.every((q) => q.get("vessel") === "v1")).toBe(true);
});

it("shows truthful batch bytes and individual thumbnails without splitting the staff notification", async () => {
  const uploads = controlledPhotoUploads();
  mountHandlers(adminVessel);
  const { user } = renderWithProviders(<VesselPage mode="admin" />, { route: "/console/vessels/v1", path: "/console/vessels/:id" });
  await user.click(await screen.findByRole("button", { name: "Add photos" }));
  const dialog = screen.getByRole("dialog", { name: "Add photos" });
  await user.upload(within(dialog).getByLabelText("Choose photos to upload"), [new File(["a"], "staff-a.jpg", { type: "image/jpeg" }), new File(["b"], "staff-b.jpg", { type: "image/jpeg" })]);
  await waitFor(() => expect(within(dialog).getAllByRole("img")).toHaveLength(2));
  expect(uploads.calls).toHaveLength(0);
  await user.click(within(dialog).getByRole("checkbox", { name: "Share these with the owner" }));
  await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
  expect(uploads.calls[0].path).toBe("/provincetown/api/v1/admin/vessels/v1/photos/batch");
  expect(uploads.calls[0].form.getAll("file")).toHaveLength(2);
  expect(uploads.calls[0].form.get("shared")).toBe("false");
  uploads.progress(0, 50, 100);
  expect(within(dialog).getByRole("progressbar", { name: "Batch upload progress" })).toHaveAttribute("aria-valuenow", "50");
  expect(within(dialog).getByRole("progressbar", { name: "Upload progress for staff-a.jpg" })).not.toHaveAttribute("aria-valuenow");
  uploads.processing(0);
  expect(within(dialog).getAllByText("Processing photo…")).toHaveLength(2);
  await uploads.complete(0, { photos: [{ ...privatePhoto, id: "new1" }, { ...privatePhoto, id: "new2" }] });
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(uploads.calls).toHaveLength(1);
});

it("uploads more than ten staff gallery photos via drafts and commits them in one batch", async () => {
  const staged: string[] = [];
  const committed: unknown[] = [];
  let multipartBatches = 0;
  mountHandlers(adminVessel, [
    http.put("*/api/v1/admin/vessels/v1/photo-drafts/:draftId", ({ params, request }) => {
      expect(new URL(request.url).searchParams.get("purpose")).toBe("gallery");
      const id = String(params.draftId);
      staged.push(id);
      return HttpResponse.json({ id, status: "ready", expiresAt: "2099-01-01T00:00:00Z" }, { status: 201 });
    }),
    http.post("*/api/v1/admin/vessels/v1/photos/commit", async ({ request }) => {
      const body = await request.json();
      committed.push(body);
      return HttpResponse.json({
        photos: Array.from({ length: 12 }, (_, i) => ({ ...privatePhoto, id: `c-${i}`, sharedWithOwner: true, caption: "Storm survey" })),
      }, { status: 201 });
    }),
    http.post("*/api/v1/admin/vessels/v1/photos/batch", () => {
      multipartBatches++;
      return HttpResponse.json({ photos: [] }, { status: 201 });
    }),
  ]);
  const { user } = renderWithProviders(<VesselPage mode="admin" />, { route: "/console/vessels/v1", path: "/console/vessels/:id" });
  await user.click(await screen.findByRole("button", { name: "Add photos" }));
  const dialog = screen.getByRole("dialog", { name: "Add photos" });
  const files = Array.from({ length: 12 }, (_, i) => new File([`p-${i}`], `survey-${i}.jpg`, { type: "image/jpeg" }));
  await user.upload(within(dialog).getByLabelText("Choose photos to upload"), files);
  await user.type(within(dialog).getByLabelText("Caption (optional)"), "Storm survey");
  await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
  expect(await screen.findByText("12 photos added.")).toBeInTheDocument();
  expect(multipartBatches).toBe(0);
  expect(staged).toHaveLength(12);
  expect(committed).toHaveLength(1);
  expect(committed[0]).toEqual({
    photoDraftIds: expect.any(Array),
    caption: "Storm survey",
    sharedWithOwner: true,
  });
  const committedIds = (committed[0] as { photoDraftIds: string[] }).photoDraftIds;
  expect(committedIds).toHaveLength(12);
  expect([...committedIds].sort()).toEqual([...staged].sort());
});

it("retains ready staff drafts on partial failure, discards on removal, and rejects over 50 photos", async () => {
  const staged: string[] = [];
  const discarded: string[] = [];
  const committed: unknown[] = [];
  let failSecond = true;
  mountHandlers(adminVessel, [
    http.put("*/api/v1/admin/vessels/v1/photo-drafts/:draftId", ({ params }) => {
      const id = String(params.draftId);
      if (failSecond && staged.length === 1) {
        failSecond = false;
        return HttpResponse.json({ message: "Temporary storage error." }, { status: 503 });
      }
      staged.push(id);
      return HttpResponse.json({ id, status: "ready", expiresAt: "2099-01-01T00:00:00Z" }, { status: 201 });
    }),
    http.get("*/api/v1/admin/vessels/v1/photo-drafts/:draftId", () => new HttpResponse(null, { status: 404 })),
    http.delete("*/api/v1/admin/vessels/v1/photo-drafts/:draftId", ({ params }) => {
      discarded.push(String(params.draftId));
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("*/api/v1/admin/vessels/v1/photos/commit", async ({ request }) => {
      const body = (await request.json()) as { photoDraftIds: string[] };
      committed.push(body);
      return HttpResponse.json({ photos: body.photoDraftIds.map((id) => ({ ...privatePhoto, id })) }, { status: 201 });
    }),
  ]);
  const { user } = renderWithProviders(<VesselPage mode="admin" />, { route: "/console/vessels/v1", path: "/console/vessels/:id" });
  await user.click(await screen.findByRole("button", { name: "Add photos" }));
  const dialog = screen.getByRole("dialog", { name: "Add photos" });

  // Selecting > 50 files is refused upfront.
  const tooMany = Array.from({ length: 51 }, (_, i) => new File([`x-${i}`], `too-many-${i}.jpg`, { type: "image/jpeg" }));
  await user.upload(within(dialog).getByLabelText("Choose photos to upload"), tooMany);
  expect(await within(dialog).findByRole("alert")).toHaveTextContent("Select at most 50 photos at once.");

  // Selecting 12 files stages 11 and fails 1; retrying only uploads the 1 failed file, and removing 1 discards its draft.
  const dozen = Array.from({ length: 12 }, (_, i) => new File([`d-${i}`], `dozen-${i}.jpg`, { type: "image/jpeg" }));
  await user.upload(within(dialog).getByLabelText("Choose photos to upload"), dozen);
  await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
  await waitFor(() => expect(within(dialog).getByRole("button", { name: "Add photos" })).toBeEnabled());
  expect(within(dialog).getAllByRole("alert").some((el) => el.textContent?.includes("Temporary storage error."))).toBe(true);
  expect(staged).toHaveLength(11);

  await user.click(within(dialog).getByRole("button", { name: "Remove photo 1" }));
  await waitFor(() => expect(discarded).toHaveLength(1));

  await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
  expect(await screen.findByText("11 photos added.")).toBeInTheDocument();
  expect(staged).toHaveLength(12);
  expect(committed).toHaveLength(1);
});

it("opens archived photos for staff, gates Restore to harbormaster photos, and restores", async () => {
  const archivedOwner = { ...ownerPhoto, removedAt: "2026-10-12T11:00:00Z" };
  const archivedPrivate = { ...privatePhoto, removedAt: "2026-10-12T12:00:00Z" };
  let active = [ownerPhoto];
  let archived = [archivedOwner, archivedPrivate];
  const restoredIds: string[] = [];

  mountHandlers(adminVessel, [
    http.get("*/api/v1/admin/vessels/v1/photos", ({ request }) => {
      const isArchived = new URL(request.url).searchParams.get("archived") === "true";
      return HttpResponse.json(isArchived ? archived : active);
    }),
    http.post("*/api/v1/admin/vessels/v1/photos/:photoId/restore", ({ params }) => {
      const id = String(params.photoId);
      restoredIds.push(id);
      const restored = { ...archivedPrivate, removedAt: null };
      archived = archived.filter((p) => p.id !== id);
      active = [restored, ...active];
      return HttpResponse.json(restored);
    }),
  ]);

  const { user } = renderPage();
  await screen.findByRole("heading", { name: "Sea Breeze" });
  await user.click(screen.getByRole("button", { name: "Archived photos" }));

  const dialog = await screen.findByRole("dialog", { name: "Archived photos" });
  await waitFor(() => expect(within(dialog).getAllByRole("img")).toHaveLength(2));
  const restoreButtons = within(dialog).getAllByRole("button", { name: "Restore" });
  expect(restoreButtons).toHaveLength(1);

  await user.click(restoreButtons[0]);
  expect(await screen.findByText("Photo restored.")).toBeInTheDocument();
  expect(restoredIds).toEqual(["p2"]);
  await waitFor(() => expect(within(dialog).getAllByRole("img")).toHaveLength(1));
});

it("renders verified role badges and admin tender links on /console/vessels/:id with create/end refresh and no Owner role label", async () => {
  let tenderLinks: Array<{
    id: string;
    parentVesselId: string;
    parentVesselName: string;
    parentVesselTypeName: string;
    parentVesselLengthFt: number;
    parentVesselRemovedAt: string | null;
    tenderVesselId: string;
    tenderVesselName: string;
    tenderVesselTypeName: string;
    tenderVesselLengthFt: number;
    tenderVesselRemovedAt: string | null;
    startAt: string;
    endAt: string | null;
    active: boolean;
    sourceKind: string;
    sourceRef: string | null;
    recordedAt: string;
  }> = [
    {
      id: "tl-1",
      parentVesselId: "v1",
      parentVesselName: "Sea Breeze",
      parentVesselTypeName: "Powerboat",
      parentVesselLengthFt: 24,
      parentVesselRemovedAt: null,
      tenderVesselId: "v2",
      tenderVesselName: "Pip",
      tenderVesselTypeName: "Dinghy",
      tenderVesselLengthFt: 9,
      tenderVesselRemovedAt: null,
      startAt: "2026-05-01T00:00:00Z",
      endAt: null,
      active: true,
      sourceKind: "staff_entry",
      sourceRef: "M-114",
      recordedAt: "2026-05-01T12:00:00Z",
    },
  ];
  const pipVessel = {
    ...adminVessel,
    id: "v2",
    name: "Pip",
    typeName: "Dinghy",
    lengthFt: 9,
  };
  const candidate = {
    ...adminVessel,
    id: "v3",
    name: "Little Dipper",
    typeName: "Dinghy",
    lengthFt: 8,
  };

  mountHandlers(
    {
      ...adminVessel,
      roles: [
        {
          role: "Manager",
          identityId: "ident-1",
          userId: "m1",
          displayName: "Jane Doe",
          email: "jane@x.test",
          verified: true,
        },
        {
          role: "Associate",
          identityId: "ident-2",
          userId: null,
          displayName: "Crew Mate",
          email: "crew@x.test",
          verified: true,
        },
      ],
    },
    [
      http.get("*/api/v1/admin/vessels/v1/tender-links", () =>
        HttpResponse.json({ vesselId: "v1", tenders: tenderLinks, parentVessels: [] }),
      ),
      http.get("*/api/v1/admin/vessels", () => HttpResponse.json([adminVessel, pipVessel, candidate])),
      http.post("*/api/v1/admin/vessels/v1/tender-links", async ({ request }) => {
        const body = (await request.json()) as { tenderVesselId: string; sourceKind?: string };
        const created = {
          id: "tl-2",
          parentVesselId: "v1",
          parentVesselName: "Sea Breeze",
          parentVesselTypeName: "Powerboat",
          parentVesselLengthFt: 24,
          parentVesselRemovedAt: null,
          tenderVesselId: body.tenderVesselId,
          tenderVesselName: "Little Dipper",
          tenderVesselTypeName: "Dinghy",
          tenderVesselLengthFt: 8,
          tenderVesselRemovedAt: null,
          startAt: "2026-06-01T00:00:00Z",
          endAt: null,
          active: true,
          sourceKind: body.sourceKind ?? "staff_entry",
          sourceRef: null,
          recordedAt: "2026-06-01T12:00:00Z",
        };
        tenderLinks = [...tenderLinks, created];
        return HttpResponse.json(created, { status: 201 });
      }),
      http.post("*/api/v1/admin/vessels/v1/tender-links/tl-1/end", () => {
        tenderLinks = tenderLinks.map((item) =>
          item.id === "tl-1" ? { ...item, endAt: "2026-09-01T00:00:00Z", active: false } : item,
        );
        return HttpResponse.json(tenderLinks[0]);
      }),
    ],
  );

  const { user } = renderPage();
  const header = await screen.findByRole("banner", { name: "Vessel overview" });
  expect(within(header).getByText("Manager")).toBeInTheDocument();
  expect(within(header).getByText("Associate")).toBeInTheDocument();
  expect(screen.queryByText("Owner")).toBeNull();

  const box = screen.getByRole("region", { name: "Tender links" });
  expect(await within(box).findByRole("link", { name: "Pip" })).toHaveAttribute("href", "/console/vessels/v2");
  expect(within(box).getByText("M-114")).toHaveClass("tideline-mono");
  expect(document.querySelectorAll("form form")).toHaveLength(0);

  // Add a second tender link and verify clean refresh without duplicate cards.
  await user.click(within(box).getByRole("button", { name: "+ Link tender" }));
  await user.selectOptions(await within(box).findByLabelText("Tender vessel"), "v3");
  await user.click(within(box).getByRole("button", { name: "Link tender" }));
  expect(await within(box).findByRole("link", { name: "Little Dipper" })).toBeInTheDocument();
  expect(within(box).getAllByRole("link", { name: "Pip" })).toHaveLength(1);

  // End the first link; target link is omitted once ended.
  const pipRow = within(box).getByRole("link", { name: "Pip" }).closest("li") as HTMLElement;
  await user.click(within(pipRow).getByRole("button", { name: "End link" }));
  await user.click(within(box).getByRole("button", { name: "Confirm end" }));
  await waitFor(() => expect(within(box).queryByRole("link", { name: "Pip" })).toBeNull());
  expect(within(box).getByText("Ended")).toBeInTheDocument();
});
