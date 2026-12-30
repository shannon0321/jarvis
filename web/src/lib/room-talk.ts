// What is said in a shared chat and what its owner does there (server/internal/assistant/rooms): its lines a page at a time,
// read again when the room's `rev` grows, the owner's own lines on their way to the server, and every change of a room.
// lib/rooms.ts has the rooms themselves; this loads with the chat's pages.
import { useCallback, useEffect, useMemo, useSyncExternalStore } from "react";
import { t } from "../i18n";
import { api, apiBlob, ApiError, credentialOwner, enc, errorText, isTransient, onCredentialChange } from "./api";
import { imagePayload } from "./attachments";
import { BASE } from "./base";
import { keepChoice, storedValue } from "./compatibility";
import { credentialEpoch } from "./credential-epoch";
import { issueScopedDevice, revokeDeviceToken } from "./devices";
import { uuid } from "./format";
import { shownManager } from "./manager-choice";
import { xhrPost } from "./progress-post";
import { isGroup, readersOf, roomName } from "./rooms";
import { sameValue } from "./stable-lines";
import { onAppSocket } from "./store";
import type { RoomAnswer, RoomAskState, RoomAttachment, RoomExchangeAction, RoomLine, RoomRow, RoomTaskSummary, RoomTop } from "./types";
import { boolean, id, list, oneOf, positive, record, sequence, shape, string } from "./wire-guards";

const PAGE = 50;
/** How long after each failed try a line of ours is sent again by itself; then it says why and waits for the owner. */
const RETRY_MS = [1_000, 3_000, 9_000];

// The login this page starts with is looked at here: only a later one counts as another below.
if (typeof localStorage !== "undefined") credentialOwner();

const roomPath = (room: string, rest = "") => `/rooms/${enc(room)}${rest}`;
const unreadable = () => new Error(t("lib-api.server_error"));
const newId = (prefix: "room" | "line") => `${prefix}_${uuid().replaceAll("-", "").slice(0, 24)}`;

export const roomAttachment = (room: string, line: string, index: number, inline = false, signal?: AbortSignal) =>
  apiBlob(roomPath(room, "/lines/" + enc(line) + "/attachments/" + index + (inline ? "?inline=1" : "")), { signal });

// ---- lines ----

export const isRoomTaskSummary = shape<RoomTaskSummary>({
  room_task_id: id, creator_side: id, title: string, goal: string, acceptance: string, state: id, rev: sequence, updated_seq: sequence,
  steps: list(shape<RoomTaskSummary["steps"][number]>({
    side: id, step_id: id, version: sequence, public_title: string, state: id, updated_seq: sequence,
  }, { local_todo_id: id })),
}, {
  sync_status: oneOf("synced", "syncing", "failed"), last_synced_at: string, delivery_error: string,
  exchange_line_id: id, exchange_repeated: boolean, exchange_stopped: boolean,
  next_actor: shape<NonNullable<RoomTaskSummary["next_actor"]>>({ side: id, kind: oneOf("assistant", "human") }),
  next_action: string, result: string, read_only: boolean,
});

const isLine = shape<Omit<RoomLine, "ask">>(
  { id, kind: id, side: id, at: string, body: record },
  { seq: sequence, assistant: boolean, held: string, leaves_at: string, todo_id: string, reply_to: id, human_mentions: list(id),
    room_task: isRoomTaskSummary, exchange_repeated: boolean, exchange_stopped: boolean },
);

const isAttachments = list(shape<RoomAttachment>({ name: id, mime: id, size: positive }));
const isAskState = shape<RoomAskState>({
  answers: list(shape<RoomAnswer>({ side: id, yes: boolean, at: string }, { note: string, person: boolean })),
  missing: list(id), over: boolean, agreed: boolean,
});
const isTop = shape<RoomTop>({
  ask: id, text: string, at: string, done: sequence, all: sequence,
  cards: list(shape<RoomTop["cards"][number]>({ card: id, title: string, state: string, side: id })),
});

