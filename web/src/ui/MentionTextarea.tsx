import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type Ref, type TextareaHTMLAttributes } from "react";
import { UNNAMED_VESSEL, useRecordSearch, type RecordHit } from "../incidents/useRecordSearch";
import { mentionAt } from "../lib/mentions";

const MAX_HITS = 8;

/**
 * A text box where a person types "@" and a name to link a person or a vessel. The text gets the
 * plain name. The parent keeps the linked record (`onMention`) and passes the linked names back.
 */
export function MentionTextarea({ value, onValue, onMention, linked, ref, ...rest }: Omit<TextareaHTMLAttributes<HTMLTextAreaElement>, "value" | "onChange"> & {
  value: string;
  onValue: (text: string) => void;
  /** `text` is the text with the name in it. */
  onMention: (hit: RecordHit, text: string) => void;
  linked: string[];
  ref?: Ref<HTMLTextAreaElement>;
}) {
  const id = useId();
  const box = useRef<HTMLTextAreaElement | null>(null);
  const [caret, setCaret] = useState<number | null>(null);
  const [closedAt, setClosedAt] = useState<number | null>(null);
  const [active, setActive] = useState(0);
  const moveTo = useRef<number | null>(null);

  const found = caret === null ? null : mentionAt(value, caret, linked);
  const typed = found && found.start !== closedAt ? found : null;
  const { hits, problem } = useRecordSearch(typed?.query ?? "");
  const options = typed?.query.trim()
    ? (hits ?? []).filter((h) => (h.kind === "person" || h.kind === "vessel") && h.label && h.label !== UNNAMED_VESSEL).slice(0, MAX_HITS)
    : [];
  const open = options.length > 0;
  const current = Math.min(active, options.length - 1);

  useLayoutEffect(() => {
    if (moveTo.current === null) return;
    box.current?.setSelectionRange(moveTo.current, moveTo.current);
    setCaret(moveTo.current);
    moveTo.current = null;
  }, [value]);

  function pick(hit: RecordHit) {
    if (!typed || caret === null) return;
    const after = value.slice(caret);
    const name = `@${hit.label}`;
    const text = `${value.slice(0, typed.start)}${name}${/^\s/.test(after) ? "" : " "}${after}`;
    moveTo.current = typed.start + name.length + 1;
    setActive(0);
    box.current?.focus();
    onMention(hit, text);
  }

  function onKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    rest.onKeyDown?.(e);
    if (!open || e.nativeEvent.isComposing) return;
    if (e.key === "ArrowDown") setActive((current + 1) % options.length);
    else if (e.key === "ArrowUp") setActive((current + options.length - 1) % options.length);
    else if (e.key === "Enter" || e.key === "Tab") pick(options[current]);
    else if (e.key === "Escape") setClosedAt(typed!.start);
    else return;
    e.preventDefault();
    e.stopPropagation();
  }

  return (
    <div className="relative">
      <textarea
        {...rest}
        ref={(el) => {
          box.current = el;
          if (typeof ref === "function") ref(el);
          else if (ref) ref.current = el;
        }}
        value={value}
        aria-autocomplete="list"
        aria-controls={open ? `${id}-list` : undefined}
        aria-activedescendant={open ? `${id}-${current}` : undefined}
        onChange={(e) => {
          const at = e.target.selectionStart;
          setCaret(at);
          setActive(0);
          if (mentionAt(e.target.value, at, linked)?.start !== closedAt) setClosedAt(null);
          onValue(e.target.value);
        }}
        onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
        onBlur={(e) => { setCaret(null); rest.onBlur?.(e); }}
        onKeyDown={onKeyDown}
      />
      {open && (
        <ul id={`${id}-list`} role="listbox" aria-label="People and vessels" className="absolute z-30 mt-1 max-h-72 w-full max-w-md overflow-y-auto rounded-lg border border-tideline-line bg-white shadow-lg">
          {options.map((h, i) => (
            <li
              key={`${h.kind}-${h.id}`}
              id={`${id}-${i}`}
              role="option"
              aria-selected={i === current}
              // The text box keeps the focus, so that the person can go on typing.
              onMouseDown={(e) => e.preventDefault()}
              onMouseEnter={() => setActive(i)}
              onClick={() => pick(h)}
              className={`flex min-h-11 cursor-pointer flex-wrap items-baseline gap-x-2 px-3 py-2.5 text-sm ${i === current ? "bg-tideline-fog" : ""}`}
            >
              <span className="font-medium text-tideline-abyss">{h.label}</span>
              <span className="text-xs text-tideline-slate">{[h.kind === "person" ? "Person" : "Vessel", h.detail].filter(Boolean).join(" · ")}</span>
            </li>
          ))}
        </ul>
      )}
      {typed && (
        <p role="status" className="sr-only">
          {problem || (open ? `${options.length} matches. Use the arrow keys and Enter.` : "")}
        </p>
      )}
    </div>
  );
}
