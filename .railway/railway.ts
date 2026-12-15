import { defineRailway, github, preserve, project, service } from "railway/iac";

// This repository manages ONLY the `web` service (the Go API + embedded SPA).
// harbor-db, buckets, and volumes stay dashboard-managed — see
// https://docs.railway.com/infrastructure-as-code#multi-repo-projects
export const partial = "web";

export default defineRailway((ctx) => {
  // Railway manages temporary previews separately. Only plan permanent sites here.
  const branch = ctx.isEnvironment("production") ? "production"
    : ctx.isEnvironment("staging") ? "staging"
    : ctx.isEnvironment("dev") ? "development" : null;
  if (!branch) throw new Error("Select a permanent environment (dev, staging or production)");

  const web = service("web", {
    source: github("Town-of-Provincetown/pierkeeper", { branch, checkSuites: false }),
    // The multi-stage Dockerfile builds the SPA, embeds it, and produces the
    // static /server + /migrate binaries on a debian-slim + gdal runtime.
    build: {
      builder: "DOCKERFILE",
      dockerfilePath: "backend/Dockerfile",
      // Every push to the connected branch rebuilds — Railway's monorepo
      // auto-detection once stored "/web/**", silently skipping backend pushes.
      // Except a push that changes only words or CI: the image never contains them
      // (.dockerignore drops *.md and docs/), so there is nothing to deploy. A negation
      // works only after an include rule, so "**" stays first.
      watchPatterns: ["**", "!docs/**", "!**/*.md", "!.github/**"],
      buildCommand: null, // stale Railpack leftover; the Dockerfile owns the build
    },
    deploy: {
      sleepApplication: false,
      overlapSeconds: 15,
      drainingSeconds: 30,
      healthcheckPath: "/api/v1/health",
      preDeployCommand: ["/migrate"], // applies embedded migrations before start
      startCommand: "/server",
      restartPolicyType: "ON_FAILURE",
    },
    // Values live only in Railway (secrets never in git — AGENTS.md convention #16);
    // preserve() keeps each environment's stored value untouched.
    env: {
      SITE_ACCESS_SHA256: preserve(),
      SENTRY_DSN: preserve(),
      SENTRY_FRONTEND_DSN: preserve(),
      SENTRY_AUTH_TOKEN: preserve(),
      WORKLOAD_ISSUER_URL: preserve(),
      SOURCE_CHECKER_DISABLED: preserve(),
      PUBLIC_WAITLIST_ENABLED: preserve(),
      ACCESS_KEY_ID: preserve(),
      // Who gets the production alerts (comma-separated; empty = logged only). Set by hand.
      ALERT_EMAILS: preserve(),
      // The Claude credential for insurance certificate reading (set by hand per environment;
      // absent = the feature is off). Listed so a config apply never deletes it.
      ANTHROPIC_API_KEY: preserve(),
      ANTHROPIC_MODEL: preserve(),
      // Claude workload identity federation (non-secret IDs; internal/workloadid).
      ANTHROPIC_FEDERATION_RULE_ID: preserve(),
      ANTHROPIC_ORGANIZATION_ID: preserve(),
      ANTHROPIC_SERVICE_ACCOUNT_ID: preserve(),
      ANTHROPIC_WORKSPACE_ID: preserve(),
      EMAIL_ALLOWLIST: preserve(),
      ENVIRONMENT_BANNER: preserve(),
      INSURANCE_EXTRACTION_DAILY_CAP: preserve(),
      ALLOWED_ORIGINS: preserve(),
      APP_DATABASE_URL: preserve(),
      BUCKET: preserve(),
      DATABASE_URL: preserve(),
      EMAIL_FROM: preserve(),
      ENDPOINT: preserve(),
      ENVIRONMENT: preserve(),
      // Opt-in test sign-in. Values must only be set on a reviewed nonproduction environment.
      TEST_LOGIN_ENABLED: preserve(),
      TEST_LOGIN_ENVIRONMENT_ID: preserve(),
      TEST_LOGIN_REVIEWER_KEY_SHA256: preserve(),
      GITHUB_APP_ID: preserve(),
      GITHUB_APP_INSTALLATION_ID: preserve(),
      GITHUB_APP_PRIVATE_KEY: preserve(),
      GITHUB_WEBHOOK_SECRET: preserve(),
      GITHUB_REPO: preserve(),
      GITHUB_SYNC_DISABLED: branch === "development" ? "true" : preserve(),
      HARBOR_APP_DB_PASSWORD: preserve(),
      PLATFORM_HOST: preserve(),
      PREVIEW_ADMIN_EMAILS: preserve(),
      POSTMARK_API_TOKEN: preserve(),
      POSTMARK_WEBHOOK_SECRET: preserve(),
      REGION: preserve(),
      SECRET_ACCESS_KEY: preserve(),
      STRIPE_PUBLISHABLE_KEY: preserve(),
      STRIPE_SECRET_KEY: preserve(),
      STRIPE_V2_WEBHOOK_SECRET: preserve(),
      STRIPE_WEBHOOK_SECRET: preserve(),
      // Base64 32-byte key for authenticator secrets (#632). Each Railway environment has its own;
      // the server does not start without it. Never copy it between staging and production.
      TWO_FACTOR_ENCRYPTION_KEY: preserve(),
    },
  });
  return project("pierkeeper", {
    resources: [web],
  });
});
