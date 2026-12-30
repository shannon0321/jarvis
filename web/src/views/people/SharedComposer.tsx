// The shared draft changes audience only when the owner changes tabs.
import { useCallback, useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { t } from "../../i18n";
import { tRich } from "../../i18n/rich";
import { conversationKey, pickedLauncher, pickedModel } from "../../lib/assistant-chat";
import { addLocalFiles, getComposerFiles } from "../../lib/composer-files";
import { keepChoice, storedValue } from "../../lib/compatibility";
import { sendDraft, storeDraft, useLeftDraft } from "../../lib/drafts";
import { sendToSession } from "../../lib/outbox";
import { isGroup, partnerOf, readersOf, useRoom, whoseAssistant } from "../../lib/rooms";
import { say } from "../../lib/room-talk";
import { getSession, useStore } from "../../lib/store";
import type { RoomRow } from "../../lib/types";
import { cx, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { useEscapeClose } from "../../ui/overlay";
import { useThumb } from "../../ui/Segmented";
import { Composer, type Outgoing } from "../chat/Composer";
import type { AddressRow, MentionSource } from "../chat/ComposerPanel";
import { ConversationBar } from "../chat/ConversationBar";
import { useShownOffline } from "../ManagerParts";
import { setRoomReply, sharedDraft, useRoomReply } from "./drafts";
import { RoomPermission } from "./RoomPermission";
import { RoomAvatar, RoomFace } from "./parts";
import "./people.css";

export interface SharedComposerProps {
  /** The room's id. */
  room: string;
  pane: RefObject<HTMLElement | null>;
  /** In a column beside a page: tighter edges, and no row under the box. */
  narrow?: boolean;
}

export function SharedComposer({ room: id, narrow, pane }: SharedComposerProps) {
  const { room } = useRoom(id);
  const them = room && partnerOf(room);
  return room?.state === "open" && (them || isGroup(room)) ? <Box key={room.id} room={room} pane={pane} narrow={narrow} /> : null;
}

/** Whom the box writes to: everybody in the chat, or the owner's assistant alone. */
type Side = "all" | "own";
const tabKey = (room: string) => `persona.roomTab:${room}`;
const NO_COMMANDS: never[] = [];

function addresses(room: RoomRow): MentionSource {
  const members = room.people.filter((p) => !p.left);
  const assists = members.filter((p) => p.assistant).map((p): AddressRow => {
    const own = p.side === room.me;
    const offline = !own && (p.away || !room.name && room.away_since);
    const qualify = !own && members.some((other) => other !== p && other.assistant.toLowerCase() === p.assistant.toLowerCase());
    const name = qualify ? p.assistant + " (" + p.name + ")" : p.assistant;
    return { kind: "address", addressKind: "assistant", id: p.side, group: t("rooms.assistants"), name: p.assistant,
      detail: [own ? t("rooms.your_assistant") : whoseAssistant(p), offline && t("rooms.row_offline")].filter(Boolean).join(" · "),
      mark: <RoomFace room={room.id} person={p} size={18} />, insert: "@" + name + " " };
  });
  const serverPeople = members.filter((p) => p.human_mention);
  const humanList = serverPeople.length
    ? [...serverPeople.filter((p) => p.side !== room.me), ...serverPeople.filter((p) => p.side === room.me)]
    : members.length > 2 ? readersOf(room) : [];
  const people = humanList.map((p): AddressRow => {
    const own = p.side === room.me;
    const offline = !own && (p.away || !room.name && room.away_since);
    const role = own ? t("rooms.you") : (p.team || t("rooms.member"));
    // Older managers omit human_mention; a space keeps a namesake person from calling an assistant.
    const fallback = (members.some((member) => member.assistant.toLowerCase() === p.name.toLowerCase()) ? "@ " : "@") + p.name;
    return { kind: "address", addressKind: "person", id: "person-" + p.side, group: t("rooms.people"), name: p.name,
      detail: [role, offline && t("rooms.row_offline")].filter(Boolean).join(" · "),
      mark: <RoomAvatar room={room.id} person={p} size={18} />,
      insert: (p.human_mention ?? fallback) + " " };
  });
  return { addresses: [...assists, ...people], files: () => [], sessions: false, allowsFileQuery: () => false };
}

function Box({ room, narrow, pane }: { room: RoomRow } & Omit<SharedComposerProps, "room">) {
  const host = useRef<HTMLDivElement>(null);
  const [side, setSide] = useState<Side>(() => storedValue(tabKey(room.id)) === "own" ? "own" : "all");
  const calls = useStore((s) => room.calls && s.features.includes("room_calls_v1"));
  const mention = useMemo(() => calls ? addresses(room) : undefined, [room, calls]);
  const reply = useRoomReply(room.id);
  const lastReplySeq = useRef(0);
  const me = room.people[0], session = room.session, own = side === "own";
  const everybody = sharedDraft(room.id);
  // the assistant's tab is the conversation itself, with its own draft
  const private_ = session ? `${session.machine_id}/${session.session_id}` : `${everybody}:own`;
  const left = useLeftDraft(own ? everybody : private_).text;
  const row = useStore(() => session ? getSession(session.machine_id, session.session_id) : undefined);
  const offline = useShownOffline();
  const pick = useCallback((files: File[]) => {
    const all = [...getComposerFiles(everybody), ...files];
    if (all.length > 20 || all.reduce((size, file) => size + file.size, 0) > 8 * 1024 * 1024) {
      return toast(t("rooms.attachment_limit"), "error");
    }
    const invalid = files.find((f) => !f.size || new TextEncoder().encode(f.name).length > 255
      || /[\\/:*?"<>|\p{Control}\p{Bidi_Control}]/u.test(f.name) || /^[. ]*$/.test(f.name) || f.name !== f.name.trim());
    if (invalid) return toast(t("rooms.attachment_invalid", { name: invalid.name }), "error");
    addLocalFiles(everybody, files);
  }, [everybody]);
  const attach = !own && room.attachments ? pick : undefined;
  useEffect(() => {
    const target = pane.current;
    if (!target || !attach || offline) return;
    const handle = (e: DragEvent) => {
      if (host.current?.contains(e.target as Node) || !e.dataTransfer?.types.includes("Files")) return;
      e.preventDefault();
      if (e.type === "drop") attach(Array.from(e.dataTransfer.files));
    };
    target.addEventListener("dragover", handle);
    target.addEventListener("drop", handle);
    return () => {
      target.removeEventListener("dragover", handle);
      target.removeEventListener("drop", handle);
    };
  }, [attach, offline, pane]);
  const focusInput = useCallback(() => {
    requestAnimationFrame(() => host.current?.querySelector<HTMLTextAreaElement>("[data-composer-input]")?.focus({ preventScroll: true }));
  }, []);
  const turn = useCallback((to: Side) => {
    setSide(to);
    keepChoice(tabKey(room.id), to === "own" ? "own" : null);
  }, [room.id]);
  useEffect(() => {
    if (!reply || reply.seq === lastReplySeq.current) return;
    lastReplySeq.current = reply.seq;
    if (side !== "all") turn("all");
    focusInput();
  }, [reply, side, turn, focusInput]);
  const cancelReply = useCallback(() => {
    setRoomReply(room.id, null);
    focusInput();
  }, [room.id, focusInput]);
  useEscapeClose(Boolean(reply && !own), cancelReply);
  const bring = () => {
    sendDraft(own ? private_ : everybody, { type: "unsent", text: left });
    storeDraft(own ? everybody : private_, "");
  };
  const send = async (out: Outgoing) => {
    if (!own) {
      if (out.localFiles && !room.attachments) return false;
      if (reply?.task && !room.tasks_ready) {
        toast(t("rooms-tasks.unsupported"), "error");
        return false;
      }
      say(room.id, out.text, reply?.task ? undefined : reply?.id, out.localFiles, reply?.task);
      if (reply) setRoomReply(room.id, null);
      return true;
    }
    if (!session) return false;
    const key = conversationKey(session.machine_id, session.session_id);
    void sendToSession(session.machine_id, session.session_id, { text: out.text, images: out.images }, { launcher: pickedLauncher(key), model: pickedModel(key) });
    return true;
  };
  const waits = own && !session;
  const placeholder = offline ? offline.composer : own
    ? waits ? t("rooms.assistant_soon", { assistant: me.assistant }) : t("rooms.ask", { assistant: me.assistant })
    : t(calls ? "rooms.write_calls" : "rooms.write_room");
  const reads = own ? t("rooms.only_label", { assistant: me.assistant }) : t("rooms.room");
  const replyBar = !own && reply ? (
    <div data-room-reply-bar={reply.id} role="status" className="flex min-w-0 items-center gap-1.5 rounded-control border-l-2 border-line-strong bg-inset py-1 pr-1 pl-2 shadow-hairline">
      <Icon name="cornerUpLeft" size={12} className="shrink-0 text-ink-3" />
      <span className="min-w-0 flex-1 truncate text-label text-ink-2">
        {reply.text
          ? tRich("rooms.replying_to_snippet", {
              name: <span className="font-medium text-ink">{reply.name}</span>,
              snippet: <span className="text-ink-3">{reply.text}</span>,
            })
          : tRich("rooms.replying_to", {
              name: <span className="font-medium text-ink">{reply.name}</span>,
            })}
      </span>
      <button type="button" data-room-reply-cancel aria-label={t("rooms.cancel_reply")} title={t("rooms.cancel_reply")}
        onMouseDown={(e) => e.preventDefault()} onClick={cancelReply}
        className="touch-hit flex size-6 shrink-0 items-center justify-center rounded-full text-ink-3 transition-colors duration-(--dur-touch) focus-ring hover:bg-hover-2 hover:text-ink">
        <Icon name="x" size={12} />
      </button>
    </div>
  ) : null;
  const leftNote = left ? (
    <p data-left className="flex min-w-0 items-center gap-1.5 px-2 text-label text-ink-3">
      <span className="min-w-0 truncate">{t(own ? "rooms.left_everybody" : "rooms.left_own", { words: left.replace(/\s+/g, " "), assistant: me.assistant })}</span>
      <button type="button" onMouseDown={(e) => e.preventDefault()} onClick={bring} className="touch-hit shrink-0 rounded-chip font-medium text-ink-2 focus-ring hover:text-ink">{t("rooms.bring")}</button>
    </p>
  ) : null;
  const note = replyBar || leftNote ? <>{replyBar}{leftNote}</> : null;
  return (
    <div ref={host} data-shared-composer data-side={side} role="group" aria-label={reads} className="relative flex min-w-0 flex-col">
      <Tabs room={room} side={side} onTurn={turn} leftOn={left ? (own ? "all" : "own") : undefined} />
      <p role="status" className="sr-only">{reads}</p>
      <Composer
        draftKey={own ? private_ : everybody}
        placeholder={placeholder}
        machineId={session?.machine_id}
        agent={row?.agent}
        disabled={Boolean(offline) || waits}
        commands={NO_COMMANDS}
        shared={own ? undefined : { pick: attach, pickLabel: t("chat-composerpanel.add_files") }}
        mention={own ? undefined : mention}
        note={note}
        onSend={send}
        bar={narrow ? undefined : <ConversationBar session={row ?? null} main away={Boolean(offline)}
          permission={room.default_permission_mode ? <RoomPermission room={room} inherited={room.default_permission_mode} /> : null} />}
      />
    </div>
  );
}

/** Who reads this: the two tabs on the edge of the box. The tab's sheet slides from one to the other; whoever does not hear
 *  what is written now sleeps. */
function Tabs({ room, side, onTurn, leftOn }: { room: RoomRow; side: Side; onTurn: (to: Side) => void; leftOn?: Side }) {
  const track = useRef<HTMLDivElement>(null), { box, ready } = useThumb(track), me = room.people[0];
  const keys = (e: KeyboardEvent) => {
    if (!/^Arrow(Left|Right|Up|Down)$/.test(e.key)) return;
    e.preventDefault();
    const to = side === "own" ? "all" : "own";
    onTurn(to);
    track.current?.querySelector<HTMLElement>(`[data-tab="${to}"]`)?.focus();
  };
  const tab = (to: Side, mark: ReactNode, name: string) => (
    <button type="button" role="radio" aria-checked={side === to} data-selected={side === to} data-tab={to} tabIndex={side === to ? 0 : -1}
      onMouseDown={(e) => e.preventDefault()} onClick={() => side !== to && onTurn(to)}
      className={cx("room-tab relative z-[1] flex min-w-0 items-center gap-1.5 rounded-t-[10px] px-2.5 text-label font-medium focus-ring-inset sm:rounded-t-[12px] sm:px-3", to === "own" ? "max-w-[50%] shrink-0" : "shrink", side === to ? "text-ink" : "text-ink-3 hover:text-ink")}>
      {mark}<span className="min-w-0 truncate">{name}</span>{leftOn === to && <Icon name="pencil" size={11} className="shrink-0" />}
    </button>
  );
  return (
    <div ref={track} role="radiogroup" aria-label={t("rooms.who_reads")} onKeyDown={keys} className="room-tabs relative z-[1] flex min-w-0">
      {box && <span aria-hidden data-ready={ready} className="room-tab-sheet" style={{ width: box.w, transform: `translateX(${box.x}px)` }} />}
      {tab("all", <Icon name="users" size={14} className="shrink-0" />, t("rooms.room"))}
      {tab("own", <><Icon name="lock" size={12} className="shrink-0" /><span aria-hidden className={cx("flex shrink-0", side === "all" && "opacity-60 grayscale")}><RoomFace room={room.id} person={me} size={16} asleep={side === "all"} /></span></>, t("rooms.only", { assistant: me.assistant }))}
    </div>
  );
}
