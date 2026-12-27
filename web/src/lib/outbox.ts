import { conversationDeleted, conversationKeyDeleted, onConversationDeleted } from "./conversation-deleted";
// Messages other pages send for a conversation ("Ask Persona" from "Knowledge", "Hand to AI" from the inbox, a new Persona conversation):
// the page moves to the conversation at once and the message shows there as a sending bubble until the transcript has
// it, as the app's outbox does (AppModel.sendNow / askPersona). A failed one stays with the reason, "Retry" and "Delete",
// where it was sent (placeFailed). The conversation's own composer keeps its local sending bubbles (ChatView); one of
// those that fails comes here (keepFailed), so its words stay in the chat and not in the box, as in the apps (#1122).
import { t } from "../i18n";
import { toast } from "./toast";
import { api, ApiError, credentialOwner, errorText, getToken, sessionPath } from "./api";
import { pickedLauncher, pickedModel, conversationKey, newMainDraft } from "./assistant-chat";
import { showLauncherNote, startConversation } from "./assistant-start";
import { removeStoredValue, storedValue, storeValue } from "./compatibility";
import { sendDraft, storedDraft } from "./drafts";
import { mainConversationMachine } from "./feed-cache";
import { uuid } from "./format";
import { navigate } from "./router";
import { getState, refreshAssistant, setOutbox } from "./store";
import { chosenManager, noteConversation } from "./manager-choice";
import { apiOp, isTransient } from "./ops";
import { echoed, isEcho, type Seen, type Sent } from "./echo";
import { parseUserText } from "./turn-input";
import { isRoundLine, type ChatLine, type UserMessage } from "./timeline-types";
import type { Item, Session } from "./types";
import { beginMessageSend, settleMessageEcho } from "./message-send";
import { splitComposerDraft } from "./skill-mentions";
import { assertDelivered, isKept, showKept, type KeptReply } from "./undelivered";

export interface OutboxImage {
  mime: string;
  data: string;
}

export interface OutboxEntry {
  /** The client_msg_id: a retry sends the same one, so the hub takes it once. */
  id: string;
  /** It went in another way (the prompt that started a conversation), not with `id`: only its words find it. */
  wordsOnly?: boolean;
  text: string;
  images: OutboxImage[];
  at: number;
  /** Acceptance starts the transcript grace without changing the send time used to match an untagged copy. */
  acceptedAt?: number;
  /** sent: the hub has it (or it started the conversation); the bubble waits for the transcript. */
  state: "sending" | "sent" | "failed";
  error?: string;
  /** The code its failed send was refused with (dialog_open: a dialog had the terminal, #7343). Kept across a reload
   *  (keepOutgoing); cleared once it is sent, retried or settled by a Check. */
  code?: string;
  /** The computer's input box holds text (input_draft): what "Clear and send" clears, when it can. */
  clearable?: string;
  /** The hub keeps this id's definite answer, so an ordinary Retry is another operation. */
  newId?: boolean;
  /** Its send ended with delivered "unknown" (no answer in the hub's time, the link dropped while it went): Check reads
   *  the same operation and refreshes the transcript, never another message POST. A reliable copy shows it as sent. */
  inDoubt?: boolean;
  /** Why the computer sent the owner's message through a Claude session's message inbox (relay_reason): an uncertain
   *  one whose session runs an older Persona plugin says what fixes it. */
  relay?: string;
  /** Brought back after a reload: even an unconfirmed send can settle by the transcript's words. */
  restored?: boolean;
  launcher?: string;
  model?: string;
  /** Original message-dispatch guards kept for same-id reload retries against older hubs; dropped when a Retry mints a new id. */
  applySwitch?: boolean;
  deliveryMode?: "steer";
  slashCommand?: string;
}

/** How long a sent message waits for the transcript before its bubble goes (the transcript may word it differently). */
export const SENT_GRACE_MS = 60_000;

export function outboxKey(mid: string, sid: string) {
  return conversationKey(mid, sid);
}

/** The bubble an entry shows as: contexts as quote cards, the images, like the transcript will. */
export function outboxMessage(e: OutboxEntry): UserMessage {
  return {
    id: `outbox:${e.id}`,
    ...parseUserText(e.text),
    images: e.images.map((image, i): Item => ({ id: `outbox:${e.id}#${i}`, seq: 0, role: "user", kind: "image", image })),
  };
}

type Described = Pick<OutboxEntry, "text" | "images" | "at"> & Partial<Pick<OutboxEntry, "id" | "wordsOnly">>;

const seenAs = (e: Described & Partial<Pick<OutboxEntry, "inDoubt">>): Sent => ({
  id: e.wordsOnly ? undefined : e.id, text: parseUserText(e.text).text, images: e.images, at: e.at, inDoubt: e.inDoubt,
});

/** The transcript has this message: one of its latest user messages, or an item the hub tied to it, is its copy (lib/echo.ts). */
export function arrived(e: Described, users: Seen[]): boolean {
  return users.some((u) => isEcho(seenAs(e), u));
}

