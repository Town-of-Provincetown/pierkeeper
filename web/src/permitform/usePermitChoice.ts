import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { components } from "@harbor/core";
import { api } from "../auth/csrf";
import { serverField, serverMessage } from "../lib/apiCall";
import { geo, type Point } from "../lib/geojson";
import { requiredAtSubmit } from "../lib/fieldRequirement";
import type { Place } from "../map/HarborMap";
import { useMapData } from "../map/useMapData";
import { pathLabel, unitOpen } from "../inventory/tree";

type ApplyType = components["schemas"]["ApplyPermitType"];
type Vessel = components["schemas"]["Vessel"];
type VesselType = components["schemas"]["VesselType"];
type InsurancePolicy = components["schemas"]["InsurancePolicy"];
type Feature = { geometry?: { type?: string; coordinates?: number[] } | null; properties?: Record<string, unknown> };

// Who is choosing: the harbormaster for a customer ("admin": the customer's saved boats, the
// harbormaster-assigned fields), or the person for themselves ("personal").
export type ChoiceMode = "admin" | "personal";

export type ChoiceGap = { field: string | null; message: string };

const MAX_VESSEL_LOA_FT = 1000;

export function vesselLoaError(raw: string): string | null {
  const trimmed = raw.trim();
  if (trimmed === "") return null;
  const n = Number(trimmed);
  if (!Number.isFinite(n) || n <= 0 || n > MAX_VESSEL_LOA_FT) {
    return "Enter a boat length greater than 0 and at most 1000 ft.";
  }
  return null;
}

// The choice, in neutral words. Each form maps it onto its own request (IssueRequest, ApplyRequest).
export type PermitSelection = {
  permitTypeId: string;
  fieldValues: Record<string, unknown>;
  hmFieldValues: Record<string, unknown>;
  inventoryUnitId?: string;
  mooringId?: string; // an existing mooring
  mooringFieldId?: string; // a mooring field waitlist
  point?: { [k: string]: unknown }; // a NEW mooring here
  vesselId?: string;
  vessel?: { name: string; type: string; loaFt?: number }; // a typed boat
};

export type MooringFieldChoice = {
  id: string;
  name: string;
  waitlistOpen: boolean;
};

