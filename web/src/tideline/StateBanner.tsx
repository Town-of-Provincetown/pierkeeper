import type { ReactNode } from "react";
import { Link } from "react-router";
import { useAuth } from "../auth/AuthProvider";
import {
  can,
  isTownAdmin,
  PERMISSION_RECORD_SALES,
  PERMISSION_SEND_MESSAGES,
} from "../auth/permissions";
import { contextHref, useContextSlug } from "../tenant/context";
import { useTenant } from "../tenant/TenantThemeProvider";
import { StateGlyph, type TidelineState } from "./StateGlyph";

export type StateBannerTone = "action" | "alert" | "neutral" | "info";

export type DetailsCapabilityKey =
  | "canSendMessages"
  | "canIssuePermits"
  | "canManageWaitlists"
  | "canViewChart"
  | "isTownAdmin";

export type AuthorityFeatureKey = "messaging" | "permits" | "waitlists" | "chart";

export interface DetailsCapabilities {
  municipalitySlug: string | null;
  municipalityName: string | null;
  canSendMessages: boolean;
  canIssuePermits: boolean;
  canManageWaitlists: boolean;
  canViewChart: boolean;
  isTownAdmin: boolean;
  isSupportView: boolean;
  messagingEnabled: boolean;
  permitsEnabled: boolean;
  waitlistsEnabled: boolean;
  chartEnabled: boolean;
}

export interface StateBannerAction {
  label: string;
  onClick?: () => void;
  to?: string;
  /** Optional app path resolved against the active /<slug> municipality context. */
  contextPath?: string;
  variant?: "primary" | "secondary";
  disabled?: boolean;
  requiredCapability?: DetailsCapabilityKey;
}

export interface StateBannerItem {
  id: string;
  tone: StateBannerTone;
  title: string;
  description?: ReactNode;
  glyphState?: TidelineState;
  glyphLabel?: string;
  role?: "note" | "status" | "region";
  ariaLabel?: string;
  actions?: readonly StateBannerAction[];
  /** Show only when this capability is true. */
  requiredCapability?: DetailsCapabilityKey;
  /** Show only when this capability is false (for capability-off notices). */
  whenCapabilityMissing?: DetailsCapabilityKey;
}

export interface StateBannerProps {
  tone?: StateBannerTone;
  title: string;
  description?: ReactNode;
  glyphState?: TidelineState;
  glyphLabel?: string;
  role?: "note" | "status" | "region";
  ariaLabel?: string;
  actions?: readonly StateBannerAction[];
  capabilities?: DetailsCapabilities;
  className?: string;
}

const TONE_CLASS: Readonly<Record<StateBannerTone, string>> = {
  action:
    "rounded-xl border border-tideline-line border-l-[3px] border-l-tideline-magenta bg-tideline-paper p-4 text-tideline-abyss",
  alert: "tideline-hatch-magenta rounded-xl p-4",
  neutral: "tideline-hatch-neutral rounded-xl p-4",
  info: "rounded-xl border border-tideline-line border-l-[3px] border-l-tideline-slate bg-tideline-paper p-4 text-tideline-abyss",
};

const PRIMARY_ACTION_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-transparent bg-tideline-magenta px-3.5 py-2 text-xs font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-10 motion-reduce:transition-none";

const SECONDARY_ACTION_CLASS =
  "inline-flex min-h-11 items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-3 py-2 text-xs font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:min-h-10 motion-reduce:transition-none";

/**
 * Format a slug such as "new-bedford" as "New Bedford" when no tenant display name exists yet.
 */
function formatSlugFallback(slug: string): string {
  return slug
    .split("-")
    .filter(Boolean)
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(" ");
}

/**
 * Resolve a readable municipality label from tenant brand context or the active /<slug> route.
 */
