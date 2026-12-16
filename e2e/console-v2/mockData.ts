export type PersonaName = "admin" | "super" | "impersonating" | "customer" | "visitor";

export const IDS = {
  adminUser: "00000000-0000-4000-8000-000000000001",
  superUser: "00000000-0000-4000-8000-000000000002",
  mooring114: "11111111-1111-4111-8111-000000000114",
  mooring115: "11111111-1111-4111-8111-000000000115",
  mooring116: "11111111-1111-4111-8111-000000000116",
  mooring117: "11111111-1111-4111-8111-000000000117",
  mooring118: "11111111-1111-4111-8111-000000000118",
  mooring119: "11111111-1111-4111-8111-000000000119",
  mooringField1: "22222222-2222-4222-8222-000000000001",
  restrictedArea1: "22222222-2222-4222-8222-000000000002",
  harbor1: "22222222-2222-4222-8222-000000000003",
  permitTypeMooring: "33333333-3333-4333-8333-000000000001",
  permitTypeKayak: "33333333-3333-4333-8333-000000000002",
  hmFieldGrade: "33333333-3333-4333-8333-000000000011",
  glCodeMooring: "33333333-3333-4333-8333-000000000021",
  permit115: "44444444-4444-4444-8444-000000000115",
  appPending: "55555555-5555-4555-8555-000000000001",
  appWaitlist: "55555555-5555-4555-8555-000000000002",
  userJane: "66666666-6666-4666-8666-000000000001",
  userSam: "66666666-6666-4666-8666-000000000002",
  vesselTypeSail: "77777777-7777-4777-8777-000000000010",
  vesselSeaBreeze: "77777777-7777-4777-8777-000000000001",
  vesselSaltSpray: "77777777-7777-4777-8777-000000000002",
  invRoot: "88888888-8888-4888-8888-000000000001",
  invUnit: "88888888-8888-4888-8888-000000000002",
  paton1: "99999999-9999-4999-8999-000000000001",
  incident1: "aaaaaaaa-aaaa-4aaa-8aaa-000000000001",
  invoice1: "bbbbbbbb-bbbb-4bbb-8bbb-000000000001",
  charge1: "bbbbbbbb-bbbb-4bbb-8bbb-000000000002",
  broadcast1: "cccccccc-cccc-4ccc-8ccc-000000000001",
  fieldDefTackle: "dddddddd-dddd-4ddd-8ddd-000000000001",
  provincetownTenantId: "eeeeeeee-eeee-4eee-8eee-000000000001",
  tracker834: "99999999-9999-4999-8999-000000000834",
} as const;

export const START_VIEW = {
  centerLng: -70.1865,
  centerLat: 42.0495,
  defaultZoom: 14.5,
} as const;

export const MOORING_FIELD_BOUNDS = {
  minLng: -70.204,
  maxLng: -70.168,
  minLat: 42.0466,
  maxLat: 42.06,
} as const;

export const RESTRICTED_AREA_BOUNDS = {
  minLng: -70.1878,
  maxLng: -70.1869,
  minLat: 42.0473,
  maxLat: 42.0481,
} as const;

// Moorings placed in exposed lower-right harbor quadrant (visible in Retracted, Visor,
// Half down, Left side at both 1440x900 and 390x844, with M-115 in far-right strip for
// mobile Left side drawer), plus M-118 (desktop upper-left) and M-119 (shared upper-center)
// for Retracted-exposed / Visor-occluded tests.
export const MOORING_COORDS = {
  [IDS.mooring114]: [-70.18568, 42.0486] as [number, number],
  [IDS.mooring115]: [-70.1824, 42.04801] as [number, number],
  [IDS.mooring116]: [-70.18407, 42.04873] as [number, number],
  [IDS.mooring117]: [-70.18453, 42.04725] as [number, number],
  [IDS.mooring118]: [-70.1974, 42.056] as [number, number],
  [IDS.mooring119]: [-70.1865, 42.05563] as [number, number],
};

// Exposed open-water coordinates and deterministic hazard coordinates visible on both
// 1440x900 and 390x844 in exposed lower-right/center water clear of MapLibre controls.
export const WATER_COORDS = {
  openLowerRight: [-70.18252, 42.04698] as [number, number],
  validMoveSpot: [-70.18586, 42.04711] as [number, number],
  // 10.545 px East of M-115 at zoom 14.5 (~26.45 m): clears 9 px dot under both raw +/-1 px
  // and Math.round +/-1 px jitter while staying under the 30 m neighbor limit (max ~29.96 m).
  tooCloseToM115: [-70.18208, 42.04801] as [number, number],
  inRestrictedArea: [-70.18732, 42.0477] as [number, number],
  outsideField: [-70.18483, 42.04616] as [number, number],
} as const;

export interface MockMooringRecord {
  id: string;
  geom: { type: "Point"; coordinates: [number, number] };
  reservedRadiusM: number | null;
  status: "available" | "applied_for" | "assigned" | "inactive" | "expired_reserved" | "expired" | "removed" | "derelict";
  tenure: "available" | "applied_for" | "assigned" | "inactive" | "expired_reserved" | "expired" | "removed" | "derelict";
  physicalState: "unknown" | "planned" | "set_in_service" | "out_of_water" | "damaged" | "derelict" | "removed";
  ownerUserId: string | null;
  label: string;
  useClass: string | null;
  season: string | null;
  ratedCapacityFt: number | null;
  transientUse: boolean | null;
  measuredDepthM: number | null;
  shallowestSwingDepthM: number | null;
  fieldValues: Record<string, unknown>;
  removedAt: string | null;
  holderName?: string | null;
  holderEmail?: string | null;
  vesselId?: string | null;
  vesselName?: string | null;
  vesselType?: string | null;
  vesselLoaFt?: number | null;
  permitId?: string | null;
  permitNumber?: string | null;
}

