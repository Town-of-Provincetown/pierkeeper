import type { Tenant, components } from "@harbor/core";

export type MockRole = "super" | "admin" | "customer" | "visitor";

export type Me = Omit<components["schemas"]["Me"], "features"> & {
  features?: components["schemas"]["MeFeatures"];
};
export type Membership = components["schemas"]["Membership"];
export type MembershipList = {
  identity: { displayName: string; email: string };
  municipalities: Membership[];
  isPlatformAdmin: boolean;
};

type QueueApplication = components["schemas"]["QueueApplication"];
type Permit = components["schemas"]["Permit"];
type PermitType = components["schemas"]["PermitType"];
type Invoice = components["schemas"]["Invoice"];
type AdminUser = components["schemas"]["AdminUser"];
type AdminVessel = components["schemas"]["AdminVessel"];
type RoleInfo = components["schemas"]["RoleInfo"];
type ActivityItem = components["schemas"]["ActivityItem"];
type Municipality = components["schemas"]["Municipality"];
type PlatformPerson = components["schemas"]["PlatformPerson"];
type ComplianceItem = components["schemas"]["ComplianceItem"];
type TrackerItemSummary = components["schemas"]["TrackerItemSummary"];
type TrackerGitHubStatus = components["schemas"]["TrackerGitHubStatus"];
type TrackerGitHubPullRequest = components["schemas"]["TrackerGitHubPullRequest"];

export interface AuthorityMeta {
  id: string;
  slug: string;
  name: string;
  region: string;
  primaryColor: string;
  field: string;
  openCount: number;
  unreadCount: number;
  coords: { x: number; y: number };
}

export interface AuthorityData {
  meta: AuthorityMeta;
  tenant: Tenant;
  applications: QueueApplication[];
  permits: Permit[];
  permitTypes: PermitType[];
  invoices: Invoice[];
  users: AdminUser[];
  vessels: AdminVessel[];
  activity: ActivityItem[];
}

export const AUTHORITIES: AuthorityMeta[] = [
  {
    id: "11111111-1111-4111-8111-000000000001",
    slug: "provincetown",
    name: "Provincetown Harbor",
    region: "Cape Cod, MA",
    primaryColor: "#0369a1",
    field: "Mooring Field A",
    openCount: 3,
    unreadCount: 2,
    coords: { x: 640, y: 265 },
  },
  {
    id: "11111111-1111-4111-8111-000000000002",
    slug: "gloucester",
    name: "Gloucester Harbor",
    region: "Cape Ann, MA",
    primaryColor: "#0f766e",
    field: "Inner Harbor",
    openCount: 1,
    unreadCount: 1,
    coords: { x: 560, y: 155 },
  },
  {
    id: "11111111-1111-4111-8111-000000000003",
    slug: "chatham",
    name: "Chatham Harbor",
    region: "Cape Cod, MA",
    primaryColor: "#4338ca",
    field: "Stage Harbor",
    openCount: 0,
    unreadCount: 0,
    coords: { x: 660, y: 390 },
  },
];

export const ROLE_INFO: {
  id: MockRole;
  label: string;
  email: string;
  displayName: string;
  summary: string;
}[] = [
  {
    id: "super",
    label: "Superuser",
    email: "pete@pierkeeper.com",
    displayName: "Pete Whinn",
    summary: "Standing access everywhere + Option A audit",
  },
  {
    id: "admin",
    label: "Admin",
    email: "hm@provincetown-ma.gov",
    displayName: "Alex Harbor",
    summary: "Provincetown Authority Admin only",
  },
  {
    id: "customer",
    label: "Customer",
    email: "jane@example.com",
    displayName: "Jane Doe",
    summary: "Signed-in account",
  },
  {
    id: "visitor",
    label: "Visitor",
    email: "",
    displayName: "",
    summary: "Signed out",
  },
];

const PT_TYPE_MOORING = "22222222-2222-4222-8222-000000000001";
const PT_TYPE_KAYAK = "22222222-2222-4222-8222-000000000002";
const GL_TYPE_MOORING = "22222222-2222-4222-8222-000000000003";
const CH_TYPE_MOORING = "22222222-2222-4222-8222-000000000004";

const GL_CODE_MOORING = "33333333-3333-4333-8333-000000000001";
const GL_CODE_RACK = "33333333-3333-4333-8333-000000000002";

