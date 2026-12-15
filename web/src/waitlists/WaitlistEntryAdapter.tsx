import { useState } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { useFlash } from "../flash/FlashProvider";
import { apiCall } from "../lib/apiCall";
import { DetailsCard } from "../tideline/DetailsLayout";
import { fmtDateTime } from "../record/format";
import type { StateBannerItem } from "../tideline/StateBanner";
import { StateGlyph, type TidelineState } from "../tideline/StateGlyph";
import { PublicWaitlistEntryControls, type WaitlistRedactedField } from "./PublicWaitlistControls";

type PermitView = components["schemas"]["PermitView"];
type WaitlistOfferEvent = components["schemas"]["WaitlistOfferEvent"];

export function isWaitlistStatus(status?: string | null): boolean {
  return status === "waitlisted" || status === "offered";
}

function offerOutcomeGlyph(outcome: WaitlistOfferEvent["outcome"]): {
  state: TidelineState;
  label: string;
} {
  switch (outcome) {
    case "offered":
      return { state: "offered", label: "Offered" };
    case "accepted":
      return { state: "held", label: "Accepted" };
    case "declined_stay":
      return { state: "asked_for", label: "Declined · Kept place" };
    case "declined_leave":
      return { state: "open", label: "Declined · Left list" };
  }
}

function offerActorLabel(ev: WaitlistOfferEvent): string {
  if (ev.actorName) return ev.actorName;
  switch (ev.actorKind) {
    case "harbormaster":
      return "Harbormaster";
    case "applicant":
      return "Applicant";
    default:
      return "System";
  }
}

/**
 * Displays chronological offer and response transitions from server application events.
 */
export function WaitlistOfferHistoryCard({
  offerHistory,
}: {
  offerHistory: readonly WaitlistOfferEvent[];
}) {
  return (
    <DetailsCard title="Offer history" headingId="offer-history-heading" className="space-y-3">
      {offerHistory.length === 0 ? (
        <p className="text-sm text-tideline-slate">No offers made yet.</p>
      ) : (
        <ol aria-label="Offer history" className="space-y-2.5">
          {offerHistory.map((ev, idx) => {
            const glyph = offerOutcomeGlyph(ev.outcome);
            return (
              <li
                key={`${ev.outcome}-${ev.at}-${idx}`}
                className="rounded-xl border border-tideline-line bg-tideline-paper px-3.5 py-2.5 space-y-1"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <StateGlyph state={glyph.state} label={glyph.label} size="sm" />
                  <time dateTime={ev.at} className="tideline-tabular text-xs text-tideline-muted">
                    {fmtDateTime(ev.at)}
                  </time>
                </div>
                <div className="text-sm font-medium text-tideline-abyss">{ev.summary}</div>
                <div className="text-xs text-tideline-muted">{offerActorLabel(ev)}</div>
              </li>
            );
          })}
        </ol>
      )}
    </DetailsCard>
  );
}

/**
 * Allows the applicant holding an offered waitlist spot to accept, decline and stay, or leave.
 */
