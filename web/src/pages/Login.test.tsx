import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import userEvent from "@testing-library/user-event";
import Login from "./Login";
import Register from "./Register";
import { renderWithProviders, screen, waitFor } from "../test/renderWithProviders";
import { defaultMe } from "../test/server";
import { useAuth } from "../auth/AuthProvider";
import { server } from "../test/server";
import { stubLocation } from "../test/stubLocation";

const API = "*/api/v1";

// GET /auth/memberships, for the landing by role (auth/landing.ts).
function memberships(body: { municipalities: { tenantId: string; slug: string; name: string; role: "admin" | "user"; hasActivity: boolean }[]; isPlatformAdmin: boolean }) {
  return http.get(`${API}/auth/memberships`, () => HttpResponse.json({ identity: { displayName: "Bo", email: "bo@x.test" }, ...body }));
}

function mountLogin(initial: string) {
  // 200 with a JSON body — the openapi-fetch client parses the response, so a null body throws.
  server.use(http.post(`${API}/auth/login`, () => HttpResponse.json({})));
  return renderWithProviders(<></>, {
    route: initial,
    routes: [
      { path: "/login", element: <Login /> },
      { path: "/permits/:key", element: <div>PERMIT PAGE</div> },
      { path: "/", element: <div>HOME PAGE</div> },
    ],
  });
}

async function signIn() {
  // Providers render null until /tenant + /auth/me resolve — wait for the form first.
  await userEvent.type(await screen.findByLabelText(/email/i), "bo@x.test");
  await userEvent.type(screen.getByLabelText(/password/i), "supersecret12");
  await userEvent.click(screen.getByRole("button", { name: /sign in/i }));
}

describe("Login post-sign-in redirect", () => {
  it("returns the user to ?next= after signing in (e.g. an email deep link)", async () => {
    mountLogin("/login?next=%2Fpermits%2FPV-1");
    await signIn();
    await waitFor(() => expect(screen.getByText("PERMIT PAGE")).toBeInTheDocument());
  });

  it("goes to the map at / when there is no next and the person has no town", async () => {
    server.use(memberships({ municipalities: [], isPlatformAdmin: false }));
    mountLogin("/login");
    await signIn();
    await waitFor(() => expect(screen.getByText("HOME PAGE")).toBeInTheDocument());
  });

  it("goes to / when there is no next and the memberships cannot be read", async () => {
    server.use(http.get(`${API}/auth/memberships`, () => new HttpResponse(null, { status: 500 })));
    mountLogin("/login");
    await signIn();
    await waitFor(() => expect(screen.getByText("HOME PAGE")).toBeInTheDocument());
  });

  it("ignores an unsafe (protocol-relative) next and goes home", async () => {
    mountLogin("/login?next=%2F%2Fevil.com");
    await signIn();
    await waitFor(() => expect(screen.getByText("HOME PAGE")).toBeInTheDocument());
  });
});

// A `next` that names a town is outside the root router, so the page moves with switchContext.
// These tests have no ContextShell, so switchContext falls back to a document load. jsdom does
// not navigate, so these tests capture window.location.assign. The move without a load is in
// tenant/ContextShell.moves.test.tsx.
function stubAssign() {
  return stubLocation().assign;
}

describe("Login hands over to a town", () => {
  it("makes a document load to a next that names a town", async () => {
    const assign = stubAssign();
    mountLogin("/login?next=%2Fprovincetown%2Fconsole");
    await signIn();
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/provincetown/console"));
  });

  it("navigates in the router to a root next", async () => {
    const assign = stubAssign();
    server.use(http.post(`${API}/auth/login`, () => HttpResponse.json({})));
    renderWithProviders(<></>, {
      route: "/login?next=%2Fconsole%2Fauthorities",
      routes: [
        { path: "/login", element: <Login /> },
        { path: "/console/authorities", element: <div>AUTHORITIES PAGE</div> },
      ],
    });
    await signIn();
    expect(await screen.findByText("AUTHORITIES PAGE")).toBeInTheDocument();
    expect(assign).not.toHaveBeenCalled();
  });
});

