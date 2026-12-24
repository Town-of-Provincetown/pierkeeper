/**
 * Names that a person links with "@" while they type. The text keeps the plain name, such as
 * "@Sea Breeze", so that search, emails and copies need no change. The linked records are stored
 * beside the text, and the page finds each name in the text again.
 */

/** The longest name to look for after "@". */
const MAX_QUERY = 40;
const MAX_WORDS = 4;

const isWord = (ch: string | undefined) => !!ch && /[\p{L}\p{N}_]/u.test(ch);

/** True when `text` holds "@label" at `at`, and the name ends there. */
function nameAt(text: string, at: number, label: string): boolean {
  return text.startsWith(label, at + 1) && !isWord(text[at + 1 + label.length]);
}

/** An "@" starts a name only at the start of a word, so an email address does not. */
function startsName(text: string, at: number): boolean {
  return text[at] === "@" && !isWord(text[at - 1]);
}

/** The name that a person types now: where its "@" is and the text after it. Null when none. */
export function mentionAt(text: string, caret: number, linked: string[] = []): { start: number; query: string } | null {
  for (let start = caret - 1; start >= 0 && caret - start - 1 <= MAX_QUERY; start--) {
    if (text[start] === "\n") return null;
    if (!startsName(text, start)) continue;
    const query = text.slice(start + 1, caret);
    if (/^\s/.test(query) || query.trim().split(/\s+/).length > MAX_WORDS) return null;
    // The text after a linked name is not a part of the name.
    if (linked.some((l) => l && caret > start + 1 + l.length && nameAt(text, start, l))) return null;
    return { start, query };
  }
  return null;
}

/** True when the text names this record with "@". */
export function mentions(text: string, label: string): boolean {
  if (!label) return false;
  for (let at = text.indexOf("@"); at >= 0; at = text.indexOf("@", at + 1)) {
    if (startsName(text, at) && nameAt(text, at, label)) return true;
  }
  return false;
}

export type MentionPart<T> = { text: string; record?: T };

/**
 * Splits a text into plain parts and the names of linked records. Two records with the same
 * name stay plain, because the text cannot tell which one it means.
 */
export function splitMentions<T extends { label?: string }>(text: string, records: readonly T[]): MentionPart<T>[] {
  const named = records
    .filter((r) => r.label && records.filter((o) => o.label === r.label).length === 1)
    .sort((a, b) => b.label!.length - a.label!.length);
  const parts: MentionPart<T>[] = [];
  let from = 0;
  for (let at = text.indexOf("@"); at >= 0; at = text.indexOf("@", at + 1)) {
    if (at < from || !startsName(text, at)) continue;
    const record = named.find((r) => nameAt(text, at, r.label!));
    if (!record) continue;
    if (at > from) parts.push({ text: text.slice(from, at) });
    from = at + 1 + record.label!.length;
    parts.push({ text: text.slice(at, from), record });
  }
  if (from < text.length) parts.push({ text: text.slice(from) });
  return parts;
}
