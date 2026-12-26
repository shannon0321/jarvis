// What a task waits for from upstream: the tasks it is to see done first, and the Agents whose answer its own Agents wait
// for. Read from what the manager already said (a dependency, a park's hand-over, a session's work state) and nothing
// else: views/cockpit/WaitChain.tsx draws it at the top of a task's page, TreeRows.tsx on a subtask's second line.
import { t } from "../i18n";
import { agentLook } from "./agent-look";
import { foldedState } from "./child-sessions";
import { sessionTitle } from "./format";
import { closedWord, mainHasIt, taskLook, type Mission, type MissionNeed, type MissionRow, type TaskState } from "./mission";
import { waitingOn } from "./task-dependencies";
import { byTime } from "./times";
import { countedAgents, ownerAgent } from "./todo-members";
import { closedUndone, type SessionLookup, type Todo } from "./todos";
import type { Machine, Session } from "./types";

/** How one waited for stands, as its mark draws it: a task by where it stands, an Agent by what it does. */
export type WaitState = TaskState | "agent" | "unknown";

export interface WaitTask {
  kind: "task";
  key: string;
  todoId: string;
  title: string;
  state: WaitState;
  /** It ended without being done, so whoever waits for it does so for good; `ending` says how, in a word. */
  broken: boolean;
  ending?: string;
  /** The goal it is a part of, where that is not ours. */
  parent?: string;
  byMain?: boolean;
  /** Whoever does it. */
  worker?: { mid: string; sid: string; agent?: string; session?: Session; title: string };
}

interface WaitAgent {
  kind: "agent";
  key: string;
  title: string;
  state: WaitState;
  /** Where it is to be read; none where only its name is known. */
  agent?: { mid: string; sid: string };
  session?: Session;
  /** The open task it is on, where that is another than ours. */
  on?: { id: string; title: string };
}

export type WaitUpstream = WaitTask | WaitAgent;

export interface WaitChain {
  waitingOn: WaitUpstream[];
  /** Since when it has waited, where anything says. */
  since?: string;
}

interface WaitContext {
  tasks: Mission["tasks"];
  lookup: SessionLookup;
  machines: readonly Machine[];
  needs: readonly MissionNeed[];
  online: boolean;
}

type AgentRef = NonNullable<NonNullable<Session["work"]>["agent"]>;

const NOTHING: WaitChain = { waitingOn: [] };

// what broke is first, then what asks the owner, what is at work, what waits, what is out of reach and what is over
const RANK: Record<WaitState, number> = { failed: 0, undone: 0, needs: 1, live: 2, handed: 2, waits: 3, agent: 3, unknown: 3, away: 4, done: 5 };

function tasksWaitedFor(todo: Todo, { tasks, lookup, online }: WaitContext): WaitTask[] {
  // a manager of before names the prerequisites by id alone: what they are called is what the list has
  const known = new Map((todo.prerequisite_blockers ?? []).flatMap((id) => {
    const dep = tasks.get(id)?.todo, goal = dep?.part_of ? tasks.get(dep.part_of)?.todo : undefined;
    return [dep, goal].flatMap((x) => x ? [[x.id, x] as const] : []);
  }));
  const waits = new Map(waitingOn(todo, known).map((dep) => [dep.id, dep]));
  // a park that hands over to another task waits for that one too
  const handoff = todo.supervision?.state === "parked" ? todo.supervision.parked?.handoff : undefined;
  if (handoff && !waits.has(handoff.todo_id)) waits.set(handoff.todo_id, { id: handoff.todo_id, title: handoff.title });
  return [...waits.values()].map(({ id, title, parent, ended }) => {
    const row = tasks.get(id), dep = row?.todo;
    const broken = Boolean(ended || dep && closedUndone(dep));
    const state: WaitState = broken ? "failed" : row ? taskLook(row, online).state : "unknown";
    const goal = dep?.part_of && dep.part_of !== todo.part_of && dep.part_of !== todo.id ? tasks.get(dep.part_of)?.title : undefined;
    const doer = dep && !broken ? ownerAgent(dep) : undefined;
    const session = doer && lookup(doer.machine_id, doer.session_id);
    return {
      kind: "task", key: `task:${id}`, todoId: id, title: dep?.title.trim() || title, state, broken,
      ending: !broken ? undefined : dep && closedUndone(dep) ? closedWord(row!) : t("lib-todos.review_cancelled"),
      parent: parent ?? goal, byMain: Boolean(dep && mainHasIt(dep)),
      worker: doer && (state === "done" || !doer.released_at)
        ? { mid: doer.machine_id, sid: doer.session_id, agent: doer.agent, session, title: sessionTitle(session ?? { title: doer.title ?? "", cwd: doer.cwd ?? "" }) }
        : undefined,
    };
  });
}

