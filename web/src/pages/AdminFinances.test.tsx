import { describe, it, expect, vi } from "vitest";
import { http, HttpResponse } from "msw";
import AdminFinances from "./AdminFinances";
import { renderWithProviders, within, screen, waitFor } from "../test/renderWithProviders";
import { server } from "../test/server";
import { useAuth } from "../auth/AuthProvider";

function SessionActions() {
  const { logout, refresh } = useAuth();
  return <><button onClick={() => void logout()}>Sign out</button><button onClick={() => void refresh()}>Refresh identity</button></>;
}

const connectMocks = vi.hoisted(() => ({
  initialize: vi.fn((_options: { publishableKey: string; fetchClientSecret: () => Promise<string> }) => ({ logout: vi.fn(() => Promise.resolve()) })),
}));
vi.mock("@stripe/connect-js/pure", () => ({ loadConnectAndInitialize: connectMocks.initialize }));
vi.mock("@stripe/react-connect-js", () => ({
  ConnectComponentsProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  ConnectAccountOnboarding: ({ onExit }: { onExit: () => void }) => <button onClick={onExit}>Finish bank details</button>,
  ConnectNotificationBanner: () => <div>Stripe notifications</div>,
}));

const statusNotConnected = {
  configured: true,
  connected: false,
  readiness: "not_connected",
  canAcceptPayments: false,
  cardPaymentsStatus: "unknown",
  payoutsStatus: "unknown",
  bankPaymentsStatus: "unknown",
  bankMethodEnabled: false,
  canAcceptBankPayments: false,
  requirementsDue: 0,
  futureRequirementsDue: 0,
  closed: false,
};
const statusReady = {
  ...statusNotConnected,
  connected: true,
  readiness: "ready",
  canAcceptPayments: true,
  cardPaymentsStatus: "active",
  payoutsStatus: "active",
};
const defaultSettings = {
  convenienceFeeMode: "absorb",
  convenienceFeePercentBp: 290,
  convenienceFeeFixedCents: 30,
  convenienceFeeGlCodeId: null,
  convenienceFeeGlCode: null,
  achFeePercentBp: 80,
  achFeeFixedCents: 0,
  achFeeCapCents: 500,
  contributionCapCents: null,
};

const glList = [
  { id: "gl-1", code: "4000-MOORING", description: "Mooring fees", active: true, permitTypeCount: 1, usedByFee: false, chargeCount: 3 },
  { id: "gl-2", code: "4200-KAYAK", description: "", active: true, permitTypeCount: 0, usedByFee: false, chargeCount: 0 },
];

