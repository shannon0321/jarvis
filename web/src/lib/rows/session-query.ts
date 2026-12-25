// Answers a /sessions query from the pushed rows as the hub's index answers it: which rows, in what order, and their
// counts (server/internal/sessionlist query.go; spec/fixtures/session-rows holds both to the same answers). What only the
// hub can answer (words, hidden folders, a directory's spaces, a page's cursor) is no query here: it stays a request.
import type { ListCounts } from "../session-list";
import { optionalFields, boolean, record, string } from "../wire-guards";

/** What the hub's index reads of a row (sessionlist.Facts). */
export interface SessionFacts {
  project?: string; group?: string; state?: string; source?: string; provider?: string; pane?: string; todo?: string;
  root?: string; roots_state?: string;
  waiting?: boolean; roots_waiting?: boolean; just_finished?: boolean; private?: boolean; hidden?: boolean;
  assistant?: boolean; child_only?: boolean; supervisor?: boolean;
}

export const isSessionFacts = (value: unknown): value is SessionFacts => record(value) && optionalFields(value, {
  project: string, group: string, state: string, source: string, provider: string, pane: string, todo: string, root: string, roots_state: string,
  waiting: boolean, roots_waiting: boolean, just_finished: boolean, private: boolean, hidden: boolean, assistant: boolean, child_only: boolean, supervisor: boolean,
});

/** A row as a query reads it. */
export interface Listed { machine: string; f: SessionFacts }

type Test = (row: Listed) => boolean;
export interface SessionQuery { key: string; roots: boolean; matches: Test; /** The supervisors a default Agents view folds away, counted beside it. */ foldedSupervisor?: Test }

const HUB_ONLY = ["q", "search", "include_hidden", "directory", "session_id", "cursor", "since", "catalog", "directory_groups", "manager", "include_inactive"];
/** Say how the answer is written, not which rows are in it. */
const SHAPE = new Set(["summary", "limit", "counts", "with_counts"]);

const stateOf = (f: SessionFacts, roots: boolean) => (roots && f.roots_state) || f.state || "";
const waitingOf = (f: SessionFacts, roots: boolean) => Boolean(roots ? f.roots_waiting : f.waiting);
const justFinishedOf = (f: SessionFacts, roots: boolean) => Boolean(f.just_finished) && stateOf(f, roots) === "idle";

/** The query of a /sessions path, or undefined when only the hub can answer it. */
export function sessionQuery(params: URLSearchParams): SessionQuery | undefined {
  if (HUB_ONLY.some((key) => params.get(key))) return;
  const roots = params.get("roots") === "1", agentsOnly = params.get("agents_only") === "1";
  const under = params.get("parent_session_id") ?? "", supervisor = params.get("supervisor") ?? "", todo = params.get("todo") ?? "";
  // Kept apart per key: a row at any place of the query, in any of its spaces.
  const pairs = (key: string) => params.has(key) ? new Set(params.getAll(key).map((pair) => JSON.stringify(JSON.parse(pair)))) : undefined;
  const places = pairs("place"), spaces = pairs("space");
  const tests: Test[] = [({ f }) => !f.hidden];
  const is = (key: string, read: (row: Listed) => string) => {
    const want = params.get(key);
    if (want) tests.push((row) => read(row) === want);
  };
  const flag = (key: string, read: (f: SessionFacts) => boolean) => {
    const want = params.get(key);
    if (want) tests.push(({ f }) => read(f) === (want === "1"));
  };
  if (agentsOnly) tests.push(({ f }) => !f.assistant && !f.private);
  if (roots || agentsOnly && !under) tests.push(({ f }) => !f.child_only);
  if (roots) tests.push(({ f }) => !f.root);
  if (under) tests.push(({ f }) => f.root === under);
  is("state", ({ f }) => stateOf(f, roots));
  is("machine_id", ({ machine }) => machine);
  is("project", ({ f }) => f.project ?? "");
  is("group", ({ f }) => f.group ?? "");
  is("source", ({ f }) => f.source ?? "");
  is("provider", ({ f }) => f.provider ?? "");
  is("pane_source", ({ f }) => f.pane ?? "");
  const without = params.get("exclude_pane_source");
  if (without) tests.push(({ f }) => f.pane !== without);
  if (todo) tests.push(({ f }) => (f.todo || "none") === todo);
  if (places) tests.push(({ machine, f }) => places.has(JSON.stringify([machine, f.project ?? ""])));
  if (spaces) tests.push(({ machine, f }) => spaces.has(JSON.stringify([machine, f.group ?? ""])));
  flag("waiting", (f) => waitingOf(f, roots));
  flag("just_finished", (f) => justFinishedOf(f, roots));
  const scoped: Test = (row) => tests.every((test) => test(row));
  const key = [...params].filter(([name, value]) => value && !SHAPE.has(name)).map((pair) => JSON.stringify(pair)).sort().join();
  // An Agents view that asks for nothing of them leaves supervisors out unless they need the owner.
  if (agentsOnly && !supervisor && !under && !todo) {
    const folds: Test = ({ f }) => Boolean(f.supervisor) && stateOf(f, roots) !== "needs_you";
    return { key, roots, matches: (row) => !folds(row) && scoped(row), foldedSupervisor: (row) => folds(row) && scoped(row) };
  }
  flag("supervisor", (f) => Boolean(f.supervisor));
  return { key, roots, matches: scoped };
}

const add = (counts: Record<string, number>, key: string) => { counts[key] = (counts[key] ?? 0) + 1; };

export function sessionCounts(selected: readonly Listed[], query: SessionQuery, foldedSupervisors: number, revision: string): ListCounts {
  const { roots } = query;
  const counts: ListCounts & { todo: Record<string, number>; background_waiting_working: number } = {
    total: selected.length, machine: {}, project: {}, group: {}, state: {}, todo: {}, background_waiting_working: 0, revision,
  };
  const active: Record<string, number> = {}, pane: Record<string, number> = {};
  let waiting = 0, finished = 0, supervisors = foldedSupervisors;
  for (const { machine, f } of selected) {
    const state = stateOf(f, roots);
    if (!f.assistant && state !== "offline") add(active, machine);
    if (f.pane) add(pane, f.pane);
    if (waitingOf(f, roots)) {
      waiting++;
      if (state === "working") counts.background_waiting_working++;
    }
    if (justFinishedOf(f, roots)) finished++;
    if (f.supervisor) supervisors++;
    add(counts.machine, machine);
    add(counts.project, f.project ?? "");
    add(counts.group, f.group ?? "");
    add(counts.state, state);
    add(counts.todo, f.todo ?? "");
  }
  if (roots) counts.active_agents_by_machine = active;
  if (Object.keys(pane).length) counts.pane_source = pane;
  if (waiting) counts.background_waiting = waiting;
  if (finished) counts.just_finished = finished;
  if (supervisors) counts.supervisors = supervisors;
  return counts;
}
