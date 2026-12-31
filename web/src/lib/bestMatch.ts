/**
 * Finds the records that a person means while they type, best match first. It works on a list in
 * the browser, so an answer needs no request. It accepts a word in any order, a start of a word,
 * a missing space or accent, and a small typing error.
 */
export type Matchable = { label: string; details: readonly string[]; removed?: boolean };
type Range = [from: number, to: number];
export type Match<T> = { record: T; /** The parts of the label that match, in order. */ ranges: Range[] };

type Word = { text: string; at: number };
type Text = { words: Word[]; joined: string; /** The place in the label of each character of `joined`. */ places: number[]; folded: string };
export type Prepared<T> = { record: T; label: Text; details: Text[] };

/** Lower case with no accents. Each character keeps its place. */
const fold = (s: string) => s.split("").map((c) => c.normalize("NFD")[0].toLowerCase()[0]).join("");

function textOf(s: string): Text {
  const folded = fold(s);
  const words = [...folded.matchAll(/[\p{L}\p{N}]+/gu)].map((m) => ({ text: m[0], at: m.index }));
  return { folded, words, joined: words.map((w) => w.text).join(""), places: words.flatMap((w) => Array.from(w.text.split(""), (_, i) => w.at + i)) };
}

/** Does the slow work one time for a list, not at each key. */
export function prepare<T extends Matchable>(records: readonly T[]): Prepared<T>[] {
  return records.map((record) => ({ record, label: textOf(record.label), details: record.details.map(textOf) }));
}

/** How many typing errors a word can have. A number must be correct, and a short word too. */
function errorsAllowed(token: string): number {
  if (/\p{N}/u.test(token) || token.length < 4) return 0;
  return token.length < 7 ? 1 : 2;
}

/**
 * The fewest typing errors between `token` and a start of `word`: a wrong, missing or extra
 * letter, or two letters that changed places. `length` is the length of that start.
 */
export function typingErrors(token: string, word: string, max: number): { errors: number; length: number } | null {
  if (word.length < token.length - max) return null;
  const w = word.slice(0, token.length + max);
  let before: number[] = [];
  let last = Array.from({ length: w.length + 1 }, (_, j) => j);
  for (let i = 1; i <= token.length; i++) {
    const row = [i];
    for (let j = 1; j <= w.length; j++) {
      const same = token[i - 1] === w[j - 1];
      row[j] = Math.min(last[j] + 1, row[j - 1] + 1, last[j - 1] + (same ? 0 : 1));
      if (i > 1 && j > 1 && token[i - 1] === w[j - 2] && token[i - 2] === w[j - 1]) row[j] = Math.min(row[j], before[j - 2] + 1);
    }
    if (Math.min(...row) > max) return null;
    [before, last] = [last, row];
  }
  const errors = Math.min(...last);
  return errors <= max ? { errors, length: last.lastIndexOf(errors) } : null;
}

type Hit = { score: number; range: Range };

function wordHit(token: string, text: Text, errors: number): Hit | null {
  let best: Hit | null = null;
  const keep = (score: number, from: number, length: number) => {
    if (!best || score > best.score) best = { score, range: [from, from + length] };
  };
  for (const { text: word, at } of text.words) {
    const inside = word.indexOf(token);
    if (word === token) keep(100, at, token.length);
    else if (inside === 0) keep(90 - Math.min(10, word.length - token.length), at, token.length);
    else if (inside > 0 && token.length > 2) keep(60, at + inside, token.length);
    else if (errors > 0) {
      const near = typingErrors(token, word, errors);
      if (near) keep(50 - 10 * near.errors, at, near.length);
    }
  }
  return best;
}

/** A match in a detail, such as the owner, is worth less than one in the name. */
const DETAIL = 0.6;

function score<T extends Matchable>(p: Prepared<T>, query: Text, typing: boolean): { score: number; ranges: Range[] } | null {
  let sum = 0;
  let ranges: Range[] = [];
  let all = true;
  for (const { text: token } of query.words) {
    const inLabel = wordHit(token, p.label, typing ? errorsAllowed(token) : 0);
    const inDetails = Math.max(0, ...p.details.map((d) => wordHit(token, d, 0)?.score ?? 0)) * DETAIL;
    if (!inLabel && !inDetails) { all = false; break; }
    if (inLabel) ranges.push(inLabel.range);
    sum += Math.max(inLabel?.score ?? 0, inDetails);
  }
  let total = all ? sum / query.words.length : 0;
  if (!all) ranges = [];

  // "seabreeze" for "Sea Breeze", "ms 1234" for "MS1234", "obrien" for "O'Brien".
  if (query.joined.length > 3) {
    const at = p.label.joined.indexOf(query.joined);
    if (at >= 0) {
      const joined = at === 0 ? 85 : 55;
      if (joined > total) {
        total = joined;
        ranges = [[p.label.places[at], p.label.places[at + query.joined.length - 1] + 1]];
      }
    } else if (p.details.some((d) => d.joined.includes(query.joined))) total = Math.max(total, 80 * DETAIL);
  }
  if (total === 0) return null;

  if (p.label.folded === query.folded.trim()) total += 20;
  else if (p.label.folded.startsWith(query.folded.trim())) total += 10;
  if (p.record.removed) total -= 15;
  return { score: total, ranges: merge(ranges) };
}

function merge(ranges: Range[]): Range[] {
  const out: Range[] = [];
  for (const [from, to] of [...ranges].sort((a, b) => a[0] - b[0])) {
    const last = out.at(-1);
    if (last && from <= last[1]) last[1] = Math.max(last[1], to);
    else out.push([from, to]);
  }
  return out;
}

/** The best matches, of all kinds together. A name with a typing error comes after the exact ones. */
export function bestMatches<T extends Matchable>(list: readonly Prepared<T>[], typed: string, max: number): Match<T>[] {
  const query = textOf(typed);
  if (query.words.length === 0) return [];
  const find = (typing: boolean) => list.flatMap((p) => {
    const s = score(p, query, typing);
    return s ? [{ record: p.record, ...s }] : [];
  });
  let found = find(false);
  // The slower look for typing errors runs only when there is room for more.
  if (found.length < max && query.words.some((w) => errorsAllowed(w.text) > 0)) found = find(true);
  return found
    .sort((a, b) => b.score - a.score || a.record.label.length - b.record.label.length || a.record.label.localeCompare(b.record.label))
    .slice(0, max)
    .map(({ record, ranges }) => ({ record, ranges }));
}
