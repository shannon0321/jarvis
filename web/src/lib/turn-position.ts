import type { Item } from "./types";

export function blockPart(id: string) {
  const first = id.indexOf("#");
  if (first < 0) return 0;
  const next = id.indexOf("#", first + 1);
  const part = id.slice(first + 1, next < 0 ? undefined : next);
  if (part === "thinking") return 0;
  if (part === "text") return 1;
  if (part?.startsWith("tool")) return 2 + (Number(part.slice(4)) || 0);
  if (part?.startsWith("media")) return 2 + (Number(part.slice(5)) || 0);
  return Number(part) || 0;
}

const startsAtWholeLine = Symbol("startsAtWholeLine");
type ItemPosition = Pick<Item, "id" | "seq"> & { [startsAtWholeLine]?: true };
export const itemBlock = (i: ItemPosition) => i[startsAtWholeLine] ? 0 : blockPart(i.id);

/** Range reads keep lines whole. The unread suffix keeps its fold ID and starts at block zero of its first line. */
export function continueFold<T extends Item>(fold: T, from: number): T {
  return { ...fold, seq: from, [startsAtWholeLine]: true };
}

export function blockOrder(a: ItemPosition, b: ItemPosition) {
  if (a.seq !== b.seq) return a.seq - b.seq;
  return itemBlock(a) - itemBlock(b);
}