function makeAuthorityData(): Record<string, AuthorityData> {
  return {
    provincetown: {
      meta: AUTHORITIES[0],
      tenant: {
        slug: "provincetown",
        name: "Provincetown Harbor",
        theme: { primaryColor: "#0369a1" },
      },
      permitTypes: [
        {
          id: PT_TYPE_MOORING,
          name: "Mooring Permit",
          slug: "mooring-permit",
          priceCents: 24000,
          glCode: "4100-MOOR",
          glCodeId: GL_CODE_MOORING,
          active: true,
          billingPeriod: "seasonal",
          spatialMode: "mooring",
          capacityMode: "unlimited",
          capacity: 0,
          waitlistAutoOffer: false,
          expirationMode: "billing_period",
          expirationIntervalMonths: 12,
          renewable: true,
          renewalGraceDays: 30,
          sold: 1,
          waitlistCount: 0,
          fields: [],
          inventoryNodeIds: [],
          waitlistMode: "when_full",
        },
        {
          id: PT_TYPE_KAYAK,
          name: "Kayak Rack",
          slug: "kayak-rack",
          priceCents: 8500,
          glCode: "4200-RACK",
          glCodeId: GL_CODE_RACK,
          active: true,
          billingPeriod: "seasonal",
          spatialMode: "inventory",
          capacityMode: "fixed",
          capacity: 20,
          waitlistAutoOffer: false,
          expirationMode: "billing_period",
          expirationIntervalMonths: 12,
          renewable: false,
          renewalGraceDays: 0,
          sold: 0,
          waitlistCount: 0,
          fields: [],
          inventoryNodeIds: [],
          waitlistMode: "none",
        },
      ],
      applications: [
        {
          id: "44444444-4444-4444-8444-000000000001",
          kind: "new",
          status: "under_review",
          reference: "2026-0041",
          permitTypeName: "Mooring Permit",
          applicantEmail: "jane@example.com",
          applicantName: "Jane Doe",
          phone: "+15085550111",
          vessel: { name: "Sea Breeze", loaFt: 26 },
          paymentState: "unbilled",
          feeCents: 24000,
          feeEstimated: true,
        },
        {
          id: "44444444-4444-4444-8444-000000000002",
          kind: "renewal",
          status: "submitted",
          reference: "2026-0042",
          permitTypeName: "Mooring Permit",
          applicantEmail: "sam@example.com",
          applicantName: "Sam Carter",
          phone: "+15085550122",
          vessel: { name: "North Star", loaFt: 30 },
          paymentState: "unbilled",
          feeCents: 24000,
          feeEstimated: true,
        },
        {
          id: "44444444-4444-4444-8444-000000000003",
          kind: "new",
          status: "awaiting_applicant",
          reference: "2026-0039",
          permitTypeName: "Kayak Rack",
          applicantEmail: "pat@example.com",
          applicantName: "Pat Quinn",
          phone: "+15085550133",
          vessel: { name: "Tern", loaFt: 14 },
          paymentState: "unbilled",
          feeCents: 8500,
          feeEstimated: true,
        },
      ],
      permits: [
        {
          id: "55555555-5555-4555-8555-000000000001",
          permitTypeId: PT_TYPE_MOORING,
          permitTypeName: "Mooring Permit",
          permitNumber: "PT-2026-104",
          status: "active",
          periodStart: "2026-05-01",
          periodEnd: "2026-10-31",
          spotLabel: "A-14",
          holderUserId: "66666666-6666-4666-8666-000000000002",
          holderEmail: "jane@example.com",
          holderName: "Jane Doe",
        },
      ],
      invoices: [
        {
          id: "77777777-7777-4777-8777-000000000001",
          reference: "2026-0042",
          status: "open",
          memo: "2026 seasonal mooring permit",
          issuedAt: "2026-11-15T14:00:00Z",
          totalCents: 24000,
          balanceCents: 12000,
          payable: true,
          payments: [],
          holderUserId: "66666666-6666-4666-8666-000000000002",
          holderEmail: "jane@example.com",
          holderName: "Jane Doe",
        },
      ],
      users: [
        {
          id: "66666666-6666-4666-8666-000000000001",
          email: "hm@provincetown-ma.gov",
          phone: "+15085550100",
          role: "admin",
          status: "active",
          displayName: "Alex Harbor",
          emailVerified: true,
          vesselCount: 0,
        },
        {
          id: "66666666-6666-4666-8666-000000000002",
          email: "jane@example.com",
          phone: "+15085550111",
          role: "user",
          status: "active",
          displayName: "Jane Doe",
          emailVerified: true,
          vesselCount: 1,
        },
        {
          id: "66666666-6666-4666-8666-000000000003",
          email: "sam@example.com",
          phone: "+15085550122",
          role: "user",
          status: "active",
          displayName: "Sam Carter",
          emailVerified: true,
          vesselCount: 1,
        },
      ],
      vessels: [
        {
          id: "88888888-8888-4888-8888-000000000001",
          userId: "66666666-6666-4666-8666-000000000002",
          ownerEmail: "jane@example.com",
          ownerName: "Jane Doe",
          vesselTypeId: "99999999-9999-4999-8999-000000000001",
          typeName: "Sailboat",
          name: "Sea Breeze",
          lengthFt: 26,
          commercial: false,
          fieldValues: {},
        },
      ],
      activity: [
        {
          id: 103,
          occurredAt: "2026-12-07T16:20:00Z",
          recordedAt: "2026-12-07T16:20:00Z",
          kind: "application.submitted",
          category: "applications",
          prominence: "major",
          actorKind: "resident",
          actorUserId: "66666666-6666-4666-8666-000000000002",
          actorName: "Jane Doe",
          subjectUserId: "66666666-6666-4666-8666-000000000002",
          subjectName: "Jane Doe",
          vesselId: "88888888-8888-4888-8888-000000000001",
          vesselName: "Sea Breeze",
          applicationId: "44444444-4444-4444-8444-000000000001",
          summary: "Jane Doe applied for a Mooring Permit",
          link: "/admin/applications/44444444-4444-4444-8444-000000000001",
          detail: {},
        },
        {
          id: 102,
          occurredAt: "2026-12-07T15:05:00Z",
          recordedAt: "2026-12-07T15:05:00Z",
          kind: "application.review_started",
          category: "applications",
          prominence: "minor",
          actorKind: "staff",
          actorName: "Pete Whinn (Superuser)",
          subjectUserId: "66666666-6666-4666-8666-000000000002",
          subjectName: "Jane Doe",
          vesselName: "Sea Breeze",
          applicationId: "44444444-4444-4444-8444-000000000001",
          summary: "Pete Whinn started review on Mooring Permit 2026-0041 (actor_identity_id recorded, actor_user_id NULL)",
          link: "/admin/applications/44444444-4444-4444-8444-000000000001",
          detail: { actorIdentityId: "00000000-0000-0000-0000-000000000999" },
        },
      ],
    },
    gloucester: {
      meta: AUTHORITIES[1],
      tenant: {
        slug: "gloucester",
        name: "Gloucester Harbor",
        theme: { primaryColor: "#0f766e" },
      },
      permitTypes: [
        {
          id: GL_TYPE_MOORING,
          name: "Mooring Permit",
          slug: "mooring-permit",
          priceCents: 28000,
          glCode: "4100-MOOR",
          glCodeId: GL_CODE_MOORING,
          active: true,
          billingPeriod: "annual",
          spatialMode: "mooring",
          capacityMode: "unlimited",
          capacity: 0,
          waitlistAutoOffer: false,
          expirationMode: "billing_period",
          expirationIntervalMonths: 12,
          renewable: true,
          renewalGraceDays: 30,
          sold: 0,
          waitlistCount: 0,
          fields: [],
          inventoryNodeIds: [],
          waitlistMode: "when_full",
        },
      ],
      applications: [
        {
          id: "44444444-4444-4444-8444-000000000011",
          kind: "new",
          status: "submitted",
          reference: "2026-0118",
          permitTypeName: "Mooring Permit",
          applicantEmail: "sam@example.com",
          applicantName: "Sam Carter",
          vessel: { name: "North Star", loaFt: 30 },
          paymentState: "unbilled",
          feeCents: 28000,
          feeEstimated: true,
        },
      ],
      permits: [],
      invoices: [],
      users: [
        {
          id: "66666666-6666-4666-8666-000000000011",
          email: "hm@gloucester-ma.gov",
          role: "admin",
          status: "active",
          displayName: "Morgan Harbormaster",
          emailVerified: true,
          vesselCount: 0,
        },
      ],
      vessels: [],
      activity: [
        {
          id: 201,
          occurredAt: "2026-12-07T14:10:00Z",
          recordedAt: "2026-12-07T14:10:00Z",
          kind: "application.submitted",
          category: "applications",
          prominence: "major",
          actorKind: "resident",
          actorName: "Sam Carter",
          subjectName: "Sam Carter",
          vesselName: "North Star",
          summary: "Sam Carter applied for a Mooring Permit in Gloucester",
          link: "",
          detail: {},
        },
      ],
    },
    chatham: {
      meta: AUTHORITIES[2],
      tenant: {
        slug: "chatham",
        name: "Chatham Harbor",
        theme: { primaryColor: "#4338ca" },
      },
      permitTypes: [
        {
          id: CH_TYPE_MOORING,
          name: "Stage Harbor Mooring",
          slug: "stage-harbor-mooring",
          priceCents: 31000,
          glCode: "4100-MOOR",
          glCodeId: GL_CODE_MOORING,
          active: true,
          billingPeriod: "annual",
          spatialMode: "mooring",
          capacityMode: "unlimited",
          capacity: 0,
          waitlistAutoOffer: false,
          expirationMode: "billing_period",
          expirationIntervalMonths: 12,
          renewable: true,
          renewalGraceDays: 30,
          sold: 0,
          waitlistCount: 0,
          fields: [],
          inventoryNodeIds: [],
          waitlistMode: "always",
        },
      ],
      applications: [],
      permits: [],
      invoices: [],
      users: [
        {
          id: "66666666-6666-4666-8666-000000000021",
          email: "hm@chatham-ma.gov",
          role: "admin",
          status: "active",
          displayName: "Casey Harbormaster",
          emailVerified: true,
          vesselCount: 0,
        },
      ],
      vessels: [],
      activity: [],
    },
  };
}

