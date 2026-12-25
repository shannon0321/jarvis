// Whether something waits for the user at each assistant: the switcher's dot beside the other assistants and the one on
// the sidebar's avatar. A dot, no number: how many it is, that assistant's own page says once it is shown. It waits with
// an agent waiting (a pending card to approve or answer, or a session in Needs you), a task under Needs you, or an inbox
// item that needs the user (`inbox_needs_you` of the roster; an older hub has none). All of it is in what the hub already
// pushes: sessions, cards and tasks carry their `manager`.
import { useMemo } from "react";
import type { AgentMutes } from "./agent-groups";
import { stateOf } from "./format";
import { requestHome } from "./child-sessions";
import { installedManagers, multiManager, ownerIn, useRoster, type ManagerList } from "./managers";
import { isMuted } from "./session-actions";
import { directoryVisibleCards, useFullAgentSessions } from "./sessions";
import { useStore } from "./store";
import type { Todo } from "./todos";
import type { Interaction, Session } from "./types";

const NO_MUTES: AgentMutes = { spaces: [], sessions: [] };

/** The agents waiting for the user, per manager id (the same rule on every client): a session of the manager that is
 *  not a quiet task's and not muted, with a pending card or in Needs you, counts once however many cards it has; a
 *  pending card on no session (a script's request) counts by itself. A card is muted as in the Inbox's list of agents
 *  waiting (lib/inbox.ts interactionMuted): its session, or its session's space, is. The assistant's own conversations
 *  count by their cards only, as the sidebar's Needs you leaves them out. */
export function waitingAgents(list: ManagerList, sessions: readonly Session[], interactions: readonly Interaction[], mutes: AgentMutes = NO_MUTES): Record<string, number> {
  const waiting = new Map<string, Set<string>>();
  const add = (manager: string | undefined, key: string) => {
    const id = ownerIn(list, manager);
    if (!waiting.has(id)) waiting.set(id, new Set());
    waiting.get(id)!.add(key);
  };
  const keyOf = (mid: string, sid: string) => `${mid}/${sid}`;
  const byKey = new Map(sessions.map((s) => [keyOf(s.machine_id, s.session_id), s]));
  const counted = (s: Session) => !s.quiet && !isMuted(s, mutes);
  for (const s of sessions) if (!s.assistant && counted(s) && stateOf(s) === "needs_you") add(s.manager, keyOf(s.machine_id, s.session_id));
  for (const ix of interactions) {
    if (!ix.session_id) {
      add(ix.manager, `card:${ix.id}`);
      continue;
    }
    // a child session's card counts for its parent (#5120): one agent waiting, however many of its children ask
    const home = requestHome(ix);
    const key = keyOf(ix.machine_id, home);
    const s = byKey.get(key);
    // a session not in the list (not read yet): muted by its own switch only, as interactionMuted does
    if (s ? !counted(s) : isMuted({ machine_id: ix.machine_id, session_id: home }, mutes)) continue;
    add(ix.manager, key);
  }
  return Object.fromEntries([...waiting].map(([id, keys]) => [id, keys.size]));
}

/** The installed assistants something waits for the user at. */
export function waitingManagers(list: ManagerList, sessions: readonly Session[], interactions: readonly Interaction[], todos: readonly Todo[], mutes: AgentMutes = NO_MUTES): ReadonlySet<string> {
  const agents = waitingAgents(list, sessions, interactions, mutes);
  const tasks = new Set(todos.filter((todo) => todo.view?.section === "needs_you").map((todo) => ownerIn(list, todo.manager)));
  return new Set(installedManagers(list).filter((m) => agents[m.id] || tasks.has(m.id) || (m.inbox_needs_you ?? 0) > 0).map((m) => m.id));
}

export const NONE_WAITING: ReadonlySet<string> = new Set();

/** waitingManagers for the roster as it is now; empty with one assistant (nothing shows it then, and the complete list
 *  of agents is not asked for). */
export function useWaitingManagers(): ReadonlySet<string> {
  const roster = useRoster();
  const several = multiManager(roster);
  const { sessions } = useFullAgentSessions(several);
  const interactions = useStore((s) => directoryVisibleCards(s.interactions));
  const todos = useStore((s) => s.todos);
  const mutes = useStore((s) => s.mutes);
  return useMemo(() => (several ? waitingManagers(roster, sessions, interactions, todos, mutes) : NONE_WAITING), [several, roster, sessions, interactions, todos, mutes]);
}