/** What stays once the transcript moved: arrived ones go (one copy each), and sent ones past the grace; sending and
 *  failed stay, but a failed one the hub tied a copy to went in after all (delivered unknown, #1121): the copy is it.
 *  One whose send ended in doubt is found by its words too: the hub's tie can come late or not at all (a node slow to
 *  answer wrote the message after the hub stopped waiting), and a failed bubble over a message that went in had the
 *  owner send it again. A refusal (nothing went in) is never settled by words alone.
 *  `users`: the latest user messages and the items the hub tied to a message (taggedSeen). `claimed`: the ones that
 *  already answered one, kept across calls. A definite new-id failure never settles by words alone: its Retry must stay. */
export function settle(list: OutboxEntry[], users: Seen[], now: number, claimed = new Set<string>()): OutboxEntry[] {
  const shown = echoed(list.filter((e) => e.state !== "failed" || (!e.newId && (e.restored || e.inDoubt))), users, seenAs, claimed);
  const tied = new Set(users.flatMap((u) => u.client_msg_id ?? []));
  return list.filter((e) => !shown.has(e) && !(e.state === "failed" && !e.wordsOnly && tied.has(e.id)) && (e.state !== "sent" || now - (e.acceptedAt ?? e.at) < SENT_GRACE_MS));
}

// When this page wrote the messages it sent, by client_msg_id: a failed message goes before the first one written
// after it (placeFailed), by this clock rather than the computer's.
const written = new Map<string, number>();

/** A message this page sends now (ChatView's own, or an outbox entry): its time, for placeFailed. */
export function noteWritten(id: string, at: number) {
  if (written.size >= 500) written.delete(written.keys().next().value!);
  written.set(id, at);
}

/** When a line was written, for placeFailed: an exchange's message (this page's time for one sent from here; else the
 *  computer's, two minutes' slack for its clock, so a near tie leaves the failed message below); none for other lines. */
function lineWritten(line: ChatLine): number | undefined {
  if (isRoundLine(line)) return line.lines.map(lineWritten).find((at) => at !== undefined);
  if (line.kind !== "segment" || !line.seg.user) return undefined;
  const mine = line.seg.user.client_msg_id ? written.get(line.seg.user.client_msg_id) : undefined;
  if (mine !== undefined) return mine;
  const ts = Date.parse(line.seg.user.ts ?? "");
  return Number.isNaN(ts) ? undefined : ts - 120_000;
}

/** Where failed messages go (#1122, ChatLines.placeFailed in the apps): one written before a message sent after it goes
 *  right before the first such message's exchange, so the chat reads in the order things were written. One with nothing
 *  after it, and every message still on its way, stay at the end (`rest`), in the order they were written. `before`: by
 *  the id of the line each goes before. */
export function placeFailed(lines: ChatLine[], list: OutboxEntry[]): { before: Map<string, OutboxEntry[]>; rest: OutboxEntry[] } {
  const ordered = [...list].sort((a, b) => a.at - b.at);
  const before = new Map<string, OutboxEntry[]>();
  if (!ordered.some((e) => e.state === "failed")) return { before, rest: ordered };
  const after = lines.flatMap((line) => {
    const at = lineWritten(line);
    return at === undefined ? [] : [{ id: line.id, at }];
  });
  const rest: OutboxEntry[] = [];
  for (const e of ordered) {
    const next = e.state === "failed" && !e.restored ? after.find((l) => l.at > e.at) : undefined;
    if (next) before.set(next.id, [...(before.get(next.id) ?? []), e]);
    else rest.push(e);
  }
  return { before, rest };
}

/** An uncertain send whose computer said where it is (a Claude session outside Persona's terminals, through its peer
 *  inbox): its own words, not only "not sure it arrived", so the owner knows what to do (approve it on the computer). */
const IN_DOUBT_REASONS: Record<string, string> = {
  peer_held: "lib-outbox.held_on_computer", // a bypass permissions session holds it for approval at the computer
  peer_unconfirmed: "lib-outbox.peer_unconfirmed", // handed over, not taken: held there, or dropped as a repeat
};

/** The code's own words for an uncertain send, when it has some. One the inbox read and the session did not take,
 *  relayed because the session runs a Persona plugin from before busy delivery (plugin_outdated), says that reopening
 *  the session on the computer fixes it. */
function inDoubtReason(code: unknown, relay?: unknown): string | undefined {
  if (code === "peer_unconfirmed" && relay === "plugin_outdated") return t("lib-outbox.peer_unconfirmed_old_plugin");
  const key = typeof code === "string" ? IN_DOUBT_REASONS[code] : undefined;
  return key ? t(key) : undefined;
}

function opIdReused(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409 && error.code === "op_id_reused";
}

/** Why it didn't go, in words. */
function failureText(e: unknown): string {
  if (e instanceof ApiError && e.code === "input_draft") return t("lib-outbox.input_draft");
  if (e instanceof ApiError && e.code === "dialog_open") return t("lib-outbox.dialog_open");
  if (e instanceof ApiError && e.body.delivered === "unknown") return inDoubtReason(e.code, e.body.relay_reason) ?? t("lib-outbox.delivery_unknown");
  if (opIdReused(e)) return t("lib-outbox.delivery_unknown");
  return errorText(e);
}

/** What is said of a kept entry, under its bubble and wherever it was sent from: that it did not go, and why. Of an uncertain one only what is
 *  known, in the page's current language from its code (one kept from before a reload, or from a page that only had the generic words). */
