import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// The tests of the root context (no town): the platform pages and the root base.
const ROOT_TESTS = [
  "src/tenant/base.root.test.ts",
  "src/nav/AdminBar.root.test.tsx",
  "src/nav/ConsoleShell.root.test.tsx",
  "src/compliance/*.test.tsx",
  "src/tracker/*.test.tsx",
  "src/pages/Municipalities.test.tsx",
  "src/pages/Municipality*.test.tsx",
  "src/pages/AuthorityCompare.test.tsx",
  "src/pages/Landing.test.tsx",
  "src/pages/Landing.map.test.tsx",
  "src/pages/Region.test.tsx",
  // The sign-in pages are only at the root (a town sends its visitor there with ?next=).
  "src/pages/Login.test.tsx",
  "src/pages/LoginPasskey.test.tsx",
  "src/pages/SetPassword.test.tsx",
  "src/pages/Register.test.tsx",
  // The moves between the root and a town, through the real ContextShell and App.
  "src/tenant/ContextShell.moves.test.tsx",
];

// A standalone vitest config does NOT inherit vite.config.ts's plugins, so the
// React plugin must be registered here too — otherwise JSX won't transform.
export default defineConfig({
  plugins: [react()],
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["src/test/setup.ts"],
    css: false,
    // A test must outlive the longest wait inside it. asyncUtilTimeout (setup.ts) is 5s, so
    // this has to exceed that, or the test dies first and reports a timeout instead of the
    // useful "Unable to find X" with the rendered DOM.
    testTimeout: 15000,
    hookTimeout: 15000,
    // Coverage floors, enforced by CI (`vitest run --coverage`). Vitest 4+ measures with
    // AST-aware v8 remapping: it counts executable statements, not every source line (8,099
    // lines where Vitest 2 counted 21,341), so JSX markup no longer reads as covered just by
    // rendering. The same code and tests measured 91.1/91.1/83.3/76.9 under Vitest 2 and
    // 85.1/82.7/76.3/80.5 (lines/statements/branches/functions) under Vitest 5 on
    // 2026-10-25; the floors were re-based to the new method then, not lowered for a change.
    // Raise them when coverage rises; never lower them to make a change pass (AGENTS.md,
    // convention #17).
    // Two projects, each with its own jsdom URL. Give jsdom a real origin so the API
    // client's relative base resolves to an absolute URL (undici's Request can't resolve a
    // bare path). The app reads the town from the first path segment, as in production:
    //   town  runs inside /provincetown (the default; every page of a municipality)
    //   root  runs at / (the platform pages: no town, the API at /api/v1)
    // Each file runs in one project only. Coverage (below) counts both projects.
    projects: [
      {
        extends: true,
        test: {
          name: "town",
          include: ["src/**/*.test.{ts,tsx}"],
          exclude: ROOT_TESTS,
          environmentOptions: { jsdom: { url: "http://localhost/provincetown/" } },
        },
      },
      {
        extends: true,
        test: {
          name: "root",
          include: ROOT_TESTS,
          environmentOptions: { jsdom: { url: "http://localhost/" } },
        },
      },
    ],
    coverage: {
      provider: "v8",
      include: ["src/**"],
      exclude: ["src/**/*.test.*", "src/test/**"],
      reporter: ["text-summary", "lcov"],
      thresholds: { lines: 85, statements: 82, branches: 76, functions: 80 },
    },
  },
});
