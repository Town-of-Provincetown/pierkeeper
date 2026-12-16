import { expect, test } from "./fixtures";
import {
  clickChartCoord,
  getConsoleLocators,
  getMooringScreenPoint,
  selectConsolePosition,
  waitForChartReady,
} from "./helpers";
import { IDS, MOORING_COORDS, WATER_COORDS } from "./mockData";

test.describe("F6 Tier 1: Per-Record Draft Persistence & Record Isolation", () => {
  test("[Tier 1] F6-T1-1 Selected record persists across all 5 Console positions", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown("/");
    await waitForChartReady(page);
    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);

    const { shell, selectionActions } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "visor");

    for (const pos of ["Half down", "Full down", "Left side"] as const) {
      await selectConsolePosition(page, pos);
      await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
      await expect(shell).toContainText("M-114");
    }

    await selectConsolePosition(page, "Retracted");
    await expect(selectionActions).toBeVisible();
    await expect(selectionActions).toContainText("M-114");

    await selectConsolePosition(page, "Visor");
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(shell).toContainText("M-114");
  });

  test("[Tier 1] F6-T1-2 Unsaved #mooring-field-tackle_note and #inspection-notes drafts survive all 5 Console positions", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.allowExpectedHttpError(422, "/admin/moorings/");
    let inspectionPosts = 0;
    page.on("request", (req) => {
      if (req.method() === "POST" && req.url().includes(`/admin/moorings/${IDS.mooring114}/inspections`)) {
        inspectionPosts += 1;
      }
    });
    await page.route(`**/api/v1/admin/moorings/${IDS.mooring114}`, async (route) => {
      if (route.request().method() === "PUT") {
        await route.fulfill({
          status: 422,
          contentType: "application/json",
          body: JSON.stringify({ message: "Hold unsaved draft", field: "tackle_note" }),
        });
        return;
      }
      await route.fallback();
    });

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Edit" }).first().click();
    const tackleInput = page.locator("#mooring-field-tackle_note");
    await expect(tackleInput).toBeVisible();
    await tackleInput.fill("Unsaved 650 lb mushroom");

    await page.getByRole("button", { name: "Log inspection" }).click();
    const inspNotes = page.locator("#inspection-notes");
    await expect(inspNotes).toBeVisible();
    await inspNotes.fill("Draft inspection note 114");

    for (const pos of ["Visor", "Retracted", "Left side", "Full down", "Half down"] as const) {
      await selectConsolePosition(page, pos);
    }

    await expect(tackleInput).toHaveValue("Unsaved 650 lb mushroom");
    await expect(inspNotes).toHaveValue("Draft inspection note 114");
    expect(consoleApp.state.moorings.find((m) => m.id === IDS.mooring114)?.fieldValues.tackle_note).toBe(
      "500 lb mushroom, 3/4 in chain",
    );
    expect(inspectionPosts).toBe(0);
  });

  test("[Tier 1] F6-T1-3 Unsaved #grant-specialConditions and permit number draft on AdminReview survives all 5 positions", async ({
    page,
    consoleApp,
  }) => {
    let grantOrProposePosts = 0;
    page.on("request", (req) => {
      if (req.method() === "POST" && /\/admin\/applications\/.+\/(grant|propose)$/.test(req.url())) {
        grantOrProposePosts += 1;
      }
    });

    await consoleApp.gotoTown(`/console/applications/${IDS.appPending}`);
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    const permitInput = page.getByLabel(/Permit number/i);
    const condInput = page.locator("#grant-specialConditions");
    await permitInput.fill("M-2026-888");
    await condInput.fill("Require storm pennant check");

    for (const pos of ["Visor", "Retracted", "Left side", "Full down", "Half down"] as const) {
      await selectConsolePosition(page, pos);
    }

    await expect(permitInput).toHaveValue("M-2026-888");
    await expect(condInput).toHaveValue("Require storm pennant check");
    expect(grantOrProposePosts).toBe(0);
  });

  test("[Tier 1] F6-T1-4 Switching M-114 <-> M-115 keeps unsaved field drafts strictly isolated per record", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.allowExpectedHttpError(422, "/admin/moorings/");
    await page.route("**/api/v1/admin/moorings/*", async (route) => {
      if (route.request().method() === "PUT") {
        await route.fulfill({
          status: 422,
          contentType: "application/json",
          body: JSON.stringify({ message: "Pending validation", field: "tackle_note" }),
        });
        return;
      }
      await route.fallback();
    });

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Edit" }).first().click();
    await page.locator("#mooring-field-tackle_note").fill("M-114 custom draft");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(shell).toContainText("750 lb mushroom, inspected 2026");
    await expect(shell).not.toContainText("M-114 custom draft");

    await page.getByRole("button", { name: "Edit" }).first().click();
    await page.locator("#mooring-field-tackle_note").fill("M-115 custom draft");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(page.locator("#mooring-field-tackle_note")).toHaveValue("M-114 custom draft");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(page.locator("#mooring-field-tackle_note")).toHaveValue("M-115 custom draft");
  });

  test("[Tier 1] F6-T1-5 Switching M-114 <-> M-115 keeps placement/move coordinates isolated per record", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(placementBar).toBeHidden();

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04698");
    await expect(placementBar).toContainText("-70.18252");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04698");
    await expect(placementBar).toContainText("-70.18252");
  });
});