export interface MockState {
  persona: PersonaName;
  tenant: {
    slug: string;
    name: string;
    theme: { primaryColor: string; logoUrl: string | null };
    tier: "standard";
    transactionFeeCents: number;
    features: {
      chart: boolean;
      townSheet: boolean;
      messaging: boolean;
      waitlists: boolean;
      permits: boolean;
    };
  };
  adminNavigationOrder: string[];
  mapSettings: {
    centerLng: number;
    centerLat: number;
    defaultZoom: number;
    defaultReservedRadiusM: number;
    ownershipVisibility: string;
    mooringSwingAllowanceM: number;
    depthSafetyMarginM: number;
    depthUnit: "ft" | "m";
    hasDepthSurvey: boolean;
    hasSonarSurvey: boolean;
    depthCoverage: null;
    depthRange: null;
    description: string;
    season: string;
    vhfChannel: string;
  };
  moorings: MockMooringRecord[];
  mooringFieldDefinitions: Array<Record<string, unknown>>;
  mooringInspections: Record<string, Array<Record<string, unknown>>>;
  mooringPositionChecks: Record<string, Array<Record<string, unknown>>>;
  mooringFields: Array<{
    id: string;
    name: string;
    geom: Record<string, unknown>;
    waitlistOpen: boolean;
    removedAt: null;
  }>;
  restrictedAreas: Array<{
    id: string;
    name: string;
    geom: Record<string, unknown>;
    removedAt: null;
  }>;
  harbors: Array<{
    id: string;
    name: string;
    geom: Record<string, unknown>;
    removedAt: null;
  }>;
  permitTypes: Array<Record<string, unknown>>;
  applyPermitTypes: Array<Record<string, unknown>>;
  permits: Array<Record<string, unknown>>;
  applications: Array<Record<string, unknown>>;
  applicationDetails: Record<string, Record<string, unknown>>;
  permitViews: Record<string, Record<string, unknown>>;
  users: Array<Record<string, unknown>>;
  userProfiles: Record<string, Record<string, unknown>>;
  vessels: Array<Record<string, unknown>>;
  vesselTypes: Array<Record<string, unknown>>;
  profileFields: Array<Record<string, unknown>>;
  inventoryRoots: Array<Record<string, unknown>>;
  inventoryRecords: Array<Record<string, unknown>>;
  inventoryPlaceDetail: Record<string, Record<string, unknown>>;
  patons: Array<Record<string, unknown>>;
  incidents: Array<Record<string, unknown>>;
  incidentDetails: Record<string, Record<string, unknown>>;
  conversations: Array<Record<string, unknown>>;
  broadcasts: Array<Record<string, unknown>>;
  officeThreads: Record<string, Record<string, unknown>>;
  meMessages: Array<Record<string, unknown>>;
  invoices: Array<Record<string, unknown>>;
  charges: Array<Record<string, unknown>>;
  actionItems: Array<Record<string, unknown>>;
  tablePreferences: Array<Record<string, unknown>>;
  authorities: Array<Record<string, unknown>>;
  municipalities: Array<Record<string, unknown>>;
  trackerItems: Array<Record<string, unknown>>;
  trackerApiKeys: Array<Record<string, unknown>>;
  complianceProgram: Record<string, unknown>;
  glCodes: Array<Record<string, unknown>>;
  financeSettings: Record<string, unknown>;
  twoFactorPolicy: { employees: boolean; customers: boolean };
  platformPeople: Array<Record<string, unknown>>;
  townHidden: Record<string, boolean>;
  townWebsite: Record<string, string>;
  unhandledApiRequests: string[];
}

