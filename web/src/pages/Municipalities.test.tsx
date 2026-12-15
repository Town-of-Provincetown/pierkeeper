import { describe, it, expect } from "vitest";
import { fireEvent } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import Municipalities from "./Municipalities";
import { renderWithProviders, screen, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { appHost } from "../lib/appBase";

const activeTown = {
  geoid: "2500155500",
  name: "Provincetown",
  state: "MA",
  suggestedSlug: "provincetown-ma",
  coastal: true,
  hidden: false,
  active: true,
  authorityId: "m1",
  authoritySlug: "ptown",
  authorityName: "Provincetown Harbor",
  primaryColor: "#0ea5e9",
  researchStatus: "up_to_date",
  needsReviewCount: 0,
};

const openTown = {
  geoid: "2500174385",
  name: "Wellfleet",
  state: "MA",
  suggestedSlug: "wellfleet-ma",
  coastal: true,
  hidden: false,
  active: false,
  authorityId: null,
  authoritySlug: null,
  authorityName: null,
  primaryColor: null,
  researchStatus: "needs_review",
  needsReviewCount: 5,
};

const hiddenTown = {
  geoid: "2500170605",
  name: "Truro",
  state: "MA",
  suggestedSlug: "truro-ma",
  coastal: true,
  hidden: true,
  active: false,
  authorityId: null,
  authoritySlug: null,
  authorityName: null,
  primaryColor: null,
  researchStatus: "not_researched",
  needsReviewCount: 0,
};

describe("Municipalities (Authority)", () => {
  it("shows hosted build details to the reviewer and names the tab", async () => {
    const site = document.createElement("meta");
    site.name = "site";
    site.content = "Dev";
    document.head.append(site);
    try {
      const build = "dev | dev | abc123 | Database demo | Stripe sandbox";
      server.use(http.get("*/api/v1/admin/authorities", () =>
        HttpResponse.json([activeTown], { headers: { "X-PierKeeper-Deployment": build } })));
      renderWithProviders(<Municipalities />, { route: "/console/authorities", path: "/console/authorities", apex: true });
      expect(await screen.findByText(build)).toBeInTheDocument();
      expect(document.title).toContain("[Dev] Authority");
    } finally {
      site.remove();
    }
  });

  it("uses full-width Authority layout without legacy create form or admin queue section", async () => {
    server.use(
      http.get("*/api/v1/admin/authorities", () => HttpResponse.json([activeTown, openTown, hiddenTown])),
    );

    renderWithProviders(<Municipalities />, {
      route: "/console/authorities",
      path: "/console/authorities",
      apex: true,
    });

    const heading = await screen.findByRole("heading", { name: "Authority" });
    expect(document.title).toContain("Authority");
    expect(heading.parentElement?.parentElement).toHaveClass("max-w-none");
    expect(screen.getByRole("link", { name: "Compare facts" })).toHaveAttribute(
      "href",
      "/console/authorities/compare",
    );
    expect(screen.queryByText("Towns you administer")).toBeNull();
    expect(screen.queryByText("New municipality")).toBeNull();
    expect(screen.queryByLabelText(/Slug/i)).toBeNull();
  });

  it("lists active, not-active, and hidden towns with status, research status, address, and filters", async () => {
    const requestedStatuses: Array<string | null> = [];
    server.use(
      http.get("*/api/v1/admin/authorities", ({ request }) => {
        const st = new URL(request.url).searchParams.get("researchStatus");
        requestedStatuses.push(st);
        const all = [activeTown, openTown, hiddenTown];
        return HttpResponse.json(st ? all.filter((r) => r.researchStatus === st) : all);
      }),
    );

    const { user } = renderWithProviders(<Municipalities />, {
      route: "/console/authorities",
      path: "/console/authorities",
      apex: true,
    });

    const ptownLink = await screen.findByRole("link", { name: "Provincetown Harbor" });
    expect(ptownLink).toHaveAttribute("href", "/console/authorities/ptown");
    const ptownRow = ptownLink.closest("tr")!;
    expect(within(ptownRow).getByText("Free")).toBeInTheDocument();
    const addrLink = screen.getByRole("link", { name: `${appHost()}/ptown` });
    expect(addrLink).toHaveAttribute("href", "/ptown");

    const wellfleetRow = screen.getByText("Wellfleet, MA").closest("tr")!;
    expect(within(wellfleetRow).getByText("wellfleet-ma")).toBeInTheDocument();
    expect(within(wellfleetRow).getByText("Not active")).toBeInTheDocument();
    expect(within(wellfleetRow).getByText("Free")).toBeInTheDocument();
    expect(within(wellfleetRow).getByText("Needs review · 5")).toBeInTheDocument();
    expect(within(wellfleetRow).getByRole("link", { name: "Review" })).toHaveAttribute(
      "href",
      "/console/authorities/wellfleet-ma",
    );
    expect(within(wellfleetRow).getByRole("button", { name: /Activate Wellfleet, MA/i })).toBeInTheDocument();

    const truroRow = screen.getByText("Truro, MA").closest("tr")!;
    expect(within(truroRow).getByText("truro-ma")).toBeInTheDocument();
    expect(within(truroRow).getByText("Not active")).toBeInTheDocument();
    expect(within(truroRow).getByText("Hidden")).toBeInTheDocument();
    expect(within(truroRow).getByText("Not researched")).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Research status"), "needs_review");
    expect(await screen.findByText("Wellfleet, MA")).toBeInTheDocument();
    expect(screen.queryByText("Provincetown Harbor")).toBeNull();
    expect(requestedStatuses).toContain("needs_review");

    await user.selectOptions(screen.getByLabelText("Research status"), "");
    await screen.findByText("Truro, MA");
    await user.type(screen.getByLabelText("Search towns"), "truro-ma");
    expect(screen.queryByText("Provincetown Harbor")).toBeNull();
    expect(screen.queryByText("Wellfleet, MA")).toBeNull();
    expect(screen.getByText("Truro, MA")).toBeInTheDocument();
  });

  it("activates a town in one click with optional brand color and navigates to its detail page", async () => {
    server.use(
      http.get("*/api/v1/admin/authorities", () => HttpResponse.json([activeTown, openTown])),
    );

    let posted: Record<string, unknown> | null = null;
    server.use(
      http.post("*/api/v1/admin/authorities/activate", async ({ request }) => {
        posted = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json({
          id: "m2",
          slug: "wellfleet-ma",
          name: "Wellfleet",
          primaryColor: "#123456",
          admins: [],
          createdAt: "2026-12-08T00:00:00Z",
        });
      }),
    );

    const { user } = renderWithProviders(<Municipalities />, {
      route: "/console/authorities",
      routes: [
        { path: "/console/authorities", element: <Municipalities /> },
        { path: "/console/authorities/:slug", element: <h1>Authority Detail</h1> },
      ],
      apex: true,
    });

    await screen.findByText("Wellfleet, MA");
    const colorInput = screen.getByLabelText("Brand color") as HTMLInputElement;
    fireEvent.change(colorInput, { target: { value: "#123456" } });

    await user.click(screen.getByRole("button", { name: "Activate Wellfleet, MA" }));

    expect(await screen.findByRole("heading", { name: "Authority Detail" })).toBeInTheDocument();
    expect(await screen.findByText("Authority activated.")).toBeInTheDocument();
    expect(posted).toEqual({ townGeoid: "2500174385", primaryColor: "#123456" });
  });

  it("flashes an error and reloads the list when activation returns 409", async () => {
    let calls = 0;
    server.use(
      http.get("*/api/v1/admin/authorities", () => {
        calls += 1;
        return HttpResponse.json(calls === 1 ? [openTown] : [{ ...openTown, active: true, authoritySlug: "wellfleet-ma", authorityName: "Wellfleet", primaryColor: "#0ea5e9" }]);
      }),
      http.post("*/api/v1/admin/authorities/activate", () =>
        HttpResponse.json(
          { message: "This town already has an active Authority.", field: "townGeoid" },
          { status: 409 },
        ),
      ),
    );

    const { user } = renderWithProviders(<Municipalities />, {
      route: "/console/authorities",
      path: "/console/authorities",
      apex: true,
    });

    await user.click(await screen.findByRole("button", { name: "Activate Wellfleet, MA" }));

    expect(await screen.findByText("This town already has an active Authority.")).toBeInTheDocument();
    expect(await screen.findByText("Active")).toBeInTheDocument();
    expect(calls).toBeGreaterThanOrEqual(2);
  });

  it("renders Tideline surfaces, StateGlyph badges, Geist Mono slugs, magenta primary actions, and 1440 px / 390 px responsive layout", async () => {
    const chathamTown = {
      ...openTown,
      geoid: "2500112995",
      name: "Chatham",
      suggestedSlug: "chatham-ma",
      researchStatus: "source_changed",
      needsReviewCount: 0,
    };
    const portlandTown = {
      ...openTown,
      geoid: "2300557955",
      name: "Portland",
      state: "ME",
      suggestedSlug: "portland-me",
      researchStatus: "queued",
      needsReviewCount: 0,
    };
    server.use(
      http.get("*/api/v1/admin/authorities", () =>
        HttpResponse.json([activeTown, openTown, chathamTown, portlandTown, hiddenTown]),
      ),
    );

    const prevWidth = window.innerWidth;
    try {
      for (const width of [1440, 390]) {
        Object.defineProperty(window, "innerWidth", { value: width, writable: true, configurable: true });
        window.dispatchEvent(new Event("resize"));

        const view = renderWithProviders(<Municipalities />, {
          route: "/console/authorities",
          path: "/console/authorities",
          apex: true,
        });

        const heading = await screen.findByRole("heading", { name: "Authority" });
        const surface = heading.closest(".tideline-surface");
        expect(surface).not.toBeNull();
        expect(surface).toHaveClass("tideline-type");

        const compareLink = screen.getByRole("link", { name: "Compare facts" });
        expect(compareLink).toHaveClass("bg-tideline-paper", "border-tideline-line");
        expect(compareLink).not.toHaveClass("bg-tideline-magenta!");

        const filterCard = screen.getByLabelText("Search towns").closest(".rounded-xl");
        expect(filterCard).toHaveClass("bg-tideline-paper", "border-tideline-line", "flex-col", "sm:flex-row");

        const activateBtn = await screen.findByRole("button", { name: "Activate Wellfleet, MA" });
        expect(activateBtn).toHaveClass("bg-tideline-magenta!");

        const ptownAddress = screen.getByRole("link", { name: `${appHost()}/ptown` });
        expect(ptownAddress).toHaveClass("tideline-mono");
        expect(screen.getByText("wellfleet-ma")).toHaveClass("tideline-mono");

        // StateGlyph marks accompany status words.
        const wellfleetRow = screen.getByText("Wellfleet, MA").closest("tr")!;
        expect(wellfleetRow.querySelector('[data-state="open"]')).not.toBeNull();
        expect(wellfleetRow.querySelector('[data-state="asked_for"]')).not.toBeNull();

        const chathamRow = screen.getByText("Chatham, MA").closest("tr")!;
        expect(chathamRow.querySelector('[data-state="lapses_soon"]')).not.toBeNull();

        const portlandRow = screen.getByText("Portland, ME").closest("tr")!;
        expect(portlandRow.querySelector('[data-state="in_grace"]')).not.toBeNull();

        const ptownRow = screen.getByRole("link", { name: "Provincetown Harbor" }).closest("tr")!;
        expect(ptownRow.querySelector('[data-state="held"]')).not.toBeNull();

        const tableWrap = ptownRow.closest(".overflow-x-auto");
        expect(tableWrap).toHaveClass("bg-tideline-paper", "border-tideline-line");
        view.unmount();
      }
    } finally {
      Object.defineProperty(window, "innerWidth", { value: prevWidth, writable: true, configurable: true });
      window.dispatchEvent(new Event("resize"));
    }
  });
});