interface Page { lines: RoomLine[]; more: boolean; /** What was agreed last: a group's newest page. */ top?: RoomTop }

/** A line, read at the boundary: what it says of its question is left out where that cannot be read. */
function readLine(value: unknown): RoomLine | undefined {
  if (!isLine(value) || value.body.room_task_id !== undefined && !id(value.body.room_task_id)) return;
  let line: RoomLine = value.ask === undefined || isAskState(value.ask) ? value as RoomLine : { ...value, ask: undefined };
  // Never filter individual entries: the array index identifies the bytes on the server.
  if (line.body.attachments !== undefined && !isAttachments(line.body.attachments)) {
    line = { ...line, body: { ...line.body, attachments: undefined } };
  }
  return line;
}

/** A page of lines (assistantwire.RoomLines), read at the boundary: a line that cannot be read is left out, and so is what
 *  a question or the strip says where that cannot. */
export function decodeRoomLines(value: unknown): Page | undefined {
  if (!record(value) || !Array.isArray(value.lines) || !boolean(value.more)) return;
  const lines = value.lines.flatMap((line) => readLine(line) ?? []);
  return { lines, more: value.more, ...(isTop(value.top) && { top: value.top }) };
}

/** A line as a page shows it: the server's, or one of ours it does not have yet. */
export type TalkLine = RoomLine & {
  /** Not on the server: being asked right now (`busy`), about to be asked again, or `failed` with why. */
  sending?: { files?: File[]; progress?: number; busy: boolean; failed?: string; uncertain?: boolean };
};

export interface RoomCard { card: string; title: string; state: string }
const isCard = shape<RoomCard>({ card: id, title: string, state: string });
/** The task card a line writes, if it is one this version can read. */
export const cardOf = (line: RoomLine): RoomCard | undefined => line.kind === "task" && isCard(line.body) ? line.body : undefined;
export interface RoomQuestion {
  question: string;
  /** What holds when everybody says yes. */
  if_yes?: string;
  /** The sides asked. */
  people: string[];
  until?: string;
}
const isQuestion = shape<RoomQuestion>({ question: string, people: list(id) }, { if_yes: string, until: string });
/** The question a line asks, if it is one this version can read; what holds of it is the line's `ask`. */
export const questionOf = (line: RoomLine): RoomQuestion | undefined => line.kind === "ask" && isQuestion(line.body) ? line.body : undefined;
/** The words of a said line ("" for any other). */
export const saidText = (line: RoomLine): string => line.kind === "said" && string(line.body.text) ? line.body.text : "";

/** The lines as the chat shows them: a task card stands where it first appeared and reads as its newest line; one taken away is gone. */
export function foldCards(lines: readonly TalkLine[]): TalkLine[] {
  const key = (line: TalkLine, card: RoomCard) => `${line.side}\n${card.card}`;
  const newest = new Map<string, TalkLine>();
  for (const line of lines) {
    const card = cardOf(line);
    if (card) newest.set(key(line, card), line);
  }
  const placed = new Set<string>();
  return lines.flatMap((line) => {
    const card = cardOf(line);
    if (!card) return [line];
    const at = key(line, card);
    if (placed.has(at)) return [];
    placed.add(at);
    const now = newest.get(at)!;
    if (cardOf(now)!.state === "gone") return [];
    return [now === line ? line : { ...now, id: line.id, seq: line.seq, at: line.at }];
  });
}

/** Who reads a line to everybody, in a few words: "Bob & Kira", or "All 5 people", the owner among them. Here rather than
 *  with the chat's name (rooms.ts): only the chat's own pages say it, so its words load with them. */
export const audienceName = (room: RoomRow): string => isGroup(room) ? t("rooms.all_people", { count: readersOf(room).length + 1 }) : roomName(room);

// ---- the lines of each room ----