export function CustomerOfferResponseCard({
  applicationId,
  locationLabel,
  isMooring,
  onChanged,
}: {
  applicationId: string;
  locationLabel?: string | null;
  isMooring?: boolean;
  onChanged: () => Promise<void> | void;
}) {
  const flash = useFlash();
  const [submitting, setSubmitting] = useState<"accept" | "stay" | "leave" | null>(null);

  async function respond(action: "accept" | "stay" | "leave") {
    setSubmitting(action);
    try {
      const fn =
        action === "accept"
          ? () => api.POST("/applications/{id}/accept-offer", { params: { path: { id: applicationId } } })
          : () =>
              api.POST("/applications/{id}/decline-offer", {
                params: { path: { id: applicationId } },
                body: { stay: action === "stay" },
              });
      const success =
        action === "accept"
          ? isMooring
            ? "Accepted — the harbormaster will finalize your mooring."
            : "Accepted — your permit has been granted."
          : action === "stay"
            ? "You kept your place on the waitlist."
            : "You've been removed from the waitlist.";
      await apiCall(fn, {
        flash,
        success,
        errors: {
          403: "This offer belongs to another account.",
          409: "This offer can't be changed right now. Reload the page.",
        },
        onSuccess: () => onChanged(),
      });
    } finally {
      setSubmitting(null);
    }
  }

  return (
    <div id="customer-offer-card">
      <DetailsCard
        title="Your offer"
        headingId="customer-offer-heading"
        className="border-tideline-line border-l-[3px] border-l-tideline-magenta space-y-3"
      >
        <p className="text-sm text-tideline-abyss">
          {locationLabel
            ? `A spot is reserved for you at ${locationLabel}.`
            : "A spot is available for your application."}
        </p>
        <ul className="space-y-1 text-xs text-tideline-slate">
          <li>Accept offer to move forward with this spot.</li>
          <li>Decline (stay on list) to keep your waiting date and queue position.</li>
          <li>Decline (remove me) to withdraw from this waitlist.</li>
        </ul>
        <div className="flex flex-col gap-2 pt-1 sm:flex-row sm:flex-wrap">
          <button
            type="button"
            disabled={submitting !== null}
            onClick={() => void respond("accept")}
            className="inline-flex min-h-11 w-full items-center justify-center rounded-lg bg-tideline-magenta px-4 py-2 text-sm font-semibold text-white transition-colors hover:bg-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:w-auto motion-reduce:transition-none"
          >
            {submitting === "accept" ? "Accepting…" : "Accept offer"}
          </button>
          <button
            type="button"
            disabled={submitting !== null}
            onClick={() => void respond("stay")}
            className="inline-flex min-h-11 w-full items-center justify-center rounded-lg border border-tideline-line bg-tideline-paper px-4 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:w-auto motion-reduce:transition-none"
          >
            {submitting === "stay" ? "Saving…" : "Decline (stay on list)"}
          </button>
          <button
            type="button"
            disabled={submitting !== null}
            onClick={() => void respond("leave")}
            className="inline-flex min-h-11 w-full items-center justify-center rounded-lg border border-[#EBC3DA] bg-tideline-paper px-4 py-2 text-sm font-medium text-tideline-magenta-hover transition-colors hover:bg-[#FBF0F6] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta disabled:opacity-50 sm:w-auto motion-reduce:transition-none"
          >
            {submitting === "leave" ? "Removing…" : "Decline (remove me)"}
          </button>
        </div>
      </DetailsCard>
    </div>
  );
}

/**
 * Admin inline public waitlist suppression and field redaction card inside Entry Details.
 */
export function AdminPublicWaitlistCard({
  applicationId,
  label,
  suppressed,
  redactedFields,
  brand,
  onEntryChange,
}: {
  applicationId: string;
  label: string;
  suppressed: boolean;
  redactedFields: readonly WaitlistRedactedField[];
  brand: string;
  onEntryChange: (
    applicationId: string,
    next: { suppressed: boolean; redactedFields: WaitlistRedactedField[] },
  ) => void;
}) {
  return (
    <DetailsCard title="Public waitlist" headingId="public-waitlist-heading" className="space-y-3">
      <PublicWaitlistEntryControls
        entryId={applicationId}
        label={label}
        suppressed={suppressed}
        redactedFields={redactedFields}
        brand={brand}
        onEntryChange={onEntryChange}
      />
      <p className="text-xs text-tideline-muted">
        Public /waitlists hides suppressed rows and never links to private record identifiers.
      </p>
    </DetailsCard>
  );
}

/**
 * Builds top Tideline status and action banners for waitlisted or offered applications.
 */
