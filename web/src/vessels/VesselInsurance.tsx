import { Link } from "react-router";
import type { InsuranceLike } from "../people/InsuranceSummary";
import { InsuranceSummary } from "../people/InsuranceSummary";
import { formatDay } from "../lib/format";
import { isPast } from "../people/display";
import { Card } from "../ui/Card";
import type { VesselMode } from "./photoUrl";

export function policySummary(policy: InsuranceLike | null | undefined): string {
  if (!policy) return "No policy linked";
  if (policy.effectiveDate && policy.effectiveDate > new Date().toISOString().slice(0, 10)) return `Policy starts ${formatDay(policy.effectiveDate)}`;
  if (!policy.expiryDate) return "Policy expiry not recorded";
  return `Policy ${isPast(policy.expiryDate) ? "expired" : "expires"} ${formatDay(policy.expiryDate)}`;
}

export function VesselInsurance({ policy, mode, loadFailed = false }: { policy?: InsuranceLike | null; mode: VesselMode; loadFailed?: boolean }) {
  return (
    <section aria-labelledby="vessel-insurance-heading" className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="vessel-insurance-heading" className="text-lg font-semibold text-slate-800">Documents</h2>
        {mode === "personal" && <Link to="/account/insurance" className="text-sm underline">Manage insurance</Link>}
      </div>
      <Card className="space-y-3 p-4 [&_dt]:text-slate-500 [&_dd]:min-w-0 [&_dd]:wrap-anywhere">
        {loadFailed ? <p className="text-sm text-slate-700">The linked policy could not be loaded.</p>
          : policy ? <InsuranceSummary ins={policy} mode={mode} /> : <p className="text-sm text-slate-500">No insurance policy linked.</p>}
        {mode === "admin" && policy && <p className="text-sm text-slate-500">The owner manages this policy.</p>}
      </Card>
    </section>
  );
}