export function resolveMunicipalityLabel(
  context: Pick<DetailsCapabilities, "municipalityName" | "municipalitySlug">,
): string {
  const name = context.municipalityName?.trim();
  if (name) return name;
  const slug = context.municipalitySlug?.trim();
  if (slug) return formatSlugFallback(slug);
  return "this municipality";
}

/**
 * Read server capabilities and active municipality context from route/brand and auth providers.
 */
export function useDetailsCapabilities(): DetailsCapabilities {
  const tenant = useTenant();
  const routeSlug = useContextSlug();
  const { me } = useAuth();

  const municipalitySlug = tenant?.slug ?? routeSlug ?? null;
  const municipalityName = tenant?.name ?? null;
  const features = tenant?.features;

  const messagingEnabled = features?.messaging !== false;
  const permitsEnabled = features?.permits !== false;
  const waitlistsEnabled = features?.waitlists !== false;
  const chartEnabled = features?.chart !== false;

  const adminHere = isTownAdmin(me);
  const isSupportView = Boolean(
    me?.isPlatformAdmin && me.realm !== "platform" && me.role !== "admin",
  );

  return {
    municipalitySlug,
    municipalityName,
    canSendMessages: messagingEnabled && (!adminHere || can(me, PERMISSION_SEND_MESSAGES)),
    canIssuePermits: permitsEnabled && adminHere && can(me, PERMISSION_RECORD_SALES),
    canManageWaitlists: waitlistsEnabled && adminHere,
    canViewChart: chartEnabled,
    isTownAdmin: adminHere,
    isSupportView,
    messagingEnabled,
    permitsEnabled,
    waitlistsEnabled,
    chartEnabled,
  };
}

/**
 * Filter banner actions against the active server capabilities.
 */
export function filterBannerActions(
  actions: readonly StateBannerAction[] | undefined,
  capabilities: DetailsCapabilities,
): readonly StateBannerAction[] {
  if (!actions || actions.length === 0) return [];
  return actions.filter((action) => {
    if (!action.requiredCapability) return true;
    return capabilities[action.requiredCapability];
  });
}

function renderBannerAction(
  action: StateBannerAction,
  capabilities: DetailsCapabilities,
) {
  const cls =
    action.variant === "primary" ? PRIMARY_ACTION_CLASS : SECONDARY_ACTION_CLASS;

  if (action.contextPath) {
    const href = contextHref(capabilities.municipalitySlug, action.contextPath);
    return (
      <a key={action.label} href={href} className={cls}>
        {action.label}
      </a>
    );
  }

  if (action.to) {
    return (
      <Link key={action.label} to={action.to} className={cls}>
        {action.label}
      </Link>
    );
  }

  return (
    <button
      key={action.label}
      type="button"
      disabled={action.disabled}
      onClick={action.onClick}
      className={cls}
    >
      {action.label}
    </button>
  );
}

const DEFAULT_STANDALONE_CAPABILITIES: DetailsCapabilities = {
  municipalitySlug: null,
  municipalityName: null,
  canSendMessages: true,
  canIssuePermits: true,
  canManageWaitlists: true,
  canViewChart: true,
  isTownAdmin: true,
  isSupportView: false,
  messagingEnabled: true,
  permitsEnabled: true,
  waitlistsEnabled: true,
  chartEnabled: true,
};

/**
 * Render one persistent Tideline state banner above FactsBox.
 */
