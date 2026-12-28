// Where an assistant conversation comes from (AGENTS/protocol/protocol.md "Origin of assistant chats", #3264): the user's own (the app, a
// channel's /new), or one the hub opened by itself (a historical Inbox chat, a scheduled task, conversation_new, a plugin's /agent…).
// A row carries the group's mark (OriginMark) for the latter (#5195). Pure functions, tested without a DOM.
import { t } from "../i18n";
import type { IconName } from "../ui/icons";
import type { BrandId } from "./brands";
import type { AssistantInfo, Item, Session } from "./types";

/** The groups of automatic conversations; `other` is any origin this page doesn't know. */
const AUTO_ORIGINS = ["inbox", "task", "lark_agent", "spawned", "extension", "other"] as const;
export type AutoOrigin = (typeof AUTO_ORIGINS)[number];

const USER_ORIGINS = new Set(["", "user", "channel"]);

/** The automatic group a conversation is in, or undefined for the user's own. */
export function autoOrigin(s: Pick<Session, "origin">): AutoOrigin | undefined {
  const o = s.origin ?? "";
  if (USER_ORIGINS.has(o)) return undefined;
  return (AUTO_ORIGINS as readonly string[]).includes(o) ? (o as AutoOrigin) : "other";
}

export const isAutoConversation = (s: Pick<Session, "origin">) => autoOrigin(s) !== undefined;

function originLabel(o: AutoOrigin): string {
  return t(`assistant-conversations.origin_${o}`);
}

/** What a row's origin mark is named (#5195): where an external conversation came from ("From Lark /agent"), else its
 *  group's name. */
export function originMarkLabel(o: AutoOrigin): string {
  return (EXTERNAL_ORIGINS as readonly string[]).includes(o) ? externalFrom(o as ExternalOrigin) : originLabel(o);
}

/** The words for an origin's mark and the line under the opening message: "From <name>" while the mark draws the icon of
 *  the extension `name` names (#10358, OriginMark's `onName`), else the origin's own (originMarkLabel). */
export function openerFrom(o: AutoOrigin, name: string | undefined): string {
  return name ? t("chat-segmentview.from", { name }) : originMarkLabel(o);
}

/** Each group's mark (OriginMark), on the rows of the conversations in it (#5195). */
export const ORIGIN_ICON: Record<AutoOrigin, IconName> = { inbox: "inbox", task: "clock", lark_agent: "at", spawned: "fork", extension: "extension", other: "more" };
/** A group with a brand of its own draws its mark instead of the icon (#3758). */
export const ORIGIN_BRAND: Partial<Record<AutoOrigin, BrandId>> = { lark_agent: "lark" };

/** The conversations an extension opened (#3758): Lark /agent's and any other extension's. */
const EXTERNAL_ORIGINS = ["lark_agent", "extension"] as const;
export type ExternalOrigin = (typeof EXTERNAL_ORIGINS)[number];

/** The extension that opened an external conversation, by id (#10358): its `opened_by`, else its `origin_ref`, which for
 *  these two origins is that extension too (the hub's start notes both, server/internal/assistant/start.go
 *  requestOrigin); undefined for any other origin and for one nobody noted (a conversation the backfill judged). */
export function openerOf(origin: string | undefined, s: Pick<Session, "opened_by" | "origin_ref"> | undefined): string | undefined {
  if (!(EXTERNAL_ORIGINS as readonly string[]).includes(origin ?? "")) return undefined;
  return s?.opened_by?.trim() || s?.origin_ref?.trim() || undefined;
}

/** Where an external conversation came from, by its origin with the spaces trimmed; undefined for every other one (the
 *  user's own, a channel's /new, the inbox's, a task's, one spawned from a chat, an origin this page doesn't know). */
export function externalOrigin(s: Pick<Session, "origin"> | undefined): ExternalOrigin | undefined {
  const o = s?.origin?.trim() ?? "";
  return (EXTERNAL_ORIGINS as readonly string[]).includes(o) ? (o as ExternalOrigin) : undefined;
}

/** "From Lark /agent", "From an extension": under the message it was opened with, and the name of its mark on a row. */
export function externalFrom(o: ExternalOrigin): string {
  return o === "extension" ? t("assistant-conversations.from_extension") : t("chat-segmentview.from", { name: originLabel(o) });
}

/** The message an external conversation was opened with: its first user message (lib/chat-lines.ts's rule: a text, or a
 *  picture that is not a tool's), with where it came from. Only once the loaded items reach the conversation's start: while
 *  earlier ones are still to load (`hasMore`), the first one loaded is not the first. */
export function externalOpening(s: Pick<Session, "origin"> | undefined, items: readonly Pick<Item, "id" | "role" | "kind" | "tool_use_id">[], hasMore: boolean): { id: string; origin: ExternalOrigin } | undefined {
  const origin = externalOrigin(s);
  if (!origin || hasMore) return undefined;
  const first = items.find((i) => i.role === "user" && (i.kind === "text" || (i.kind === "image" && !i.tool_use_id)));
  return first ? { id: first.id, origin } : undefined;
}

/** The assistant's conversations in `rows` (its machine's, as the session list or a push brings them) that the held
 *  answer of GET /api/v1/assistant does not list (#10190): one made elsewhere while the page is open (an integration's
 *  POST /api/v1/assistant/conversations, a chat started on the phone). The list excludes archived, deleted and
 *  space-specific sessions and the ones behind a shared chat. Reading the answer again brings the conversation with its metadata. */
export function unlistedConversations(assistant: Pick<AssistantInfo, "main" | "conversations">, rows: readonly Session[]): string[] {
  const candidates = rows.filter((s) => s.assistant && s.origin !== "room" && !s.archived && !s.deleted && !s.space);
  if (!candidates.length) return [];
  const listed = new Set([assistant.main, ...assistant.conversations.map((c) => c.session_id)]);
  return candidates.filter((s) => !listed.has(s.session_id)).map((s) => s.session_id);
}
