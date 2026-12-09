import { controlledPhotoUploads } from "../test/photoUploads";
import * as photoTransport from "../lib/uploadForm";
import { describe, it, expect, vi } from "vitest";
import { fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import VesselPage from "./VesselPage";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

const kayakType = {
  id: "vt-kayak",
  name: "Kayak / Canoe / Paddleboard",
  slug: "kayak",
  insuranceShow: "never",
  insuranceRequired: "optional",
  fields: [],
};

const vessel = {
  id: "v1",
  vesselTypeId: "vt-kayak",
  typeName: "Kayak / Canoe / Paddleboard",
  name: "Lil Yak",
  lengthFt: 12,
  commercial: false,
  insurancePolicyId: null,
  fieldValues: {},
  heroPhotoId: "p1",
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
  isHero: true,
};

const hmPhoto = {
  id: "p2",
  vesselId: "v1",
  source: "harbormaster",
  sharedWithOwner: true,
  caption: "Tackle before the storm",
  width: 800,
  height: 600,
  sizeBytes: 500,
  createdAt: "2026-10-11T12:00:00Z",
  isHero: false,
  municipalityName: "Provincetown",
};

function mountHandlers(extra: Parameters<typeof server.use> = []) {
  server.use(
    ...extra,
    http.get("*/api/v1/vessel-types", () => HttpResponse.json([kayakType])),
    http.get("*/api/v1/vessels/v1", () => HttpResponse.json(vessel)),
    http.get("*/api/v1/insurance-policies/mine", () => HttpResponse.json([])),
    http.get("*/api/v1/vessels/v1/photos", () => HttpResponse.json([ownerPhoto, hmPhoto])),
  );
}

function renderPage() {
  return renderWithProviders(<VesselPage mode="personal" />, {
    route: "/account/vessels/v1",
    routes: [
      { path: "/account/vessels/:id", element: <VesselPage mode="personal" /> },
      { path: "/account/vessels", element: <div>Vessel list</div> },
    ],
  });
}

describe("VesselPage — personal", () => {
  it("shows the vessel, its profile photo, the gallery and who added each photo", async () => {
    mountHandlers();
    const { user } = renderPage();
    expect(await screen.findByRole("heading", { name: "Lil Yak" })).toBeInTheDocument();
    await waitFor(() => expect(document.title).toContain("Lil Yak"));
    expect(screen.getByRole("region", { name: "Related people" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Documents" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Logbook" })).toBeInTheDocument();
    expect(screen.queryByRole("status", { name: "Feed status" })).toBeNull();
    const avatar = screen.getByRole("img", { name: "Photo of Lil Yak" });
    expect(avatar.getAttribute("src")).toContain("/api/v1/vessels/v1/photos/p1/image?size=thumb");
    await user.click(await screen.findByRole("button", { name: "Photos (2)" }));
    const gallery = await screen.findByRole("list", { name: "Photos" });
    expect(within(gallery).getAllByRole("img")).toHaveLength(2);
    expect(within(gallery).getByText("Added by the Provincetown harbormaster")).toBeInTheDocument();
    expect(within(gallery).getByText("Profile photo")).toBeInTheDocument();
  });

  it("autosaves details in place: the heading follows the new name and Done returns to facts", async () => {
    let saved: Record<string, unknown> | null = null;
    mountHandlers([
      http.put("*/api/v1/vessels/v1", async ({ request }) => {
        saved = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({ ...vessel, name: saved.name });
      }),
    ]);
    const { user } = renderPage();
    await screen.findByRole("heading", { name: "Lil Yak" });
    await user.click(screen.getByRole("button", { name: "Edit vessel details" }));
    expect(screen.queryByRole("button", { name: /save vessel/i })).toBeNull();
    expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    const name = await screen.findByLabelText(/^Name/);
    await user.clear(name);
    await user.type(name, "Big Yak");
    await user.tab();

    await waitFor(() => expect(saved).not.toBeNull());
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: "Big Yak" })).toBeInTheDocument();
    // Stays in the edit form until Done is clicked.
    expect(screen.getByRole("button", { name: "Done" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Edit vessel details" })).toBeInTheDocument());
    expect(screen.queryByText("Vessel list")).not.toBeInTheDocument();
  });

  it("makes a photo the profile photo from the dialog", async () => {
    let heroBody: unknown = null;
    mountHandlers([
      http.put("*/api/v1/vessels/v1/hero", async ({ request }) => {
        heroBody = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    ]);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Photos (2)" }));
    const gallery = await screen.findByRole("list", { name: "Photos" });
    await user.click(within(gallery).getByRole("button", { name: /Tackle before the storm/ }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Make profile photo" }));
    await waitFor(() => expect(heroBody).toEqual({ photoId: "p2" }));
  });

  it("shows the server's reason when an upload is refused", async () => {
    mountHandlers([
      http.post("*/api/v1/vessels/v1/photos", () => HttpResponse.json({ message: "Use a JPEG or PNG photo.", field: "file" }, { status: 415 })),
    ]);
    const { user } = renderPage();
    await screen.findByRole("heading", { name: "Lil Yak" });
    await user.click(screen.getByRole("button", { name: "Add photos" }));
    const input = screen.getByLabelText("Choose photos to upload") as HTMLInputElement;
    // The input's accept list keeps a HEIC out before any request, so the refusal is driven
    // through a JPEG the (mocked) server rejects.
    const file = new File(["x"], "boat.jpg", { type: "image/jpeg" });
    await user.upload(input, file);
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Add photos" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Use a JPEG or PNG photo.");
  });

  it("removes the vessel after a second click and returns to the list", async () => {
    let deleted = false;
    mountHandlers([
      http.delete("*/api/v1/vessels/v1", () => {
        deleted = true;
        return new HttpResponse(null, { status: 204 });
      }),
    ]);
    const { user } = renderPage();
    await screen.findByRole("heading", { name: "Lil Yak" });
    await user.click(screen.getByRole("button", { name: "Remove this vessel" }));
    expect(screen.getByText(/The harbormaster keeps its record/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Yes, remove it" }));
    await waitFor(() => expect(deleted).toBe(true));
    expect(await screen.findByText("Vessel list")).toBeInTheDocument();
  });

  it("saves a vessel with a stored number field without dropping it or false-flagging required", async () => {
    // The server returns jsonb numbers as JS numbers — `year: 1998` (a number, not a string).
    const powerboat = {
      id: "vt-power",
      name: "Powerboat",
      slug: "powerboat",
      insuranceShow: "never",
      insuranceRequired: "optional",
      fields: [
        { key: "registration_number", label: "Registration #", type: "text", show: "always", requirement: "required_to_submit" },
        { key: "year", label: "Year", type: "number", show: "always", requirement: "optional" },
      ],
    };
    const existing = { ...vessel, vesselTypeId: "vt-power", typeName: "Powerboat", name: "Old Salt", fieldValues: { registration_number: "MA9999", year: 1998 } };
    let putBody: { fieldValues?: Record<string, unknown> } | null = null;
    mountHandlers([
      http.get("*/api/v1/vessel-types", () => HttpResponse.json([powerboat])),
      http.get("*/api/v1/vessels/v1", () => HttpResponse.json(existing)),
      http.put("*/api/v1/vessels/v1", async ({ request }) => {
        putBody = (await request.json()) as typeof putBody;
        return HttpResponse.json(existing);
      }),
    ]);
    const { user } = renderPage();
    await screen.findByRole("heading", { name: "Old Salt" });
    await user.click(screen.getByRole("button", { name: "Edit vessel details" }));
    const yearInput = (await waitFor(() => {
      const el = document.getElementById("vessel-field-year") as HTMLInputElement | null;
      expect(el).not.toBeNull();
      return el!;
    })) as HTMLInputElement;
    expect(yearInput.value).toBe("1998");
    const nameInput = screen.getByLabelText(/^Name/);
    await user.clear(nameInput);
    await user.type(nameInput, "New Salt");
    await user.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(putBody).not.toBeNull());
    expect(putBody!.fieldValues).toMatchObject({ registration_number: "MA9999", year: 1998 });
  });

  it("saves discrete controls immediately, validates inline, and retries failures on edit", async () => {
    let failNext = false;
    const puts: Array<Record<string, unknown>> = [];
    const powerboat = {
      id: "vt-power",
      name: "Powerboat",
      slug: "powerboat",
      insuranceShow: "always",
      insuranceRequired: "optional",
      fields: [],
    };
    const policies = [{ id: "pol1", insuredName: "Owner Policy" }];
    mountHandlers([
      http.get("*/api/v1/vessel-types", () => HttpResponse.json([kayakType, powerboat])),
      http.get("*/api/v1/insurance-policies/mine", () => HttpResponse.json(policies)),
      http.put("*/api/v1/vessels/v1", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        puts.push(body);
        if (failNext) return HttpResponse.json({ message: "Vessel save failed." }, { status: 500 });
        return HttpResponse.json({ ...vessel, ...body });
      }),
    ]);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Edit vessel details" }));

    // Discrete control: commercial checkbox saves immediately.
    await user.click(screen.getByLabelText(/used commercially/i));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0].commercial).toBe(true);
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    // Discrete control: vessel type and insurance policy selects save immediately.
    await user.selectOptions(screen.getByLabelText("Vessel type"), "vt-power");
    await waitFor(() => expect(puts).toHaveLength(2));
    await user.selectOptions(screen.getByLabelText("Insurance policy"), "pol1");
    await waitFor(() => expect(puts).toHaveLength(3));
    expect(puts[2].insurancePolicyId).toBe("pol1");

    // Invalid length shows inline error without sending PUT and keeps Done open.
    const lengthInput = screen.getByLabelText(/Length \(ft\)/);
    await user.clear(lengthInput);
    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(await screen.findByText(/length .*required/i)).toBeInTheDocument();
    expect(puts).toHaveLength(3);
    expect(screen.getByRole("button", { name: "Done" })).toBeInTheDocument();

    // Fix length and trigger a server error -> Retry recovers and Done closes.
    failNext = true;
    await user.type(lengthInput, "24");
    await user.tab();
    expect(await screen.findByText("Vessel save failed.")).toBeInTheDocument();
    expect(puts).toHaveLength(4);
    failNext = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    expect(puts).toHaveLength(5);
    await user.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Edit vessel details" })).toBeInTheDocument());
  });

  it("autosaves document uploads and keeps embedded policy forms unnested in edit mode", async () => {
    const powerboat = {
      id: "vt-power",
      name: "Powerboat",
      slug: "powerboat",
      insuranceShow: "always",
      insuranceRequired: "optional",
      fields: [
        { key: "registration_doc", label: "Registration document", type: "document", show: "always", requirement: "required_to_submit" },
      ],
    };
    const existing = { ...vessel, vesselTypeId: "vt-power", typeName: "Powerboat", fieldValues: {} };
    const puts: Array<Record<string, unknown>> = [];
    mountHandlers([
      http.get("*/api/v1/vessel-types", () => HttpResponse.json([powerboat])),
      http.get("*/api/v1/vessels/v1", () => HttpResponse.json(existing)),
      http.post("*/api/v1/documents", () => HttpResponse.json({ id: "doc99", originalFilename: "reg.pdf" }, { status: 201 })),
      http.put("*/api/v1/vessels/v1", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        puts.push(body);
        return HttpResponse.json({ ...existing, ...body });
      }),
    ]);

    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Edit vessel details" }));

    await user.upload(await screen.findByLabelText(/Registration document/), new File(["%PDF-1.4"], "reg.pdf", { type: "application/pdf" }));
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0].fieldValues).toEqual({ registration_doc: "doc99" });
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Add a policy" }));
    expect(await screen.findByRole("button", { name: "Add policy" })).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);
  });

  it("autosaves owner photo captions, retries failures, and flushes pending edits on Close", async () => {
    let list = [ownerPhoto, hmPhoto];
    let patches = 0;
    const captions: string[] = [];
    mountHandlers([
      http.get("*/api/v1/vessels/v1/photos", () => HttpResponse.json(list)),
      http.patch("*/api/v1/vessels/v1/photos/p1", async ({ request }) => {
        patches++;
        const body = (await request.json()) as { caption: string };
        captions.push(body.caption);
        if (patches === 1) return HttpResponse.json({ message: "Caption could not be saved." }, { status: 503 });
        list = list.map((p) => (p.id === "p1" ? { ...p, caption: body.caption } : p));
        return HttpResponse.json(list[0]);
      }),
    ]);

    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Photos (2)" }));
    const gallery = await screen.findByRole("list", { name: "Photos" });
    await user.click(within(gallery).getByRole("button", { name: /At the dock/ }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).queryByRole("button", { name: /^Save$/ })).toBeNull();

    const caption = within(dialog).getByLabelText("Caption");
    await user.clear(caption);
    await user.type(caption, "Morning dock");
    await user.tab();
    await within(dialog).findByText("Caption could not be saved.");
    expect(caption).toHaveValue("Morning dock");

    await user.click(within(dialog).getByRole("button", { name: "Retry" }));
    await within(dialog).findByText("Saved ✓");

    await user.clear(caption);
    await user.type(caption, "Sunset dock");
    expect(within(dialog).getByRole("status")).toHaveTextContent("Changes waiting to be saved");
    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(captions).toEqual(["Morning dock", "Morning dock", "Sunset dock"]));
  });

  it("the overlay on the profile photo uploads a photo and makes it the profile photo", async () => {
    let posted = false;
    let heroBody: unknown = null;
    mountHandlers([
      http.get("*/api/v1/vessels/v1", () => HttpResponse.json({ ...vessel, heroPhotoId: heroBody ? "p9" : null })),
      http.get("*/api/v1/vessels/v1/photos", () => HttpResponse.json([])),
      http.post("*/api/v1/vessels/v1/photos", () => {
        posted = true;
        return HttpResponse.json({ ...ownerPhoto, id: "p9", isHero: false }, { status: 201 });
      }),
      http.put("*/api/v1/vessels/v1/hero", async ({ request }) => {
        heroBody = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    ]);
    const { user } = renderPage();
    await screen.findByRole("heading", { name: "Lil Yak" });
    expect(screen.getByRole("img", { name: "No photo of Lil Yak" })).toBeInTheDocument();
    const button = screen.getByRole("button", { name: "Add a profile photo" });
    await user.click(button);
    const dialog = screen.getByRole("dialog", { name: "Add photos" });
    expect(within(dialog).getByRole("checkbox", { name: "Use the first photo as the profile photo" })).toBeChecked();
    await user.upload(within(dialog).getByLabelText("Choose photos to upload"), new File(["x"], "bow.jpg", { type: "image/jpeg" }));
    await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
    await waitFor(() => expect(heroBody).toEqual({ photoId: "p9" }));
    expect(posted).toBe(true);
    const avatar = await screen.findByRole("img", { name: "Photo of Lil Yak" });
    expect(avatar.getAttribute("src")).toContain("/api/v1/vessels/v1/photos/p9/image?size=thumb");
    expect(screen.getByRole("button", { name: "Change profile photo" })).toBeInTheDocument();
  });
});


