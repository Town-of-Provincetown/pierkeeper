import { describe, it, expect, vi } from "vitest";
import { CustomerSearch } from "./CustomerPicker";
import { renderWithProviders, screen } from "../test/renderWithProviders";

const jane = { id: "u-jane", email: "jane@x.test", displayName: "Jane Doe", role: "user", status: "active", emailVerified: true, canInvite: false };
const ice = { id: "u-ice", email: "", phone: "+15085550142", displayName: "Ice Buyer", role: "user", status: "active", emailVerified: false, canInvite: false };
const nameless = { id: "u-nn", email: "", phone: "+15085550199", displayName: "", role: "user", status: "active", emailVerified: false, canInvite: false };
const users = [jane, ice, nameless];

function mount(onNew?: (v: { email?: string; phone?: string }) => void) {
  const onPick = vi.fn();
  const r = renderWithProviders(<CustomerSearch users={users} brand="#123456" onPick={onPick} onNew={onNew} />, { route: "/x", path: "/x" });
  return { ...r, onPick };
}

describe("CustomerSearch with phones", () => {
  it.each(["5085550142", "508-555-0142", "(508) 555-0142", "(508) 5550"])("finds a person by the phone %s", async (typed) => {
    const { user } = mount();
    await user.type(await screen.findByLabelText("Search customers"), typed);
    const opt = await screen.findByRole("option", { name: /Ice Buyer/ });
    expect(opt).toHaveTextContent("(508) 555-0142");
    expect(screen.queryByRole("option", { name: /Jane Doe/ })).toBeNull();
  });

  it("still finds a person by name and shows a phone as the label of a nameless person", async () => {
    const { user, onPick } = mount();
    await user.type(await screen.findByLabelText("Search customers"), "jane");
    await user.click(await screen.findByRole("option", { name: /Jane Doe/ }));
    expect(onPick).toHaveBeenCalledWith(jane);
    await user.type(await screen.findByLabelText("Search customers"), "5085550199");
    expect(await screen.findByRole("option", { name: /\(508\) 555-0199/ })).toBeInTheDocument();
  });

  it("two digits are not a phone search", async () => {
    const { user } = mount();
    await user.type(await screen.findByLabelText("Search customers"), "50");
    expect(screen.queryByRole("option")).toBeNull();
  });

  it("offers a new customer from a typed phone or a typed email", async () => {
    const onNew = vi.fn();
    const { user } = mount(onNew);
    const box = await screen.findByLabelText("Search customers");
    await user.type(box, "617-555-0100");
    await user.click(await screen.findByRole("button", { name: "+ New customer: 617-555-0100" }));
    expect(onNew).toHaveBeenLastCalledWith({ phone: "617-555-0100" });
    await user.type(box, "new@x.test");
    await user.click(await screen.findByRole("button", { name: "+ New customer: new@x.test" }));
    expect(onNew).toHaveBeenLastCalledWith({ email: "new@x.test" });
    await user.type(box, "Somebody");
    await user.click(await screen.findByRole("button", { name: "+ New customer" }));
    expect(onNew).toHaveBeenLastCalledWith({});
  });
});
