// Pure recognition and rehype highlighting for @-mentions (both people and assistants) in rendered room messages.
// Mirrors server/internal/assistant/rooms/naming.go: longest full name wins; on exact tie @Name calls an assistant
// and @ Name addresses a person; code, links and math stay untouched.
import type { RoomRow } from "./types";

export interface RoomMentionTarget {
  /** Address starting with "@", e.g. "@Alice", "@ Alice", "@Alice (Friday)", "@Friday". */
  label: string;
  kind: "person" | "assistant";
  side: string;
  /** True when this mention addresses the local owner directly. */
  me?: boolean;
}

export interface RoomMentionMatch {
  start: number;
  end: number;
  target: RoomMentionTarget;
}

type HNode = {
  type: string;
  tagName?: string;
  value?: string;
  properties?: Record<string, unknown>;
  children?: HNode[];
};

const SKIP_TAGS = new Set(["a", "code", "pre", "math", "script", "style"]);

function isMathNode(n: HNode): boolean {
  const cls = n.properties?.className;
  if (Array.isArray(cls) && cls.some((c) => typeof c === "string" && /katex|math/.test(c))) return true;
  return Boolean(n.properties?.dataMathPending);
}

/** Build the ordered, deduplicated mention targets for a room's public messages. */
export function roomMentionTargets(room: Pick<RoomRow, "me" | "people">, humanMentions?: readonly string[]): RoomMentionTarget[] {
  const byLabel = new Map<string, RoomMentionTarget>();
  const add = (label: string, kind: "person" | "assistant", side: string) => {
    if (!label || !label.startsWith("@") || label.length < 2) return;
    const key = label.toLowerCase();
    // On an exact tie without a leading space after @, assistant takes precedence over person (naming.go).
    if (byLabel.has(key)) return;
    byLabel.set(key, { label, kind, side, ...(kind === "person" && side === room.me ? { me: true } : {}) });
  };

  // Register assistant addresses first so exact-tie @Name resolves to the assistant.
  for (const p of room.people) {
    if (!p.assistant) continue;
    add("@" + p.assistant, "assistant", p.side);
    if (p.name) add(`@${p.assistant} (${p.name})`, "assistant", p.side);
  }

  // Register human addresses: server-supplied human_mention first, plus qualified and plain forms.
  const addressedHumans = humanMentions ? new Set(humanMentions) : undefined;
  for (const p of room.people) {
    if (!p.name) continue;
    if (addressedHumans && !addressedHumans.has(p.side)) continue;
    if (p.human_mention) add(p.human_mention, "person", p.side);
    add("@ " + p.name, "person", p.side);
    add("@" + p.name, "person", p.side);
    if (p.assistant) {
      add(`@ ${p.name} (${p.assistant})`, "person", p.side);
      add(`@${p.name} (${p.assistant})`, "person", p.side);
    }
    add(`@ ${p.name} (${p.side})`, "person", p.side);
    add(`@${p.name} (${p.side})`, "person", p.side);
  }

  return [...byLabel.values()].sort((a, b) => b.label.length - a.label.length);
}

/** Find non-overlapping @-mentions inside plain text, longest full name first. */
export function findRoomMentions(text: string, targets: readonly RoomMentionTarget[]): RoomMentionMatch[] {
  if (!text || !targets.length || !/[@\uFF20]/.test(text)) return [];
  const matches: RoomMentionMatch[] = [];
  let end = 0;
  for (const m of text.matchAll(/(^|[^\p{L}\p{N}_])([@\uFF20])/gu)) {
    const start = m.index + m[1].length;
    if (start < end) continue;
    const hit = targets.find((t) => {
      const len = t.label.length;
      if (start + len > text.length) return false;
      if (text.slice(start + 1, start + len).toLowerCase() !== t.label.slice(1).toLowerCase()) return false;
      return !/^[\p{L}\p{N}_]/u.test(text.slice(start + len));
    });
    if (!hit) continue;
    end = start + hit.label.length;
    matches.push({ start, end, target: hit });
  }
  return matches;
}

/** Stable cache key segment for Markdown's tree cache. */
export function roomMentionCacheKey(targets?: readonly RoomMentionTarget[]): string {
  if (!targets?.length) return "";
  return targets.map((t) => `${t.kind[0]}${t.me ? "!" : ""}:${t.label}`).join("\0");
}

/** Rehype plugin that wraps recognized room @-mentions in styled spans while leaving links, code and math untouched. */
export function rehypeRoomMentions(targets: readonly RoomMentionTarget[]) {
  return () => (tree: HNode) => {
    if (!targets.length) return;
    const walk = (node: HNode) => {
      if (!node.children) return;
      const out: HNode[] = [];
      for (const child of node.children) {
        if (child.type === "text" && child.value) {
          const hits = findRoomMentions(child.value, targets);
          if (!hits.length) {
            out.push(child);
            continue;
          }
          let cursor = 0;
          for (const hit of hits) {
            if (hit.start > cursor) out.push({ type: "text", value: child.value.slice(cursor, hit.start) });
            out.push({
              type: "element",
              tagName: "span",
              properties: {
                className: ["room-mention"],
                dataRoomMention: hit.target.kind,
                ...(hit.target.me && { dataMentionMe: "true" }),
              },
              children: [{ type: "text", value: child.value.slice(hit.start, hit.end) }],
            });
            cursor = hit.end;
          }
          if (cursor < child.value.length) out.push({ type: "text", value: child.value.slice(cursor) });
          continue;
        }
        if (child.type === "element" && !SKIP_TAGS.has(child.tagName ?? "") && !isMathNode(child)) {
          walk(child);
        }
        out.push(child);
      }
      node.children = out;
    };
    walk(tree);
  };
}