describe("Vessel photo upload dialog", () => {
  it("does not open a delayed photo viewer over the upload dialog", async () => {
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => { finish = resolve; });
    mountHandlers([http.get("*/api/v1/vessels/v1/photos", async () => {
      await pending;
      return HttpResponse.json([ownerPhoto, hmPhoto]);
    })]);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Open vessel photo" }));
    await user.click(screen.getByRole("button", { name: "Add photos" }));
    finish();
    await screen.findByRole("button", { name: "Photos (2)", hidden: true });
    expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(1);
    expect(screen.getByRole("dialog", { name: "Add photos" })).toBeInTheDocument();
  });

  it("opens from both header actions, contains focus, and resets cancelled drafts without moving the Logbook", async () => {
    mountHandlers();
    const { user } = renderPage();
    await screen.findByRole("heading", { name: "Lil Yak" });
    const logbook = screen.getByRole("region", { name: "Logbook" });
    expect(screen.queryByLabelText("Caption (optional)")).toBeNull();
    const header = screen.getByRole("banner", { name: "Vessel overview" });
    for (const action of ["Add photos", "Change profile photo", "Add photos"]) {
      const trigger = within(header).getByRole("button", { name: action });
      await user.click(trigger);
      const dialog = screen.getByRole("dialog", { name: "Add photos" });
      expect(screen.getAllByRole("dialog")).toHaveLength(1);
      expect(dialog.parentElement?.parentElement).toBe(document.body);
      expect(logbook.closest('[inert]')).not.toBeNull();
      expect(document.body.style.overflow).toBe("hidden");
      const close = within(dialog).getByRole("button", { name: "Close" });
      expect(close).toHaveFocus();
      const profile = within(dialog).getByRole("checkbox", { name: "Use the first photo as the profile photo" });
      expect(profile).toHaveProperty("checked", action === "Change profile photo");
      expect(within(dialog).getByRole("button", { name: "Add photos" })).toBeDisabled();
      await user.tab({ shift: true });
      expect(within(dialog).getByRole("button", { name: "Cancel" })).toHaveFocus();
      await user.tab();
      expect(close).toHaveFocus();
      expect(within(dialog).getByLabelText("Caption (optional)")).toHaveValue("");
      await user.type(within(dialog).getByLabelText("Caption (optional)"), "Discard this draft");
      if (action === "Change profile photo") await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
      else await user.keyboard("{Escape}");
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(trigger).toHaveFocus();
      expect(screen.getByRole("region", { name: "Logbook" })).toBe(logbook);
      expect(document.body.style.overflow).toBe("");
      expect(logbook.closest('[inert]')).toBeNull();
    }
  });

  it("keeps files and caption after failure, retries only unsaved photos, and refreshes history on success", async () => {
    let list = [ownerPhoto, hmPhoto];
    let attempts = 0;
    const forms: FormData[] = [];
    mountHandlers([
      http.get("*/api/v1/vessels/v1/photos", () => HttpResponse.json(list)),
      http.post("*/api/v1/vessels/v1/photos", () => {
        attempts++;
        if (attempts === 2) return HttpResponse.json({ message: "The second photo could not be added." }, { status: 503 });
        const photo = { ...ownerPhoto, id: `new-${attempts}`, isHero: false };
        list = [...list, photo];
        return HttpResponse.json(photo, { status: 201 });
      }),
    ]);
    const realUpload = photoTransport.uploadForm;
    const spy = vi.spyOn(photoTransport, "uploadForm").mockImplementation((path, body, options, method) => {
      if (body instanceof FormData) forms.push(body);
      return realUpload(path, body, options, method);
    });
    try {
      const { user } = renderPage();
      await user.click(await screen.findByRole("button", { name: "Add photos" }));
      const dialog = screen.getByRole("dialog", { name: "Add photos" });
      await user.type(within(dialog).getByLabelText("Caption (optional)"), "At the dock");
      await user.upload(within(dialog).getByLabelText("Choose photos to upload"), [new File(["a"], "a.jpg", { type: "image/jpeg" }), new File(["b"], "b.jpg", { type: "image/jpeg" })]);
      expect(attempts).toBe(0);
      await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
      expect(await within(dialog).findByRole("alert")).toHaveTextContent("The second photo could not be added.");
      expect(within(dialog).getByLabelText("Caption (optional)")).toHaveValue("At the dock");
      const selected = within(dialog).getByRole("list", { name: "Selected photos" });
      // The previews follow the files one render later (usePhotoPreviews runs in an effect).
      await waitFor(() => expect(within(selected).queryByText("a.jpg")).toBeNull());
      expect(within(selected).getByText("b.jpg")).toBeInTheDocument();
      await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(attempts).toBe(3);
      expect(forms.map((form) => (form.get("file") as File).name)).toEqual(["a.jpg", "b.jpg", "b.jpg"]);
      expect(forms.map((form) => form.get("caption"))).toEqual(["At the dock", "At the dock", "At the dock"]);
      expect(await screen.findByRole("button", { name: "Photos (4)" })).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Add photos" }));
      expect(screen.getByLabelText("Caption (optional)")).toHaveValue("");
      expect(screen.queryByRole("list", { name: "Selected photos" })).toBeNull();
      expect(screen.queryByRole("alert")).toBeNull();
    } finally { spy.mockRestore(); }
  });

  it("prevents closing or submitting twice while an upload is in progress", async () => {
    let finish!: () => void;
    const pending = new Promise<void>((resolve) => { finish = resolve; });
    let attempts = 0;
    mountHandlers([http.post("*/api/v1/vessels/v1/photos", async () => {
      attempts++;
      await pending;
      return HttpResponse.json({ ...ownerPhoto, id: "new-photo" }, { status: 201 });
    })]);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Add photos" }));
    const dialog = screen.getByRole("dialog", { name: "Add photos" });
    await user.upload(within(dialog).getByLabelText("Choose photos to upload"), new File(["a"], "a.jpg", { type: "image/jpeg" }));
    await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
    await waitFor(() => expect(attempts).toBe(1));
    expect(within(dialog).getByRole("button", { name: "Close" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Cancel" })).toBeDisabled();
    expect(within(dialog).getByRole("button", { name: "Adding photos…" })).toBeDisabled();
    await user.keyboard("{Escape}");
    expect(screen.getByRole("dialog", { name: "Add photos" })).toBe(dialog);
    finish();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(attempts).toBe(1);
  });

  it("explains a failed profile selection without offering to upload the saved photo again", async () => {
    let uploads = 0;
    mountHandlers([
      http.post("*/api/v1/vessels/v1/photos", () => { uploads++; return HttpResponse.json({ ...ownerPhoto, id: "new-profile" }, { status: 201 }); }),
      http.put("*/api/v1/vessels/v1/hero", () => HttpResponse.json({ message: "Unavailable" }, { status: 503 })),
    ]);
    const { user } = renderPage();
    await user.click(await screen.findByRole("button", { name: "Change profile photo" }));
    const dialog = screen.getByRole("dialog", { name: "Add photos" });
    await user.upload(within(dialog).getByLabelText("Choose photos to upload"), new File(["a"], "a.jpg", { type: "image/jpeg" }));
    await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Photos were added, but the profile photo could not be changed.");
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Close" })).toBeEnabled());
    expect(within(dialog).getByRole("button", { name: "Add photos" })).toBeDisabled();
    expect(uploads).toBe(1);
    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});


it("selects dropped modal photos without uploading and retains the draft after an invalid drop", async () => {
  let uploads = 0;
  mountHandlers([http.post("*/api/v1/vessels/v1/photos", () => { uploads++; return HttpResponse.json(ownerPhoto, { status: 201 }); })]);
  const { user } = renderPage();
  await user.click(await screen.findByRole("button", { name: "Add photos" }));
  const dialog = screen.getByRole("dialog", { name: "Add photos" });
  const zone = within(dialog).getByRole("region", { name: "Drop photos here" });
  await user.type(within(dialog).getByLabelText("Caption (optional)"), "Photo draft");
  const data = { types: ["Files"], files: [new File(["a"], "a.jpg", { type: "image/jpeg" })] };
  fireEvent.drop(zone, { dataTransfer: data });
  expect(within(dialog).getByText("a.jpg")).toBeInTheDocument();
  expect(uploads).toBe(0);
  fireEvent.drop(zone, { dataTransfer: { types: ["Files"], files: [new File(["x"], "bad.heic", { type: "image/heic" })] } });
  expect(within(dialog).getByRole("alert")).toHaveTextContent("bad.heic: use a JPEG, PNG or WebP photo.");
  expect(within(dialog).getByText("a.jpg")).toBeInTheDocument();
  expect(within(dialog).getByLabelText("Caption (optional)")).toHaveValue("Photo draft");
  await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(uploads).toBe(1);
});

it("shows local thumbnails before confirmation and real per-file progress, retaining failed photos for retry", async () => {
  const uploads = controlledPhotoUploads();
  mountHandlers();
  const { user } = renderPage();
  await user.click(await screen.findByRole("button", { name: "Add photos" }));
  const dialog = screen.getByRole("dialog", { name: "Add photos" });
  await user.type(within(dialog).getByLabelText("Caption (optional)"), "Keep my caption");
  await user.upload(within(dialog).getByLabelText("Choose photos to upload"), [new File(["a"], "a.jpg", { type: "image/jpeg" }), new File(["b"], "b.jpg", { type: "image/jpeg" })]);
  await waitFor(() => expect(within(dialog).getAllByRole("img")).toHaveLength(2));
  expect(uploads.calls).toHaveLength(0);
  await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
  uploads.progress(0, 25, 100);
  expect(within(dialog).getByRole("progressbar", { name: "Upload progress for a.jpg" })).toHaveAttribute("aria-valuenow", "25");
  expect(within(dialog).getByRole("status", { name: "Upload status for b.jpg" })).toHaveTextContent("Waiting to upload");
  uploads.processing(0);
  expect(within(dialog).getByRole("status", { name: "Upload status for a.jpg" })).toHaveTextContent("Processing photo");
  await uploads.complete(0, { ...ownerPhoto, id: "added-a" });
  expect(uploads.calls).toHaveLength(2);
  expect(within(dialog).getByRole("status", { name: "Upload status for a.jpg" })).toHaveTextContent("Photo added");
  await uploads.fail(1, "Retry b.jpg");
  expect(within(dialog).getByRole("alert")).toHaveTextContent("Retry b.jpg");
  expect(within(dialog).getByLabelText("Caption (optional)")).toHaveValue("Keep my caption");
  expect(within(dialog).queryByRole("img", { name: "a.jpg" })).toBeNull();
  expect(within(dialog).getByRole("img", { name: "b.jpg" })).toBeInTheDocument();
  await user.click(within(dialog).getByRole("button", { name: "Add photos" }));
  expect((uploads.calls[2].form.get("file") as File).name).toBe("b.jpg");
  await uploads.complete(2, { ...ownerPhoto, id: "added-b" });
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("cancels a modal selection without publishing and revokes its thumbnail", async () => {
  const uploads = controlledPhotoUploads();
  const revoke = vi.spyOn(URL, "revokeObjectURL");
  mountHandlers();
  const { user } = renderPage();
  await user.click(await screen.findByRole("button", { name: "Add photos" }));
  const dialog = screen.getByRole("dialog", { name: "Add photos" });
  await user.upload(within(dialog).getByLabelText("Choose photos to upload"), new File(["x"], "cancel.jpg", { type: "image/jpeg" }));
  await within(dialog).findByRole("img", { name: "cancel.jpg" });
  await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
  expect(uploads.calls).toHaveLength(0);
  await waitFor(() => expect(revoke).toHaveBeenCalled());
});