export function entryFailure(e: Pick<OutboxEntry, "error" | "code" | "inDoubt" | "relay">): string {
  if (e.inDoubt) return inDoubtReason(e.code, e.relay) ?? e.error ?? "";
  return t("chat-outboxbubbles.failed", { error: e.error ?? "" });
}

/** Held for approval on the computer (peer_held): not a failure, the owner's step there is what is left. */
export function heldOnComputer(e: Pick<OutboxEntry, "code" | "inDoubt">): boolean {
  return Boolean(e.inDoubt) && e.code === "peer_held";
}

// ── the store's side ────────────────────────────────────

function list(key: string): OutboxEntry[] {
  return getState().outbox[key] ?? [];
}

/** Keep messages until their transcript copy arrives, they expire, or the user deletes them. */
function write(key: string, next: OutboxEntry[]) {
  if (conversationKeyDeleted(key)) return;
  const before = list(key);
  setOutbox(key, next);
  for (const e of before) if (!next.some((x) => x.id === e.id)) forgetOutgoing(key, e.id);
  for (const e of next) {
    const previous = before.find((x) => x.id === e.id);
    if (previous === e) continue; // another tab may already have settled this entry
    if (e.state === "sent" && previous) acceptOutgoing(key, e.id, e.acceptedAt ?? e.at);
    else keepOutgoing(key, e);
  }
}

function update(key: string, id: string, patch: Partial<OutboxEntry>) {
  write(key, list(key).map((e) => (e.id === id ? { ...e, ...patch } : e)));
}

function retireOutgoing(key: string, id: string) {
  const entries = list(key);
  const remaining = entries.filter((entry) => entry.id !== id);
  if (remaining.length < entries.length) write(key, remaining);
  else forgetOutgoing(key, id);
}

const claimedBy = new Map<string, Set<string>>();

/** A fresh page for the tests: which transcript lines answered a sent message is kept for as long as the page runs
 *  (one answers no later message with the same words), so cases with the same chat and line ids start without it. */
export function resetOutboxClaimsForTests() {
  claimedBy.clear();
}

/** Drops what the transcript now has (ChatView calls it with the latest user messages and the tagged items). */
export function settleOutbox(mid: string, sid: string, users: Seen[]) {
  const key = outboxKey(mid, sid);
  const before = list(key);
  if (!before.length) return;
  const claimed = claimedBy.get(key) ?? new Set<string>();
  claimedBy.set(key, claimed);
  const after = settle(before, users, Date.now(), claimed);
  if (after.length !== before.length) {
    for (const e of before) if (!after.includes(e) && arrived(e, users)) settleMessageEcho(mid, sid, e.id);
    write(key, after);
  }
}

/** Transient transport gap, or a message rejected before delivery while the assistant manager restarts (the hub releases the op id). */
export function isMessageSendRetryable(err: unknown): boolean {
  return isTransient(err) || (err instanceof ApiError && err.status === 503 && err.code === "assistant_offline" && err.body.delivered === "none");
}

/** A failed entry's fields for the error its send ended with. */
function failedWith(err: unknown): Pick<OutboxEntry, "state" | "error" | "code" | "clearable" | "newId" | "inDoubt" | "relay"> {
  const inDoubt = (err instanceof ApiError && err.body.delivered === "unknown") || opIdReused(err);
  const relay = err instanceof ApiError && typeof err.body.relay_reason === "string" ? err.body.relay_reason : undefined;
  return {
    relay,
    // the hub stopped waiting (delivered "unknown"): it may have gone in, and its copy in the transcript settles it (settle)
    inDoubt,
    state: "failed",
    error: failureText(err),
    code: err instanceof ApiError ? err.code : undefined,
    clearable: err instanceof ApiError && err.code === "input_draft" && typeof err.body.clearable === "string" ? err.body.clearable : undefined,
    // A definite answer stays on this id, so its ordinary Retry is another operation. An uncertain send has no Retry:
    // Check queries the original operation instead (a network gap or released assistant_offline still retries with the same id).
    newId: !inDoubt && !isMessageSendRetryable(err),
  };
}

/** A message this conversation's own composer sent that did not go (ChatView): from now on a failed bubble here, with
 *  why, "Retry" and "Delete", where it was sent; the box stays empty (#1122). */
export function keepFailed(mid: string, sid: string, sent: OutgoingMessage, err: unknown) {
  const key = outboxKey(mid, sid);
  const failure = failedWith(err);
  write(key, [...list(key).filter((e) => e.id !== sent.id), { ...sent, ...failure }]);
  return failure;
}

// ── kept across reloads ─────────────────────────────────

const KEPT_PREFIX = "outbox-msg:";
const keptKey = (key: string, id: string) => `${KEPT_PREFIX}${key}/${id}`;
type Outgoing = Pick<OutboxEntry, "id" | "text" | "images" | "at" | "launcher" | "model"> & Partial<Pick<OutboxEntry, "newId" | "inDoubt" | "error" | "code" | "state" | "wordsOnly" | "acceptedAt" | "clearable" | "relay" | "applySwitch" | "deliveryMode" | "slashCommand">>;