export function StateBanner({
  tone = "info",
  title,
  description,
  glyphState,
  glyphLabel,
  role = "note",
  ariaLabel,
  actions,
  capabilities = DEFAULT_STANDALONE_CAPABILITIES,
  className,
}: StateBannerProps) {
  const visibleActions = filterBannerActions(actions, capabilities);

  return (
    <div
      role={role}
      aria-label={ariaLabel ?? title}
      className={[
        TONE_CLASS[tone],
        "flex flex-wrap items-center justify-between gap-3",
        className,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex flex-wrap items-center gap-2.5">
          {glyphState && (
            <StateGlyph
              state={glyphState}
              label={glyphLabel}
              size="sm"
              className="shrink-0"
            />
          )}
          <p className="text-sm font-semibold">{title}</p>
        </div>
        {description && (
          <div className="text-xs leading-relaxed opacity-90">{description}</div>
        )}
      </div>

      {visibleActions.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          {visibleActions.map((action) => renderBannerAction(action, capabilities))}
        </div>
      )}
    </div>
  );
}

export interface StateBannerGroupProps {
  items?: readonly StateBannerItem[];
  /** Include the Superuser support-view banner when viewing a municipality without a local grant. */
  includeSupportBanner?: boolean;
  /** Municipality features to surface when disabled by the server. */
  checkedFeatures?: readonly AuthorityFeatureKey[];
  capabilities?: DetailsCapabilities;
  className?: string;
}

const FEATURE_OFF_MESSAGES: Readonly<
  Record<AuthorityFeatureKey, { title: (town: string) => string; description: string }>
> = {
  messaging: {
    title: (town) => `Messaging is off in ${town}.`,
    description: "Staff and owners cannot send new messages here while messaging is disabled.",
  },
  permits: {
    title: (town) => `Permits are off in ${town}.`,
    description: "Staff cannot issue or renew permits while permits are disabled.",
  },
  waitlists: {
    title: (town) => `Waitlists are off in ${town}.`,
    description: "Waitlist offers and queue actions stay disabled for this municipality.",
  },
  chart: {
    title: (town) => `Chart previews are off in ${town}.`,
    description: "Map previews stay hidden until the municipality enables the chart.",
  },
};

/**
 * Render all active capability-driven state banners above FactsBox.
 */
export function StateBannerGroup({
  items = [],
  includeSupportBanner = false,
  checkedFeatures = [],
  capabilities: capabilitiesProp,
  className,
}: StateBannerGroupProps) {
  const inferredCapabilities = useDetailsCapabilities();
  const capabilities = capabilitiesProp ?? inferredCapabilities;
  const municipalityLabel = resolveMunicipalityLabel(capabilities);

  const resolvedItems: StateBannerItem[] = [];

  if (includeSupportBanner && capabilities.isSupportView) {
    resolvedItems.push({
      id: "support-view",
      tone: "alert",
      role: "status",
      ariaLabel: "Support view",
      title: `Support view · ${municipalityLabel}`,
      description:
        "You are viewing this municipality as a Superuser without a local town record. Every view is logged.",
    });
  }

  for (const feature of checkedFeatures) {
    const enabled =
      feature === "messaging"
        ? capabilities.messagingEnabled
        : feature === "permits"
          ? capabilities.permitsEnabled
          : feature === "waitlists"
            ? capabilities.waitlistsEnabled
            : capabilities.chartEnabled;

    if (!enabled) {
      const msg = FEATURE_OFF_MESSAGES[feature];
      resolvedItems.push({
        id: `feature-off-${feature}`,
        tone: "neutral",
        role: "note",
        ariaLabel: msg.title(municipalityLabel),
        title: msg.title(municipalityLabel),
        description: msg.description,
      });
    }
  }

  for (const item of items) {
    if (item.requiredCapability && !capabilities[item.requiredCapability]) {
      continue;
    }
    if (item.whenCapabilityMissing && capabilities[item.whenCapabilityMissing]) {
      continue;
    }
    resolvedItems.push(item);
  }

  if (resolvedItems.length === 0) return null;

  return (
    <div
      data-testid="details-state-banners"
      className={["space-y-3", className].filter(Boolean).join(" ")}
    >
      {resolvedItems.map((item) => (
        <StateBanner
          key={item.id}
          tone={item.tone}
          title={item.title}
          description={item.description}
          glyphState={item.glyphState}
          glyphLabel={item.glyphLabel}
          role={item.role}
          ariaLabel={item.ariaLabel}
          actions={item.actions}
          capabilities={capabilities}
        />
      ))}
    </div>
  );
}
