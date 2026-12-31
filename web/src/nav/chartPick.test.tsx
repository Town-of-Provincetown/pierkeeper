import { useState } from "react";
import { act } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { Route, Routes } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("maplibre-gl", async () => (await import("../test/maplibreMock")).maplibreModule);

import { EditEntryDialog } from "../activity/EntryDialogs";
import { StaffEntry } from "../activity/StaffEntry";
import { LogEntryComposer } from "../incidents/LogEntryComposer";
import type { LogEntry } from "../incidents/types";
import { resetRegionCache } from "../map/useRegionTowns";
import { mapMock } from "../test/maplibreMock";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { AppLayout } from "./AppLayout";

const ENTRY: LogEntry = {
  id: "00000000-0000-0000-0000-000000000001", entryType: "patrol", occurredAt: "2026-12-01T12:00:00Z", recordedAt: "2026-12-01T12:00:00Z",
  note: "Checked the buoy.", locationText: "Channel marker 4", locationLat: 42.05, locationLng: -70.18, authorName: "Deputy Dana",
  subjects: [], attachments: [], incidents: [], createdAt: "2026-12-01T12:00:00Z", updatedAt: "2026-12-01T12:00:00Z",
};

function Page() {
  const [editing, setEditing] = useState(false);
  return (
    <main>
      <LogEntryComposer onCreated={() => {}} />
      <ul><StaffEntry rowId={1} entry={ENTRY} author="Deputy Dana" onEdit={() => setEditing(true)} /></ul>
      {editing && <EditEntryDialog entry={ENTRY} onClose={() => setEditing(false)} onChanged={() => {}} />}
    </main>
  );
}

async function mount() {
  renderWithProviders(<Routes><Route element={<AppLayout />}><Route path="/console/activity" element={<Page />} /></Route></Routes>, { route: "/console/activity" });
  await waitFor(() => expect(mapMock.maps.length).toBeGreaterThan(0));
  const click = (lng: number, lat: number, hits: unknown[] = []) => {
    mapMock.last().queryRenderedFeatures = (() => hits) as never;
    act(() => mapMock.last().fire("click", { point: { x: 40, y: 40 }, lngLat: { lng, lat } }));
  };
  return { click, panel: () => document.querySelector("[data-console-panel]")!, pin: () => mapMock.markers.filter((m) => m.onMap).at(-1) };
}

