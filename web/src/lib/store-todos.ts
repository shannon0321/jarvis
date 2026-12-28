import { api, ApiError, credentialOwner, errorText } from "./api";
import { defaultManager, noteItemManager, onDefaultManager } from "./manager-choice";
import { onRowsChange, onRowsMode, rawRow, rowsAnswered, rowSets, rowsCold, rowsLoaded, rowsOn, rowsSettled } from "./rows/store";
import type { RawRow } from "./rows/tables";
import { compareListIds, newerFirst, rowTime, type RowTime } from "./session-identity";
import { isSpacesSupported, type Todo } from "./todos";
import { numbered } from "./store-read";
import { keepTaskRows, lookUpTaskAgents } from "./store-sessions";
import { appSocketReady, lastHeard } from "./store-socket";
import { set, state } from "./store-state";
import { id, string } from "./wire-guards";

const todoPath = (todo: Pick<Todo, "id">) => `/todos/${encodeURIComponent(todo.id)}`;

// ── the rows the hub pushes (lib/rows) ──────────────────

interface Shown { todo: Todo; at: RowTime }
const shownRows = new WeakMap<RawRow, Shown>();
const isTodo = (row: RawRow): row is RawRow & Todo => id(row.id) && string(row.title) && string(row.created_at) && (row.updated_at === undefined || string(row.updated_at));

/** A write the hub confirmed, over the row it was made on until the row that carries it comes. `todo` absent: deleted. */
interface Write { raw: RawRow; todo?: Todo; made: RowTime }
const writes = new Map<string, Write>();
/** The push that carries a write follows it within moments: past this the pushed row is what the hub holds. */
const WRITE_HELD_MS = 10_000;
const keyOf = (manager: string, todo: string) => JSON.stringify([manager, todo]);

function shownRow(manager: string, raw: RawRow): Shown | undefined {
  let shown = shownRows.get(raw);
  if (!shown) {
    if (!isTodo(raw)) return;
    noteItemManager(todoPath(raw), manager);
    shownRows.set(raw, shown = { todo: { ...raw, manager, light: true }, at: rowTime(raw.created_at) });
  }
  const key = keyOf(manager, shown.todo.id);
  const write = writes.get(key);
  if (!write) return shown;
  // A row from before the write can still be on its way: only one as new as the write takes its place.
  if (raw !== write.raw && write.todo && newerFirst(rowTime(shown.todo.updated_at), write.made) <= 0) {
    writes.delete(key);
    return shown;
  }
  return write.todo && { todo: write.todo, at: shown.at };
}

/** The pushed to-dos in the order of the hub's merged list: the default manager's first, each manager's newest first. */
function pushedTodos(): Todo[] {
  const first = defaultManager();
  const sets = [...rowSets("todo")].sort((a, b) => Number(b.scope === first) - Number(a.scope === first) || compareListIds(a.scope, b.scope));
  return sets.flatMap(({ scope, rows }) => [...rows.values()].flatMap((raw) => shownRow(scope, raw) ?? [])
    .sort((a, b) => newerFirst(a.at, b.at) || compareListIds(a.todo.id, b.todo.id)).map(({ todo }) => todo));
}

function publishPushed() {
  if (!rowsLoaded("todo")) return;
  for (const key of writes.keys()) {
    const [manager, todo] = JSON.parse(key) as [string, string];
    if (!rawRow("todo", manager, todo)) writes.delete(key); // gone, as the write or another device had it
  }
  const todos = pushedTodos();
  const same = todos.length === state.todos.length && todos.every((todo, i) => todo === state.todos[i]);
  if (same && state.todosLoaded && !state.todosError) return;
  showTodos(same ? state.todos : todos);
}
onRowsChange("todo", publishPushed);
onDefaultManager(publishPushed);
let cameAsRows = false;
onRowsMode(() => {
  const was = cameAsRows;
  cameAsRows = rowsOn("todo");
  if (cameAsRows) publishPushed();
  // The hub stopped pushing them: the hello or frame that says so is taken in first, then the list is read.
  else if (was && rowsAnswered()) queueMicrotask(() => { if (!rowsOn("todo") && !reading) void refreshTodos(); });
});

