import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type Ref, type TextareaHTMLAttributes } from "react";
import type { RecordHit } from "../incidents/useRecordSearch";
import { bestMatches, type Match } from "../lib/bestMatch";
import { mentionAt } from "../lib/mentions";
import { RecordTile } from "./RecordIcon";
import { useLinkableRecords, type LinkableRecord } from "./useLinkableRecords";

const MAX_HITS = 8;

/**
 * A text box where a person types "@" and a name to link a person or a vessel. The text gets the
 * plain name. The list has people and vessels together, best match first. The parent keeps the linked record (`onMention`) and passes the linked names back.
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
  const query = typed?.query ?? "";
  const { records, problem, load } = useLinkableRecords();
  const options = useMemo(() => (records && query.trim() ? bestMatches(records, query, MAX_HITS) : []), [records, query]);
  const open = options.length > 0;
  const current = Math.min(active, options.length - 1);

  // The focus loads the names, so that they are here before the first "@".
  const naming = !!typed;
  useEffect(() => { if (naming) load(); }, [naming, load]);

  useLayoutEffect(() => {
    if (moveTo.current === null) return;
    box.current?.setSelectionRange(moveTo.current, moveTo.current);
    setCaret(moveTo.current);
    moveTo.current = null;
  }, [value]);

  function pick({ record }: Match<LinkableRecord>) {
    if (!typed || caret === null) return;
    const hit: RecordHit = { kind: record.kind, id: record.id, label: record.label, detail: detailOf(record) };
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
        onFocus={(e) => { load(); rest.onFocus?.(e); }}
        onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
        onBlur={(e) => { setCaret(null); rest.onBlur?.(e); }}
        onKeyDown={onKeyDown}
      />
      {open && (
        <ul id={`${id}-list`} role="listbox" aria-label="People and vessels" className="absolute z-30 mt-1 max-h-72 w-full max-w-md overflow-y-auto rounded-lg border border-tideline-line bg-white shadow-lg">
          {options.map((o, i) => (
            <li
              key={`${o.record.kind}-${o.record.id}`}
              id={`${id}-${i}`}
              role="option"
              aria-selected={i === current}
              // The text box keeps the focus, so that the person can go on typing.
              onMouseDown={(e) => e.preventDefault()}
              onMouseEnter={() => setActive(i)}
              onClick={() => pick(o)}
              className={`flex min-h-11 cursor-pointer items-center gap-3 px-3 py-1.5 text-sm ${i === current ? "bg-tideline-fog" : ""}`}
            >
              <RecordTile kind={o.record.kind} name={o.record.label} />
              <span className="min-w-0 flex-1">
                <span className="block break-words text-tideline-abyss"><Marked {...o} /></span>
                {detailOf(o.record) && <span className="block truncate text-xs text-tideline-slate">{detailOf(o.record)}</span>}
              </span>
              <span className="shrink-0 text-xs text-tideline-slate">{o.record.kind === "person" ? "Person" : "Vessel"}</span>
            </li>
          ))}
        </ul>
      )}
      {typed && (
        <p role="status" className={!records && query ? "mt-1 text-xs font-normal text-tideline-slate" : "sr-only"}>
          {records
            ? open && `${options.length} ${options.length === 1 ? "match" : "matches"}. Use the arrow keys and Enter.`
            : problem || "Loading the names…"}
        </p>
      )}
    </div>
  );
}

/** What the label does not tell already. */
function detailOf(r: LinkableRecord): string {
  return [...r.details.filter((d) => !r.label.includes(d)), r.removed && "Removed"].filter(Boolean).join(" · ");
}

/** The label with the letters that match in bold. */
function Marked({ record, ranges }: Match<LinkableRecord>) {
  let from = 0;
  return (
    <>
      {ranges.map(([start, end]) => {
        const before = record.label.slice(from, start);
        from = end;
        return <span key={start}>{before}<b className="font-semibold underline decoration-tideline-magenta decoration-2 underline-offset-2">{record.label.slice(start, end)}</b></span>;
      })}
      {record.label.slice(from)}
    </>
  );
}