export function createMockState(persona: PersonaName = "admin"): MockState {
  const harborPolygon = {
    type: "Polygon",
    coordinates: [
      [
        [-70.208, 42.036],
        [-70.165, 42.036],
        [-70.165, 42.063],
        [-70.208, 42.063],
        [-70.208, 42.036],
      ],
    ],
  };

  const mooringFieldPolygon = {
    type: "Polygon",
    coordinates: [
      [
        [MOORING_FIELD_BOUNDS.minLng, MOORING_FIELD_BOUNDS.minLat],
        [MOORING_FIELD_BOUNDS.maxLng, MOORING_FIELD_BOUNDS.minLat],
        [MOORING_FIELD_BOUNDS.maxLng, MOORING_FIELD_BOUNDS.maxLat],
        [MOORING_FIELD_BOUNDS.minLng, MOORING_FIELD_BOUNDS.maxLat],
        [MOORING_FIELD_BOUNDS.minLng, MOORING_FIELD_BOUNDS.minLat],
      ],
    ],
  };

  const restrictedPolygon = {
    type: "Polygon",
    coordinates: [
      [
        [RESTRICTED_AREA_BOUNDS.minLng, RESTRICTED_AREA_BOUNDS.minLat],
        [RESTRICTED_AREA_BOUNDS.maxLng, RESTRICTED_AREA_BOUNDS.minLat],
        [RESTRICTED_AREA_BOUNDS.maxLng, RESTRICTED_AREA_BOUNDS.maxLat],
        [RESTRICTED_AREA_BOUNDS.minLng, RESTRICTED_AREA_BOUNDS.maxLat],
        [RESTRICTED_AREA_BOUNDS.minLng, RESTRICTED_AREA_BOUNDS.minLat],
      ],
    ],
  };

  const moorings: MockMooringRecord[] = [
    {
      id: IDS.mooring114,
      geom: { type: "Point", coordinates: [...MOORING_COORDS[IDS.mooring114]] },
      reservedRadiusM: 15,
      status: "available",
      tenure: "available",
      physicalState: "set_in_service",
      ownerUserId: null,
      label: "M-114",
      useClass: "Recreational",
      season: "2026",
      ratedCapacityFt: 32,
      transientUse: false,
      measuredDepthM: 3.8,
      shallowestSwingDepthM: 3.4,
      fieldValues: { tackle_note: "500 lb mushroom, 3/4 in chain" },
      removedAt: null,
    },
    {
      id: IDS.mooring115,
      geom: { type: "Point", coordinates: [...MOORING_COORDS[IDS.mooring115]] },
      reservedRadiusM: 15,
      status: "assigned",
      tenure: "assigned",
      physicalState: "set_in_service",
      ownerUserId: IDS.userJane,
      label: "M-115",
      useClass: "Recreational",
      season: "2026",
      ratedCapacityFt: 36,
      transientUse: false,
      measuredDepthM: 4.1,
      shallowestSwingDepthM: 3.7,
      fieldValues: { tackle_note: "750 lb mushroom, inspected 2026" },
      removedAt: null,
      holderName: "Jane Doe",
      holderEmail: "jane@example.com",
      vesselId: IDS.vesselSeaBreeze,
      vesselName: "Sea Breeze",
      vesselType: "Sailboat",
      vesselLoaFt: 28,
      permitId: IDS.permit115,
      permitNumber: "M-2026-015",
    },
    {
      id: IDS.mooring116,
      geom: { type: "Point", coordinates: [...MOORING_COORDS[IDS.mooring116]] },
      reservedRadiusM: 15,
      status: "available",
      tenure: "available",
      physicalState: "set_in_service",
      ownerUserId: null,
      label: "M-116",
      useClass: "Recreational",
      season: "2026",
      ratedCapacityFt: 26,
      transientUse: true,
      measuredDepthM: 3.2,
      shallowestSwingDepthM: 2.9,
      fieldValues: { tackle_note: "350 lb pyramid" },
      removedAt: null,
    },
    {
      id: IDS.mooring117,
      geom: { type: "Point", coordinates: [...MOORING_COORDS[IDS.mooring117]] },
      reservedRadiusM: 15,
      status: "applied_for",
      tenure: "applied_for",
      physicalState: "planned",
      ownerUserId: IDS.userSam,
      label: "M-117",
      useClass: "Recreational",
      season: "2026",
      ratedCapacityFt: 28,
      transientUse: false,
      measuredDepthM: 3.5,
      shallowestSwingDepthM: 3.2,
      fieldValues: { tackle_note: "Pending placement inspection" },
      removedAt: null,
    },
    {
      id: IDS.mooring118,
      geom: { type: "Point", coordinates: [...MOORING_COORDS[IDS.mooring118]] },
      reservedRadiusM: 15,
      status: "assigned",
      tenure: "assigned",
      physicalState: "set_in_service",
      ownerUserId: IDS.userSam,
      label: "M-118",
      useClass: "Commercial",
      season: "2026",
      ratedCapacityFt: 40,
      transientUse: false,
      measuredDepthM: 4.5,
      shallowestSwingDepthM: 4.1,
      fieldValues: { tackle_note: "1000 lb granite block" },
      removedAt: null,
      holderName: "Sam Skipper",
      holderEmail: "sam@example.com",
      vesselId: IDS.vesselSaltSpray,
      vesselName: "Salt Spray",
      vesselType: "Sailboat",
      vesselLoaFt: 24,
    },
    {
      id: IDS.mooring119,
      geom: { type: "Point", coordinates: [...MOORING_COORDS[IDS.mooring119]] },
      reservedRadiusM: 15,
      status: "available",
      tenure: "available",
      physicalState: "set_in_service",
      ownerUserId: null,
      label: "M-119",
      useClass: "Recreational",
      season: "2026",
      ratedCapacityFt: 30,
      transientUse: false,
      measuredDepthM: 4.0,
      shallowestSwingDepthM: 3.6,
      fieldValues: { tackle_note: "600 lb mushroom" },
      removedAt: null,
    },
  ];

  const profileFields = [
    {
      key: "full_address",
      label: "Mailing address",
      type: "text",
      requirement: "optional",
      builtIn: true,
      position: 1,
    },
  ];

  const mooringPermitFields = [
    {
      id: IDS.hmFieldGrade,
      label: "Chain grade",
      type: "text",
      requirement: "optional",
      hmAssigned: true,
    },
  ];

  const permitTypes = [
    {
      id: IDS.permitTypeMooring,
      name: "Seasonal Mooring",
      slug: "seasonal-mooring",
      description: "Annual private mooring permit in Provincetown Harbor.",
      standardConditions: "Inspect tackle annually by June 1.",
      priceCents: 25000,
      glCode: "4100-MOOR",
      glCodeId: IDS.glCodeMooring,
      active: true,
      billingPeriod: "seasonal",
      spatialMode: "mooring",
      areaGeom: null,
      waitlistFeeCents: 2500,
      requiresVessel: true,
      pricingMode: "flat",
      minimumChargeCents: 0,
      waitlistMode: "when_full",
      capacityMode: "unlimited",
      capacity: 0,
      waitlistAutoOffer: false,
      expirationMode: "calendar_year_end",
      expirationIntervalMonths: 0,
      renewable: true,
      renewalGraceDays: 30,
      sold: 2,
      capacityTotal: null,
      waitlistCount: 1,
      fields: mooringPermitFields,
      inventoryNodeIds: [],
      removedAt: null,
    },
    {
      id: IDS.permitTypeKayak,
      name: "Kayak Rack",
      slug: "kayak-rack",
      description: "Seasonal municipal kayak rack slot.",
      standardConditions: "Display town sticker on bow.",
      priceCents: 9500,
      glCode: "4100-MOOR",
      glCodeId: IDS.glCodeMooring,
      active: true,
      billingPeriod: "seasonal",
      spatialMode: "inventory",
      areaGeom: null,
      waitlistFeeCents: 0,
      requiresVessel: false,
      pricingMode: "flat",
      minimumChargeCents: 0,
      waitlistMode: "none",
      capacityMode: "inventory",
      capacity: 1,
      waitlistAutoOffer: false,
      expirationMode: "calendar_year_end",
      expirationIntervalMonths: 0,
      renewable: true,
      renewalGraceDays: 14,
      sold: 0,
      capacityTotal: 1,
      waitlistCount: 0,
      fields: [],
      inventoryNodeIds: [IDS.invRoot],
      removedAt: null,
    },
  ];

  const applyPermitTypes = [
    {
      id: IDS.permitTypeMooring,
      name: "Seasonal Mooring",
      slug: "seasonal-mooring",
      description: "Annual private mooring permit in Provincetown Harbor.",
      standardConditions: "Inspect tackle annually by June 1.",
      priceCents: 25000,
      billingPeriod: "seasonal",
      spatialMode: "mooring",
      requiresVessel: true,
      pricingMode: "flat",
      minimumChargeCents: 0,
      waitlistMode: "when_full",
      capacityMode: "unlimited",
      available: null,
      soldOut: false,
      state: "open",
      fields: mooringPermitFields,
      inventory: null,
    },
  ];

  const permits = [
    {
      id: IDS.permit115,
      permitTypeId: IDS.permitTypeMooring,
      permitTypeName: "Seasonal Mooring",
      permitNumber: "M-2026-015",
      status: "active",
      periodStart: "2026-05-01",
      periodEnd: "2026-10-31",
      fieldValues: {},
      spotLabel: "M-115",
      mooringId: IDS.mooring115,
      conditional: false,
      standardConditions: "Inspect tackle annually by June 1.",
      specialConditions: "",
      holderUserId: IDS.userJane,
      holderEmail: "jane@example.com",
      holderName: "Jane Doe",
      applicationId: null,
    },
  ];

  const pendingPointGeoJson = JSON.stringify({
    type: "Point",
    coordinates: [-70.18316, 42.049],
  });

  const applications = [
    {
      id: IDS.appPending,
      kind: "point",
      status: "submitted",
      reference: "2026-0041",
      note: "Requesting inner harbor mooring near MacMillan.",
      point: pendingPointGeoJson,
      mooringId: null,
      permitTypeName: "Seasonal Mooring",
      fieldValues: {},
      applicantEmail: "sam@example.com",
      applicantName: "Sam Skipper",
      phone: "+15085550142",
      vessel: { name: "Salt Spray", type: "Sailboat", loaFt: 24 },
      waitlistPosition: null,
      waitlistSize: null,
      waitlistedAt: null,
      permitNumber: null,
      permitStatus: null,
      paymentState: "unbilled",
      balanceCents: 0,
      paidCents: 0,
      feeCents: 25000,
      feeEstimated: true,
      paymentFailed: false,
    },
    {
      id: IDS.appWaitlist,
      kind: "field_waitlist",
      status: "waitlisted",
      reference: "2026-0042",
      note: "Waiting for inner field.",
      point: "",
      mooringId: null,
      permitTypeName: "Seasonal Mooring",
      fieldValues: {},
      applicantEmail: "jane@example.com",
      applicantName: "Jane Doe",
      phone: "+15085550199",
      vessel: { name: "Sea Breeze", type: "Sailboat", loaFt: 28 },
      waitlistPosition: 1,
      waitlistSize: 1,
      waitlistedAt: "2026-03-10T14:00:00Z",
      permitNumber: null,
      permitStatus: null,
      paymentState: "unbilled",
      balanceCents: 0,
      paidCents: 0,
      feeCents: 25000,
      feeEstimated: true,
      paymentFailed: false,
    },
  ];

  const applicationDetails: Record<string, Record<string, unknown>> = {
    [IDS.appPending]: {
      id: IDS.appPending,
      kind: "point",
      status: "submitted",
      reference: "2026-0041",
      note: "Requesting inner harbor mooring near MacMillan.",
      createdAt: "2026-04-01T12:00:00Z",
      permitTypeName: "Seasonal Mooring",
      permitNumber: "",
      fieldValues: {},
      point: pendingPointGeoJson,
      proposedPoint: "",
      mooringId: null,
      waitlistPosition: null,
      waitlistSize: null,
      waitlistedAt: null,
      rejectedOffers: 0,
      offeredMooringId: null,
      applicant: {
        userId: IDS.userSam,
        displayName: "Sam Skipper",
        email: "sam@example.com",
        phone: "+15085550142",
        accountStatus: "active",
        emailVerified: true,
        createdAt: "2026-01-10T10:00:00Z",
        profileValues: { full_address: "12 Bradford St, Provincetown, MA" },
        profileComplete: true,
      },
      vessel: {
        id: IDS.vesselSaltSpray,
        name: "Salt Spray",
        typeName: "Sailboat",
        lengthFt: 24,
        commercial: false,
        fieldValues: {},
        heroPhotoId: null,
        removedAt: null,
      },
      vesselSnapshot: { name: "Salt Spray", type: "Sailboat", loaFt: 24, draftFt: 4.5 },
      events: [
        {
          fromStatus: null,
          toStatus: "submitted",
          actorKind: "applicant",
          actorName: "Sam Skipper",
          note: "Submitted online",
          createdAt: "2026-04-01T12:00:00Z",
        },
      ],
      messages: [],
      emailActivity: [],
    },
    [IDS.appWaitlist]: {
      id: IDS.appWaitlist,
      kind: "field_waitlist",
      status: "waitlisted",
      reference: "2026-0042",
      note: "Waiting for inner field.",
      createdAt: "2026-03-10T14:00:00Z",
      permitTypeName: "Seasonal Mooring",
      permitNumber: "",
      fieldValues: {},
      point: "",
      proposedPoint: "",
      mooringId: null,
      waitlistPosition: 1,
      waitlistSize: 1,
      waitlistedAt: "2026-03-10T14:00:00Z",
      rejectedOffers: 0,
      offeredMooringId: null,
      applicant: {
        userId: IDS.userJane,
        displayName: "Jane Doe",
        email: "jane@example.com",
        phone: "+15085550199",
        accountStatus: "active",
        emailVerified: true,
        createdAt: "2025-05-01T10:00:00Z",
        profileValues: { full_address: "260 Commercial St, Provincetown, MA" },
        profileComplete: true,
      },
      vessel: {
        id: IDS.vesselSeaBreeze,
        name: "Sea Breeze",
        typeName: "Sailboat",
        lengthFt: 28,
        commercial: false,
        fieldValues: {},
        heroPhotoId: null,
        removedAt: null,
      },
      vesselSnapshot: { name: "Sea Breeze", type: "Sailboat", loaFt: 28, draftFt: 5 },
      events: [],
      messages: [],
      emailActivity: [],
    },
  };

  const permitViews: Record<string, Record<string, unknown>> = {
    [IDS.permit115]: {
      phase: "granted",
      permitId: IDS.permit115,
      applicationId: null,
      reference: "",
      permitTypeName: "Seasonal Mooring",
      permitNumber: "M-2026-015",
      status: "active",
      conditional: false,
      standardConditions: "Inspect tackle annually by June 1.",
      specialConditions: "",
      periodStart: "2026-05-01",
      periodEnd: "2026-10-31",
      location: {
        kind: "mooring",
        label: "M-115",
        point: JSON.stringify({ type: "Point", coordinates: MOORING_COORDS[IDS.mooring115] }),
      },
      vesselName: "Sea Breeze",
      vesselType: "Sailboat",
      vesselLoaFt: 28,
      effectiveMaxLoaFt: 28,
      vessels: [],
      holderName: "Jane Doe",
      holderEmail: "jane@example.com",
      approvedByName: "Harbormaster Alex",
      fieldValues: {},
      charges: [],
      balanceCents: 0,
      renewable: true,
      renewableNow: false,
      renewalGraceDays: 30,
      appliedAt: "2026-04-15T10:00:00Z",
      priceCents: 25000,
      pricingMode: "flat",
      minimumChargeCents: 0,
      paymentState: "paid",
      estimatedFeeCents: 25000,
      billingPeriod: "seasonal",
      insurance: null,
      outstanding: [],
      waitlistPosition: null,
      waitlistSize: null,
      waitlistedAt: null,
      rejectedOffers: 0,
      offeredMooringId: null,
      offerHistory: [],
      activity: [],
    },
    "M-2026-015": null as unknown as Record<string, unknown>,
    [IDS.appPending]: {
      phase: "application",
      permitId: null,
      applicationId: IDS.appPending,
      reference: "2026-0041",
      permitTypeName: "Seasonal Mooring",
      permitNumber: "",
      status: "submitted",
      conditional: false,
      standardConditions: "Inspect tackle annually by June 1.",
      specialConditions: "",
      periodStart: null,
      periodEnd: null,
      location: {
        kind: "mooring",
        label: "",
        point: pendingPointGeoJson,
      },
      vesselName: "Salt Spray",
      vesselType: "Sailboat",
      vesselLoaFt: 24,
      effectiveMaxLoaFt: 24,
      vessels: [],
      holderName: "Sam Skipper",
      holderEmail: "sam@example.com",
      approvedByName: null,
      fieldValues: {},
      charges: [],
      balanceCents: 0,
      renewable: true,
      renewableNow: false,
      renewalGraceDays: 30,
      appliedAt: "2026-04-01T12:00:00Z",
      priceCents: 25000,
      pricingMode: "flat",
      minimumChargeCents: 0,
      paymentState: "unbilled",
      estimatedFeeCents: 25000,
      billingPeriod: "seasonal",
      insurance: null,
      outstanding: [],
      waitlistPosition: null,
      waitlistSize: null,
      waitlistedAt: null,
      rejectedOffers: 0,
      offeredMooringId: null,
      offerHistory: [],
      activity: [],
    },
    [IDS.appWaitlist]: {
      phase: "application",
      permitId: null,
      applicationId: IDS.appWaitlist,
      reference: "2026-0042",
      permitTypeName: "Seasonal Mooring",
      permitNumber: "",
      status: "waitlisted",
      conditional: false,
      standardConditions: "Inspect tackle annually by June 1.",
      specialConditions: "",
      periodStart: null,
      periodEnd: null,
      location: { kind: "none", label: "", point: "" },
      vesselName: "Sea Breeze",
      vesselType: "Sailboat",
      vesselLoaFt: 28,
      effectiveMaxLoaFt: 28,
      vessels: [],
      holderName: "Jane Doe",
      holderEmail: "jane@example.com",
      approvedByName: null,
      fieldValues: {},
      charges: [],
      balanceCents: 0,
      renewable: true,
      renewableNow: false,
      renewalGraceDays: 30,
      appliedAt: "2026-03-10T14:00:00Z",
      priceCents: 25000,
      pricingMode: "flat",
      minimumChargeCents: 0,
      paymentState: "unbilled",
      estimatedFeeCents: 25000,
      billingPeriod: "seasonal",
      insurance: null,
      outstanding: [],
      waitlistPosition: 1,
      waitlistSize: 1,
      waitlistedAt: "2026-03-10T14:00:00Z",
      rejectedOffers: 0,
      offeredMooringId: null,
      offerHistory: [],
      activity: [],
    },
  };
  permitViews["M-2026-015"] = permitViews[IDS.permit115];

  const users = [
    {
      id: IDS.userJane,
      email: "jane@example.com",
      phone: "+15085550199",
      role: "user",
      status: "active",
      displayName: "Jane Doe",
      emailVerified: true,
      vesselCount: 1,
      photoUpdatedAt: null,
      twoFactorKinds: [],
    },
    {
      id: IDS.userSam,
      email: "sam@example.com",
      phone: "+15085550142",
      role: "user",
      status: "active",
      displayName: "Sam Skipper",
      emailVerified: true,
      vesselCount: 1,
      photoUpdatedAt: null,
      twoFactorKinds: [],
    },
  ];

  const vessels = [
    {
      id: IDS.vesselSeaBreeze,
      userId: IDS.userJane,
      ownerEmail: "jane@example.com",
      ownerName: "Jane Doe",
      ownerMemberId: IDS.userJane,
      vesselTypeId: IDS.vesselTypeSail,
      typeName: "Sailboat",
      name: "Sea Breeze",
      lengthFt: 28,
      commercial: false,
      insurancePolicyId: null,
      fieldValues: {},
      heroPhotoId: null,
      removedAt: null,
    },
    {
      id: IDS.vesselSaltSpray,
      userId: IDS.userSam,
      ownerEmail: "sam@example.com",
      ownerName: "Sam Skipper",
      ownerMemberId: IDS.userSam,
      vesselTypeId: IDS.vesselTypeSail,
      typeName: "Sailboat",
      name: "Salt Spray",
      lengthFt: 24,
      commercial: false,
      insurancePolicyId: null,
      fieldValues: {},
      heroPhotoId: null,
      removedAt: null,
    },
  ];

  const vesselTypes = [
    {
      id: IDS.vesselTypeSail,
      name: "Sailboat",
      slug: "sailboat",
      insuranceShow: "always",
      insuranceRequired: "optional",
      fields: [],
    },
  ];

  const inventoryRoots = [
    {
      id: IDS.invRoot,
      name: "Kayak racks",
      slug: "kayak-racks",
      active: true,
      openCount: 1,
      totalCount: 1,
      unlimited: false,
      heldCount: 0,
      removedAt: null,
    },
  ];

  const inventoryRecords = [
    {
      id: IDS.invUnit,
      parentId: IDS.invRoot,
      rootId: IDS.invRoot,
      name: "Slot 1",
      code: "KR-A1",
      title: "Rack A · Slot 1",
      pathLabel: "Kayak racks › Slot 1",
      siteId: null,
      siteName: null,
      active: true,
      effectiveActive: true,
      retiredByAncestor: false,
      status: "open",
      capacity: 1,
      unlimited: false,
      heldCount: 0,
      availableCount: 1,
      gpsSource: "own",
      gpsMissing: false,
      markerPoint: [-70.185, 42.05],
      traits: {},
      permitTypes: [{ id: IDS.permitTypeKayak, name: "Kayak Rack", slug: "kayak-rack" }],
      holder: null,
      vessel: null,
    },
  ];

  const inventoryPlaceDetail: Record<string, Record<string, unknown>> = {
    [IDS.invUnit]: {
      root: { id: IDS.invRoot, name: "Kayak racks", slug: "kayak-racks", active: true },
      node: {
        id: IDS.invUnit,
        parentId: IDS.invRoot,
        rootId: IDS.invRoot,
        kind: "unit",
        name: "Slot 1",
        slug: "",
        code: "KR-A1",
        position: 1,
        title: "Rack A · Slot 1",
        pathLabel: "Kayak racks › Slot 1",
        ancestors: [],
        active: true,
        effectiveActive: true,
        retiredByAncestor: false,
        retiredAncestorName: null,
        sharesLocation: false,
        status: "open",
        openCount: 1,
        totalCount: 1,
        capacity: 1,
        unlimited: false,
        heldCount: 0,
        availableCount: 1,
        gpsSource: "own",
        gpsMissing: false,
        inheritedFromName: null,
        markerPoint: [-70.185, 42.05],
        geom: { type: "Point", coordinates: [-70.185, 42.05] },
        traits: {},
        photos: [],
        holder: null,
        removedAt: null,
      },
      traitDefs: [],
      permitTypes: [{ id: IDS.permitTypeKayak, name: "Kayak Rack", slug: "kayak-rack" }],
      activePermits: [],
      pastPermits: [],
      pendingApplications: [],
      vessels: [],
      activity: [],
    },
  };

  const patons = [
    {
      id: IDS.paton1,
      aidName: "Breakwater Light A",
      llnrOrLocalId: "LLNR-101",
      waterway: "Provincetown Harbor",
      permittedPoint: { type: "Point", coordinates: [-70.1885, 42.0505] },
      permittedLng: -70.1885,
      permittedLat: 42.0505,
      structureType: "Pile",
      colorAndDaymark: "Red daymark",
      characteristicOrSignal: "Fl R 4s",
      seasonalDates: "May 1 - Nov 1",
      ownerContact: "Harbormaster Office",
      latestStatus: "on_station",
      latestCheckedAt: "2026-06-01T10:00:00Z",
      latestDistanceM: 0.4,
      checkCount: 1,
      createdAt: "2026-01-01T00:00:00Z",
      updatedAt: "2026-06-01T10:00:00Z",
      removedAt: null,
    },
  ];

  const incidents = [
    {
      id: IDS.incident1,
      incidentNumber: "INC-2026-001",
      title: "Channel marker drift",
      incidentType: "navigation",
      status: "open",
      occurredAt: "2026-06-15T09:00:00Z",
      locationText: "MacMillan Approach",
      responsibleName: "Harbormaster Alex",
      entryCount: 0,
      reportCount: 0,
      activeShareCount: 0,
      createdByName: "Harbormaster Alex",
      createdAt: "2026-06-15T09:15:00Z",
      updatedAt: "2026-06-15T09:15:00Z",
    },
  ];

  const incidentDetails: Record<string, Record<string, unknown>> = {
    [IDS.incident1]: {
      ...incidents[0],
      weatherText: "Clear, 8 kt SW",
      responsibleUserId: IDS.adminUser,
      responsibleIdentityId: IDS.adminUser,
      involvedPeople: [],
      selectedAttachmentIds: [],
      narrative: "Observed buoy slightly south of station during morning patrol.",
      findings: "",
      actionsTaken: "",
      outcome: "",
      followUp: "",
      entries: [],
      attachments: [],
      custodyTransfers: [],
      reports: [],
      shares: [],
    },
  };

  const conversations = [
    {
      kind: "application",
      id: IDS.appPending,
      title: "Seasonal Mooring · 2026-0041",
      lastAt: "2026-04-01T12:00:00Z",
      lastSnippet: "Submitted online",
      lastFromRole: "resident",
      lastFromName: "Sam Skipper",
      unread: true,
      needsReply: true,
      link: `/console/applications/${IDS.appPending}`,
      vesselId: IDS.vesselSaltSpray,
      vesselName: "Salt Spray",
      applicationId: IDS.appPending,
      permitNumber: null,
      counterpartUserId: IDS.userSam,
      counterpartName: "Sam Skipper",
    },
  ];

  const broadcasts = [
    {
      id: IDS.broadcast1,
      senderEmail: "harbormaster@provincetown-ma.gov",
      subject: "Spring harbor opening",
      body: "Mooring inspections begin May 1.",
      channels: ["email", "in_app"],
      audienceSummary: "All permit holders",
      recipientCount: 2,
      createdAt: "2026-04-15T09:00:00Z",
      pending: 0,
      sent: 2,
      failed: 0,
      skipped: 0,
    },
  ];

  const charges = [
    {
      id: IDS.charge1,
      kind: "permit_fee",
      description: "Seasonal Mooring — M-2026-015",
      amountCents: 25000,
      glCode: "4100-MOOR",
      status: "owed",
      permitId: IDS.permit115,
      applicationId: null,
      invoiceId: IDS.invoice1,
      paymentId: null,
      cardBrand: null,
      cardLast4: null,
      createdAt: "2026-05-01T10:00:00Z",
      holderUserId: IDS.userJane,
      holderEmail: "jane@example.com",
      holderName: "Jane Doe",
    },
  ];

  const invoices = [
    {
      id: IDS.invoice1,
      reference: "2026-0099",
      status: "open",
      memo: "2026 Seasonal Mooring Fee",
      issuedAt: "2026-05-01T10:00:00Z",
      paidAt: null,
      totalCents: 25000,
      balanceCents: 25000,
      payable: true,
      payments: [],
      holderUserId: IDS.userJane,
      holderEmail: "jane@example.com",
      holderName: "Jane Doe",
      charges,
      lastEmailedAt: null,
      emails: [],
    },
  ];

  const authorities = [
    {
      geoid: "2500155500",
      name: "Provincetown",
      state: "MA",
      suggestedSlug: "provincetown",
      coastal: true,
      hidden: false,
      active: true,
      authorityId: IDS.provincetownTenantId,
      authoritySlug: "provincetown",
      authorityName: "Provincetown Harbor",
      primaryColor: "#0ea5e9",
      tier: "standard",
      transactionFeeCents: 0,
      features: {
        chart: true,
        townSheet: true,
        messaging: true,
        waitlists: true,
        permits: true,
      },
      researchStatus: "up_to_date",
      needsReviewCount: 0,
    },
  ];

  const municipalities = [
    {
      id: IDS.provincetownTenantId,
      slug: "provincetown",
      name: "Provincetown Harbor",
      primaryColor: "#0ea5e9",
      logoUrl: null,
      tier: "standard",
      transactionFeeCents: 0,
      features: {
        chart: true,
        townSheet: true,
        messaging: true,
        waitlists: true,
        permits: true,
      },
      createdAt: "2026-01-01T00:00:00Z",
    },
  ];

  const trackerItems = [
    {
      id: IDS.tracker834,
      number: 834,
      kind: "feature",
      title: "Console V2",
      status: "in_progress",
      priority: "P1",
      areas: ["maps", "platform"],
      verified: false,
      partlyBuilt: true,
      reporterName: "pete@pierkeeper.com",
      source: "github",
      githubIssueNumber: 834,
      githubState: "open",
      githubUrl: "https://github.com/Town-of-Provincetown/pierkeeper/issues/834",
      assignees: [],
      pullRequests: [],
      createdAt: "2026-12-01T00:00:00Z",
      updatedAt: "2026-12-16T00:00:00Z",
      whatItDoes: "",
      howItDoesIt: "",
      whatHappened: "",
      whatShouldHaveHappened: "",
      stepsToRecreate: "",
      githubBody: "Unified Console V2 over the live full-viewport harbor chart.",
      municipality: {
        id: IDS.provincetownTenantId,
        slug: "provincetown",
        name: "Provincetown Harbor",
      },
      pageUrl: "/provincetown",
      links: [],
      githubIssues: [],
      sourceItems: [],
      attachments: [],
    },
  ];

  const glCodes = [
    {
      id: IDS.glCodeMooring,
      code: "4100-MOOR",
      description: "Mooring permits",
      active: true,
      permitTypeCount: 2,
      usedByFee: false,
      chargeCount: 1,
      productCount: 0,
      removedAt: null,
    },
  ];

  const financeSettings = {
    convenienceFeeMode: "absorb",
    convenienceFeePercentBp: 290,
    convenienceFeeFixedCents: 30,
    convenienceFeeGlCodeId: null,
    convenienceFeeGlCode: null,
    achFeePercentBp: 80,
    achFeeFixedCents: 0,
    achFeeCapCents: 500,
    contributionCapCents: null,
  };

  const twoFactorPolicy = {
    employees: false,
    customers: false,
  };

  const platformPeople = [
    {
      id: IDS.superUser,
      email: "platform@pierkeeper.com",
      phone: "+15085550101",
      name: "Platform Superuser",
      status: "active",
      superUser: true,
      createdAt: "2025-01-01T00:00:00Z",
      programRole: "responsible",
      hasPassword: true,
      emailVerified: true,
      locked: false,
      twoFactorKinds: [],
      municipalities: [],
    },
    {
      id: IDS.adminUser,
      email: "harbormaster@provincetown-ma.gov",
      phone: "+15085550100",
      name: "Harbormaster Alex",
      status: "active",
      superUser: false,
      createdAt: "2025-02-01T00:00:00Z",
      hasPassword: true,
      emailVerified: true,
      locked: false,
      twoFactorKinds: [],
      municipalities: [{ slug: "provincetown", name: "Provincetown Harbor" }],
    },
  ];

  return {
    persona,
    tenant: {
      slug: "provincetown",
      name: "Provincetown Harbor",
      theme: { primaryColor: "#0ea5e9", logoUrl: null },
      tier: "standard",
      transactionFeeCents: 0,
      features: {
        chart: true,
        townSheet: true,
        messaging: true,
        waitlists: true,
        permits: true,
      },
    },
    adminNavigationOrder: [],
    mapSettings: {
      centerLng: START_VIEW.centerLng,
      centerLat: START_VIEW.centerLat,
      defaultZoom: START_VIEW.defaultZoom,
      defaultReservedRadiusM: 15,
      ownershipVisibility: "public",
      mooringSwingAllowanceM: 5,
      depthSafetyMarginM: 1,
      depthUnit: "ft",
      hasDepthSurvey: false,
      hasSonarSurvey: false,
      depthCoverage: null,
      depthRange: null,
      description: "Provincetown Municipal Harbor",
      season: "May 1 – Oct 31",
      vhfChannel: "12",
    },
    moorings,
    mooringFieldDefinitions: [
      {
        id: IDS.fieldDefTackle,
        tenantId: IDS.provincetownTenantId,
        key: "tackle_note",
        label: "Tackle note",
        fieldType: "text",
        required: false,
        options: [],
        sortOrder: 1,
        archived: false,
        createdAt: "2026-01-01T00:00:00Z",
        updatedAt: "2026-01-01T00:00:00Z",
      },
    ],
    mooringInspections: {},
    mooringPositionChecks: {},
    mooringFields: [
      {
        id: IDS.mooringField1,
        name: "MacMillan Inner Field",
        geom: mooringFieldPolygon,
        waitlistOpen: true,
        removedAt: null,
      },
    ],
    restrictedAreas: [
      {
        id: IDS.restrictedArea1,
        name: "Ferry Approach Channel",
        geom: restrictedPolygon,
        removedAt: null,
      },
    ],
    harbors: [
      {
        id: IDS.harbor1,
        name: "Provincetown Harbor",
        geom: harborPolygon,
        removedAt: null,
      },
    ],
    permitTypes,
    applyPermitTypes,
    permits,
    applications,
    applicationDetails,
    permitViews,
    users,
    userProfiles: {
      [IDS.userJane]: { full_address: "260 Commercial St, Provincetown, MA" },
      [IDS.userSam]: { full_address: "12 Bradford St, Provincetown, MA" },
    },
    vessels,
    vesselTypes,
    profileFields,
    inventoryRoots,
    inventoryRecords,
    inventoryPlaceDetail,
    patons,
    incidents,
    incidentDetails,
    conversations,
    broadcasts,
    officeThreads: {
      [IDS.userJane]: {
        id: null,
        userId: IDS.userJane,
        personName: "Jane Doe",
        personEmail: "jane@example.com",
        awaitingPerson: false,
        readAt: null,
        canSend: true,
        cannotSendReason: null,
        messages: [],
      },
    },
    meMessages: [],
    invoices,
    charges,
    actionItems: [
      {
        id: "act-1",
        kind: "review",
        title: "Review mooring application 2026-0041",
        detail: "Sam Skipper · Salt Spray (24 ft)",
        href: `/console/applications/${IDS.appPending}`,
        at: "2026-04-01T12:00:00Z",
      },
    ],
    tablePreferences: [],
    authorities,
    municipalities,
    trackerItems,
    trackerApiKeys: [],
    complianceProgram: {
      legalEntity: "Town of Provincetown",
      emailsEnabled: false,
      responsibleId: IDS.superUser,
      nextReviewOn: "2027-12-16",
      superUsers: [{ id: IDS.superUser, name: "Platform Superuser", email: "platform@pierkeeper.com" }],
      reviewQuestions: [{ key: "program_text", text: "The program still describes how we work." }],
      reviews: [],
      legalConfirmedBy: "",
      legalNotes: "",
      backupContact: "",
      counselContact: "",
      municipalContacts: "",
    },
    glCodes,
    financeSettings,
    twoFactorPolicy,
    platformPeople,
    townHidden: {},
    townWebsite: { "2500155500": "https://www.provincetown-ma.gov" },
    unhandledApiRequests: [],
  };
}