const initialAuthorities: Municipality[] = AUTHORITIES.map((a) => ({
  id: a.id,
  slug: a.slug,
  name: a.name,
  primaryColor: a.primaryColor,
  createdAt: "2026-10-01T12:00:00Z",
}));

const initialPeople: PlatformPerson[] = [
  {
    id: "00000000-0000-0000-0000-000000000999",
    email: "pete@pierkeeper.com",
    name: "Pete Whinn",
    status: "active",
    superUser: true,
    createdAt: "2026-10-01T12:00:00Z",
    programRole: "backup",
    hasPassword: true,
    emailVerified: true,
    locked: false,
    municipalities: [],
  },
  {
    id: "00000000-0000-0000-0000-000000000998",
    email: "arel@pierkeeper.com",
    name: "Arel English",
    status: "active",
    superUser: true,
    createdAt: "2026-10-01T12:00:00Z",
    programRole: "responsible",
    hasPassword: true,
    emailVerified: true,
    locked: false,
    municipalities: [],
  },
  {
    id: "66666666-6666-4666-8666-000000000001",
    email: "hm@provincetown-ma.gov",
    name: "Alex Harbor",
    status: "active",
    superUser: false,
    createdAt: "2026-10-05T12:00:00Z",
    hasPassword: true,
    emailVerified: true,
    locked: false,
    municipalities: [{ slug: "provincetown", name: "Provincetown Harbor" }],
  },
  {
    id: "66666666-6666-4666-8666-000000000002",
    email: "jane@example.com",
    name: "Jane Doe",
    status: "active",
    superUser: false,
    createdAt: "2026-10-12T12:00:00Z",
    hasPassword: true,
    emailVerified: true,
    locked: false,
    municipalities: [{ slug: "provincetown", name: "Provincetown Harbor" }],
  },
];

