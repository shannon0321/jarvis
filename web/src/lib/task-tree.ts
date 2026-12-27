// Who is on a task: the Agents that work on it, and the ones that watch it, and the tree they form.
import { t } from "../i18n";
import { agentKey, agentPlace } from "./agent-role";
import { taskOfAgent } from "./agent-tasks";
import { byPart, isSupervisorAgent, ownerAgent } from "./todo-members";
import { descendantsOf } from "./todo-parts";
import type { TodoPlace } from "./todo-place";
import { handedIn, supervisionAgentOf, turnTaking, workerDoes, type TurnPart } from "./todo-supervisor";
import { byTime } from "./times";
import type { SessionLookup, Todo, TodoAgent } from "./todos";

/** An Agent on a task: it does the work, or it checks it (`checks`). One side at a time has the baton: `works` is at it now,
 *  `handed` is through with its part, `waits` is not at it yet, or not again. */
export interface AgentPart extends TurnPart { checks: boolean; at: "works" | "handed" | "waits" }

/** The Agents on a task, in their order (byPart), who checks it last; of finished work, who did it and who checked it. One that
 *  is still at work after its task was closed, or was given to another, stands on it and says so, until it has a new one.
 *  `live`: somebody is at work on the task. */
export function agentNodes(todo: Todo, todos: readonly Todo[], { asking, live, lookup }: { asking: boolean; live: boolean; lookup: SessionLookup }): AgentPart[] {
  const sup = todo.supervision;
  const nodes = new Map<string, AgentPart>();
  const checks = (agent: TodoAgent) => isSupervisorAgent(agent) || agentKey(agent) === sup?.supervisor;
  const put = (agent: TodoAgent, does: string, at: AgentPart["at"]) => nodes.set(agentKey(agent), { agent, does, at, checks: checks(agent) });
  if (todo.done_at) {
    const did = ownerAgent(todo), checked = supervisionAgentOf(todo, todos);
    if (did) put(did, "", "handed");
    if (checked) put(checked, sup?.state === "accepted" ? t("cockpit.turn_passed") : "", "handed");
  } else {
    const parts = descendantsOf(todo.id, todos).filter((part) => !part.done_at);
    // whose work is with the one who checks it: the task itself, or a part of it, or of a topic's
    const inCheck = [todo, ...parts].filter((task) => handedIn(task) && task.supervision?.state !== "ready_for_main_closeout");
    const checkedBy = (agent: TodoAgent) => inCheck.find((task) => task === todo || task.supervision?.supervisor === agentKey(agent));
    const session = (agent: TodoAgent) => lookup(agent.machine_id, agent.session_id);
    const at = (agent: TodoAgent): AgentPart["at"] => {
      if (asking) return "waits";
      const working = session(agent) && session(agent)!.state === "working";
      // one that is not there any more is at nothing, whatever its task says
      const gone = lookup.gone?.(agent.machine_id, agent.session_id);
      if (checks(agent)) return sup?.state === "ready_for_main_closeout" ? "handed" : !gone && checkedBy(agent) && (live || working) ? "works" : "waits";
      if (handedIn(todo) || agent.assignment?.state === "done") return "handed";
      // whoever leads the parts is at work only while it is seen to be: their work makes the task live
      return !gone && live && (parts.length ? working : working !== false) ? "works" : "waits";
    };
    for (const agent of todo.agents ?? []) {
      if (agent.released_at || agent.dismissed_at || agent.source === "review" || agent.start_error) continue;
      const now = at(agent);
      put(agent, checks(agent) || !live ? "" : agent.assignment?.state === "done" ? t("todos.member_part_done") : now === "works" ? workerDoes(todo) : "", now);
    }
    const turns = turnTaking(todo, todos, asking);
    for (const { agent, does } of turns ?? []) {
      const now = at(agent), checking = checkedBy(agent) ?? inCheck[0];
      // nobody is said to be at work who is not seen to be
      put(agent, now === "works" && checking && checking !== todo ? t("cockpit.turn_checking", { round: (checking.supervision?.round ?? 0) + 1 }) : now === "waits" && does === workerDoes(todo) ? "" : does, now);
    }
    // A parked or unstarted worker has no turn, but it still has a supervisor.
    if (!turns && !parts.length && sup?.supervisor) {
      const lead = supervisionAgentOf(todo, todos);
      if (lead && !nodes.has(agentKey(lead))) put(lead, "", at(lead));
    }
  }
  for (const agent of todo.agents ?? []) {
    if (!todo.done_at && !agent.released_at) continue;
    const session = lookup(agent.machine_id, agent.session_id);
    if (session?.state === "working" && (session.todo?.id ?? todo.id) === todo.id && taskOfAgent(todos, agent)?.id === todo.id) put(agent, t("cockpit.turn_goes_on"), "works");
  }
  return [...nodes.values()].sort((a, b) => Number(a.checks) - Number(b.checks) || byPart(a.agent, b.agent));
}

