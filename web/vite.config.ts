import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { sentryVitePlugin } from "@sentry/bundler-plugins/vite";

// Sentry source maps and releases (docs/architecture/observability.md, item 9). Only a build
// with SENTRY_AUTH_TOKEN (a Railway build on staging, a PR, or production) uploads. Then the
// plugin makes hidden source maps, uploads them to pierkeeper-frontend, and deletes them
// from the output, so no source map is public. The release is the commit (VITE_RELEASE),
// the same name that the browser and the server put on their events. Without the token
// (local builds, scripts/check.sh) the plugin is not used.
const release = process.env.VITE_RELEASE;
// The deploy's environment uses the rule of sentryEnvironment (src/lib/sentry.ts): every PR
// environment ("harbormaster-pr-321") is "preview".
// org below is the Sentry organization this build uploads to. The slug is still the
// former company's organization. Change it only when the town moves the projects.
const railwayEnv = (process.env.VITE_SENTRY_ENVIRONMENT ?? "").trim();
const deployEnv = /(^pr-|-pr-)/i.test(railwayEnv) ? "preview" : railwayEnv;
const sentryPlugins =
  process.env.SENTRY_AUTH_TOKEN && release
    ? [
        sentryVitePlugin({
          org: "menantic-aviation",
          project: "pierkeeper-frontend",
          authToken: process.env.SENTRY_AUTH_TOKEN,
          telemetry: false,
          release: {
            name: release,
            deploy: deployEnv ? { env: deployEnv } : undefined,
          },
        }),
      ]
    : [];

export default defineConfig({
  // The Sentry plugin goes after all other plugins (Sentry's instructions).
  plugins: [react(), tailwindcss(), ...sentryPlugins],
  server: {
    proxy: {
      "/api": {
        target: "http://localhost:8080",
        changeOrigin: false,
      },
      // A town's API: /provincetown/api/v1/... The backend strips the town.
      "^/[a-z0-9-]+/api/": { target: "http://localhost:8080", changeOrigin: false },
    },
  },
});