/** Keeps one message's words until its transcript copy arrives (pictures are not kept: they would fill the
 *  storage). Storage can be full or refused; the message then lasts only as long as the page. */
export function keepOutgoing(key: string, e: Outgoing) {
  if (conversationKeyDeleted(key)) return;
  if (!e.text.trim()) return;
  try {
    storeValue(keptKey(key, e.id), JSON.stringify({ id: e.id, text: e.text, at: e.at, launcher: e.launcher, model: e.model, applySwitch: e.applySwitch, deliveryMode: e.deliveryMode, slashCommand: e.slashCommand, newId: e.newId, inDoubt: e.inDoubt, error: e.error, code: e.code, relay: e.relay, state: e.state, acceptedAt: e.acceptedAt, wordsOnly: e.wordsOnly, clearable: e.clearable, images: e.images.length }));
  } catch {
    // only this page's copy then
  }
}

/** HTTP acceptance keeps the bubble pending across reloads, but never revives a copy already settled by an echo
 *  (possibly in another tab) before the HTTP response arrived. */
export function acceptOutgoing(key: string, id: string, acceptedAt = Date.now()) {
  if (conversationKeyDeleted(key)) return;
  // Navigation can restore the message while its original page's POST is still open. Update that existing bubble
  // too; the original component's setPending no longer reaches it. An already settled entry stays absent.
  const entries = list(key);
  if (entries.some((e) => e.id === id && e.state !== "sent")) {
    setOutbox(key, entries.map((e) => e.id === id ? { ...e, state: "sent", acceptedAt, error: undefined, code: undefined, clearable: undefined, newId: undefined, inDoubt: undefined, applySwitch: undefined } : e));
  }
  try {
    const saved = storedValue(keptKey(key, id));
    if (saved === null) return;
    storeValue(keptKey(key, id), JSON.stringify({ ...JSON.parse(saved), state: "sent", acceptedAt, error: undefined, code: undefined, newId: undefined, inDoubt: undefined, applySwitch: undefined }));
  } catch {
    // storage unavailable: keep only the current page's bubble
  }
}

export function forgetOutgoing(key: string, id: string) {
  try {
    removeStoredValue(keptKey(key, id));
  } catch {
    // nothing to clear
  }
}

function keptEntries(key: string): (Omit<Outgoing, "images"> & { lostImages: boolean })[] {
  const out: (Omit<Outgoing, "images"> & { lostImages: boolean })[] = [];
  try {
    const prefix = keptKey(key, "");
    for (let i = 0; i < localStorage.length; i++) {
      const name = localStorage.key(i);
      if (!name?.startsWith(prefix)) continue;
      const { images, ...k } = JSON.parse(storedValue(name) ?? "null") as Omit<Outgoing, "images"> & { images?: number };
      if (k.id && typeof k.text === "string") out.push({ ...k, lostImages: Boolean(images) });
    }
  } catch {
    // storage unavailable or an unreadable entry: nothing to bring back
  }
  return out;
}

const restored = new Set<string>();

/** After a verified read, restore accepted and refused messages and check interrupted operations by ID.
 *  `inFlight`: ids this page is sending right now, which already have their bubble. */
export function restoreOutbox(mid: string, sid: string, inFlight: string[] = []) {
  if (conversationDeleted(mid, sid)) return;
  const key = outboxKey(mid, sid);
  const first = !restored.has(key);
  restored.add(key);
  const back = keptEntries(key).filter((k) => {
    // Only the first visit recovers unconfirmed/failed sends. A later transcript update must not turn another tab's
    // live POST into a failed bubble with Retry. Accepted messages can return whenever this conversation is revisited.
    if (k.state !== "sent" && !first) return false;
    if (inFlight.includes(k.id) || list(key).some((e) => e.id === k.id)) return false;
    // Preserve the original grace across reloads: a transcript may never echo a command verbatim, and retaining it
    // indefinitely would leave a stale pending bubble and stored text forever. Unconfirmed sends still need Retry.
    if (k.state === "sent" && Date.now() - (k.acceptedAt ?? k.at) >= SENT_GRACE_MS) {
      forgetOutgoing(key, k.id);
      return false;
    }
    return true;
  });
  if (!back.length) return;
  const entries = back.map(({ lostImages, ...k }): OutboxEntry => {
    const sent = k.state === "sent";
    const interrupted = k.state === "sending";
    return { ...k, images: [], state: sent ? "sent" : "failed", restored: true,
      inDoubt: interrupted || k.inDoubt, code: sent ? undefined : k.code,
      error: sent ? undefined : lostImages ? t("lib-outbox.not_confirmed_images") : k.error ?? t("lib-outbox.not_confirmed") };
  });
  setOutbox(key, [...list(key), ...entries]);
  // Let the synchronous transcript check claim its echoes first. Unknown
  // operations are read by their original ID, never reposted on restore.
  for (const entry of entries) {
    if (entry.inDoubt) queueMicrotask(() => { void checkOutbox(mid, sid, entry.id); });
  }
}

/** A fresh page for the tests: every conversation can restore its unconfirmed messages once again. */
export function resetRestoredForTests() {
  restored.clear();
}

