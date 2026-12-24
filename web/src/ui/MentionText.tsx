import { useEffect, useState } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { subjectRoute } from "../activity/SubjectPills";
import { api } from "../auth/csrf";
import { mentionTexts, splitMentions, type MentionPart } from "../lib/mentions";
import { RecordIcon } from "./RecordIcon";

export type RecordMention = components["schemas"]["RecordMention"];

/** Finds the people and vessels that the "@" names in a staff text mean. */
export function useRecordMentions(text: string): RecordMention[] {
  const [found, setFound] = useState<RecordMention[]>([]);
  const key = JSON.stringify(mentionTexts(text));
  useEffect(() => {
    const texts = JSON.parse(key) as string[];
    if (texts.length === 0) {
      setFound((cur) => (cur.length ? [] : cur));
      return;
    }
    let active = true;
    // Without an answer the text stays plain. The names in it are still correct.
    void api.POST("/admin/record-mentions/find", { body: { texts } }).then(({ data }) => {
      if (active && data) setFound(data);
    });
    return () => { active = false; };
  }, [key]);
  return found;
}

/** Shows the linked names in a split text as links. An icon and a color tell a vessel from a person. */
export function MentionParts({ parts }: { parts: MentionPart<{ kind: "person" | "vessel" | "mooring" | "permit" | "application" | "invoice" | "area"; id?: string; link?: string }>[] }) {
  return parts.map((p, i) => {
    const to = p.record ? subjectRoute(p.record, "admin") : null;
    if (!to || !p.record) return p.text;
    return (
      <Link
        key={i}
        to={to}
        className={`rounded-sm box-decoration-clone px-1 py-0.5 font-medium text-tideline-abyss underline decoration-tideline-slate/50 underline-offset-2 hover:decoration-tideline-magenta ${p.record.kind === "vessel" ? "bg-tideline-shoal" : "bg-tideline-fog"}`}
      >
        {(p.record.kind === "vessel" || p.record.kind === "person") && <RecordIcon kind={p.record.kind} className="mr-1 inline h-3.5 w-3.5 align-[-0.15em]" />}
        {p.text}
      </Link>
    );
  });
}

/** A staff text with its "@" names as links. Use it only on pages for the harbormaster. */
export function MentionText({ text }: { text: string }) {
  const found = useRecordMentions(text);
  return <MentionParts parts={splitMentions(text, found)} />;
}
