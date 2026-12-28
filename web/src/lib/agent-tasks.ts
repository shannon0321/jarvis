// The tasks an Agent has or had: those it works on, supervises, dispatched or was asked about. The rail beside its
// conversation shows one of them; the others are a list to pick from.
import { ownerAgent } from "./todo-members";
import { compareTodosByClosure, compareTodosByCreation, type Todo, type TodoAgent } from "./todos";
import type { Session } from "./types";

interface ConversationTasksMatch {
  mid?: string;
  linkedTodoIds?: ReadonlySet<string>;
}

export function conversationTasks(
  todos: readonly Todo[],
  sid: string,
  manager: string,
  fallbackManager: string,
  match?: ConversationTasksMatch,
) {
  const mid = match?.mid;
  const linkedTodoIds = match?.linkedTodoIds;
  return todos.filter((todo) => {
    if (linkedTodoIds?.has(todo.id)) return true;
    if (todo.agents?.some((agent) => agent.session_id === sid && (!mid || agent.machine_id === mid) && !agent.dismissed_at)) return true;
    if (todo.responsible?.kind === "session" && todo.responsible.session_id === sid &&
      (!mid || !todo.responsible.machine_id || todo.responsible.machine_id === mid)) return true;
    return (todo.manager ?? fallbackManager) === manager &&
      (todo.origin === sid || todo.supervision?.supervisor === sid);
  });
}

interface AgentTasks {
  /** Still to do: what needs the owner first, then what runs, then the newest. */
  open: Todo[];
  /** No longer this Agent's: what it handed on, then what is closed, the last first. */
  closed: Todo[];
  /** Who works on each task it handed on, by the task's id. */
  handed: ReadonlyMap<string, TodoAgent>;
}

/** Who has the open task now that `agent` was let go from it; none while it is still on it, or nobody took it over. */
function handedOnTo(todo: Todo, agent: { mid: string; sid: string }, linked?: string): TodoAgent | undefined {
  const own = (a: TodoAgent) => a.machine_id === agent.mid && a.session_id === agent.sid;
  const links = (todo.agents ?? []).filter((a) => own(a) && !a.dismissed_at);
  if (todo.done_at || todo.id === linked || !links.length || !links.every((a) => a.released_at && a.source !== "leader")) return;
  const now = ownerAgent(todo);
  return now && !now.released_at && !own(now) ? now : undefined;
}

/** An Agent's tasks in their order, the one to show first at the head. `linked`: the one its own row says it is on. */
function inOrder(mine: readonly Todo[], agent: { mid: string; sid: string }, linked?: string, rank = (_: Todo) => 0): AgentTasks {
  const handed = new Map(mine.flatMap((todo) => {
    const to = handedOnTo(todo, agent, linked);
    return to ? [[todo.id, to] as const] : [];
  }));
  return {
    open: mine.filter((todo) => (todo.done_at === undefined || todo.done_at === null) && !handed.has(todo.id)).sort((a, b) => rank(a) - rank(b) || compareTodosByCreation(a, b)),
    closed: [...mine.filter((todo) => handed.has(todo.id)).sort(compareTodosByCreation), ...mine.filter((todo) => typeof todo.done_at === "string").sort(compareTodosByClosure)],
    handed,
  };
}

/** Every task of the Agent. */
export function agentTasks(todos: readonly Todo[], agent: { mid: string; sid: string }, options: {
  manager: string;
  fallbackManager: string;
  session?: Pick<Session, "todo" | "completed_todo">;
  asking: (id: string) => boolean;
  running: (id: string) => boolean;
}): AgentTasks {
  const { manager, fallbackManager, session, asking, running } = options;
  const linkedTodoIds = new Set([session?.todo?.id, session?.completed_todo?.id].filter((id): id is string => Boolean(id)));
  const mine = conversationTasks(todos, agent.sid, manager, fallbackManager, { mid: agent.mid, linkedTodoIds });
  // its row names a task the list does not hold (yet): the title is known, the rest is read when it is shown
  for (const link of [session?.todo, session?.completed_todo]) {
    if (link && !mine.some((todo) => todo.id === link.id)) mine.push({ id: link.id, title: link.title, manager, light: true, created_at: "", updated_at: "", done_at: link === session?.completed_todo ? "" : undefined });
  }
  return inOrder(mine, agent, session?.todo?.id, (todo) => asking(todo.id) ? 0 : running(todo.id) ? 1 : 2);
}

const agentTodoIndex = new WeakMap<readonly Todo[], Map<string, Todo[]>>();

function todosForAgent(todos: readonly Todo[], mid: string, sid: string): readonly Todo[] {
  let index = agentTodoIndex.get(todos);
  if (!index) {
    index = new Map();
    for (const todo of todos) {
      if (!todo.agents?.length) continue;
      const seen = new Set<string>();
      for (const a of todo.agents) {
        if (a.dismissed_at) continue;
        const k = `${a.machine_id}/${a.session_id}`;
        if (seen.has(k)) continue;
        seen.add(k);
        const list = index.get(k);
        if (list) list.push(todo);
        else index.set(k, [todo]);
      }
    }
    agentTodoIndex.set(todos, index);
  }
  return index.get(`${mid}/${sid}`) ?? [];
}

/** The task the work of an Agent belongs to: the one it is on, else the one it had last, which stands first beside it too. */
export function taskOfAgent(todos: readonly Todo[], agent: Pick<TodoAgent, "machine_id" | "session_id">): Todo | undefined {
  const { machine_id: mid, session_id: sid } = agent;
  const mine = todosForAgent(todos, mid, sid);
  if (!mine.length) return undefined;
  const { open, closed } = inOrder(mine, { mid, sid });
  return open[0] ?? closed[0];
}
