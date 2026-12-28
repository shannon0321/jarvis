// The mission every part of the cockpit draws, worked out once per change of the store, so the rail, the strip, the tray of
// questions and the chat's anchors change in the same frame.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useScopedTodos } from "../../lib/current-assistant";
import { usePairingsRead } from "../../lib/a2a-pairing";
import { useAssistantName } from "../../lib/assistant-identity";
import { useDecisions } from "../../lib/decisions";
import { useInteractiveTerminalsKnown } from "../../lib/interactive-terminals";
import { useShownManager } from "../../lib/manager-choice";
import { machineWithHub } from "../../lib/mesh";
import { justFinished, missionOf, taskLook, type Mission, type MissionRow, type TaskLook } from "../../lib/mission";
import { EMPTY_MISSION as EMPTY, MissionContext, missionStore, useMissionPart, type MissionView } from "../../lib/mission-store";
import { useNeedsYou } from "../../lib/needs-you";
import { chatOfAction, chatPlaces, useRooms } from "../../lib/rooms";
import { sharedClock } from "../../lib/shared-clock";
import { useStableValue } from "../../lib/stable-lines";
import { useStore } from "../../lib/store";
import { useTodoLookup, useTodoMinute } from "../../lib/todo-owner-needs";
import { useShownOffline } from "../ManagerParts";

export { useMission, useMissionPart, useTaskState } from "../../lib/mission-store";

/** How long work that just finished stands at the top of the rail before it folds into today's. */
export const FRESH_MS = 2300;

/** There is no task at all: the rail has nothing to list. While the lists are read, that is so of an
 *  assistant whose main conversation has not begun, so that its first page is drawn once, where it stays. */
export function useNothingListed(): boolean {
  const fresh = useStore((s) => Boolean(s.assistant && !s.assistant.main));
  return useMissionPart((m) => (m.known || m.reading && fresh) && !m.tasks.size);
}

/** The rail's clock: how long ago. */
export const useRailClock = sharedClock(15_000);

/** How the work of a row stands now: its mark, its word and its line (lib/mission.ts taskLook). */
export function useLookOf(): (row: MissionRow) => TaskLook {
  const online = useMissionPart((mission) => mission.online);
  return (row) => taskLook(row, online);
}

/** The lists the mission is made of answer one after another. A count drawn from some of them is wrong, so none is drawn
 *  until each was read, or for this long. */
const READ_WITHIN_MS = 1500;

function useAllRead(): boolean {
  const manager = useShownManager();
  const rows = useStore((s) => s.loaded && s.todosLoaded);
  const decisions = useDecisions(manager).read;
  const pairings = usePairingsRead(manager);
  const terminals = useInteractiveTerminalsKnown();
  const [waited, setWaited] = useState<string>();
  useEffect(() => {
    const timer = setTimeout(() => setWaited(manager), READ_WITHIN_MS);
    return () => clearTimeout(timer);
  }, [manager]);
  return waited === manager || Boolean(rows && decisions && pairings && terminals);
}

export function MissionProvider({ children }: { children: ReactNode }) {
  const todos = useScopedTodos();
  const allRead = useAllRead();
  const loaded = useStore((s) => s.todosLoaded) && allRead;
  const interactions = useStore((s) => s.interactions);
  const online = useStore((s) => s.conn === "online");
  const unread = Boolean(useDecisions(useShownManager()).error);
  const failed = useStore((s) => Boolean(s.todosError)) || unread;
  const offline = Boolean(useShownOffline());
  const lookup = useTodoLookup();
  const minute = useTodoMinute();
  const needsYou = useNeedsYou();
  const name = useAssistantName(); // its rows' words name the assistant
  // which conversation is a shared chat's, and what each chat is called: what it asks is told as the chat's
  const chats = useStableValue(chatPlaces(useRooms().rooms));
  const away = useStore((s) => JSON.stringify(s.machines.flatMap((m) => m.online === false ? [[m.id, machineWithHub(m.id, s.machines)]] : [])));
  // Recompute the rail and the badge together when the next reminder comes due.
  const mission = useMemo(() => {
    const all = missionOf({ loaded, todos, needsYou, lookup, interactions, offline: new Map<string, string>(JSON.parse(away)), chatOf: (action) => chatOfAction(action, chats), now: Date.now() });
    return allRead ? all : { ...EMPTY, tasks: all.tasks };
  }, [loaded, allRead, todos, needsYou, lookup, interactions, away, minute, name, chats]);

  // Found while drawing, so work that finished is never counted as today's for a frame before its card stands.
  const [seen, setSeen] = useState<{ mission: Mission; fresh: readonly string[]; reopened: ReadonlyMap<string, number> }>({
    mission: EMPTY, fresh: [], reopened: new Map(),
  });
  let { fresh, reopened } = seen;
  if (seen.mission !== mission) {
    const finished = justFinished(seen.mission, mission);
    const still = fresh.filter((id) => mission.done.some((row) => row.id === id));
    fresh = finished.length ? [...finished, ...still] : still.length === fresh.length ? fresh : still;
    const next = new Map(reopened);
    for (const row of mission.active) {
      const old = seen.mission.tasks.get(row.id);
      if (row.group && old?.place?.zone === "done") {
        const added = row.group.total - (old.group?.total ?? 0);
        if (added > 0) next.set(row.id, added);
      }
    }
    for (const id of next.keys()) if (!mission.active.some((row) => row.id === id)) next.delete(id);
    if (next.size !== reopened.size || [...next].some(([id, count]) => reopened.get(id) !== count)) reopened = next;
    setSeen({ mission, fresh, reopened });
  }
  const held = useRef(false);
  const hold = useCallback((on: boolean) => { held.current = on; }, []);
  useEffect(() => {
    if (!fresh.length && !reopened.size) return;
    let timer = setTimeout(function settle() {
      if (held.current) timer = setTimeout(settle, 300);
      else setSeen((s) => ({ ...s, fresh: [], reopened: new Map() }));
    }, FRESH_MS);
    return () => clearTimeout(timer);
  }, [fresh, reopened]);

  // A push makes every question anew. While they say the same they stay the same objects, so what reads them is not drawn again for them.
  const needs = useStableValue(mission.needs);
  const view = useMemo<MissionView>(() => {
    const now = new Set(fresh);
    const active = reopened.size ? mission.active.map((row) => ({ ...row, added: reopened.get(row.id) })) : mission.active;
    return { ...mission, needs, active, fresh: mission.done.filter((row) => now.has(row.id)), done: now.size ? mission.done.filter((row) => !now.has(row.id)) : mission.done, online, known: loaded && !failed && !offline, reading: !loaded && !failed && !offline, hold };
  }, [mission, needs, fresh, reopened, online, loaded, failed, offline, hold]);
  const [store] = useState(() => missionStore(view));
  // before the browser paints: the rail and the chat change in one frame
  useLayoutEffect(() => store.publish(view), [store, view]);
  return <MissionContext.Provider value={store}>{children}</MissionContext.Provider>;
}