/** The Agent at `ref` as one waited for: how it stands, what it is called, and the open task it is on. `own`: ours. */
export function agentUpstream(ref: AgentRef, own: string, { tasks, lookup, machines, needs, online }: WaitContext): WaitAgent {
  const { machine_id: mid, session_id: sid } = ref, session = lookup(mid, sid);
  const row = session?.todo ? tasks.get(session.todo.id) : undefined;
  const asks = needs.some(({ session: by }) => by?.mid === mid && by.sid === sid);
  const does = session && agentLook(session, row, foldedState(session)).state;
  const away = !online || does === "offline" || machines.some((m) => m.id === mid && m.online === false) || !session && Boolean(lookup.gone?.(mid, sid));
  const state: WaitState = asks || does === "needs_you" ? "needs" : away ? "away" : does === "working" ? "live" : does === "waits" ? "waits" : "agent";
  return {
    kind: "agent", key: `agent:${mid}/${sid}`, agent: { mid, sid }, session, state,
    title: session ? sessionTitle(session) : ref.label?.trim() || t("lib-format.untitled_session"),
    on: row && row.id !== own && row.place?.zone !== "done" ? { id: row.id, title: row.title } : undefined,
  };
}

function agentsWaitedFor(todo: Todo, row: MissionRow, ctx: WaitContext): { found: WaitAgent[]; since?: string } {
  const refs = new Map<string, AgentRef>(), since: string[] = [];
  // as the task's status and counts read them: a supervisor waiting for its own worker holds up nothing of the task
  for (const run of countedAgents(todo)) {
    if (run.dismissed_at) continue;
    const work = ctx.lookup(run.machine_id, run.session_id)?.work;
    if (work?.phase !== "blocked" || work.on !== "agent" || !work.agent) continue;
    refs.set(`${work.agent.machine_id}/${work.agent.session_id}`, work.agent);
    if (work.turn_at) since.push(work.turn_at);
  }
  const found = [...refs.values()].map((ref) => agentUpstream(ref, todo.id, ctx));
  // the manager named whom it waits for where no run says which session that is: a name, and nothing to press
  const who = !found.length && row.wait?.kind === "agent" ? row.wait.who : undefined;
  return { found: who ? [{ kind: "agent", key: `agent:${who}`, title: who, state: "agent" }] : found, since: since.sort(byTime)[0] };
}

/** What `todo`, whose row is `row`, waits for, the worst first. Nothing for one that is over. */
export function waitChainOf(todo: Todo, row: MissionRow, tasks: Mission["tasks"], lookup: SessionLookup, machines: readonly Machine[], needs: readonly MissionNeed[], online: boolean): WaitChain {
  if (todo.done_at || row.place?.zone === "done") return NOTHING;
  const ctx = { tasks, lookup, machines, needs, online };
  const deps = tasksWaitedFor(todo, ctx), agents = agentsWaitedFor(todo, row, ctx);
  // an Agent that does one of those tasks is said with it
  const doers = new Set(deps.flatMap(({ worker }) => worker ? [`agent:${worker.mid}/${worker.sid}`] : []));
  const waitingOn = [...deps, ...agents.found.filter(({ key }) => !doers.has(key))].sort((a, b) => RANK[a.state] - RANK[b.state]);
  if (!waitingOn.length) return NOTHING;
  const said = row.wait?.kind === "task" || row.wait?.kind === "agent" ? row.wait.since : undefined;
  return { waitingOn, since: said ?? (todo.view?.section === "waiting" ? todo.view.since : undefined) ?? agents.since };
}
