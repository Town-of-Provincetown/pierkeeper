import { useCallback, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from "react";
import { Link, useLocation } from "react-router";
import { useAuth } from "../auth/AuthProvider";
import { api } from "../auth/csrf";
import { serverMessage } from "../lib/apiCall";
import { useAutosave } from "../lib/useAutosave";
import { isActive, menuDestination, ADMIN_GROUPS, COMPLIANCE_GROUP, PLATFORM_GROUP, TRACKER_GROUP, type AdminNavGroup, type AdminSection, type NavItem } from "./navLinks";
import { AdminSectionHeading, AdminSectionIcon, adminSectionDescription } from "./AdminSection";
import { knownMenuEntry, moveMenuLink, moveMenuSection, normalizeMenuEntry, originalSection, readMenuLayout, SECTION_MARKERS, writeMenuLayout, type MenuSection } from "./adminMenuLayout";
import { CountBadge } from "./CountBadge";
import { Button } from "../ui/Button";
import { SaveStatus } from "../ui/SaveStatus";

type DragSource = { kind: "section"; id: AdminSection } | { kind: "link"; id: string };
const sourceKey = (source: DragSource) => source.kind === "section" ? SECTION_MARKERS[source.id] : source.id;

export function AdminMenu({ groups, openCount, inboxCount, actionCount = 0, municipality, loading = false }: {
  groups: AdminNavGroup[]; openCount: number; inboxCount: number; actionCount?: number; municipality?: string; loading?: boolean;
}) {
  const { me, refresh } = useAuth();
  const { pathname, search } = useLocation();
  const saved = Array.from(new Set((me?.adminNavigationOrder ?? []).map(normalizeMenuEntry))).filter(knownMenuEntry);
  const [draft, setDraft] = useState<string[] | null>(null);
  const draftRef = useRef<string[] | null>(null);
  const savedRef = useRef<string[]>(saved);
  savedRef.current = saved;
  const loadingRef = useRef(loading);
  loadingRef.current = loading;
  const [dragging, setDragging] = useState<string | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const drag = useRef<{ source: DragSource; original: string[] } | null>(null);
  const pointer = useRef<{ x: number; y: number } | null>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const arrangeButton = useRef<HTMLButtonElement>(null);
  const wasEditing = useRef(false);
  const focusAfterMove = useRef<string | null>(null);

  const layoutGroups = [
    ...ADMIN_GROUPS.map((group) => ({
      ...group,
      links: group.heading === "Manifest" ? [...groups.flatMap((g) => g.links.filter((link) => link.menuKey)), ...group.links] : group.links,
    })),
    PLATFORM_GROUP,
    COMPLIANCE_GROUP,
    TRACKER_GROUP,
  ];
  const layoutGroupsRef = useRef(layoutGroups);
  layoutGroupsRef.current = layoutGroups;
  const municipalityRef = useRef(municipality);
  municipalityRef.current = municipality;

  const order = draft ?? saved;
  const layout = readMenuLayout(order, layoutGroups, municipality);
  const editing = draft !== null;
  const allowed = new Map(groups.flatMap((group) => group.links.map((link) => [menuDestination(link), link] as const)));
  const visibleGroups = layout.map((group) => ({
    heading: group.heading,
    links: group.destinations.flatMap((destination) => allowed.has(destination) ? [allowed.get(destination)!] : []),
  })).filter((group) => group.links.length > 0 || groups.some((original) => original.heading === group.heading));
  const mixed = layout.some((group) => group.destinations.some((destination) => originalSection(destination) !== group.heading));

  const saveOrder = useCallback(async () => {
    const current = draftRef.current;
    if (current === null) return { ok: true };
    if (loadingRef.current) return { ok: false, error: "Could not refresh the location links." };
    const nextLayout = readMenuLayout(current, layoutGroupsRef.current, municipalityRef.current);
    const bodyOrder = current.length === 0 ? [] : writeMenuLayout(nextLayout);
    if (JSON.stringify(bodyOrder) === JSON.stringify(savedRef.current)) return { ok: true };
    const res = await api.PUT("/admin/navigation", { body: { order: bodyOrder } });
    if (!res.response.ok) {
      return { ok: false, error: serverMessage(res.error) ?? "Could not save the menu order." };
    }
    savedRef.current = bodyOrder;
    await refresh();
    setAnnouncement("Menu order saved.");
    return { ok: true };
  }, [refresh]);

  const autosave = useAutosave({
    save: saveOrder,
  });

  useEffect(() => {
    if (wasEditing.current && !editing) arrangeButton.current?.focus({ preventScroll: true });
    wasEditing.current = editing;
  }, [editing]);

  // A link can change section parents. Restore keyboard focus without scrolling the page.
  useLayoutEffect(() => {
    const key = focusAfterMove.current;
    if (!key || !listRef.current) return;
    const button = Array.from(listRef.current.querySelectorAll<HTMLButtonElement>("[data-menu-handle]"))
      .find((element) => element.dataset.menuHandle === key);
    button?.focus({ preventScroll: true });
    if (button) {
      const bounds = listRef.current.getBoundingClientRect();
      const row = button.getBoundingClientRect();
      if (row.top < bounds.top) listRef.current.scrollTop -= bounds.top - row.top;
      if (row.bottom > bounds.bottom) listRef.current.scrollTop += row.bottom - bounds.bottom;
    }
    focusAfterMove.current = null;
  }, [order]);

  function update(next: MenuSection[], message: string, saveNow = false) {
    const currentOrder = draftRef.current ?? savedRef.current;
    const currentLayout = readMenuLayout(currentOrder, layoutGroupsRef.current, municipalityRef.current);
    const entries = writeMenuLayout(next);
    if (JSON.stringify(entries) === JSON.stringify(writeMenuLayout(currentLayout))) return;
    draftRef.current = entries;
    setDraft(entries);
    setAnnouncement(message);
    if (saveNow) void autosave.saveNow();
  }

  function dropAt(x: number, y: number) {
    const source = drag.current?.source;
    if (!source) return;
    const currentOrder = draftRef.current ?? savedRef.current;
    const currentLayout = readMenuLayout(currentOrder, layoutGroupsRef.current, municipalityRef.current);
    const element = document.elementFromPoint(x, y);
    const sectionElement = element?.closest<HTMLElement>("[data-menu-section]");
    const heading = sectionElement?.dataset.menuSection as AdminSection | undefined;
    if (!heading) return;
    if (source.kind === "section") {
      update(moveMenuSection(currentLayout, source.id, heading), `${source.id} section moved.`);
    } else {
      const destination = element?.closest<HTMLElement>("[data-menu-destination]")?.dataset.menuDestination;
      if (destination === source.id) return;
      const target = currentLayout.find((group) => group.heading === heading)!;
      const index = destination ? target.destinations.indexOf(destination) : 0;
      update(moveMenuLink(currentLayout, source.id, heading, index), `${allowed.get(source.id)?.label} moved to ${heading}.`);
    }
  }

  // Capture on the scroll area, which stays mounted when a link changes section parents.
  function startDrag(event: PointerEvent<HTMLButtonElement>, source: DragSource) {
    if (event.button !== 0 || loading) return;
    event.preventDefault();
    event.currentTarget.focus({ preventScroll: true });
    listRef.current?.setPointerCapture?.(event.pointerId);
    pointer.current = { x: event.clientX, y: event.clientY };
    drag.current = { source, original: [...(draftRef.current ?? order)] };
    setDragging(sourceKey(source));
  }

  useEffect(() => {
    if (!dragging) return;
    let frame = 0;
    const tick = () => {
      const point = pointer.current;
      const scroll = listRef.current;
      if (point && scroll && drag.current) {
        const bounds = scroll.getBoundingClientRect();
        if (point.y > bounds.bottom - 48) scroll.scrollBy(0, 8);
        if (point.y < bounds.top + 48) scroll.scrollBy(0, -8);
        dropAt(point.x, point.y);
      }
      frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
  }, [dragging, order, groups]);

  function keyboardMove(event: KeyboardEvent<HTMLButtonElement>, source: DragSource) {
    if (!["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) return;
    event.preventDefault();
    focusAfterMove.current = sourceKey(source);
    if (source.kind === "section") {
      const from = visibleGroups.findIndex((group) => group.heading === source.id);
      const index = { ArrowUp: from - 1, ArrowDown: from + 1, Home: 0, End: visibleGroups.length - 1 }[event.key]!;
      const target = visibleGroups[index];
      if (target) update(moveMenuSection(layout, source.id, target.heading), `${source.id} section moved.`, true);
      return;
    }
    const groupIndex = visibleGroups.findIndex((group) => group.links.some((link) => menuDestination(link) === source.id));
    const group = visibleGroups[groupIndex];
    const index = group.links.findIndex((link) => menuDestination(link) === source.id);
    let heading = group.heading;
    let position = 0;
    if (event.key === "Home") {
      heading = visibleGroups[0].heading;
    } else if (event.key === "End") {
      heading = visibleGroups[visibleGroups.length - 1].heading;
      position = layout.find((entry) => entry.heading === heading)!.destinations.length;
    } else {
      const target = group.links[index + (event.key === "ArrowUp" ? -1 : 1)];
      if (target) {
        position = layout.find((entry) => entry.heading === heading)!.destinations.indexOf(menuDestination(target));
      } else {
        const next = visibleGroups[groupIndex + (event.key === "ArrowUp" ? -1 : 1)];
        if (!next) return;
        heading = next.heading;
        position = event.key === "ArrowUp" ? layout.find((entry) => entry.heading === heading)!.destinations.length : 0;
      }
    }
    update(moveMenuLink(layout, source.id, heading, position), `${allowed.get(source.id)?.label} moved to ${heading}.`, true);
  }

  async function handleDone() {
    if (await autosave.flush()) {
      draftRef.current = null;
      setDraft(null);
      setAnnouncement("");
      autosave.reset();
    }
  }

  const handle = (source: DragSource, label: string, section: AdminSection) =>
    <button type="button" aria-label={`Move ${label}`} data-menu-handle={sourceKey(source)}
      aria-describedby={`admin-menu-help ${adminSectionDescription(section)}`} disabled={loading}
      className="flex h-10 w-8 shrink-0 touch-none cursor-grab items-center justify-center rounded-sm text-tideline-muted hover:bg-tideline-fog hover:text-tideline-abyss focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-tideline-magenta active:cursor-grabbing"
      onPointerDown={(event) => startDrag(event, source)} onKeyDown={(event) => keyboardMove(event, source)}>
      <svg width="16" height="20" viewBox="0 0 16 20" fill="currentColor" aria-hidden="true">
        {[5, 10, 15].flatMap((y) => [5, 11].map((x) => <circle key={`${x}-${y}`} cx={x} cy={y} r="1.5" />))}
      </svg>
    </button>;

  const item = (link: NavItem) => {
    const active = isActive(link, pathname, search);
    const original = originalSection(menuDestination(link))!;
    const content = <>
      <span className="flex min-w-0 items-center gap-2">
        {(editing || mixed) && <AdminSectionIcon section={original} />}<span>{link.label}</span>
      </span>
      {link.badge === "open" && <CountBadge count={openCount} label="applications awaiting review" />}
      {link.badge === "action" && <CountBadge count={actionCount} label="items needing your action" />}
      {link.badge === "inbox" && <CountBadge count={inboxCount} label="unread conversations" />}
    </>;
    const appearance = `flex min-w-0 flex-1 items-center justify-between gap-2 rounded-lg px-3 py-1.5 text-sm transition-colors ${
      active
        ? "bg-tideline-fog font-semibold text-tideline-abyss ring-1 ring-inset ring-tideline-line"
        : "text-tideline-slate hover:bg-tideline-fog/70 hover:text-tideline-abyss"
    }`;
    if (!editing) return <Link key={menuDestination(link)} to={link.to} aria-current={active ? "page" : undefined}
      aria-describedby={mixed ? adminSectionDescription(original) : undefined} className={appearance}>{content}</Link>;
    return <div key={menuDestination(link)} data-menu-destination={menuDestination(link)}
      className={`flex items-center rounded-lg ${dragging === menuDestination(link) ? "bg-tideline-shoal/60 ring-2 ring-inset ring-tideline-magenta" : ""}`}>
      {handle({ kind: "link", id: menuDestination(link) }, link.label, original)}<span className={appearance}>{content}</span>
    </div>;
  };

  return <div className="flex h-full min-h-0 flex-col">
    <div ref={listRef} className="min-h-0 flex-1 overflow-y-auto"
      onPointerMove={(event) => { if (drag.current) pointer.current = { x: event.clientX, y: event.clientY }; }}
      onPointerUp={(event) => {
        const activeDrag = drag.current;
        dropAt(event.clientX, event.clientY);
        drag.current = null;
        setDragging(null);
        if (activeDrag && draftRef.current && JSON.stringify(draftRef.current) !== JSON.stringify(activeDrag.original)) {
          void autosave.saveNow();
        }
      }}
      onPointerCancel={() => {
        if (drag.current) {
          draftRef.current = drag.current.original;
          setDraft(drag.current.original);
        }
        drag.current = null;
        setDragging(null);
      }}>
      <div role="status" aria-live="polite" className="sr-only">{announcement}</div>
      {(["Helm Station", "Manifest", "Engine Room", "Platform", "Compliance", "Tracker"] as const).map((section) =>
        <span key={section} id={adminSectionDescription(section)} className="sr-only">{section} section</span>)}
      {visibleGroups.map((group, index) => <section key={group.heading} data-menu-section={group.heading} aria-label={group.heading}
        className={`mb-6 rounded-lg ${dragging === SECTION_MARKERS[group.heading] ? "bg-tideline-shoal/40 ring-2 ring-inset ring-tideline-magenta" : ""} ${(group.heading === "Platform" || group.heading === "Compliance" || group.heading === "Tracker") && index > 0 ? "border-t border-tideline-line pt-4" : ""}`}>
        <div className="mb-2 flex items-center">
          {editing && handle({ kind: "section", id: group.heading }, `${group.heading} section`, group.heading)}
          <AdminSectionHeading section={group.heading} />
        </div>
        <div className="space-y-0.5">{group.links.map(item)}</div>
        {group.links.length === 0 && <p className="px-3 py-2 text-xs text-tideline-muted">{editing ? "Drop links here." : "No menu items."}</p>}
      </section>)}
    </div>
    <footer className="shrink-0 border-t border-tideline-line pt-3">
      {editing ? <>
        <p id="admin-menu-help" className="mb-2 text-xs text-tideline-slate">Drag headings to move sections. Drag links between sections. Arrow keys also move items.</p>
        <form onSubmit={(event) => { event.preventDefault(); void handleDone(); }} className="flex flex-wrap items-center gap-2">
          <Button type="button" size="sm" onClick={() => void handleDone()} className="bg-tideline-magenta! px-2 py-1 text-xs text-white hover:bg-tideline-magenta-hover!">Done</Button>
          <button
            type="button"
            disabled={loading || order.length === 0}
            onClick={() => {
              draftRef.current = [];
              setDraft([]);
              setAnnouncement("Default menu order restored.");
              void autosave.saveNow();
            }}
            className="rounded-sm px-2 py-1 text-xs text-tideline-slate underline hover:text-tideline-abyss disabled:opacity-50"
          >
            Restore default
          </button>
          <SaveStatus status={autosave.status} error={autosave.error} onRetry={() => void autosave.retry()} />
        </form>
      </> : <button ref={arrangeButton} type="button" disabled={loading} onClick={() => {
        const next = [...saved];
        draftRef.current = next;
        setDraft(next);
        setAnnouncement("");
        autosave.reset();
      }}
        className="rounded-sm px-3 py-1 text-xs text-tideline-muted hover:bg-tideline-fog hover:text-tideline-abyss">Arrange menu</button>}
    </footer>
  </div>;
}
