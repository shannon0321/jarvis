import type { PlanSnapshot } from "./agent-plan";
import type { APIErrorInfo } from "./api-errors";
import type { ConversationRole } from "./conversation-role";
import type { EngineSwitch } from "./engine-switch";
import type { FeedItem } from "./feed";
import type { FeedRow } from "./feed-lines";
import type { ModelChange } from "./model-change";
import type { ChildActivity } from "./turn-upcast";
import type { TurnUsage } from "./turn-usage";
import type { Injected, Item, MessageOrigin, MessageSource } from "./types";

export type Step =
  | { kind: "tool"; id: string; use: Item; result?: Item; child?: ChildActivity; images: Item[]; plan?: { snapshot?: PlanSnapshot }; workFeed?: FeedItem }
  | { kind: "tool_result"; id: string; item: Item }
  | { kind: "work_feed"; id: string; seq: number; ts?: string; feed: FeedItem }
  | { kind: "child_session"; id: string; sid: string; seq: number; ts?: string; prompt?: string }
  | { kind: "thinking"; id: string; item: Item }
  | { kind: "text"; id: string; item: Item }
  | { kind: "notice"; id: string; item: Item; plan?: { snapshot?: PlanSnapshot } }
  | { kind: "image"; id: string; item: Item }
  | { kind: "visualization"; id: string; item: Item }
  | { kind: "fold"; id: string; item: Item };

/** Positions transcript steps and session cards on the same timeline. */
export function stepPosition(step: Step): Pick<Item, "id" | "seq" | "ts"> {
  if (step.kind === "child_session" || step.kind === "work_feed") return step;
  return step.kind === "tool" ? step.use : step.item;
}

export interface UserMessage {
  input?: import("./timeline-inputs").TimelineInput;
  id: string;
  text: string;
  images: Item[];
  queued?: boolean;
  ts?: string;
  contexts: Context[];
  /** Sent by another Claude session (cross-session messaging): its name. */
  from?: string;
  /** A finished exchange that took several messages: each message's text, shown in one bubble. */
  parts?: string[];
  /** The message sent from here it came from, as the hub tied it (Item.client_msg_id). */
  client_msg_id?: string;
  /** Files it carries as <persona-file> tags (videos sent from the phone…), drawn as cards. */
  files?: AttachedFile[];
  /** Paths of photos sent with it (`<attached_images>`), on the session's machine: thumbnails above the bubble. */
  photos?: string[];
  /** Persona typed it in for the model (a task's notice, a scheduled run…): one line, not a bubble (lib/injected.ts). */
  injected?: Injected;
  source?: MessageSource;
  origin?: MessageOrigin;
  /** The previous visible message has the same source and no intervening reply or work. */
  continuedSource?: boolean;
  /** The previous visible message is yours too, about the same task, with no intervening reply or work. */
  continuedTask?: boolean;
  /** Original input blocks, before display parsing or shortening. */
  rawInput?: Item[];
}

/** A <persona-file kind="video" path="…" name="…" size="…" duration="…"/> in a message (AGENTS/protocol/protocol.md "Sending video"). */
export interface AttachedFile {
  kind: string; // video | audio | file
  path: string; // on the session's machine
  name: string;
  size?: number;
  duration?: number; // seconds
}

export interface Context {
  kind: string;
  title?: string;
  url?: string;
  text: string;
  /** Its other attributes as written (a forward's `msg` and metadata, a workspace's `machine`); absent when it has none. */
  attrs?: Record<string, string>;
}

export interface Segment {
  id: string;
  user?: UserMessage;
  /** Synthetic input from a card click or pending-item action: opens the turn without drawing a user bubble. */
  actionInput?: { id: string; ts?: string; client_msg_id?: string; rawInput: Item[] };
  steps: Step[]; // the work, in order (the answer is not among them)
  /** Feed details of this exchange, alongside its work and before the final words. */
  feed?: FeedRow[];
  answer?: Item;
  start?: string;
  end?: string;
  tools: number;
  thoughts: number;
  replies: number;
  folds: Item[];
  /** A supervision segment, with its input hidden when only the outcome is shown. */
  supervision?: "show-input" | "hide-input";
  /** Its reply came from another model than the previous visible reply (lib/model-change.ts): a divider before it. */
  modelChange?: ModelChange;
  /** Its message is the first the conversation's new engine got (#5054, lib/engine-switch.ts): the switch divider
   *  before it, with the handoff its block carried (never a context chip). */
  engineSwitch?: EngineSwitch;
  /** The exchange ended in a model API error or an interruption after everything in it (turnLines, lineError): its last
   *  words are not a finished reply, and say so (cindy's "This reply did not complete", #5314). */
  cut?: boolean;
  /** What its items used (#5426, lib/turn-usage.ts): every item counts, those it does not show too (a tool's result, a
   *  Codex turn's duration, a stopped turn's notice); each subagent counts once in the chat, in the exchange that
   *  launched it (chatLines' lineUsage). Absent when none of them carries tokens. */
  usage?: TurnUsage;
  /** First observed streaming time-to-first-token (ms) in this exchange (proto.Item.TTFTMS, #12542). */
  ttftMs?: number;
}


export type ChatLine =
  /** A folded supervision round, including all its segments and notices, never the next real input. */
  | { kind: "supervision"; id: string; lines: ChatLine[]; live: boolean }
  /** A folded rollover-brief housekeeping round, collapsed calmly across roles. */
  | { kind: "rollover"; id: string; lines: ChatLine[]; live: boolean }
  /** A message (or none) and the agent's one answer to it: its words in order, a row for each stretch of work between. */
  | { kind: "segment"; id: string; seg: Segment; live: boolean }
  /** A notice of its own line after an exchange: "Interrupted", a model's refusal. */
  | { kind: "notice"; id: string; item: Item }
  /** Where the context was compacted: a divider across the chat (lib/compaction.ts). */
  | { kind: "compact"; id: string; item: Item }
  /** One or more "while you were away" recaps in a row. */
  | { kind: "recaps"; id: string; items: Item[] }
  /** A model API error, `count` times in a row (retries between folded in). */
  | { kind: "apiError"; id: string; item: Item; info: APIErrorInfo; count: number };

export type RoundLine = Extract<ChatLine, { kind: "supervision" | "rollover" }>;

export const isRoundLine = (line: ChatLine): line is RoundLine => line.kind === "supervision" || line.kind === "rollover";

export interface ChatLinesOptions {
  /** The agent is at work: the last exchange is the live one. */
  live?: boolean;
  /** Native input that owns a preview awaiting its transcript upsert. */
  liveInput?: string;
  /** What the conversation is (lib/conversation-role.ts), which alone decides where its supervision rounds go. */
  role: ConversationRole;
}