interface MessageReply extends KeptReply {
  session?: Session;
  launcher_note?: string;
  waits_on_computer?: boolean;
  delivered_as?: string;
  relay_reason?: string;
}

/**
 * What to tell you when your own message to a Claude with Persona's plugin went through its message inbox instead of
 * as your input: the Agent may not
 * take it as your approval. Nothing when it went in as your input, or when the session has no plugin (it always used
 * the inbox there, and its row says so).
 */
function relayNotice(reply?: MessageReply): string | undefined {
  if (reply?.delivered_as !== "relayed") return undefined;
  switch (reply.relay_reason) {
    case "busy":
      return t("lib-outbox.relayed_busy");
    case "plugin_outdated":
      return t("lib-outbox.relayed_old_plugin");
    case "plugin_unavailable":
    case "plugin_refused":
    case "plugin_unconfirmed":
      return t("lib-outbox.relayed_plugin");
  }
  return undefined;
}

const RETRYABLE_REUSED_CODES = new Set(["assistant_offline", "effort_change_pending", "ultracode_pending"]);

function notifyRechecks(key: string) {
  for (const recheck of [...(rechecks.get(key) ?? [])]) {
    try { recheck(); } catch {
      // A view that closed cannot refresh; the other views still can, and the next visit reconciles the same entry.
    }
  }
}

async function reconcileReusedOp(
  mid: string,
  sid: string,
  id: string,
  clearDraft: string | undefined,
  flight: ReturnType<typeof beginMessageSend>,
  reusedRetried: boolean,
): Promise<boolean> {
  const key = outboxKey(mid, sid);
  let op: ClientOperation;
  try {
    op = await api<ClientOperation>(`/ops/${encodeURIComponent(id)}`, flight.request);
  } catch {
    if (!flight.current()) return false;
    if (flight.echoed()) return true;
    flight.finish("unknown");
    update(key, id, { state: "failed", inDoubt: true, newId: false, code: undefined, error: t("lib-outbox.delivery_unknown") });
    notifyRechecks(key);
    return false;
  }
  if (!flight.current()) return false;
  if (flight.echoed()) return true;
  if (!messageOperation(op, mid, sid, id)) {
    flight.finish("unknown");
    update(key, id, { state: "failed", inDoubt: true, newId: false, code: undefined, error: t("lib-outbox.delivery_unknown") });
    notifyRechecks(key);
    return false;
  }
  if (op.state === "done") {
    flight.finish(acceptOperation(mid, sid, id, op));
    notifyRechecks(key);
    return true;
  }
  if (op.state === "failed") {
    const failure = decodeOperationResult(op);
    if (!reusedRetried && failure.delivered === "none" && failure.code && RETRYABLE_REUSED_CODES.has(failure.code)) {
      flight.finish("failed");
      const current = list(key).find((x) => x.id === id);
      if (!current) return false;
      const next: OutboxEntry = {
        ...current,
        id: uuid(),
        newId: false,
        inDoubt: false,
        applySwitch: undefined,
        state: "sending",
        error: undefined,
        code: undefined,
        clearable: undefined,
        acceptedAt: undefined,
        at: Date.now(),
      };
      const nextFlight = beginMessageSend(mid, sid, next.id, next.text);
      noteWritten(next.id, next.at);
      write(key, list(key).map((x) => (x.id === id ? next : x)));
      return deliverQueued(mid, sid, next, clearDraft, nextFlight, true);
    }
    flight.finish("failed");
    update(key, id, { state: "failed", inDoubt: false, newId: true, error: failure.error, code: failure.code, clearable: failure.clearable });
    notifyRechecks(key);
    return false;
  }
  // pending or unknown: keep the original id in doubt with Check, never blind-resend.
  flight.finish("unknown");
  update(key, id, { state: "failed", inDoubt: true, newId: false, code: undefined, error: t("lib-outbox.delivery_unknown") });
  notifyRechecks(key);
  return false;
}

type OutgoingMessage = Pick<OutboxEntry, "id" | "text" | "images" | "at" | "launcher" | "model" | "applySwitch" | "deliveryMode" | "slashCommand">;
type DeliveryOutcome =
  | { kind: "accepted"; acceptedAt: number; reply: MessageReply | undefined }
  | { kind: "kept" }
  | { kind: "failed"; error: unknown; inDoubt: boolean }
  | { kind: "refused"; error: ApiError }
  | { kind: "handled"; sent: boolean };
type DeliverySource =
  | { kind: "composer"; onRetired: () => void; restoreDraft: (error: ApiError) => boolean }
  | { kind: "outbox"; reusedRetried: boolean };

/** The composer draws its own optimistic bubble. The outbox retains its payload while delivery is in flight. */
export function sendComposerMessage(
  mid: string, sid: string, entry: OutgoingMessage,
  options: { clearDraft?: string; onSending: () => void; onRetired: () => void; restoreDraft: (error: ApiError) => boolean },
): Promise<DeliveryOutcome> {
  const flight = beginMessageSend(mid, sid, entry.id, entry.text);
  noteWritten(entry.id, entry.at);
  options.onSending();
  keepOutgoing(outboxKey(mid, sid), { ...entry, state: "sending" });
  return deliver(mid, sid, entry, options.clearDraft, flight, {
    kind: "composer", onRetired: options.onRetired, restoreDraft: options.restoreDraft,
  });
}

