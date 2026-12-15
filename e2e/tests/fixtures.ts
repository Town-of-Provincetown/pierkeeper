import { test as base, expect, type Page } from "@playwright/test";

// Every page must load without a script error. A test fails when the page throws.
export const test = base.extend<{ errors: string[] }>({
  errors: async ({ page }, use) => {
    const errors: string[] = [];
    page.on("pageerror", (e) => errors.push(e.message));
    await use(errors);
    expect(errors, "script errors on the page").toEqual([]);
  },
});
export { expect };

// titlePattern matches the page title after an optional non-production "[<site>] " prefix
// added by usePageTitle from <meta name="site">.
export function titlePattern(name: string | RegExp): RegExp {
  return typeof name === "string" ? new RegExp(`^(?:\\[[^\\]]+\\] )?${escape(name)}`) : name;
}

// waitForTitle waits until usePageTitle has run: the title starts with the page's name.
export async function waitForTitle(page: Page, name: string | RegExp) {
  await expect(page).toHaveTitle(titlePattern(name));
}

function escape(s: string) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}
