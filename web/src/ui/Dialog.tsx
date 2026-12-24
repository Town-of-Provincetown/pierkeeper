import { useEffect, useId, useRef, type KeyboardEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Button } from "./Button";

/** Shared photo-dialog pattern: portal, contained focus, inert background and focus return. */
export function Dialog({ name, title, description, busy = false, wide = false, away = false, onClose, onKeyDown, children }: {
  name: string;
  title?: string;
  description?: string;
  busy?: boolean;
  wide?: boolean;
  /** Hides the dialog and gives the page back, while a person does a step on it. The dialog keeps its state. */
  away?: boolean;
  onClose: () => void;
  onKeyDown?: (event: KeyboardEvent<HTMLDivElement>) => void;
  children: ReactNode;
}) {
  const root = useRef<HTMLDivElement>(null);
  const dialog = useRef<HTMLDivElement>(null);
  const descriptionId = useId();
  useEffect(() => {
    if (away) return;
    const origin = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const siblings = Array.from(document.body.children).filter((node) => node !== root.current);
    const previous = siblings.map((node) => ({ node, inert: node.hasAttribute("inert"), hidden: node.getAttribute("aria-hidden") }));
    const overflow = document.body.style.overflow;
    const paddingRight = document.body.style.paddingRight;
    const scrollbar = document.documentElement.clientWidth > 0 ? window.innerWidth - document.documentElement.clientWidth : 0;
    if (scrollbar > 0) document.body.style.paddingRight = `${parseFloat(getComputedStyle(document.body).paddingRight) + scrollbar}px`;
    for (const { node } of previous) { node.setAttribute("inert", ""); node.setAttribute("aria-hidden", "true"); }
    document.body.style.overflow = "hidden";
    dialog.current?.querySelector<HTMLButtonElement>("button")?.focus();
    return () => {
      for (const { node, inert, hidden } of previous) {
        if (!inert) node.removeAttribute("inert");
        if (hidden === null) node.removeAttribute("aria-hidden"); else node.setAttribute("aria-hidden", hidden);
      }
      document.body.style.overflow = overflow;
      document.body.style.paddingRight = paddingRight;
      if (origin?.isConnected) origin.focus();
    };
  }, [away]);
  return createPortal(
    <div ref={root} data-dialog-root="true" hidden={away || undefined} className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/60 p-3 sm:p-6">
      <div ref={dialog} role="dialog" aria-modal="true" aria-label={name} aria-describedby={description ? descriptionId : undefined} aria-busy={busy || undefined} tabIndex={-1}
        className={`max-h-[calc(100dvh-2rem)] w-full ${wide ? "max-w-4xl" : "max-w-lg"} space-y-4 overflow-y-auto rounded-xl border border-slate-200 bg-white p-4 shadow-xl sm:p-6`}
        onKeyDown={(event) => {
          onKeyDown?.(event);
          if (event.defaultPrevented) return;
          if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); if (!busy) onClose(); }
          if (event.key !== "Tab") return;
          const controls = Array.from(dialog.current?.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], [tabindex="0"]') ?? []).filter((node) => node.tabIndex >= 0);
          const first = controls[0];
          const last = controls.at(-1);
          if (!first) { event.preventDefault(); dialog.current?.focus(); }
          else if (event.shiftKey && (document.activeElement === first || document.activeElement === dialog.current)) { event.preventDefault(); last?.focus(); }
          else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
        }}>
        <div className="flex items-center justify-between gap-4">
          {title && <h2 className="text-lg font-semibold text-slate-900">{title}</h2>}
          <Button type="button" variant="secondary" size="sm" disabled={busy} className="ml-auto min-h-10 shrink-0 disabled:opacity-50" onClick={onClose}>Close</Button>
        </div>
        {description && <p id={descriptionId} className="text-sm text-slate-600">{description}</p>}
        {children}
      </div>
    </div>, document.body,
  );
}