interface Talk extends Page {
  /** The room revision requested, cleared on failure. */
  rev?: number;
  loading?: { again: boolean; taken: Set<string> };
  older?: { before: number; promise: Promise<boolean> };
  error?: string;
  olderError?: string;
}
const NO_TALK: Talk = { lines: [], more: false };
const talks = new Map<string, Talk>();
const listeners = new Map<string, Set<() => void>>();

function change(room: string, patch: Partial<Talk>): void {
  talks.set(room, { ...(talks.get(room) ?? NO_TALK), ...patch });
  listeners.get(room)?.forEach((listener) => listener());
}

const firstSeq = (lines: readonly RoomLine[]) => lines.find((line) => line.seq !== undefined)?.seq;

/** Keep the prefix only across a shared numbered line or consecutive numbers. An older read belongs
 *  to the boundary it extends, including when the newest page changes during that read. */
function merge(held: Talk, page: Page): Partial<Talk> {
  const known = new Map(held.lines.map((line) => [line.id, line]));
  const first = firstSeq(page.lines);
  const last = held.lines.findLast((line) => line.seq !== undefined)?.seq;
  const overlaps = page.lines.some(({ id, seq }) => seq !== undefined && known.get(id)?.seq === seq);
  const joins = first !== undefined && (last === first - 1 || overlaps);
  const prefix = joins ? held.lines.filter((line) => line.seq !== undefined && line.seq < first) : [];
  const lines = prefix.concat(page.lines.map((line) => {
    const was = known.get(line.id);
    if (was && sameValue(was, line)) return was;
    const files = was && heldFiles.get(was);
    if (files && line.seq === undefined) heldFiles.set(line, files);
    return line;
  }));
  return {
    lines, more: prefix.length ? held.more : page.more,
    top: sameValue(held.top, page.top) ? held.top : page.top,
    ...(firstSeq(lines) !== firstSeq(held.lines) && { older: undefined, olderError: undefined }),
  };
}

/** Reads the newest lines of `room`; a call while one is out has it read once more. */
export async function readRoom(room: string, rev?: number): Promise<void> {
  const out = talks.get(room)?.loading;
  if (out) {
    out.again = true;
    if (rev !== undefined) change(room, { rev });
    return;
  }
  const read = { again: false, taken: new Set<string>() };
  change(room, { loading: read, rev });
  const current = () => talks.get(room)?.loading === read;
  do {
    read.again = false;
    read.taken.clear();
    try {
      const page = decodeRoomLines(await api<unknown>(roomPath(room, `/lines?limit=${PAGE}`)));
      if (!page) throw unreadable();
      const held = talks.get(room);
      if (held?.loading !== read) return;
      // Even a superseded page can connect two windows. Only withdrawals completed
      // while reading supersede that page's unnumbered lines.
      if (read.taken.size) page.lines = page.lines.filter((line) => line.seq !== undefined || !read.taken.has(line.id));
      change(room, { ...merge(held, page), error: undefined });
      arrived(page.lines);
      await refreshAnchors(room, page, current);
    } catch (e) {
      if (!current()) return;
      if (!read.again) change(room, { rev: undefined, error: errorText(e) });
    }
  } while (current() && read.again);
  if (current()) change(room, { loading: undefined });
}

/** The owner can stop a call even before it repeats. Ordinary chat has neither field. */
export const isExchange = (line: RoomLine) => line.exchange_repeated !== undefined || line.exchange_stopped !== undefined;

/** Delivery and local exchange state can change even after a goal is complete. */
async function refreshAnchors(room: string, newest: Page, current: () => boolean): Promise<void> {
  const first = firstSeq(newest.lines);
  if (first === undefined) return;
  for (const held of talks.get(room)?.lines ?? []) {
    if (held.seq === undefined || held.seq >= first) continue;
    if (!held.room_task && !isExchange(held) && !(held.kind === "ask" && !held.ask?.over)) continue;
    const page = decodeRoomLines(await api<unknown>(roomPath(room, `/lines?before=${held.seq + 1}&limit=1`)));
    if (!current()) return;
    const line = page?.lines.find((one) => one.id === held.id);
    if (line && !sameValue(line, held)) place(room, line);
  }
}

