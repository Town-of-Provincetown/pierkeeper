import { defineConfig, devices } from "@playwright/test";

// Smoke tests against a DEPLOYED site (staging, a PR review environment, or production).
// They never start a server. The workflow .github/workflows/smoke.yml sets:
//   SMOKE_TENANT_URL  a municipality's address, e.g. https://staging.pierkeeper.com/provincetown
//   SMOKE_APEX_URL    the platform site (optional), e.g. https://staging.pierkeeper.com
// Playwright resolves page.goto("/x") against the ORIGIN of baseURL, so the town's path is lost.
// The tests build each town address from SMOKE_TENANT_URL instead.
//   SMOKE_EMAIL / SMOKE_PASSWORD  a staging-only test account (optional; never on production)
export default defineConfig({
  testDir: "./tests",
  timeout: 60_000,
  expect: { timeout: 15_000 },
  retries: process.env.CI ? 1 : 0,
  workers: 1,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: {
    baseURL: process.env.SMOKE_TENANT_URL,
    httpCredentials: process.env.SITE_USER && process.env.SITE_KEY && process.env.SMOKE_APEX_URL
      ? { username: process.env.SITE_USER, password: process.env.SITE_KEY, origin: process.env.SMOKE_APEX_URL }
      : undefined,
    trace: process.env.SITE_KEY ? "off" : "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
});
