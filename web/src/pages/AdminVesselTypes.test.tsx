import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import AdminVesselTypes from "./AdminVesselTypes";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";

// A built-in Powerboat type with two fields (one built-in registration field, one
// custom engine field) + insurance settings.
const powerboat = {
  id: "1",
  name: "Powerboat",
  slug: "powerboat",
  position: 0,
  builtIn: true,
  active: true,
  insuranceShow: "always",
  insuranceRequired: "required_if_commercial",
  vesselCount: 2,
  fields: [
    {
      key: "registration_number",
      label: "Registration number",
      type: "text",
      show: "always",
      requirement: "required_to_submit",
      builtIn: true,
    },
    {
      key: "engine_make",
      label: "Engine make",
      type: "text",
      show: "always",
      requirement: "optional",
      builtIn: false,
    },
  ],
};

const tallShip = {
  id: "2",
  name: "Tall ship",
  slug: "tall-ship",
  position: 1,
  builtIn: false,
  active: true,
  insuranceShow: "commercial",
  insuranceRequired: "optional",
  vesselCount: 0,
  fields: [],
};

const catalog = {
  types: [powerboat, tallShip],
  builtInFields: [
    { key: "color", label: "Color", type: "text" },
    { key: "beam_ft", label: "Beam (ft)", type: "number" },
  ],
};

const detailRoutes = [
  { path: "/console/vessel-types", element: <AdminVesselTypes /> },
  { path: "/console/vessel-types/:slug", element: <AdminVesselTypes /> },
];

function listHandler() {
  return http.get("*/api/v1/admin/vessel-types", () => HttpResponse.json(catalog));
}
function bySlugHandler() {
  return http.get("*/api/v1/admin/vessel-types/by-slug/:slug", ({ params }) => {
    const t = catalog.types.find((x) => x.slug === params.slug);
    return t ? HttpResponse.json(t) : new HttpResponse(null, { status: 404 });
  });
}

