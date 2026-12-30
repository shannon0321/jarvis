// Shared goals and the owner's private task zones stay mounted under the detail page for Back.
import { useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { leaveColumn } from "../../lib/panel";
import { waitsForOwner, type MissionRow } from "../../lib/mission";
import { TasksOf } from "../../lib/room-task";
import { setRoomMuted } from "../../lib/room-talk";
import { isGroup, partnerOf, readersOf, useRoom, whoseAssistant } from "../../lib/rooms";
import { stateName } from "../../lib/state-labels";
import type { RoomRow } from "../../lib/types";
import { Button, Loading, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { lazyDialog } from "../../ui/LazyOverlay";
import { PageHead } from "../../ui/PageHead";
import "../cockpit/cockpit.css";
import { Glide } from "../cockpit/Glide";
import { useMission, useRailClock } from "../cockpit/mission-context";
import type { AgentRef } from "../cockpit/rail-context";
import { ReminderRow } from "../cockpit/Reminders";
import { Zone } from "../cockpit/Row";
import { TaskRow } from "../cockpit/TaskRow";
import { GoalDetail } from "./SharedGoal";
import { SharedGoals } from "./SharedGoals";
import { RoomAvatar, RoomFace } from "./parts";

// asked for by a press, so its code comes with the press
const DisconnectChat = lazyDialog(() => import("./DisconnectChat").then((m) => m.DisconnectChat));

/** How far down a zone the last task that waits for the owner stands: a fold begins below it. */
const pinned = (rows: readonly MissionRow[]) => rows.findLastIndex(waitsForOwner) + 1;

export function ChatTasks({ room: id, agent, goal }: { room: string; agent?: AgentRef; goal?: string }) {
  const heading = useRef<HTMLHeadingElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const selected = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    if (goal) heading.current?.focus({ preventScroll: true });
    else if (selected.current) {
      const rows = list.current?.querySelectorAll<HTMLElement>("[data-shared-goal]");
      const row = Array.from(rows ?? []).find((el) => el.dataset.sharedGoal === selected.current);
      (row?.querySelector("button") ?? heading.current)?.focus({ preventScroll: true });
    }
    selected.current = goal;
  }, [goal]);
  const { room, here } = useRoom(id), mission = useMission(), now = useRailClock();
  const shared = room && (room.state === "open" || room.state === "closed");
  const ofChat = (rows: readonly MissionRow[]) => rows.filter((row) => row.todo?.room_id === id);
  const active = ofChat([...mission.fresh, ...mission.active]), waiting = ofChat(mission.waiting), done = ofChat(mission.done), reminders = ofChat(mission.reminders);
  const some = active.length + waiting.length + done.length + reminders.length > 0;
  const order = [active, waiting, done, reminders].map((rows) => rows.map((row) => row.id).join()).join("|");
  const line = (row: MissionRow) => <li key={row.id} data-flip={row.id}><TaskRow row={row} now={now} agent={agent} /></li>;
  return (
    <section data-chat-tasks={id} aria-label={t("rooms-tasks.tasks_in_chat")} className="flex min-h-0 flex-1 flex-col">
      <PageHead><h2 ref={heading} tabIndex={-1} className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink outline-none">{t(goal ? "rooms-tasks.detail" : "rooms-tasks.tasks_in_chat")}</h2></PageHead>
      {goal && room && <div data-task-scroll="" className="min-h-0 flex-1 scroll-p-ring overflow-y-auto overscroll-contain px-4 pt-3 pb-6">
        <GoalDetail key={goal} room={room} id={goal} onReply={leaveColumn} />
      </div>}
      <div ref={list} className={goal ? "hidden" : "flex min-h-0 flex-1 flex-col"}>
        <Glide order={order} className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
          <div data-rail-scroll className="min-h-0 flex-1 scroll-p-ring overflow-x-clip overflow-y-auto overscroll-contain scrollbar-none">
            <div className="px-2 pt-2 pb-6">
              {shared && <SharedGoals room={room} />}
              {some && shared && <h3 data-local-tasks="" className="mt-3 flex items-center gap-1.5 border-t border-line px-2.5 pt-3 text-label font-medium text-ink-3 first:mt-0 first:border-0 first:pt-0">
                <Icon name="lock" size={12} />{t("rooms.only_you")}
              </h3>}
              <TasksOf.Provider value={id}>
                <Zone id="active" title={t("cockpit.zone_active")} rows={active} pinnedCount={pinned(active)} ground render={line} />
                <Zone id="waiting" title={stateName("waiting")} rows={waiting} render={line} />
                <Zone id="done" title={t("cockpit.done_today")} rows={done} pinnedCount={pinned(done)} home render={line} />
                <Zone id="reminders" title={t("cockpit.reminders")} rows={reminders} pinnedCount={pinned(reminders)} render={(row) => row.todo && <ReminderRow key={row.id} todo={row.todo} due={row.asking} />} />
              </TasksOf.Provider>
              {!mission.loaded && <Loading />}
              {room ? <Chat room={room} /> : here && <p className="px-2.5 pt-4 text-meta text-ink-3">{t("rooms-tasks.gone")}</p>}
            </div>
          </div>
        </Glide>
      </div>
    </section>
  );
}

