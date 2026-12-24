import { readFileSync } from "node:fs";
import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import { AuthShell, Notice, useBrand } from "./ui";
import { KEEPER_CLEAT_PATH, PierKeeperMark } from "../tideline/PierKeeperMark";
import { ChartBackdrop } from "../tideline/ChartBackdrop";
import { TIDELINE_COLORS } from "../tideline/tokens";
import RequestReset from "../pages/RequestReset";
import VerifyEmail from "../pages/VerifyEmail";
import VerifyEmailChange from "../pages/VerifyEmailChange";
import { renderWithProviders, screen, waitFor } from "../test/renderWithProviders";
import { loggedOutMeHandler, server } from "../test/server";

function BrandProbe() {
  return <span data-testid="brand">{useBrand()}</span>;
}

describe("PierKeeperMark", () => {
  it("renders the keeper SVG hidden from assistive technology", () => {
    const { container } = renderWithProviders(
      <>
        <PierKeeperMark className="h-10 w-10" />
        <PierKeeperMark showLabel />
      </>,
      { apex: true },
    );

    const svgs = container.querySelectorAll("svg");
    expect(svgs).toHaveLength(2);
    expect(svgs[0]).toHaveAttribute("aria-hidden", "true");
    expect(svgs[0]).toHaveAttribute("class", "h-10 w-10");
    expect(svgs[1]).toHaveAttribute("aria-hidden", "true");

    const fills = Array.from(svgs[0].querySelectorAll("path")).map((el) => el.getAttribute("fill"));
    expect(fills).toEqual([TIDELINE_COLORS.abyss, TIDELINE_COLORS.magenta]);
    expect(screen.getByText("PierKeeper")).toBeInTheDocument();
  });

  it("draws the same cleat in the browser icon", () => {
    expect(readFileSync("public/favicon.svg", "utf8")).toContain(KEEPER_CLEAT_PATH);
  });
});

describe("ChartBackdrop", () => {
  it("renders a full-bleed Tideline chart SVG hidden from assistive technology", () => {
    renderWithProviders(<ChartBackdrop />, { apex: true });

    const backdrop = screen.getByTestId("tideline-chart-backdrop");
    expect(backdrop).toHaveAttribute("aria-hidden", "true");
    expect(backdrop.className).toContain("motion-reduce:animate-none");
    expect(backdrop.className).toContain("motion-reduce:transition-none");

    const svg = backdrop.querySelector("svg");
    expect(svg).not.toBeNull();
    const fills = Array.from(svg!.querySelectorAll("[fill]")).map((el) => el.getAttribute("fill"));
    expect(fills).toContain(TIDELINE_COLORS.deep);
    expect(fills).toContain(TIDELINE_COLORS.shoal);
    expect(fills).toContain(TIDELINE_COLORS.land);
  });
});

describe("AuthShell and Notice", () => {
  it("renders Tideline frosted glass shell with PierKeeper brand at the root", () => {
    const { container } = renderWithProviders(
      <AuthShell title="Sign in">
        <BrandProbe />
      </AuthShell>,
      { apex: true },
    );

    const main = container.querySelector("main");
    expect(main).toHaveClass("tideline-surface", "tideline-type");
    expect(container.querySelector(".tideline-veil-task")).toBeInTheDocument();
    expect(container.querySelector(".tideline-glass-task")).toBeInTheDocument();
    expect(screen.getByTestId("tideline-chart-backdrop")).toBeInTheDocument();
    expect(screen.getByText("PierKeeper")).toBeInTheDocument();
    const heading = screen.getByRole("heading", { level: 1, name: "Sign in" });
    expect(heading).toHaveClass("text-tideline-abyss");
    expect(screen.getByTestId("brand")).toHaveTextContent("#0f172a");
  });

  it("uses the town name and brand when inside a tenant context", async () => {
    renderWithProviders(
      <AuthShell title="Sign in">
        <BrandProbe />
      </AuthShell>,
    );

    expect(await screen.findByText("Provincetown Harbor")).toBeInTheDocument();
    expect(screen.getByTestId("brand")).toHaveTextContent("#0ea5e9");
  });

  it("renders info, error, and success Notice variants with accessible Tideline styling", () => {
    renderWithProviders(
      <>
        <Notice kind="info">Info notice</Notice>
        <Notice kind="error">Error notice</Notice>
        <Notice kind="success">Success notice</Notice>
      </>,
      { apex: true },
    );

    const info = screen.getByText("Info notice");
    expect(info).toHaveClass("bg-tideline-paper", "border-tideline-line", "text-tideline-slate");

    const error = screen.getByText("Error notice");
    expect(error).toHaveClass("bg-tideline-paper", "border-l-tideline-magenta", "text-tideline-magenta");

    const success = screen.getByText("Success notice");
    expect(success).toHaveClass("bg-tideline-paper", "border-l-emerald-700", "text-tideline-abyss");
  });
});

