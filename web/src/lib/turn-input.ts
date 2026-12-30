import { linkedMentionRanges, taskMentionURL } from "./inline-mentions";
import { CONTEXT_RE, FILE_RE } from "./compatibility";
import { isHiddenSystemContext, tagAttrs } from "./hidden-context";
import { injectedOf, withoutA2AHead } from "./injected";
import { chatReplyFrame, isRolloverBriefSource, messageOrigin, relayContext, scheduledRunSource, sourceOf, userSourceSentinel } from "./message-source";
import { withoutModelOnlyBlocks } from "./transcript-prose";
import type { AttachedFile, Context, Segment, UserMessage } from "./timeline-types";
import type { Item, MessageSource } from "./types";

export function isUserInput(item: Item): boolean {
  return item.role === "user" && (item.kind === "text" || (item.kind === "image" && !item.tool_use_id));
}

export function inputOrigin(item: Item) {
  const decoded = injectedOf(item);
  const source = sourceOf(item, decoded);
  const rolloverBrief = isRolloverBriefSource(source);
  // A relay or rollover brief can quote a legacy supervision header. Structured injection remains authoritative.
  const quotedSupervision = !item.injected && decoded?.state === "supervise" && (rolloverBrief || (source && source.kind !== "supervision"));
  const injected = quotedSupervision ? null : decoded;
  const origin = messageOrigin(source, injected, item.from);
  return { injected, source, origin, rolloverBrief, supervision: !rolloverBrief && (origin.kind === "supervision" || injected?.state === "supervise") };
}

export function isRolloverBriefInput(item: Item): boolean {
  return inputOrigin(item).rolloverBrief;
}

export function isSupervisionInput(item: Item): boolean {
  return inputOrigin(item).supervision;
}

export function isOwnerSupervisionInput(item: Item): boolean {
  if (item.role !== "user" || item.kind !== "text") return false;
  const { injected } = inputOrigin(item);
  return injected?.state === "supervise" && injected.level === "user";
}

export function parseUserText(raw: string, source?: MessageSource): { text: string; contexts: Context[]; files: AttachedFile[]; photos: string[] } {
  const contexts: Context[] = [];
  const files: AttachedFile[] = [];
  const photos: string[] = [];
  let text = withoutModelOnlyBlocks(withoutA2AHead(raw)).replace(CONTEXT_RE, (_, attrs: string, body: string) => {
    if (!attrs.trim()) return "";
    const { kind, title, url, ...rest } = tagAttrs(attrs);
    if (isHiddenSystemContext({ kind, title, checkpoint: rest.checkpoint })) return "";
    const context = { kind: kind ?? "context", title, url, text: withoutModelOnlyBlocks(body).trim(), ...(Object.keys(rest).length ? { attrs: rest } : {}) };
    const visible = source ? relayContext(context) : context;
    if (visible) contexts.push(visible);
    return "";
  });
  // Chat replies can arrive without a message-source block. An owner's quotation keeps its words.
  if (chatReplyFrame(text, contexts) && !userSourceSentinel(raw)) text = "";
  // A clipped control block has no closing tag yet. Full text goes through this same decoder.
  if (source) text = text.replace(/<persona-context kind="(?:room-notice|owner-request|room-audience)"[\s\S]*$/, "");
  text = text.replace(FILE_RE, (_, attrs: string) => {
    const a = tagAttrs(attrs);
    if (!a.path) return "";
    const num = (v: string | undefined) => (v !== undefined && Number.isFinite(Number(v)) ? Number(v) : undefined);
    files.push({ kind: a.kind || "file", path: a.path, name: a.name || a.path.split("/").pop() || a.path, size: num(a.size), duration: num(a.duration) });
    return "";
  });
  text = text
    .replace(/<pasted_content\b[^>]*>([\s\S]*?)<\/pasted_content>/g, "$1")
    // photos sent with the message (from the phone, the composer, a Codex local_image): the node saved them on the
    // machine and wrote their paths here; they show as thumbnails above the bubble (iOS AttachedImages)
    .replace(/<attached_images>([\s\S]*?)<\/attached_images>/g, (_, body: string) => {
      for (const line of body.split("\n")) {
        const path = line.trim();
        // only absolute / home paths, as iOS UserBubble does: stray text in the block is not a photo
        if ((path.startsWith("/") || path.startsWith("~")) && !photos.includes(path)) photos.push(path);
      }
      return "";
    })
    .replace(/\[Image #\d+\]\s?/g, "")
    .trim();
  return { text, contexts, files, photos };
}

/** The task a context names and nothing more, as the task window writes it. One with words of its own is a quote. */
export const taskOf = (c: Context) => c.kind === "context" && !c.text ? c.attrs?.todo_id : undefined;

/** Detached task addresses above a message. Inline references already appear in the sentence. */
export function aboutTasks(msg: UserMessage): { id: string; title?: string }[] {
  const tasks = new Map<string, { id: string; title?: string }>();
  for (const c of msg.contexts) {
    const id = taskOf(c);
    if (id && !tasks.has(id)) tasks.set(id, { id, title: c.title });
  }
  if (!tasks.size) return [];
  const links = linkedMentionRanges(msg.contexts, msg.text);
  return [...tasks.values()].filter(({ id }) => !links.some(({ url }) => url === taskMentionURL(id)));
}

/** Typed (or dictated, or a quick command expanded) by you: the pale blue bubble. Persona's own messages, another
 *  session's and another conversation's are not. */
export function isOwnMessage(msg: UserMessage): boolean {
  return !msg.source && !msg.injected && !msg.from;
}

/** A supervision wake: the supervision-report card stands for it, never a message of yours or a rollover brief. */
export function isSupervisionWake(msg: UserMessage | undefined): boolean {
  if (isRolloverBriefSource(msg?.source)) return false;
  return msg?.origin?.kind === "supervision" || msg?.injected?.state === "supervise";
}

/** A /loop wakeup (the transcript records each as the "/loop …" prompt again): a quiet line, not a bubble. */
export function isLoopTick(msg: UserMessage): boolean {
  return msg.text.startsWith("/loop") && !msg.parts;
}

export type SegmentInput =
  | { kind: "trace"; items: Item[] }
  | { kind: "source" | "injected" | "merged" | "peer" | "loop" | "bubble"; message: UserMessage }
  | { kind: "none" };

export function segmentInput(segment: Segment, trace?: boolean): SegmentInput {
  if (segment.supervision === "hide-input") return { kind: "none" };
  const { user, actionInput } = segment;
  const raw = user?.rawInput ?? actionInput?.rawInput;
  if (trace && raw && !scheduledRunSource(user?.source, user?.injected)) {
    return { kind: "trace", items: raw };
  }
  if (!user) return { kind: "none" };
  if (user.source || isSupervisionWake(user)) return { kind: "source", message: user };
  if (user.injected) return { kind: "injected", message: user };
  if (user.parts) return { kind: "merged", message: user };
  if (user.from) return { kind: "peer", message: user };
  if (isLoopTick(user)) return { kind: "loop", message: user };
  return { kind: "bubble", message: user };
}