export function buildMe(state: MockState, slug: string | null): Record<string, unknown> | null {
  const realm = slug ? "tenant" : "platform";
  switch (state.persona) {
    case "visitor":
      return null;
    case "customer":
      return {
        id: IDS.userJane,
        email: "jane@example.com",
        role: "user",
        realm,
        displayName: "Jane Doe",
        emailVerified: true,
        isPlatformAdmin: false,
        permissions: [],
        adminNavigationOrder: [],
        features: { insuranceExtraction: false },
      };
    case "super":
      return {
        id: IDS.superUser,
        email: "platform@pierkeeper.com",
        role: "",
        realm,
        displayName: "Platform Superuser",
        emailVerified: true,
        isPlatformAdmin: true,
        permissions: ["messages.send", "sales.record"],
        adminNavigationOrder: state.adminNavigationOrder,
        features: { insuranceExtraction: false },
      };
    case "impersonating":
      return {
        id: IDS.adminUser,
        email: "harbormaster@provincetown-ma.gov",
        role: "admin",
        realm,
        displayName: "Harbormaster Alex",
        emailVerified: true,
        isPlatformAdmin: false,
        permissions: ["messages.send", "sales.record"],
        adminNavigationOrder: state.adminNavigationOrder,
        features: { insuranceExtraction: false },
        impersonation: {
          impersonatorId: IDS.superUser,
          impersonatorName: "Pete Whinn",
          impersonatorEmail: "pete@pierkeeper.com",
          targetName: "Harbormaster Alex",
          expiresAt: "2026-12-31T23:59:59Z",
        },
      };
    case "admin":
    default:
      return {
        id: IDS.adminUser,
        email: "harbormaster@provincetown-ma.gov",
        role: "admin",
        realm,
        displayName: "Harbormaster Alex",
        emailVerified: true,
        isPlatformAdmin: false,
        permissions: ["messages.send", "sales.record"],
        adminNavigationOrder: state.adminNavigationOrder,
        features: { insuranceExtraction: false },
      };
  }
}