describe("RequestReset page", () => {
  it("submits the reset request with a Chart magenta button and shows a success notice", async () => {
    let submitted: unknown = null;
    server.use(
      loggedOutMeHandler,
      http.post("*/api/v1/auth/request-password-reset", async ({ request }) => {
        submitted = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    );

    const { user } = renderWithProviders(<RequestReset />, {
      apex: true,
      route: "/reset",
      path: "/reset",
    });

    const submit = await screen.findByRole("button", { name: "Email me a link" });
    expect(submit).toHaveClass("bg-tideline-magenta!");
    expect(document.title).toMatch(/reset password/i);
    expect(screen.getByRole("link", { name: "Back to sign in" })).toHaveAttribute("href", "/login");

    await user.type(screen.getByLabelText("Email"), "boater@example.test");
    await user.click(submit);

    expect(
      await screen.findByText(/If an account exists for that email, we've sent a link to set your password\./),
    ).toBeInTheDocument();
    expect(submitted).toEqual({ email: "boater@example.test" });
  });
});

describe("VerifyEmail page", () => {
  it("shows an error notice when the token is missing", async () => {
    server.use(loggedOutMeHandler);
    renderWithProviders(<VerifyEmail />, {
      apex: true,
      route: "/verify-email",
      path: "/verify-email",
    });

    expect(await screen.findByText("This link is invalid or has expired.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Continue" })).toHaveAttribute("href", "/");
  });

  it("verifies the token and shows success or error notices", async () => {
    server.use(
      loggedOutMeHandler,
      http.post("*/api/v1/auth/verify-email", async ({ request }) => {
        const body = (await request.json()) as { token: string };
        return new HttpResponse(null, { status: body.token === "valid-tok" ? 204 : 400 });
      }),
    );

    renderWithProviders(<VerifyEmail />, {
      apex: true,
      route: "/verify-email?token=valid-tok",
      path: "/verify-email",
    });

    await waitFor(() => expect(screen.getByText("Your email is verified.")).toBeInTheDocument());
    expect(screen.getByRole("link", { name: "Continue" })).toHaveAttribute("href", "/");
  });

  it("shows an error notice when the verification token is rejected", async () => {
    server.use(
      loggedOutMeHandler,
      http.post("*/api/v1/auth/verify-email", () => new HttpResponse(null, { status: 400 })),
    );

    renderWithProviders(<VerifyEmail />, {
      apex: true,
      route: "/verify-email?token=bad-tok",
      path: "/verify-email",
    });

    await waitFor(() => expect(screen.getByText("This link is invalid or has expired.")).toBeInTheDocument());
  });
});

describe("VerifyEmailChange page", () => {
  it("shows an error notice when the token is missing", async () => {
    server.use(loggedOutMeHandler);
    renderWithProviders(<VerifyEmailChange />, {
      apex: true,
      route: "/verify-email-change",
      path: "/verify-email-change",
    });

    expect(await screen.findByText("This link is invalid or has expired.")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Continue" })).toHaveAttribute("href", "/");
  });

  it("confirms the email change token and shows success", async () => {
    server.use(
      loggedOutMeHandler,
      http.post("*/api/v1/auth/confirm-email-change", async ({ request }) => {
        const body = (await request.json()) as { token: string };
        return new HttpResponse(null, { status: body.token === "valid-change-tok" ? 204 : 400 });
      }),
    );

    renderWithProviders(<VerifyEmailChange />, {
      apex: true,
      route: "/verify-email-change?token=valid-change-tok",
      path: "/verify-email-change",
    });

    await waitFor(() => expect(screen.getByText("Your email address has been updated.")).toBeInTheDocument());
    expect(screen.getByRole("link", { name: "Continue" })).toHaveAttribute("href", "/");
  });

  it("shows server error message when email change confirmation fails with 409", async () => {
    server.use(
      loggedOutMeHandler,
      http.post("*/api/v1/auth/confirm-email-change", () =>
        HttpResponse.json({ message: "That email is already in use by another account.", field: "email" }, { status: 409 }),
      ),
    );

    renderWithProviders(<VerifyEmailChange />, {
      apex: true,
      route: "/verify-email-change?token=conflict-tok",
      path: "/verify-email-change",
    });

    await waitFor(() =>
      expect(screen.getByText("That email is already in use by another account.")).toBeInTheDocument(),
    );
  });
});
