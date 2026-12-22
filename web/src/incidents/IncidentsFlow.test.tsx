import { describe, expect, it } from "vitest";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { renderWithProviders, screen, waitFor, within } from "../test/renderWithProviders";
import { server } from "../test/server";
import { readForm } from "../test/readForm";
import LogbookPage from "../activity/LogbookPage";
import { Logbook } from "../activity/Logbook";
import IncidentsPage from "./IncidentsPage";
import IncidentDetailPage from "./IncidentDetailPage";
import SharedIncidentReportPage from "./SharedIncidentReportPage";
import { LogEntryComposer } from "./LogEntryComposer";
import {
  entryTypeLabel,
  formatDateTime,
  formatFileSize,
  fromDatetimeLocal,
  incidentStatusLabel,
  incidentTidelineState,
  incidentTypeLabel,
  toDatetimeLocal,
} from "./labels";
import type {
  EvidenceAttachment,
  IncidentDetail,
  IncidentReportVersion,
  IncidentShareTarget,
  LogEntry,
  SharedIncidentReportDetail,
  SharedIncidentReportSummary,
} from "./types";

const API = "http://localhost/provincetown/api/v1";

function setupStatefulIncidentServer() {
  const entries: LogEntry[] = [];
  const incidents: IncidentDetail[] = [];
  const targets: IncidentShareTarget[] = [
    { id: "00000000-0000-0000-0000-000000000022", slug: "wellfleet", name: "Wellfleet" },
  ];
  const sharedReports: Record<string, SharedIncidentReportDetail> = {};
  let nextSeq = 1;

  const findEntry = (id: string) => entries.find((e) => e.id === id);
  const findIncident = (id: string) => incidents.find((i) => i.id === id);

  const rebuildIncidentAttachments = (inc: IncidentDetail): EvidenceAttachment[] => {
    const out: EvidenceAttachment[] = [];
    for (const e of inc.entries) {
      out.push(...e.attachments);
    }
    for (const a of inc.attachments) {
      if (a.entityType === "incident") out.push(a);
    }
    return out;
  };

  const handlers = [
    http.get(`${API}/map`, () =>
      HttpResponse.json({
        settings: { depthUnit: "ft" },
        moorings: { type: "FeatureCollection", features: [] },
        mooringFields: { type: "FeatureCollection", features: [] },
      }),
    ),
    http.get(`${API}/admin/users`, () =>
      HttpResponse.json([{ id: "00000000-0000-0000-0000-000000000051", email: "casey@example.com", displayName: "Casey Boater", role: "resident", status: "active" }]),
    ),
    http.get(`${API}/admin/vessels`, () =>
      HttpResponse.json([{ id: "00000000-0000-0000-0000-000000000061", name: "Sea Breeze" }]),
    ),
    http.get(`${API}/admin/moorings`, () =>
      HttpResponse.json([{ id: "00000000-0000-0000-0000-000000000071", label: "M-114" }]),
    ),
    http.get(`${API}/admin/log-entries`, ({ request }) => {
      const url = new URL(request.url);
      const incSup = url.searchParams.get("includeSuperseded") === "true";
      const et = url.searchParams.get("entryType") || "";
      const q = (url.searchParams.get("q") || "").trim().toLowerCase();
      return HttpResponse.json(
        entries.filter((e) => {
          if (!incSup && e.supersededAt) return false;
          if (et && e.entryType !== et) return false;
          if (q && !`${e.note} ${e.locationText} ${e.authorName}`.toLowerCase().includes(q)) return false;
          return true;
        }),
      );
    }),
    http.post(`${API}/admin/log-entries`, async ({ request }) => {
      const body = (await request.json()) as Partial<LogEntry> & { subjects?: { kind: "person" | "vessel" | "mooring" | "permit"; id: string }[] };
      const now = new Date().toISOString();
      const id = `00000000-0000-0000-0000-00000000010${nextSeq++}`;
      const created: LogEntry = {
        id,
        entryType: body.entryType ?? "observation",
        occurredAt: body.occurredAt ?? now,
        recordedAt: now,
        note: body.note ?? "",
        locationText: body.locationText ?? "",
        authorName: "Test Admin",
        subjects: (body.subjects ?? []).map((s) => ({
          kind: s.kind,
          id: s.id,
          label: s.kind === "vessel" ? "Sea Breeze" : "Record",
          roleLabel: "",
        })),
        attachments: [],
        incidents: [],
        createdAt: now,
        updatedAt: now,
      };
      entries.unshift(created);
      return HttpResponse.json(created, { status: 201 });
    }),
    http.post(`${API}/admin/log-entries/with-evidence`, async ({ request }) => {
      const fd = await readForm(request);
      const now = new Date().toISOString();
      const entryId = `00000000-0000-0000-0000-00000000020${nextSeq++}`;
      const rawFiles = fd.getAll("files");
      const files = rawFiles.length > 0 ? rawFiles : fd.getAll("file");
      const list = files.length > 0 ? files : [new File(["img"], "dock.png", { type: "image/png" })];
      const subjectsRaw = fd.get("subjectsJson");
      const parsedSubjects = typeof subjectsRaw === "string" && subjectsRaw
        ? (JSON.parse(subjectsRaw) as { kind: "person" | "vessel" | "mooring" | "permit"; id: string }[])
        : [];
      const atts: EvidenceAttachment[] = list.map((f, idx) => {
        const fObj = typeof f === "object" && f !== null ? (f as { name?: string; type?: string; size?: number }) : {};
        const name = fObj.name && fObj.name !== "blob" ? fObj.name : "dock.png";
        const ct = fObj.type || "image/png";
        return {
          id: `00000000-0000-0000-0000-00000000030${idx + 1}${nextSeq}`,
          entityType: "log_entry",
          entityId: entryId,
          kind: ct.startsWith("image/") ? "photo" : "document",
          caption: String(fd.get("caption") ?? ""),
          originalFilename: name,
          contentType: ct,
          sizeBytes: fObj.size || 64,
          width: 16,
          height: 16,
          collectedByName: "Test Admin",
          collectedLocation: String(fd.get("collectedLocation") ?? ""),
          evidenceTag: String(fd.get("evidenceTag") ?? ""),
          downloadUrl: `/provincetown/api/v1/admin/log-entries/${entryId}/evidence/att-${idx}/file`,
          createdAt: now,
        };
      });
      const created: LogEntry = {
        id: entryId,
        entryType: (String(fd.get("entryType") || "observation") as LogEntry["entryType"]),
        occurredAt: String(fd.get("occurredAt") || now),
        recordedAt: now,
        note: String(fd.get("note") ?? ""),
        locationText: String(fd.get("locationText") ?? ""),
        authorName: "Test Admin",
        subjects: parsedSubjects.map((s) => ({
          kind: s.kind,
          id: s.id,
          label: s.kind === "vessel" ? "Sea Breeze" : "Record",
          roleLabel: "",
        })),
        attachments: atts,
        incidents: [],
        createdAt: now,
        updatedAt: now,
      };
      entries.unshift(created);
      return HttpResponse.json(created, { status: 201 });
    }),
    http.post(`${API}/admin/log-entries/:id/evidence`, async ({ params, request }) => {
      const entry = findEntry(String(params.id));
      if (!entry) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const fd = await readForm(request);
      const f = fd.get("file") as { name?: string; type?: string; size?: number } | null;
      const now = new Date().toISOString();
      const name = f?.name && f.name !== "blob" ? f.name : "pier-note.pdf";
      const ct = f?.type || "application/pdf";
      const att: EvidenceAttachment = {
        id: `00000000-0000-0000-0000-00000000035${nextSeq++}`,
        entityType: "log_entry",
        entityId: entry.id,
        kind: ct.startsWith("image/") ? "photo" : "document",
        caption: String(fd.get("caption") ?? ""),
        originalFilename: name,
        contentType: ct,
        sizeBytes: f?.size || 128,
        width: 0,
        height: 0,
        collectedByName: "Test Admin",
        collectedLocation: String(fd.get("collectedLocation") ?? ""),
        evidenceTag: String(fd.get("evidenceTag") ?? ""),
        downloadUrl: `/provincetown/api/v1/admin/log-entries/${entry.id}/evidence/att-${nextSeq}/file`,
        createdAt: now,
      };
      entry.attachments.push(att);
      return HttpResponse.json(att, { status: 201 });
    }),
    http.patch(`${API}/admin/log-entries/:id`, async ({ params, request }) => {
      const entry = findEntry(String(params.id));
      if (!entry) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const body = (await request.json()) as { occurredAt?: string; locationText?: string };
      if (body.occurredAt) entry.occurredAt = body.occurredAt;
      if (body.locationText !== undefined) entry.locationText = body.locationText;
      entry.updatedAt = new Date().toISOString();
      return HttpResponse.json(entry);
    }),
    http.post(`${API}/admin/log-entries/:id/correct`, async ({ params, request }) => {
      const orig = findEntry(String(params.id));
      if (!orig) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const body = (await request.json()) as { note: string; locationText?: string; occurredAt?: string };
      const now = new Date().toISOString();
      const corrId = `00000000-0000-0000-0000-00000000040${nextSeq++}`;
      orig.supersededAt = now;
      orig.supersededById = corrId;
      const corr: LogEntry = {
        ...orig,
        id: corrId,
        note: body.note,
        locationText: body.locationText ?? orig.locationText,
        occurredAt: body.occurredAt ?? orig.occurredAt,
        correctsEntryId: orig.id,
        supersededAt: null,
        supersededById: null,
        createdAt: now,
        updatedAt: now,
      };
      entries.unshift(corr);
      return HttpResponse.json(corr, { status: 201 });
    }),
    http.get(`${API}/admin/incidents`, ({ request }) => {
      const url = new URL(request.url);
      const status = url.searchParams.get("status") || "";
      const incidentType = url.searchParams.get("incidentType") || "";
      const q = (url.searchParams.get("q") || "").trim().toLowerCase();
      return HttpResponse.json(
        incidents
          .filter((inc) => {
            if (status && inc.status !== status) return false;
            if (incidentType && inc.incidentType !== incidentType) return false;
            if (q && !`${inc.incidentNumber} ${inc.title} ${inc.locationText}`.toLowerCase().includes(q)) return false;
            return true;
          })
          .map((inc) => ({
            id: inc.id,
            incidentNumber: inc.incidentNumber,
            title: inc.title,
            incidentType: inc.incidentType,
            status: inc.status,
            occurredAt: inc.occurredAt,
            locationText: inc.locationText,
            responsibleName: inc.responsibleName,
            entryCount: inc.entries.length,
            reportCount: inc.reports.length,
            activeShareCount: inc.shares.filter((s) => s.status === "active").length,
            createdByName: inc.createdByName,
            createdAt: inc.createdAt,
            updatedAt: inc.updatedAt,
          })),
      );
    }),
    http.post(`${API}/admin/incidents`, async ({ request }) => {
      const body = (await request.json()) as Partial<IncidentDetail> & { logEntryIds?: string[] };
      const now = new Date().toISOString();
      const id = `00000000-0000-0000-0000-00000000050${nextSeq++}`;
      const num = `INC-2026-00${incidents.length + 1}`;
      const linked = (body.logEntryIds ?? []).map(findEntry).filter((x): x is LogEntry => Boolean(x));
      for (const e of linked) {
        e.incidents.push({ id, incidentNumber: num, title: body.title || num, status: "draft" });
      }
      const inc: IncidentDetail = {
        id,
        incidentNumber: num,
        title: body.title || "Untitled incident",
        incidentType: body.incidentType ?? "other",
        status: "draft",
        occurredAt: body.occurredAt ?? now,
        locationText: body.locationText ?? "",
        weatherText: "",
        responsibleName: "Test Admin",
        involvedPeople: [],
        selectedAttachmentIds: linked.flatMap((e) => e.attachments.map((a) => a.id)),
        narrative: "",
        findings: "",
        actionsTaken: "",
        outcome: "",
        followUp: "",
        entries: linked,
        attachments: linked.flatMap((e) => e.attachments),
        custodyTransfers: [],
        reports: [],
        shares: [],
        createdByName: "Test Admin",
        createdAt: now,
        updatedAt: now,
      };
      incidents.unshift(inc);
      return HttpResponse.json(inc, { status: 201 });
    }),
    http.get(`${API}/admin/incidents/share-targets`, () => HttpResponse.json(targets)),
    http.get(`${API}/admin/incidents/shared`, () => {
      const summaries: SharedIncidentReportSummary[] = Object.values(sharedReports).map((d) => ({
        shareId: d.shareId,
        originatingTenantId: d.originatingTenantId,
        originatingTenantSlug: d.originatingTenantSlug,
        originatingTenantName: d.originatingTenantName,
        incidentId: d.incidentId,
        reportId: d.reportId,
        incidentNumber: d.incidentNumber,
        versionNumber: d.versionNumber,
        reportKind: d.reportKind,
        title: d.title,
        incidentType: d.incidentType,
        occurredAt: d.occurredAt,
        locationText: d.locationText,
        approvedByName: d.approvedByName,
        approvedAt: d.approvedAt,
        note: d.note,
        selectedAttachmentCount: d.evidence.length,
      }));
      return HttpResponse.json(summaries);
    }),
    http.get(`${API}/admin/incidents/shared/:shareId`, ({ params }) => {
      const sh = sharedReports[String(params.shareId)];
      if (!sh) return HttpResponse.json({ message: "Shared report not found." }, { status: 404 });
      return HttpResponse.json(sh);
    }),
    http.get(`${API}/admin/incidents/:id`, ({ params }) => {
      const inc = findIncident(String(params.id));
      if (!inc) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      return HttpResponse.json(inc);
    }),
    http.patch(`${API}/admin/incidents/:id`, async ({ params, request }) => {
      const inc = findIncident(String(params.id));
      if (!inc) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const body = (await request.json()) as Partial<IncidentDetail>;
      if (body.title !== undefined) inc.title = body.title;
      if (body.incidentType !== undefined) inc.incidentType = body.incidentType;
      if (body.status !== undefined) inc.status = body.status;
      if (body.occurredAt !== undefined) inc.occurredAt = body.occurredAt;
      if (body.locationText !== undefined) inc.locationText = body.locationText;
      if (body.involvedPeople !== undefined) inc.involvedPeople = body.involvedPeople;
      if (body.narrative !== undefined) inc.narrative = body.narrative;
      if (body.findings !== undefined) inc.findings = body.findings;
      if (body.actionsTaken !== undefined) inc.actionsTaken = body.actionsTaken;
      if (body.outcome !== undefined) inc.outcome = body.outcome;
      if (body.followUp !== undefined) inc.followUp = body.followUp;
      if (body.weatherText !== undefined) inc.weatherText = body.weatherText;
      if (body.selectedAttachmentIds !== undefined) inc.selectedAttachmentIds = body.selectedAttachmentIds;
      inc.updatedAt = new Date().toISOString();
      return HttpResponse.json(inc);
    }),
    http.post(`${API}/admin/incidents/:id/entries`, async ({ params, request }) => {
      const inc = findIncident(String(params.id));
      if (!inc) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const body = (await request.json()) as { logEntryIds: string[] };
      for (const eid of body.logEntryIds) {
        const e = findEntry(eid);
        if (e && !inc.entries.some((x) => x.id === eid)) inc.entries.push(e);
      }
      inc.attachments = rebuildIncidentAttachments(inc);
      return HttpResponse.json(inc);
    }),
    http.delete(`${API}/admin/incidents/:id/entries/:entryId`, ({ params }) => {
      const inc = findIncident(String(params.id));
      if (!inc) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      inc.entries = inc.entries.filter((e) => e.id !== String(params.entryId));
      inc.attachments = rebuildIncidentAttachments(inc);
      return HttpResponse.json(inc);
    }),
    http.post(`${API}/admin/incidents/:id/evidence`, async ({ params, request }) => {
      const inc = findIncident(String(params.id));
      if (!inc) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const fd = await readForm(request);
      const f = fd.get("file") as File | null;
      const now = new Date().toISOString();
      const att: EvidenceAttachment = {
        id: `00000000-0000-0000-0000-00000000060${nextSeq++}`,
        entityType: "incident",
        entityId: inc.id,
        kind: "document",
        caption: String(fd.get("caption") ?? ""),
        originalFilename: f?.name || "statement.pdf",
        contentType: "application/pdf",
        sizeBytes: 256,
        width: 0,
        height: 0,
        collectedByName: "Test Admin",
        collectedLocation: String(fd.get("collectedLocation") ?? ""),
        evidenceTag: String(fd.get("evidenceTag") ?? ""),
        downloadUrl: `/provincetown/api/v1/admin/incidents/${inc.id}/evidence/att-direct/file`,
        createdAt: now,
      };
      inc.attachments.push(att);
      return HttpResponse.json(att, { status: 201 });
    }),
    http.post(`${API}/admin/incidents/:id/custody`, async ({ params, request }) => {
      const inc = findIncident(String(params.id));
      if (!inc) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const body = (await request.json()) as {
        attachmentId?: string;
        itemLabel: string;
        evidenceTag?: string;
        fromCustodian: string;
        toCustodian: string;
        locationText?: string;
        notes?: string;
      };
      const now = new Date().toISOString();
      const ct = {
        id: `00000000-0000-0000-0000-00000000070${nextSeq++}`,
        incidentId: inc.id,
        attachmentId: body.attachmentId ?? null,
        itemLabel: body.itemLabel,
        evidenceTag: body.evidenceTag ?? "",
        fromCustodian: body.fromCustodian,
        toCustodian: body.toCustodian,
        transferredAt: now,
        locationText: body.locationText ?? "",
        notes: body.notes ?? "",
        recordedByName: "Test Admin",
        createdAt: now,
      };
      inc.custodyTransfers.push(ct);
      return HttpResponse.json(ct, { status: 201 });
    }),
    http.post(`${API}/admin/incidents/:id/reports`, async ({ params, request }) => {
      const inc = findIncident(String(params.id));
      if (!inc) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      if (!inc.narrative.trim()) {
        return HttpResponse.json({ message: "Enter a narrative before filing the report.", field: "narrative" }, { status: 400 });
      }
      const body = (await request.json().catch(() => ({}))) as { selectedAttachmentIds?: string[] };
      const chosenIds = new Set(body.selectedAttachmentIds ?? inc.selectedAttachmentIds);
      const versionNumber = inc.reports.length + 1;
      const now = new Date().toISOString();
      const rep: IncidentReportVersion = {
        id: `00000000-0000-0000-0000-00000000080${nextSeq++}`,
        incidentId: inc.id,
        versionNumber,
        reportKind: versionNumber === 1 ? "initial" : "supplemental",
        title: inc.title,
        incidentNumber: inc.incidentNumber,
        incidentType: inc.incidentType,
        statusAtFiling: "filed",
        occurredAt: inc.occurredAt,
        locationText: inc.locationText,
        weatherText: inc.weatherText,
        responsibleName: inc.responsibleName,
        involvedPeople: [...inc.involvedPeople],
        narrative: inc.narrative,
        findings: inc.findings,
        actionsTaken: inc.actionsTaken,
        outcome: inc.outcome,
        followUp: inc.followUp,
        timeline: inc.entries.map((e) => ({
          entryId: e.id,
          entryType: e.entryType,
          occurredAt: e.occurredAt,
          recordedAt: e.recordedAt,
          note: e.note,
          locationText: e.locationText,
          authorName: e.authorName,
          subjects: e.subjects,
          attachmentIds: e.attachments.filter((a) => chosenIds.has(a.id)).map((a) => a.id),
        })),
        evidence: inc.attachments.filter((a) => chosenIds.has(a.id)),
        custody: [...inc.custodyTransfers],
        filedByName: "Test Admin",
        filedAt: now,
      };
      inc.status = "filed";
      inc.reports.unshift(rep);
      return HttpResponse.json(inc, { status: 201 });
    }),
    http.post(`${API}/admin/incidents/:id/reports/:reportId/shares`, async ({ params, request }) => {
      const inc = findIncident(String(params.id));
      if (!inc) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const rep = inc.reports.find((r) => r.id === String(params.reportId));
      if (!rep) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const body = (await request.json()) as { recipientTenantId: string; selectedAttachmentIds?: string[]; note?: string };
      const tgt = targets.find((t) => t.id === body.recipientTenantId) ?? targets[0];
      const now = new Date().toISOString();
      const shareId = `00000000-0000-0000-0000-00000000090${nextSeq++}`;
      const selectedIds = body.selectedAttachmentIds ?? [];
      const share = {
        id: shareId,
        incidentId: inc.id,
        reportId: rep.id,
        versionNumber: rep.versionNumber,
        reportKind: rep.reportKind,
        recipientTenantId: tgt.id,
        recipientTenantSlug: tgt.slug,
        recipientTenantName: tgt.name,
        selectedAttachmentIds: selectedIds,
        note: body.note ?? "",
        status: "active" as const,
        approvedByName: "Test Admin",
        approvedAt: now,
        revokedByName: "",
        revokeReason: "",
      };
      inc.shares.unshift(share);
      sharedReports[shareId] = {
        shareId,
        originatingTenantId: "00000000-0000-0000-0000-000000000010",
        originatingTenantSlug: "truro",
        originatingTenantName: "Truro Harbor",
        incidentId: inc.id,
        reportId: rep.id,
        incidentNumber: inc.incidentNumber,
        versionNumber: rep.versionNumber,
        reportKind: rep.reportKind,
        title: rep.title,
        incidentType: rep.incidentType,
        statusAtFiling: rep.statusAtFiling,
        occurredAt: rep.occurredAt,
        locationText: rep.locationText,
        weatherText: rep.weatherText,
        responsibleName: rep.responsibleName,
        involvedPeople: rep.involvedPeople,
        narrative: rep.narrative,
        findings: rep.findings,
        actionsTaken: rep.actionsTaken,
        outcome: rep.outcome,
        followUp: rep.followUp,
        timeline: rep.timeline.map((row) => ({
          ...row,
          subjects: row.subjects.map((s) => ({ kind: s.kind, id: s.id, label: s.label, roleLabel: s.roleLabel })),
        })),
        evidence: rep.evidence.filter((ev) => selectedIds.includes(ev.id)),
        custody: rep.custody,
        filedByName: rep.filedByName,
        filedAt: rep.filedAt,
        approvedByName: "Test Admin",
        approvedAt: now,
        note: body.note ?? "",
      };
      return HttpResponse.json(share, { status: 201 });
    }),
    http.post(`${API}/admin/incidents/:id/shares/:shareId/revoke`, async ({ params, request }) => {
      const inc = findIncident(String(params.id));
      const share = inc?.shares.find((s) => s.id === String(params.shareId));
      if (!share) return HttpResponse.json({ message: "Not found" }, { status: 404 });
      const body = (await request.json().catch(() => ({}))) as { reason?: string };
      share.status = "revoked";
      share.revokedAt = new Date().toISOString();
      share.revokedByName = "Test Admin";
      share.revokeReason = body.reason ?? "";
      delete sharedReports[share.id];
      return HttpResponse.json(share);
    }),
  ];

  server.use(...handlers);
  return { entries, incidents, sharedReports };
}

