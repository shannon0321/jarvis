// The message box of a shared chat: the app's own box with a tab on its edge that names who reads what is written, and one
// button. For everybody it is white paper with a firm edge; for the owner's assistant alone a dashed pocket with a lock, as
// everything only the owner sees is. Nothing turns it to everybody but the owner's own press; it turns to the assistant also
// when that is called by name. Each tab keeps its own words, also after a reload.
import { useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { t } from "../../i18n";
import { conversationKey, pickedLauncher, pickedModel } from "../../lib/assistant-chat";
import { keepChoice, storedValue } from "../../lib/compatibility";
import { sendDraft, storedDraft, storeDraft, useLeftDraft } from "../../lib/drafts";
import { sendToSession } from "../../lib/outbox";
import { isGroup, partnerOf, readersOf, useRoom } from "../../lib/rooms";
import { audienceName, say } from "../../lib/room-talk";
import { getSession, useStore } from "../../lib/store";
import type { RoomPerson, RoomRow } from "../../lib/types";
import { cx, Kbd } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { useThumb } from "../../ui/Segmented";
import { Composer, type Outgoing } from "../chat/Composer";
import { ConversationBar } from "../chat/ConversationBar";
import { useShownOffline } from "../ManagerParts";
import { sharedDraft } from "./drafts";
import { GroupFaces, RoomAvatar, RoomFace } from "./parts";
import "./people.css";

export interface SharedComposerProps {
  /** The room's id. */
  room: string;
  /** In a column beside a page: tighter edges, and no row under the box. */
  narrow?: boolean;
}

export function SharedComposer({ room: id, narrow }: SharedComposerProps) {
  const { room } = useRoom(id);
  const them = room && partnerOf(room);
  return room?.state === "open" && (them || isGroup(room)) ? <Box key={room.id} room={room} them={them} narrow={narrow} /> : null;
}

/** Whom the box writes to: everybody in the chat, or the owner's assistant alone. */
type Side = "all" | "own";
const tabKey = (room: string) => `persona.roomTab:${room}`;
const escape = (words: string) => words.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
const NO_COMMANDS: never[] = [];

function Box({ room, them, narrow }: { room: RoomRow; /** The colleague of a chat of two; a group has none. */ them?: RoomPerson; narrow?: boolean }) {
  const [side, setSide] = useState<Side>(() => storedValue(tabKey(room.id)) === "own" ? "own" : "all");
  const [asking, setAsking] = useState(false);
  const me = room.people[0], session = room.session, own = side === "own";
  const everybody = sharedDraft(room.id);
  // the assistant's tab is the conversation itself, with its own draft
  const private_ = session ? `${session.machine_id}/${session.session_id}` : `${everybody}:own`;
  const left = useLeftDraft(own ? everybody : private_).text;
  const row = useStore(() => session ? getSession(session.machine_id, session.session_id) : undefined);
  const offline = useShownOffline();
  const turn = (to: Side) => {
    setSide(to);
    setAsking(false);
    keepChoice(tabKey(room.id), to === "own" ? "own" : null);
  };
  // "Friday, …", "Friday：…" and "@Friday" at the start are the assistant's; "@" alone offers it
  const called = useMemo(() => new RegExp(`^\\s*(?:@\\s?${escape(me.assistant)}(?![\\p{L}\\p{N}])|${escape(me.assistant)}\\s*[,\\uFF0C:\\uFF1A])`, "iu"), [me.assistant]);
  const take = (words: string) => {
    if (own) return false;
    const at = /^@([\p{L}\p{N}]*)$/u.exec(words);
    setAsking(Boolean(at) && me.assistant.toLocaleLowerCase().startsWith(at![1].toLocaleLowerCase()) && at![1].length < me.assistant.length);
    if (!called.test(words)) return false;
    const kept = storedDraft(private_);
    storeDraft(private_, kept ? `${kept}\n${words}` : words);
    turn("own");
    return true;
  };
  const choose = () => {
    sendDraft(everybody, { type: "replace", text: "" });
    turn("own");
  };
  const bring = () => {
    sendDraft(own ? private_ : everybody, { type: "unsent", text: left });
    storeDraft(own ? everybody : private_, "");
  };
  const send = async (out: Outgoing) => {
    if (!own) {
      say(room.id, out.text);
      return true;
    }
    if (!session) return false;
    const key = conversationKey(session.machine_id, session.session_id);
    void sendToSession(session.machine_id, session.session_id, { text: out.text, images: out.images }, { launcher: pickedLauncher(key), model: pickedModel(key) });
    return true;
  };
  // the choice "@" offers is taken with Enter or Tab before the box sees the key
  const keys = (e: KeyboardEvent) => {
    if (!asking || e.nativeEvent.isComposing) return;
    if (e.key !== "Enter" && e.key !== "Tab" && e.key !== "Escape") return;
    e.preventDefault();
    e.stopPropagation();
    if (e.key === "Escape") setAsking(false);
    else choose();
  };
  const waits = own && !session;
  const placeholder = offline ? offline.composer : own
    ? waits ? t("rooms.assistant_soon", { assistant: me.assistant }) : t("rooms.ask", { assistant: me.assistant })
    : them ? t("rooms.write_to", { person: them.name, assistant: them.assistant }) : t("rooms.write_group", { name: room.name ?? "" });
  // who reads what is written, said to whoever cannot see the tabs
  const reads = own ? t("rooms.only_label", { assistant: me.assistant }) : them ? t("rooms.everybody_label", { person: them.name, assistant: them.assistant }) : t("rooms.group_label", { count: readersOf(room).length + 1 });
  const note = left ? (
    <p data-left className="flex min-w-0 items-center gap-1.5 px-2 text-label text-ink-3">
      <span className="min-w-0 truncate">{t(own ? "rooms.left_everybody" : "rooms.left_own", { words: left.replace(/\s+/g, " "), assistant: me.assistant })}</span>
      <button type="button" onMouseDown={(e) => e.preventDefault()} onClick={bring} className="touch-hit shrink-0 rounded-chip font-medium text-ink-2 focus-ring hover:text-ink">{t("rooms.bring")}</button>
    </p>
  ) : null;
  return (
    <div data-shared-composer data-side={side} role="group" aria-label={reads} className="relative flex min-w-0 flex-col" onKeyDownCapture={keys}>
      <Tabs room={room} them={them} side={side} onTurn={turn} leftOn={left ? (own ? "all" : "own") : undefined} />
      <p role="status" className="sr-only">{reads}</p>
      {asking && (
        <ul role="listbox" aria-label={t("rooms.for_whom")} className="absolute bottom-full left-0 z-20 mb-1 w-72 max-w-full rounded-card bg-surface p-1 shadow-overlay">
          <li role="option" aria-selected onMouseDown={(e) => { e.preventDefault(); choose(); }} className="flex h-9 cursor-default items-center gap-2 rounded-chip bg-hover px-2 text-meta text-ink">
            <RoomFace room={room.id} person={me} size={16} /><span className="font-medium">{me.assistant}</span><span className="min-w-0 flex-1 truncate text-label text-ink-3">{t("rooms.only_you_see")}</span><Kbd>↵</Kbd>
          </li>
        </ul>
      )}
      <Composer
        draftKey={own ? private_ : everybody}
        placeholder={placeholder}
        machineId={session?.machine_id}
        agent={row?.agent}
        disabled={Boolean(offline) || waits}
        commands={NO_COMMANDS}
        textOnly={!own}
        take={take}
        note={note}
        onSend={send}
        bar={narrow ? undefined : <ConversationBar session={row ?? null} main away={Boolean(offline)} />}
      />
    </div>
  );
}

/** Who reads this: the two tabs on the edge of the box. The tab's sheet slides from one to the other; whoever does not hear
 *  what is written now sleeps. */
function Tabs({ room, them, side, onTurn, leftOn }: { room: RoomRow; them?: RoomPerson; side: Side; onTurn: (to: Side) => void; leftOn?: Side }) {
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
      className={cx("room-tab touch-hit relative z-[1] flex min-w-0 items-center gap-1.5 rounded-t-[12px] px-3 text-label font-medium focus-ring-inset", to === "own" ? "max-w-[50%] shrink-0" : "shrink", side === to ? "text-ink" : "text-ink-3 hover:text-ink")}>
      {mark}<span className="min-w-0 truncate">{name}</span>{leftOn === to && <Icon name="pencil" size={11} className="shrink-0" />}
    </button>
  );
  return (
    <div ref={track} role="radiogroup" aria-label={t("rooms.who_reads")} onKeyDown={keys} className="room-tabs relative z-[1] flex min-w-0">
      {box && <span aria-hidden data-ready={ready} className="room-tab-sheet" style={{ width: box.w, transform: `translateX(${box.x}px)` }} />}
      {tab("all", them
        ? <span aria-hidden className={cx("flex shrink-0 items-center gap-1", side === "own" && "opacity-60 grayscale")}><RoomAvatar room={room.id} person={them} size={18} /><RoomFace room={room.id} person={them} size={16} asleep={side === "own"} /></span>
        : <GroupFaces room={room.id} people={readersOf(room).slice(0, 4)} size={18} asleep={side === "own"} />, audienceName(room))}
      {tab("own", <><Icon name="lock" size={12} className="shrink-0" /><span aria-hidden className={cx("flex shrink-0", side === "all" && "opacity-60 grayscale")}><RoomFace room={room.id} person={me} size={16} asleep={side === "all"} /></span></>, t("rooms.only", { assistant: me.assistant }))}
    </div>
  );
}
