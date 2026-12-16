#!/usr/bin/env node

import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import process from "node:process";
import { fileURLToPath } from "node:url";

const DEFAULT_TENANT_URL = "https://staging.pierkeeper.com/provincetown";

function printHelp() {
  console.log(`Usage: node scripts/run-gh151-responsive.mjs [options]

Run the read-only PierKeeper #151 responsive verification suite at 1440x900 and 390x844.

Options:
  --tenant-url <url>       Town base URL (default: SMOKE_TENANT_URL or ${DEFAULT_TENANT_URL})
  --apex-url <url>         Platform root URL (default: SMOKE_APEX_URL or origin of tenant URL)
  --screenshot-dir <dir>   Save viewport PNG screenshots into this directory
  --report-json <path>     Write structured JSON report to this path
  --strict-touch-targets   Fail on pre-existing shell/MapLibre controls below 44px at 390x844
  -h, --help               Show this help message
`);
}

function assertHttpUrl(flag, value) {
  let parsed;
  try {
    parsed = new URL(value);
  } catch {
    throw new Error(`Invalid URL for ${flag}: ${value}`);
  }
  if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
    throw new Error(`Invalid URL protocol for ${flag}: ${value}`);
  }
  return parsed;
}

function parseArgs(argv) {
  const opts = {
    tenantUrl: process.env.SMOKE_TENANT_URL?.trim() || DEFAULT_TENANT_URL,
    apexUrl: process.env.SMOKE_APEX_URL?.trim() || "",
    screenshotDir: process.env.E2E_SCREENSHOT_DIR?.trim() || "",
    reportJson: process.env.E2E_REPORT_JSON?.trim() || "",
    strictTouchTargets:
      process.env.GH151_STRICT_TOUCH_TARGETS === "1" ||
      process.env.GH151_STRICT_TOUCH_TARGETS === "true",
    help: false,
  };

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "-h" || arg === "--help") {
      opts.help = true;
      return opts;
    }
    if (arg === "--strict-touch-targets") {
      opts.strictTouchTargets = true;
      continue;
    }
    const readValue = (flag) => {
      const next = argv[i + 1];
      if (!next || !next.trim() || next.startsWith("--")) {
        throw new Error(`Missing value for ${flag}`);
      }
      i++;
      return next.trim();
    };
    const readEqualsValue = (flag, rawArg) => {
      const value = rawArg.slice(flag.length + 1).trim();
      if (!value) {
        throw new Error(`Missing value for ${flag}`);
      }
      return value;
    };
    if (arg === "--tenant-url") {
      opts.tenantUrl = readValue(arg);
    } else if (arg.startsWith("--tenant-url=")) {
      opts.tenantUrl = readEqualsValue("--tenant-url", arg);
    } else if (arg === "--apex-url") {
      opts.apexUrl = readValue(arg);
    } else if (arg.startsWith("--apex-url=")) {
      opts.apexUrl = readEqualsValue("--apex-url", arg);
    } else if (arg === "--screenshot-dir") {
      opts.screenshotDir = readValue(arg);
    } else if (arg.startsWith("--screenshot-dir=")) {
      opts.screenshotDir = readEqualsValue("--screenshot-dir", arg);
    } else if (arg === "--report-json") {
      opts.reportJson = readValue(arg);
    } else if (arg.startsWith("--report-json=")) {
      opts.reportJson = readEqualsValue("--report-json", arg);
    } else if (arg === "--") {
      continue;
    } else {
      throw new Error(`Unknown option: ${arg}`);
    }
  }

  const parsedTenant = assertHttpUrl("--tenant-url", opts.tenantUrl);
  if (opts.apexUrl) {
    assertHttpUrl("--apex-url", opts.apexUrl);
  } else {
    opts.apexUrl = parsedTenant.origin;
  }
  return opts;
}

