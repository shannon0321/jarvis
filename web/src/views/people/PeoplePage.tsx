// /people: everybody the owner is connected with and every group, found by a search and narrowed by what they are and what they
// wait for, under what waits for the owner and the days. A row says how things stand there (standing.ts), never what was said.
import { memo, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { formatDate, t } from "../../i18n";
import { clock } from "../../lib/format";
import { openChatBeside } from "../../lib/panel";
import { groupsHere, isGroup, partnerOf, readersOf, roomName, useRooms, useRoomUnread } from "../../lib/rooms";
import { href, navigate, type Route } from "../../lib/router";
import { stateName } from "../../lib/state-labels";
import type { RoomRow } from "../../lib/types";
import { Button, cx, Loading, useNow } from "../../ui/atoms";
import { PairName } from "../../ui/Faces";
import { Icon } from "../../ui/icons";
import { lazyDialog } from "../../ui/LazyOverlay";
import { PageHead } from "../../ui/PageHead";
import { arrowKeys } from "../../ui/radio-keys";
import { SearchField } from "../../ui/SearchField";
import { StatusMark } from "../../ui/StatusMark";
import { Empty } from "../assistant/parts";
import { useMissionPart } from "../cockpit/mission-context";
import { GroupMark } from "./GroupMark";
import { GroupFaces, RoomAvatar, RoomFace } from "./parts";
import { NeedsMark } from "./PeopleList";
import { chatRows, FILTERS, inFilter, matches, sectionsOf, whenOf, type ChatRow, type Filter, type Section } from "./standing";

/** A filter's or a section's name: what waits for the owner is the product's state, said as everywhere. */
const label = (one: Filter | Section) => one === "needs" ? stateName("needs_you") : t(`rooms-people.${one}`);

const ConnectDialog = lazyDialog(() => import("./ConnectDialog").then((m) => m.ConnectDialog));
const NewGroup = lazyDialog(() => import("./NewGroup").then((m) => m.NewGroup));

/** How many faces of a group a row draws before it counts the rest. */
const FACES = 4;

export function PeoplePage() {
  const { rooms, here } = useRooms();
  const needs = useMissionPart((m) => m.needs);
  const active = useMissionPart((m) => m.active), waiting = useMissionPart((m) => m.waiting);
  const fresh = useMissionPart((m) => m.fresh), done = useMissionPart((m) => m.done);
  const rows = useMemo(() => chatRows(rooms, { needs, open: [...active, ...waiting], done: [...fresh, ...done] }), [rooms, needs, active, waiting, fresh, done]);
  const now = useNow(60_000);
  const [query, setQuery] = useState(""), [picked, setPicked] = useState<Filter>("all");
  const [connect, setConnect] = useState<{ room?: string } | null>(null), [starting, setStarting] = useState(false);
  const list = useRef<HTMLDivElement>(null);
  const counts = FILTERS.map((filter) => rows.filter((row) => inFilter(row, filter)).length);
  const offered = FILTERS.filter((filter, i) => filter === "all" || counts[i]! > 0);
  // a filter that emptied under the owner shows everything again
  const filter = offered.includes(picked) ? picked : "all";
  const shown = rows.filter((row) => inFilter(row, filter) && matches(row, query));

  const items = () => [...list.current?.querySelectorAll<HTMLElement>("[data-people-row]") ?? []];
  /** Up and down go from row to row, and from the first one back to the search. */
  const walk = (e: KeyboardEvent<HTMLElement>) => {
    const by = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0, at = items().indexOf(e.target as HTMLElement);
    if (!by || at < 0 || e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
    e.preventDefault();
    if (at + by < 0) e.currentTarget.parentElement?.querySelector("input")?.focus();
    else items()[at + by]?.focus();
  };
  const search = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing || e.key !== "ArrowDown" && e.key !== "Enter") return;
    e.preventDefault();
    const [first] = items();
    if (e.key === "Enter") first?.click();
    else first?.focus();
  };

  return (
    <div data-people-page="" className="flex h-full min-h-0 flex-col bg-page">
      <PageHead>
        <h1 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{t("rooms.people")}</h1>
        {groupsHere(rooms) && <Button size="sm" icon="person" testId="people-new-group" onClick={() => setStarting(true)}>{t("rooms-people.new_group")}</Button>}
        <Button size="sm" icon="plus" testId="people-connect" onClick={() => setConnect({})}>{t("rooms-people.connect")}</Button>
      </PageHead>
      <div className="min-h-0 flex-1 scroll-p-ring overflow-y-auto overscroll-contain">
        {!here ? <div className="flex justify-center py-14"><Loading /></div>
          : !rows.length ? (
            <Empty icon="users" title={t("rooms-people.empty_title")} action={<Button tone="primary" icon="link" testId="people-first" onClick={() => setConnect({})}>{t("rooms.connect")}</Button>}>
              {t("rooms-people.empty_detail")}
            </Empty>
          ) : (
            <div className="@container/people mx-auto flex w-full max-w-[46rem] flex-col gap-3 px-3 py-4 sm:px-6">
              <SearchField size="md" value={query} onChange={setQuery} onKeyDown={search} placeholder={t("rooms-people.search")} />
              <div role="tablist" aria-label={t("rooms-people.filters")} className="flex flex-wrap gap-1.5"
                onKeyDown={arrowKeys(offered.length, offered.indexOf(filter), "data-filter-at", (i) => setPicked(offered[i]!))}>
                {offered.map((one, i) => (
                  <button key={one} type="button" role="tab" aria-selected={one === filter} tabIndex={one === filter ? 0 : -1} data-filter={one} data-filter-at={i} onClick={() => setPicked(one)}
                    className={cx("touch-hit inline-flex h-7 items-center gap-1.5 rounded-full px-3 text-label font-medium transition-colors duration-(--dur-touch) focus-ring", one === filter ? "bg-ink text-page" : "bg-surface text-ink-2 shadow-hairline hover:bg-hover")}>
                    <span>{label(one)}</span>
                    <span className={cx("tabular-nums", one === filter ? "opacity-70" : "text-ink-3")}>{counts[FILTERS.indexOf(one)]}</span>
                  </button>
                ))}
              </div>
              <div ref={list} onKeyDown={walk} className="flex flex-col gap-3">
                {sectionsOf(shown, now).map(({ section, rows }) => (
                  <section key={section} data-section={section} aria-labelledby={`people-${section}`}>
                    <h2 id={`people-${section}`} className="flex h-7 items-center gap-1.5 px-2 text-label font-medium text-ink-3">
                      {label(section)}<span className="font-normal tabular-nums">{rows.length}</span>
                    </h2>
                    <ul>
                      {rows.map((row) => (
                        <li key={row.room.id}>
                          <PeopleRow room={row.room} needs={row.needs} says={words(row, now)} loud={row.standing.kind === "question" || row.standing.kind === "connect"}
                            time={timeWords(row.room.at, now)} onConnect={setConnect} />
                        </li>
                      ))}
                    </ul>
                  </section>
                ))}
              </div>
              {!shown.length && <p data-nobody="" className="px-2 py-6 text-center text-meta text-ink-3">{t("rooms-people.nobody_matches", { query: query.trim() })}</p>}
            </div>
          )}
      </div>
      <ConnectDialog open={connect !== null} room={connect?.room} onClose={() => setConnect(null)} />
      <NewGroup open={starting} onClose={() => setStarting(false)} />
    </div>
  );
}