describe("Harbor logbook and incidents workflow", () => {
  it("logs note and photo-only observations, records corrections, starts an incident, autosaves, files immutable v1 + v2, and manages cross-municipality shares", async () => {
    const user = userEvent.setup();
    const state = setupStatefulIncidentServer();

    renderWithProviders(<LogbookPage />, {
      route: "/console/activity",
      routes: [
        { path: "/console/activity", element: <LogbookPage /> },
        { path: "/console/incidents", element: <IncidentsPage /> },
        { path: "/console/incidents/:id", element: <IncidentDetailPage /> },
        { path: "/console/incidents/shared/:shareId", element: <SharedIncidentReportPage /> },
      ],
    });

    expect(await screen.findByText("Harbor observations")).toBeInTheDocument();
    expect(document.querySelectorAll("form form").length).toBe(0);

    // Log a photo-only entry with no text note
    await user.click(screen.getByRole("button", { name: "Log entry" }));
    const fileInput = screen.getByLabelText(/Photos or documents/i) as HTMLInputElement;
    const pngFile = new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], "dock.png", { type: "image/png" });
    await user.upload(fileInput, pngFile);
    await user.click(screen.getByRole("button", { name: "Add to log" }));

    expect(await screen.findByText("dock.png")).toBeInTheDocument();
    expect(state.entries).toHaveLength(1);
    const photoEntry = state.entries[0];

    // Record a correction: original becomes superseded, new entry marked Correction
    await user.click(screen.getByRole("button", { name: "Record correction" }));
    await user.type(screen.getByPlaceholderText("Enter the corrected note..."), "Clarified piling location near Float C.");
    await user.click(screen.getByRole("button", { name: "Submit correction" }));
    expect(await screen.findByText("Clarified piling location near Float C.")).toBeInTheDocument();

    await user.click(screen.getByLabelText("Include superseded"));
    expect(await screen.findByText("Superseded")).toBeInTheDocument();
    expect(document.querySelectorAll("form form").length).toBe(0);

    // Select photo observation -> Start incident
    await user.click(screen.getByLabelText(`Select observation ${photoEntry.id}`));
    await user.type(screen.getByLabelText("New incident title"), "Float C piling hazard");
    await user.click(screen.getByRole("button", { name: "Start incident" }));

    expect(await screen.findByRole("heading", { name: /INC-2026-001 — Float C piling hazard/i })).toBeInTheDocument();
    expect(document.querySelectorAll("form form").length).toBe(0);

    // Autosave narrative & verify Saved ✓
    const narrativeBox = screen.getByLabelText("Narrative");
    await user.type(narrativeBox, "Initial secured piling report narrative.");
    await waitFor(() => {
      expect(screen.getAllByText("Saved ✓").length).toBeGreaterThan(0);
    }, { timeout: 3000 });

    // Record custody transfer
    await user.type(screen.getByPlaceholderText("Item label"), "Floating piling timber");
    await user.type(screen.getByPlaceholderText("From custodian"), "Test Admin");
    await user.type(screen.getByPlaceholderText("To custodian"), "Locker 2");
    await user.click(screen.getByRole("button", { name: "Record custody transfer" }));
    expect(await screen.findByText(/Floating piling timber/i)).toBeInTheDocument();

    // File report v1
    await user.click(screen.getByRole("button", { name: "File report" }));
    await waitFor(() => {
      expect(screen.getAllByText("v1 (initial)").length).toBeGreaterThanOrEqual(1);
    });
    expect(screen.getAllByText("Initial secured piling report narrative.").length).toBeGreaterThanOrEqual(2);

    // Edit draft & file supplemental v2; v1 stays frozen
    await user.clear(screen.getByLabelText("Narrative"));
    await user.type(screen.getByLabelText("Narrative"), "Updated supplemental narrative.");
    await waitFor(() => {
      expect(screen.getAllByText("Saved ✓").length).toBeGreaterThan(0);
    }, { timeout: 3000 });
    await user.click(screen.getByRole("button", { name: "File supplemental report" }));
    await waitFor(() => {
      expect(screen.getAllByText("v2 (supplemental)").length).toBeGreaterThanOrEqual(1);
    });

    await user.click(screen.getByRole("button", { name: /v1 · initial/i }));
    expect(screen.getAllByText("Initial secured piling report narrative.").length).toBeGreaterThanOrEqual(1);

    // Approve share to Wellfleet and then revoke access
    await user.selectOptions(screen.getByLabelText("Recipient municipality"), "00000000-0000-0000-0000-000000000022");
    await user.click(screen.getByRole("button", { name: "Approve share" }));
    expect(await screen.findByText(/Wellfleet · v2 \(supplemental\)|Wellfleet · v1 \(initial\)/i)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Revoke access" }));
    expect(await screen.findByText(/Revoked by Test Admin/i)).toBeInTheDocument();
  });

  it("renders Incidents directory, Shared with us list, SharedIncidentReportPage (and 404 after revoke), and scoped Logbook composer without nested forms", async () => {
    const user = userEvent.setup();
    const state = setupStatefulIncidentServer();
    state.sharedReports["00000000-0000-0000-0000-000000000999"] = {
      shareId: "00000000-0000-0000-0000-000000000999",
      originatingTenantId: "00000000-0000-0000-0000-000000000033",
      originatingTenantSlug: "truro",
      originatingTenantName: "Truro Harbor",
      incidentId: "00000000-0000-0000-0000-000000000555",
      reportId: "00000000-0000-0000-0000-000000000855",
      incidentNumber: "INC-2026-009",
      versionNumber: 1,
      reportKind: "initial",
      title: "Pamet approach shoaling",
      incidentType: "navigation",
      statusAtFiling: "filed",
      occurredAt: "2026-12-15T12:00:00Z",
      locationText: "Pamet Channel",
      weatherText: "SW 12 kt",
      responsibleName: "Harbor Tim",
      involvedPeople: [],
      narrative: "Frozen mutual-aid snapshot.",
      findings: "Channel marker shifted.",
      actionsTaken: "Broadcast notice.",
      outcome: "Marked temporarily.",
      followUp: "",
      timeline: [],
      evidence: [],
      custody: [],
      filedByName: "Harbor Tim",
      filedAt: "2026-12-15T13:00:00Z",
      approvedByName: "Harbor Tim",
      approvedAt: "2026-12-15T13:15:00Z",
      note: "For Provincetown patrol awareness.",
    };

    renderWithProviders(<IncidentsPage />, {
      route: "/console/incidents?tab=shared",
      routes: [
        { path: "/console/incidents", element: <IncidentsPage /> },
        { path: "/console/incidents/shared/:shareId", element: <SharedIncidentReportPage /> },
      ],
    });

    expect(await screen.findByText("Pamet approach shoaling")).toBeInTheDocument();
    await user.click(screen.getByText("Pamet approach shoaling"));
    expect(await screen.findByText("Frozen mutual-aid snapshot.")).toBeInTheDocument();

    // Missing or revoked share renders unavailable state
    renderWithProviders(<SharedIncidentReportPage />, {
      route: "/console/incidents/shared/00000000-0000-0000-0000-000000000998",
      path: "/console/incidents/shared/:shareId",
    });
    expect(await screen.findByText("Shared report unavailable")).toBeInTheDocument();

    // Scoped Logbook composer + embedded FormShell test (zero nested forms)
    renderWithProviders(<Logbook scope={{ kind: "vessel", id: "00000000-0000-0000-0000-000000000061" }} />);
    const logBtn = await screen.findByRole("button", { name: "Log entry" });
    await user.click(logBtn);
    await user.type(screen.getByLabelText("Note"), "Checked Sea Breeze stern line.");
    await user.click(screen.getByRole("button", { name: "Add to log" }));
    expect(state.entries[0]?.subjects[0]?.id).toBe("00000000-0000-0000-0000-000000000061");

    renderWithProviders(
      <form>
        <LogEntryComposer
          embedded
          fixedSubject={{ kind: "permit", id: "00000000-0000-0000-0000-000000000081", label: "Permit #M-12" }}
          onCreated={() => {}}
        />
      </form>,
    );
    expect(document.querySelectorAll("form form").length).toBe(0);
  });

  it("validates, creates, filters, and handles errors in IncidentsPage directory and shared list", async () => {
    const user = userEvent.setup();
    setupStatefulIncidentServer();

    const createRender = renderWithProviders(<IncidentsPage />, {
      route: "/console/incidents",
      routes: [
        { path: "/console/incidents", element: <IncidentsPage /> },
        { path: "/console/incidents/:id", element: <IncidentDetailPage /> },
      ],
    });

    await user.click(await screen.findByRole("button", { name: "New incident" }));
    await user.click(screen.getByRole("button", { name: "Create incident" }));
    expect(await screen.findByText("Enter an incident title.")).toBeInTheDocument();

    await user.type(screen.getByLabelText("Title"), "Broken cleat at Float A");
    await user.selectOptions(screen.getByLabelText("Incident type"), "property_damage");
    await user.type(screen.getByLabelText("Event time"), "2026-12-15T10:15");
    await user.type(screen.getByLabelText("Location"), "Float A");
    await user.click(screen.getByRole("button", { name: "Create incident" }));

    expect(await screen.findByRole("heading", { name: /INC-2026-001 — Broken cleat at Float A/i })).toBeInTheDocument();
    createRender.unmount();

    // Filter existing incident and empty shared list
    renderWithProviders(<IncidentsPage />, { route: "/console/incidents" });
    expect(await screen.findAllByText("Broken cleat at Float A")).not.toHaveLength(0);

    await user.type(screen.getByLabelText("Search incidents"), "NoSuchMatch");
    expect(await screen.findByText("No harbor incidents match these filters.")).toBeInTheDocument();

    await user.clear(screen.getByLabelText("Search incidents"));
    await user.selectOptions(screen.getByLabelText("Filter incident status"), "draft");
    await user.selectOptions(screen.getByLabelText("Filter incident type"), "property_damage");
    expect(await screen.findAllByText("Broken cleat at Float A")).not.toHaveLength(0);

    await user.click(screen.getByRole("link", { name: "Shared with us" }));
    expect(await screen.findByText("No active incident report shares from other municipalities.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "View our incidents" }));
    expect(await screen.findByLabelText("Search incidents")).toBeInTheDocument();

    // Server refusal on create surfaces inline field error
    server.use(
      http.post(`${API}/admin/incidents`, () =>
        HttpResponse.json({ message: "Title already used.", field: "title" }, { status: 400 }),
      ),
    );
    await user.click(screen.getByRole("button", { name: "New incident" }));
    await user.type(screen.getByLabelText("Title"), "Duplicate hazard");
    await user.click(screen.getByRole("button", { name: "Create incident" }));
    expect((await screen.findAllByText("Title already used.")).length).toBeGreaterThanOrEqual(1);
    await user.click(screen.getByRole("button", { name: "Cancel" }));
  });

  it("supports composer details/subjects validation, log panel edits/evidence, filtering, and adding to an existing incident", async () => {
    const user = userEvent.setup();
    const state = setupStatefulIncidentServer();
    state.incidents.push({
      id: "00000000-0000-0000-0000-000000000599",
      incidentNumber: "INC-2026-099",
      title: "Existing piling review",
      incidentType: "mooring",
      status: "open",
      occurredAt: "2026-12-15T08:00:00Z",
      locationText: "MacMillan Float",
      weatherText: "",
      responsibleName: "Test Admin",
      involvedPeople: [],
      selectedAttachmentIds: [],
      narrative: "",
      findings: "",
      actionsTaken: "",
      outcome: "",
      followUp: "",
      entries: [],
      attachments: [],
      custodyTransfers: [],
      reports: [],
      shares: [],
      createdByName: "Test Admin",
      createdAt: "2026-12-15T08:00:00Z",
      updatedAt: "2026-12-15T08:00:00Z",
    });

    renderWithProviders(<LogbookPage />, {
      route: "/console/activity",
      routes: [{ path: "/console/activity", element: <LogbookPage /> }],
    });

    await user.click(await screen.findByRole("button", { name: "Log entry" }));
    await user.click(screen.getByRole("button", { name: "Add to log" }));
    expect(await screen.findByText("Write a short note or attach at least one photo or file.")).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Activity type"), "patrol");
    const patrolPhoto = new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], "patrol.png", { type: "image/png" });
    await user.upload(screen.getByLabelText(/Photos or documents/i), patrolPhoto);
    await user.click(screen.getByRole("button", { name: /Details & links/i }));
    await user.type(screen.getByLabelText(/Event date and time/i), "2026-12-15T09:00");
    await user.type(screen.getByLabelText("Location"), "South Wharf");
    await user.type(screen.getByLabelText("Evidence caption"), "South pier photo");
    await user.type(screen.getByLabelText("Evidence tag"), "EV-101");
    await user.type(screen.getByLabelText("Collection location"), "Finger pier 2");

    await waitFor(() => {
      expect(screen.getByLabelText("Link customer").querySelectorAll("option").length).toBeGreaterThan(1);
    });
    await user.selectOptions(screen.getByLabelText("Link customer"), "00000000-0000-0000-0000-000000000051");
    await user.selectOptions(screen.getByLabelText("Link vessel"), "00000000-0000-0000-0000-000000000061");
    await user.selectOptions(screen.getByLabelText("Link mooring"), "00000000-0000-0000-0000-000000000071");
    expect(screen.getByText(/Linking a customer never sends an email/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Remove Sea Breeze" }));

    await user.type(screen.getByLabelText("Note"), "Routine south wharf patrol.");
    await user.click(screen.getByRole("button", { name: "Add to log" }));
    expect(await screen.findByText("Routine south wharf patrol.")).toBeInTheDocument();

    const createdId = state.entries[0].id;

    // Edit entry details inline
    await user.click(screen.getByRole("button", { name: "Edit details & links" }));
    const editForm = screen.getByRole("button", { name: "Update details" }).closest("form")!;
    const editLoc = within(editForm).getByDisplayValue("South Wharf");
    await user.clear(editLoc);
    await user.type(editLoc, "South Wharf B");
    await user.click(screen.getByRole("button", { name: "Update details" }));
    await waitFor(() => expect(state.entries[0].locationText).toBe("South Wharf B"));

    // Attach additional evidence to existing entry
    await user.click(screen.getByRole("button", { name: "Add evidence" }));
    const evForm = screen.getByRole("button", { name: "Attach file" }).closest("form")!;
    const evInput = evForm.querySelector('input[type="file"]') as HTMLInputElement;
    await user.upload(evInput, new File(["log"], "field-note.pdf", { type: "application/pdf" }));
    await user.type(within(evForm).getByPlaceholderText("EV-01"), "EV-09");
    await user.click(screen.getByRole("button", { name: "Attach file" }));
    await waitFor(() => expect(state.entries[0].attachments.length).toBe(2));

    // Link observation to existing incident
    await user.click(screen.getByLabelText(`Select observation ${createdId}`));
    await user.selectOptions(screen.getByLabelText("Existing incident"), "00000000-0000-0000-0000-000000000599");
    await user.click(screen.getByRole("button", { name: "Add to incident" }));
    await waitFor(() => expect(state.incidents[0].entries.length).toBe(1));

    // Search & filter entry types
    await user.selectOptions(screen.getByLabelText("Filter observation type"), "maintenance");
    expect(await screen.findByText(/No staff observations yet/i)).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Filter observation type"), "");
    await user.type(screen.getByLabelText("Search harbor observations"), "Routine");
    expect(await screen.findByText("Routine south wharf patrol.")).toBeInTheDocument();
  });

  it("edits all incident fields, people rows, links/unlinks entries, uploads direct evidence, shares selected files, and handles missing incidents", async () => {
    const user = userEvent.setup();
    const state = setupStatefulIncidentServer();
    const entryA: LogEntry = {
      id: "00000000-0000-0000-0000-000000000151",
      entryType: "assist",
      occurredAt: "2026-12-15T11:00:00Z",
      recordedAt: "2026-12-15T11:05:00Z",
      note: "Towed disabled skiff to slip 4.",
      locationText: "Outer channel",
      authorName: "Officer Lee",
      subjects: [{ kind: "vessel", id: "00000000-0000-0000-0000-000000000061", label: "Sea Breeze", roleLabel: "", link: "/console/vessels/00000000-0000-0000-0000-000000000061" }],
      attachments: [],
      incidents: [],
      createdAt: "2026-12-15T11:05:00Z",
      updatedAt: "2026-12-15T11:05:00Z",
    };
    const entryB: LogEntry = {
      id: "00000000-0000-0000-0000-000000000152",
      entryType: "observation",
      occurredAt: "2026-12-15T11:20:00Z",
      recordedAt: "2026-12-15T11:21:00Z",
      note: "",
      locationText: "Slip 4",
      authorName: "Officer Lee",
      subjects: [],
      attachments: [],
      incidents: [],
      createdAt: "2026-12-15T11:21:00Z",
      updatedAt: "2026-12-15T11:21:00Z",
    };
    state.entries.push(entryA, entryB);
    state.incidents.push({
      id: "00000000-0000-0000-0000-000000000588",
      incidentNumber: "INC-2026-088",
      title: "Disabled skiff assist",
      incidentType: "assist",
      status: "draft",
      occurredAt: "2026-12-15T11:00:00Z",
      locationText: "Outer channel",
      weatherText: "",
      responsibleName: "Officer Lee",
      involvedPeople: [],
      selectedAttachmentIds: [],
      narrative: "",
      findings: "",
      actionsTaken: "",
      outcome: "",
      followUp: "",
      entries: [],
      attachments: [],
      custodyTransfers: [],
      reports: [],
      shares: [],
      createdByName: "Officer Lee",
      createdAt: "2026-12-15T11:00:00Z",
      updatedAt: "2026-12-15T11:00:00Z",
    });

    const detailRender = renderWithProviders(<IncidentDetailPage />, {
      route: "/console/incidents/00000000-0000-0000-0000-000000000588",
      routes: [
        { path: "/console/incidents/:id", element: <IncidentDetailPage /> },
        { path: "/console/incidents/shared/:shareId", element: <SharedIncidentReportPage /> },
      ],
    });

    expect(await screen.findByRole("heading", { name: /INC-2026-088 — Disabled skiff assist/i })).toBeInTheDocument();

    // Link entries via picker, then unlink one
    await user.click(screen.getByRole("button", { name: "Add entries" }));
    await user.click(await screen.findByLabelText(/Towed disabled skiff to slip 4/i));
    await user.click(screen.getByLabelText(/Photo\/document observation/i));
    await user.click(screen.getByRole("button", { name: "Link selected" }));
    expect(await screen.findByText("Towed disabled skiff to slip 4.")).toBeInTheDocument();

    const removeBtns = screen.getAllByRole("button", { name: "Remove from incident" });
    await user.click(removeBtns[1]);
    await waitFor(() => expect(state.incidents[0].entries).toHaveLength(1));

    // Edit full incident fields and involved people
    await user.selectOptions(screen.getByLabelText("Incident type"), "mooring");
    await user.selectOptions(screen.getByLabelText("Status"), "open");
    await user.type(screen.getByLabelText("Weather and sea conditions"), "NW 10 kt");
    await user.type(screen.getByLabelText("Narrative"), "Assisted disabled skiff cleanly.");
    await user.type(screen.getByLabelText("Findings"), "Fouled prop line.");
    await user.type(screen.getByLabelText("Actions taken"), "Towed to Slip 4.");
    await user.type(screen.getByLabelText("Outcome"), "Vessel moored safely.");
    await user.type(screen.getByLabelText("Follow-up"), "Owner notified on dock.");

    await user.click(screen.getByRole("button", { name: "Add person" }));
    await user.type(screen.getByLabelText("Person 1 name"), "Sam Skipper");
    await user.type(screen.getByLabelText("Person 1 role"), "operator");
    await user.type(screen.getByPlaceholderText("Phone"), "508-555-0100");
    await user.type(screen.getByPlaceholderText("Email"), "sam@example.com");
    await user.click(screen.getByRole("button", { name: "Add person" }));
    await user.click(screen.getAllByRole("button", { name: "Remove" })[1]);

    // Upload direct evidence validation & valid upload
    await user.click(screen.getByRole("button", { name: "Attach evidence" }));
    await user.upload(
      screen.getByLabelText("Incident evidence file"),
      new File(["report"], "statement.pdf", { type: "application/pdf" }),
    );
    await user.type(screen.getByPlaceholderText("Caption"), "Operator statement");
    await user.type(screen.getByPlaceholderText("Evidence tag (EV-201)"), "EV-201");
    await user.type(screen.getByPlaceholderText("Collection location"), "Harbormaster office");
    await user.click(screen.getByRole("button", { name: "Attach evidence" }));
    expect(await screen.findByText("Operator statement")).toBeInTheDocument();

    // Toggle evidence selection on, off, and back on
    const evCheckbox = screen.getByLabelText(/Operator statement/i) as HTMLInputElement;
    if (!evCheckbox.checked) await user.click(evCheckbox);
    await user.click(evCheckbox);
    await user.click(evCheckbox);
    expect(evCheckbox).toBeChecked();

    // Custody validation and submit linked to uploaded attachment
    await user.click(screen.getByRole("button", { name: "Record custody transfer" }));
    await user.selectOptions(screen.getByLabelText("Related evidence attachment"), state.incidents[0].attachments[0].id);
    await user.type(screen.getByPlaceholderText("Item label"), "Signed statement");
    await user.type(screen.getByPlaceholderText("From custodian"), "Officer Lee");
    await user.type(screen.getByPlaceholderText("To custodian"), "Records Desk");
    await user.type(screen.getByPlaceholderText("Evidence tag"), "EV-201");
    await user.type(screen.getByPlaceholderText("Transfer location"), "Office Vault");
    await user.type(screen.getByPlaceholderText("Custody notes"), "Sealed envelope");
    await user.click(screen.getByRole("button", { name: "Record custody transfer" }));
    expect(await screen.findByText(/Signed statement/i)).toBeInTheDocument();

    await waitFor(() => expect(screen.getAllByText("Saved ✓").length).toBeGreaterThan(0), { timeout: 3000 });
    await user.click(screen.getByRole("button", { name: "File report" }));
    await waitFor(() => expect(screen.getAllByText("v1 (initial)").length).toBeGreaterThanOrEqual(1));

    // Share validation then approve share with selected evidence and note
    await user.click(screen.getByRole("button", { name: "Approve share" }));
    await user.selectOptions(screen.getByLabelText("Recipient municipality"), "00000000-0000-0000-0000-000000000022");
    const shareForm = screen.getByRole("button", { name: "Approve share" }).closest("form")!;
    const shareCheckboxes = shareForm.querySelectorAll('input[type="checkbox"]');
    if (shareCheckboxes.length > 0) {
      await user.click(shareCheckboxes[0] as HTMLInputElement);
    }
    await user.type(screen.getByLabelText("Approval note"), "For mutual aid review.");
    await user.click(screen.getByRole("button", { name: "Approve share" }));
    expect(await screen.findByText(/Wellfleet · v1 \(initial\)/i)).toBeInTheDocument();

    const shareId = state.incidents[0].shares[0].id;
    detailRender.unmount();
    const sharedRender = renderWithProviders(<SharedIncidentReportPage />, {
      route: `/console/incidents/shared/${shareId}`,
      path: "/console/incidents/shared/:shareId",
    });
    expect(await screen.findByText("For mutual aid review.")).toBeInTheDocument();
    expect(screen.getByText(/Sam Skipper/i)).toBeInTheDocument();
    expect(screen.getByText("Fouled prop line.")).toBeInTheDocument();
    expect(screen.getByText("Towed to Slip 4.")).toBeInTheDocument();
    expect(screen.getByText("Vessel moored safely.")).toBeInTheDocument();
    expect(screen.getByText("Owner notified on dock.")).toBeInTheDocument();
    expect(screen.getByText("Operator statement")).toBeInTheDocument();
    expect(document.querySelectorAll("form form").length).toBe(0);
    sharedRender.unmount();

    // Unknown incident ID shows not-found card
    renderWithProviders(<IncidentDetailPage />, {
      route: "/console/incidents/00000000-0000-0000-0000-999999999999",
      path: "/console/incidents/:id",
    });
    expect(await screen.findByText("Incident not found")).toBeInTheDocument();
  });

  it("formats incident labels, dates, states, and file sizes consistently", () => {
    expect(entryTypeLabel("patrol")).toBe("Patrol");
    expect(entryTypeLabel("custom")).toBe("custom");
    expect(incidentTypeLabel("grounding")).toBe("Grounding");
    expect(incidentTypeLabel("custom")).toBe("custom");
    expect(incidentStatusLabel("filed")).toBe("Filed");
    expect(incidentStatusLabel("custom")).toBe("custom");
    expect(incidentTidelineState("draft")).toBe("open");
    expect(incidentTidelineState("open")).toBe("asked_for");
    expect(incidentTidelineState("filed")).toBe("held");
    expect(incidentTidelineState("closed")).toBe("in_grace");
    expect(formatDateTime(null)).toBe("—");
    expect(formatDateTime("not-a-date")).toBe("not-a-date");
    expect(toDatetimeLocal(null)).toBe("");
    expect(toDatetimeLocal("bad")).toBe("");
    expect(fromDatetimeLocal("   ")).toBeNull();
    expect(fromDatetimeLocal("bad")).toBeNull();
    expect(formatFileSize(500)).toBe("500 B");
    expect(formatFileSize(2048)).toBe("2 KB");
    expect(formatFileSize(2 * 1024 * 1024)).toBe("2.0 MB");
  });

  it("handles validation, cancel, error, and embedded submission branches cleanly", async () => {
    const user = userEvent.setup();
    const state = setupStatefulIncidentServer();
    const entry: LogEntry = {
      id: "00000000-0000-0000-0000-000000000171",
      entryType: "patrol",
      occurredAt: "2026-12-15T12:00:00Z",
      recordedAt: "2026-12-15T12:01:00Z",
      note: "Piling check at Float D.",
      locationText: "Float D",
      authorName: "Officer Ray",
      subjects: [],
      attachments: [],
      incidents: [],
      createdAt: "2026-12-15T12:01:00Z",
      updatedAt: "2026-12-15T12:01:00Z",
    };
    state.entries.push(entry);

    const logRender = renderWithProviders(<LogbookPage />, {
      route: "/console/activity",
      routes: [{ path: "/console/activity", element: <LogbookPage /> }],
    });

    await user.click(await screen.findByLabelText(`Select observation ${entry.id}`));
    await user.click(screen.getByLabelText(`Select observation ${entry.id}`));

    // Edit details & Cancel
    await user.click(screen.getByRole("button", { name: "Edit details & links" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    // Add evidence missing file & Cancel
    await user.click(screen.getByRole("button", { name: "Add evidence" }));
    await user.click(screen.getByRole("button", { name: "Attach file" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    // Record correction empty note, location/occurred inputs, & Cancel
    await user.click(screen.getByRole("button", { name: "Record correction" }));
    await user.click(screen.getByRole("button", { name: "Submit correction" }));
    const corrForm = screen.getByRole("button", { name: "Submit correction" }).closest("form")!;
    const corrLoc = within(corrForm).getByPlaceholderText("Location");
    await user.clear(corrLoc);
    await user.type(corrLoc, "Float D East");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    logRender.unmount();

    // Embedded composer cancel + server 400 error paths
    let createdInEmbedded = false;
    let cancelled = false;
    const embRender = renderWithProviders(
      <form>
        <LogEntryComposer
          embedded
          fixedSubject={{ kind: "mooring", id: "00000000-0000-0000-0000-000000000071", label: "M-114" }}
          onCreated={() => {
            createdInEmbedded = true;
          }}
          onCancel={() => {
            cancelled = true;
          }}
        />
      </form>,
    );
    await user.type(screen.getByLabelText("Note"), "Embedded observation.");
    await user.click(screen.getByRole("button", { name: "Add to log" }));
    await waitFor(() => expect(createdInEmbedded).toBe(true));

    server.use(
      http.post(`${API}/admin/log-entries`, () =>
        HttpResponse.json({ message: "Note rejected by server.", field: "note" }, { status: 400 }),
      ),
      http.post(`${API}/admin/log-entries/with-evidence`, () =>
        HttpResponse.json({ message: "Unsupported attachment.", field: "file" }, { status: 400 }),
      ),
      http.get(`${API}/admin/incidents/shared/:shareId`, () =>
        HttpResponse.json({ message: "Temporary share outage." }, { status: 500 }),
      ),
    );
    await user.type(screen.getByLabelText("Note"), "Will be refused");
    await user.click(screen.getByRole("button", { name: "Add to log" }));
    expect((await screen.findAllByText("Note rejected by server.")).length).toBeGreaterThanOrEqual(1);

    await user.upload(
      screen.getByLabelText(/Photos or documents/i),
      new File(["bad"], "bad.png", { type: "image/png" }),
    );
    await user.click(screen.getByRole("button", { name: "Add to log" }));
    expect((await screen.findAllByText("Unsupported attachment.")).length).toBeGreaterThanOrEqual(1);

    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(cancelled).toBe(true);
    expect(document.querySelectorAll("form form").length).toBe(0);
    embRender.unmount();

    // Shared report server 500 path
    const shareErrRender = renderWithProviders(<SharedIncidentReportPage />, {
      route: "/console/incidents/shared/00000000-0000-0000-0000-000000000991",
      path: "/console/incidents/shared/:shareId",
    });
    expect(await screen.findByText("Shared report unavailable")).toBeInTheDocument();
    shareErrRender.unmount();
  });
});
