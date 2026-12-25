// Where a to-do goes in every list of work (the To-dos page, the conversation's dock and its board, the
// sidebar's badge): one of three zones by whose move it is, and Done. Needs you is the owner's; In progress is Persona's
// or an Agent's at work; Parked ("Waiting on something external" on screen) waits on something outside (its gate) or was set aside. The manager's view
// (`todo.view`) decides: its section, its next actor and its gate. A gate is drawn as its producer wrote it: nothing here
// reads a kind of wait from its words.

import type { TodoGate } from "./todo-view-wire";
import { isCancelled, todoClosedAt, todoDueBy, type Todo } from "./todos";

export type TodoZone = "needs_you" | "active" | "parked" | "done";

/** A row's place within its zone: Needs you's own asks (`now`) before what can wait (`later`); In progress (`work`);
 *  Parked's waits outside (`outside`) above what was set aside (`aside`); Done's results nobody has seen (`fresh`) above
 *  the rest (`past`). */
export type TodoTier = "now" | "later" | "work" | "outside" | "aside" | "fresh" | "past";

const TIER_ORDER: readonly TodoTier[] = ["now", "later", "work", "outside", "aside", "fresh", "past"];

export interface TodoPlace {
  zone: TodoZone;
  tier: TodoTier;
  /** A wait outside that is overdue (its check passed NUDGE_GRACE_MS ago and nothing changed) or was parked NUDGE_PARKS
   *  times in a row with nothing moving: floated into Needs you, as a nudge to chase it. */
  nudge: boolean;
  /** What it waits on outside: the view's gate. */
  gate?: TodoGate;
  /** When the reason began, ms (0 when nothing says): how long a wait outside has lasted. */
  since: number;
}

export const NUDGE_GRACE_MS = 60 * 60_000;
export const NUDGE_PARKS = 3;
/** How long a result nobody has seen stays on top of Done. */
const FRESH_MS = 24 * 3600_000;

const ms = (at: string | null | undefined): number => {
  const v = at ? Date.parse(at) : 0;
  return Number.isNaN(v) ? 0 : v;
};

/** A wait outside that is due a nudge at now. */
export function overdue(gate: TodoGate | undefined, now: number): boolean {
  if (!gate) return false;
  const until = ms(gate.until);
  return (until > 0 && now - until >= NUDGE_GRACE_MS) || (gate.count ?? 0) >= NUDGE_PARKS;
}

function placed(zone: TodoZone, tier: TodoTier, since = 0, gate?: TodoGate): TodoPlace {
  return { zone, tier, nudge: false, gate, since };
}

/** Where the manager's view files to-do todo. A row without a view (an older manager's) is only open or closed. */
function viewPlace(todo: Todo, now: number): TodoPlace {
  const v = todo.view;
  if (!v) return todo.done_at || isCancelled(todo) ? placed("done", "past") : placed("active", "work");
  const since = ms(v.since);
  if (isCancelled(todo)) return placed("done", "past", since);
  if (v.phase === "done") {
    // an older manager still files closed work short of live under Waiting: it is done all the same
    const closed = todoClosedAt(todo);
    const fresh = v.section === "just_finished" || v.section === "waiting" && now - closed < FRESH_MS && !(ms(todo.seen_at) >= closed);
    return placed("done", fresh ? "fresh" : "past", since);
  }
  if ((v.waiting_on ?? todo.prerequisite_blockers)?.length && (v.section === "waiting" && !v.gate || v.section === "todo")) return placed("active", "work", since);
  switch (v.section) {
    case "needs_you":
      return placed("needs_you", "now", since);
    case "can_wait":
      return placed("needs_you", "later", since);
    case "working":
      return placed("active", "work", since);
    case "waiting":
      // a usage limit or the hub's retry is Persona's own to wait out; a run that waits on another Agent or an
      // outside event it named carries the to-do on by itself
      if (v.next_actor === "system" || v.line?.key === "run_waits") return placed("active", "work", since);
      if (v.next_actor === "owner") return placed("needs_you", "now", since);
      return placed("parked", "outside", since, v.gate);
    case "todo":
      if (v.inactive) return placed("parked", "aside", ms(v.inactive));
      return v.next_actor === "owner" ? placed("needs_you", "later", since) : placed("active", "work", since);
    case "just_finished":
      return v.next_actor === "owner" ? placed("needs_you", "now", since) : placed("active", "work", since);
    case "someday":
      return placed("parked", "aside", since);
    case "done":
      return placed("done", "past", since);
  }
  // a section this client does not know: in sight, with the work in progress
  return placed("active", "work", since);
}

/** Where todo goes at now. A wait outside that is overdue floats into Needs you with a nudge. */
export function placeOf(todo: Todo, now: number): TodoPlace {
  const p = viewPlace(todo, now);
  if (p.zone === "parked" && p.tier === "outside" && overdue(p.gate, now)) {
    return { ...p, zone: "needs_you", tier: "now", nudge: true };
  }
  return p;
}

const PRIORITY: Record<string, number> = { high: 0, low: 2 };

/** Orders two placed rows of one zone, stable over time: the tier first, then the zone's own rule —
 *  Needs you: real asks before nudges, the soonest due, the oldest reason; In progress: the soonest due, the highest
 *  priority, the earliest started; Parked: what waits outside longest, then what comes back soonest; Done: the latest
 *  closed. Ties go by id, so a minute passing never reorders the list. */
export function comparePlaced(a: { todo: Todo; place: TodoPlace }, b: { todo: Todo; place: TodoPlace }): number {
  const tier = TIER_ORDER.indexOf(a.place.tier) - TIER_ORDER.indexOf(b.place.tier);
  if (tier) return tier;
  const due = (t: Todo) => todoDueBy(t) ?? Number.POSITIVE_INFINITY;
  const soonest = (x: number, y: number) => (x === y ? 0 : x < y ? -1 : 1);
  const oldest = (x: number, y: number) => soonest(x || Number.POSITIVE_INFINITY, y || Number.POSITIVE_INFINITY);
  const created = soonest(ms(a.todo.created_at), ms(b.todo.created_at));
  let order = 0;
  switch (a.place.zone) {
    case "needs_you":
      order = Number(a.place.nudge) - Number(b.place.nudge) || soonest(due(a.todo), due(b.todo))
        || oldest(a.place.since, b.place.since) || created;
      break;
    case "active":
      order = soonest(due(a.todo), due(b.todo))
        || (PRIORITY[a.todo.priority ?? ""] ?? 1) - (PRIORITY[b.todo.priority ?? ""] ?? 1) || created;
      break;
    case "parked":
      order = a.place.tier === "aside"
        ? oldest(ms(a.todo.someday_until), ms(b.todo.someday_until)) || oldest(a.place.since, b.place.since) || created
        : oldest(a.place.since, b.place.since) || created;
      break;
    case "done":
      order = todoClosedAt(b.todo) - todoClosedAt(a.todo);
      break;
  }
  return order || a.todo.id.localeCompare(b.todo.id);
}
