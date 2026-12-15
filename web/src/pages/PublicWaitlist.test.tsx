import { describe, it, expect, beforeEach } from "vitest";
import { http, HttpResponse } from "msw";
import PublicWaitlist from "./PublicWaitlist";
import { renderWithProviders, screen } from "../test/renderWithProviders";
import { server, loggedOutMeHandler } from "../test/server";

beforeEach(() =>
  server.use(
    loggedOutMeHandler,
    http.get("*/api/v1/public/waitlists", () => HttpResponse.json([{ id: "type-a", name: "Mooring" }])),
  ),
);

describe("Public waitlist", () => {
  it("shows queue rank, applicant name, vessel name, vessel length, and waiting date without signing in", async () => {
    server.use(
      http.get("*/api/v1/public/waitlist", ({ request }) => {
        expect(new URL(request.url).searchParams.get("permitTypeId")).toBe("type-a");
        return HttpResponse.json([
          {
            position: 3,
            applicantName: "Ada Mariner",
            vesselName: "Sea Breeze",
            vesselLengthFt: 28,
            waitingSince: "2026-01-02T03:04:05Z",
          },
        ]);
      }),
    );
    renderWithProviders(<PublicWaitlist />);
    expect(await screen.findByText("Ada Mariner")).toBeInTheDocument();
    expect(screen.getByText("Sea Breeze")).toBeInTheDocument();
    expect(screen.getByText("28")).toBeInTheDocument();
    for (const label of ["Position 3", "Applicant name", "Vessel name", "Vessel length (ft)", "Waiting since"]) {
      expect(screen.getByText(label)).toBeInTheDocument();
    }
    expect(screen.getByText("Jan 2, 2026")).toHaveAttribute("dateTime", "2026-01-02T03:04:05Z");
    expect(screen.queryAllByRole("link")).toHaveLength(0);
    expect(document.body.innerHTML).not.toMatch(/\/(permits|console)\//);
  });

  it("distinguishes disabled publication from an empty list or no active waitlists", async () => {
    server.use(http.get("*/api/v1/public/waitlist", () => new HttpResponse(null, { status: 404 })));
    renderWithProviders(<PublicWaitlist />);
    expect(await screen.findByText("Public waitlist information is not available.")).toBeInTheDocument();
    expect(screen.queryByText("No published entries.")).not.toBeInTheDocument();

    server.use(http.get("*/api/v1/public/waitlists", () => HttpResponse.json([])));
    renderWithProviders(<PublicWaitlist />);
    expect(await screen.findByText("No active waitlists.")).toBeInTheDocument();
  });

  it("shows redacted or missing fields as — while preserving queue rank gaps", async () => {
    server.use(
      http.get("*/api/v1/public/waitlist", () =>
        HttpResponse.json([
          {
            position: 2,
            applicantName: null,
            vesselName: null,
            vesselLengthFt: 26,
            waitingSince: "2026-01-05T12:00:00Z",
          },
          {
            position: 4,
            applicantName: "Sam Skipper",
            vesselName: "Harbor Gull",
            vesselLengthFt: null,
            waitingSince: null,
          },
        ]),
      ),
    );
    renderWithProviders(<PublicWaitlist />);
    expect(await screen.findByText("Position 2")).toBeInTheDocument();
    expect(screen.getByText("Position 4")).toBeInTheDocument();
    expect(screen.queryByText("Position 3")).not.toBeInTheDocument();
    expect(screen.getAllByText("—")).toHaveLength(4);
  });

  it("shows a load failure", async () => {
    server.use(http.get("*/api/v1/public/waitlist", () => new HttpResponse(null, { status: 500 })));
    renderWithProviders(<PublicWaitlist />);
    expect(await screen.findByRole("alert")).toHaveTextContent("could not be loaded");
  });
});