test.describe("F6 Tier 2: Confirm/Cancel Isolation, Cross-Type, Mobile & Cross-Town Scoping", () => {
  test("[Tier 2] F6-T2-1 Confirming M-115 move draft clears only M-115 and leaves M-114 draft untouched", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await expect(placementBar).toContainText("42.04711");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(placementBar).toContainText("42.04698");

    const putDone = page.waitForResponse(
      (res) => res.url().includes(`/admin/moorings/${IDS.mooring115}`) && res.request().method() === "PUT",
    );
    await placementBar.getByRole("button", { name: "Confirm" }).click();
    await putDone;
    await expect(placementBar).toBeHidden();
    await expect(getConsoleLocators(page).shell).toContainText("42.04698");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
    await expect(placementBar).toContainText("-70.18586");
  });

  test("[Tier 2] F6-T2-2 Cancelling M-115 move draft clears only M-115 and keeps M-114 draft active", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await expect(placementBar).toContainText("42.04711");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring115]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.openLowerRight);
    await expect(placementBar).toContainText("42.04698");

    await placementBar.getByRole("button", { name: "Cancel" }).click();
    await expect(placementBar).toBeHidden();
    await expect(getConsoleLocators(page).shell).toContainText("42.04801");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
  });

  test("[Tier 2] F6-T2-3 Cross-type draft isolation between MooringPage M-114 and AdminReview appPending", async ({
    page,
    consoleApp,
  }) => {
    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Log inspection" }).click();
    await page.locator("#inspection-notes").fill("Need chain check");
    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await expect(placementBar).toContainText("42.04711");

    await page.locator("aside#admin-sidebar").getByRole("link", { name: "Permits & applications", exact: true }).click();
    await expect(page).toHaveURL(/\/provincetown\/console\/permits/);
    await page.getByRole("link", { name: /2026-0041/i }).first().click();
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/applications/${IDS.appPending}(?:$|\\?)`));

    await page.getByLabel(/Permit number/i).fill("M-2026-777");
    await page.locator("#grant-specialConditions").fill("Check tackle before May 15");

    await clickChartCoord(page, MOORING_COORDS[IDS.mooring114]);
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(page.locator("#inspection-notes")).toHaveValue("Need chain check");
    await expect(placementBar).toContainText("42.04711");

    await page.goBack({ waitUntil: "commit" });
    await expect(page).toHaveURL(new RegExp(`/provincetown/console/applications/${IDS.appPending}(?:$|\\?)`));
    await expect(page.getByLabel(/Permit number/i)).toHaveValue("M-2026-777");
    await expect(page.locator("#grant-specialConditions")).toHaveValue("Check tackle before May 15");
  });

  test.describe("phone 390x844 draft persistence", () => {
    test.use({ viewport: { width: 390, height: 844 }, hasTouch: true });

    test("[Tier 2] F6-T2-4 Phone 390x844 touch draft persistence across Left side -> Visor -> Half down and chart swap", async ({
      page,
      consoleApp,
    }) => {
      await consoleApp.gotoTown(`/console/applications/${IDS.appPending}`);
      await waitForChartReady(page);
      const { shell } = getConsoleLocators(page);

      const condInput = page.locator("#grant-specialConditions");
      await condInput.fill("Mobile draft note");

      await selectConsolePosition(page, "Left side");
      const pt115 = await getMooringScreenPoint(page, MOORING_COORDS[IDS.mooring115]);
      await page.touchscreen.tap(pt115.x, pt115.y);
      await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring115}$`));
      await expect(shell).toContainText("M-115");

      await page.goBack({ waitUntil: "commit" });
      await expect(page).toHaveURL(new RegExp(`/provincetown/console/applications/${IDS.appPending}$`));
      await selectConsolePosition(page, "Visor");
      await selectConsolePosition(page, "Half down");
      await expect(page.locator("#grant-specialConditions")).toHaveValue("Mobile draft note");
    });
  });

  test("[Tier 2] F6-T2-5 Town-scoped draft isolation across client-side switchContext between provincetown and truro-ma", async ({
    page,
    consoleApp,
  }) => {
    consoleApp.setPersona("super");
    consoleApp.state.townHidden["2500170675"] = false;
    consoleApp.state.authorities.push({
      geoid: "2500170675",
      name: "Truro",
      state: "MA",
      suggestedSlug: "truro-ma",
      coastal: true,
      hidden: false,
      active: true,
      authorityId: "eeeeeeee-eeee-4eee-8eee-000000000002",
      authoritySlug: "truro-ma",
      authorityName: "Truro Harbor",
      primaryColor: "#0ea5e9",
      tier: "standard",
      transactionFeeCents: 0,
      features: { chart: true, townSheet: true, messaging: true, waitlists: true, permits: true },
      researchStatus: "up_to_date",
      needsReviewCount: 0,
    });
    consoleApp.state.municipalities.push({
      id: "eeeeeeee-eeee-4eee-8eee-000000000002",
      slug: "truro-ma",
      name: "Truro Harbor",
      primaryColor: "#0ea5e9",
      logoUrl: null,
      tier: "standard",
      transactionFeeCents: 0,
      features: { chart: true, townSheet: true, messaging: true, waitlists: true, permits: true },
      createdAt: "2026-01-01T00:00:00Z",
    });

    const truroMooring = {
      ...consoleApp.state.moorings.find((m) => m.id === IDS.mooring114)!,
      label: "TR-114",
      fieldValues: { tackle_note: "Truro original tackle" },
    };

    await page.route("**/truro-ma/api/v1/**", async (route) => {
      const url = new URL(route.request().url());
      const path = url.pathname.replace(/^\/truro-ma\/api\/v1/, "");
      if (path === "/tenant") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            ...consoleApp.state.tenant,
            slug: "truro-ma",
            name: "Truro Harbor",
          }),
        });
        return;
      }
      if (path === `/admin/moorings/${IDS.mooring114}`) {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify(truroMooring),
        });
        return;
      }
      if (path === "/map") {
        await route.fulfill({
          status: 200,
          contentType: "application/json",
          body: JSON.stringify({
            settings: { ...consoleApp.state.mapSettings, centerLng: -70.08, centerLat: 42.0 },
            waitlistCount: 0,
            harbors: { type: "FeatureCollection", features: [] },
            approvedWaters: null,
            restrictedAreas: { type: "FeatureCollection", features: [] },
            mooringFields: { type: "FeatureCollection", features: [] },
            moorings: {
              type: "FeatureCollection",
              features: [
                {
                  type: "Feature",
                  geometry: truroMooring.geom,
                  properties: { id: truroMooring.id, label: truroMooring.label, status: truroMooring.status },
                },
              ],
            },
            eelgrass: { type: "FeatureCollection", features: [] },
            mooringBlocks: { type: "FeatureCollection", features: [] },
            structures: { type: "FeatureCollection", features: [] },
            patons: { type: "FeatureCollection", features: [] },
            permitAreas: [],
          }),
        });
        return;
      }
      await route.fallback();
    });

    await page.route("**/api/v1/search*", async (route) => {
      const url = new URL(route.request().url());
      const q = (url.searchParams.get("q") ?? "").toLowerCase();
      const moorings = [
        {
          id: IDS.mooring114,
          label: "M-114",
          status: "available",
          holderName: null,
          vesselName: null,
          permitNumber: null,
          tenantSlug: "provincetown",
          tenantName: "Provincetown Harbor",
          to: `/console/moorings/${IDS.mooring114}`,
          quickAction: { id: "open", label: "Open", to: `/console/moorings/${IDS.mooring114}` },
        },
        {
          id: IDS.mooring114,
          label: "TR-114",
          status: "available",
          holderName: null,
          vesselName: null,
          permitNumber: null,
          tenantSlug: "truro-ma",
          tenantName: "Truro Harbor",
          to: `/console/moorings/${IDS.mooring114}`,
          quickAction: { id: "open", label: "Open", to: `/console/moorings/${IDS.mooring114}` },
        },
      ].filter((m) => !q || m.label.toLowerCase().includes(q));
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ people: [], vessels: [], moorings, slips: [], permits: [] }),
      });
    });

    await consoleApp.gotoTown(`/console/moorings/${IDS.mooring114}`);
    await waitForChartReady(page);
    const { shell, placementBar } = getConsoleLocators(page);
    await expect(shell).toHaveAttribute("data-console-position", "half");

    await page.getByRole("button", { name: "Move mooring" }).click();
    await clickChartCoord(page, WATER_COORDS.validMoveSpot);
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");

    await page.keyboard.press("ControlOrMeta+k");
    const searchDialog = page.getByRole("dialog", { name: "Universal search" });
    await expect(searchDialog).toBeVisible();
    const searchInput = searchDialog.getByRole("combobox");
    await searchInput.fill("TR-114");
    await searchDialog
      .getByRole("link", { name: /TR-114/i })
      .or(searchDialog.getByRole("button", { name: /TR-114/i }))
      .or(searchDialog.getByText(/TR-114/i))
      .first()
      .click();

    await expect(page).toHaveURL(new RegExp(`/truro-ma/console/moorings/${IDS.mooring114}$`));
    await expect(shell).toContainText("TR-114");
    await expect(shell).toContainText("Truro original tackle");
    await expect(placementBar).toBeHidden();

    await page.keyboard.press("ControlOrMeta+k");
    await expect(searchDialog).toBeVisible();
    await searchInput.fill("M-114");
    await searchDialog
      .getByRole("link", { name: /M-114/i })
      .or(searchDialog.getByRole("button", { name: /M-114/i }))
      .or(searchDialog.getByText(/M-114/i))
      .first()
      .click();

    await expect(page).toHaveURL(new RegExp(`/provincetown/console/moorings/${IDS.mooring114}$`));
    await expect(shell).toContainText("M-114");
    await expect(placementBar).toBeVisible();
    await expect(placementBar).toContainText("42.04711");
  });
});