function useHandlers(overrides: {
  status?: object;
  settings?: object;
  codes?: object[];
  onConnect?: (body: Record<string, unknown> | null) => void;
  connectStatus?: number;
  onGLPost?: (body: { code: string; description?: string }) => void;
  onGLPut?: (id: string, body: Record<string, unknown>) => void;
  onSettingsPut?: (body: Record<string, unknown>) => void;
  onGLDelete?: (id: string) => void;
  glDeleteRefusal?: string;
  glPutRefusal?: string;
}) {
  server.use(
    http.get("*/api/v1/admin/finance/status", () => HttpResponse.json(overrides.status ?? statusNotConnected)),
    http.get("*/api/v1/admin/finance-settings", () => HttpResponse.json(overrides.settings ?? defaultSettings)),
    http.get("*/api/v1/admin/gl-codes", () => HttpResponse.json(overrides.codes ?? glList)),
    http.post("*/api/v1/admin/finance/connect", async ({ request }) => {
      let body: Record<string, unknown> | null = null;
      try { body = (await request.json()) as Record<string, unknown>; } catch { body = null; }
      overrides.onConnect?.(body);
      if (overrides.connectStatus) return new HttpResponse(null, { status: overrides.connectStatus });
      return HttpResponse.json({ clientSecret: "acct_1_secret_test", publishableKey: "pk_test_platform" });
    }),
    http.post("*/api/v1/admin/gl-codes", async ({ request }) => {
      const body = (await request.json()) as { code: string; description?: string };
      overrides.onGLPost?.(body);
      return HttpResponse.json({ id: "gl-new", code: body.code, description: body.description ?? "", active: true });
    }),
    http.put("*/api/v1/admin/gl-codes/:id", async ({ params, request }) => {
      const body = (await request.json()) as Record<string, unknown>;
      overrides.onGLPut?.(params.id as string, body);
      if (overrides.glPutRefusal) {
        return HttpResponse.json({ message: overrides.glPutRefusal, field: "active" }, { status: 409 });
      }
      const base = glList.find((g) => g.id === params.id) ?? glList[0];
      return HttpResponse.json({ ...base, ...body });
    }),
    http.delete("*/api/v1/admin/gl-codes/:id", ({ params }) => {
      overrides.onGLDelete?.(params.id as string);
      if (overrides.glDeleteRefusal) return HttpResponse.json({ message: overrides.glDeleteRefusal }, { status: 409 });
      return new HttpResponse(null, { status: 204 });
    }),
    http.put("*/api/v1/admin/finance-settings", async ({ request }) => {
      const body = (await request.json()) as Record<string, unknown>;
      overrides.onSettingsPut?.(body);
      return HttpResponse.json({ ...defaultSettings, ...body, convenienceFeeGlCode: "4300-CCFEE" });
    }),
  );
}