// Without ?next=, the person lands by role. This is the ONLY place the landing applies: "/" never
// redirects anyone.
describe("Login lands by role when the link names no page", () => {
  it("sends a super admin to the platform console", async () => {
    server.use(memberships({ municipalities: [], isPlatformAdmin: true }));
    server.use(http.post(`${API}/auth/login`, () => HttpResponse.json({})));
    renderWithProviders(<></>, {
      route: "/login",
      routes: [
        { path: "/login", element: <Login /> },
        { path: "/console/authorities", element: <div>AUTHORITIES PAGE</div> },
        { path: "/", element: <div>HOME PAGE</div> },
      ],
    });
    await signIn();
    expect(await screen.findByText("AUTHORITIES PAGE")).toBeInTheDocument();
  });

  it("sends a person with activity in one town to that town with a document load", async () => {
    const assign = stubLocation().assign;
    server.use(memberships({ municipalities: [{ tenantId: "t1", slug: "provincetown", name: "Provincetown", role: "user", hasActivity: true }], isPlatformAdmin: false }));
    mountLogin("/login");
    await signIn();
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/provincetown"));
  });

  it("keeps an explicit next, also for a super admin", async () => {
    let asked = 0;
    server.use(http.get(`${API}/auth/memberships`, () => { asked++; return HttpResponse.json({ identity: { displayName: "Bo", email: "bo@x.test" }, municipalities: [], isPlatformAdmin: true }); }));
    mountLogin("/login?next=%2Fpermits%2FPV-1");
    await signIn();
    await waitFor(() => expect(screen.getByText("PERMIT PAGE")).toBeInTheDocument());
    expect(asked).toBe(0);
  });

  it("lands by role after the test sign-in too", async () => {
    server.use(
      memberships({ municipalities: [], isPlatformAdmin: true }),
      http.get(`${API}/auth/test-login`, () => HttpResponse.json({ enabled: true, unlocked: true })),
      http.get(`${API}/auth/test-login/users`, () => HttpResponse.json(testUsers)),
      http.post(`${API}/auth/test-login/select`, () => HttpResponse.json(defaultMe)),
    );
    renderWithProviders(<></>, {
      route: "/login",
      routes: [
        { path: "/login", element: <Login /> },
        { path: "/console/authorities", element: <div>AUTHORITIES PAGE</div> },
        { path: "/", element: <div>HOME PAGE</div> },
      ],
    });
    await userEvent.click(await screen.findByRole("button", { name: "Sign in as Platform reviewer (platform@example.test)" }));
    expect(await screen.findByText("AUTHORITIES PAGE")).toBeInTheDocument();
  });
});

describe("Register navigation", () => {
  it("preserves ?next= on the footer sign-in link", async () => {
    renderWithProviders(<></>, {
      route: "/register?next=%2Finvoices%2Finv-9",
      routes: [{ path: "/register", element: <Register /> }],
    });

    expect(await screen.findByRole("link", { name: /^sign in$/i })).toHaveAttribute(
      "href",
      "/login?next=%2Finvoices%2Finv-9",
    );
  });
});


const testUsers = [
  { identityId: "00000000-0000-0000-0000-000000000011", email: "member@example.test", displayName: "Same name", group: "person" },
  { identityId: "00000000-0000-0000-0000-000000000012", email: "admin@example.test", displayName: "Same name", group: "admin" },
  { identityId: "00000000-0000-0000-0000-000000000013", email: "platform@example.test", displayName: "Platform reviewer", group: "platformAdmin" },
];

function IdentityPage() {
  const { me } = useAuth();
  return <div>Signed in: {me?.email}</div>;
}

function mountPicker(unlocked = true, next = "/permits/PV-1") {
  server.use(
    http.get(`${API}/auth/test-login`, () => HttpResponse.json({ enabled: true, unlocked })),
    http.get(`${API}/auth/test-login/users`, () => HttpResponse.json(testUsers)),
  );
  renderWithProviders(<></>, {
    route: `/login?next=${encodeURIComponent(next)}`,
    routes: [
      { path: "/login", element: <Login /> },
      { path: "/permits/:key", element: <IdentityPage /> },
      { path: "/", element: <div>HOME PAGE</div> },
    ],
  });
}

