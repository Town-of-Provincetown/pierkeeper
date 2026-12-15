import { screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { describe, expect, it, vi } from "vitest";
import { server } from "../test/server";
import { renderWithProviders } from "../test/renderWithProviders";
import { PermitVesselsPanel } from "./PermitVesselsPanel";
import type { components } from "@harbor/core";

type PermitView = components["schemas"]["PermitView"];

const baseView: PermitView = {
  phase: "granted",
  permitId: "p-1",
  permitTypeName: "Mooring",
  permitNumber: "M-1",
  status: "active",
  location: { kind: "mooring", label: "M-1", point: "" },
  fieldValues: {},
  charges: [],
  balanceCents: 0,
  effectiveMaxLoaFt: 25,
  vessels: [
    {
      id: "link-1",
      permitId: "p-1",
      vesselId: "v-1",
      vesselName: "Skiff 25",
      vesselType: "Skiff",
      vesselLoaFt: 25,
      status: "approved",
      isPrimary: true,
      reviewNote: "",
      createdAt: "2026-12-01T00:00:00Z",
    },
    {
      id: "link-2",
      permitId: "p-1",
      vesselId: "v-2",
      vesselName: "Cruiser 40",
      vesselType: "Powerboat",
      vesselLoaFt: 40,
      status: "pending_approval",
      isPrimary: false,
      reviewNote: "",
      createdAt: "2026-12-02T00:00:00Z",
    },
  ],
};

describe("PermitVesselsPanel", () => {
  it("lets a customer request adding a vessel without showing Admin actions", async () => {
    const requested: Array<Record<string, unknown>> = [];
    const onChanged = vi.fn();
    server.use(
      http.get("*/api/v1/vessels/mine", () =>
        HttpResponse.json([
          { id: "v-1", name: "Skiff 25", lengthFt: 25 },
          { id: "v-3", name: "Dinghy 16", lengthFt: 16 },
        ]),
      ),
      http.post("*/api/v1/permits/p-1/vessels", async ({ request }) => {
        requested.push((await request.json()) as Record<string, unknown>);
        return HttpResponse.json({ id: "link-3", status: "pending_approval" });
      }),
    );

    const { user } = renderWithProviders(
      <PermitVesselsPanel view={baseView} asAdmin={false} viewerIsHolder brand="#0ea5e9" onChanged={onChanged} />,
    );

    expect(await screen.findByText(/Largest approved LOA:/i)).toHaveTextContent("25 ft");
    expect(screen.getByText("Pending approval")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();

    const select = await screen.findByLabelText("Add vessel to permit");
    await waitFor(() => expect(screen.getByRole("option", { name: "Dinghy 16 (16 ft)" })).toBeInTheDocument());
    await user.selectOptions(select, "v-3");
    await user.click(screen.getByRole("button", { name: "Request vessel" }));

    await waitFor(() => expect(requested).toEqual([{ vesselId: "v-3" }]));
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("lets Admin approve, reject, and remove vessels and shows spatial errors inline", async () => {
    const onChanged = vi.fn();
    const calls: string[] = [];
    let failApprove = true;
    server.use(
      http.get("*/api/v1/admin/vessels", () => HttpResponse.json([])),
      http.post("*/api/v1/admin/permits/p-1/vessels/link-2/approve", () => {
        calls.push("approve");
        if (failApprove) {
          return HttpResponse.json({ message: "Too close to neighbor mooring.", field: "vesselId" }, { status: 400 });
        }
        return HttpResponse.json({ id: "link-2", status: "approved" });
      }),
      http.post("*/api/v1/admin/permits/p-1/vessels/link-2/reject", () => {
        calls.push("reject");
        return HttpResponse.json({ id: "link-2", status: "rejected" });
      }),
      http.delete("*/api/v1/admin/permits/p-1/vessels/link-1", () => {
        calls.push("remove");
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(
      <PermitVesselsPanel view={baseView} asAdmin viewerIsHolder={false} brand="#0ea5e9" onChanged={onChanged} />,
    );

    await user.click(await screen.findByRole("button", { name: "Approve" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Too close to neighbor mooring.");

    failApprove = false;
    await user.click(await screen.findByRole("button", { name: "Approve" }));
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1));

    await user.click(screen.getByRole("button", { name: "Reject" }));
    await user.click(screen.getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(calls).toEqual(["approve", "approve", "reject", "remove"]));
  });
});
