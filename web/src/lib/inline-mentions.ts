import type { ContextRef } from "./links";

type MentionAttrs = { attrs?: Record<string, string> };

/** Room addresses are selected in a draft and delivered as part of its plain text. */
export function isRoomAddress(ref: MentionAttrs): boolean {
  return ref.attrs?.room_address === "true";
}

function anchor(ref: MentionAttrs) {
  const label = ref.attrs?.inline_label;
  const at = ref.attrs?.inline_start;
  if (!label?.startsWith("@") || label.length < 2 || !at || !/^\d+$/.test(at)) return;
  const start = Number(at);
  if (Number.isSafeInteger(start)) return { label, start, end: start + label.length };
}

export function isInlineMention(ref: MentionAttrs): boolean {
  return !!anchor(ref);
}

export function inlineMentionAt(ref: MentionAttrs, text: string): boolean {
  const a = anchor(ref);
  return Boolean(a && text.slice(a.start, a.end) === a.label);
}

/** All intact inline mentions with valid UTF-16 ranges in `text`. */
export function inlineMentionRanges<T extends MentionAttrs>(refs: readonly T[], text: string, offset = 0) {
  const ranges = refs.flatMap((ref) => {
    const a = anchor(ref);
    if (!a) return [];
    const start = a.start - offset;
    const end = a.end - offset;
    return start >= 0 && text.slice(start, end) === a.label ? [{ start, end, ref }] : [];
  }).sort((a, b) => a.start - b.start);
  let end = 0;
  return ranges.filter((range) => {
    if (range.start < end) return false;
    end = range.end;
    return true;
  });
}

/** Delete structured references as a unit. Room addresses keep ordinary character-by-character editing. */
export function deleteInlineMentionOnKey(
  refs: readonly MentionAttrs[],
  text: string,
  selStart: number,
  selEnd: number,
  key: "Backspace" | "Delete",
): { text: string; caret: number } | null {
  if (selStart !== selEnd) return null;
  const ranges = inlineMentionRanges(refs.filter((ref) => !isRoomAddress(ref)), text);
  if (!ranges.length) return null;
  const pos = selStart;
  const hit = key === "Backspace"
    ? ranges.find((r) => (pos > r.start && pos <= r.end) || (pos === r.end + 1 && text[r.end] === " "))
    : ranges.find((r) => pos >= r.start && pos < r.end);
  if (!hit) return null;
  const consumeTrailingSpace =
    (key === "Backspace" && pos === hit.end + 1 && text[hit.end] === " ") ||
    (text[hit.end] === " " && (hit.start === 0 || text[hit.start - 1] === " "));
  const delEnd = consumeTrailingSpace ? hit.end + 1 : hit.end;
  return { text: text.slice(0, hit.start) + text.slice(delEnd), caret: hit.start };
}

// A hub page path, resolved against the current BASE by linkHref and clickLink.
const TASK_PATH = "/todos/";
export const taskMentionURL = (id: string) => TASK_PATH + encodeURIComponent(id);

/** A picked task or session links to its own address. Never infer a target from the visible label. */
export function linkedMentionRanges(refs: readonly (MentionAttrs & { url?: string })[], text: string, offset = 0) {
  return inlineMentionRanges(refs, text, offset).flatMap(({ start, end, ref }) => {
    const { url } = ref;
    if (!url) return [];
    const task = url.startsWith(TASK_PATH);
    return task || url.startsWith("persona://session/") ? [{ start, end, url, task }] : [];
  });
}

export function inlineMention(ref: ContextRef, label: string, start: number): ContextRef {
  return { ...ref, attrs: { ...ref.attrs, inline_label: label, inline_start: String(start) } };
}

export function shiftInlineMentions(refs: ContextRef[], offset: number): ContextRef[] {
  if (!offset) return refs;
  return refs.flatMap((r) => {
    const a = anchor(r);
    return !a ? [r] : a.start + offset < 0 ? [] : [inlineMention(r, a.label, a.start + offset)];
  });
}

