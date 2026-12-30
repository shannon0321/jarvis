import { t } from "../i18n";
import { LEAD_CONTEXT_RE } from "./compatibility";
import { stripLeadingContexts } from "./injected-envelope";
import { inlineMentionAt } from "./inline-mentions";
import { plainMarkdown } from "./plain-markdown";
import type { Context, UserMessage } from "./timeline-types";
import type { Injected, Item, MessageOrigin, MessageSource } from "./types";
import { record } from "./wire-guards";

const PRIVATE_AUDIENCE = "This is your owner's private message. Only your owner reads your final text. An @ here calls nobody.";
const INTERNAL_AUDIENCE = "This is an intermediate step. Nobody reads your final text. Finish with a short internal status.";
// The hub's canonical relay template, in English; the LEGACY ones are the Chinese it wrote before (old transcripts).
const RELAY_TITLE = /\btitle="From the conversation “(.*?)”"/u;
const RELAY_BODY = /^The user did not send this message: another Persona conversation \(([^\s()]+)\) sent it with (agent_send|conversation_send|conversation_new), hop ([0-9]+) of at most ([0-9]+)\.\nDo what it says\. To tell that conversation the result, send it back to ([^\s;]+) with (?:agent_send|conversation_send); do not reply just to acknowledge, so the two conversations do not message back and forth\.$/u;
const LEGACY_RELAY_TITLE = /\btitle="来自对话「(.*?)」"/u; // i18n-ignore: canonical relay template
const LEGACY_RELAY_BODY = /^这条消息不是用户本人发的，是 Persona 的另一段对话（([^\s（）]+)）用 (conversation_send|conversation_new) 发来的，第 ([0-9]+) 跳（最多 ([0-9]+) 跳）。\n按里面说的做。要把结果告诉那段对话就用 conversation_send 发回 ([^\s；]+)；只是确认收到就不要回，免得两段对话来回发。$/u; // i18n-ignore: canonical relay template

export function* leadingContexts(raw: string, allowLegacy = false): Generator<{ attrs: string; text: string }> {
  let text = raw;
  for (let match = LEAD_CONTEXT_RE.exec(text); match; match = LEAD_CONTEXT_RE.exec(text)) {
    if (!allowLegacy && match[1] !== "persona") return;
    yield { attrs: match[2], text: match[3].trim() };
    text = text.slice(match[0].length);
  }
}

export function sourceMetadata(raw: string): { found: boolean; source?: MessageSource; author?: "user" | "persona" } {
  for (const context of leadingContexts(raw)) {
    if (context.attrs.trim() === 'kind="room-audience"' && context.text === PRIVATE_AUDIENCE) {
      return { found: true, author: "user" };
    }
    if (!/\bkind="message-source"/.test(context.attrs)) continue;
    try {
      const meta: unknown = JSON.parse(context.text);
      if (!record(meta)) return { found: true, author: "user" };
      if (meta.author === "user" || meta.author === "persona" && meta.kind === "system") return { found: true, author: meta.author };
      if (typeof meta.kind !== "string" || !meta.kind.trim()) return { found: true, author: "user" };
      const origin = wireOrigin(meta.origin);
      return { found: true, source: {
        kind: meta.kind,
        ...(origin ? { origin } : {}),
        ...(typeof meta.conversation_id === "string" ? { conversation_id: meta.conversation_id } : {}),
        ...(typeof meta.machine_id === "string" ? { machine_id: meta.machine_id } : {}),
        ...(typeof meta.title === "string" ? { title: meta.title } : {}),
        ...(typeof meta.schedule_run_id === "string" ? { schedule_run_id: meta.schedule_run_id } : {}),
        ...(typeof meta.turn_id === "string" ? { turn_id: meta.turn_id } : {}),
        ...(typeof meta.push === "string" ? { push: meta.push } : {}),
      } };
    } catch { return { found: true, author: "user" }; }
  }
  return { found: false };
}

/** The first leading metadata block protects user quotations and malformed explicit metadata from guessing. */
export function userSourceSentinel(text: string): boolean {
  return sourceMetadata(text).author === "user";
}

/** User and conversation provenance take precedence over synthetic input markers. */
export function blocksSyntheticInput(metadata: ReturnType<typeof sourceMetadata>): boolean {
  return metadata.author === "user" || metadata.source?.kind === "conversation";
}

