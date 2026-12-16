import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import type { components } from "@harbor/core";
import { usePageTitle } from "../usePageTitle";
import { api } from "../auth/csrf";
import { useBrand } from "../auth/ui";
import { useFlash } from "../flash/FlashProvider";
import { apiCall } from "../lib/apiCall";
import { formatDay } from "../lib/format";
import { isPast } from "../people/display";
import { Card } from "../ui/Card";
import { Button } from "../ui/Button";
import { VesselForm } from "../account/VesselForm";
import { DetailsLayout } from "../tideline/DetailsLayout";
import { DocumentsBox } from "../tideline/DocumentsBox";
import { PermitsBox, vesselPermitToHMRecord } from "../tideline/PermitsBox";
import { VesselsBox } from "../tideline/VesselsBox";
import { distinctVerifiedRoleNames } from "../people/VesselCard";
import {
  FactsBox,
  type FactsBoxContact,
  type FactsBoxStatusItem,
} from "../tideline/FactsBox";
import {
  StateBannerGroup,
  resolveMunicipalityLabel,
  useDetailsCapabilities,
  type StateBannerItem,
} from "../tideline/StateBanner";
import { VesselAvatar } from "./VesselAvatar";
import { VesselHeaderPhoto } from "./VesselHeaderPhoto";
import {
  VesselPhotos,
  type PhotoPaginationState,
  type VesselPhotoController,
} from "./VesselPhotos";
import { VesselConversation } from "./VesselConversation";
import { VesselHeader } from "./VesselHeader";
import { VesselFacts } from "./VesselFacts";
import { VesselPeople, useVesselOwnerContact } from "./VesselPeople";
import { VesselInsurance, policySummary } from "./VesselInsurance";
import {
  VesselLocation,
  activeVesselRecords,
  useVesselRecords,
  vesselPermitSummary,
  vesselLocations,
} from "./VesselPermits";
import type { VesselMode } from "./photoUrl";

type Vessel = components["schemas"]["Vessel"];
type AdminVessel = components["schemas"]["AdminVessel"];
type VesselType = components["schemas"]["VesselType"];
type InsurancePolicy = components["schemas"]["InsurancePolicy"];

function policyGlyphState(
  policy: InsurancePolicy | null | undefined,
): FactsBoxStatusItem["state"] {
  if (!policy || !policy.expiryDate) return "open";
  if (isPast(policy.expiryDate)) return "lapses_soon";
  return "held";
}

/**
 * VesselPage is ONE page per vessel in both areas (convention #20): `/account/vessels/:id`
 * for the owner (edit the details in place, manage photos, remove the vessel) and
 * `/console/vessels/:id` for the harbormaster (read the details, manage the municipality's
 * photos). The owner reaches only their own, not-removed vessels; the harbormaster only
 * vessels used at this municipality, removed or not.
 */
