// What an Agent is called: the title of its row in the sidebar, the same on every surface that names one.
import { useHerdrTabName } from "./agents-display";
import { sessionTitle } from "./format";
import { resolveA2ASession, type SessionStoreSlice } from "./session-address";
import { useStore } from "./store";
import type { Todo, TodoAgent } from "./todos";

/** Its row, where the sessions have it. A chat's complete row is no longer refreshed once the chat closes: the list's row is the one
 *  the sidebar draws. */
function rowOf(store: SessionStoreSlice, mid: string | undefined, sid: string) {
  const found = resolveA2ASession(store, mid, sid);
  return { row: found.session && store.sessionSummaries.find((s) => s.machine_id === found.mid && s.session_id === found.sid) || found.session, sid: found.sid };
}

const todoTitlesCache = new WeakMap<readonly Todo[], Map<string, { title: string; cwd: string }>>();

function todoAgentTitles(todos: readonly Todo[]): ReadonlyMap<string, { title: string; cwd: string }> {
  let map = todoTitlesCache.get(todos);
  if (!map) {
    map = new Map();
    for (const { agents } of todos) {
      for (const agent of agents ?? []) {
        if (agent.title && !map.has(agent.session_id)) {
          map.set(agent.session_id, { title: agent.title, cwd: agent.cwd ?? "" });
        }
      }
    }
    todoTitlesCache.set(todos, map);
  }
  return map;
}

/** The title of the Agent `sid` (on `mid`, where that is known); undefined for one nobody has a title of. An archived one
 *  is no longer among the sessions: its task has kept its title. */
export function agentTitle(store: SessionStoreSlice & { todos: readonly Todo[] }, mid: string | undefined, sid: string, preferTab?: boolean): string | undefined {
  const found = rowOf(store, mid, sid);
  if (found.row) return sessionTitle(found.row, preferTab);
  if (!found.sid) return undefined;
  const kept = todoAgentTitles(store.todos).get(found.sid);
  if (kept) return sessionTitle(kept, preferTab);
}

/** That title, followed in the store: it comes in late, and it changes. */
export function useAgentTitle(mid: string | undefined, sid: string): string | undefined {
  const preferTab = useHerdrTabName();
  return useStore((s) => agentTitle(s, mid, sid, preferTab));
}

/** The same for Agents that a task names, each in its place. One that has no title yet goes by its folder, as in the sidebar. */
export function useAgentTitles(agents: readonly Pick<TodoAgent, "machine_id" | "session_id" | "title" | "cwd">[]): string[] {
  const preferTab = useHerdrTabName();
  return useStore((s) => agents.map((a) => agentTitle(s, a.machine_id, a.session_id, preferTab) ?? sessionTitle({ title: a.title ?? "", cwd: a.cwd ?? "" }, preferTab)));
}

/** Whether two names are one, however they are spaced. */
export const sameTitle = (a: string, b: string) => a.replace(/\s+/g, " ").trim().toLowerCase() === b.replace(/\s+/g, " ").trim().toLowerCase();

/** An Agent's title without the number the manager puts before a helper's, in its own language, for lists of all Agents. */
export const ownTitle = (title: string) => title.replace(/^(?:Collaboration|协作) \d+ · /, ""); // i18n-ignore: the manager's words

/** What the Agents of the task called `task` are called on its page: by their titles, and one that has none, or bears the task's own, by
 *  what it is to the task (`called`). Whose helper one is the place in the tree says, not a number before its title. */
export function useTeamNames(team: readonly { agent: TodoAgent; called: string }[], task: string): string[] {
  const preferTab = useHerdrTabName();
  return useStore((s) => team.map(({ agent, called }) => {
    const { row } = rowOf(s, agent.machine_id, agent.session_id), title = ownTitle((row ? sessionTitle(row, preferTab) : agent.title?.trim()) ?? "");
    return !title || sameTitle(title, task) ? called : title;
  }));
}