/** Lays a confirmed write over its pushed row. False: the to-do is not one of the pushed rows. */
function holdWrite(todo: Todo, removed: boolean): boolean {
  const manager = todo.manager || state.todos.find((t) => t.id === todo.id)?.manager;
  const raw = manager && rowsLoaded("todo") ? rawRow("todo", manager, todo.id) : undefined;
  if (!raw || !manager) return false;
  const shown = shownRow(manager, raw);
  const made = rowTime(todo.updated_at);
  // The push was quicker than the answer: its row says more, its view above all, which the answer leaves out.
  if (!removed && shown && newerFirst(rowTime(shown.todo.updated_at), made) <= 0) return true;
  const write: Write = { raw, made, ...(removed ? {} : { todo: { ...shown?.todo, ...todo, manager } }) };
  const key = keyOf(manager, todo.id);
  writes.set(key, write);
  const since = Date.now() + WRITE_HELD_MS;
  const giveUp = () => {
    if (writes.get(key) !== write) return;
    // Only a hub still heard from has not pushed it: while the live connection is down, no push can come.
    if (!appSocketReady() || lastHeard() < since) return void setTimeout(giveUp, WRITE_HELD_MS);
    writes.delete(key);
    publishPushed();
  };
  setTimeout(giveUp, WRITE_HELD_MS);
  publishPushed();
  return true;
}

function showTodos(todos: Todo[]) {
  set({ todos, todosSupported: true, todosLoaded: true, todosError: null, spacesSupported: computeSpacesSupported(todos) });
  keepTaskRows([]);
  void lookUpTaskAgents();
}

// ── a hub or a manager that does not push them ──────────

// The last to-do list the hub answered and its validator (#9590; the `GET /api/v1/todos` row in docs/assistant/todos.md):
// the hub tags its merged list with `ETag: W/"t1-<hash of its bytes>"` and answers a read naming that tag with a 304 and
// no body. Most {"type":"todos"} pushes change nothing the list holds, and the whole list is hundreds of KB on a busy
// hub, so a read sends the tag and a 304 applies the kept answer again, as a 200 with those same bytes would. Memory
// only, one login's: reset() drops it, and a tag kept under another login is not sent.
let rowRequest = 0;
let keptTodos: { owner: string; etag: string; answer: { todos: Todo[] } } | null = null;

async function readTodos(): Promise<{ todos: Todo[] }> {
  const owner = credentialOwner();
  const kept = keptTodos?.owner === owner ? keptTodos : null;
  const request = ++rowRequest;
  if (state.features.includes("todo_rows_v1")) {
    const { readTodoRows } = await import("./todo-rows");
    const answer = await readTodoRows(kept?.answer);
    if (request === rowRequest && owner === credentialOwner()) keptTodos = { owner, etag: "", answer };
    return answer;
  }
  let status = 0;
  let etag = "";
  const answer = await api<{ todos: Todo[] }>("/todos", {
    headers: kept?.etag ? { "If-None-Match": kept.etag } : undefined,
    onResponse: (headers, code) => {
      status = code;
      etag = headers?.get("ETag") ?? "";
    },
  });
  if (status === 304 && kept) return kept.answer;
  // a hub without the validator sends no tag: nothing is kept, and the next read is whole as before
  if (request === rowRequest && owner === credentialOwner()) keptTodos = etag ? { owner, etag, answer } : null;
  return answer;
}

const todosAsked = numbered<{ todos: Todo[] }>("/todos", readTodos);
/** Both refresh paths share the list, error and unsupported-hub (404) handling; only a fresh answer finishes loading. */
function applyTodos(todos: PromiseSettledResult<{ todos: Todo[] }>, fresh: () => boolean) {
  if (rowsLoaded("todo")) return; // the pushed rows came meanwhile: they are newer than any answer
  if (!fresh()) return; // a later answer is in place, or this one belongs to a login reset() ended
  if (todos.status === "fulfilled") {
    const list = todos.value.todos ?? [];
    // Even the untrimmed list omits the supervision log. Read it with the item on hubs that serve detail.
    const hasDetail = state.features.includes("todo_view");
    for (const t of list) {
      if (t.manager) noteItemManager(todoPath(t), t.manager);
      if (hasDetail && t.supervision && !t.light) t.light = true;
    }
    failures = 0;
    showTodos(list);
    return;
  }
  const reason = todos.reason;
  if (reason instanceof ApiError && reason.status === 404) return set({ todosSupported: false, todosLoaded: true, todosError: null, spacesSupported: false });
  // The list on screen is still the last good one: ask again quietly, a few times.
  if (state.todosLoaded && !state.todosError && state.todosSupported) return retrySoon();
  set({ todosLoaded: true, todosError: errorText(reason) });
}