export default function VesselPage({ mode }: { mode: VesselMode }) {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const brand = useBrand();
  const flash = useFlash();
  const capabilities = useDetailsCapabilities();
  const municipalityLabel = resolveMunicipalityLabel(capabilities);
  const asAdmin = mode === "admin";

  const [vessel, setVessel] = useState<Vessel | null>(null);
  const [adminVessel, setAdminVessel] = useState<AdminVessel | null>(null);
  const [types, setTypes] = useState<VesselType[]>([]);
  const [policies, setPolicies] = useState<InsurancePolicy[]>([]);
  const [policyLoadFailed, setPolicyLoadFailed] = useState(false);
  const [state, setState] = useState<"loading" | "ready" | "missing" | "error">("loading");
  const [confirmRemove, setConfirmRemove] = useState(false);
  const [editing, setEditing] = useState(false);
  const photoController = useRef<VesselPhotoController>(null);
  const addPhotosButton = useRef<HTMLButtonElement>(null);
  const [visiblePhotos, setVisiblePhotos] = useState<components["schemas"]["VesselPhoto"][]>([]);
  const [photoPagination, setPhotoPagination] = useState<PhotoPaginationState | null>(null);
  const ownerContact = useVesselOwnerContact(asAdmin ? adminVessel?.ownerMemberId : null);
  const permitRecords = useVesselRecords(id, mode);
  const [historyRevision, setHistoryRevision] = useState(0);
  const loadVersion = useRef(0);
  const hasLoaded = useRef(false);

  const name = (asAdmin ? adminVessel?.name : vessel?.name) ?? "";
  usePageTitle(name || "Vessel");

  const activePolicyId = (asAdmin ? adminVessel : vessel)?.insurancePolicyId ?? null;
  const vesselRecordIds = useMemo(
    () => permitRecords.records.map((r) => r.key),
    [permitRecords.records],
  );
  const documentsSource = useMemo(
    () =>
      asAdmin
        ? ({ kind: "admin-vessel", vesselId: id } as const)
        : ({
            kind: "mine",
            vesselScope: {
              vesselId: id,
              insurancePolicyId: activePolicyId,
              recordIds: vesselRecordIds,
            },
          } as const),
    [activePolicyId, asAdmin, id, vesselRecordIds],
  );

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    const failed = (status?: number) => {
      if (status === 403 || status === 404) setState("missing");
      else if (hasLoaded.current) flash.error("Vessel details could not be refreshed.");
      else setState("error");
    };
    try {
      if (asAdmin) {
        const [res, t] = await Promise.all([
          api.GET("/admin/vessels/{id}", { params: { path: { id } } }),
          api.GET("/vessel-types"),
        ]);
        if (version !== loadVersion.current) return;
        if (!res.response.ok || !res.data) {
          failed(res.response.status);
          return;
        }
        setAdminVessel(res.data as AdminVessel);
        setTypes(t.data ?? []);
        hasLoaded.current = true;
        setState("ready");
        return;
      }
      const [v, t, p] = await Promise.all([
        api.GET("/vessels/{id}", { params: { path: { id } } }),
        api.GET("/vessel-types"),
        api.GET("/insurance-policies/mine"),
      ]);
      if (version !== loadVersion.current) return;
      if (!v.response.ok || !v.data) {
        failed(v.response.status);
        return;
      }
      setVessel(v.data as Vessel);
      setTypes((t.data as VesselType[] | undefined) ?? []);
      setPolicies((p.data as InsurancePolicy[] | undefined) ?? []);
      setPolicyLoadFailed(!p.response.ok);
      hasLoaded.current = true;
      setState("ready");
    } catch {
      if (version === loadVersion.current) failed();
    }
  }, [asAdmin, flash, id]);

  useEffect(() => {
    hasLoaded.current = false;
    setState("loading");
    setAdminVessel(null);
    setVessel(null);
    setVisiblePhotos([]);
    setPhotoPagination(null);
    setEditing(false);
    setConfirmRemove(false);
    void load();
    return () => {
      ++loadVersion.current;
    };
  }, [load]);

  const loadPolicies = useCallback(async () => {
    const res = await api.GET("/insurance-policies/mine");
    setPolicies((res.data as InsurancePolicy[] | undefined) ?? []);
  }, []);

  async function removeVessel() {
    await apiCall(() => api.DELETE("/vessels/{id}", { params: { path: { id } } }), {
      flash,
      success: "Vessel removed.",
      onSuccess: () => navigate("/account/vessels"),
    });
  }

  const backLink = asAdmin
    ? { to: "/console/vessels", label: "All vessels" }
    : { to: "/account/vessels", label: "My vessels" };

  if (state === "loading") {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : backLink}
        breadcrumb={
          asAdmin
            ? { parent: { to: "/console/vessels", label: "Vessels" }, current: "Vessel", loading: true }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel="Vessel overview"
            status="loading"
            title="Vessel"
            loadingMessage="Loading…"
          />
        }
      />
    );
  }
  if (state === "missing") {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : backLink}
        breadcrumb={
          asAdmin
            ? { parent: { to: "/console/vessels", label: "Vessels" }, current: "Vessel not found" }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel="Vessel overview"
            status="empty"
            title="Vessel"
            emptyMessage="We could not find this vessel."
          />
        }
      />
    );
  }
  if (state === "error") {
    return (
      <DetailsLayout
        backLink={asAdmin ? undefined : backLink}
        breadcrumb={
          asAdmin
            ? { parent: { to: "/console/vessels", label: "Vessels" }, current: "Vessel" }
            : undefined
        }
        factsBox={
          <FactsBox
            ariaLabel="Vessel overview"
            status="error"
            title="Vessel"
            errorMessage="Vessel details could not be loaded."
            retryLabel="Try again"
            onRetry={() => {
              setState("loading");
              void load();
            }}
          />
        }
      />
    );
  }

  const avatarVessel = asAdmin ? adminVessel! : vessel!;
  const type = types.find((t) => t.id === avatarVessel.vesselTypeId);
  const insurance = asAdmin
    ? adminVessel?.insurance
    : policies.find((p) => p.id === vessel?.insurancePolicyId);
  const missingPolicy =
    !!avatarVessel.insurancePolicyId && (!insurance || (!asAdmin && policyLoadFailed));
  const removedAt = asAdmin ? adminVessel!.removedAt : null;
  const locations = vesselLocations(permitRecords.records);

  const sortedVesselRecords = [...permitRecords.records]
    .sort(
      (a, b) =>
        Number(activeVesselRecords([b]).length > 0) -
          Number(activeVesselRecords([a]).length > 0) ||
        b.createdAt.localeCompare(a.createdAt) ||
        a.key.localeCompare(b.key),
    )
    .map((item) => vesselPermitToHMRecord(item, mode));
  const vesselIssueHref =
    asAdmin && adminVessel?.ownerMemberId && !removedAt
      ? `/console/issue?customer=${encodeURIComponent(adminVessel.ownerMemberId)}&vessel=${encodeURIComponent(id)}`
      : null;
  const vesselMissingOwnerMessage =
    asAdmin && (!adminVessel?.ownerMemberId || removedAt)
      ? removedAt
        ? "A removed vessel cannot receive a new permit."
        : "A known customer and owned vessel are required to issue a permit."
      : null;

  const banners: StateBannerItem[] = [];
  if (removedAt) {
    banners.push({
      id: "removed-vessel",
      tone: "neutral",
      role: "note",
      ariaLabel: "Removed vessel",
      title: `Removed by the owner on ${formatDay(removedAt.slice(0, 10))}`,
      description:
        "The owner no longer sees this vessel. Its permits, photos and messages stay here.",
    });
  }

  const primaryRoleLabel =
    distinctVerifiedRoleNames(adminVessel?.roles)[0] ??
    (adminVessel?.userId ? "Manager" : undefined);

  const ownerContacts: FactsBoxContact[] | undefined =
    asAdmin && adminVessel
      ? [
          {
            key: "owner",
            label: primaryRoleLabel,
            text: adminVessel.ownerName || adminVessel.ownerEmail || "Unknown",
            kind: adminVessel.ownerMemberId ? "link" : "text",
            to: adminVessel.ownerMemberId
              ? `/console/users/${adminVessel.ownerMemberId}`
              : undefined,
          },
          ...(adminVessel.ownerEmail
            ? [
                {
                  key: "owner-email",
                  text: adminVessel.ownerEmail,
                  kind: "email" as const,
                },
              ]
            : []),
          ...(ownerContact.phone
            ? [
                {
                  key: "owner-phone",
                  text: ownerContact.phone,
                  kind: "phone" as const,
                },
              ]
            : []),
        ]
      : undefined;

  const statusGlyphs: FactsBoxStatusItem[] = [];
  if (!permitRecords.loading && !permitRecords.error) {
    const activeCount = activeVesselRecords(permitRecords.records).length;
    statusGlyphs.push({
      key: "permits",
      state: activeCount > 0 ? "held" : "open",
      label: vesselPermitSummary(permitRecords.records),
    });
  }
  if (!missingPolicy) {
    statusGlyphs.push({
      key: "policy",
      state: policyGlyphState(insurance),
      label: policySummary(insurance),
    });
  }

  const hasSecondarySummary =
    permitRecords.loading ||
    permitRecords.error ||
    locations.length > 1 ||
    missingPolicy;

  const conversationDisabledReason = removedAt
    ? "The owner removed this vessel. You cannot send a message."
    : !capabilities.messagingEnabled
      ? `Messaging is off in ${municipalityLabel}.`
      : undefined;

  return (
    <DetailsLayout
      backLink={asAdmin ? undefined : backLink}
      breadcrumb={
        asAdmin
          ? {
              parent: { to: "/console/vessels", label: "Vessels" },
              current: avatarVessel.name?.trim() || "(unnamed)",
            }
          : undefined
      }
      banner={
        <StateBannerGroup
          items={banners}
          includeSupportBanner={asAdmin}
          checkedFeatures={["messaging"]}
          capabilities={capabilities}
        />
      }
      factsBox={
        <VesselHeader
          vessel={avatarVessel}
          type={type}
          contacts={ownerContacts}
          statusGlyphs={statusGlyphs}
          summaries={
            hasSecondarySummary ? (
              <div className="space-y-1 text-sm text-tideline-slate">
                {permitRecords.loading && <p>Loading permits…</p>}
                {permitRecords.error && <p>Permit details unavailable</p>}
                {locations.length > 1 && <p>{locations.length} permitted locations</p>}
                {missingPolicy && <p>Policy details unavailable</p>}
              </div>
            ) : undefined
          }
          locationPreview={
            locations.length === 1 && capabilities.canViewChart ? (
              <VesselLocation location={locations[0]} />
            ) : undefined
          }
          onAddPhotos={(invoker) => photoController.current?.openUpload(invoker)}
          addPhotosRef={addPhotosButton}
          photo={
            asAdmin ? (
              avatarVessel.heroPhotoId ? (
                <button
                  type="button"
                  aria-label="Open vessel photo"
                  className="rounded-lg focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta"
                  onClick={(event) =>
                    void photoController.current?.openPhoto(
                      avatarVessel.heroPhotoId!,
                      event.currentTarget,
                    )
                  }
                >
                  <VesselAvatar
                    vessel={{ id, name, heroPhotoId: avatarVessel.heroPhotoId }}
                    mode="admin"
                    size="lg"
                  />
                </button>
              ) : (
                <VesselAvatar
                  vessel={{ id, name, heroPhotoId: avatarVessel.heroPhotoId }}
                  mode="admin"
                  size="lg"
                />
              )
            ) : (
              <VesselHeaderPhoto
                vessel={{ id, name, heroPhotoId: avatarVessel.heroPhotoId }}
                onOpenPhoto={(photoId, invoker) =>
                  void photoController.current?.openPhoto(photoId, invoker)
                }
                onAddPhotos={(invoker) =>
                  photoController.current?.openUpload(invoker, true)
                }
              />
            )
          }
        />
      }
      left={
        <>
          {!asAdmin && editing && vessel ? (
            <section className="space-y-3" aria-labelledby="vessel-details-heading">
              <h2
                id="vessel-details-heading"
                className="text-base font-semibold tracking-tight text-tideline-abyss"
              >
                Vessel details
              </h2>
              <VesselForm
                key={vessel.id}
                types={types}
                policies={policies}
                editing={vessel}
                brand={brand}
                onPolicyAdded={(p) => setPolicies((ps) => [p, ...ps])}
                reloadPolicies={loadPolicies}
                onSaved={(saved) => {
                  if (saved) setVessel(saved);
                  else void load();
                }}
                onDone={() => setEditing(false)}
                onCancel={() => setEditing(false)}
              />
            </section>
          ) : (
            <VesselFacts
              vessel={avatarVessel}
              type={type}
              mode={mode}
              onSaved={(saved) => {
                if (saved) setVessel(saved);
                else void load();
              }}
              onEdit={!asAdmin ? () => setEditing(true) : undefined}
            />
          )}

          <VesselPeople
            vessel={asAdmin ? adminVessel : undefined}
            contact={ownerContact}
            insurance={insurance}
          />
          <PermitsBox
            items={sortedVesselRecords}
            mode={mode}
            loading={permitRecords.loading}
            error={permitRecords.error}
            onRetry={permitRecords.retry}
            onRefresh={permitRecords.retry}
            issueHref={vesselIssueHref}
            missingOwnerMessage={vesselMissingOwnerMessage}
          />
          <DocumentsBox
            source={documentsSource}
            mode={mode}
            action={
              !asAdmin ? (
                <Link
                  to="/account/insurance"
                  className="inline-flex min-h-11 items-center rounded-xs text-sm font-medium text-tideline-abyss underline decoration-tideline-line underline-offset-3 hover:text-tideline-magenta-hover hover:decoration-tideline-magenta-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-tideline-magenta sm:min-h-0"
                >
                  Manage insurance
                </Link>
              ) : undefined
            }
            before={
              <VesselInsurance
                policy={insurance}
                mode={mode}
                loadFailed={missingPolicy}
                embedded
              />
            }
          />
          {asAdmin && adminVessel && (
            <VesselsBox
              mode="admin"
              vessel={adminVessel}
              onChanged={() => setHistoryRevision((n) => n + 1)}
            />
          )}

          {!asAdmin && (
            <section className="space-y-2" aria-labelledby="remove-vessel-heading">
              <h2
                id="remove-vessel-heading"
                className="text-lg font-semibold text-tideline-abyss"
              >
                Remove this vessel
              </h2>
              {confirmRemove ? (
                <Card className="space-y-2 p-4">
                  <p className="text-sm text-tideline-slate">
                    This vessel leaves your account. The harbormaster keeps its
                    record, its permits and its photos.
                  </p>
                  <div className="flex gap-2">
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => void removeVessel()}
                    >
                      Yes, remove it
                    </Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => setConfirmRemove(false)}
                    >
                      Keep it
                    </Button>
                  </div>
                </Card>
              ) : (
                <Button
                  variant="secondary"
                  onClick={() => setConfirmRemove(true)}
                >
                  Remove this vessel
                </Button>
              )}
            </section>
          )}
        </>
      }
      right={
        <>
          <VesselPhotos
            vesselId={id}
            mode={mode}
            ownerUnknown={asAdmin && !adminVessel?.userId}
            controllerRef={photoController}
            returnFocusRef={addPhotosButton}
            showGallery={false}
            onPhotosLoaded={setVisiblePhotos}
            onPaginationChange={setPhotoPagination}
            onChanged={() => {
              void load();
              setHistoryRevision((n) => n + 1);
            }}
          />
          <VesselConversation
            key={id}
            vesselId={id}
            mode={mode}
            ownerUnknown={asAdmin && !adminVessel?.userId}
            disabledReason={conversationDisabledReason}
            refreshKey={historyRevision}
            photos={visiblePhotos}
            photoPagination={photoPagination ?? undefined}
            onPhotosChanged={() => void photoController.current?.refresh()}
            onHistoryRefreshed={() => void photoController.current?.refresh()}
            onOpenPhoto={(photoId, invoker) =>
              void photoController.current?.openPhoto(photoId, invoker)
            }
            onOpenArchivedPhotos={(invoker) =>
              photoController.current?.openArchive(invoker)
            }
          />
        </>
      }
    />
  );
}