const initialCompliance: ComplianceItem[] = [
  {
    key: "program-review",
    area: "program",
    title: "Yearly security program review",
    state: "ok",
    action: "",
    link: "/console/compliance/program",
    dueOn: "2027-11-02",
  },
  {
    key: "backup-restore",
    area: "evidence",
    title: "Annual backup restore test",
    state: "due_soon",
    action: "Run restore verification and attach evidence PDF.",
    link: "/console/compliance/evidence",
    dueOn: "2026-12-20",
  },
  {
    key: "monitoring",
    area: "monitoring",
    title: "Automated access & lockout monitoring",
    state: "ok",
    action: "",
    link: "/console/compliance/monitoring",
  },
];

const initialTrackerItems: TrackerItemSummary[] = [
  {
    id: "aaaa0000-0000-4000-8000-000000000001",
    number: 412,
    kind: "feature",
    title: "Unified hovering Console over frosted Tideline chart",
    status: "in_progress",
    priority: "P1",
    areas: ["platform", "accounts"],
    verified: false,
    partlyBuilt: true,
    reporterName: "pete@pierkeeper.com",
    source: "console",
    assignees: ["petergene"],
    pullRequests: [],
    createdAt: "2026-12-07T20:00:00Z",
    updatedAt: "2026-12-07T22:30:00Z",
  },
  {
    id: "aaaa0000-0000-4000-8000-000000000002",
    number: 413,
    kind: "feature",
    title: "Standing Superuser authority access with Option A identity auditing",
    status: "ready",
    priority: "P1",
    areas: ["accounts", "security"],
    verified: false,
    partlyBuilt: false,
    reporterName: "pete@pierkeeper.com",
    source: "console",
    assignees: [],
    pullRequests: [],
    createdAt: "2026-12-07T20:15:00Z",
    updatedAt: "2026-12-07T22:00:00Z",
  },
];