/** Under the tasks: who reads the chat, each person beside their assistant with their team, and what can be done about it.
 *  Who left a group reads it no more. */
function Chat({ room }: { room: RoomRow }) {
  const group = isGroup(room), them = partnerOf(room), [asking, setAsking] = useState(false);
  const readers = group ? [room.people[0], ...readersOf(room)] : room.people;
  const mute = () => void setRoomMuted(room.id, !room.muted).catch((e) => toast(errorText(e), "error"));
  return (
    <>
      <div data-chat-readers className="mt-4 border-t border-line pt-3 first:mt-0 first:border-0 first:pt-0">
        <h3 className="flex h-7 items-center gap-1.5 px-2.5 text-label font-medium text-ink-3">{t("rooms-tasks.who_reads")}<span className="font-normal tabular-nums">{readers.length * 2}</span></h3>
        <ul>
          {readers.map((person) => (
            <li key={person.side} data-reader={person.side} className="grid grid-cols-[32px_minmax(0,1fr)_32px_minmax(0,1fr)] items-center gap-x-2.5 px-2.5 py-1.5">
              <RoomAvatar room={room.id} person={person} size={32} />
              <span className="min-w-0 leading-[1.35]">
                <span className="block text-meta font-medium text-ink [overflow-wrap:anywhere]">{person.name}{person.side === room.me && <span className="font-normal text-ink-3"> {t("rooms-tasks.you")}</span>}</span>
                {person.team && <span data-team="" title={person.team} className="block truncate text-label text-ink-3">{person.team}</span>}
              </span>
              <RoomFace room={room.id} person={person} size={32} />
              <span className="min-w-0 leading-[1.35]">
                <span className="block text-meta font-medium text-ink [overflow-wrap:anywhere]">{person.assistant}</span>
                <span className="block truncate text-label text-ink-3">{person.side === room.me ? t("rooms-tasks.your_assistant") : whoseAssistant(person)}</span>
              </span>
            </li>
          ))}
        </ul>
      </div>
      {/* an invitation and the comparing of words end on their own page, and an ended chat is removed from there too (SharedChat.tsx) */}
      {(group || them) && room.state === "open" && (
        <div className="mt-3 flex flex-wrap gap-1 border-t border-line pt-2">
          <Button size="sm" tone="quiet" icon={room.muted ? "bellOff" : "bell"} testId="chat-mute" onClick={mute}>{t(room.muted ? "rooms-tasks.unmute" : "rooms-tasks.mute")}</Button>
          <Button size="sm" tone="quiet" icon="unlink" testId="chat-leave" onClick={() => setAsking(true)}>{group ? t("rooms-tasks.leave_group") : t("rooms-tasks.disconnect")}</Button>
        </div>
      )}
      {asking && <DisconnectChat open room={room.id} person={them?.name} closed={false} onClose={() => setAsking(false)} />}
    </>
  );
}