async function deliverQueued(
  mid: string, sid: string, entry: OutboxEntry, clearDraft: string | undefined,
  flight: ReturnType<typeof beginMessageSend>, reusedRetried = false,
): Promise<boolean> {
  const outcome = await deliver(mid, sid, entry, clearDraft, flight, { kind: "outbox", reusedRetried });
  return outcome.kind === "handled" ? outcome.sent : outcome.kind === "accepted" || outcome.kind === "kept";
}

async function deliver(
  mid: string, sid: string, e: OutgoingMessage, clearDraft: string | undefined,
  flight: ReturnType<typeof beginMessageSend>, source: DeliverySource,
): Promise<DeliveryOutcome> {
  const key = outboxKey(mid, sid);
  try {
    // A transport gap retries the operation with the same client message ID.
    const reply = await apiOp<MessageReply | undefined>(`${sessionPath(mid, sid)}/messages`, {
      ...flight.request,
      method: "POST",
      opId: e.id,
      retry: isMessageSendRetryable,
      json: {
        text: e.text,
        images: e.images.length ? e.images : undefined,
        client_msg_id: e.id,
        launcher: e.launcher || undefined,
        model: e.model || undefined,
        clear_draft: clearDraft,
        apply_switch: e.applySwitch || undefined,
        delivery_mode: e.deliveryMode,
        slash_command: e.slashCommand,
      },
    });
    if (!flight.current()) return { kind: "handled", sent: true };
    assertDelivered(reply);
    if (isKept(reply)) {
      // The durable queue owns delivery and cancellation from here.
      flight.finish("kept");
      if (source.kind === "composer") source.onRetired();
      recordKept(mid, sid, e.id, reply);
      return { kind: "kept" };
    }
    flight.finish("delivered");
    const acceptedAt = Date.now();
    acceptOutgoing(key, e.id, acceptedAt);
    if (source.kind === "outbox") showLauncherNote(`${mid}/${sid}`, reply?.launcher_note);
    if (reply?.waits_on_computer) toast(t("lib-outbox.waits_on_computer"), "info");
    const relayed = relayNotice(reply);
    if (relayed) toast(relayed, "info");
    return { kind: "accepted", acceptedAt, reply };
  } catch (err) {
    if (!flight.current()) return { kind: "handled", sent: source.kind === "composer" };
    if (flight.echoed()) return { kind: "handled", sent: true };
    if (source.kind === "outbox" && opIdReused(err)) {
      const sent = await reconcileReusedOp(mid, sid, e.id, clearDraft, flight, source.reusedRetried);
      return { kind: "handled", sent };
    }
    flight.finish("failed");
    if (source.kind === "composer") {
      source.onRetired();
      if (err instanceof ApiError && err.body.delivered === "none" && source.restoreDraft(err)) {
        retireOutgoing(key, e.id);
        return { kind: "refused", error: err };
      }
      const failure = keepFailed(mid, sid, e, err);
      return { kind: "failed", error: err, inDoubt: Boolean(failure.inDoubt) };
    }
    const failure = failedWith(err);
    update(key, e.id, failure);
    return { kind: "failed", error: err, inDoubt: Boolean(failure.inDoubt) };
  } finally {
    flight.finish();
  }
}

/** Shows the message in that conversation and sends it; false when it didn't go (the bubble says why). */
export function sendToSession(mid: string, sid: string, out: { text: string; images?: OutboxImage[] }, opts: { launcher?: string; model?: string } = {}): Promise<boolean> {
  return queueToSession(mid, sid, out, opts).sent;
}

/** sendToSession, also naming the entry it made: for a caller that follows it. */
export function queueToSession(mid: string, sid: string, out: { text: string; images?: OutboxImage[] }, opts: { launcher?: string; model?: string } = {}): { id: string; sent: Promise<boolean> } {
  const key = outboxKey(mid, sid);
  const e: OutboxEntry = { id: uuid(), text: out.text, images: out.images ?? [], at: Date.now(), state: "sending", launcher: opts.launcher, model: opts.model };
  const flight = beginMessageSend(mid, sid, e.id, e.text);
  noteWritten(e.id, e.at);
  write(key, [...list(key), e]);
  return { id: e.id, sent: deliverQueued(mid, sid, e, undefined, flight) };
}

/** One entry of a conversation's outbox, as it stands. */
export function outboxEntry(mid: string, sid: string, id: string): OutboxEntry | undefined {
  return list(outboxKey(mid, sid)).find((e) => e.id === id);
}

interface ClientOperation {
  id?: string;
  kind?: string;
  target?: { path?: string };
  state?: string;
  result?: { status?: number; body?: string };
}

export type OutboxCheck = "applied" | "not_applied" | "unknown" | "stale";
const checks = new Map<string, Promise<OutboxCheck>>();
const rechecks = new Map<string, Set<() => void>>();

/** Every mounted view of a conversation receives late Check refreshes, including for a Check started before a leave
 *  and return. Each cleanup removes only its own registration, leaving other mounted views registered. */