/** A day named by the calendar: the weekday this week, else the date. */
const day = (at: string, when: "weekday" | "date", now: number) => formatDate(at, when === "weekday" ? { weekday: "short" }
  : { month: "short", day: "numeric", year: new Date(at).getFullYear() === new Date(now).getFullYear() ? undefined : "numeric" });

function timeWords(at: string, now: number): string {
  const when = whenOf(at, now);
  return when === "clock" ? clock(at) : when === "yesterday" ? t("rooms-people.yesterday") : day(at, when, now);
}

/** Since when it is so, in a sentence: "Ended at 10:31", "Quiet since yesterday". */
function since(kind: "ended" | "quiet", at: string, now: number): string {
  const when = whenOf(at, now);
  if (when === "yesterday") return t(kind === "ended" ? "rooms-people.ended_yesterday" : "rooms-people.quiet_since_yesterday");
  // a time and a day read differently in a sentence
  if (kind === "quiet") return when === "clock" ? t("rooms-people.quiet_since", { time: clock(at) }) : t("rooms-people.quiet_since_day", { day: day(at, when, now) });
  return when === "clock" ? t("rooms-people.ended_at", { time: clock(at) }) : t("rooms-people.ended_on", { day: day(at, when, now) });
}

function words({ room, standing }: ChatRow, now: number): string {
  switch (standing.kind) {
    case "connect": return t("rooms.wants_to_connect", { person: standing.person });
    case "question": return standing.text;
    case "invited": return t("rooms-people.invited");
    case "closed": return since("ended", room.at, now);
    case "waiting": return t("rooms-people.waiting_for", { who: standing.who, what: standing.what });
    case "doing": return standing.title;
    case "done": return t("rooms-people.done_there", { title: standing.title });
    case "quiet": return since("quiet", room.at, now);
  }
}

