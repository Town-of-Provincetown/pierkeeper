import { useId, useState, type Ref, type TextareaHTMLAttributes } from "react";
import { SubjectPills } from "../activity/SubjectPills";
import { api } from "../auth/csrf";
import type { RecordHit } from "../incidents/useRecordSearch";
import { serverMessage } from "../lib/apiCall";
import { splitMentions } from "../lib/mentions";
import { MentionTextarea } from "./MentionTextarea";
import { useRecordMentions, type RecordMention } from "./MentionText";

/**
 * The text box for a text that only staff read. A person types "@" and a name to link a person or
 * a vessel, and the links show below the box. Show the saved text with `MentionText`. The form
 * saves only the text: the name and its record are kept once for the municipality.
 *
 * Do not use it for a text that a customer, another municipality or the public reads.
 */
export function StaffTextarea({ value, onValue, ref, ...rest }: Omit<TextareaHTMLAttributes<HTMLTextAreaElement>, "value" | "onChange"> & {
  value: string;
  onValue: (text: string) => void;
  ref?: Ref<HTMLTextAreaElement>;
}) {
  const hintId = useId();
  const [firstText] = useState(value);
  const saved = useRecordMentions(firstText);
  const [picked, setPicked] = useState<RecordMention[]>([]);
  const [used, setUsed] = useState(false);
  const [problem, setProblem] = useState("");

  const known = [...saved, ...picked.filter((p) => !saved.some((s) => s.name === p.name && s.id === p.id))];
  const linked = splitMentions(value, known).flatMap((p) => (p.record ? [{ ...p.record, label: p.record.name }] : []));

  async function pick(hit: RecordHit, text: string) {
    onValue(text);
    if (hit.kind !== "person" && hit.kind !== "vessel") return;
    const mention: RecordMention = { name: hit.label, kind: hit.kind, id: hit.id };
    setProblem("");
    const { error, response } = await api.POST("/admin/record-mentions", { body: mention });
    if (response.ok) setPicked((cur) => [...cur, mention]);
    else setProblem(`${hit.label} is not linked. ${serverMessage(error) ?? "Choose it from the list again."}`);
  }

  return (
    <div>
      <MentionTextarea
        {...rest}
        ref={ref}
        value={value}
        onValue={onValue}
        onMention={(hit, text) => void pick(hit, text)}
        linked={known.map((k) => k.name)}
        aria-describedby={[rest["aria-describedby"], used && hintId].filter(Boolean).join(" ") || undefined}
        onFocus={(e) => { setUsed(true); rest.onFocus?.(e); }}
      />
      {/* The hint stays after the first use, so that a button below the box does not move. */}
      {used && <p id={hintId} className="mt-1 text-xs font-normal text-tideline-slate">Type @ and a name to link a person or a vessel.</p>}
      {problem && <p role="alert" className="mt-1 text-xs font-normal text-red-600">{problem}</p>}
      <SubjectPills subjects={linked} className="mt-1.5" />
    </div>
  );
}