export function registerOutboxRecheck(mid: string, sid: string, recheck: () => void): () => void {
  const key = outboxKey(mid, sid);
  const mounted = rechecks.get(key) ?? new Set<() => void>();
  mounted.add(recheck);
  rechecks.set(key, mounted);
  return () => {
    mounted.delete(recheck);
    if (!mounted.size && rechecks.get(key) === mounted) rechecks.delete(key);
  };
}

function messageOperation(op: ClientOperation, mid: string, sid: string, id: string): boolean {
  // Go stores r.URL.Path, already decoded once. Compare the raw ids directly: decoding the receipt again would turn a
  // literal "%2F" in an id into a slash. Also accept the previously encoded form for compatibility.
  const decoded = `/api/v1/sessions/${mid}/${sid}/messages`, encoded = `/api/v1${sessionPath(mid, sid)}/messages`;
  return op.id?.toLowerCase() === id.toLowerCase() && op.kind === "message" && (op.target?.path === decoded || op.target?.path === encoded);
}

function savedOperationBody(op: ClientOperation): { status: number; body: Record<string, unknown> } | undefined {
  const saved = op.result;
  if (!saved?.body || typeof saved.status !== "number") return undefined;
  try {
    const bytes = Uint8Array.from(atob(saved.body), (c) => c.charCodeAt(0));
    const body = JSON.parse(new TextDecoder().decode(bytes)) as Record<string, unknown> | null;
    if (body) return { status: saved.status, body };
  } catch {
    // Receipts can lack a readable response body.
  }
}

function recordKept(mid: string, sid: string, id: string, reply: KeptReply | undefined) {
  retireOutgoing(outboxKey(mid, sid), id);
  showKept(mid, sid, reply?.undelivered);
}

function acceptOperation(mid: string, sid: string, id: string, op: ClientOperation): "kept" | "delivered" {
  const reply = savedOperationBody(op)?.body as KeptReply | undefined;
  if (isKept(reply)) {
    recordKept(mid, sid, id, reply);
    return "kept";
  }
  acceptOutgoing(outboxKey(mid, sid), id);
  return "delivered";
}

/** Decodes the saved HTTP response on a definite client_ops receipt without exposing operation internals. */
function decodeOperationResult(op: ClientOperation): Pick<OutboxEntry, "error" | "code" | "clearable"> & { delivered?: string } {
  const saved = savedOperationBody(op);
  if (!saved) return { error: t("lib-outbox.delivery_failed"), code: undefined };
  const { body, status } = saved;
  const message = typeof body.error === "string" && body.error ? body.error : `HTTP ${status}`;
  const err = new ApiError(status, message, body);
  return {
    error: failureText(err),
    code: err.code,
    clearable: err.code === "input_draft" && typeof body.clearable === "string" ? body.clearable : undefined,
    delivered: typeof body.delivered === "string" ? body.delivered : undefined,
  };
}

/** The original HTTP reason on a definite receipt, without putting the operation's internals in the bubble. */
function operationFailure(op: ClientOperation): Pick<OutboxEntry, "error" | "code" | "clearable"> {
  const { error, code, clearable } = decodeOperationResult(op);
  return { error, code, clearable };
}

/** Read-only reconciliation of an uncertain send: query its original operation, then let the open transcript's ordinary
 *  echo check run. Only a saved success or a reliable echo settles it; only a saved definite failure brings Retry back. */
export function checkOutbox(mid: string, sid: string, id: string): Promise<OutboxCheck> {
  const key = outboxKey(mid, sid), checkKey = `${key}/${id}`;
  const existing = checks.get(checkKey);
  if (existing) return existing;
  const e = list(key).find((x) => x.id === id);
  if (!e || e.state !== "failed" || !e.inDoubt) return Promise.resolve("stale");
  const token = getToken(), tokenOwner = credentialOwner();
  const current = () => credentialOwner() === tokenOwner && getToken() === token && list(key).find((x) => x.id === id) === e;
  const reread = () => {
    if (!current()) return;
    // Snapshot the registrations: views mounted or unmounted by a reload take part in the next Check, not this one.
    for (const recheck of [...(rechecks.get(key) ?? [])]) {
      try { recheck(); } catch {
        // A view that closed cannot refresh; the other views still can, and the next visit reconciles the same entry.
      }
    }
  };
  const run = (async (): Promise<OutboxCheck> => {
    let op: ClientOperation;
    try {
      op = await api<ClientOperation>(`/ops/${encodeURIComponent(id)}`, { token, tokenOwner, isAuthContextCurrent: current });
    } catch {
      if (!current()) return "stale";
      reread(); // A missing receipt (404 included) proves nothing; a transcript copy may still settle the message.
      return "unknown";
    }
    if (!current()) return "stale";
    if (!messageOperation(op, mid, sid, id)) {
      reread();
      return "unknown";
    }
    if (op.state === "done") {
      reread();
      if (!current()) return "stale";
      acceptOperation(mid, sid, id, op);
      return "applied";
    }
    if (op.state === "failed") {
      reread();
      if (!current()) return "stale";
      update(key, id, { inDoubt: false, newId: true, ...operationFailure(op) });
      return "not_applied";
    }
    reread(); // pending and unknown stay uncertain: never a new message id, never an ordinary Retry.
    return "unknown";
  })();
  checks.set(checkKey, run);
  const forget = () => { if (checks.get(checkKey) === run) checks.delete(checkKey); };
  void run.then(forget, forget);
  return run;
}