/** Reads the page of lines before the ones held. Resolves true only when older lines were added. */
export async function readOlder(room: string): Promise<boolean> {
  const held = talks.get(room);
  if (!held?.more) return false;
  if (held.older) return held.older.promise;
  const before = firstSeq(held.lines);
  if (before === undefined) return false;
  let resolveDone!: (loaded: boolean) => void;
  const promise = new Promise<boolean>((resolve) => { resolveDone = resolve; });
  const older = { before, promise };
  change(room, { older });
  try {
    const page = decodeRoomLines(await api<unknown>(roomPath(room, `/lines?before=${older.before}&limit=${PAGE}`)));
    if (!page) throw unreadable();
    const now = talks.get(room);
    if (now?.older !== older) {
      resolveDone(false);
      return false;
    }
    const known = new Set(now.lines.map((line) => line.id));
    const added = page.lines.filter((line) => !known.has(line.id));
    change(room, { lines: [...added, ...now.lines], more: page.more, older: undefined, olderError: undefined });
    arrived(page.lines);
    const loaded = added.length > 0;
    resolveDone(loaded);
    return loaded;
  } catch (e) {
    if (talks.get(room)?.older === older) change(room, { older: undefined, olderError: errorText(e) });
    resolveDone(false);
    return false;
  }
}

// ---- our own lines on their way ----

interface Sending { id: string; room: string; text: string; reply_to?: string; room_task_id?: string; at: string; epoch?: string; failed?: string; uncertain?: boolean }
interface Pending extends Sending { manager?: string; files?: File[]; progress?: number; retry?: ReturnType<typeof setTimeout>; withdrawing?: boolean }
const SENDING_KEY = "persona.roomSending";
const isSending = shape<Sending>({ id, room: id, text: string, at: string }, { reply_to: id, room_task_id: id, epoch: string, failed: string, uncertain: boolean });
function restored(): Sending[] {
  try {
    const kept: unknown = JSON.parse((typeof localStorage === "undefined" ? null : storedValue(SENDING_KEY)) ?? "[]");
    const epoch = credentialEpoch();
    if (!Array.isArray(kept)) return [];
    return kept.filter(isSending).flatMap((line) => {
      // A legacy record has recoverable words but no proof that this login may send them.
      if (line.epoch === undefined) return [{ ...line, uncertain: true }];
      return line.epoch === epoch ? [line] : [];
    });
  } catch {
    return [];
  }
}
/** Kept across a reload until the server has them: sending one again is the same line, never a second one. */
let sending: Pending[] = restored();
const sendingListeners = new Set<() => void>();
const onSending = (listener: () => void) => {
  sendingListeners.add(listener);
  return () => void sendingListeners.delete(listener);
};

function publishSending(next: Pending[]): void {
  sending = next;
  sendingListeners.forEach((listener) => listener());
}

function setSending(next: Pending[]): void {
  for (const line of sending) if (line.retry && !next.includes(line)) clearTimeout(line.retry);
  // Older pages use a nonempty failure to stop automatic replay. Keep that signal
  // on disk until the server confirms delivery or the withdrawal succeeds.
  // Local files live with the page. Never persist or replay their caption as a separate text line.
  const saved = next.filter((line) => !line.files).map(({ retry, withdrawing, ...line }) => withdrawing || line.uncertain
    ? { ...line, uncertain: true, failed: t("lib-outbox.delivery_unknown") } : line);
  keepChoice(SENDING_KEY, saved.length ? JSON.stringify(saved) : null);
  publishSending(next);
}

function replace(line: Pending, next: Pending): void {
  setSending(sending.map((one) => one === line ? next : one));
}