export function buildMemberships(state: MockState): Record<string, unknown> {
  const me = buildMe(state, "provincetown");
  const isSuper = state.persona === "super";
  const role = state.persona === "admin" || state.persona === "impersonating" || isSuper ? "admin" : "user";
  return {
    identity: {
      displayName: String(me?.displayName ?? ""),
      email: String(me?.email ?? ""),
    },
    municipalities:
      state.persona === "visitor"
        ? []
        : [
            {
              tenantId: IDS.provincetownTenantId,
              slug: "provincetown",
              name: "Provincetown Harbor",
              role,
              hasActivity: true,
            },
          ],
    isPlatformAdmin: isSuper,
  };
}

export function buildTownCollection(state: MockState, includeHidden: boolean): Record<string, unknown> {
  const ptownHidden = state.townHidden["2500155500"] ?? false;
  const truroHidden = state.townHidden["2500170675"] ?? true;
  const features: Array<Record<string, unknown>> = [];

  if (!ptownHidden || includeHidden) {
    features.push({
      type: "Feature",
      id: "2500155500",
      geometry: state.harbors[0].geom,
      properties: {
        geoid: "2500155500",
        name: "Provincetown",
        state: "MA",
        suggestedSlug: "provincetown",
        slug: "provincetown",
        municipality: "Provincetown Harbor",
        color: "#0ea5e9",
        hidden: ptownHidden,
        center: [START_VIEW.centerLng, START_VIEW.centerLat],
        website: state.townWebsite["2500155500"] ?? "https://www.provincetown-ma.gov",
      },
    });
  }

  if (!truroHidden || includeHidden) {
    const truroActive = state.municipalities.some((m) => m.slug === "truro-ma");
    features.push({
      type: "Feature",
      id: "2500170675",
      geometry: {
        type: "Polygon",
        coordinates: [
          [
            [-70.11, 41.98],
            [-70.05, 41.98],
            [-70.05, 42.02],
            [-70.11, 42.02],
            [-70.11, 41.98],
          ],
        ],
      },
      properties: {
        geoid: "2500170675",
        name: "Truro",
        state: "MA",
        suggestedSlug: "truro-ma",
        ...(truroActive ? { slug: "truro-ma", municipality: "Truro Harbor" } : {}),
        hidden: truroHidden,
        center: [-70.08, 42.0],
        website: state.townWebsite["2500170675"] ?? null,
      },
    });
  }

  return { type: "FeatureCollection", features };
}