const githubStatus: TrackerGitHubStatus = {
  configured: true,
  webhookConfigured: true,
  repo: "Town-of-Provincetown/pierkeeper",
  lastSyncedAt: "2026-12-07T22:15:00Z",
  issuesSynced: 48,
  prsSynced: 5,
};

const githubPullRequests: TrackerGitHubPullRequest[] = [];

class MockStore {
  private role: MockRole = "super";
  private activeSlug: string | null = "provincetown";
  private authoritiesMap = makeAuthorityData();
  private platformAuthorities: Municipality[] = [...initialAuthorities];
  private platformPeople: PlatformPerson[] = [...initialPeople];
  private complianceItems: ComplianceItem[] = [...initialCompliance];
  private trackerItems: TrackerItemSummary[] = [...initialTrackerItems];
  private trackerEmailsEnabled = true;
  private listeners = new Set<() => void>();

  subscribe(fn: () => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  private emit() {
    for (const fn of this.listeners) fn();
  }

  getRole(): MockRole {
    return this.role;
  }

  setRole(next: MockRole) {
    if (this.role === next) return;
    this.role = next;
    this.emit();
  }

  getActiveSlug(): string | null {
    return this.activeSlug;
  }

  setActiveSlug(slug: string | null) {
    if (this.activeSlug === slug) return;
    this.activeSlug = slug;
    this.emit();
  }

  getAuthority(slug: string | null): AuthorityData | null {
    if (!slug) return null;
    return this.authoritiesMap[slug] ?? null;
  }

  hasAuthorityAccess(slug: string | null): boolean {
    if (!slug) return false;
    if (this.role === "super") return true;
    if (this.role === "admin") return slug === "provincetown";
    return false;
  }

  getMe(slug: string | null): Me | null {
    if (this.role === "visitor") return null;
    const realm = slug ? "tenant" : "platform";
    if (this.role === "super") {
      return {
        id: "00000000-0000-0000-0000-000000000999",
        email: "pete@pierkeeper.com",
        role: "",
        realm,
        displayName: "Pete Whinn",
        emailVerified: true,
        isPlatformAdmin: true,
        permissions: slug ? ["messages.send", "sales.record"] : [],
        features: { insuranceExtraction: true },
      };
    }
    if (this.role === "admin") {
      const isGranted = slug === "provincetown";
      return {
        id: "66666666-6666-4666-8666-000000000001",
        email: "hm@provincetown-ma.gov",
        role: isGranted ? "admin" : "",
        realm,
        displayName: "Alex Harbor",
        emailVerified: true,
        isPlatformAdmin: false,
        permissions: isGranted ? ["messages.send", "sales.record"] : [],
        features: { insuranceExtraction: true },
      };
    }
    return {
      id: "66666666-6666-4666-8666-000000000002",
      email: "jane@example.com",
      role: slug === "provincetown" ? "user" : "",
      realm,
      displayName: "Jane Doe",
      emailVerified: true,
      isPlatformAdmin: false,
      permissions: [],
      features: { insuranceExtraction: false },
    };
  }

  getMemberships(): MembershipList | null {
    if (this.role === "visitor") return null;
    if (this.role === "super") {
      return {
        identity: { displayName: "Pete Whinn", email: "pete@pierkeeper.com" },
        isPlatformAdmin: true,
        municipalities: [],
      };
    }
    if (this.role === "admin") {
      return {
        identity: { displayName: "Alex Harbor", email: "hm@provincetown-ma.gov" },
        isPlatformAdmin: false,
        municipalities: [
          {
            tenantId: AUTHORITIES[0].id,
            slug: "provincetown",
            name: "Provincetown Harbor",
            role: "admin",
            hasActivity: false,
          },
        ],
      };
    }
    return {
      identity: { displayName: "Jane Doe", email: "jane@example.com" },
      isPlatformAdmin: false,
      municipalities: [
        {
          tenantId: AUTHORITIES[0].id,
          slug: "provincetown",
          name: "Provincetown Harbor",
          role: "user",
          hasActivity: true,
        },
      ],
    };
  }

  getRoles(): RoleInfo[] {
    return [
      { key: "user", label: "Customer", description: "Applies for permits and manages their own account." },
      { key: "admin", label: "Admin", description: "Works for the authority. Opens the Console for that authority." },
    ];
  }

  listPlatformAuthorities(): Municipality[] {
    return this.platformAuthorities;
  }

  createPlatformAuthority(input: { name: string; slug: string; primaryColor: string }): Municipality {
    const created: Municipality = {
      id: `11111111-1111-4111-8111-${String(this.platformAuthorities.length + 1).padStart(12, "0")}`,
      slug: input.slug,
      name: input.name,
      primaryColor: input.primaryColor || "#0369a1",
      createdAt: new Date().toISOString(),
    };
    this.platformAuthorities = [...this.platformAuthorities, created];
    this.authoritiesMap[created.slug] = {
      meta: {
        id: created.id,
        slug: created.slug,
        name: created.name,
        region: "New England",
        primaryColor: created.primaryColor,
        field: "Harbor Field",
        openCount: 0,
        unreadCount: 0,
        coords: { x: 520, y: 210 },
      },
      tenant: {
        slug: created.slug,
        name: created.name,
        theme: { primaryColor: created.primaryColor },
      },
      permitTypes: [],
      applications: [],
      permits: [],
      invoices: [],
      users: [],
      vessels: [],
      activity: [],
    };
    this.emit();
    return created;
  }

  listPlatformPeople(q: string, filter: string): { accounts: PlatformPerson[]; total: number; page: number; pageSize: number } {
    const query = q.trim().toLowerCase();
    const filtered = this.platformPeople.filter((p) => {
      if (query && !p.name.toLowerCase().includes(query) && !p.email.toLowerCase().includes(query)) return false;
      if (filter === "super_users") return p.superUser;
      if (filter === "blocked") return p.status === "deactivated";
      if (filter === "locked") return p.locked;
      if (filter === "no_password") return !p.hasPassword;
      if (filter === "unverified") return !p.emailVerified;
      return true;
    });
    return { accounts: filtered, total: filtered.length, page: 1, pageSize: 50 };
  }

  getComplianceOverview() {
    return { today: "2026-12-07", items: this.complianceItems };
  }

  listTrackerItems(q: string, status: string): TrackerItemSummary[] {
    const needle = q.trim().toLowerCase();
    return this.trackerItems.filter((it) => {
      if (status === "open" && ["done", "will_not_do", "duplicate"].includes(it.status)) return false;
      if (status && status !== "open" && status !== "all" && it.status !== status) return false;
      if (needle && !it.title.toLowerCase().includes(needle) && !String(it.number).includes(needle)) return false;
      return true;
    });
  }

  getTrackerEmailSettings() {
    return { emailsEnabled: this.trackerEmailsEnabled };
  }

  setTrackerEmailSettings(enabled: boolean) {
    this.trackerEmailsEnabled = enabled;
    this.emit();
    return { emailsEnabled: this.trackerEmailsEnabled };
  }

  getGitHubStatus(): TrackerGitHubStatus {
    return githubStatus;
  }

  getGitHubPullRequests(): TrackerGitHubPullRequest[] {
    return githubPullRequests;
  }

  transitionApplication(slug: string, appId: string, nextStatus: string) {
    const data = this.authoritiesMap[slug];
    if (!data) return;
    const app = data.applications.find((a) => a.id === appId);
    if (!app) return;
    app.status = nextStatus;
    data.meta.openCount = data.applications.filter((a) => !["granted", "rejected", "withdrawn"].includes(a.status)).length;
    this.emit();
  }

  setUserRole(slug: string, userId: string, role: string) {
    const data = this.authoritiesMap[slug];
    if (!data) return;
    const user = data.users.find((u) => u.id === userId);
    if (!user) return;
    user.role = role;
    this.emit();
  }
}

export const mockStore = new MockStore();