describe("Test-user picker", () => {
  it("gates account loading and unlocks with CSRF before showing role groups", async () => {
    let listed = 0;
    let submitted = "";
    mountPicker(false);
    server.use(
      http.get(`${API}/auth/test-login/users`, () => { listed++; return HttpResponse.json(testUsers); }),
      http.post(`${API}/auth/test-login/unlock`, async ({ request }) => {
        expect(request.headers.get("X-CSRF-Token")).toBe("test-csrf");
        submitted = (await request.json() as { accessCode: string }).accessCode;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    const input = await screen.findByLabelText("Reviewer access code");
    expect(listed).toBe(0);
    expect(screen.queryByLabelText("Email")).not.toBeInTheDocument();
    await userEvent.type(input, "synthetic-reviewer-code-for-web-tests");
    await userEvent.click(screen.getByRole("button", { name: "Unlock test users" }));
    expect(await screen.findByRole("region", { name: "People" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Admins" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Platform admins" })).toBeInTheDocument();
    expect(submitted).toBe("synthetic-reviewer-code-for-web-tests");
    expect(screen.getByText("member@example.test")).toBeInTheDocument();
    expect(screen.getByText("admin@example.test")).toBeInTheDocument();
    expect(document.querySelector("form form")).toBeNull();
  });

  it("refreshes the selected identity and returns to the safe deep link", async () => {
    mountPicker();
    server.use(http.post(`${API}/auth/test-login/select`, async ({ request }) => {
      expect(await request.json()).toEqual({ identityId: testUsers[0].identityId });
      expect(request.headers.get("X-CSRF-Token")).toBe("test-csrf");
      server.use(http.get(`${API}/auth/me`, () => HttpResponse.json({ ...defaultMe, id: testUsers[0].identityId, email: testUsers[0].email, role: "user" })));
      return HttpResponse.json({ ...defaultMe, email: testUsers[0].email });
    }));
    await userEvent.click(await screen.findByRole("button", { name: "Sign in as Same name (member@example.test)" }));
    expect(await screen.findByText("Signed in: member@example.test")).toBeInTheDocument();
  });

  it.each(["//evil.example", "https://evil.example/path"])("rejects unsafe next %s", async (next) => {
    mountPicker(true, next);
    server.use(http.post(`${API}/auth/test-login/select`, () => HttpResponse.json(defaultMe)));
    await userEvent.click(await screen.findByRole("button", { name: "Sign in as Platform reviewer (platform@example.test)" }));
    expect(await screen.findByText("HOME PAGE")).toBeInTheDocument();
  });

  it("keeps normal login and account flows available", async () => {
    mountPicker(false);
    await userEvent.click(await screen.findByRole("button", { name: "Use email and password" }));
    expect(screen.getByLabelText("Email")).toBeInTheDocument();
    expect(screen.getByLabelText("Password")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Forgot / set password" })).toHaveAttribute("href", "/reset");
    expect(screen.getByRole("link", { name: "Create account" })).toHaveAttribute("href", "/register?next=%2Fpermits%2FPV-1");
    await userEvent.click(screen.getByRole("button", { name: "Use test sign-in" }));
    expect(await screen.findByLabelText("Reviewer access code")).toBeInTheDocument();
  });

  it("shows empty and recoverable loading errors", async () => {
    mountPicker();
    server.use(http.get(`${API}/auth/test-login/users`, () => new HttpResponse(null, { status: 500 })));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not load test users");
    server.use(http.get(`${API}/auth/test-login/users`, () => HttpResponse.json([])));
    await userEvent.click(screen.getByRole("button", { name: "Retry loading users" }));
    expect(await screen.findByText("No eligible test users are available on this site.")).toBeInTheDocument();
  });

  it("protects repeated selections and recovers after a refused selection", async () => {
    let calls = 0;
    let release!: () => void;
    const pending = new Promise<void>((resolve) => { release = resolve; });
    mountPicker();
    server.use(http.post(`${API}/auth/test-login/select`, async () => {
      calls++;
      await pending;
      return new HttpResponse(null, { status: 403 });
    }));
    const button = await screen.findByRole("button", { name: "Sign in as Same name (member@example.test)" });
    await userEvent.dblClick(button);
    expect(calls).toBe(1);
    expect(button).toBeDisabled();
    expect(screen.getByRole("button", { name: "Sign in as Same name (admin@example.test)" })).toBeDisabled();
    release();
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not sign in as this user");
    expect(screen.getByLabelText("Reviewer access code")).toBeInTheDocument();
  });

  it("recovers from a rejected reviewer code", async () => {
    mountPicker(false);
    server.use(http.post(`${API}/auth/test-login/unlock`, () => new HttpResponse(null, { status: 429 })));
    await userEvent.type(await screen.findByLabelText("Reviewer access code"), "synthetic-reviewer-code-for-web-tests");
    await userEvent.click(screen.getByRole("button", { name: "Unlock test users" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Too many attempts");
    expect(screen.getByLabelText("Reviewer access code")).toHaveValue("");
  });

  it("fetches a fresh CSRF token when retrying a refused unlock", async () => {
    let tokens = 0;
    let attempts = 0;
    mountPicker(false);
    server.use(
      http.get(`${API}/auth/csrf`, () => HttpResponse.json({ token: `csrf-${++tokens}` })),
      http.post(`${API}/auth/test-login/unlock`, ({ request }) => {
        attempts++;
        expect(request.headers.get("X-CSRF-Token")).toBe(`csrf-${attempts}`);
        return new HttpResponse(null, { status: attempts === 1 ? 403 : 204 });
      }),
    );
    await userEvent.type(await screen.findByLabelText("Reviewer access code"), "synthetic-reviewer-code-for-web-tests");
    await userEvent.click(screen.getByRole("button", { name: "Unlock test users" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Reviewer access refused");
    await userEvent.type(screen.getByLabelText("Reviewer access code"), "synthetic-reviewer-code-for-web-tests");
    await userEvent.click(screen.getByRole("button", { name: "Unlock test users" }));
    expect(await screen.findByRole("region", { name: "People" })).toBeInTheDocument();
    expect(tokens).toBe(2);
  });

  it("preserves credential sign-in when availability loading fails", async () => {
    server.use(http.get(`${API}/auth/test-login`, () => new HttpResponse(null, { status: 500 })));
    mountLogin("/login");
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not check test sign-in");
    expect(screen.getByLabelText("Email")).toBeInTheDocument();
    server.use(http.get(`${API}/auth/test-login`, () => HttpResponse.json({ enabled: true, unlocked: false })));
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByLabelText("Reviewer access code")).toBeInTheDocument();
  });
});

// The picker lists accounts of the town named in ?next=. The server lists the accounts of the
// town that it resolves from the path, so the picker must talk to that town.
describe("Test-user picker and the town in next", () => {
  const ROOT = `${window.location.origin}/api/v1`;
  const TOWN = `${window.location.origin}/provincetown/api/v1`;

  it("lists and selects the accounts of the town named in next", async () => {
    const assign = stubAssign();
    const hits: string[] = [];
    server.use(
      http.get(`${ROOT}/auth/test-login`, () => HttpResponse.json({ enabled: true, unlocked: true })),
      http.get(`${ROOT}/auth/test-login/users`, () => { hits.push("root"); return HttpResponse.json([]); }),
      http.get(`${TOWN}/auth/test-login/users`, () => { hits.push("town"); return HttpResponse.json(testUsers); }),
      http.post(`${TOWN}/auth/test-login/select`, ({ request }) => {
        expect(request.headers.get("X-CSRF-Token")).toBe("test-csrf");
        hits.push("select");
        return HttpResponse.json(defaultMe);
      }),
    );
    renderWithProviders(<></>, {
      route: "/login?next=%2Fprovincetown%2Fconsole",
      routes: [{ path: "/login", element: <Login /> }],
    });
    await userEvent.click(await screen.findByRole("button", { name: "Sign in as Same name (member@example.test)" }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/provincetown/console"));
    expect(hits).toEqual(["town", "select"]);
  });

  it("lists the accounts of the root without a town in next", async () => {
    const hits: string[] = [];
    server.use(
      http.get(`${ROOT}/auth/test-login`, () => HttpResponse.json({ enabled: true, unlocked: true })),
      http.get(`${ROOT}/auth/test-login/users`, () => { hits.push("root"); return HttpResponse.json(testUsers); }),
      http.get(`${TOWN}/auth/test-login/users`, () => { hits.push("town"); return HttpResponse.json([]); }),
      http.post(`${ROOT}/auth/test-login/select`, () => { hits.push("root select"); return HttpResponse.json(defaultMe); }),
      http.post(`${TOWN}/auth/test-login/select`, () => { hits.push("town select"); return HttpResponse.json(defaultMe); }),
    );
    renderWithProviders(<></>, {
      route: "/login?next=%2Fconsole%2Fauthorities",
      routes: [
        { path: "/login", element: <Login /> },
        { path: "/console/authorities", element: <div>AUTHORITIES PAGE</div> },
      ],
    });
    await userEvent.click(await screen.findByRole("button", { name: "Sign in as Platform reviewer (platform@example.test)" }));
    expect(await screen.findByText("AUTHORITIES PAGE")).toBeInTheDocument();
    expect(hits).toEqual(["root", "root select"]);
  });
});

describe("Preview sign-in", () => {
  function mountPreview(next: string) {
    server.use(http.get(`${API}/auth/test-login`, () => HttpResponse.json({ enabled: false, unlocked: false, preview: true })));
    return renderWithProviders(<></>, {
      route: next ? `/login?next=${encodeURIComponent(next)}` : "/login",
      routes: [
        { path: "/login", element: <Login /> },
        { path: "/permits/:key", element: <IdentityPage /> },
        { path: "/", element: <div>HOME PAGE</div> },
      ],
    });
  }

  it.each([["Customer", "customer"], ["Admin", "admin"], ["Superuser", "superuser"]])("signs in as %s with one click and goes to next", async (label, role) => {
    server.use(http.post(`${API}/auth/preview-sign-in`, async ({ request }) => {
      expect(await request.json()).toEqual({ role });
      expect(request.headers.get("X-CSRF-Token")).toBe("test-csrf");
      server.use(http.get(`${API}/auth/me`, () => HttpResponse.json({ ...defaultMe, email: `${role}@example.test` })));
      return HttpResponse.json(defaultMe);
    }));
    mountPreview("/permits/PV-1");
    expect(await screen.findByRole("button", { name: /^Visitor/ })).toBeInTheDocument();
    expect(screen.queryByLabelText("Email")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: new RegExp(`^${label}`) }));
    expect(await screen.findByText(`Signed in: ${role}@example.test`)).toBeInTheDocument();
  });

  it("signs a Visitor out and opens the town's front page, not the staff page", async () => {
    const assign = stubAssign();
    let signedOut = false;
    server.use(http.post(`${API}/auth/logout`, () => { signedOut = true; return new HttpResponse(null, { status: 204 }); }));
    mountPreview("/provincetown-ma/console/activity");
    await userEvent.click(await screen.findByRole("button", { name: /^Visitor/ }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/provincetown-ma"));
    expect(signedOut).toBe(true);
  });

  it("sends a Customer from a staff page to the town's front page", async () => {
    const assign = stubAssign();
    server.use(http.post(`${API}/auth/preview-sign-in`, () => HttpResponse.json(defaultMe)));
    mountPreview("/provincetown-ma/console/activity");
    await userEvent.click(await screen.findByRole("button", { name: /^Customer/ }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("/provincetown-ma"));
  });

  it("shows a refusal and keeps the password form available", async () => {
    server.use(http.post(`${API}/auth/preview-sign-in`, () => new HttpResponse(null, { status: 404 })));
    mountPreview("");
    await userEvent.click(await screen.findByRole("button", { name: /^Admin/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("could not sign you in");
    await userEvent.click(screen.getByRole("button", { name: "Use email and password" }));
    expect(screen.getByLabelText("Email")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Use preview sign-in" }));
    expect(screen.getByRole("button", { name: /^Superuser/ })).toBeInTheDocument();
  });
});

describe("Login Tideline styling", () => {
  it("uses Chart magenta on the submit button and Tideline muted contrast on help text", async () => {
    mountLogin("/login");
    const submit = await screen.findByRole("button", { name: /^sign in$/i });
    expect(submit).toHaveClass("bg-tideline-magenta!");
    const help = screen.getByText(/Need help\?/i).closest("p");
    expect(help).toHaveClass("text-tideline-muted");
    expect(help).not.toHaveClass("text-slate-400");
  });
});

describe("Login with two-factor sign-in (#632)", () => {
  it("asks for the second factor after a correct password, shows a wrong code on the field, then signs in", async () => {
    let signInBody: { method?: string; code?: string } | null = null;
    let codeSent = false;
    mountLogin("/login?next=%2Fpermits%2FPV-1");
    server.use(
      http.post(`${API}/auth/login`, () => HttpResponse.json({ twoFactorRequired: true, methods: ["totp", "email", "recovery"] }, { status: 202 })),
      http.post(`${API}/auth/two-factor/email-code`, () => {
        codeSent = true;
        return HttpResponse.json({ maskedEmail: "b***@x.test" });
      }),
      http.post(`${API}/auth/two-factor/sign-in`, async ({ request }) => {
        signInBody = (await request.json()) as { method?: string; code?: string };
        if (signInBody.code === "000000") {
          return HttpResponse.json({ message: "That code is not correct or has expired.", field: "code" }, { status: 400 });
        }
        return HttpResponse.json(defaultMe);
      }),
    );
    await signIn();

    expect(await screen.findByRole("heading", { name: "Two-step sign-in" })).toBeInTheDocument();
    expect(screen.getByText("Enter the 6-digit code from your authenticator app.")).toBeInTheDocument();
    expect(document.querySelectorAll("form form")).toHaveLength(0);

    // Email codes: the person asks for a code first.
    await userEvent.click(screen.getByRole("radio", { name: "Email code" }));
    await userEvent.click(screen.getByRole("button", { name: "Send a code" }));
    expect(await screen.findByText("We sent a code to b***@x.test.")).toBeInTheDocument();
    expect(codeSent).toBe(true);

    await userEvent.type(screen.getByLabelText("Code"), "000000");
    await userEvent.click(screen.getByRole("button", { name: "Verify and sign in" }));
    expect(await screen.findByText("That code is not correct or has expired.")).toBeInTheDocument();
    expect(signInBody).toEqual({ method: "email", code: "000000" });

    await userEvent.clear(screen.getByLabelText(/^Code/));
    await userEvent.type(screen.getByLabelText(/^Code/), "123456");
    await userEvent.click(screen.getByRole("button", { name: "Verify and sign in" }));
    await waitFor(() => expect(screen.getByText("PERMIT PAGE")).toBeInTheDocument());
    expect(signInBody).toEqual({ method: "email", code: "123456" });
  });

  it("returns to the password form when the pending sign-in expired", async () => {
    mountLogin("/login");
    server.use(
      http.post(`${API}/auth/login`, () => HttpResponse.json({ twoFactorRequired: true, methods: ["totp"] }, { status: 202 })),
      http.post(`${API}/auth/two-factor/sign-in`, () => new HttpResponse(null, { status: 401 })),
    );
    await signIn();
    await userEvent.type(await screen.findByLabelText("Code"), "123456");
    await userEvent.click(screen.getByRole("button", { name: "Verify and sign in" }));
    expect(await screen.findByLabelText(/password/i)).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Two-step sign-in" })).toBeNull();
  });
});