// usePermitChoice is the ONE state for choosing a permit: what (the type), where (an existing
// mooring or inventory unit, or a new mooring placed on the map, checked live), the boat, and the answers.
// The admin issue form and the boater apply form both use it, with PermitChoice for the UI.
export function usePermitChoice({
  mode,
  customerId,
  loggedIn = false,
  presetSlug,
  presetMooringId,
  initialUnitId,
  presetVesselId,
}: {
  mode: ChoiceMode;
  customerId?: string | null;
  loggedIn?: boolean;
  presetSlug?: string | null;
  presetMooringId?: string | null;
  initialUnitId?: string | null; // a deep link from What's available: /apply/{slug}?unit={id}
  presetVesselId?: string | null;
}) {
  const [types, setTypes] = useState<ApplyType[]>([]);
  // The harbor (shared with the page's own map): its moorings are the places to choose from.
  const { data: mapData } = useMapData();
  const moorings = useMemo<Place[]>(() => {
    const fc = (mapData?.moorings ?? { features: [] }) as { features?: Feature[] };
    return (fc.features ?? [])
      .filter((f) => f.geometry?.type === "Point" && f.geometry.coordinates?.length)
      .map((f) => {
        const p = f.properties ?? {};
        return {
          id: String(p.id),
          label: String(p.label || "Mooring"),
          lng: f.geometry!.coordinates![0],
          lat: f.geometry!.coordinates![1],
          available: p.status === "available" || String(p.id) === presetMooringId,
        };
      });
  }, [mapData, presetMooringId]);
  const mooringFields = useMemo<MooringFieldChoice[]>(() => {
    const fc = (mapData?.mooringFields ?? { features: [] }) as { features?: Feature[] };
    return (fc.features ?? [])
      .filter((f) => f.properties?.id)
      .map((f) => ({
        id: String(f.properties!.id),
        name: String(f.properties?.name || "Mooring field"),
        waitlistOpen: Boolean(f.properties?.waitlistOpen),
      }));
  }, [mapData]);
  const openWaitlistFields = useMemo(
    () => mooringFields.filter((f) => f.waitlistOpen),
    [mooringFields],
  );
  const [vesselTypeCatalog, setVesselTypeCatalog] = useState<VesselType[]>([]);
  const vesselTypes = useMemo(() => vesselTypeCatalog.map((v) => v.name), [vesselTypeCatalog]);
  const [loaded, setLoaded] = useState(false);

  const [typeId, setTypeId] = useState("");
  const [unitId, setUnitId] = useState("");
  // The ?unit= link named a spot that is not open (or not in the type's tree).
  const [unitLinkStale, setUnitLinkStale] = useState(false);
  const [mooringId, setMooringId] = useState(presetMooringId ?? "");
  const [mooringFieldId, setMooringFieldId] = useState("");
  const [mooringMode, setMooringMode] = useState<"existing" | "new" | "field_waitlist">("existing");
  const [newPoint, setNewPoint] = useState<{ lng: number; lat: number } | null>(null);
  const [placement, setPlacement] = useState<{ valid: boolean; reasons: string[]; message?: string; radiusM?: number } | null>(null);
  const [validateError, setValidateError] = useState<{ field: string; message: string } | null>(null);
  const placeSeqRef = useRef(0);

  // The boat: a saved one (admin: the customer's; personal: the signed-in person's, via the
  // picker), or a typed one (anonymous visitor applying for a mooring).
  const [customerVessels, setCustomerVessels] = useState<Vessel[]>([]);
  const [customerPolicies, setCustomerPolicies] = useState<InsurancePolicy[] | null>(null);
  const [policyError, setPolicyError] = useState("");
  const [addingVessel, setAddingVessel] = useState(false);
  const [vesselId, setVesselId] = useState("");
  const [vesselPresetError, setVesselPresetError] = useState(false);
  const [vesselsLoading, setVesselsLoading] = useState(false);
  const [pickedVessel, setPickedVessel] = useState<Vessel | null>(null);
  const [vesselName, setVesselName] = useState("");
  const [vesselType, setVesselType] = useState("");
  const [vesselLoa, setVesselLoa] = useState("");
  const customerIdRef = useRef(customerId);
  customerIdRef.current = customerId;
  const policySeqRef = useRef(0);

  // Where the inventory browser should open, set from outside (a click on the harbor map). `seq`
  // grows on every focus, so the browser opens there again even for the same level.
  const [focus, setFocus] = useState<{ levelId: string | null; seq: number }>({ levelId: null, seq: 0 });

  const [answers, setAnswers] = useState<Record<string, unknown>>({});
  const [hmAnswers, setHmAnswers] = useState<Record<string, unknown>>({});

  useEffect(() => {
    void Promise.all([api.GET("/apply/permit-types"), api.GET("/vessel-types")]).then(([t, vt]) => {
      const list = t.data ?? [];
      setTypes(list);
      setVesselTypeCatalog(vt.data ?? []);
      // A deep link names the type; a mooring from the harbor editor names the mooring type.
      const preset = presetSlug
        ? list.find((x) => x.slug === presetSlug)
        : presetMooringId
          ? list.find((x) => x.spatialMode === "mooring")
          : undefined;
      if (preset) {
        setTypeId(preset.id);
        // The unit in the link is chosen only when the type sells it and it is still open.
        const unit = (preset.inventory?.nodes ?? []).find((n) => n.id === initialUnitId);
        if (preset.spatialMode === "inventory" && initialUnitId) {
          if (unit && unitOpen(unit)) setUnitId(unit.id);
          else setUnitLinkStale(true);
        }
      }
      setLoaded(true);
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // A new boat or length changes the swing circle and the depth check: check the new mooring again.
  useEffect(() => {
    if (newPoint && type?.spatialMode === "mooring" && mooringMode === "new") {
      void placeNew(newPoint.lng, newPoint.lat);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pickedVessel?.id, vesselId, vesselLoa]);

  const loadCustomerPolicies = useCallback(async (targetCustomerId = customerIdRef.current) => {
    if (mode !== "admin" || !targetCustomerId) {
      setCustomerPolicies(null);
      setPolicyError("");
      return;
    }
    const seq = ++policySeqRef.current;
    setPolicyError("");
    try {
      const res = await api.GET("/admin/users/{id}/insurance", { params: { path: { id: targetCustomerId } } });
      if (seq !== policySeqRef.current) return;
      if (!res.response.ok) {
        setCustomerPolicies(null);
        setPolicyError(serverMessage(res.error) ?? "This customer's insurance could not be loaded.");
        return;
      }
      setCustomerPolicies((res.data ?? []).filter((p) => !p.removedAt));
    } catch {
      if (seq !== policySeqRef.current) return;
      setCustomerPolicies(null);
      setPolicyError("This customer's insurance could not be loaded.");
    }
  }, [mode]);

  useEffect(() => {
    setAddingVessel(false);
    setCustomerPolicies(null);
    setPolicyError("");
    if (mode !== "admin" || !customerId) return;
    void loadCustomerPolicies(customerId);
  }, [mode, customerId, loadCustomerPolicies]);

  // The admin's customer: their saved boats (the ones used here), the first picked by default.
  useEffect(() => {
    if (mode !== "admin") return;
    setCustomerVessels([]);
    setVesselId("");
    setVesselPresetError(false);
    setVesselsLoading(false);
    if (!customerId) return;
    let current = true;
    setVesselsLoading(true);
    void api.GET("/admin/users/{id}/vessels", { params: { path: { id: customerId } } }).then(({ data, response }) => {
      if (!current) return;
      const vs = data ?? [];
      setCustomerVessels(vs);
      if (presetVesselId) {
        if (response.ok && vs.some((v) => v.id === presetVesselId && !v.removedAt)) setVesselId(presetVesselId);
        else setVesselPresetError(true);
      } else if (vs.length > 0) setVesselId(vs[0].id);
    }).catch(() => { if (current) setVesselPresetError(!!presetVesselId); })
      .finally(() => { if (current) setVesselsLoading(false); });
    return () => { current = false; };
  }, [mode, customerId, presetVesselId]);

  const type = types.find((t) => t.id === typeId);
  const needsVessel = !!type && (type.requiresVessel || type.spatialMode === "mooring");
  const savedVessel = mode === "admin" ? customerVessels.find((v) => v.id === vesselId) : pickedVessel;
  // A person applying without an account types the boat only for a mooring (as on the map); any
  // other boat-based permit asks them to sign in, so the boat is saved to their profile.
  const typedBoatAllowed = mode === "personal" && !loggedIn && type?.spatialMode === "mooring";
  const loaFt = savedVessel?.lengthFt ?? (vesselLoa ? Number(vesselLoa) : undefined);
  const applicantFields = (type?.fields ?? []).filter((f) => f.id && !f.hmAssigned);
  const hmFields = (type?.fields ?? []).filter((f) => f.id && f.hmAssigned);
  const availableMoorings = moorings.filter((m) => m.available);
  // The inventory tree an inventory type sells, how many units are open in it, and the chosen
  // unit named by its path ("Town Beach › Rack 1 › Slot 2").
  const inventoryNodes = type?.spatialMode === "inventory" ? (type.inventory?.nodes ?? []) : [];
  const openUnitCount = inventoryNodes.filter(unitOpen).length;
  const chosenUnit = inventoryNodes.find((n) => n.id === unitId);
  const unitLabel = unitId && inventoryNodes.some((n) => n.id === unitId) ? pathLabel(inventoryNodes, unitId) : "";
  // A person may join a waitlist without a unit (the unit is assigned at grant); the
  // harbormaster issues now, so they always choose one.
  const unitRequired = type?.spatialMode === "inventory" && (mode === "admin" || type.state !== "waitlist");
  // The new mooring's swing circle: the server's radius when it gave one, else the boat's length
  // plus the harbor's allowance (a preview; the server sizes and checks it for real).
  const radiusM = placement?.radiusM ?? (loaFt ? loaFt * 0.3048 + (mapData?.settings.mooringSwingAllowanceM ?? 5) : null);

  // reloadTypes reads the permit types again, for example after the server says a spot was
  // just taken, so the browser shows it as taken.
  async function reloadTypes() {
    const { data } = await api.GET("/apply/permit-types");
    if (data) setTypes(data);
  }

  function chooseType(id: string) {
    setTypeId(id);
    setAnswers({});
    setHmAnswers({});
    setUnitId("");
    setMooringFieldId("");
    if (id !== typeId) {
      setMooringMode("existing");
    }
    setValidateError(null);
    // The note about a stale ?unit= link belongs to the linked type only.
    setUnitLinkStale(false);
  }

  // choose sets the type and, for an inventory type, the unit and the level the browser opens
  // on, after the form has loaded (a click on the harbor map). A unit is chosen only when the
  // type sells it and it is open; with no open unit given, no unit stays chosen. It returns
  // false when the type is unknown or cannot be chosen. The browser opens again (focus.seq)
  // only when the type, the level or the unit changes, so a second click on the same group
  // keeps the person's filter.
  function choose(id: string, opts: { unitId?: string; levelId?: string } = {}): boolean {
    const t = types.find((x) => x.id === id);
    if (!t) return false;
    const closed = mode === "admin" ? t.soldOut : t.state === "closed";
    if (closed) return false;
    const nodes = t.spatialMode === "inventory" ? (t.inventory?.nodes ?? []) : [];
    const unit = opts.unitId ? nodes.find((n) => n.id === opts.unitId) : undefined;
    const nextUnit = unit && unitOpen(unit) ? unit.id : "";
    const wanted = opts.levelId ?? unit?.parentId ?? null;
    const nextLevel = wanted && nodes.some((n) => n.id === wanted) ? wanted : null;
    const typeChanged = id !== typeId;
    if (typeChanged) {
      chooseType(id);
      // A mooring placed for the old type does not belong to the new one.
      setMooringId("");
      setMooringFieldId("");
      setMooringMode("existing");
      setNewPoint(null);
      setPlacement(null);
    } else {
      setUnitLinkStale(false);
    }
    setUnitId(nextUnit);
    if (typeChanged || nextUnit !== unitId || nextLevel !== focus.levelId) {
      setFocus((f) => ({ levelId: nextLevel, seq: f.seq + 1 }));
    }
    return true;
  }

  async function placeNew(lng: number, lat: number) {
    const seq = ++placeSeqRef.current;
    setNewPoint({ lng, lat });
    setPlacement(null);
    setValidateError(null);
    const point: Point = { type: "Point", coordinates: [lng, lat] };
    // The saved boat or typed LOA sizes the swing circle on the server.
    const body: components["schemas"]["ValidateRequest"] = { point: geo(point) };
    if (mode === "personal" && pickedVessel) {
      body.vesselId = pickedVessel.id;
    } else if (mode === "admin" && savedVessel) {
      body.vesselLoaFt = savedVessel.lengthFt;
    } else if (vesselLoa.trim() !== "") {
      const n = Number(vesselLoa);
      if (!Number.isFinite(n)) {
        setValidateError({ field: "vesselLoaFt", message: "Enter a boat length greater than 0 and at most 1000 ft." });
        return;
      }
      body.vesselLoaFt = n;
    }
    const { data, error, response } = await api.POST("/moorings/validate", { body });
    if (seq !== placeSeqRef.current) return;
    if (!response.ok || !data) {
      const msg = serverMessage(error) ?? "Could not check this location. Try another spot.";
      const field = serverField(error) ?? "point";
      setValidateError({ field, message: msg });
      return;
    }
    setPlacement({
      valid: data.valid,
      reasons: data.reasons ?? [],
      message: data.message ?? undefined,
      radiusM: data.radiusM ?? undefined,
    });
  }

  // The first thing still missing or invalid before the form can be sent, with its field name.
  function missingDetail(): ChoiceGap | null {
    if (vesselsLoading) return { field: null, message: "Loading the customer's vessels." };
    if (vesselPresetError && !vesselId) {
      return { field: "vesselId", message: "The linked vessel is unavailable for this customer. Choose a vessel." };
    }
    if (!type) return { field: "permitTypeId", message: "Choose a permit." };
    if (type.spatialMode === "mooring") {
      if (mooringMode === "existing" && !mooringId) {
        return { field: "mooringId", message: "Choose a mooring, or place a new one." };
      }
      if (mooringMode === "new" && !newPoint) {
        return { field: "point", message: "Click the map where the new mooring goes." };
      }
      if (mooringMode === "new" && validateError) {
        return validateError;
      }
      if (mooringMode === "new" && placement && !placement.valid) {
        return { field: "point", message: placement.message ?? "Move the mooring to an allowed spot." };
      }
      if (mooringMode === "field_waitlist") {
        if (!mooringFieldId) {
          return { field: "mooringFieldId", message: "Choose a mooring field." };
        }
        const field = mooringFields.find((f) => f.id === mooringFieldId);
        if (field && !field.waitlistOpen) {
          return { field: "mooringFieldId", message: "That mooring field's waitlist is closed." };
        }
      }
    }
    if (unitRequired && !unitId) return { field: "inventoryUnitId", message: "Choose a spot." };
    if (unitId && chosenUnit && !unitOpen(chosenUnit)) {
      return { field: "inventoryUnitId", message: "Choose another spot." };
    }
    for (const f of applicantFields) {
      const v = answers[f.id!];
      if (f.type === "number" && v !== undefined && v !== null && String(v).trim() !== "" && !Number.isFinite(Number(v))) {
        return { field: `custom.${f.id}`, message: `${f.label} must be a number.` };
      }
      if (!requiredAtSubmit(f.requirement)) continue;
      if (f.type === "boolean") {
        if (v !== true) return { field: `custom.${f.id}`, message: `Confirm ${f.label}.` };
        continue;
      }
      if (f.type === "document") {
        const hasDoc = Array.isArray(v)
          ? v.some((x) => typeof x === "string" && x.trim() !== "")
          : typeof v === "string" && v.trim() !== "";
        if (!hasDoc) return { field: `custom.${f.id}`, message: `Upload ${f.label}.` };
        continue;
      }
      if (v === undefined || v === null || (typeof v === "string" && v.trim() === "")) {
        return { field: `custom.${f.id}`, message: `Fill in ${f.label}.` };
      }
    }
    if (mode === "admin" && needsVessel && addingVessel) {
      return { field: "vesselId", message: "Finish adding the vessel, or cancel." };
    }
    if (needsVessel && !savedVessel) {
      if (!typedBoatAllowed) {
        if (mode === "admin") {
          return {
            field: "vesselId",
            message: customerId ? "Choose a vessel, or add one." : "Choose or add a customer first.",
          };
        }
        return { field: "vesselId", message: loggedIn ? "Choose your boat, or add one." : "Sign in to add your boat." };
      }
      const loaErr = vesselLoaError(vesselLoa);
      if (loaErr) return { field: "vesselLoaFt", message: loaErr };
      if (!vesselName.trim() || !vesselType.trim() || !(Number(vesselLoa) > 0)) {
        const field = !vesselName.trim() ? "vesselName" : !vesselType.trim() ? "vesselType" : "vesselLoaFt";
        return { field, message: "Enter the boat's name, type and length." };
      }
    }
    return null;
  }

  // The first thing still missing before the form can be sent, in words; null when complete.
  function missing(): string | null {
    return missingDetail()?.message ?? null;
  }

  function selection(): PermitSelection {
    // A number arrives from its input as text, and the server checks types: send numbers as
    // numbers, yes/no as booleans, and leave out answers left empty.
    const typed = (fields: typeof applicantFields, vals: Record<string, unknown>) => {
      const out: Record<string, unknown> = {};
      for (const f of fields) {
        const v = vals[f.id!];
        if (f.type === "boolean") out[f.id!] = !!v;
        else if (v !== undefined && v !== "" && v !== null) out[f.id!] = f.type === "number" ? Number(v) : v;
      }
      return out;
    };
    const sel: PermitSelection = { permitTypeId: typeId, fieldValues: typed(applicantFields, answers), hmFieldValues: typed(hmFields, hmAnswers) };
    if (type?.spatialMode === "inventory" && unitId) sel.inventoryUnitId = unitId;
    if (type?.spatialMode === "mooring") {
      if (mooringMode === "existing" && mooringId) sel.mooringId = mooringId;
      if (mooringMode === "new" && newPoint) sel.point = geo({ type: "Point", coordinates: [newPoint.lng, newPoint.lat] });
      if (mooringMode === "field_waitlist" && mooringFieldId) sel.mooringFieldId = mooringFieldId;
    }
    if (needsVessel) {
      if (savedVessel) sel.vesselId = savedVessel.id;
      else if (typedBoatAllowed) sel.vessel = { name: vesselName.trim(), type: vesselType.trim(), loaFt: vesselLoa ? Number(vesselLoa) : undefined };
    }
    return sel;
  }

  async function handleAdminVesselSaved(saved?: Vessel) {
    setAddingVessel(false);
    const targetCustomerId = customerIdRef.current;
    if (mode !== "admin" || !targetCustomerId) return;
    setVesselsLoading(true);
    try {
      const { data, response } = await api.GET("/admin/users/{id}/vessels", {
        params: { path: { id: targetCustomerId } },
      });
      if (customerIdRef.current !== targetCustomerId) return;
      if (!response.ok) {
        if (saved) {
          setCustomerVessels((cur) => (cur.some((v) => v.id === saved.id) ? cur : [...cur, saved]));
          setVesselId(saved.id);
          setVesselPresetError(false);
        }
        return;
      }
      const list = data ?? [];
      const merged = saved && !list.some((v) => v.id === saved.id) ? [...list, saved] : list;
      setCustomerVessels(merged);
      const pick = saved ?? merged[merged.length - 1] ?? null;
      if (pick) {
        setVesselId(pick.id);
        setVesselPresetError(false);
      }
    } catch {
      if (customerIdRef.current === targetCustomerId && saved) {
        setCustomerVessels((cur) => (cur.some((v) => v.id === saved.id) ? cur : [...cur, saved]));
        setVesselId(saved.id);
        setVesselPresetError(false);
      }
    } finally {
      if (customerIdRef.current === targetCustomerId) setVesselsLoading(false);
    }
  }

  function resetPlace() {
    setUnitId("");
    setMooringId("");
    setMooringFieldId("");
    setNewPoint(null);
    setPlacement(null);
    setValidateError(null);
    setAddingVessel(false);
    setAnswers({});
    setHmAnswers({});
  }

  return {
    customerId,
    vesselPresetError,
    vesselsLoading,
    mode,
    loggedIn,
    loaded,
    types,
    mapData,
    moorings,
    availableMoorings,
    mooringFields,
    openWaitlistFields,
    vesselTypeCatalog,
    vesselTypes,
    type,
    typeId,
    chooseType,
    choose,
    focus,
    unitId,
    setUnitId,
    inventoryNodes,
    unitLinkStale,
    reloadTypes,
    openUnitCount,
    unitLabel,
    mooringMode,
    setMooringMode,
    mooringId,
    setMooringId,
    mooringFieldId,
    setMooringFieldId,
    newPoint,
    placement,
    validateError,
    setValidateError,
    placeNew,
    radiusM,
    needsVessel,
    typedBoatAllowed,
    customerVessels,
    customerPolicies,
    policyError,
    reloadCustomerPolicies: () => loadCustomerPolicies(customerIdRef.current),
    addingVessel,
    setAddingVessel,
    handleAdminVesselSaved,
    vesselId,
    setVesselId,
    pickedVessel,
    setPickedVessel,
    savedVessel,
    vesselName,
    setVesselName,
    vesselType,
    setVesselType,
    vesselLoa,
    setVesselLoa,
    loaFt,
    applicantFields,
    hmFields,
    answers,
    setAnswers,
    hmAnswers,
    setHmAnswers,
    missing,
    missingDetail,
    selection,
    resetPlace,
  };
}

export type PermitChoiceState = ReturnType<typeof usePermitChoice>;