describe("The place of a log entry on Chart", () => {
  let created: Record<string, unknown>[] = [];
  let patched: Record<string, unknown>[] = [];
  beforeEach(() => {
    created = [];
    patched = [];
    mapMock.reset();
    resetRegionCache();
    server.use(
      http.get("*/api/v1/map", () => HttpResponse.json({
        settings: { depthUnit: "ft" },
        moorings: { type: "FeatureCollection", features: [{ type: "Feature", geometry: { type: "Point", coordinates: [-70.19, 42.04] }, properties: { id: "m-114", label: "M-114", status: "available" } }] },
      })),
      http.post("*/api/v1/admin/log-entries", async ({ request }) => {
        created.push((await request.json()) as Record<string, unknown>);
        return HttpResponse.json(ENTRY, { status: 201 });
      }),
      http.patch("*/api/v1/admin/log-entries/:id", async ({ request }) => {
        patched.push((await request.json()) as Record<string, unknown>);
        return HttpResponse.json(ENTRY);
      }),
    );
  });

  it("leaves the Console as it is, focuses Chart, and takes the point", async () => {
    const user = userEvent.setup();
    const { click, panel, pin } = await mount();
    const note = await screen.findByRole("textbox", { name: "Note" });
    await user.type(note, "Oil on the water");
    expect(document.querySelector("[data-pin-add]")).not.toBeNull();
    await user.click(screen.getByRole("button", { name: "Add a pin on Chart" }));
    const bar = screen.getByRole("region", { name: "Place of the log entry" });
    expect(panel()).toHaveAttribute("data-console-panel-position", "half");
    expect(note).toBeVisible();
    expect(within(bar).getByRole("button", { name: "Use this place" })).toBeDisabled();

    click(-70.185, 42.045);
    expect(bar).toHaveTextContent("42.04500");
    expect(pin()?.lngLat).toEqual({ lng: -70.185, lat: 42.045 });
    click(-70.186, 42.046);
    await user.click(within(bar).getByRole("button", { name: "Use this place" }));

    expect(panel()).toHaveAttribute("data-console-panel-position", "half");
    expect(note).toHaveValue("Oil on the water");
    expect(screen.getByRole("textbox", { name: "Place" })).toHaveValue("");
    await waitFor(() => expect(screen.getByRole("button", { name: "Move the pin on Chart" })).toHaveFocus());
    expect(document.querySelector("[data-pin-add]")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Log it" }));
    await waitFor(() => expect(created).toHaveLength(1));
    expect(created[0]).toMatchObject({ note: "Oil on the water", locationLat: 42.046, locationLng: -70.186 });
  });

  it("moves a Full Console to Left side with the form in view, and back after the choice", async () => {
    const user = userEvent.setup();
    const { click, panel } = await mount();
    const move = async (name: string) => user.click(within(screen.getByRole("group", { name: "Console position" })).getByRole("button", { name }));
    await move("Full down");
    const note = await screen.findByRole("textbox", { name: "Note" });
    await user.type(note, "Oil");
    await user.click(screen.getByRole("button", { name: "Add a pin on Chart" }));
    expect(panel()).toHaveAttribute("data-console-panel-position", "left");
    expect(note).toBeVisible();
    click(-70.185, 42.045);
    await user.click(screen.getByRole("button", { name: "Use this place" }));
    expect(panel()).toHaveAttribute("data-console-panel-position", "full");
    expect(note).toHaveValue("Oil");

    // A person who moves the Console during the choice keeps their own position.
    await user.click(screen.getByRole("button", { name: "Move the pin on Chart" }));
    await move("Half down");
    await user.click(within(screen.getByRole("region", { name: "Place of the log entry" })).getByRole("button", { name: "Cancel" }));
    expect(panel()).toHaveAttribute("data-console-panel-position", "half");
  });

  it("takes the place of the pin when the person logs the entry during the choice", async () => {
    const user = userEvent.setup();
    const { click } = await mount();
    await user.type(await screen.findByRole("textbox", { name: "Note" }), "Oil");
    await user.click(screen.getByRole("button", { name: "Add a pin on Chart" }));
    click(-70.185, 42.045);
    await user.click(screen.getByRole("button", { name: "Log it" }));
    await waitFor(() => expect(created).toHaveLength(1));
    expect(created[0]).toMatchObject({ locationLat: 42.045, locationLng: -70.185 });
    await waitFor(() => expect(screen.getByRole("textbox", { name: "Note" })).toHaveValue(""));
    expect(screen.queryByRole("region", { name: "Place of the log entry" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("textbox", { name: "Note" }));
    expect(screen.getByRole("button", { name: "Add a pin on Chart" })).toBeInTheDocument();
  });

  it("takes the point and the name of a mooring, and Escape cancels only the choice", async () => {
    const user = userEvent.setup();
    const { click, panel } = await mount();
    // The box stays open with no note, although each click on Chart is a click outside it.
    await user.click(await screen.findByRole("textbox", { name: "Note" }));
    await user.click(screen.getByRole("button", { name: "Add a pin on Chart" }));
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("region", { name: "Place of the log entry" })).not.toBeInTheDocument();
    expect(panel()).toHaveAttribute("data-console-panel-position", "half");

    await user.click(screen.getByRole("button", { name: "Add a pin on Chart" }));
    const layer = [...mapMock.last().layers.keys()].find((id) => id.endsWith("moorings-pt"))!;
    click(-70.1901, 42.0401, [{ layer: { id: layer }, properties: { id: "m-114", status: "available" }, geometry: { type: "Point", coordinates: [-70.19, 42.04] } }]);
    await user.click(screen.getByRole("button", { name: "Use this place" }));
    expect(screen.getByRole("textbox", { name: "Place" })).toHaveValue("Mooring M-114");
    expect(screen.getByRole("button", { name: "Move the pin on Chart" })).toHaveAttribute("title", expect.stringContaining("42.04000"));
    await user.click(screen.getByRole("button", { name: "Remove the pin on Chart" }));
    expect(screen.getByRole("button", { name: "Add a pin on Chart" })).toBeInTheDocument();
  });

  it("shows a saved place on Chart, and changes it from the dialog", async () => {
    const user = userEvent.setup();
    const { click, pin } = await mount();
    await user.click(await screen.findByRole("button", { name: "Channel marker 4" }));
    const shown = screen.getByRole("region", { name: "Channel marker 4" });
    expect(pin()?.lngLat).toEqual({ lng: -70.18, lat: 42.05 });
    click(-70.1, 42.1); // looking only
    expect(pin()?.lngLat).toEqual({ lng: -70.18, lat: 42.05 });
    await user.click(within(shown).getByRole("button", { name: "Back" }));

    await user.click(screen.getByRole("button", { name: /Edit details and links/ }));
    const dialog = screen.getByRole("dialog", { name: "Edit details and links" });
    await user.click(within(dialog).getByRole("button", { name: "Move the pin on Chart" }));
    expect(dialog).not.toBeVisible();
    click(-70.2, 42.06);
    await user.click(screen.getByRole("button", { name: "Use this place" }));
    expect(dialog).toBeVisible();
    await waitFor(() => expect(patched.at(-1)).toMatchObject({ locationText: "Channel marker 4", locationLat: 42.06, locationLng: -70.2 }));
    await user.click(within(dialog).getByRole("button", { name: "Remove the pin on Chart" }));
    await waitFor(() => expect(patched.at(-1)).toMatchObject({ clearLocationCoords: true }));
  });

  it.each([["Left side", "left"], ["Right side", "right"]])("works beside the record that Chart shows in %s", async (name, position) => {
    const user = userEvent.setup();
    server.use(http.get("*/api/v1/map", () => HttpResponse.json({
      settings: { depthUnit: "ft" },
      patons: { type: "FeatureCollection", features: [{ type: "Feature", geometry: { type: "Point", coordinates: [-70.3, 42.1] }, properties: { id: "p-1", aidName: "Harbor buoy 1", latestStatus: "on_station" } }] },
    })));
    renderWithProviders(<Routes><Route element={<AppLayout />}><Route path="/console/patons/:id" element={<Page />} /></Route></Routes>, { route: "/console/patons/p-1" });
    await waitFor(() => expect(mapMock.last().fitted?.bounds).toEqual([[-70.3, 42.1], [-70.3, 42.1]]));
    await user.click(within(screen.getByRole("group", { name: "Console position" })).getByRole("button", { name }));
    const note = await screen.findByRole("textbox", { name: "Note" });
    await user.type(note, "Oil");
    await user.click(screen.getByRole("button", { name: "Add a pin on Chart" }));
    // A click on the mark of the record places the pin. It does not open the record.
    mapMock.last().queryRenderedFeatures = (() => [{ layer: { id: "console-records-icon" }, properties: { id: "p-1" } }]) as never;
    act(() => mapMock.last().fire("click", { point: { x: 40, y: 40 }, lngLat: { lng: -70.185, lat: 42.045 } }));
    await user.click(screen.getByRole("button", { name: "Use this place" }));

    // Chart goes to the saved pin, and stays there after the choice.
    await user.click(screen.getByRole("button", { name: "Move the pin on Chart" }));
    await waitFor(() => expect(mapMock.last().fitted?.bounds).toEqual([[-70.185, 42.045], [-70.185, 42.045]]));
    await user.click(screen.getByRole("button", { name: "Use this place" }));
    expect(mapMock.last().fitted?.bounds).toEqual([[-70.185, 42.045], [-70.185, 42.045]]);
    expect(document.querySelector("[data-console-panel]")).toHaveAttribute("data-console-panel-position", position);
    expect(note).toBeVisible();
    expect(note).toHaveValue("Oil");
  });
});