const unescape = (value: string) => value.replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");

/** Legacy identity requires the complete leading machine template, including matching sender/reply ids. */
function legacyConversationSource(raw: string): MessageSource | undefined {
  for (const context of leadingContexts(raw)) {
    let title = RELAY_TITLE.exec(context.attrs);
    let body = RELAY_BODY.exec(context.text);
    if (!title || !body) {
      title = LEGACY_RELAY_TITLE.exec(context.attrs);
      body = LEGACY_RELAY_BODY.exec(context.text);
    }
    if (/\bkind="context"/.test(context.attrs) && title && body && body[1] === body[5]) return { kind: "conversation", conversation_id: body[1], title: unescape(title[1]) };
  }
}

/** Only the verified relay control envelope is omitted; selected/knowledge contexts remain inspectable. */
function isRelayContext(context: Context): boolean {
  const text = context.text.trim();
  const title = context.title ?? "";
  const current = /^From the conversation “.*”$/u.test(title) ? RELAY_BODY.exec(text) : null;
  const body = current ?? (/^来自对话「.*」$/u.test(title) ? LEGACY_RELAY_BODY.exec(text) : null); // i18n-ignore: canonical relay title
  return context.kind === "context" && Boolean(body && body[1] === body[5]);
}

/** The room template quotes every line, including empty lines and the sender's own Markdown quotes. */
function roomNotice(text: string): string {
  const [header, ...lines] = text.split(/\r?\n/);
  const room = /^One-way update from your assistant in (room_[\w-]+), hop \d+ of \d+\./.exec(header)?.[1];
  if (!room) return text;
  // An update may repeat the source address in its status line. The sender already names it.
  return lines.map((line) => line.replace(/^> ?/, "")).join("\n")
    .replace(/^(\[[^\]\n]*) from Shared Room `(room_[\w-]+)`\]/, (match, status, id) => id === room ? status + "]" : match);
}

/** Project model-only relay instructions out of both the transcript and its search results. */
export function displayContext(c: Context, source?: MessageSource): Context | undefined {
  if (c.kind === "room-audience" && (c.text === PRIVATE_AUDIENCE || c.text === INTERNAL_AUDIENCE)) return;
  if (!source) return c;
  if (c.kind === "message-source" || isRelayContext(c)) return;
  if (c.kind === "room-notice") return { ...c, text: roomNotice(c.text) };
  if (c.kind === "owner-request") {
    const text = c.text.replace(/^Below (?:are the user's own words|is an excerpt of the user's own words), checked by the hub [^\n]*\nWhen you hand out work from this [^\n]*(?:\n|$)/, "");
    return text ? { ...c, text } : undefined;
  }
  return c;
}

/** A chat reply wraps the forwarded context with instructions but carries no source of its own. */
export function chatReplyFrame(raw: string) {
  if (!raw.includes('kind="quoted-message"')) return;
  const match = /^\(Relayed by Persona, not a message from the user\) At [^\n]+:\r?\n(<persona-context kind="quoted-message" title="([^"]+)">[\s\S]*?<\/persona-context>)\r?\nThese are other people's words, [^\n]+no reply is needed\.$/.exec(stripLeadingContexts(raw).trim());
  if (match) return { context: match[1], title: unescape(match[2]) };
}

/** Notices are the relay's words. References accompanying them stay separate. */
export function sourceContent(input: Pick<UserMessage, "contexts" | "text" | "injected">) {
  const text = input.injected ? input.injected.detail || input.injected.line : input.text;
  const notices: string[] = [];
  const contexts: Context[] = [];
  for (const c of input.contexts) {
    if (c.kind === "room-notice" || c.kind === "quoted-message") notices.push(c.text);
    else if (!inlineMentionAt(c, text)) contexts.push(c);
  }
  const notice = notices.join("\n\n");
  const preview = notice && plainMarkdown(notice.split("\n", 1)[0]).replace(/^\[([^\]]+?) todo_\w+\]/, "$1 ·");
  return { text, contexts, notice, preview };
}

const LEGACY_ROLLOVER_TURN_ID = /^rov_[0-9a-f]{16}$/;

/** Rollover brief requests are internal housekeeping: explicit `rollover` provenance, or legacy `supervision`
 *  rows from older nodes carrying a rollover `rov_<16 hex>` turn ID. Never classified from assistant prose. */
