import { Link, useParams, useSearchParams } from "react-router";
import { usePageTitle } from "../usePageTitle";
import { Notice, useBrand } from "../auth/ui";
import { useAuth } from "../auth/AuthProvider";
import { TaskShell } from "../tideline/TaskShell";
import { unitOpen } from "../inventory/tree";
import { usePermitChoice, type PermitChoiceState } from "../permitform/usePermitChoice";
import { ApplyQuickForm } from "../permitform/ApplyQuickForm";

const TOTAL_APPLY_STEPS = 3;

function deriveApplyStep(c: PermitChoiceState): { step: number; stepLabel: string } {
  if (!c.type) {
    return { step: 1, stepLabel: "Pick a permit" };
  }

  const needsMooring =
    c.type.spatialMode === "mooring" &&
    ((c.mooringMode === "existing" && !c.mooringId) ||
      (c.mooringMode === "new" && (!c.newPoint || c.placement?.valid !== true)) ||
      (c.mooringMode === "field_waitlist" && !c.mooringFieldId));

  const chosenUnit = c.unitId
    ? c.inventoryNodes.find((n) => n.id === c.unitId)
    : undefined;
  const needsSpot =
    c.type.spatialMode === "inventory" &&
    c.type.state !== "waitlist" &&
    (!c.unitId || (chosenUnit ? !unitOpen(chosenUnit) : false));

  if (needsMooring || needsSpot) {
    return { step: 2, stepLabel: "Pick a mooring or spot" };
  }

  return { step: 3, stepLabel: "Vessel and details" };
}

// Apply is the person's apply page: the same quick form as the harbor map's side box, in full.
// /apply/:slug opens with that permit chosen (the builder's shareable link); ?unit= also
// chooses a spot of an inventory permit.
export default function Apply() {
  const brand = useBrand();
  const { me, loading } = useAuth();
  const { slug } = useParams();
  const [params] = useSearchParams();
  // /apply/{slug}?unit={id} (from What's available) opens with that spot chosen.
  const c = usePermitChoice({ mode: "personal", loggedIn: !!me, presetSlug: slug, initialUnitId: params.get("unit") });
  usePageTitle(slug && c.type ? c.type.name : "Apply for a permit");
  const unknownSlug = !!slug && c.loaded && !c.types.some((t) => t.slug === slug);
  const { step, stepLabel } = deriveApplyStep(c);

  return (
    <TaskShell
      title="Apply for a permit"
      subtitle="Choose a permit, tell us where and for which boat, and send it. The harbormaster reviews every application and emails you as it moves along."
      step={step}
      totalSteps={TOTAL_APPLY_STEPS}
      stepLabel={stepLabel}
      backTo="/"
      backLabel="Back to harbor"
    >
      {unknownSlug && (
        <Notice kind="info">
          That permit isn't available. Choose another below, or{" "}
          <Link to="/apply" className="font-medium text-tideline-magenta underline hover:text-tideline-magenta-hover">
            see all permits
          </Link>
          .
        </Notice>
      )}
      {loading ? <p role="status" className="text-sm text-tideline-slate">Loading…</p> : <ApplyQuickForm key={me?.email ?? "anon"} c={c} brand={brand} loggedIn={!!me} authReady={!loading} />}
    </TaskShell>
  );
}