/** A message that already went in another way (the prompt that started a conversation): its bubble until the transcript has it. */
export function noteSent(mid: string, sid: string, out: { text: string; images?: OutboxImage[] }) {
  const key = outboxKey(mid, sid);
  write(key, [...list(key), { id: uuid(), wordsOnly: true, text: out.text, images: out.images ?? [], at: Date.now(), state: "sent" }]);
}

export function retryOutbox(mid: string, sid: string, id: string, clearDraft?: string): Promise<boolean> {
  return retryOutboxEntry(mid, sid, id, clearDraft).sent;
}

/** retryOutbox, also naming the entry the retry is (a new id only after a definite answer). */
export function retryOutboxEntry(mid: string, sid: string, id: string, clearDraft?: string): { id: string; sent: Promise<boolean> } {
  const key = outboxKey(mid, sid);
  const e = list(key).find((x) => x.id === id);
  if (!e || e.state !== "failed") return { id, sent: Promise.resolve(false) };
  // Every entry point is held to the same rule: an uncertain send is checked, never posted again under a new id.
  if (e.inDoubt) return { id, sent: checkOutbox(mid, sid, id).then((result) => result === "applied") };
  // A gap the hub never answered is retried with the same id (the hub does it at most once). A definite answer stays
  // on the old receipt, so this ordinary Retry is a new operation (and drops stale one-shot dispatch guards).
  const freshId = Boolean(e.newId);
  const next: OutboxEntry = {
    ...e,
    id: freshId ? uuid() : e.id,
    newId: false,
    applySwitch: freshId ? undefined : e.applySwitch,
    state: "sending",
    error: undefined,
    code: undefined,
    acceptedAt: undefined,
    at: Date.now(),
  };
  const flight = beginMessageSend(mid, sid, next.id, next.text);
  noteWritten(next.id, next.at);
  write(key, list(key).map((x) => (x.id === id ? next : x)));
  return { id: next.id, sent: deliverQueued(mid, sid, next, clearDraft, flight) };
}

/** Drops one message from the conversation's outbox, and its copy kept for reloads; nothing is sent. A failed one is
 *  only on this device, so this is its Delete (#4626). Returns what puts it back where it was (Undo), nothing when it
 *  was not there. */
export function discardOutbox(mid: string, sid: string, id: string): (() => void) | undefined {
  const key = outboxKey(mid, sid);
  const before = list(key);
  const at = before.findIndex((e) => e.id === id);
  if (at < 0) return undefined;
  const gone = before[at];
  write(key, before.filter((e) => e.id !== id));
  return () => {
    const now = list(key);
    if (now.some((e) => e.id === gone.id)) return;
    write(key, [...now.slice(0, at), gone, ...now.slice(at)]);
  };
}

/**
 * "Ask Persona": the text goes to Persona's main conversation (AppModel.askPersona), which opens at once with the message
 * on its way; with no main conversation yet, this one starts it (and becomes it). Throws only when starting fails.
 */
export async function askPersona(text: string): Promise<void> {
  let a = getState().assistant;
  if (!a?.main) {
    await refreshAssistant().catch(() => {});
    a = getState().assistant;
  }
  const chosen = chosenManager() ?? undefined;
  if (a?.main) {
    void sendToMain(a.machine_id, a.main, text);
    return;
  }
  const r = await startConversation({ prompt: text, main: true });
  // the manager the page showed when it started (it named that one): the conversation's requests go there
  noteConversation(r.session.session_id, chosen);
  noteSent(r.session.machine_id, r.session.session_id, { text });
  void refreshAssistant().catch(() => {});
  navigate({ name: "persona" });
}

/**
 * askPersona that only writes: the text waits, unsent, in the box of Persona's main conversation, which opens so the
 * owner can read, change and send it; with no main conversation yet, in the box that starts one. What the box holds
 * stays, with the text under it, and a text already there is not added again. Nothing is sent. Returns that box's key.
 */
export async function prefillPersona(text: string): Promise<string> {
  let a = getState().assistant;
  if (!a?.main) {
    await refreshAssistant().catch(() => {});
    a = getState().assistant;
  }
  const machine = mainConversationMachine(a);
  const key = a?.main && machine ? conversationKey(machine, a.main) : newMainDraft();
  if (!splitComposerDraft(storedDraft(key)).text.includes(text.trim())) sendDraft(key, { type: "append", text });
  navigate({ name: "persona" });
  return key;
}

/** Opens owner's main conversation (owner none: the default's) and sends text there with the launcher and model picked
 *  for it. */
function sendToMain(mid: string, sid: string, text: string): Promise<boolean> {
  navigate({ name: "persona" });
  const key = outboxKey(mid, sid);
  return sendToSession(mid, sid, { text }, { launcher: pickedLauncher(key), model: pickedModel(key) });
}

onConversationDeleted((mid, sid) => {
  const key = outboxKey(mid, sid);
  for (const entry of keptEntries(key)) forgetOutgoing(key, entry.id);
  restored.delete(key);
});
