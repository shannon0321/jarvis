// "New group": what it is about and who is in it. Only those whose chat with the owner is open can be ticked, and only when their
// version knows groups; the others are listed with that reason. Under the list: everybody reads all of it, and which of the
// ticked have no group with the owner together yet, who may read each other here for the first time.
import { useEffect, useMemo, useState } from "react";
import { formatList, t } from "../../i18n";
import { tRich } from "../../i18n/rich";
import { errorText } from "../../lib/api";
import { useAssistantName } from "../../lib/assistant-identity";
import { startGroup } from "../../lib/room-talk";
import { isGroup, partnerOf, useRooms } from "../../lib/rooms";
import { navigate } from "../../lib/router";
import type { RoomPerson, RoomRow } from "../../lib/types";
import { Button, cx, Dialog } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { RoomAvatar, RoomFace } from "./parts";

/** The server's bounds (server/internal/assistant/rooms): a name, and two to nineteen others. */
const NAME_MOST = 80, FEWEST = 2, MOST = 19;

interface Candidate { room: string; person: RoomPerson; /** Their version knows groups. */ able: boolean }

/** Everybody a chat of two is open with: those who can be ticked first, each in the order of the chats. */
const candidates = (rooms: readonly RoomRow[]): Candidate[] => rooms.flatMap((room) => {
  const person = partnerOf(room);
  return person && room.state === "open" ? [{ room: room.id, person, able: room.groups === true }] : [];
}).sort((a, b) => Number(b.able) - Number(a.able));

/** Of the ticked, who has no group with the owner together with at least one other of them: they may read that one for the
 *  first time. The page cannot know more than that: they may be connected, or share a group of somebody else's. */
function firstTime(rooms: readonly RoomRow[], ticked: readonly RoomPerson[]): string[] {
  const groups = rooms.filter(isGroup).map((room) => new Set(room.people.map((person) => person.side)));
  const met = (a: string, b: string) => groups.some((group) => group.has(a) && group.has(b));
  return ticked.filter((one) => ticked.some((other) => other !== one && !met(one.side, other.side))).map((person) => person.name);
}

export function NewGroup({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { rooms } = useRooms(), assistant = useAssistantName();
  const [name, setName] = useState(""), [picked, setPicked] = useState<ReadonlySet<string>>(new Set());
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [started, setStarted] = useState("");
  // each opening starts over
  useEffect(() => {
    if (!open) return;
    setName("");
    setPicked(new Set());
    setBusy(false);
    setError("");
    setStarted("");
  }, [open]);
  // on to the group once its row is in: before that its page would say it is not here
  const there = Boolean(started) && rooms.some((room) => room.id === started);
  useEffect(() => {
    if (!open || !there) return;
    onClose();
    navigate({ name: "chat", id: started });
  }, [open, there, started, onClose]);
  const people = useMemo(() => candidates(rooms), [rooms]);
  const ticked = people.filter((one) => one.able && picked.has(one.person.side)).map((one) => one.person);
  const strangers = firstTime(rooms, ticked);
  const full = ticked.length >= MOST, ready = Boolean(name.trim()) && ticked.length >= FEWEST;
  const tick = (side: string) => setPicked((was) => {
    const next = new Set(was);
    if (!next.delete(side)) next.add(side);
    return next;
  });
  const start = async () => {
    if (!ready || busy) return;
    setBusy(true);
    setError("");
    try {
      setStarted(await startGroup({ name: name.trim(), people: ticked.map((person) => person.side) }));
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };
  // while the server has not answered it stays; once the group is started it may be closed, the group is in the lists soon
  const held = busy && !started;
  return (
    <Dialog open={open} onClose={() => !held && onClose()} width={440} title={t("rooms-people.new_group")}
      footer={<>
        <Button tone="quiet" onClick={onClose} disabled={held}>{t("common.cancel")}</Button>
        <Button tone="primary" busy={busy} disabled={!ready} testId="group-start" onClick={() => void start()}>
          {ticked.length >= FEWEST ? t("rooms-people.start_with", { count: ticked.length }) : t("rooms-people.start")}
        </Button>
      </>}>
      <form className="flex flex-col gap-3" onSubmit={(e) => { e.preventDefault(); void start(); }}>
        <label className="flex flex-col gap-1.5">
          <span className="text-meta font-medium text-ink">{t("rooms-people.about")}</span>
          <input data-group-name="" autoFocus value={name} maxLength={NAME_MOST} autoComplete="off" enterKeyHint="done" onChange={(e) => setName(e.target.value)}
            className="h-9 w-full rounded-control bg-field px-3 text-reading text-ink shadow-inset-field outline-none focus:shadow-[inset_0_0_0_1px_var(--accent)]" />
        </label>
        {people.filter((one) => one.able).length < FEWEST && <p data-too-few="" className="text-label leading-relaxed text-ink-2">{t("rooms-people.not_enough")}</p>}
        {people.length > 0 && (
          <fieldset className="flex min-w-0 flex-col">
            <legend className="sr-only">{t("rooms-people.who")}</legend>
            {/* many scroll here, and leave what is said under them in sight */}
            <div data-candidates="" className="-mx-1 flex max-h-[min(36dvh,17rem)] flex-col overflow-y-auto overscroll-contain scroll-p-ring px-1">
              {people.map(({ room, person, able }) => (
                <label key={person.side} data-candidate={person.side} className={cx("flex min-w-0 items-center gap-2.5 rounded-control px-1 py-2", able ? "cursor-pointer hover:bg-hover" : "text-ink-3")}>
                  <input type="checkbox" className="size-4 shrink-0 accent-ink" checked={able && picked.has(person.side)}
                    disabled={!able || full && !picked.has(person.side)} onChange={() => tick(person.side)} />
                  <span className="flex shrink-0"><RoomAvatar room={room} person={person} size={20} /></span>
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className={cx("flex min-w-0 items-center gap-1.5 text-meta", able ? "text-ink" : "text-ink-3")}>
                      <span className="truncate font-medium">{person.name}</span><span className="shrink-0 text-ink-3">{t("rooms.and")}</span>
                      <span className="flex shrink-0"><RoomFace room={room} person={person} size={16} /></span><span className="truncate">{person.assistant}</span>
                    </span>
                    {!able && <span data-no-groups="" className="text-label text-ink-3">{t("rooms-people.no_groups")}</span>}
                  </span>
                  {person.team && <span className="max-w-[34%] shrink-0 truncate text-label text-ink-3" title={person.team}>{person.team}</span>}
                </label>
              ))}
            </div>
          </fieldset>
        )}
        {full && <p className="text-label text-ink-3">{t("rooms-people.full")}</p>}
        <div data-reads-all="" className="flex items-start gap-2 rounded-card bg-inset px-3 py-2.5 text-label leading-relaxed text-ink-2">
          <Icon name="eye" size={13} className="mt-0.5 shrink-0" />
          <p className="min-w-0 [overflow-wrap:anywhere]">
            {t("rooms-people.all_read")}
            {/* two of them are each other's first; of more, each has somebody, not everybody, new */}
            {strangers.length > 1 && <> {tRich(strangers.length === 2 ? "rooms-people.first_time" : "rooms-people.first_time_more", { names: <b className="font-semibold text-ink">{formatList(strangers)}</b> })}</>}
          </p>
        </div>
        {ticked.length >= FEWEST && <p className="text-label leading-relaxed text-ink-3">{t("rooms-people.assistants_join", { assistant, count: ticked.length })}</p>}
        {error && <p role="alert" className="text-label leading-relaxed text-red">{error}</p>}
      </form>
    </Dialog>
  );
}