describe("AdminVesselTypes", () => {
  it("opens the builder when a type row is clicked", async () => {
    server.use(listHandler(), bySlugHandler());

    const { user } = renderWithProviders(<></>, {
      route: "/console/vessel-types",
      routes: detailRoutes,
    });

    await user.click(await screen.findByText("Powerboat"));

    await screen.findByRole("heading", { name: /edit vessel type/i });
    expect((document.getElementById("vt-name") as HTMLInputElement).value).toBe("Powerboat");
    // Its fields are shown.
    expect(await screen.findByDisplayValue("Engine make")).toBeInTheDocument();
    expect(screen.getByText("Registration number")).toBeInTheDocument();
  });

  it("autosaves a field's updated requirement and returns to the list on Done", async () => {
    const puts: Array<{ fields?: Array<{ key?: string; requirement?: string }> }> = [];
    server.use(
      listHandler(),
      bySlugHandler(),
      http.put("*/api/v1/admin/vessel-types/:id", async ({ request }) => {
        const body = (await request.json()) as { fields?: Array<{ key?: string; requirement?: string }> };
        puts.push(body);
        return HttpResponse.json(powerboat, { status: 200 });
      }),
    );

    const { user } = renderWithProviders(<></>, {
      route: "/console/vessel-types",
      routes: detailRoutes,
    });

    await user.click(await screen.findByText("Powerboat"));
    await screen.findByRole("heading", { name: /edit vessel type/i });

    expect(screen.getByRole("button", { name: /^done$/i })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /save changes/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /^cancel$/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /create vessel type/i })).toBeNull();

    // Change the built-in registration_number field's Required selector to Optional.
    const reqSelect = document.getElementById(
      "vt-field-0-requirement",
    ) as HTMLSelectElement;
    await user.selectOptions(reqSelect, "optional");

    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    expect(puts).toHaveLength(1);
    const reg = puts[0]?.fields?.find((f) => f.key === "registration_number");
    expect(reg).toBeTruthy();
    expect(reg!.requirement).toBe("optional");

    await user.click(screen.getByRole("button", { name: /^done$/i }));
    // Back to the list: the New button reappears and the form is gone.
    expect(
      await screen.findByRole("button", { name: /new vessel type/i }),
    ).toBeInTheDocument();
    expect(document.getElementById("vt-name")).toBeNull();
  });

  it("autosaves debounced typing, blur flush, discrete rules, fields, and document config", async () => {
    const puts: Array<{
      name?: string;
      slug?: string;
      active?: boolean;
      insuranceShow?: string;
      insuranceRequired?: string;
      fields?: Array<{
        key?: string;
        label?: string;
        type?: string;
        show?: string;
        options?: string[];
        config?: { acceptedTypes?: string[]; multiple?: boolean; instructions?: string };
      }>;
    }> = [];
    server.use(
      listHandler(),
      bySlugHandler(),
      http.put("*/api/v1/admin/vessel-types/:id", async ({ request }) => {
        const body = (await request.json()) as (typeof puts)[number];
        puts.push(body);
        return HttpResponse.json({
          ...tallShip,
          name: body.name ?? tallShip.name,
          slug: body.slug ?? tallShip.slug,
        });
      }),
    );

    const { user } = renderWithProviders(<></>, {
      route: "/console/vessel-types/tall-ship",
      routes: detailRoutes,
    });
    await screen.findByRole("heading", { name: /edit vessel type/i });

    // Debounced typing save without blur.
    const nameInput = document.getElementById("vt-name") as HTMLInputElement;
    await user.clear(nameInput);
    await user.type(nameInput, "Schooner");
    expect(screen.getByText("Changes waiting to be saved")).toBeInTheDocument();
    expect(puts).toHaveLength(0);
    await waitFor(() => expect(puts).toHaveLength(1), { timeout: 2500 });
    expect(puts[0]?.name).toBe("Schooner");
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    // Blur flush on slug updates the route without dropping edits.
    const slugInput = document.getElementById("vt-slug") as HTMLInputElement;
    await user.clear(slugInput);
    await user.type(slugInput, "schooner");
    await user.tab();
    await waitFor(() => expect(puts).toHaveLength(2));
    expect(puts[1]?.slug).toBe("schooner");
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    // Discrete controls save immediately.
    await user.click(screen.getByRole("checkbox", { name: /active/i }));
    await waitFor(() => expect(puts).toHaveLength(3));
    expect(puts[2]?.active).toBe(false);

    await user.selectOptions(document.getElementById("vt-insuranceShow") as HTMLSelectElement, "always");
    await waitFor(() => expect(puts).toHaveLength(4));
    expect(puts[3]?.insuranceShow).toBe("always");

    await user.selectOptions(document.getElementById("vt-insuranceRequired") as HTMLSelectElement, "required");
    await waitFor(() => expect(puts).toHaveLength(5));
    expect(puts[4]?.insuranceRequired).toBe("required");

    // Add a custom field (no save while label is empty), then type label and blur.
    await user.click(screen.getByRole("button", { name: /add custom field/i }));
    expect(puts).toHaveLength(5);
    await user.type(document.getElementById("vt-field-0-label") as HTMLInputElement, "Hull material");
    await user.tab();
    await waitFor(() => expect(puts).toHaveLength(6));
    expect(puts[5]?.fields?.[0]?.label).toBe("Hull material");

    // Switch to select: empty options pauses autosave with inline error until filled.
    await user.selectOptions(screen.getByLabelText("Field type"), "select");
    expect(await screen.findByText("Add at least one option.")).toBeInTheDocument();
    expect(puts).toHaveLength(6);
    await user.type(document.getElementById("vt-field-0-options") as HTMLInputElement, "Wood, Steel");
    await user.tab();
    await waitFor(() => expect(puts).toHaveLength(7));
    expect(puts[6]?.fields?.[0]?.options).toEqual(["Wood", "Steel"]);

    // Switch to document and configure options + help text.
    await user.selectOptions(screen.getByLabelText("Field type"), "document");
    await waitFor(() => expect(puts).toHaveLength(8));
    await user.click(screen.getByLabelText("Allow multiple files"));
    await waitFor(() => expect(puts).toHaveLength(9));
    expect(puts[8]?.fields?.[0]?.config?.multiple).toBe(true);
    await user.type(screen.getByPlaceholderText(/instructions \/ help text/i), "Include USCG certificate");
    await user.tab();
    await waitFor(() => expect(puts).toHaveLength(10));
    expect(puts[9]?.fields?.[0]?.config?.instructions).toBe("Include USCG certificate");

    // Add a built-in field, move it up, and remove it.
    await user.selectOptions(screen.getByLabelText(/add built-in field/i), "color");
    await user.click(screen.getByRole("button", { name: /^add built-in$/i }));
    await waitFor(() => expect(puts).toHaveLength(11));
    expect(puts[10]?.fields?.map((f) => f.key || f.label)).toEqual(["Hull material", "color"]);

    const upButtons = screen.getAllByRole("button", { name: "↑" });
    await user.click(upButtons[1]);
    await waitFor(() => expect(puts).toHaveLength(12));
    expect(puts[11]?.fields?.map((f) => f.key || f.label)).toEqual(["color", "Hull material"]);

    const removeButtons = screen.getAllByRole("button", { name: /^remove$/i });
    await user.click(removeButtons[0]);
    await waitFor(() => expect(puts).toHaveLength(13));
    expect(puts[12]?.fields?.map((f) => f.label)).toEqual(["Hull material"]);
  });

  it("pauses autosave on invalid input, keeps Done open on failure, and recovers via Retry", async () => {
    let failMode: "none" | "conflict" | "bad" = "none";
    const puts: Array<{ name?: string; slug?: string }> = [];
    server.use(
      listHandler(),
      bySlugHandler(),
      http.put("*/api/v1/admin/vessel-types/:id", async ({ request }) => {
        const body = (await request.json()) as { name?: string; slug?: string };
        puts.push(body);
        if (failMode === "conflict") return new HttpResponse(null, { status: 409 });
        if (failMode === "bad") return HttpResponse.json({ message: "Save rejected." }, { status: 500 });
        return HttpResponse.json({ ...tallShip, name: body.name ?? tallShip.name });
      }),
    );

    const { user } = renderWithProviders(<></>, {
      route: "/console/vessel-types/tall-ship",
      routes: detailRoutes,
    });
    await screen.findByRole("heading", { name: /edit vessel type/i });

    // Invalid name pauses autosave while preserving the draft.
    const nameInput = document.getElementById("vt-name") as HTMLInputElement;
    await user.type(nameInput, " 2");
    expect(screen.getByText("Changes waiting to be saved")).toBeInTheDocument();
    await user.clear(nameInput);
    expect(await screen.findByText("Name is required.")).toBeInTheDocument();
    expect(screen.queryByText("Changes waiting to be saved")).toBeNull();
    expect(nameInput.value).toBe("");

    await user.click(screen.getByRole("button", { name: /^done$/i }));
    expect(puts).toHaveLength(0);
    expect(screen.getByRole("heading", { name: /edit vessel type/i })).toBeInTheDocument();

    // Server 409 shows inline slug error and SaveStatus error + Retry.
    failMode = "conflict";
    await user.type(nameInput, "Clipper");
    await user.tab();
    expect(await screen.findAllByText("That link is already in use — pick another.")).toHaveLength(2);
    expect(puts).toHaveLength(1);

    // Done stays open while save fails.
    failMode = "bad";
    await user.click(screen.getByRole("button", { name: /^done$/i }));
    expect(await screen.findByText("Save rejected.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /edit vessel type/i })).toBeInTheDocument();
    expect(puts).toHaveLength(2);

    // Retry recovers and Done returns to the list.
    failMode = "none";
    await user.click(screen.getByRole("button", { name: /^retry$/i }));
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /^done$/i }));
    expect(await screen.findByRole("button", { name: /new vessel type/i })).toBeInTheDocument();
  });

  it("POSTs a new custom type and returns to the list", async () => {
    let posted: { fields: { key?: string; requirement: string }[] } | undefined;
    server.use(
      http.get("*/api/v1/admin/vessel-types", () =>
        HttpResponse.json({
          ...catalog,
          builtInFields: [...catalog.builtInFields, { key: "documentation_number", label: "USCG documentation #", type: "text" }],
        })),
      bySlugHandler(),
      http.post("*/api/v1/admin/vessel-types", async ({ request }) => {
        posted = (await request.json()) as typeof posted;
        return HttpResponse.json({ ...tallShip, id: "9", slug: "dinghy" }, { status: 200 });
      }),
    );

    const { user } = renderWithProviders(<></>, {
      route: "/console/vessel-types",
      routes: detailRoutes,
    });

    await user.click(await screen.findByRole("button", { name: /new vessel type/i }));
    expect(screen.queryByRole("button", { name: /^done$/i })).toBeNull();
    await user.type(document.getElementById("vt-name") as HTMLInputElement, "Dinghy");

    // Add a custom field and give it a label.
    await user.click(screen.getByRole("button", { name: /add custom field/i }));
    await user.type(
      document.getElementById("vt-field-1-label") as HTMLInputElement,
      "Sail number",
    );

    await user.click(screen.getByRole("button", { name: /create vessel type/i }));

    expect(await screen.findByText("Vessel type saved.")).toBeInTheDocument();
    // The vessel numbers are there from the start, and optional.
    expect(posted?.fields).toHaveLength(2);
    expect(posted?.fields[0]).toMatchObject({ key: "documentation_number", requirement: "optional" });
    expect(
      await screen.findByRole("button", { name: /new vessel type/i }),
    ).toBeInTheDocument();
    expect(document.getElementById("vt-name")).toBeNull();
  });

  it("shows an inline field error on the offending custom field when create or edit returns 400", async () => {
    server.use(
      listHandler(),
      bySlugHandler(),
      http.post("*/api/v1/admin/vessel-types", () =>
        HttpResponse.json(
          { message: "Custom fields cannot collect Social Security numbers.", field: "field.0.label" },
          { status: 400 },
        )),
      http.put("*/api/v1/admin/vessel-types/:id", () =>
        HttpResponse.json(
          { message: "Custom fields cannot collect credit card numbers.", field: "field.1.label" },
          { status: 400 },
        )),
    );

    // Create mode: inline error renders under the offending field and focuses it.
    const { user, unmount } = renderWithProviders(<></>, {
      route: "/console/vessel-types",
      routes: detailRoutes,
    });
    await user.click(await screen.findByRole("button", { name: /new vessel type/i }));
    await user.type(document.getElementById("vt-name") as HTMLInputElement, "Dinghy");
    await user.click(screen.getByRole("button", { name: /add custom field/i }));
    const createInput = document.getElementById("vt-field-0-label") as HTMLInputElement;
    await user.type(createInput, "SSN");
    await user.click(screen.getByRole("button", { name: /create vessel type/i }));

    expect(await screen.findByText("Custom fields cannot collect Social Security numbers.")).toBeInTheDocument();
    expect(createInput).toHaveClass("border-red-400");
    expect(createInput).toHaveFocus();
    unmount();

    // Edit mode: inline error renders under the offending custom field row.
    const editRender = renderWithProviders(<></>, {
      route: "/console/vessel-types/powerboat",
      routes: detailRoutes,
    });
    await screen.findByRole("heading", { name: /edit vessel type/i });
    const editInput = document.getElementById("vt-field-1-label") as HTMLInputElement;
    await editRender.user.clear(editInput);
    await editRender.user.type(editInput, "Credit card");
    await editRender.user.tab();

    expect(await screen.findAllByText("Custom fields cannot collect credit card numbers.")).toHaveLength(2);
    expect(editInput).toHaveClass("border-red-400");
  });

  it("shows archived vessel types and restores with inline slug rename on conflict", async () => {
    let active = [powerboat, tallShip];
    let archived = [
      { ...tallShip, id: "vt-arch", name: "Old Tall Ship", removedAt: "2026-12-09T12:00:00Z" },
      { ...tallShip, id: "vt-clean", name: "Catamaran", slug: "catamaran", removedAt: "2026-12-09T11:00:00Z" },
    ];
    server.use(
      http.get("*/api/v1/admin/vessel-types", ({ request }) => {
        const url = new URL(request.url);
        return HttpResponse.json({
          types: url.searchParams.get("archived") === "true" ? archived : active,
          builtInFields: catalog.builtInFields,
        });
      }),
      http.post("*/api/v1/admin/vessel-types/:id/restore", async ({ params, request }) => {
        let body: { slug?: string } = {};
        try { body = (await request.json()) as { slug?: string }; } catch { body = {}; }
        const item = archived.find((v) => v.id === params.id);
        if (!item) return HttpResponse.json({ message: "Not found" }, { status: 404 });
        const nextSlug = body.slug ?? item.slug;
        if (active.some((v) => v.slug === nextSlug)) {
          return HttpResponse.json({ message: `An active vessel type already uses the link "${nextSlug}".`, field: "slug" }, { status: 400 });
        }
        const restored = { ...item, slug: nextSlug, removedAt: null };
        archived = archived.filter((v) => v.id !== item.id);
        active = [...active, restored];
        return HttpResponse.json(restored);
      }),
    );

    const { user } = renderWithProviders(<AdminVesselTypes />, { route: "/console/vessel-types" });
    expect(await screen.findByText("Tall ship")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Archived" }));
    const archList = await screen.findByRole("list", { name: "Archived vessel types" });
    expect(within(archList).getByText("Old Tall Ship")).toBeInTheDocument();

    const cleanRow = within(archList).getByText("Catamaran").closest("li")!;
    await user.click(within(cleanRow).getByRole("button", { name: "Restore" }));
    expect(await screen.findByText("Catamaran restored.")).toBeInTheDocument();

    const conflictRow = within(await screen.findByRole("list", { name: "Archived vessel types" })).getByText("Old Tall Ship").closest("li")!;
    await user.click(within(conflictRow).getByRole("button", { name: "Restore" }));
    const dialog = await screen.findByRole("dialog", { name: "Restore vessel type" });
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    const input = within(dialog).getByLabelText("New link / slug");
    await user.clear(input);
    await user.type(input, "old-tall-ship");
    await user.click(within(dialog).getByRole("button", { name: "Restore vessel type" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("Old Tall Ship restored.")).toBeInTheDocument();
    expect(await screen.findByText("No archived vessel types.")).toBeInTheDocument();
  });

  it("loads required_if_commercial, saves all InsuranceRequirement options, and shows inline field errors with Retry", async () => {
    const puts: Array<{ insuranceRequired?: string }> = [];
    let current = { ...powerboat };
    let failNext = false;
    server.use(
      listHandler(),
      bySlugHandler(),
      http.put("*/api/v1/admin/vessel-types/:id", async ({ request }) => {
        const body = (await request.json()) as { insuranceRequired?: string };
        puts.push(body);
        if (failNext) {
          failNext = false;
          return HttpResponse.json(
            { message: "Choose a valid insurance requirement.", field: "insuranceRequired" },
            { status: 400 },
          );
        }
        current = {
          ...current,
          insuranceRequired: body.insuranceRequired ?? current.insuranceRequired,
        };
        return HttpResponse.json(current, { status: 200 });
      }),
      http.post("*/api/v1/admin/vessel-types", () =>
        HttpResponse.json(
          { message: "Choose a valid insurance requirement.", field: "insuranceRequired" },
          { status: 400 },
        )),
    );

    const { user, unmount } = renderWithProviders(<></>, {
      route: "/console/vessel-types/powerboat",
      routes: detailRoutes,
    });
    await screen.findByRole("heading", { name: /edit vessel type/i });

    const select = document.getElementById("vt-insuranceRequired") as HTMLSelectElement;
    expect(Array.from(select.options).map((o) => [o.value, o.text])).toEqual([
      ["optional", "Optional"],
      ["required", "Required"],
      ["required_if_commercial", "Required when commercial"],
    ]);
    expect(select.value).toBe("required_if_commercial");

    await user.selectOptions(select, "optional");
    await waitFor(() => expect(puts).toHaveLength(1));
    expect(puts[0]?.insuranceRequired).toBe("optional");
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    await user.selectOptions(select, "required");
    await waitFor(() => expect(puts).toHaveLength(2));
    expect(puts[1]?.insuranceRequired).toBe("required");
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    failNext = true;
    await user.selectOptions(select, "required_if_commercial");
    await waitFor(() => expect(puts).toHaveLength(3));
    expect(puts[2]?.insuranceRequired).toBe("required_if_commercial");
    expect(await screen.findAllByText("Choose a valid insurance requirement.")).toHaveLength(2);
    expect(select).toHaveClass("border-red-400");

    await user.click(screen.getByRole("button", { name: /^retry$/i }));
    await waitFor(() => expect(puts).toHaveLength(4));
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    expect(select).not.toHaveClass("border-red-400");
    unmount();

    // Create mode: 400 ErrorResponse renders inline on #vt-insuranceRequired and focuses it.
    const createRender = renderWithProviders(<></>, {
      route: "/console/vessel-types",
      routes: detailRoutes,
    });
    await createRender.user.click(await screen.findByRole("button", { name: /new vessel type/i }));
    await createRender.user.type(document.getElementById("vt-name") as HTMLInputElement, "Barge");
    await createRender.user.click(screen.getByRole("button", { name: /create vessel type/i }));

    expect(await screen.findByText("Choose a valid insurance requirement.")).toBeInTheDocument();
    const createSelect = document.getElementById("vt-insuranceRequired") as HTMLSelectElement;
    expect(createSelect).toHaveClass("border-red-400");
    expect(createSelect).toHaveFocus();

    await createRender.user.selectOptions(createSelect, "required");
    expect(screen.queryByText("Choose a valid insurance requirement.")).toBeNull();
    expect(createSelect).not.toHaveClass("border-red-400");
  });
});
