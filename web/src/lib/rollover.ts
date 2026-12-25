import type { SessionHandoff } from "./continuity-wire";
import type { DisplayLine } from "./feed";
import { tagAttrs } from "./hidden-context";
import { blocksSyntheticInput, leadingContexts, sourceMetadata } from "./message-source";
import type { Item } from "./types";

export function segmentKey(id: string): string {
  return /^(?:fold:)?segment:([^:]+):/.exec(id)?.[1] ?? "";
}

/** The request for a brief uses the same title and checkpoint as the handoff itself. */
export function handoffBody(text: string): string | undefined {
  if (!text.includes("checkpoint=")) return;
  for (const block of leadingContexts(text)) {
    const attrs = tagAttrs(block.attrs);
    if (attrs.checkpoint && attrs.title === "Conversation continuity" &&
        block.text.startsWith("Session rollover handoff from previous main session ")) return block.text;
  }
}

export interface HandoffRow {
  kind: "handoff";
  id: string;
  item: Item;
  body?: string;
  snapshot?: SessionHandoff;
}

/** Keep the boundary outside user bubbles and collapsed work, including when
 *  the first message in the new segment was a decision receipt. */
export function withHandoffs(rows: DisplayLine[], live?: SessionHandoff): (DisplayLine | HandoffRow)[] {
  const result: (DisplayLine | HandoffRow)[] = [];
  let previous: string | undefined;
  for (const row of rows) {
    if (row.kind === "chat" && row.line.kind === "segment") {
      const seg = row.line.seg;
      const item = (seg.user?.rawInput ?? seg.actionInput?.rawInput)?.[0];
      if (item) {
        const key = segmentKey(item.id);
        const text = item.text ?? "";
        const metadata = sourceMetadata(text);
        const snapshot = item.receipt?.handoff ?? (live && !blocksSyntheticInput(metadata) && key === live.to_segment &&
          Array.from(leadingContexts(text)).some((block) => tagAttrs(block.attrs).checkpoint === live.checkpoint) ? live : undefined);
        const trusted = !blocksSyntheticInput(metadata) && !item.from && (item.role === "system" || item.source?.kind === "system" ||
          item.source?.kind === "handoff" || metadata.author === "persona" || seg.user?.injected?.kind === "system" && !!key);
        const body = !snapshot && trusted ? handoffBody(text) : undefined;
        if (snapshot || body || (key && previous !== undefined && key !== previous && !seg.engineSwitch)) {
          result.push({ kind: "handoff", id: "handoff:" + item.id, item, body, snapshot });
        }
        previous = key;
      }
    }
    result.push(row);
  }
  return result;
}
