import { useEffect, useState } from "react";
import { Link } from "react-router";
import type { components } from "@harbor/core";
import { subjectRoute } from "../activity/SubjectPills";
import { api } from "../auth/csrf";
import { mentionTexts, splitMentions, type MentionPart } from "../lib/mentions";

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

/** Shows the linked names in a split text as links. */
export function MentionParts({ parts }: { parts: MentionPart<{ kind: "person" | "vessel" | "mooring" | "permit" | "application" | "invoice" | "area"; id?: string; link?: string }>[] }) {
  return parts.map((p, i) => {
    const to = p.record ? subjectRoute(p.record, "admin") : null;
    return to ? <Link key={i} to={to} className="font-medium underline underline-offset-2 hover:text-tideline-magenta-hover">{p.text}</Link> : p.text;
  });
}

/** A staff text with its "@" names as links. Use it only on pages for the harbormaster. */
export function MentionText({ text }: { text: string }) {
  const found = useRecordMentions(text);
  return <MentionParts parts={splitMentions(text, found)} />;
}