// Keep the picked bytes available for immediate withdrawal during the hold.
const heldFiles = new WeakMap<RoomLine, File[]>();
export const localRoomFiles = (line: TalkLine) => line.sending?.files ?? heldFiles.get(line);

/** A held echo settles a send, but only numbered delivery settles an uncertain withdrawal. */
function arrived(lines: readonly RoomLine[]): void {
  const held = new Map(lines.map((line) => [line.id, line]));
  const next = sending.filter((line) => {
    const echo = held.get(line.id);
    if (echo && echo.seq === undefined && line.files) heldFiles.set(echo, line.files);
    return !echo || (line.withdrawing || line.uncertain) && echo.seq === undefined;
  });
  if (next.length !== sending.length) setSending(next);
}

/** Puts one line the server answered with into the room's lines. */
function place(room: string, line: RoomLine): void {
  const held = talks.get(room);
  if (!held) return;
  const at = held.lines.findIndex((one) => one.id === line.id);
  change(room, { lines: at < 0 ? [...held.lines, line] : held.lines.with(at, line) });
}

/** A failure that says nothing of the line: the network, a restarting server or assistant, or too many at once. */
const gap = (e: unknown) => isTransient(e) || e instanceof ApiError && (e.code === "assistant_offline" || e.status === 429);

async function post(line: Pending, attempt = 0): Promise<void> {
  const { room, id, text, reply_to, room_task_id, files } = line;
  const owner = credentialOwner();
  const current = () => owner === credentialOwner() && sending.includes(line);
  try {
    const message = { id, text, reply_to, room_task_id };
    let response: unknown;
    if (files) {
      const attachments = await Promise.all(files.map(async (file) => ({ name: file.name, data: (await imagePayload(file)).data })));
      if (!current()) return;
      response = await xhrPost(roomPath(room, "/attachments"), { ...message, attachments }, {
        manager: line.manager,
        onProgress(sent, total) {
          if (!current()) return;
          line.progress = Math.round(sent / total * 100);
          publishSending([...sending]);
        },
      });
    } else {
      response = await api(roomPath(room, "/lines"), { method: "POST", json: message });
    }
    const answer = readLine(response);
    if (answer?.id !== id) throw unreadable();
    if (!current()) return; // already reconciled by the room, withdrawn or signed out
    // A numbered receipt proves delivery, never coverage of the intervening history.
    if (answer.seq === undefined) place(room, answer);
    else refreshHistory(room);
    arrived([answer]);
  } catch (e) {
    if (!current()) return;
    line.progress = undefined;
    if (gap(e) && attempt < RETRY_MS.length) {
      const waiting: Pending = { ...line, retry: setTimeout(() => {
        if (owner !== credentialOwner()) return;
        replace(waiting, line);
        void post(line, attempt + 1);
      }, RETRY_MS[attempt]) };
      replace(line, waiting);
    } else replace(line, { ...line, failed: errorText(e) });
  }
}
for (const line of sending) if (!line.failed && !line.uncertain) void post(line);

function refreshHistory(room: string): void {
  const held = talks.get(room);
  if (held) void readRoom(room, held.rev);
}

/** The owner's own words to everybody: on screen at once, on the server under this id however often it takes. */
export function say(room: string, text: string, replyTo?: string, files?: File[], task?: string): void {
  const line: Pending = { ...(files && { files, manager: shownManager() }), id: newId("line"), room, text, reply_to: replyTo, room_task_id: task, at: new Date().toISOString(), epoch: credentialEpoch() };
  setSending([...sending, line]);
  void post(line);
}
/** Sends again a line that failed. */
export function sayAgain(id: string): void {
  const failed = sending.find((line) => line.id === id && line.failed);
  if (!failed) return;
  const line = { ...failed, failed: undefined };
  replace(failed, line);
  void post(line);
}

// ---- what the owner does with a room ----

const act = (room: string, path: string, json: unknown = {}) => api<unknown>(roomPath(room, path), { method: "POST", json });

