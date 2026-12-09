import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { ContactDetails } from "../people/ContactDetails";
import { formatAddress } from "../people/display";
import { formatPhone } from "../lib/phone";

type Profile = components["schemas"]["MyProfile"];
type AdminVessel = components["schemas"]["AdminVessel"];
type Insurance = components["schemas"]["InsurancePolicy"];

export function useVesselOwnerContact(memberId?: string | null) {
  const [result, setResult] = useState<{ memberId: string; profile?: Profile; error: boolean } | null>(null);
  const [attempt, setAttempt] = useState(0);
  const retry = useCallback(() => setAttempt((n) => n + 1), []);
  useEffect(() => {
    if (!memberId) return;
    let active = true;
    setResult(null);
    void api.GET("/admin/users/{id}/profile", { params: { path: { id: memberId } } })
      .then(({ data, response }) => {
        if (active) setResult({ memberId, profile: response.ok ? data : undefined, error: !response.ok || !data });
      })
      .catch(() => { if (active) setResult({ memberId, error: true }); });
    return () => { active = false; };
  }, [memberId, attempt]);
  const current = result?.memberId === memberId ? result : null;
  const profile = current?.profile;
  const phone = profile?.fields.some((f) => f.key === "phone" && f.type === "text") && typeof profile.values.phone === "string"
    ? formatPhone(profile.values.phone.trim()) : undefined;
  const addresses = profile?.fields.filter((f) => f.type === "address" && formatAddress(profile.values[f.key]) !== "—")
    .map((f) => ({ key: f.key, label: f.label, value: profile.values[f.key] })) ?? [];
  return { phone, addresses, loading: !!memberId && !current, error: !!current?.error, retry };
}

export function VesselPeople({ vessel, contact, insurance }: {
  vessel?: AdminVessel | null;
  contact: ReturnType<typeof useVesselOwnerContact>;
  insurance?: Insurance | null;
}) {
  const hasAgent = !!(insurance?.agentName || insurance?.agentEmail || insurance?.agentPhone);
  return (
    <section aria-labelledby="vessel-people-heading" className="space-y-3">
      <h2 id="vessel-people-heading" className="text-lg font-semibold text-slate-800">Related people</h2>
      <Card className="space-y-4 p-4">
        {vessel ? (
          <div className="space-y-2">
            <p className="font-medium text-slate-900">
              {vessel.ownerName || vessel.ownerEmail || "Owner unknown"}
              {vessel.userId && <span className="ml-2 text-sm font-normal text-slate-500">Owner</span>}
            </p>
            {vessel.userId && <ContactDetails email={vessel.ownerEmail} phone={contact.phone} addresses={contact.addresses} />}
            {contact.loading && <p className="text-sm text-slate-500">Loading owner contacts…</p>}
            {contact.error && <div className="space-y-2 text-sm text-slate-700"><p>Owner contacts could not be loaded.</p><Button variant="secondary" size="sm" onClick={contact.retry}>Retry contacts</Button></div>}
            {vessel.ownerMemberId ? (
              <Link className="text-sm underline" to={`/console/users/${vessel.ownerMemberId}`}>Open person details</Link>
            ) : <p className="text-sm text-slate-500">{vessel.userId ? "The owner has not applied or bought here yet." : "No owner contact is recorded."}</p>}
          </div>
        ) : <Link className="text-sm underline" to="/account/profile">Edit my profile</Link>}
        {hasAgent && insurance && (
          <div className="space-y-2 border-t pt-3">
            <p className="font-medium text-slate-900">{insurance.agentName || "Insurance agent"}</p>
            <p className="text-sm text-slate-500">Insurance agent · from the linked policy</p>
            <ContactDetails email={insurance.agentEmail} phone={insurance.agentPhone} />
          </div>
        )}
      </Card>
    </section>
  );
}
