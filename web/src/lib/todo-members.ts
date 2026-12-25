// A to-do's people as the page and the counts read them. A supervisor Agent (a row with source "leader") supervises the
// to-do's Agents and does not do its work; the working Agents are its members, each possibly with a part of the to-do
// (`assignment`). Nothing here asks the hub; every field read is optional, so an older hub's to-do reads as before.
import { isSupervisorSession } from "./seen-outbox";
import { byTime, timeMs } from "./times";
import type { Todo, TodoAgent } from "./todos";
import type { Session } from "./types";

const onIt = (a: TodoAgent) => !a.released_at && !a.dismissed_at;

/** The supervisor Agent's row. */
export const isSupervisorAgent = (a: Pick<TodoAgent, "source">) => a.source === "leader";

/** The one order of a to-do's Agents, for every list of them and for whom to name first: who does the work, then who was brought
 *  in to help, each by when it joined, and its supervisor last. The hub's own order starts with whoever joined last. */
export const byPart = (a: TodoAgent, b: TodoAgent): number => {
  const rank = ({ source }: TodoAgent) => source === "leader" ? 2 : source === "spawned" ? 1 : 0;
  return rank(a) - rank(b) || byTime(a.linked_at, b.linked_at);
};

/** The Agents doing the to-do's work that are still on it, in that order: every Agent but its supervisor. */
export function memberAgents(todo: Pick<Todo, "agents">): TodoAgent[] {
  return (todo.agents ?? []).filter((a) => !a.released_at && !isSupervisorAgent(a)).sort(byPart);
}

/**
 * The Agents a to-do's status, counts and "all stopped" read: its members, never its supervisor. A to-do whose only
 * Agent is its supervisor (a request root that hands its pieces out) has nobody else, so its supervisor stands in for
 * it, as before; the page's own member count never does.
 */
export function countedAgents(todo: Pick<Todo, "agents">): TodoAgent[] {
  const members = memberAgents(todo);
  return members.length ? members : (todo.agents ?? []).filter((a) => !a.released_at);
}

/** Who does the task: the first of the Agents on it now, else of the last that were; never its supervisor or a reviewer. */
export function ownerAgent(todo: Pick<Todo, "agents">): TodoAgent | undefined {
  const own = (todo.agents ?? []).filter((a) => !a.dismissed_at && !a.start_error && !isSupervisorAgent(a) && a.source !== "review");
  const left = (a: TodoAgent) => a.released_at ? timeMs(a.released_at) : Number.POSITIVE_INFINITY;
  return own.sort((a, b) => left(a) === left(b) ? byPart(a, b) : left(b) - left(a))[0];
}

/** Whether the page numbers its criteria: only when some member has a part, so a one-Agent to-do looks as before. */
export function hasParts(todo: Pick<Todo, "agents">): boolean {
  return memberAgents(todo).some((a) => !!a.assignment);
}

/** The Agents of a task several share (a team: two or more members, each with its part); none for any other to-do. The
 *  row, the overview's card and the page name them as one task's workers. */
export function teamMembers(todo: Pick<Todo, "agents">): TodoAgent[] {
  const members = memberAgents(todo).filter(onIt);
  return members.length > 1 && members.some((a) => !!a.assignment) ? members : [];
}

/** The roles of the members that answer for a criterion of the to-do (their parts name it), in the to-do's order. */
export function criterionOwners(todo: Pick<Todo, "agents">, criterion: string): string[] {
  const text = criterion.trim();
  return memberAgents(todo).filter(onIt).flatMap((a) => {
    const role = a.assignment?.title?.trim();
    return role && a.assignment?.criteria?.some((c) => c.trim() === text) ? [role] : [];
  });
}

const roleIndex = new WeakMap<readonly Todo[], Map<string, string>>();

/** The role each Agent has on the open to-do it shares with others, by session (`<machine>/<session>`): how a sidebar row
 *  tells one worker of a team task from another. Indexed once per list of to-dos. */
export function memberRoles(todos: readonly Todo[]): ReadonlyMap<string, string> {
  let index = roleIndex.get(todos);
  if (!index) {
    index = new Map();
    for (const todo of todos) {
      if (todo.done_at) continue;
      for (const a of teamMembers(todo)) {
        const role = a.assignment?.title?.trim();
        if (role && a.session_id) index.set(`${a.machine_id}/${a.session_id}`, role);
      }
    }
    roleIndex.set(todos, index);
  }
  return index;
}

const supervisorIndex = new WeakMap<readonly Todo[], Map<string, string>>();

/** The to-dos' supervisor Agents by session (`<machine>/<session>`), each with the title of the to-do it supervises:
 *  how the sidebar and the Agents list tell a supervisor's session from a worker's. Indexed once per list of to-dos. */
export function supervisorSessions(todos: readonly Todo[]): ReadonlyMap<string, string> {
  let index = supervisorIndex.get(todos);
  if (!index) {
    index = new Map();
    for (const todo of todos) {
      if (todo.done_at) continue;
      for (const a of todo.agents ?? []) if (isSupervisorAgent(a) && onIt(a) && a.session_id) index.set(`${a.machine_id}/${a.session_id}`, todo.title);
    }
    supervisorIndex.set(todos, index);
  }
  return index;
}

const allSupervisorIndex = new WeakMap<readonly Todo[], Set<string>>();

/** Every supervisor Agent session key (`<machine>/<session>`) across open and closed to-dos, used by legacy sidebar filtering. */
export function allSupervisorSessionKeys(todos: readonly Todo[]): ReadonlySet<string> {
  let index = allSupervisorIndex.get(todos);
  if (!index) {
    index = new Set();
    const activeWorkers = new Set<string>();
    for (const todo of todos) {
      for (const a of todo.agents ?? []) {
        if (!a.session_id) continue;
        const key = `${a.machine_id}/${a.session_id}`;
        if (isSupervisorAgent(a)) index.add(key);
        else if (!todo.done_at && onIt(a)) activeWorkers.add(key);
      }
    }
    for (const key of activeWorkers) index.delete(key);
    allSupervisorIndex.set(todos, index);
  }
  return index;
}

/** Whether `(mid, sid)` is a Supervisor Agent's own session (`todo_role === "leader"` or indexed as a to-do leader). */
export function isSupervisorChatSession(
  session: Pick<Session, "assistant" | "todo_role"> | null | undefined,
  todos: readonly Todo[],
  mid: string,
  sid: string,
): boolean {
  if (session?.assistant) return false;
  if (session && isSupervisorSession(session)) return true;
  return allSupervisorSessionKeys(todos).has(`${mid}/${sid}`);
}