/** Takes back a line that has not left; one the server never got is gone already. */
export async function takeBack(room: string, id: string): Promise<boolean> {
  const owner = credentialOwner();
  const pending = sending.find((one) => one.id === id);
  const line = pending ?? talks.get(room)?.lines.find((one) => one.id === id);
  if (!line || pending?.withdrawing) return false;
  const taking: Pending = {
    room, id, epoch: credentialEpoch(), withdrawing: true,
    files: "text" in line ? line.files : heldFiles.get(line),
    text: "text" in line ? line.text : saidText(line), at: line.at,
    reply_to: line.reply_to, room_task_id: "text" in line ? line.room_task_id : line.body.room_task_id,
  };
  if (pending) replace(pending, taking);
  else setSending([...sending, taking]);
  try {
    await act(room, `/lines/${enc(id)}`, { do: "take_back" });
  } catch (e) {
    if (owner !== credentialOwner()) return false;
    if (e instanceof ApiError && e.code === "room_line_sent") {
      setSending(sending.filter((one) => one !== taking));
      refreshHistory(room);
      throw e;
    }
    if (!(pending && e instanceof ApiError && e.code === "room_unknown")) {
      replace(taking, { ...taking, withdrawing: false, uncertain: true });
      throw e;
    }
  }
  if (owner !== credentialOwner()) return false;
  setSending(sending.filter((one) => one !== taking));
  const held = talks.get(room);
  held?.loading?.taken.add(id);
  if (held) change(room, { lines: held.lines.filter((one) => one.id !== id) });
  return true;
}
/** Lets a line go that the server held back ("Send it anyway"). */
export const answerLine = (room: string, line: string, choice: "yes" | "no" | "continue" | RoomExchangeAction) => act(room, "/lines/" + enc(line), { do: choice });
export const sendAnyway = (room: string, line: string) => act(room, `/lines/${enc(line)}`, { do: "send" });
/** "Same words, connect". */
export const agreeRoom = (room: string) => act(room, "/agree");
/** "The words differ", taking an invitation back, disconnecting, or removing a closed chat (ask first). */
export const leaveRoom = (room: string) => act(room, "/leave");
export const setRoomPermission = (room: string, mode: string) => api<unknown>(roomPath(room), { method: "PATCH", json: { permission_mode: mode } });
export const setRoomMuted = (room: string, muted: boolean) => api<unknown>(roomPath(room), { method: "PATCH", json: { muted } });

const seen = new Map<string, number>();
/** The owner has read the lines up to `seq`. */
export function markSeen(room: string, seq: number): void {
  if ((seen.get(room) ?? 0) >= seq) return;
  seen.set(room, seq);
  void api(roomPath(room), { method: "PATCH", json: { seen: seq } }).catch(() => seen.delete(room));
}

/** Where this hub can be reached, for an invitation: the address this page is open at and every other one the hub knows (the
 *  assistant picks those a colleague can reach), and the pin of the hub's own certificate. */
async function reach(): Promise<{ addresses: string[]; pin: string }> {
  const known = await api<unknown>("/endpoints");
  if (!record(known) || !Array.isArray(known.endpoints)) throw unreadable();
  const listed = known.endpoints.flatMap((one) => record(one) && string(one.url) ? [one.url] : []);
  return { addresses: [...new Set([`${location.origin}${BASE}`, ...listed])], pin: string(known.fp) ? known.fp : "" };
}

/** The invitation being made: its chat's id and credential stay until the server answers, so that a second try is the same one. */
let preparing: { room: string; credential: { id: string; token: string } } | undefined;

