import type { ReactNode } from "react";
import { Link, useLocation } from "react-router";
import type { components } from "@harbor/core";
import { requiredAtSubmit } from "../lib/fieldRequirement";
import { DynamicField, type DynField, type FieldKind } from "../ui/DynamicField";
import { Button } from "../ui/Button";
import { Segmented } from "../ui/Segmented";
import { HarborMap, type MapPick } from "../map/HarborMap";
import { VesselForm } from "../account/VesselForm";
import { VesselPicker } from "../account/VesselPicker";
import { InventoryBrowser } from "../inventory/InventoryBrowser";
import { placementReasons } from "./placement";
import { vesselLoaError, type PermitChoiceState } from "./usePermitChoice";

type Field = components["schemas"]["PermitField"];

// PermitChoice is the ONE UI for choosing a permit, shared by the admin issue form and the boater
// apply form (usePermitChoice holds the state): the type (one click), where it goes (an existing
// mooring or inventory unit on the map, or a new mooring placed on the map), the boat, and the answers.
// `children` adds the caller's own fields inside the grid (the admin's permit number). `compact`
// fits it in the map's side box. `hostMap` means the page's own map places the mooring (the
// harbor map), so no second map is drawn for it.
export function PermitChoice({
  c,
  brand,
  errorField,
  errorMessage,
  onClearError,
  compact = false,
  hostMap = false,
  heading,
  afterTypes,
  children,
}: {
  c: PermitChoiceState;
  brand: string;
  errorField?: string | null;
  errorMessage?: string | null; // the server's words for errorField, shown beside the place picker
  onClearError?: (field: string) => void;
  compact?: boolean;
  hostMap?: boolean;
  heading?: string; // a label over the permit chips ("Permits"), when something else sits beside them
  afterTypes?: ReactNode; // rendered right after the permit chips (the products sold online)
  children?: ReactNode;
}) {
  const location = useLocation();
  const t = c.type;
  const input = "w-full rounded-lg border px-3 py-2 text-sm";
  const activeField = errorField ?? c.validateError?.field ?? null;
  const activeMessage = errorMessage ?? (errorField ? null : c.validateError?.message ?? null);
  const border = (f: string) => (activeField === f ? "border-red-500 ring-1 ring-red-300" : "border-slate-300");
  const loaInlineError = activeField === "vesselLoaFt" ? activeMessage : vesselLoaError(c.vesselLoa);
  const mapHeight = compact ? 220 : 320;

  if (!c.loaded) return <p className="text-sm text-slate-400">Loading…</p>;
  if (c.types.length === 0) return <p className="text-sm text-slate-500">No permits are available yet.</p>;

  return (
    <div className="space-y-4">
      {heading && <p className="-mb-3 text-xs font-semibold uppercase tracking-wide text-slate-500">{heading}</p>}
      <div className="flex flex-wrap gap-2" role="radiogroup" aria-label="Permit type">
        {c.types.map((pt) => {
          // The harbormaster cannot issue beyond capacity; a person can join a waitlist.
          const closed = c.mode === "admin" ? pt.soldOut : pt.state === "closed";
          const note = closed ? (c.mode === "admin" ? "Full" : "Sold out") : c.mode === "personal" && pt.state === "waitlist" ? "Waitlist" : "";
          const chosen = pt.id === c.typeId;
          return (
            <button
              key={pt.id}
              type="button"
              role="radio"
              aria-checked={chosen}
              disabled={closed}
              onClick={() => {
                onClearError?.("permitTypeId");
                c.chooseType(pt.id);
              }}
              className={`rounded-lg border px-3 py-2 text-sm font-medium disabled:cursor-not-allowed disabled:opacity-50 ${chosen ? "text-white" : "text-slate-700 hover:bg-slate-50"}`}
              style={chosen ? { background: brand, borderColor: brand } : undefined}
            >
              {pt.name}
              {note && <span className={`ml-1.5 text-xs ${chosen ? "text-white/80" : "text-slate-400"}`}>· {note}</span>}
            </button>
          );
        })}
      </div>
      {activeField === "permitTypeId" && activeMessage && (
        <p role="alert" className="text-xs text-red-600">{activeMessage}</p>
      )}
      {afterTypes}

      {t?.description && <p className="text-sm text-slate-500">{t.description}</p>}
      {t?.standardConditions?.trim() && (
        <div className="rounded-lg border border-slate-200 bg-slate-50 p-3 text-sm text-slate-700">
          <p className="text-xs font-semibold uppercase tracking-wide text-slate-500">Standard conditions</p>
          <p className="mt-1 whitespace-pre-wrap">{t.standardConditions.trim()}</p>
        </div>
      )}
      {t && c.mode === "personal" && t.state === "waitlist" && (
        <p className="rounded-lg border border-amber-200 bg-amber-50 p-3 text-sm text-amber-900">
          This permit is full. You'll join the waitlist, and we'll email you when a spot opens.
        </p>
      )}

      {t && (
        <div className={`grid gap-3 ${compact ? "" : "sm:grid-cols-2"}`}>
          {t.spatialMode === "mooring" && c.mapData && (
            <div className={`space-y-2 ${compact ? "" : "sm:col-span-2"}`}>
              <Segmented
                label="Mooring"
                value={c.mooringMode}
                onChange={c.setMooringMode}
                brand={brand}
                options={[
                  { value: "existing", label: "Existing mooring" },
                  { value: "new", label: "New location" },
                  ...(c.mode === "personal" && c.openWaitlistFields.length > 0
                    ? [{ value: "field_waitlist" as const, label: "Field waitlist" }]
                    : []),
                ]}
              />
              {c.mooringMode === "existing" ? (
                <>
                  <select
                    className={`${input} ${border("mooringId")}`}
                    value={c.mooringId}
                    onChange={(e) => {
                      onClearError?.("mooringId");
                      c.setMooringId(e.target.value);
                    }}
                    aria-label="Existing mooring"
                  >
                    <option value="">Choose an available mooring</option>
                    {c.availableMoorings.map((m) => (
                      <option key={m.id} value={m.id}>{m.label}</option>
                    ))}
                  </select>
                  {activeField === "mooringId" && activeMessage && (
                    <p role="alert" className="text-xs text-red-600">{activeMessage}</p>
                  )}
                  {hostMap ? (
                    <p className="text-xs text-slate-500">Or click a green mooring on the map.</p>
                  ) : (
                    <HarborMap
                      size="panel"
                      data={c.mapData}
                      brand={brand}
                      places={c.moorings}
                      selectedId={c.mooringId}
                      onSelect={(id) => {
                        onClearError?.("mooringId");
                        c.setMooringId(id);
                      }}
                      height={mapHeight}
                    />
                  )}
                  {c.availableMoorings.length === 0 && <p className="text-xs text-slate-500">No mooring is available. Choose New location to place one.</p>}
                </>
              ) : c.mooringMode === "field_waitlist" ? (
                <>
                  <select
                    className={`${input} ${border("mooringFieldId")}`}
                    value={c.mooringFieldId}
                    onChange={(e) => {
                      onClearError?.("mooringFieldId");
                      c.setMooringFieldId(e.target.value);
                    }}
                    aria-label="Mooring field"
                  >
                    <option value="">Choose a mooring field</option>
                    {c.openWaitlistFields.map((f) => (
                      <option key={f.id} value={f.id}>{f.name}</option>
                    ))}
                  </select>
                  <p className="text-xs text-slate-500">You will join this mooring field's waitlist.</p>
                  {activeField === "mooringFieldId" && activeMessage && (
                    <p role="alert" className="text-xs text-red-600">{activeMessage}</p>
                  )}
                </>
              ) : (
                <>
                  {!hostMap && (
                    <div className={activeField === "point" ? "rounded-lg ring-2 ring-red-400 ring-offset-2" : ""}>
                      <HarborMap
                        size="panel"
                        data={c.mapData}
                        brand={brand}
                        places={c.moorings}
                        onPick={(p: MapPick) => {
                          onClearError?.("point");
                          pickOnMap(c, p);
                        }}
                        pin={c.newPoint ? { ...c.newPoint, radiusM: c.radiusM, valid: c.placement?.valid ?? null } : null}
                        onPinMove={(lng, lat) => {
                          onClearError?.("point");
                          void c.placeNew(lng, lat);
                        }}
                        height={mapHeight}
                      />
                    </div>
                  )}
                  <p
                    role="status"
                    aria-label="Placement"
                    className={`text-xs ${c.placement == null ? "text-slate-500" : c.placement.valid ? "text-green-700" : "text-red-700"}`}
                  >
                    {!c.newPoint
                      ? "Click the map where the new mooring goes. Drag the pin to adjust it."
                      : c.placement == null && c.validateError
                        ? "Fix the highlighted field to check this location."
                        : c.placement == null
                          ? "Checking the location…"
                          : c.placement.valid
                            ? "✓ Allowed here."
                            : `✗ ${c.placement.message ?? `Not allowed here: ${placementReasons(c.placement.reasons)}.`}`}
                  </p>
                  {activeField === "point" && activeMessage && (
                    <p role="alert" className="text-xs text-red-600">{activeMessage}</p>
                  )}
                </>
              )}
            </div>
          )}

          {t.spatialMode === "inventory" && (
            <div className={`space-y-2 ${compact ? "" : "sm:col-span-2"}`}>
              <span className="block text-sm text-slate-600">Spot</span>
              {c.unitLinkStale && !c.unitId && (
                <p role="note" className="text-xs text-amber-700">That spot is no longer available. Choose another.</p>
              )}
              {c.openUnitCount === 0 && (c.mode === "admin" || t.state !== "waitlist") && (
                <p className="text-xs text-amber-700">No spots are free right now.</p>
              )}
              {/* The browser stays drawn when nothing is open, so the taken spots still show. */}
              <div
                aria-label="Spot"
                role="group"
                className={activeField === "inventoryUnitId" ? "rounded-lg ring-2 ring-red-400 ring-offset-2" : ""}
              >
                <InventoryBrowser
                  key={c.focus.seq}
                  initialLevelId={c.focus.levelId ?? undefined}
                  mode={c.mode === "admin" ? "admin" : "apply"}
                  nodes={c.inventoryNodes}
                  traitDefs={t.inventory?.traitDefs ?? []}
                  selectedUnitId={c.unitId || undefined}
                  onSelectUnit={(id) => {
                    onClearError?.("inventoryUnitId");
                    c.setUnitId(id);
                  }}
                  mapData={c.mapData}
                  brand={brand}
                />
              </div>
              {c.unitLabel ? (
                <p className="text-sm text-slate-700" aria-label="Chosen spot">
                  Chosen: <span className="font-medium">{c.unitLabel}</span>
                </p>
              ) : (
                c.mode === "personal" && t.state === "waitlist" && <p className="text-xs text-slate-500">You may choose a spot, or leave it to the harbormaster when one opens.</p>
              )}
              {activeField === "inventoryUnitId" && activeMessage && (
                <p role="alert" className="text-xs text-red-600">{activeMessage}</p>
              )}
            </div>
          )}

          {t.spatialMode === "area" && (
            <p className={`text-xs text-slate-500 ${compact ? "" : "sm:col-span-2"}`}>This permit covers an area the harbormaster has set. Nothing to place.</p>
          )}

          {children}

          {c.needsVessel && (
            <div className={`grid gap-3 ${compact ? "" : "sm:col-span-2 sm:grid-cols-3"}`}>
              {c.mode === "admin" && (
                <div className={`space-y-3 ${compact ? "" : "sm:col-span-3"}`}>
                  {!c.customerId ? (
                    <p className="text-sm text-slate-500">Choose or add a customer first to select or add a vessel.</p>
                  ) : c.vesselsLoading ? (
                    <p className="text-sm text-slate-400">Loading customer vessels…</p>
                  ) : (
                    <>
                      {c.customerVessels.length > 0 ? (
                        <label className="block text-sm">
                          <span className="mb-1 block text-slate-600">Boat</span>
                          <select
                            className={`${input} ${border("vesselId")}`}
                            value={c.vesselId}
                            onChange={(e) => {
                              onClearError?.("vesselId");
                              c.setVesselId(e.target.value);
                            }}
                            aria-label="Boat"
                          >
                            <option value="">Choose a vessel…</option>
                            {c.customerVessels.map((v) => (
                              <option key={v.id} value={v.id}>{v.name} · {v.typeName} · {v.lengthFt} ft</option>
                            ))}
                          </select>
                          {activeField === "vesselId" && activeMessage && (
                            <p role="alert" className="mt-1 text-xs text-red-600">{activeMessage}</p>
                          )}
                        </label>
                      ) : (
                        <div className="space-y-1">
                          <p className="text-sm text-slate-500">This customer has no saved vessels yet.</p>
                          {activeField === "vesselId" && activeMessage && (
                            <p role="alert" className="text-xs text-red-600">{activeMessage}</p>
                          )}
                        </div>
                      )}

                      {!c.addingVessel ? (
                        <Button
                          type="button"
                          variant="secondary"
                          size="sm"
                          className="min-h-11 sm:min-h-0"
                          onClick={() => {
                            onClearError?.("vesselId");
                            c.setAddingVessel(true);
                          }}
                        >
                          Add a vessel
                        </Button>
                      ) : (
                        <div className="space-y-2">
                          <p className="text-sm font-medium text-slate-700">Add a vessel</p>
                          {c.policyError ? (
                            <div role="alert" className="space-y-2 rounded-xl border bg-white p-4 text-sm text-red-700">
                              <p>{c.policyError}</p>
                              <div className="flex flex-wrap gap-2">
                                <Button type="button" variant="secondary" size="sm" className="min-h-11 sm:min-h-0" onClick={() => void c.reloadCustomerPolicies()}>
                                  Try again
                                </Button>
                                <Button type="button" variant="secondary" size="sm" className="min-h-11 sm:min-h-0" onClick={() => c.setAddingVessel(false)}>
                                  Cancel
                                </Button>
                              </div>
                            </div>
                          ) : c.customerPolicies === null ? (
                            <p role="status" className="text-sm text-slate-500">Loading customer insurance…</p>
                          ) : c.vesselTypeCatalog.length === 0 ? (
                            <div className="space-y-2 rounded-xl border bg-white p-4 text-sm text-slate-600">
                              <p>Add an active vessel type in Vessel types before you add a vessel.</p>
                              <Button type="button" variant="secondary" size="sm" className="min-h-11 sm:min-h-0" onClick={() => c.setAddingVessel(false)}>
                                Cancel
                              </Button>
                            </div>
                          ) : (
                            <VesselForm
                              key={c.customerId}
                              embedded
                              adminCustomerUserId={c.customerId}
                              types={c.vesselTypeCatalog}
                              policies={c.customerPolicies}
                              editing={null}
                              brand={brand}
                              onPolicyAdded={() => {}}
                              reloadPolicies={c.reloadCustomerPolicies}
                              onSaved={(saved) => {
                                onClearError?.("vesselId");
                                void c.handleAdminVesselSaved(saved);
                              }}
                              onCancel={() => c.setAddingVessel(false)}
                            />
                          )}
                        </div>
                      )}
                    </>
                  )}
                </div>
              )}
              {c.mode === "personal" && c.loggedIn && (
                <div className={compact ? "" : "sm:col-span-3"}>
                  <VesselPicker
                    value={c.pickedVessel?.id ?? null}
                    onChange={(_id, v) => {
                      onClearError?.("vesselId");
                      c.setPickedVessel(v);
                    }}
                    required
                    error={activeField === "vesselId" ? (activeMessage ?? undefined) : undefined}
                  />
                </div>
              )}
              {c.mode === "personal" && !c.loggedIn && t.spatialMode !== "mooring" && (
                <p className={`rounded-lg border border-amber-200 bg-amber-50 p-3 text-sm text-amber-900 ${compact ? "" : "sm:col-span-3"}`}>
                  This permit is for a specific boat.{" "}
                  <Link to={`/login?next=${encodeURIComponent(location.pathname + location.search)}`} className="font-medium underline">
                    Sign in
                  </Link>{" "}
                  so your boat is saved to your profile and ready next season.
                </p>
              )}
              {!c.savedVessel && c.typedBoatAllowed && (
                <>
                  <label className="text-sm">
                    <span className="mb-1 block text-slate-600">Boat name</span>
                    <input
                      className={`${input} ${border("vesselName")}`}
                      value={c.vesselName}
                      onChange={(e) => {
                        onClearError?.("vesselName");
                        c.setVesselName(e.target.value);
                      }}
                      aria-label="Boat name"
                    />
                    {activeField === "vesselName" && activeMessage && (
                      <p role="alert" className="mt-1 text-xs text-red-600">{activeMessage}</p>
                    )}
                  </label>
                  <label className="text-sm">
                    <span className="mb-1 block text-slate-600">Boat type</span>
                    <input
                      list="permit-vessel-types"
                      className={`${input} ${border("vesselType")}`}
                      value={c.vesselType}
                      onChange={(e) => {
                        onClearError?.("vesselType");
                        c.setVesselType(e.target.value);
                      }}
                      aria-label="Boat type"
                    />
                    <datalist id="permit-vessel-types">
                      {c.vesselTypes.map((v) => <option key={v} value={v} />)}
                    </datalist>
                    {activeField === "vesselType" && activeMessage && (
                      <p role="alert" className="mt-1 text-xs text-red-600">{activeMessage}</p>
                    )}
                  </label>
                  <label className="text-sm">
                    <span className="mb-1 block text-slate-600">Length (ft)</span>
                    <input
                      inputMode="decimal"
                      className={`${input} ${loaInlineError ? "border-red-500 ring-1 ring-red-300" : "border-slate-300"}`}
                      value={c.vesselLoa}
                      onChange={(e) => {
                        c.setValidateError(null);
                        onClearError?.("vesselLoaFt");
                        c.setVesselLoa(e.target.value);
                      }}
                      aria-label="Length (ft)"
                    />
                    {loaInlineError && (
                      <p role="alert" className="mt-1 text-xs text-red-600">{loaInlineError}</p>
                    )}
                  </label>
                </>
              )}
            </div>
          )}

          {c.applicantFields.map((f) => {
            const errKey = `custom.${f.id!}`;
            const fErr = activeField === errKey || activeField === f.id! ? (activeMessage ?? undefined) : undefined;
            return (
              <div key={f.id} className={compact ? "" : "sm:col-span-2"}>
                <FieldInput
                  f={f}
                  value={c.answers[f.id!]}
                  onChange={(v) => {
                    onClearError?.(errKey);
                    c.setAnswers((s) => ({ ...s, [f.id!]: v }));
                  }}
                  error={fErr}
                  prefix="permit-field"
                />
              </div>
            );
          })}
          {c.hmFields.length > 0 &&
            (c.mode === "admin" ? (
              <div className={`space-y-3 rounded-lg border bg-slate-50 p-3 ${compact ? "" : "sm:col-span-2"}`}>
                <p className="text-xs font-semibold uppercase tracking-wide text-slate-500">Harbormaster fields</p>
                {c.hmFields.map((f) => {
                  const errKey = `hm.${f.id!}`;
                  const fErr =
                    activeField === errKey || activeField === `custom.${f.id!}` || activeField === f.id!
                      ? (activeMessage ?? undefined)
                      : undefined;
                  return (
                    <FieldInput
                      key={f.id}
                      f={f}
                      value={c.hmAnswers[f.id!]}
                      onChange={(v) => {
                        onClearError?.(errKey);
                        c.setHmAnswers((s) => ({ ...s, [f.id!]: v }));
                      }}
                      error={fErr}
                      prefix="permit-hm"
                    />
                  );
                })}
              </div>
            ) : (
              c.hmFields.map((f) => (
                <p key={f.id} className={`text-xs text-slate-500 ${compact ? "" : "sm:col-span-2"}`}>
                  {f.label}: assigned by the harbormaster
                </p>
              ))
            ))}
        </div>
      )}
    </div>
  );
}

function FieldInput({ f, value, onChange, error, prefix }: { f: Field; value: unknown; onChange: (v: unknown) => void; error?: string; prefix: string }) {
  return (
    <DynamicField
      field={{
        key: f.id!,
        label: f.label,
        type: f.type as FieldKind,
        required: requiredAtSubmit(f.requirement),
        options: f.options ?? undefined,
        config: f.config as DynField["config"],
      }}
      value={value}
      onChange={onChange}
      error={error}
      idPrefix={prefix}
    />
  );
}

// pickOnMap: while placing a new mooring, a click in the water puts the pin there; a click on an
// available mooring chooses that mooring instead (the same as on the harbor map).
function pickOnMap(c: PermitChoiceState, p: MapPick) {
  if (p.kind === "point") {
    void c.placeNew(p.lng, p.lat);
    return;
  }
  if (c.moorings.some((m) => m.id === p.mooringId && m.available)) {
    c.setMooringMode("existing");
    c.setMooringId(p.mooringId);
  }
}