/** Only intact selections travel. Use browser UTF-16 offsets, like textarea.selectionStart. */
export function messageMentionRefs(refs: ContextRef[], draft: string, offset = 0): ContextRef[] {
  const outgoing = refs.filter((r) => !isRoomAddress(r));
  const attached = outgoing.filter((r) => !isInlineMention(r));
  const inline = outgoing.filter((r) => inlineMentionAt(r, draft))
    .sort((a, b) => anchor(a)!.start - anchor(b)!.start);
  return [...attached, ...shiftInlineMentions(inline, offset)];
}

/** Keep only unchanged mentions before or after a single text edit. The post-edit caret disambiguates edits to
 * repeated visible labels. Programmatic changes without a caret use their common prefix and suffix. */
export function editInlineMentions(refs: ContextRef[], before: string, after: string, caret?: number): ContextRef[] {
  if (!refs.some(isInlineMention) || before === after) return refs;
  const tail = caret === undefined ? null : after.slice(caret);
  let oldEnd = before.length;
  let newEnd = after.length;
  if (tail !== null && before.endsWith(tail)) {
    oldEnd -= tail.length;
    newEnd -= tail.length;
  }
  let start = 0;
  while (start < oldEnd && start < newEnd && before[start] === after[start]) start++;
  if (tail === null || !before.endsWith(tail)) {
    while (oldEnd > start && newEnd > start && before[oldEnd - 1] === after[newEnd - 1]) {
      oldEnd--;
      newEnd--;
    }
  }
  return refs.flatMap((r) => {
    const a = anchor(r);
    if (!a) return [r];
    if (!inlineMentionAt(r, before)) return [];
    if (a.end <= start) return [r];
    if (a.start < oldEnd) return [];
    const next = newEnd === oldEnd ? r : inlineMention(r, a.label, a.start + newEnd - oldEnd);
    return inlineMentionAt(next, after) ? [next] : [];
  });
}

export interface AddressMatchable {
  name: string;
  detail: string;
  group: string;
  insert: string;
}

/** Filter and rank room addresses by name prefix, name/insert substring, then detail, keeping groups contiguous. */
export function matchAddresses<T extends AddressMatchable>(rows: readonly T[], query: string): T[] {
  const raw = query.toLowerCase();
  const term = raw.trimStart();
  if (!term) return [...rows];
  const score = (row: T): number => {
    const name = row.name.toLowerCase();
    const insert = row.insert.slice(1).trimEnd().toLowerCase();
    if (raw !== term && insert.startsWith(raw)) return 0;
    if (name.startsWith(term)) return 1;
    if (insert.startsWith(term)) return 2;
    if (name.includes(term) || insert.includes(raw) || insert.includes(term)) return 3;
    if (row.detail.toLowerCase().includes(term)) return 4;
    return -1;
  };
  const groups = new Map<string, { best: number; order: number; items: { row: T; rank: number; order: number }[] }>();
  rows.forEach((row, order) => {
    const rank = score(row);
    if (rank < 0) return;
    let bucket = groups.get(row.group);
    if (!bucket) groups.set(row.group, bucket = { best: rank, order, items: [] });
    if (rank < bucket.best) bucket.best = rank;
    bucket.items.push({ row, rank, order });
  });
  return [...groups.values()]
    .sort((a, b) => a.best - b.best || a.order - b.order)
    .flatMap((bucket) => bucket.items.sort((a, b) => a.rank - b.rank || a.order - b.order).map((entry) => entry.row));
}

/** Paint visible addresses in a plain-text draft. They have no link or attached context. */
export function addressRanges(text: string, rows: readonly { insert: string }[]) {
  const labels = rows.map(({ insert }) => insert.trimEnd()).sort((a, b) => b.length - a.length);
  const ranges: ReturnType<typeof linkedMentionRanges> = [];
  let end = 0;
  for (const match of text.matchAll(/(^|[^\p{L}\p{N}_])([@\uFF20])/gu)) {
    const start = match.index + match[1].length;
    if (start < end) continue;
    const label = labels.find((s) => text.slice(start + 1, start + s.length).toLowerCase() === s.slice(1).toLowerCase()
      && !/^[\p{L}\p{N}_]/u.test(text.slice(start + s.length)));
    if (label) {
      end = start + label.length;
      ranges.push({ start, end, url: "", task: false });
    }
  }
  return ranges;
}
