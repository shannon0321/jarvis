import type { SessionHandoff } from "./continuity-wire";
import type { DisplayLine } from "./feed";
import { tagAttrs } from "./hidden-context";
import { blocksSyntheticInput, leadingContexts, sourceMetadata } from "./message-source";
import { isRoundLine, type ChatLine, type Segment } from "./timeline-types";
import type { Item } from "./types";

export function segmentKey(id: string): string {
  const rest = id.startsWith("segment:") ? id.slice(8) : id.startsWith("fold:segment:") ? id.slice(13) : "";
  const end = rest ? rest.indexOf(":") : -1;
  return end > 0 ? rest.slice(0, end) : "";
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

function firstSegment(line: ChatLine): Segment | undefined {
  if (line.kind === "segment") return line.seg;
  if (isRoundLine(line)) return line.lines.map(firstSegment).find(Boolean);
  return undefined;
}

function firstSegmentItem(seg: Segment): Item | undefined {
  const input = (seg.user?.rawInput ?? seg.actionInput?.rawInput)?.[0];
  if (input) return input;
  const step = seg.steps[0];
  if (step) {
    if (step.kind === "tool") return step.use;
    if (step.kind !== "child_session" && step.kind !== "work_feed") return step.item;
  }
  return seg.answer;
}

/** Keep the boundary outside user bubbles and collapsed work, including when
 *  the first message in the new segment was a decision receipt or a supervision wake. */
export function withHandoffs(rows: DisplayLine[], live?: SessionHandoff): (DisplayLine | HandoffRow)[] {
  const result: (DisplayLine | HandoffRow)[] = [];
  let previous: string | undefined;
  const seenCheckpoints = new Set<string>();
  const seenSegments = new Set<string>();
  for (const row of rows) {
    if (row.kind === "chat") {
      const seg = firstSegment(row.line);
      const item = seg && firstSegmentItem(seg);
      if (seg && item) {
        const key = segmentKey(item.id);
        const text = item.text ?? "";
        const metadata = sourceMetadata(text);
        const snapshot = item.receipt?.handoff ?? (live && !blocksSyntheticInput(metadata) && key === live.to_segment &&
          Array.from(leadingContexts(text)).some((block) => tagAttrs(block.attrs).checkpoint === live.checkpoint) ? live : undefined);
        const trusted = !blocksSyntheticInput(metadata) && !item.from && (item.role === "system" || item.source?.kind === "system" ||
          item.source?.kind === "handoff" || metadata.author === "persona" || seg.user?.injected?.kind === "system" && !!key);
        const body = !snapshot && trusted ? handoffBody(text) : undefined;
        const duplicate = Boolean((snapshot?.checkpoint && seenCheckpoints.has(snapshot.checkpoint)) || (key && seenSegments.has(key)));
        if (!duplicate && (snapshot || body || (key && previous !== undefined && key !== previous && !seg.engineSwitch))) {
          result.push({ kind: "handoff", id: "handoff:" + item.id, item, body, snapshot });
          if (snapshot?.checkpoint) seenCheckpoints.add(snapshot.checkpoint);
          if (key) seenSegments.add(key);
        }
        previous = key;
      }
    }
    result.push(row);
  }
  return result;
}
