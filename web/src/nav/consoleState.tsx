import {
  createContext,
  useCallback,
  useContext,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useLocation, useNavigate } from "react-router";
import type { Tenant } from "@harbor/core";
import type { Me } from "../auth/AuthProvider";
import { isTownAdmin } from "../auth/permissions";
import type { NavArea } from "./navLinks";

export type ConsolePosition = "retracted" | "visor" | "half" | "full" | "left" | "right";

export const CONSOLE_POSITIONS: readonly ConsolePosition[] = [
  "retracted",
  "visor",
  "half",
  "full",
  "left",
  "right",
];

export const CONSOLE_POSITION_LABELS: Record<ConsolePosition, string> = {
  retracted: "Retracted",
  visor: "Visor",
  half: "Half down",
  full: "Full down",
  left: "Left side",
  right: "Right side",
};

export type ConsoleRecordKind =
  | "mooring"
  | "person"
  | "vessel"
  | "permit"
  | "application"
  | "waitlist"
  | "area"
  | "place"
  | "paton"
  | "incident"
  | "message"
  | "invoice"
  | "permit_type"
  | "vessel_type"
  | "authority"
  | "tracker";

export interface SelectedConsoleRecord {
  kind: ConsoleRecordKind;
  id: string;
  label: string;
  route: string;
}

export interface ConsoleContextValue {
  enabled: boolean;
  position: ConsolePosition;
  previewPosition: ConsolePosition | null;
  selectedRecord: SelectedConsoleRecord | null;
  hasSelectedRecord: boolean;
  canUseDetailPosition: boolean;
  requestPosition: (next: ConsolePosition) => void;
  setPreviewPosition: (next: ConsolePosition | null) => void;
  selectRecord: (record: SelectedConsoleRecord | null) => void;
  updateSelectedRecordLabel: (route: string, label: string) => void;
  openFromChart: (record: SelectedConsoleRecord) => void;
  retractAndClearSelection: () => void;
  /** Clears the record and shows the records in view, in the same compact position (#843). */
  showInView: () => void;
}

const ConsoleCtx = createContext<ConsoleContextValue | null>(null);

/** Returns whether the signed-in person may use the Console in the active context. */
export function canAccessConsole(me: Me | null | undefined, tenant: Tenant | null): boolean {
  if (!me) return false;
  return tenant ? isTownAdmin(me) : Boolean(me.isPlatformAdmin);
}

/**
 * Returns whether a Console position is compact: Visor, Left side or Right side. A compact position shows
 * one record, or the list of records in view on the chart when no record is selected (#843).
 */
export function isDetailOnlyPosition(position: ConsolePosition): boolean {
  return position === "visor" || isSidePosition(position);
}

/** Returns whether a Console position is a full-height panel on one side of the chart. */
export function isSidePosition(position: ConsolePosition): position is "left" | "right" {
  return position === "left" || position === "right";
}

function safeDecode(segment: string): string {
  try {
    return decodeURIComponent(segment);
  } catch {
    return segment;
  }
}

/** Maps a Console route pathname to a selected single record, or null for index and tool pages. */
export function parseConsoleDetailRoute(pathname: string): SelectedConsoleRecord | null {
  const clean = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  const parts = clean.split("/").filter(Boolean);
  if (parts[0] !== "console") return null;

  if (parts.length === 3) {
    const section = parts[1];
    const id = safeDecode(parts[2]);
    switch (section) {
      case "moorings":
        return id === "log-inspections" ? null : { kind: "mooring", id, label: id, route: clean };
      case "users":
        return { kind: "person", id, label: id, route: clean };
      case "vessels":
        return id === "new" ? null : { kind: "vessel", id, label: id, route: clean };
      case "permits":
        return { kind: "permit", id, label: id, route: clean };
      case "applications":
        return { kind: "application", id, label: id, route: clean };
      case "waitlists":
        return { kind: "waitlist", id, label: id, route: clean };
      case "patons":
        return { kind: "paton", id, label: id, route: clean };
      case "incidents":
        return id === "shared" ? null : { kind: "incident", id, label: id, route: clean };
      case "messages":
        return id === "new" || id === "people" ? null : { kind: "message", id, label: id, route: clean };
      case "invoices":
        return id === "send-selected" ? null : { kind: "invoice", id, label: id, route: clean };
      case "permit-types":
        return { kind: "permit_type", id, label: id, route: clean };
      case "vessel-types":
        return { kind: "vessel_type", id, label: id, route: clean };
      case "authorities":
        return id === "compare" ? null : { kind: "authority", id, label: id, route: clean };
      case "tracker":
        return id === "new" || id === "progress" || id === "api-keys"
          ? null
          : { kind: "tracker", id, label: `#${id}`, route: clean };
      default:
        return null;
    }
  }

  if (parts.length === 4) {
    const section = parts[1];
    if (section === "areas") {
      const id = safeDecode(parts[3]);
      return { kind: "area", id, label: id, route: clean };
    }
    if (section === "inventory-records") {
      const id = safeDecode(parts[3]);
      return { kind: "place", id, label: id, route: clean };
    }
    if (section === "patons" && parts[3] === "cg-2554") {
      const id = safeDecode(parts[2]);
      return { kind: "paton", id, label: id, route: clean };
    }
    if (section === "incidents" && parts[2] === "shared") {
      const id = safeDecode(parts[3]);
      return { kind: "incident", id, label: id, route: clean };
    }
    if (section === "messages" && parts[2] === "people") {
      const id = safeDecode(parts[3]);
      return { kind: "message", id, label: id, route: clean };
    }
    if (section === "authorities" && parts[3] === "research" && parts[2] !== "compare") {
      const id = safeDecode(parts[2]);
      return { kind: "authority", id, label: id, route: clean };
    }
  }

  return null;
}