export function buildMapData(state: MockState): Record<string, unknown> {
  return {
    settings: { ...state.mapSettings },
    waitlistCount: state.applications.filter((a) => a.status === "waitlisted").length,
    harbors: {
      type: "FeatureCollection",
      features: state.harbors.map((h) => ({
        type: "Feature",
        geometry: h.geom,
        properties: { id: h.id, name: h.name },
      })),
    },
    approvedWaters: null,
    restrictedAreas: {
      type: "FeatureCollection",
      features: state.restrictedAreas.map((r) => ({
        type: "Feature",
        geometry: r.geom,
        properties: { id: r.id, name: r.name },
      })),
    },
    mooringFields: {
      type: "FeatureCollection",
      features: state.mooringFields.map((f) => ({
        type: "Feature",
        geometry: f.geom,
        properties: { id: f.id, name: f.name, waitlistOpen: f.waitlistOpen },
      })),
    },
    moorings: {
      type: "FeatureCollection",
      features: state.moorings
        .filter((m) => !m.removedAt)
        .map((m) => ({
          type: "Feature",
          geometry: m.geom,
          properties: {
            id: m.id,
            label: m.label,
            status: m.status,
            physicalState: m.physicalState,
            reservedRadiusM: m.reservedRadiusM ?? state.mapSettings.defaultReservedRadiusM,
            holderName: m.holderName ?? null,
            ownerEmail: m.holderEmail ?? null,
            vesselName: m.vesselName ?? null,
            vesselType: m.vesselType ?? null,
            vesselLoaFt: m.vesselLoaFt ?? null,
            permitNumber: m.permitNumber ?? null,
          },
        })),
    },
    eelgrass: { type: "FeatureCollection", features: [] },
    mooringBlocks: { type: "FeatureCollection", features: [] },
    structures: { type: "FeatureCollection", features: [] },
    patons: {
      type: "FeatureCollection",
      features: state.patons.map((p) => ({
        type: "Feature",
        geometry: p.permittedPoint,
        properties: {
          id: p.id,
          aidName: p.aidName,
          llnrOrLocalId: p.llnrOrLocalId,
          latestStatus: p.latestStatus,
          latestDistanceM: p.latestDistanceM,
          latestCheckedAt: p.latestCheckedAt,
        },
      })),
    },
    permitAreas: [],
  };
}