export function buildWaitlistBanners({
  asAdmin,
  viewerIsHolder,
  view,
  positionText,
  waitingSinceText,
  offering,
  onOfferSpot,
}: {
  asAdmin: boolean;
  viewerIsHolder: boolean;
  view: PermitView;
  positionText: string | null;
  waitingSinceText: string;
  offering: boolean;
  onOfferSpot: () => void;
}): StateBannerItem[] {
  if (!isWaitlistStatus(view.status)) return [];

  if (asAdmin) {
    if (view.status === "waitlisted") {
      return [
        {
          id: "waitlist-admin-waitlisted",
          tone: "action",
          role: "status",
          glyphState: "asked_for",
          glyphLabel: "Waitlisted",
          title: positionText ? `Waitlisted · ${positionText}` : "Waitlisted",
          description: `Waiting since ${waitingSinceText}. Offer a spot when one opens.`,
          actions: view.applicationId
            ? [
                {
                  label: offering ? "Offering…" : "Offer spot",
                  variant: "primary",
                  requiredCapability: "canManageWaitlists",
                  disabled: offering,
                  onClick: onOfferSpot,
                },
              ]
            : undefined,
        },
      ];
    }

    const offeredLabel =
      view.location?.kind === "mooring" && view.location.label
        ? `Offered · Mooring ${view.location.label}`
        : view.location?.label
          ? `Offered · ${view.location.label}`
          : "Spot offered";
    return [
      {
        id: "waitlist-admin-offered",
        tone: "action",
        role: "status",
        glyphState: "offered",
        glyphLabel: "Offered",
        title: positionText ? `${offeredLabel} (${positionText})` : offeredLabel,
        description: "Awaiting the applicant's response.",
      },
    ];
  }

  if (!viewerIsHolder) return [];

  if (view.status === "offered") {
    return [
      {
        id: "waitlist-customer-offered",
        tone: "action",
        role: "status",
        glyphState: "offered",
        glyphLabel: "Spot offered",
        title:
          view.location?.kind === "mooring" && view.location.label
            ? `Spot offered · Mooring ${view.location.label}`
            : "A spot is available for you",
        description: "Accept the offer below, or decline to keep or leave your place on the waitlist.",
        actions: [
          {
            label: "Respond to offer",
            variant: "primary",
            onClick: () =>
              document.getElementById("customer-offer-card")?.scrollIntoView({ behavior: "smooth" }),
          },
        ],
      },
    ];
  }

  return [
    {
      id: "waitlist-customer-waitlisted",
      tone: "info",
      role: "status",
      glyphState: "asked_for",
      glyphLabel: "Waitlisted",
      title: positionText ? `On the waitlist · ${positionText}` : "On the waitlist",
      description: `Waiting since ${waitingSinceText}. We will contact you when a spot opens.`,
    },
  ];
}

/**
 * Isolated 403 guard view for unauthorized waitlist or permit record access.
 * Omits Console navigation chrome and private record identifiers.
 */
export function WaitlistDeniedView() {
  return (
    <main className="tideline-surface tideline-type min-h-full p-4 sm:p-6">
      <div className="mx-auto max-w-2xl rounded-2xl border border-tideline-line bg-tideline-paper p-6 space-y-3">
        <StateGlyph state="lapses_soon" label="403 · Access denied" size="sm" />
        <h1 className="text-2xl font-semibold tracking-tight text-tideline-abyss">
          Access denied
        </h1>
        <p className="text-sm text-tideline-slate">
          You do not have permission to view this private waitlist record.
        </p>
        <p className="text-xs text-tideline-muted">
          Public waitlist listings at /waitlists omit private record identifiers.
        </p>
        <div className="pt-2">
          <Link
            to="/waitlists"
            className="inline-flex min-h-11 items-center rounded-lg border border-tideline-line bg-tideline-paper px-4 py-2 text-sm font-medium text-tideline-abyss transition-colors hover:bg-tideline-fog"
          >
            View public waitlists
          </Link>
        </div>
      </div>
    </main>
  );
}