// Onboarding now requires the admin to type the municipality's Stripe email first.
async function startOnboarding(user: ReturnType<typeof renderWithProviders>["user"], email = "finance@town.gov") {
  await user.type(await screen.findByLabelText(/municipality's stripe email/i), email);
  await user.click(screen.getByRole("button", { name: /connect bank account/i }));
}

describe("AdminFinances", () => {
  it("renders the three sections with a Connect button when not yet connected", async () => {
    useHandlers({});
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    expect(await screen.findByRole("heading", { name: /online payments/i })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /gl codes/i })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /convenience fee/i })).toBeInTheDocument();

    // Registry rows render.
    expect(await screen.findByDisplayValue("Mooring fees")).toBeInTheDocument();
    expect(screen.getByText("4200-KAYAK")).toBeInTheDocument();

    // Not connected → the Connect CTA.
    expect(await screen.findByRole("button", { name: /connect bank account/i })).toBeInTheDocument();
  });

  it("embeds bank onboarding and refreshes status on completion", async () => {
    let connects = 0;
    useHandlers({ onConnect: () => connects++ });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    await startOnboarding(user);
    expect(await screen.findByRole("region", { name: "Bank account setup" })).toBeInTheDocument();
    expect(connects).toBe(1);
    // Connect.js starts in an effect one render after the region mounts: wait for it.
    await waitFor(() =>
      expect(connectMocks.initialize).toHaveBeenCalledWith(expect.objectContaining({ publishableKey: "pk_test_platform", fetchClientSecret: expect.any(Function) })),
    );
    const initializeCall = connectMocks.initialize.mock.calls.at(-1)!;
    expect(await initializeCall[0].fetchClientSecret()).toBe("acct_1_secret_test");
    expect(await initializeCall[0].fetchClientSecret()).toBe("acct_1_secret_test");
    expect(connects).toBe(2); // Connect.js can refresh a short-lived Account Session.
    await user.click(screen.getByRole("button", { name: "Finish bank details" }));
    expect(connectMocks.initialize.mock.results.at(-1)!.value.logout).not.toHaveBeenCalled();
    expect(await screen.findByRole("button", { name: /connect bank account/i })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Bank account setup" })).toBeNull();
  });

  it.each(["sign out", "session expiry"])("clears Stripe authentication after %s even when onboarding has closed", async (action) => {
    useHandlers({});
    server.use(http.post("*/api/v1/auth/logout", () => new HttpResponse(null, { status: 204 })));
    const { user } = renderWithProviders(<><AdminFinances /><SessionActions /></>, { route: "/console/finances" });
    await startOnboarding(user);
    expect(await screen.findByText(/Stripe may open a secure window/)).toBeInTheDocument();
    // Connect.js can start one render after the text: wait for it.
    await waitFor(() => expect(connectMocks.initialize).toHaveBeenCalled());
    const connect = connectMocks.initialize.mock.results.at(-1)!.value;
    // The button can come one render after the text: wait for it.
    await user.click(await screen.findByRole("button", { name: "Finish bank details" }));
    expect(connect.logout).not.toHaveBeenCalled();
    if (action === "session expiry") {
      server.use(http.get("*/api/v1/auth/me", () => new HttpResponse(null, { status: 401 })));
    }
    await user.click(screen.getByRole("button", { name: action === "sign out" ? "Sign out" : "Refresh identity" }));
    await waitFor(() => expect(connect.logout).toHaveBeenCalledOnce());
  });

  it("explains when a stale account-creation attempt needs support reconciliation", async () => {
    useHandlers({ connectStatus: 409 });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    await startOnboarding(user);
    expect(await screen.findByText(/may have created this account/i)).toBeInTheDocument();
  });

  it("never prefills the Stripe email, requires it, and sends the entered address", async () => {
    const bodies: (Record<string, unknown> | null)[] = [];
    useHandlers({ onConnect: (b) => bodies.push(b) });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    // Empty by design: this becomes the town's Stripe sign-in identity, so it is a
    // deliberate choice and is never defaulted from the signed-in admin.
    const field = await screen.findByLabelText(/municipality's stripe email/i);
    expect(field).toHaveValue("");

    // Submitting empty is refused client-side and never reaches the API.
    await user.click(screen.getByRole("button", { name: /connect bank account/i }));
    expect(await screen.findByText(/enter a valid email address/i)).toBeInTheDocument();
    expect(bodies).toHaveLength(0);

    // A malformed address is refused too.
    await user.type(field, "not-an-email");
    await user.click(screen.getByRole("button", { name: /connect bank account/i }));
    expect(bodies).toHaveLength(0);

    await user.clear(field);
    await user.type(field, "finance@provincetown.example.gov");
    await user.click(screen.getByRole("button", { name: /connect bank account/i }));
    expect(await screen.findByRole("region", { name: "Bank account setup" })).toBeInTheDocument();
    expect(bodies[0]).toEqual({ contactEmail: "finance@provincetown.example.gov" });
  });

  it("shows 'not configured' with no Connect button when the server has no Stripe keys", async () => {
    useHandlers({ status: { ...statusNotConnected, configured: false, readiness: "not_configured" } });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    expect(await screen.findByText(/aren't configured on the server/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /connect bank account/i })).toBeNull();
  });

  it("shows ready-to-accept-payments once charges are enabled", async () => {
    useHandlers({ status: statusReady });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByText(/ready to accept payments/i)).toBeInTheDocument();
  });

  it("keeps payments active while asking for information during a Stripe grace period", async () => {
    useHandlers({
      status: { ...statusReady, readiness: "action_required", requirementsDue: 2 },
    });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    expect(await screen.findByText(/payments are active, but stripe needs additional information/i)).toBeInTheDocument();
    expect(screen.getByText("Action needed")).toBeInTheDocument();
    // The one main action sits in the task box, named after the task.
    expect(screen.getByRole("button", { name: "Give Stripe the missing details" })).toBeInTheDocument();
  });

  it("names the button after a question from Stripe, and says what the question is", async () => {
    useHandlers({
      status: {
        ...statusReady,
        readiness: "action_required",
        requirementsDue: 1,
        requirements: [{ description: "inquiry.other_business_inquiry" }],
      },
    });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByText("Answer a question from Stripe")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Answer Stripe's question" })).toBeInTheDocument();
    expect(screen.queryByText(/Inquiry other business inquiry/i)).toBeNull();
  });

  it("offers no main action once nothing is due, and states each part of the setup", async () => {
    useHandlers({ status: statusReady });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    const setup = await screen.findByRole("list", { name: "Payment setup" });
    expect(within(setup).getByText("Card payments")).toBeInTheDocument();
    expect(within(setup).getByText("Payouts to the municipality's bank")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /missing details|stripe's question/i })).toBeNull();
    // The platform note is an operator's concern, not the municipality's.
    expect(screen.queryByText(/platform's stripe dashboard/i)).toBeNull();
  });

  it("offers a hosted flow for future requirements without disabling payments", async () => {
    useHandlers({ status: { ...statusReady, futureRequirementsDue: 1 } });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    expect(await screen.findByText(/will need additional information in the future/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /review future stripe requirements/i })).toBeInTheDocument();
  });

  it("explains when Stripe is reviewing information without asking for more", async () => {
    useHandlers({
      status: {
        ...statusReady,
        readiness: "pending",
        canAcceptPayments: false,
        cardPaymentsStatus: "pending",
        payoutsStatus: "pending",
      },
    });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    expect(await screen.findByText(/stripe is checking/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /resume|provide|missing details/i })).toBeNull();
  });

  it("adds a GL code via the inline add row", async () => {
    let posted: { code: string; description?: string } | null = null;
    useHandlers({ onGLPost: (b) => (posted = b) });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    await screen.findByText("4200-KAYAK");
    await user.type(screen.getByPlaceholderText(/new code/i), "4300-DOCK");
    await user.type(screen.getByPlaceholderText("Description (optional)"), "Dock fees");
    await user.click(screen.getByRole("button", { name: /^add$/i }));

    expect(await screen.findByText("GL code added.")).toBeInTheDocument();
    expect(posted).toEqual({ code: "4300-DOCK", description: "Dock fees" });
  });

  it("toggles a GL code inactive via PUT", async () => {
    const puts: [string, Record<string, unknown>][] = [];
    useHandlers({ onGLPut: (id, b) => puts.push([id, b]) });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    await screen.findByText("4200-KAYAK");
    const toggles = screen.getAllByRole("checkbox", { name: /active/i });
    await user.click(toggles[0]);
    await waitFor(() => expect(puts).toContainEqual(["gl-1", { active: false }]));
  });

  it("shows the server's reason when a GL code an active permit type uses cannot be deactivated", async () => {
    const reason = "Used by Kayak Rack. Give it another GL code first.";
    useHandlers({ glPutRefusal: reason });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    await screen.findByText("4200-KAYAK");
    await user.click(screen.getAllByRole("checkbox", { name: /active/i })[0]);
    expect(await screen.findByText(reason)).toBeInTheDocument();
    expect(screen.queryByText(/something went wrong/i)).toBeNull();
    // The reload shows the code still active.
    await waitFor(() => expect(screen.getAllByRole("checkbox", { name: /active/i })[0]).toBeChecked());
  });

  it("deletes a GL code that nothing uses, after a second click", async () => {
    const deleted: string[] = [];
    useHandlers({ onGLDelete: (id) => deleted.push(id) });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    await screen.findByText("4200-KAYAK");
    // A code in use says what uses it and offers no Delete.
    expect(screen.getByText("Used by 1 permit type · 3 charges")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete 4000-MOORING" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "Delete 4200-KAYAK" }));
    expect(deleted).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Delete 4200-KAYAK" }));
    expect(await screen.findByText("GL code 4200-KAYAK deleted.")).toBeInTheDocument();
    expect(deleted).toEqual(["gl-2"]);
  });

  it("shows the server's reason when a GL code cannot be deleted", async () => {
    const reason = "You cannot delete GL code 4200-KAYAK. It is in use by 1 charge. Deactivate it instead.";
    useHandlers({ glDeleteRefusal: reason });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    await screen.findByText("4200-KAYAK");
    await user.click(screen.getByRole("button", { name: "Delete 4200-KAYAK" }));
    await user.click(screen.getByRole("button", { name: "Delete 4200-KAYAK" }));
    expect(await screen.findByText(reason)).toBeInTheDocument();
  });

  it("saves a pass-through convenience fee with converted units as soon as a GL code is picked", async () => {
    const puts: Record<string, unknown>[] = [];
    useHandlers({ onSettingsPut: (b) => puts.push(b) });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    await screen.findByRole("heading", { name: /convenience fee/i });
    expect(screen.queryByRole("button", { name: /save convenience fee/i })).toBeNull();
    await user.click(screen.getByLabelText(/pass it through/i));
    expect(screen.getByText("Choose a GL code for the fee the payer covers.")).toBeInTheDocument();
    expect(puts).toHaveLength(0);

    // Percent + fixed prefill from the defaults (2.9% / $0.30); change them.
    const pct = screen.getByLabelText("Card fee percent");
    await user.clear(pct);
    await user.type(pct, "3");
    const fixed = screen.getByLabelText("Card fee fixed part");
    await user.clear(fixed);
    await user.type(fixed, "0.25");
    expect(puts).toHaveLength(0);

    // Pick the fee's GL code through the combobox (create a new one) -> saves immediately.
    await user.type(document.getElementById("fin-feeGlCode") as HTMLInputElement, "4300-CCFEE");
    await user.click(await screen.findByRole("button", { name: /create "4300-CCFEE"/i }));

    await waitFor(() => expect(puts).toHaveLength(1));
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();
    expect(puts[0]).toMatchObject({
      convenienceFeeMode: "pass_through",
      convenienceFeePercentBp: 300,
      convenienceFeeFixedCents: 25,
      convenienceFeeGlCodeId: "gl-new",
      achFeePercentBp: 80,
      achFeeFixedCents: 0,
      achFeeCapCents: 500,
    });
  });

  it("sends a blank cap as null and a cap of 0 as 0, with the bank fee", async () => {
    const puts: Record<string, unknown>[] = [];
    useHandlers({ onSettingsPut: (b) => puts.push(b) });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    await screen.findByRole("heading", { name: /convenience fee/i });
    // Absorb with no cap: the town covers every fee.
    const cap = screen.getByLabelText("Cover processing fees up to");
    expect(cap).toHaveValue("");
    expect(screen.getByText(/above the cap, the payer covers the rest/i)).toBeInTheDocument();

    // Change the bank fee and blur; the cap stays blank -> null.
    const bankCap = screen.getByLabelText("Bank fee cap");
    await user.clear(bankCap);
    await user.type(bankCap, "6");
    const bankPct = screen.getByLabelText("Bank fee percent");
    await user.clear(bankPct);
    await user.type(bankPct, "0.9");
    await user.tab();
    await waitFor(() =>
      expect(puts.at(-1)).toMatchObject({
        convenienceFeeMode: "absorb",
        achFeePercentBp: 90,
        achFeeFixedCents: 0,
        achFeeCapCents: 600,
        contributionCapCents: null,
        convenienceFeeGlCodeId: null,
      }),
    );

    // A cap of 0 (the town covers nothing) needs a fee GL code and is sent as 0, not null.
    const beforeCapZero = puts.length;
    await user.type(cap, "0");
    expect(puts).toHaveLength(beforeCapZero);
    await user.type(document.getElementById("fin-feeGlCode") as HTMLInputElement, "4300-CCFEE");
    await user.click(await screen.findByRole("button", { name: /create "4300-CCFEE"/i }));
    await waitFor(() => expect(puts).toHaveLength(beforeCapZero + 1));
    expect(puts.at(-1)).toMatchObject({ contributionCapCents: 0, convenienceFeeGlCodeId: "gl-new" });

    // A $10.00 cap is sent in cents on blur.
    await user.clear(cap);
    await user.type(cap, "10");
    await user.tab();
    await waitFor(() => expect(puts).toHaveLength(beforeCapZero + 2));
    expect(puts.at(-1)).toMatchObject({ contributionCapCents: 1000 });
  });

  it("loads a saved cap and bank fee into the form", async () => {
    useHandlers({
      settings: {
        ...defaultSettings,
        achFeePercentBp: 75,
        achFeeFixedCents: 10,
        achFeeCapCents: 400,
        contributionCapCents: 0,
        convenienceFeeGlCodeId: "gl-1",
        convenienceFeeGlCode: "4000-MOORING",
      },
    });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByLabelText("Cover processing fees up to")).toHaveValue("0.00");
    expect(screen.getByLabelText("Bank fee percent")).toHaveValue("0.75");
    expect(screen.getByLabelText("Bank fee fixed part")).toHaveValue("0.10");
    expect(screen.getByLabelText("Bank fee cap")).toHaveValue("4.00");
    expect(screen.queryByRole("button", { name: /save convenience fee/i })).toBeNull();
  });

  it("hides Stripe's notification banner during first-time onboarding", async () => {
    // Stripe renders nothing for a not-yet-onboarded account and logs a notice on every
    // query, so mounting it here is dead UI plus console noise.
    useHandlers({});
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    await startOnboarding(user);
    expect(await screen.findByRole("region", { name: "Bank account setup" })).toBeInTheDocument();
    expect(screen.queryByText("Stripe notifications")).toBeNull();
  });

  it("shows Stripe's notification banner when returning to a connected account", async () => {
    // Here the banner carries real notices — documents requested, a capability at risk —
    // that our own readiness summary doesn't spell out.
    useHandlers({ status: { ...statusNotConnected, connected: true, readiness: "action_required" } });
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    await user.click(await screen.findByRole("button", { name: "Give Stripe the missing details" }));
    expect(await screen.findByText("Stripe notifications")).toBeInTheDocument();
  });


  it("lets the administrator disconnect and start over after using the wrong email", async () => {
    // The contact email becomes the Stripe sign-in identity and cannot be changed, so
    // without this action the only repair is a manual change to the database.
    let disconnects = 0;
    const confirmSpy = vi.spyOn(window, "confirm").mockReturnValue(true);
    useHandlers({ status: { ...statusNotConnected, connected: true, readiness: "action_required" } });
    server.use(
      http.post("*/api/v1/admin/finance/disconnect", () => {
        disconnects++;
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    await user.click(await screen.findByRole("button", { name: /disconnect and start over/i }));
    await waitFor(() => expect(disconnects).toBe(1));
    // The warning must say the Stripe account is kept, not deleted.
    expect(confirmSpy.mock.calls[0][0]).toMatch(/not deleted/i);
    confirmSpy.mockRestore();
  });

  it("does not offer to disconnect before an account exists", async () => {
    useHandlers({});
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    await screen.findByRole("button", { name: /connect bank account/i });
    expect(screen.queryByRole("button", { name: /disconnect and start over/i })).toBeNull();
  });


  it("says what Stripe needs in plain words, not machine codes", async () => {
    // These are the codes a real municipality account returned.
    useHandlers({
      status: {
        ...statusNotConnected,
        connected: true,
        readiness: "action_required",
        requirementsDue: 8,
        requirements: [
          { description: "configuration.merchant.support.phone" },
          { description: "external_account" },
          { description: "identity.attestations.terms_of_service.account.date" },
          { description: "identity.attestations.terms_of_service.account.ip" },
          { description: "person.date_of_birth.day" },
          { description: "person.date_of_birth.month" },
          { description: "person.date_of_birth.year" },
          { description: "person.id_numbers.us_ssn_last_4", error: "The number could not be verified." },
        ],
      },
    });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    // Eight codes describe five tasks. A birth date is one thing, not three.
    expect(await screen.findByText(/stripe still needs 5 things/i)).toBeInTheDocument();
    expect(screen.getByText("Bank account details")).toBeInTheDocument();
    expect(screen.getByText("Date of birth for the account representative")).toBeInTheDocument();
    // Stripe's own reason is shown, because we cannot read inside its form.
    expect(screen.getByText("The number could not be verified.")).toBeInTheDocument();
    // No raw code reaches the page.
    expect(screen.queryByText(/person\.date_of_birth/)).toBeNull();
    expect(screen.queryByText(/configuration\.merchant/)).toBeNull();
  });

  it("shows no requirements section when Stripe reports none", async () => {
    useHandlers({ status: { ...statusNotConnected, connected: true, readiness: "ready" } });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    await screen.findByText(/ready to accept payments/i);
    expect(screen.queryByText(/what stripe still needs/i)).toBeNull();
  });


  it("says Stripe is checking, not that action is needed, while it processes", async () => {
    // The state a real onboarding lands in: card restricted, payouts pending, nothing due.
    useHandlers({
      status: {
        ...statusNotConnected,
        connected: true,
        readiness: "pending",
        cardPaymentsStatus: "restricted",
        payoutsStatus: "pending",
        requirementsDue: 0,
      },
    });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByText(/stripe is checking/i)).toBeInTheDocument();
    expect(screen.getByText(/nothing is needed from you/i)).toBeInTheDocument();
    // No button that leads to a form with nothing in it.
    expect(screen.queryByRole("button", { name: /review stripe setup/i })).toBeNull();
  });

  it("does not offer a form when Stripe restricts with nothing outstanding", async () => {
    useHandlers({
      status: {
        ...statusNotConnected,
        connected: true,
        readiness: "restricted",
        cardPaymentsStatus: "restricted",
        payoutsStatus: "restricted",
        requirementsDue: 0,
      },
    });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByText(/contact stripe support/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /continue stripe setup/i })).toBeNull();
  });


  it("lets the town collect while payouts are still being enabled, and says where the money is", async () => {
    // The state a real account lands in: Stripe enables card payments before payouts.
    useHandlers({
      status: {
        ...statusNotConnected,
        connected: true,
        readiness: "restricted",
        canAcceptPayments: true,
        cardPaymentsStatus: "active",
        payoutsStatus: "restricted",
        requirementsDue: 0,
      },
    });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    // Not an alarm: the collecting side works.
    expect(await screen.findByText(/card payments work/i)).toBeInTheDocument();
    // But the treasurer must not assume the takings are arriving at the bank.
    expect(screen.getByText(/not yet sending the money/i)).toBeInTheDocument();
    expect(screen.queryByText(/stripe has stopped card payments/i)).toBeNull();
  });


  it("debounces fee edits, blocks invalid numbers inline, and retries failed saves", async () => {
    const puts: Record<string, unknown>[] = [];
    let failNext = false;
    useHandlers({
      settings: {
        ...defaultSettings,
        convenienceFeeMode: "pass_through",
        convenienceFeeGlCodeId: "gl-1",
        convenienceFeeGlCode: "4000-MOORING",
      },
    });
    server.use(
      http.put("*/api/v1/admin/finance-settings", async ({ request }) => {
        const body = (await request.json()) as Record<string, unknown>;
        puts.push(body);
        if (failNext) return HttpResponse.json({ message: "Could not save fee settings." }, { status: 500 });
        return HttpResponse.json({ ...defaultSettings, ...body });
      }),
    );
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    const fixed = await screen.findByLabelText("Card fee fixed part");
    expect(screen.queryByRole("button", { name: /save convenience fee/i })).toBeNull();

    // Invalid value shows inline error and blocks PUT.
    await user.clear(fixed);
    await user.type(fixed, "-1");
    await user.tab();
    expect(screen.getByText("Enter a number that is 0 or more.")).toBeInTheDocument();
    expect(puts).toHaveLength(0);

    // Valid typing debounces and saves without blurring.
    await user.clear(fixed);
    await user.type(fixed, "0.45");
    expect(screen.getByText("Changes waiting to be saved")).toBeInTheDocument();
    await waitFor(() => expect(puts).toHaveLength(1), { timeout: 2000 });
    expect(puts[0]).toMatchObject({ convenienceFeeFixedCents: 45 });
    expect(await screen.findByText("Saved ✓")).toBeInTheDocument();

    // Failed save shows error and Retry button.
    failNext = true;
    const pct = screen.getByLabelText("Card fee percent");
    await user.clear(pct);
    await user.type(pct, "3.2");
    await user.tab();
    expect(await screen.findByText("Could not save fee settings.")).toBeInTheDocument();

    failNext = false;
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.getByText("Saved ✓")).toBeInTheDocument());
    expect(puts).toHaveLength(3);
  });

  it("offers Enable bank payments when bank payments are not requested, and shows the result", async () => {
    let posted = 0;
    useHandlers({ status: statusReady });
    server.use(
      http.post("*/api/v1/admin/finance/bank-payments", () => {
        posted++;
        return HttpResponse.json({ ...statusReady, bankPaymentsStatus: "pending" });
      }),
    );
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    expect(await screen.findByText(/bank payments \(ach\)/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /enable bank payments/i }));

    await waitFor(() => expect(posted).toBe(1));
    expect(await screen.findByText(/stripe is reviewing bank payments/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /enable bank payments/i })).toBeNull();
    // Card readiness is unchanged by the bank request.
    expect(screen.getByText(/ready to accept payments/i)).toBeInTheDocument();
  });

  it("says customers can pay by bank when the capability is active and the method is on", async () => {
    useHandlers({ status: { ...statusReady, bankPaymentsStatus: "active", bankMethodEnabled: true, canAcceptBankPayments: true } });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByText(/customers can pay by bank/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /enable bank payments/i })).toBeNull();
  });

  it("says bank payments are turned off in Stripe settings, and Enable bank payments turns them on", async () => {
    let posted = 0;
    useHandlers({ status: { ...statusReady, bankPaymentsStatus: "active", bankMethodEnabled: false, canAcceptBankPayments: false } });
    server.use(
      http.post("*/api/v1/admin/finance/bank-payments", () => {
        posted++;
        return HttpResponse.json({ ...statusReady, bankPaymentsStatus: "active", bankMethodEnabled: true, canAcceptBankPayments: true });
      }),
    );
    const { user } = renderWithProviders(<AdminFinances />, { route: "/console/finances" });

    expect(await screen.findByText(/approved, but they are turned off in the municipality's stripe settings/i)).toBeInTheDocument();
    expect(screen.queryByText(/customers can pay by bank ✓/i)).toBeNull();
    await user.click(screen.getByRole("button", { name: /enable bank payments/i }));

    await waitFor(() => expect(posted).toBe(1));
    expect(await screen.findByText(/customers can pay by bank ✓/i)).toBeInTheDocument();
    expect(screen.queryByText(/turned off in the municipality's stripe settings/i)).toBeNull();
    expect(screen.queryByRole("button", { name: /enable bank payments/i })).toBeNull();
  });

  it("says Stripe is reviewing bank payments while the capability is pending", async () => {
    useHandlers({ status: { ...statusReady, bankPaymentsStatus: "pending" } });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByText(/stripe is reviewing bank payments/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /enable bank payments/i })).toBeNull();
  });

  it("says Stripe needs more information when bank payments are restricted", async () => {
    useHandlers({ status: { ...statusReady, bankPaymentsStatus: "restricted" } });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByText(/stripe needs more information before customers can pay by bank/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /enable bank payments/i })).toBeNull();
  });

  it("does not offer bank payments before an account exists", async () => {
    useHandlers({ status: statusNotConnected });
    renderWithProviders(<AdminFinances />, { route: "/console/finances" });
    expect(await screen.findByRole("button", { name: /connect/i })).toBeInTheDocument();
    expect(screen.queryByText(/bank payments \(ach\)/i)).toBeNull();
  });

});