const QUIET_RETRY_MS = 5_000;
const QUIET_RETRIES = 4;
let failures = 0;
let retry: ReturnType<typeof setTimeout> | undefined;
function retrySoon() {
  if (retry !== undefined || failures >= QUIET_RETRIES) return;
  retry = setTimeout(() => { retry = undefined; void refreshTodos(); }, QUIET_RETRY_MS * 2 ** failures++);
}

export function computeSpacesSupported(todos: Todo[]): boolean {
  return todos.length > 0 ? isSpacesSupported(todos) : true;
}

/** Puts a todo the hub just answered in place of the one we have (a retried task shows starting at once). */
export function putTodo(todo: Todo) {
  // A confirmed write is newer than every list read that is still in flight.
  todosAsked.forget();
  if (todo.manager) noteItemManager(todoPath(todo), todo.manager);
  if (holdWrite(todo, false)) return;
  set({ todos: state.todos.map((t) => (t.id === todo.id ? { ...t, ...todo } : t)) });
}

/** Apply a confirmed deletion before the next list read, just as putTodo does for edits. */
export function removeTodo(todo: Todo) {
  todosAsked.forget();
  if (holdWrite(todo, true)) return;
  set({ todos: state.todos.filter((t) => t.id !== todo.id || t.manager !== todo.manager) });
}

// A push that says the to-dos changed ({"type":"todos"}, a task's feed item) comes in bursts: the hub sends one per write,
// and a supervised task's report, stage and links land within the same second. Every GET /todos is the whole list (tens
// of KB on a busy hub), so pushes read it one at a time: one that lands while such a read is out asks for one more read
// after it, however many land meanwhile. What this page itself just changed still reads at once (refreshTodos).
let pushed: { owner: string; again: boolean } | undefined;

export function todosPushed() {
  if (!rowsAnswered()) return; // the hello on its way reads the list, or brings its rows
  if (rowsOn("todo") && !rowsCold("todo")) return; // the changed rows themselves come
  const owner = credentialOwner();
  if (pushed?.owner === owner) {
    pushed.again = true;
    return;
  }
  const read = pushed = { owner, again: false };
  void refreshTodos().finally(() => {
    if (pushed !== read) return;
    pushed = undefined;
    if (read.again && owner === credentialOwner()) todosPushed();
  });
}

/** The list as new as the hub has it. Pushed rows are that already; a page still waiting for its first ones waits, and
 *  reads the list by request only when they do not come. */
export function refreshTodos(): Promise<void> {
  if (!rowsOn("todo")) return readList();
  return pushedOrRead ??= rowsSettled("todo").then(() => {
    if (rowsLoaded("todo")) return publishPushed();
    if (rowsAnswered()) return readList(); // otherwise the login that asked has ended
  }).finally(() => { pushedOrRead = undefined; });
}
let pushedOrRead: Promise<void> | undefined;

/** Requests for the list now out. */
let reading = 0;

async function readList() {
  const asked = todosAsked.ask();
  reading++;
  try {
    const res = await asked.answer;
    applyTodos({ status: "fulfilled", value: res }, asked.fresh);
  } catch (err) {
    applyTodos({ status: "rejected", reason: err }, asked.fresh);
  } finally {
    reading--;
  }
}

export function resetTodoReads() {
  todosAsked.forget();
  rowRequest++;
  keptTodos = null;
  pushed = undefined;
  writes.clear();
  clearTimeout(retry);
  retry = undefined;
  failures = 0;
}