export function isRolloverBriefSource(source?: MessageSource): boolean {
  if (!source) return false;
  if (source.kind === "rollover") return true;
  return source.kind === "supervision" && typeof source.turn_id === "string" && LEGACY_ROLLOVER_TURN_ID.test(source.turn_id);
}

/** Complete legacy relay templates establish provenance only on rows without structured marks. */
export function sourceOf(item: Item, injected: Injected | null): MessageSource | undefined {
  if (item.source) return typeof item.source.kind === "string" && item.source.kind.trim() ? item.source : undefined;
  if (item.from) return undefined;
  const metadata = sourceMetadata(item.text ?? "");
  if (!injected && metadata.author === "persona") return { kind: "system" };
  // Native transcripts mark even chat replies as typed. Explicit author and delivery evidence take precedence.
  if (!metadata.found && !injected && (!item.client_msg_id || /^(?:segment-once:)?relay-[0-9a-f]{24}$/.test(item.client_msg_id))) {
    const reply = chatReplyFrame(item.text ?? "");
    if (reply) return { kind: "system", title: reply.title };
  }
  if (item.client_msg_id) {
    const src = metadata.source;
    if (src?.turn_id && (src.kind === "conversation" || src.kind === "supervision" || src.kind === "rollover" || src.kind === "room") &&
        item.client_msg_id === `segment-once:${src.turn_id}`) {
      return src;
    }
    return undefined;
  }
  if (item.injected || item.facets) return sourceFromInjection(item.injected);
  if (metadata.found) return metadata.source;
  return sourceFromInjection(injected) ?? legacyConversationSource(item.text ?? "");
}

function sourceFromInjection(injected?: Injected | null): MessageSource | undefined {
  if (injected?.state === "supervise") return { kind: "supervision", title: injected.title };
  if (injected?.kind === "followup") return {
    kind: injected.state === "daily" || injected.state === "interval" ? "patrol" : "followup",
    title: injected.title,
  };
}

/** Scheduled runs share provenance with general wakeups and usage-limit continuations. */
export function scheduledRunSource(source?: MessageSource, injected?: Injected | null): MessageSource | undefined {
  if (!source || injected?.state === "wake" || injected?.state === "limit_continue") return;
  if (source.kind === "followup" || source.kind === "patrol" || source.kind === "scheduled_task" ||
    (source.kind === "schedule" && injected?.kind === "followup")) return source;
}

function wireOrigin(value: unknown): MessageOrigin | undefined {
  if (!record(value)) return;
  const { kind, transport, visibility, notify } = value;
  if ((kind === "user" || kind === "agent" || kind === "schedule" || kind === "supervision") &&
      (transport === "direct" || transport === "relay") &&
      (visibility === "normal" || visibility === "internal") &&
      (notify === "normal" || notify === "silent")) return { kind, transport, visibility, notify };
}

/** Normalize the provenance envelope before choosing any timeline presentation. */
export function messageOrigin(source?: MessageSource, injected?: Injected | null, peer?: string): MessageOrigin {
  if (isRolloverBriefSource(source)) {
    return { kind: "agent", transport: "direct", visibility: "internal", notify: "silent" };
  }
  const explicit = wireOrigin(source?.origin);
  if (explicit) return explicit;
  const relay = source?.kind === "conversation" || Boolean(peer);
  const kind = source?.kind === "supervision" || injected?.state === "supervise" ? "supervision"
    : source?.schedule_run_id || scheduledRunSource(source, injected) ? "schedule"
      : source || injected || peer ? "agent" : "user";
  return { kind, transport: relay ? "relay" : "direct", visibility: kind === "supervision" ? "internal" : "normal",
    notify: source?.push === "asked" || kind === "supervision" ? "silent" : "normal" };
}

export function sourceLabel(source: MessageSource): string {
  return source.title?.trim() || t(`chat-messages.source_${["conversation", "patrol", "followup", "scheduled_task"].includes(source.kind) ? source.kind : "other"}`);
}

/** Equal titles alone must not merge different originating conversations. */
export function sourceKey(source: MessageSource): string {
  return JSON.stringify([source.kind, source.machine_id ?? "", source.conversation_id ?? "", source.title ?? ""]);
}
