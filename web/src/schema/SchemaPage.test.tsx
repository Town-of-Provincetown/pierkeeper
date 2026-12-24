import { describe, expect, it } from "vitest";
import { renderWithProviders, screen, within } from "../test/renderWithProviders";
import SchemaPage from "./SchemaPage";

const mount = async (route = "/console/schema") => {
  const view = renderWithProviders(<SchemaPage />, { route, path: "/console/schema" });
  await screen.findByRole("heading", { name: "Schema" });
  return view;
};

describe("Schema page", () => {
  it("shows each part, explains the one you select, and links to its pages", async () => {
    const { user } = await mount();
    expect(document.title).toContain("Schema");
    const drawing = screen.getByRole("group", { name: "Diagram of the parts of PierKeeper" });
    expect(within(drawing).getAllByRole("button")).toHaveLength(14);
    expect(screen.queryByRole("region", { name: "Thing" })).not.toBeInTheDocument();

    await user.click(within(drawing).getByRole("button", { name: /^Thing:/ }));
    const thing = screen.getByRole("region", { name: "Thing" });
    expect(within(thing).getByRole("link", { name: "Open Vessels" })).toHaveAttribute("href", expect.stringMatching(/\/console\/vessels$/));
    expect(within(thing).getByText(/vessels, tenant_vessel_registrations/)).toBeInTheDocument();
    expect(within(drawing).getByRole("button", { name: /^Thing:/ })).toHaveAttribute("aria-pressed", "true");

    // A connection opens the part at its other end.
    await user.click(within(thing).getByRole("button", { name: "Thing is owned by a Person" }));
    expect(within(screen.getByRole("region", { name: "Person" })).getByRole("button", { name: "Person owns a Thing" })).toBeInTheDocument();

    // The same box again closes the details.
    await user.click(within(drawing).getByRole("button", { name: /^Person:/ }));
    expect(screen.queryByRole("region", { name: "Person" })).not.toBeInTheDocument();
  });

  it("works from the keyboard", async () => {
    const { user } = await mount();
    within(screen.getByRole("group", { name: /Diagram/ })).getByRole("button", { name: /^Offering:/ }).focus();
    await user.keyboard("{Enter}");
    expect(screen.getByRole("region", { name: "Offering" })).toBeInTheDocument();
    await user.keyboard("a");
    await user.keyboard(" ");
    expect(screen.queryByRole("region", { name: "Offering" })).not.toBeInTheDocument();
  });

  it("opens the part named in the address, also in the list for a phone", async () => {
    const { user } = await mount("/console/schema?part=agreement");
    expect(screen.getByRole("region", { name: "Agreement" })).toBeInTheDocument();
    const list = screen.getByRole("list", { name: "Parts of PierKeeper" });
    const agreement = within(list).getByRole("button", { name: /^Agreement permits, sales/ });
    expect(agreement).toHaveAttribute("aria-expanded", "true");
    await user.click(within(list).getByRole("button", { name: /^Message questions/ }));
    expect(agreement).toHaveAttribute("aria-expanded", "false");
    expect(within(list).getByRole("button", { name: "Message is about a Request" })).toBeInTheDocument();
  });
});
