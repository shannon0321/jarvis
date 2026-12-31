// The chats shared with a colleague and both assistants (server/internal/assistant/rooms, AGENTS/protocol/rooms.md): the shown
// assistant's rooms, which the hub pushes as rows of kind "room", and, once, what a chat is called, who is who in it and what of
// it waits for the owner. Its lines and what the owner does with them are lib/room-talk.ts, which loads with the chat.
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { t } from "../i18n";
import { api, apiBlob, enc, onCredentialChange } from "./api";
import { shownManager, useShownManager } from "./manager-choice";
import { listManager, ManagerList } from "./manager-list";
import { useMissionPart } from "./mission-store";
import type { OwnerAction } from "./owner-actions";
import { compareListIds, newerFirst, rowTime } from "./session-identity";
import type { RoomPerson, RoomPrompt, RoomRow } from "./types";
import { boolean, id, list, record, sequence, shape, string } from "./wire-guards";

const person = shape<RoomPerson>({ side: id, name: string, assistant: string, hue: string }, { look: string, photo: string, assistant_photo: string, team: string, left: boolean, away: boolean, human_mention: string });
const row = shape<RoomRow>(
  { id, state: (value): value is RoomRow["state"] => id(value), me: id, people: list(person), rev: sequence, at: string, unread: sequence },
  {
    last_read_seq: sequence, tasks_ready: boolean, active_tasks: sequence,
    words: list(string), agreed: list(string), closed_by: (value): value is "me" | "them" => string(value), expires_at: string,
    session: shape<{ machine_id: string; session_id: string }>({ machine_id: string, session_id: string }),
    attachments: boolean, calls: boolean, prompts: list(shape<RoomPrompt>({ line: id, text: string, at: string }, { if_yes: string })), paused: id,
    now: list(shape<{ side: string; doing: string; answers?: string }>({ side: id, doing: string }, { answers: id })), away_since: string, muted: boolean,
    name: string, host: id, groups: boolean, permission_mode: string, default_permission_mode: string,
  },
);

/** A row as it came, read at the boundary: a room without its own side is none. */
export function decodeRoomRow(value: unknown): RoomRow | undefined {
  return record(value) && row(value) && value.people[0]?.side === value.me ? value : undefined;
}

const rooms = new ManagerList<RoomRow>({
  kind: "room", path: "/rooms", field: "rooms", event: "persona:rooms", pushed: true,
  decode: decodeRoomRow,
  compare: (a, b) => newerFirst(rowTime(a.at), rowTime(b.at)) || compareListIds(a.id, b.id),
  at: (room) => ({ row: room }),
});

/** The shown assistant's chats, the newest first; `here` once its server has shared chats at all. */
export function useRooms(): { rooms: RoomRow[]; here: boolean } {
  const { list: held, read } = rooms.use(useShownManager());
  return { rooms: held, here: Boolean(read) };
}

/** One chat of the shown assistant; `here` as useRooms says it, so that no room is "gone" before the list is in. */
export function useRoom(room: string): { room: RoomRow | undefined; here: boolean } {
  const { rooms: held, here } = useRooms();
  return { room: held.find((one) => one.id === room), here };
}

/** What chat `room` is called, "" while it is unknown; drawn again only when that changes. */
export function useRoomName(room: string): string {
  const manager = useShownManager();
  const subscribe = useCallback((listener: () => void) => rooms.subscribe(manager, listener), [manager]);
  const read = () => {
    const one = room ? peekRoom(room, manager) : undefined;
    return one ? roomName(one) : "";
  };
  return useSyncExternalStore(subscribe, read, read);
}

/** The chat as it is known now, without following it. */
export const peekRoom = (room: string, manager?: string): RoomRow | undefined => rooms.peek(listManager(manager)).find((one) => one.id === room);
export const subscribeRooms = (manager: string, listener: () => void): (() => void) => rooms.subscribe(manager, listener);

// ---- who is who ----

/** A group has a name, however few are left in it; a chat of two has none. */
export const isGroup = (room: RoomRow): boolean => Boolean(room.name);
/** The colleague of a chat of two, once somebody took the invitation. A group has no one of them. */
export const partnerOf = (room: RoomRow): RoomPerson | undefined => isGroup(room) ? undefined : room.people.find((one) => one.side !== room.me);
/** Whom a line to everybody reaches, the owner aside: the colleague of a chat of two, those still in a group. */
export const readersOf = (room: RoomRow): RoomPerson[] => room.people.filter((one) => one.side !== room.me && !one.left);
export const personOf = (room: RoomRow, side: string): RoomPerson | undefined => room.people.find((one) => one.side === side);
/** Whether the assistant's server knows groups: it then says each chat's host. */
export const groupsHere = (rooms: readonly RoomRow[]): boolean => rooms.some((room) => room.host);
/** "Bob's assistant": an assistant always says whose it is. */
export const whoseAssistant = (of: RoomPerson): string => t("sidebar.owner_assistant", { person: of.name });
/** What the chat is called: a group by its name, a chat of two "Bob & Kira"; an invitation nobody took has no name yet. */
export function roomName(room: RoomRow): string {
  if (room.name) return room.name;
  const them = partnerOf(room);
  return them ? t("rooms.pair", { person: them.name, assistant: them.assistant }) : t("rooms.invitation");
}