function formatSummary(report) {
  const lines = [];
  lines.push("");
  lines.push("=== PierKeeper #151 Responsive Verification Summary ===");
  lines.push(`Tenant URL: ${report.tenantUrl}`);
  lines.push(`Apex URL:   ${report.apexUrl}`);
  lines.push(`Auth mode:  ${report.authMode} (role: ${report.authRole ?? "none"})`);
  lines.push(`Strict 44px touch targets: ${report.strictTouchTargets ? "enabled" : "gh151-only"}`);

  const h = report.health ?? {};
  lines.push(
    `Health: apex=${h.apex ? `${h.apex.status}/${h.apex.ok ? "ok" : "fail"}` : "n/a"}, ` +
      `tenant=${h.tenant ? `${h.tenant.status}/${h.tenant.ok ? "ok" : "fail"}` : "n/a"}` +
      (h.provincetownRedirect
        ? `, redirect=${h.provincetownRedirect.status}->${h.provincetownRedirect.location ?? "none"}`
        : ""),
  );

  const routes = Array.isArray(report.routes) ? report.routes : [];
  const executed = routes.filter((r) => r.status !== "skipped");
  const skipped = routes.filter((r) => r.status === "skipped");

  lines.push("");
  lines.push(`Executed routes (${executed.length}):`);
  lines.push(
    "| Route | Group | Status | 1440x900 Overflow | 390x844 Overflow | Errors (page/5xx/console) | 390px <44px (baseline / #151) |",
  );
  lines.push("|---|---|---|---|---|---|---|");

  const screenshots = [];
  for (const r of executed) {
    const v1440 = r.viewports?.["1440x900"];
    const v390 = r.viewports?.["390x844"];
    const ov1440 = v1440 ? `${v1440.scrollWidth}/${v1440.innerWidth}` : "n/a";
    const ov390 = v390 ? `${v390.scrollWidth}/${v390.innerWidth}` : "n/a";
    const pageErrs = (v1440?.pageErrors?.length ?? 0) + (v390?.pageErrors?.length ?? 0);
    const srvErrs = (v1440?.serverErrors?.length ?? 0) + (v390?.serverErrors?.length ?? 0);
    const conErrs =
      (v1440?.unexpectedConsoleErrors?.length ?? 0) +
      (v390?.unexpectedConsoleErrors?.length ?? 0);
    const baseSmall = v390?.baselineSmallTargets?.length ?? 0;
    const totalTouch = v390?.touchTargetCount ?? 0;
    const gh151Small = v390?.gh151SmallTargets?.length ?? 0;
    if (v1440?.screenshotPath) screenshots.push(v1440.screenshotPath);
    if (v390?.screenshotPath) screenshots.push(v390.screenshotPath);
    lines.push(
      `| ${r.route} | ${r.group} | ${r.status.toUpperCase()} | ${ov1440} | ${ov390} | ${pageErrs}/${srvErrs}/${conErrs} | ${baseSmall}/${totalTouch} / ${gh151Small} |`,
    );
  }

  lines.push("");
  lines.push(`Skipped / gated routes (${skipped.length}):`);
  if (skipped.length === 0) {
    lines.push("  (none)");
  } else {
    for (const r of skipped) {
      lines.push(`  - ${r.route} [${r.group}]: ${r.skipReason ?? "skipped"}`);
    }
  }

  if (screenshots.length > 0) {
    lines.push("");
    lines.push(`Screenshots captured (${screenshots.length}):`);
    for (const s of screenshots) {
      lines.push(`  - ${s}`);
    }
  }

  return lines.join("\n");
}

function main() {
  let opts;
  try {
    opts = parseArgs(process.argv.slice(2));
  } catch (err) {
    console.error(`Error: ${err instanceof Error ? err.message : String(err)}`);
    printHelp();
    process.exit(2);
  }

  if (opts.help) {
    printHelp();
    process.exit(0);
  }

  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  const e2eDir = path.resolve(scriptDir, "..");

  let tempDir = "";
  let effectiveReportPath = opts.reportJson ? path.resolve(opts.reportJson) : "";
  if (!effectiveReportPath) {
    tempDir = fs.mkdtempSync(path.join(os.tmpdir(), "gh151-responsive-"));
    effectiveReportPath = path.join(tempDir, "report.json");
  } else if (fs.existsSync(effectiveReportPath)) {
    fs.rmSync(effectiveReportPath, { force: true });
  }

  const env = {
    ...process.env,
    SMOKE_TENANT_URL: opts.tenantUrl,
    SMOKE_APEX_URL: opts.apexUrl,
    E2E_REPORT_JSON: effectiveReportPath,
  };
  if (opts.screenshotDir) {
    env.E2E_SCREENSHOT_DIR = path.resolve(opts.screenshotDir);
  }
  if (opts.strictTouchTargets) {
    env.GH151_STRICT_TOUCH_TARGETS = "1";
  }

  let exitCode = 1;
  try {
    const child = spawnSync(
      "pnpm",
      ["exec", "playwright", "test", "tests/gh151-responsive.spec.ts"],
      {
        cwd: e2eDir,
        env,
        stdio: "inherit",
      },
    );
    exitCode = child.status ?? 1;

    if (fs.existsSync(effectiveReportPath)) {
      const parsed = JSON.parse(fs.readFileSync(effectiveReportPath, "utf8"));
      console.log(formatSummary(parsed));
    } else {
      console.warn("Warning: Playwright did not produce a JSON report file.");
    }
  } finally {
    if (tempDir) {
      fs.rmSync(tempDir, { recursive: true, force: true });
    }
  }

  process.exit(exitCode);
}

main();