/** Provides Console V2 position, drag preview, and record selection state inside AppLayout. */
export function ConsoleProvider({
  enabled,
  area,
  defaultIndexPath,
  children,
}: {
  enabled: boolean;
  area: NavArea;
  defaultIndexPath: string;
  children: ReactNode;
}) {
  const { pathname, search } = useLocation();
  const navigate = useNavigate();

  const [position, setPosition] = useState<ConsolePosition>(() =>
    enabled && area === "admin" ? "half" : "retracted",
  );
  const [previewPosition, setPreviewPosition] = useState<ConsolePosition | null>(null);
  const [selectedRecord, setSelectedRecord] = useState<SelectedConsoleRecord | null>(() =>
    enabled && area === "admin" ? parseConsoleDetailRoute(pathname) : null,
  );

  const positionRef = useRef(position);
  positionRef.current = position;
  const areaRef = useRef(area);
  areaRef.current = area;
  const cleanPathname = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  const pathnameRef = useRef(cleanPathname);
  pathnameRef.current = cleanPathname;
  const selectedRecordRef = useRef(selectedRecord);
  selectedRecordRef.current = selectedRecord;
  const lastIndexPathRef = useRef(defaultIndexPath);
  const pendingPositionRef = useRef<ConsolePosition | null>(null);
  const prevEnabledRef = useRef(enabled);
  const prevAreaRef = useRef(area);
  const prevLocRef = useRef(pathname + search);

  useLayoutEffect(() => {
    const loc = pathname + search;
    const prevEnabled = prevEnabledRef.current;
    const prevArea = prevAreaRef.current;
    const prevLoc = prevLocRef.current;

    prevEnabledRef.current = enabled;
    prevAreaRef.current = area;
    prevLocRef.current = loc;

    if (!enabled) {
      pendingPositionRef.current = null;
      setPreviewPosition(null);
      setPosition("retracted");
      setSelectedRecord(null);
      return;
    }

    if (area !== "admin") {
      pendingPositionRef.current = null;
      setPreviewPosition(null);
      setPosition("retracted");
      if (prevArea === "admin") {
        setSelectedRecord(null);
      }
      return;
    }

    const detail = parseConsoleDetailRoute(pathname);
    if (!detail) {
      lastIndexPathRef.current = loc;
      setSelectedRecord(null);
    } else if (!selectedRecordRef.current || selectedRecordRef.current.route !== detail.route) {
      setSelectedRecord(detail);
    }

    if (pendingPositionRef.current !== null) {
      const requested = pendingPositionRef.current;
      pendingPositionRef.current = null;
      // A compact position without a record shows the records in view (#843).
      setPosition(requested);
      return;
    }

    const enteredConsole = !prevEnabled || prevArea !== "admin";
    const navigatedWhileRetracted = prevLoc !== loc && positionRef.current === "retracted";
    if (enteredConsole || navigatedWhileRetracted) {
      setPosition("half");
      return;
    }

    // A filter, a View Tab or a page number changes only the query, so the Console stays where it is.
    const samePage = prevLoc.split("?")[0] === pathname;
    if (isDetailOnlyPosition(positionRef.current) && !detail && !samePage) {
      setPosition("half");
    }
  }, [enabled, area, pathname, search]);

  const requestPosition = useCallback(
    (next: ConsolePosition) => {
      if (!enabled) return;
      // Every position is available. Without a record, a compact position lists the records in view (#843).
      const resolved: ConsolePosition = next;
      setPreviewPosition(null);
      if (resolved === "retracted") {
        pendingPositionRef.current = null;
        positionRef.current = "retracted";
        setPosition("retracted");
        return;
      }
      if (areaRef.current !== "admin") {
        pendingPositionRef.current = resolved;
        positionRef.current = resolved;
        setPosition(resolved);
        navigate(selectedRecordRef.current?.route ?? lastIndexPathRef.current);
        return;
      }
      positionRef.current = resolved;
      setPosition(resolved);
    },
    [enabled, navigate],
  );

  const selectRecord = useCallback((record: SelectedConsoleRecord | null) => {
    selectedRecordRef.current = record;
    setSelectedRecord(record);
  }, []);

  const showInView = useCallback(() => {
    if (!enabled) return;
    const target: ConsolePosition = isDetailOnlyPosition(positionRef.current) ? positionRef.current : "visor";
    selectedRecordRef.current = null;
    setSelectedRecord(null);
    positionRef.current = target;
    setPosition(target);
    // Leave a record page for the last list page, and keep the compact position there.
    if (areaRef.current !== "admin" || parseConsoleDetailRoute(pathnameRef.current)) {
      pendingPositionRef.current = target;
      navigate(lastIndexPathRef.current);
    }
  }, [enabled, navigate]);

  const updateSelectedRecordLabel = useCallback((route: string, label: string) => {
    const cleanRoute = route.length > 1 ? route.replace(/\/+$/, "") : route;
    const trimmed = label.trim();
    if (!trimmed) return;
    setSelectedRecord((prev) => {
      if (!prev || prev.route !== cleanRoute || prev.label === trimmed) return prev;
      const next = { ...prev, label: trimmed };
      selectedRecordRef.current = next;
      return next;
    });
  }, []);

  const openFromChart = useCallback(
    (record: SelectedConsoleRecord) => {
      if (!enabled) return;
      const targetPos: ConsolePosition =
        positionRef.current === "retracted" ? "visor" : positionRef.current;
      const willNavigate = areaRef.current !== "admin" || pathnameRef.current !== record.route;
      pendingPositionRef.current = willNavigate ? targetPos : null;
      selectedRecordRef.current = record;
      positionRef.current = targetPos;
      setSelectedRecord(record);
      setPosition(targetPos);
      if (willNavigate) {
        navigate(record.route);
      }
    },
    [enabled, navigate],
  );

  const retractAndClearSelection = useCallback(() => {
    pendingPositionRef.current = null;
    selectedRecordRef.current = null;
    positionRef.current = "retracted";
    setSelectedRecord(null);
    setPreviewPosition(null);
    setPosition("retracted");
    if (areaRef.current === "admin") {
      navigate("/");
    }
  }, [navigate]);

  const value = useMemo<ConsoleContextValue>(
    () => ({
      enabled,
      position,
      previewPosition,
      selectedRecord,
      hasSelectedRecord: selectedRecord !== null,
      // Every position is available, with or without a record (#843).
      canUseDetailPosition: enabled,
      requestPosition,
      setPreviewPosition,
      selectRecord,
      updateSelectedRecordLabel,
      openFromChart,
      retractAndClearSelection,
      showInView,
    }),
    [
      enabled,
      position,
      previewPosition,
      selectedRecord,
      requestPosition,
      selectRecord,
      updateSelectedRecordLabel,
      openFromChart,
      retractAndClearSelection,
      showInView,
    ],
  );

  return <ConsoleCtx value={value}>{children}</ConsoleCtx>;
}

/** Reads the Console state context inside AppLayout. */
export function useConsole(): ConsoleContextValue {
  const ctx = useContext(ConsoleCtx);
  if (!ctx) throw new Error("useConsole must be used inside ConsoleProvider.");
  return ctx;
}

/** Reads the Console state context when mounted inside AppLayout, or null outside it. */
export function useOptionalConsole(): ConsoleContextValue | null {
  return useContext(ConsoleCtx);
}

/** Reports whether the Console sheet currently covers part of the chart. */
export function useConsoleOpen(): boolean {
  const ctx = useContext(ConsoleCtx);
  return Boolean(ctx?.enabled && ctx.position !== "retracted");
}