export function buildMooringsDirectoryPage(state: MockState, query: URLSearchParams): Record<string, unknown> {
  const view = query.get("view") ?? "all";
  const q = (query.get("q") ?? "").trim().toLowerCase();
  const active = state.moorings.filter((m) => !m.removedAt);
  const items = active
    .map((m) => ({
      id: m.id,
      label: m.label,
      geom: m.geom,
      reservedRadiusM: m.reservedRadiusM,
      fieldId: IDS.mooringField1,
      fieldName: "MacMillan Inner Field",
      status: m.status,
      tenure: m.tenure,
      physicalState: m.physicalState,
      holderUserId: m.ownerUserId,
      holderName: m.holderName ?? null,
      holderEmail: m.holderEmail ?? null,
      permitId: m.permitId ?? null,
      permitNumber: m.permitNumber ?? null,
      vesselId: m.vesselId ?? null,
      vesselName: m.vesselName ?? null,
      vesselLoaFt: m.vesselLoaFt ?? null,
      useClass: m.useClass,
      season: m.season,
      inspectionState: "passed",
      lastInspectedAt: "2026-05-10T10:00:00Z",
      nextInspectionDueAt: "2027-05-10T10:00:00Z",
      inspectionOverdue: false,
      offPosition: false,
      latestPositionDistanceM: 0.5,
      latestPositionObservedAt: "2026-05-12T10:00:00Z",
      depthMllwM: m.measuredDepthM,
      ratedCapacityFt: m.ratedCapacityFt,
      anchor: "Mushroom",
    }))
    .filter((item) => {
      if (view === "assigned" && item.status !== "assigned") return false;
      if (view === "available" && item.status !== "available") return false;
      if (q && !item.label.toLowerCase().includes(q) && !(item.holderName ?? "").toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });

  return {
    items,
    useClasses: ["Recreational", "Commercial"],
    meta: {
      page: 1,
      pageSize: 25,
      total: items.length,
      from: items.length > 0 ? 1 : 0,
      to: items.length,
      view,
      sort: query.get("sort") ?? "label",
      dir: query.get("dir") === "desc" ? "desc" : "asc",
      viewCounts: {
        all: active.length,
        assigned: active.filter((m) => m.status === "assigned").length,
        available: active.filter((m) => m.status === "available").length,
        inspection_due: 0,
        off_position: 0,
      },
    },
  };
}

function approxDistanceMeters(lng1: number, lat1: number, lng2: number, lat2: number): number {
  const meanLatRad = (((lat1 + lat2) / 2) * Math.PI) / 180;
  const dx = (lng1 - lng2) * 111_320 * Math.cos(meanLatRad);
  const dy = (lat1 - lat2) * 110_540;
  return Math.hypot(dx, dy);
}

export function validateMooringPoint(
  state: MockState,
  body: {
    point?: { coordinates?: number[] };
    radiusM?: number | null;
    excludeMooringId?: string | null;
  },
): {
  valid: boolean;
  message?: string;
  field?: string;
  radiusM?: number;
  minDepthM?: number;
  reasons: string[];
} {
  const coords = body.point?.coordinates;
  if (!Array.isArray(coords) || coords.length < 2) {
    return { valid: false, field: "point", message: "Choose a point on the map.", reasons: ["outside_mooring_field"] };
  }
  const [lng, lat] = coords;
  if (typeof lng !== "number" || typeof lat !== "number" || !Number.isFinite(lng) || !Number.isFinite(lat)) {
    return { valid: false, field: "point", message: "Choose a point on the map.", reasons: ["outside_mooring_field"] };
  }
  const radiusM = body.radiusM ?? state.mapSettings.defaultReservedRadiusM;

  // Restricted area check (matches RESTRICTED_AREA_BOUNDS)
  if (
    lng >= RESTRICTED_AREA_BOUNDS.minLng &&
    lng <= RESTRICTED_AREA_BOUNDS.maxLng &&
    lat >= RESTRICTED_AREA_BOUNDS.minLat &&
    lat <= RESTRICTED_AREA_BOUNDS.maxLat
  ) {
    return {
      valid: false,
      field: "point",
      message: "Inside restricted area: Ferry Approach Channel.",
      radiusM,
      minDepthM: 4.0,
      reasons: ["in_restricted_area"],
    };
  }

  // Mooring field bounds check (matches MOORING_FIELD_BOUNDS)
  if (
    lng < MOORING_FIELD_BOUNDS.minLng ||
    lng > MOORING_FIELD_BOUNDS.maxLng ||
    lat < MOORING_FIELD_BOUNDS.minLat ||
    lat > MOORING_FIELD_BOUNDS.maxLat
  ) {
    return {
      valid: false,
      field: "point",
      message: "Point is outside any mooring field.",
      radiusM,
      minDepthM: 1.5,
      reasons: ["outside_mooring_field"],
    };
  }

  // Neighbor swing overlap check (< 30m)
  for (const m of state.moorings) {
    if (m.removedAt || m.id === body.excludeMooringId) continue;
    const [mLng, mLat] = m.geom.coordinates;
    if (approxDistanceMeters(lng, lat, mLng, mLat) < 30) {
      return {
        valid: false,
        field: "point",
        message: "Too close to another mooring.",
        radiusM,
        minDepthM: 3.4,
        reasons: ["too_close_to_mooring"],
      };
    }
  }

  return {
    valid: true,
    radiusM,
    minDepthM: 3.5,
    reasons: [],
  };
}