// ---- what waits ----

/** A colleague took the invitation and the owner has not said "same words" yet. */
export const wantsToConnect = (room: RoomRow): boolean => room.state === "comparing" && !room.agreed?.includes(room.me);
/** Lines of others the owner has not seen; a muted chat stays quiet about them. */
export const roomUnread = (room: RoomRow): boolean => room.unread > 0 && !room.muted;

const seen = new Map<string, { seq: number; rev: number }>();
const listeners = new Set<() => void>();
const followSeen = (listener: () => void) => {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
};
onCredentialChange(() => seen.clear());

/** Hold only the revision the transcript actually displayed while the manager publishes its receipt. */
export function markSeen(room: RoomRow, seq: number) {
  const key = `${shownManager()}/${room.id}`;
  if ((seen.get(key)?.seq ?? 0) >= seq) return;
  const mark = { seq, rev: room.rev };
  seen.set(key, mark);
  listeners.forEach((notify) => notify());
  void api(`/rooms/${enc(room.id)}`, { method: "PATCH", json: { seen: seq } }).catch(() => {
    if (seen.get(key) !== mark) return;
    seen.delete(key);
    listeners.forEach((notify) => notify());
  });
}

/** Acknowledged through this position, including a receipt on its way to the manager. */
export function useRoomReadSeq(room: RoomRow): number {
  const manager = useShownManager();
  return useSyncExternalStore(followSeen, () => Math.max(room.last_read_seq ?? 0, seen.get(`${manager}/${room.id}`)?.seq ?? 0));
}

export function useRoomUnread(room: RoomRow): boolean {
  const manager = useShownManager();
  return useSyncExternalStore(followSeen, () => roomUnread(room) && seen.get(`${manager}/${room.id}`)?.rev !== room.rev);
}

/** What of a chat a thing that waits for the owner is about: its questions, and whatever the assistant's conversation of the chat
 *  asks. Told once, by the mission (views/cockpit/mission-context.tsx), for every place that shows or counts it. */
export interface ChatPlace { id: string; name: string; machine_id?: string; session_id?: string }
export const chatPlaces = (list: readonly RoomRow[]): ChatPlace[] => list.map((room) => ({ id: room.id, name: roomName(room), ...room.session }));
export function chatOfAction(action: OwnerAction, chats: readonly ChatPlace[]): ChatPlace | undefined {
  if (action.kind === "room_question") return chats.find((chat) => chat.id === action.room);
  if (action.kind === "decision") return chats.find((chat) => chat.id === action.decision.room_id);
  if (action.kind !== "interaction") return undefined;
  const { machine_id, session_id } = action.interaction;
  return chats.find((chat) => chat.session_id === session_id && chat.machine_id === machine_id);
}
/** What of this chat waits for the owner: what the mission says is about it, and a colleague who wants to connect. */
export function roomNeeds(room: RoomRow, needs: readonly { chat?: string }[]): number {
  return needs.filter((need) => need.chat === room.id).length + (wantsToConnect(room) ? 1 : 0);
}
/** roomNeeds over what waits for the owner now, drawn again when that changes. */
export function useRoomNeeds(): (room: RoomRow) => number {
  const needs = useMissionPart((mission) => mission.needs);
  return useCallback((room: RoomRow) => roomNeeds(room, needs), [needs]);
}

/** The public room that owns the conversation or its worker's permission card. */
export function usePermissionRoom(mid: string, sid: string, interaction: string): RoomRow | undefined {
  const taskRoom = useMissionPart((mission) => mission.needs.find((need) => need.action.kind === "interaction" && need.action.id === interaction)?.todo?.room_id);
  const manager = useShownManager();
  const subscribe = useCallback((listener: () => void) => rooms.subscribe(manager, listener), [manager]);
  const read = () => rooms.peek(manager).find((room) => taskRoom ? room.id === taskRoom : room.session?.machine_id === mid && room.session.session_id === sid);
  return useSyncExternalStore(subscribe, read, read);
}

// ---- profile photos ----

// Read once for a picture's hash, with the page's credentials and manager (an <img> sends neither), and kept while the page lives.
const photos = new Map<string, Promise<string>>();
onCredentialChange(() => {
  for (const read of photos.values()) void read.then((url) => URL.revokeObjectURL(url), () => {});
  photos.clear();
});

function readPhoto(room: string, hash: string): Promise<string> {
  let read = photos.get(hash);
  if (!read) {
    photos.set(hash, read = apiBlob(`/rooms/${enc(room)}/photos/${enc(hash)}`).then((blob) => URL.createObjectURL(blob)));
    // a failed read is tried again by whoever asks next
    void read.catch(() => photos.delete(hash));
  }
  return read;
}

/** The address of a room photo, undefined while it is not read. */
export function useRoomPhoto(room: string, hash: string | undefined): string | undefined {
  const [shown, setShown] = useState<{ hash: string; url: string }>();
  useEffect(() => {
    if (!hash) return;
    let live = true;
    void readPhoto(room, hash).then((url) => live && setShown({ hash, url }), () => {});
    return () => { live = false; };
  }, [room, hash]);
  return shown && shown.hash === hash ? shown.url : undefined;
}