/** A new invitation: the chat's id, a credential of this hub for that chat alone, and the text to send to the colleague. */
export async function invite(): Promise<{ id: string; invitation: string }> {
  if (!preparing) {
    const room = newId("room");
    preparing = { room, credential: await issueScopedDevice(t("rooms.credential_name"), [`a2a.room:${room}`]) };
  }
  const { room, credential } = preparing;
  try {
    const answer = await api<unknown>("/rooms", { method: "POST", json: { id: room, credential: credential.token, ...await reach() } });
    if (!record(answer) || !string(answer.invitation)) throw unreadable();
    preparing = undefined;
    return { id: room, invitation: answer.invitation };
  } catch (e) {
    if (!gap(e)) {
      preparing = undefined;
      await revokeDeviceToken(credential.id).catch(() => undefined);
    }
    throw e;
  }
}

/** The group being started: its id stays while the server does not answer, so that a second try is the same group. */
let starting: { request: string; room: string } | undefined;

/** Starts a group of the owner's with the people of `people` (their sides); answers its id. */
export async function startGroup(group: { name: string; people: readonly string[] }): Promise<string> {
  const request = JSON.stringify([group.name, [...group.people].sort()]);
  if (starting?.request !== request) starting = { request, room: newId("room") };
  const { room } = starting;
  try {
    const answer = await api<unknown>("/rooms/groups", { method: "POST", json: { id: room, name: group.name, people: group.people } });
    if (!record(answer) || !id(answer.id)) throw unreadable();
    starting = undefined;
    return answer.id;
  } catch (e) {
    if (!gap(e)) starting = undefined;
    throw e;
  }
}

/** Takes a colleague's invitation; answers the chat's id. */
export async function joinRoom(invitation: string): Promise<string> {
  const answer = await api<unknown>("/rooms/join", { method: "POST", json: { invitation } });
  if (!record(answer) || !id(answer.id)) throw unreadable();
  return answer.id;
}

onCredentialChange(() => {
  talks.clear();
  seen.clear();
  preparing = undefined;
  starting = undefined;
  setSending([]);
  for (const set of listeners.values()) set.forEach((listener) => listener());
});

/** The lines of `room`, ours on their way last; read when first shown, whenever its `rev` grows, and after a failed read once
 *  the connection is back. */
export function useRoomTalk(room: RoomRow | undefined) {
  const key = room?.id ?? "", rev = room?.rev, me = room?.me ?? "";
  const subscribe = useCallback((listener: () => void) => {
    let set = listeners.get(key);
    if (!set) listeners.set(key, set = new Set());
    set.add(listener);
    return () => {
      set.delete(listener);
      if (!set.size) listeners.delete(key);
    };
  }, [key]);
  const talk = useSyncExternalStore(subscribe, () => talks.get(key) ?? NO_TALK);
  const waiting = useSyncExternalStore(onSending, () => sending);
  useEffect(() => {
    if (!key || rev === undefined) return;
    const refresh = () => {
      if (talks.get(key)?.rev !== rev) void readRoom(key, rev);
    };
    refresh();
    return onAppSocket((connected) => { if (connected) refresh(); });
  }, [key, rev]);
  const lines = useMemo((): TalkLine[] => {
    const held = new Set(talk.lines.map((line) => line.id));
    const ours = waiting.filter((line) => line.room === key && !held.has(line.id)).map((line): TalkLine => ({
      id: line.id, kind: "said", side: me, at: line.at, body: { text: line.text, ...(line.room_task_id && { room_task_id: line.room_task_id }) },
      ...(line.reply_to && { reply_to: line.reply_to }),
      sending: { files: line.files, progress: line.progress, busy: !line.retry && !line.failed && !line.uncertain, failed: line.failed, uncertain: line.uncertain },
    }));
    return ours.length ? [...talk.lines, ...ours] : talk.lines;
  }, [talk.lines, waiting, key, me]);
  const older = useCallback(() => void readOlder(key), [key]);
  const retry = talk.error ? () => void readRoom(key, rev) : older;
  return {
    lines, top: talk.top, more: talk.more, older, retry,
    loading: !!talk.loading, loadingOlder: !!talk.older, error: talk.error ?? talk.olderError,
  };
}