/** A row of a task's tree. `depth`: how far under whoever does the work it stands. `rails`: for each step of that way, whether
 *  the line beside it goes on to a later row. `leads`: others stand under it. `called`: what it is called where nothing gave it a name. */
export interface TeamRow extends AgentPart { depth: number; rails: boolean[]; called: string; leads?: boolean; failed?: boolean; ended?: boolean }
export interface TaskTeam { checks?: AgentPart; rows: TeamRow[]; ended: TeamRow[] }

/** A task's Agents as the tree they are: who checks it (`checks`), whoever does the work, and under each the Agents it brought in.
 *  Those that are through with it stand apart (`ended`), the last first. */
export function taskTeam(todo: Todo, todos: readonly Todo[], state: Parameters<typeof agentNodes>[2]): TaskTeam {
  const nodes = agentNodes(todo, todos, state), on = new Set(nodes.map(({ agent }) => agentKey(agent)));
  const all = (todo.agents ?? []).filter((agent) => !agent.dismissed_at && agent.source !== "review" && !isSupervisorAgent(agent));
  const called = agentPlace(todo);
  const row = (part: AgentPart, patch: Partial<TeamRow> = {}): TeamRow => ({ depth: 0, rails: [], called: called(part.agent), ...part, ...patch });
  const does = nodes.filter((part) => !part.checks).map((part) => row(part));
  for (const agent of all) if (agent.start_error && !agent.released_at && !on.has(agentKey(agent))) does.push(row({ agent, does: agent.start_error, at: "waits", checks: false }, { failed: true }));
  const under = (part: TeamRow) => part.agent.source === "spawned" ? does.find(({ agent }) => agentKey(agent) === part.agent.via && agent !== part.agent) : undefined;
  const rows: TeamRow[] = [], seen = new Set<TeamRow>();
  const add = (level: TeamRow[], depth: number, rails: boolean[]) => level.forEach((part, i) => {
    if (seen.has(part)) return;
    seen.add(part);
    const way = [...rails, i < level.length - 1], brought = does.filter((other) => under(other) === part);
    rows.push({ ...part, depth, rails: way, leads: brought.length > 0 });
    add(brought, depth + 1, way);
  });
  add(does.filter((part) => !under(part)), 0, []);
  add(does.filter((part) => !seen.has(part)), 0, []); // two that name each other
  const ended = all.filter((agent) => !on.has(agentKey(agent)) && agent.released_at).sort((a, b) => byTime(b.released_at, a.released_at))
    .map((agent) => row({ agent, does: "", at: "handed", checks: false }, { ended: true }));
  return { checks: nodes.find((part) => part.checks), rows, ended };
}

/** Everybody on a task's tree, those that are through with it last. */
export const everyone = ({ rows, ended }: TaskTeam): TeamRow[] => [...rows, ...ended];

/** The one Agent that does the work, where only one does: the task is its name, and what is said of nobody is said of it. */
export function theWorker({ rows }: TaskTeam): TeamRow | undefined {
  const [one, another] = rows.filter(({ agent }) => agent.source !== "spawned");
  return another ? undefined : one;
}

/** What an Agent is called in a line about the task, `names` being what each is called in the tree (useTeamNames); the one that does the
 *  work needs no name there. */
export const calledIn = (team: TaskTeam, names: readonly string[]) => (to: Pick<TodoAgent, "machine_id" | "session_id"> | undefined): string | undefined => {
  const all = everyone(team), at = to ? all.findIndex(({ agent }) => agentKey(agent) === agentKey(to)) : -1;
  return at < 0 || all[at] === theWorker(team) ? undefined : names[at];
};

/** Whether somebody checks the task, whose line stands over its Agents (TaskTeam.tsx). A goal has that line while somebody checks a part
 *  of it (`parts`); of the whole it says something once that was concluded, is being looked at or is asked (`asks`). */
export const isChecked = ({ supervision: sup }: Todo, team: TaskTeam, { goal, asks, concluded, parts }: { goal: boolean; asks: boolean; concluded: boolean; parts?: number }) =>
  Boolean(team.checks || parts || sup?.supervisor && (!goal || asks || concluded || sup.run_started_at));

/** The Manager copies the gate of the leading subtask, and when it began, onto the parent. */
export function sameWait(parent: TodoPlace, child: TodoPlace | undefined): boolean {
  const a = parent.gate;
  const b = child?.gate;
  return Boolean(a && b && parent.since === child?.since && a.label === b.label && a.summary === b.summary &&
    a.actor === b.actor && a.link === b.link && a.until === b.until && a.count === b.count && a.watched === b.watched);
}
