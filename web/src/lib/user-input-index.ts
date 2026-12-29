import { segmentKey } from "./rollover";
import { isCardActionItem } from "./card-action-input";
import { injectedOf } from "./injected";
import { inputEntryId, type chatRowLocator } from "./chat-search";
import { engineSwitchOf } from "./engine-switch";
import { sourceOf } from "./message-source";
import { mergeRolloverBoundaries, navRailPreview, navRailTicks, type NavRailTick, type RolloverBoundary } from "./nav-rail";
import { parseUserText } from "./turn-input";
import type { Item, UserInputIndex } from "./types";

export type { UserInputIndex, UserInputPosition } from "./types";

/** An input index represents all positions in one transcript generation. */
export function validUserInputIndex(value: unknown): value is UserInputIndex {
  if (!value || typeof value !== "object") return false;
  if (!("total" in value && "inputs" in value && "history" in value)) return false;
  if ("logical_segments" in value && (typeof value.logical_segments !== "number" ||
      !Number.isSafeInteger(value.logical_segments) || value.logical_segments < 1)) return false;
  const index = value;
  if (typeof index.total !== "number") return false;
  if (!Number.isSafeInteger(index.total) || index.total < 0 || !Array.isArray(index.inputs) || index.total !== index.inputs.length || typeof index.history !== "string") return false;
  const ids = new Set<string>();
  let last = 0;
  return index.inputs.every((input) => {
    if (!input || typeof input !== "object" || typeof input.id !== "string" || !input.id || ids.has(input.id) || !Number.isSafeInteger(input.seq) || input.seq < last || input.seq <= 0) return false;
    if (input.preview !== undefined && typeof input.preview !== "string" ||
        input.attachments_only !== undefined && (!Number.isSafeInteger(input.attachments_only) || input.attachments_only < 1) ||
        input.image_only !== undefined && typeof input.image_only !== "boolean") return false;
    ids.add(input.id); last = input.seq;
    return true;
  });
}

const previewByItem = new WeakMap<Item, { text: string; attachments: number; images: number }>();

function inputPreview(item: Item) {
  let preview = previewByItem.get(item);
  if (!preview) {
    const { text, contexts, files, photos } = parseUserText(item.text ?? "");
    const attachments = files.length + photos.length + contexts.filter((context) => context.kind !== "message-source" && !engineSwitchOf(context)).length;
    preview = { text, attachments, images: photos.length };
    previewByItem.set(item, preview);
  }
  return preview;
}

/** Refresh on raw user-entry arrivals, including queued inputs merged into an existing bubble.
 * The server owns provenance filtering; tool-result frames never trigger a full-history scan. */
export function userInputRevision(items: Item[]): string | undefined {
  return items.findLast((item) => item.role === "user" && (item.kind === "text" || item.kind === "image") && !item.tool_use_id)?.id;
}

export const USER_INPUT_PAGE_SIZE = 50;

export function windowUserInputs(index: UserInputIndex, earliestSeq?: number): UserInputIndex {
  // The rail virtualizes its own ticks. A segmented conversation needs its
  // complete position map to navigate a boundary outside the loaded tail.
  if (index.logical_segments) return index;
  const initial = Math.max(0, index.inputs.length - USER_INPUT_PAGE_SIZE);
  const loaded = earliestSeq === undefined ? -1 : index.inputs.findIndex((input) => input.seq >= earliestSeq);
  const start = loaded < 0 ? initial : Math.min(initial, loaded);
  return { ...index, inputs: index.inputs.slice(start) };
}

export function indexedNavTicks(index: UserInputIndex, locator: ReturnType<typeof chatRowLocator>, items: Item[], boundaries: readonly RolloverBoundary[] = []): NavRailTick[] {
  // Nodes from before previews were indexed still supply positions. Use their loaded rows when available.
  const wanted = new Set(index.inputs.filter((input) => !input.preview && !input.attachments_only).map((input) => inputEntryId(input.id)));
  const loaded = new Map(navRailTicks(locator.rows.map((row) => row.line)).map((tick) => [tick.id, tick]));
  const previews = new Map<string, { text: string; attachments: number; images: number }>();
  for (const item of items) {
    if (item.role !== "user" || (item.kind !== "text" && item.kind !== "image") || item.tool_use_id || item.wake || item.turn_visibility === "archived") continue;
    const key = inputEntryId(item.id);
    if (!wanted.has(key) || !locator.input(item.id)) continue;
    const injected = injectedOf(item);
    if (injected || sourceOf(item, injected) || isCardActionItem(item)) continue;
    const part = item.kind === "image" ? { text: "", attachments: 1, images: 1 } : inputPreview(item);
    const current = previews.get(key);
    previews.set(key, {
      text: [current?.text, part.text].filter(Boolean).join("\n"),
      attachments: (current?.attachments ?? 0) + part.attachments,
      images: (current?.images ?? 0) + part.images,
    });
  }
  const ticks = index.inputs.map((input, i) => {
    const key = segmentKey(input.id);
    const row = locator.input(input.id);
    const tick = row && loaded.get(row.line.id);
    const details = previews.get(inputEntryId(input.id));
    const indexed = input.preview || input.attachments_only;
    const preview = indexed ? input.preview ?? "" : details ? navRailPreview(details.text) : tick?.preview ?? "";
    const attachments = input.attachments_only ?? details?.attachments ?? tick?.attachmentsOnly;
    const imageOnly = indexed ? input.image_only : details ? details.images === attachments : tick?.imageOnly;
    return {
      id: `seg:${input.id}`, seq: input.seq, lineId: row?.id, ordinal: index.total - index.inputs.length + i + 1,
      ...(key ? { segment: key } : {}),
      preview,
      ...(!preview && attachments ? { attachmentsOnly: attachments, imageOnly } : {}),
      ...(tick?.answerExcerpt ? { answerExcerpt: tick.answerExcerpt } : {}),
    };
  });
  return mergeRolloverBoundaries(ticks, boundaries, index.inputs.length === index.total);
}
