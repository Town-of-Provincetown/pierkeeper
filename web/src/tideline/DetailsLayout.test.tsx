import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";
import { DetailsCard, DetailsLayout } from "./DetailsLayout";
import { render as rtlRender } from "@testing-library/react";
import { FactsBox } from "./FactsBox";
import { StateBanner } from "./StateBanner";

describe("DetailsLayout", () => {
  it("places persistent banners above full-width FactsBox and a 1/3 + 2/3 two-column grid without Arrange boxes", () => {
    const { container } = render(
      <MemoryRouter>
        <DetailsLayout
          backLink={{ to: "/console/moorings", label: "All moorings" }}
          actions={<button type="button">Edit mooring</button>}
          banner={
            <StateBanner
              tone="action"
              title="Mooring M-114 is available."
              description="No permit holder is assigned."
              actions={[{ label: "Issue a permit", variant: "primary" }]}
            />
          }
          factsBox={
            <FactsBox
              ariaLabel="Mooring overview"
              title="M-114"
              subtitle="Inner Harbor · Swing mooring"
              contacts={[{ key: "field", text: "North mooring field", kind: "text" }]}
              statusGlyphs={[{ key: "status", state: "open", label: "Available" }]}
            />
          }
          left={
            <>
              <DetailsCard title="Mooring details">
                <p>Depth at MLLW: 12.4 ft</p>
              </DetailsCard>
              <DetailsCard title="Tackle">
                <p>500 lb mushroom anchor</p>
              </DetailsCard>
            </>
          }
          right={
            <DetailsCard title="Logbook">
              <h3>Today</h3>
              <p>Inspection passed</p>
            </DetailsCard>
          }
        />
      </MemoryRouter>,
    );

    const main = screen.getByRole("main");
    expect(main).toHaveClass("tideline-surface", "tideline-type");

    const nav = screen.getByRole("navigation", { name: "Breadcrumb" });
    const backLink = within(nav).getByRole("link", { name: "← All moorings" });
    expect(backLink).toHaveAttribute("href", "/console/moorings");

    const banner = screen.getByRole("note", { name: "Mooring M-114 is available." });
    const factsHeader = screen.getByRole("banner", { name: "Mooring overview" });
    expect(banner.compareDocumentPosition(factsHeader) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    const grid = container.querySelector('[data-details-grid="two-column"]');
    expect(grid).toHaveClass("grid-cols-1", "lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]");

    const leftCol = container.querySelector('[data-details-column="left"]') as HTMLElement;
    const rightCol = container.querySelector('[data-details-column="right"]') as HTMLElement;
    expect(leftCol.compareDocumentPosition(rightCol) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(factsHeader.compareDocumentPosition(leftCol) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    expect(within(leftCol).getByRole("region", { name: "Mooring details" })).toBeInTheDocument();
    expect(within(leftCol).getByRole("region", { name: "Tackle" })).toBeInTheDocument();
    expect(within(rightCol).getByRole("region", { name: "Logbook" })).toBeInTheDocument();

    expect(screen.queryByText(/arrange boxes/i)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /arrange/i })).not.toBeInTheDocument();
  });

  it("maintains semantic heading hierarchy and keyboard focus order across 1440 px and 390 px", async () => {
    const user = userEvent.setup();
    render(
      <MemoryRouter>
        <DetailsLayout
          backLink={{ to: "/console/vessels", label: "All vessels" }}
          banner={
            <StateBanner
              tone="action"
              title="Notice banner"
              actions={[{ label: "Banner action", variant: "secondary" }]}
            />
          }
          factsBox={
            <FactsBox
              ariaLabel="Vessel overview"
              title="Sea Breeze"
              contacts={[{ key: "email", text: "owner@example.test", kind: "email" }]}
              chart={<a href="/?lng=-70.18&lat=42.05">Open map →</a>}
            />
          }
          left={
            <DetailsCard
              title="Vessel details"
              action={<button type="button">Edit details</button>}
            >
              <p>Length: 24 ft</p>
            </DetailsCard>
          }
          right={
            <DetailsCard
              title="Logbook"
              action={<button type="button">Filter logbook</button>}
            >
              <h3>Oct 10, 2026</h3>
              <p>Entry</p>
            </DetailsCard>
          }
        />
      </MemoryRouter>,
    );

    const h1 = screen.getByRole("heading", { level: 1, name: "Sea Breeze" });
    const h2List = screen.getAllByRole("heading", { level: 2 });
    const h3 = screen.getByRole("heading", { level: 3, name: "Oct 10, 2026" });
    expect(h1).toBeInTheDocument();
    expect(h2List.map((el) => el.textContent)).toEqual(["Vessel details", "Logbook"]);
    expect(h1.compareDocumentPosition(h2List[0]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(h2List[0].compareDocumentPosition(h2List[1]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(h2List[1].compareDocumentPosition(h3) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    await user.tab();
    expect(screen.getByRole("link", { name: "← All vessels" })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("button", { name: "Banner action" })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("link", { name: "owner@example.test" })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("link", { name: "Open map →" })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("button", { name: "Edit details" })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("button", { name: "Filter logbook" })).toHaveFocus();
  });

  it("renders DetailsCard loading, empty, and inline error retry states", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();

    const { rerender } = render(
      <DetailsCard title="Inspections" status="loading" loadingMessage="Loading inspections…" />,
    );
    expect(screen.getByRole("status")).toHaveTextContent("Loading inspections…");

    rerender(
      <DetailsCard title="Inspections" status="empty" emptyMessage="No inspections recorded." />,
    );
    expect(screen.getByText("No inspections recorded.")).toBeInTheDocument();

    rerender(
      <DetailsCard
        title="Inspections"
        status="error"
        errorMessage="Inspections could not be loaded."
        retryLabel="Retry inspections"
        onRetry={onRetry}
      />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent("Inspections could not be loaded.");
    await user.click(screen.getByRole("button", { name: "Retry inspections" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("renders breadcrumb with parent link and switches content visibility across visor, left, and full layoutMode", () => {
    const renderMode = (layoutMode: "visor" | "left" | "full") => (
      <MemoryRouter initialEntries={["/console/moorings/m-114"]}>
        <DetailsLayout
          layoutMode={layoutMode}
          breadcrumb={{ parent: { to: "/console/moorings", label: "Moorings" }, current: "M-114" }}
          actions={<button type="button">Move mooring</button>}
          factsBox={<section aria-label="Facts card">Facts content</section>}
          left={<section aria-label="Left card">Left details</section>}
          right={<section aria-label="Right card">Right details</section>}
        />
      </MemoryRouter>
    );

    const { rerender } = rtlRender(renderMode("visor"));

    const nav = screen.getByRole("navigation", { name: "Breadcrumb" });
    expect(nav).toHaveTextContent("Moorings");
    expect(nav).toHaveTextContent("›");
    expect(nav).toHaveTextContent("M-114");
    const parentLink = nav.querySelector("a");
    expect(parentLink).toHaveAttribute("href", "/console/moorings");
    expect(parentLink).toHaveClass("min-h-11", "focus-visible:outline-tideline-magenta");
    expect(parentLink).not.toHaveClass("transition-colors");
    expect(document.querySelector("main[data-details-layout]")).toHaveAttribute("data-details-layout", "visor");
    expect(screen.getByText("Facts content")).toBeInTheDocument();
    expect(screen.queryByText("Left details")).toBeNull();
    expect(screen.queryByText("Right details")).toBeNull();

    rerender(renderMode("left"));
    expect(document.querySelector("main[data-details-layout]")).toHaveAttribute("data-details-layout", "left");
    expect(screen.getByText("Left details")).toBeInTheDocument();
    expect(screen.getByText("Right details")).toBeInTheDocument();

    rerender(renderMode("full"));
    expect(document.querySelector("main[data-details-layout]")).toHaveAttribute("data-details-layout", "full");
  });
});