/** A row redraws when its chat or what it says changes, not with every push of the mission. */
const PeopleRow = memo(function PeopleRow({ room, needs, says, loud, time, onConnect }: {
  room: RoomRow; needs: number; says: string; loud: boolean; time: string; onConnect: (to: { room: string }) => void;
}) {
  const group = isGroup(room), them = partnerOf(room), readers = group ? readersOf(room) : [];
  // an invitation nobody took and words nobody agreed on have no chat yet: the dialog stands for them
  const unread = useRoomUnread(room);
  const connecting = room.state === "invited" || room.state === "comparing";
  const look = "grid h-14 w-full min-w-0 grid-cols-[minmax(0,1fr)_auto_4rem] items-center gap-x-3 rounded-control px-2 text-left transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-hover @[34rem]/people:h-11 @[34rem]/people:grid-cols-[minmax(0,13.5rem)_minmax(0,8rem)_minmax(0,1fr)_2rem_3.5rem] @[34rem]/people:gap-x-2.5";
  const inside = <>
    <span title={roomName(room)} className="flex min-w-0 items-center gap-1.5 text-meta font-medium text-ink">
      {group ? <><GroupMark room={room.id} people={readers} size={24} /><span className="truncate">{room.name}</span></>
        : them ? <PairName picture={<RoomAvatar room={room.id} person={them} size={24} />} name={them.name} word={t("rooms.and")} face={<RoomFace room={room.id} person={them} size={16} />} assistant={them.assistant} />
          : <><span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-field text-ink-3"><Icon name="link" size={13} /></span><span className="truncate">{roomName(room)}</span></>}
    </span>
    <span className="flex min-w-0 items-center gap-1.5 text-label text-ink-3 @max-[34rem]/people:hidden">
      {group ? <>
        <span aria-hidden className="flex shrink-0 items-center">
          <GroupFaces room={room.id} people={readers.slice(0, FACES)} size={18} />
          {/* those the faces leave out, in one more circle over the last */}
          {readers.length > FACES && <span data-more="" className="relative -ml-1.5 flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-field px-1 text-[9px] font-semibold text-ink-2 ring-[1.5px] ring-page">+{readers.length - FACES}</span>}
        </span>
        <span aria-hidden className="tabular-nums">{readers.length + 1}</span><span className="sr-only">{t("rooms-people.members", { count: readers.length + 1 })}</span>
      </> : them?.team && <span className="truncate" title={them.team}>{them.team}</span>}
    </span>
    <span data-says="" title={says} className={cx("truncate text-label @max-[34rem]/people:hidden", loud ? "text-attention" : "text-ink-3")}>{says}</span>
    <span className="flex justify-end">{needs > 0 ? <NeedsMark count={needs} /> : !connecting && unread && <StatusMark state="unread" />}</span>
    <span className="text-right text-label text-ink-3 tabular-nums">{time}</span>
  </>;
  if (connecting) return <button type="button" data-people-row={room.id} aria-haspopup="dialog" onClick={() => onConnect({ room: room.id })} className={look}>{inside}</button>;
  const to: Route = { name: "chat", id: room.id };
  return (
    <a href={href(to)} data-people-row={room.id} className={look}
      onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return; e.preventDefault(); navigate(to); }}
      // the middle button: a quick look beside the page
      onAuxClick={(e) => { if (e.button === 1) { e.preventDefault(); openChatBeside(room.id); } }}>{inside}</a>
  );
});
