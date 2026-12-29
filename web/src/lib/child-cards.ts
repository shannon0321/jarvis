// Child rows are scoped to one machine and parent by foldedChildren. Plan each card once across
// the loaded exchanges so the work groups and links to them agree, even as child rows arrive.
import { stateOf } from "./format";
import type { AgentStatus } from "./work-groups";
import { codexChildThread } from "./agent-kind";
import { codexTaskName } from "./turn-upcast";
import { segmentRef } from "./tool-association";
import { isRoundLine, stepPosition, type ChatLine, type Step } from "./timeline-types";
import type { Session } from "./types";

/** How a child is going, by its own row: running while it works or waits on the user (or its background work runs),
 *  failed with a turn error, stopped when it was interrupted, completed otherwise. */
export function childStatus(s: Session): AgentStatus {
  const own = stateOf(s);
  if (own === "working" || own === "needs_you" || s.background_working) return "running";
  if (s.turn_error) return "failed";
  if (s.status === "interrupted") return "stopped";
  return "completed";
}

/** The id a child session's card stands under among an exchange's steps, and the call it is known by (`data-tool-use`,
 *  the chat's jump to it). */
const CHILD = "child:";

/** Where a child's card goes: the session, and the time it is placed by. */
export interface ChildPlace {
  sid: string;
  at: string;
  thread?: string;
  taskName?: string;
}

/** A child session's card among the steps (`withChildSessions`). */
export const isChildSessionStep = (s: Step): boolean => s.kind === "child_session";

/** The session a child card stands for. */
export const childSessionOf = (s: Extract<Step, { kind: "child_session" }>): string => s.sid;

/** The call a child's card is known by: what a link to the child brings into view. */
export const childCall = (sid: string): string => `${CHILD}${sid}`;

/** The child session a call is a child's card's (`childCall`); undefined for any other call. */
export const childOfCall = (call: string): string | undefined => (call.startsWith(CHILD) ? call.slice(CHILD.length) : undefined);

/** The key a child card's open / closed state is kept under (expanded.ts): a link to the child opens it. */
export const childCardKey = (scope: string, sid: string): string => `${scope}${CHILD}${sid}`;

/** The time each child is placed by: when it started, else when it was first seen updated. A child without its start
 *  keeps that first time (`seen`, the chat's own), so a working one does not move to the latest exchange with every push. */
export function childPlaces(rows: readonly Session[], seen: Map<string, string>): ChildPlace[] {
  return rows.map((s) => {
    const thread = codexChildThread(s);
    const codex = thread ? { thread, taskName: codexTaskName(s.title) } : undefined;
    if (s.started_at) return { sid: s.session_id, at: s.started_at, ...codex };
    let at = seen.get(s.session_id);
    if (at === undefined) {
      at = s.updated_at ?? "";
      seen.set(s.session_id, at);
    }
    return { sid: s.session_id, at, ...codex };
  });
}

interface ExchangeStart {
  id: string;
  line?: string;
  trace?: boolean;
  start?: string;
  steps?: Step[];
}

/** A folded round and an optimistic input can have a different visible row id from their exchange. */
export function exchangeStarts(lines: readonly ChatLine[]): ExchangeStart[] {
  const out: ExchangeStart[] = [];
  const walk = (ls: readonly ChatLine[], round?: string) => {
    for (const l of ls) {
      if (l.kind === "segment") {
        const { id, user, start, steps } = l.seg;
        out.push({ id, line: round ?? l.id, trace: !!round, start: user?.ts ?? start, steps });
      } else if (isRoundLine(l)) walk(l.lines, round ?? l.id);
    }
  };
  walk(lines);
  return out;
}

const ms = (ts: string | undefined) => {
  const v = Date.parse(ts ?? "");
  return Number.isFinite(v) ? v : undefined;
};

interface Card extends ChildPlace {
  launch?: string;
  call?: string;
  prompt?: string;
}

export interface ChildPlacement {
  line: string;
  trace?: boolean;
  cards: Card[];
  folded: Set<string>;
}

/** A second candidate makes the key unusable, independent of arrival order. */
function unique<T>(rows: readonly T[], key: (row: T) => string | undefined) {
  const by = new Map<string, T | undefined>();
  for (const row of rows) {
    const id = key(row);
    if (id) by.set(id, by.has(id) ? undefined : row);
  }
  return by;
}

/** A row without a launch waits for earlier history if it predates the loaded window. */
function byTime(exchanges: readonly ExchangeStart[], child: ChildPlace, complete: boolean) {
  const at = ms(child.at);
  if (at === undefined) return exchanges.at(-1);
  return exchanges.findLast((e) => (ms(e.start) ?? Infinity) <= at) ?? (complete ? exchanges[0] : undefined);
}

export function placeChildren(exchanges: readonly ExchangeStart[], children: readonly ChildPlace[], complete: boolean) {
  const by = new Map<string, ChildPlacement>();
  const placement = (exchange: ExchangeStart) => {
    let plan = by.get(exchange.id);
    if (!plan) {
      plan = { line: exchange.line ?? exchange.id, trace: exchange.trace, cards: [], folded: new Set() };
      by.set(exchange.id, plan);
    }
    return plan;
  };
  const events = exchanges.flatMap((exchange) => (exchange.steps ?? []).flatMap((step) => {
    if (step.kind !== "tool" || !step.child?.event) return [];
    const { thread } = step.child;
    return [{ ...step.child, ref: thread && segmentRef(step.use, thread), exchange, step }];
  }));
  const launches = events.filter((e) => e.event === "started");
  const sessions = new Map(launches.map((e) => [e.sid, e]));
  const threads = unique(launches, (e) => e.thread);
  const scoped = unique(launches, (e) => e.ref);
  const names = unique(launches, (e) => e.taskName);
  const rowsByThread = unique(children, (c) => c.thread);
  const rowsByName = unique(children, (c) => c.taskName);
  const placed = new Set<string>();
  for (const c of children) {
    let launch = sessions.get(c.sid);
    if (!launch && c.thread && rowsByThread.get(c.thread) === c) {
      const native = threads.get(c.thread);
      if (native && !native.sid) launch = native;
    }
    if (!launch && c.taskName && rowsByName.get(c.taskName) === c) {
      const named = names.get(c.taskName);
      if (named && !named.thread && !named.sid) launch = named;
    }
    const home = launch?.exchange ?? byTime(exchanges, c, complete);
    if (!home) continue;
    const card = launch ? { ...c, launch: launch.step.id, call: launch.step.use.tool_use_id, prompt: launch.prompt } : c;
    placement(home).cards.push(card);
    placed.add(c.sid);
  }
  for (const e of events) {
    if (e.event === "started") continue;
    let sid = e.sid;
    if (!sid && e.thread && e.ref) {
      const launch = scoped.get(e.ref);
      if (launch) sid = launch.sid ?? (launch === threads.get(e.thread) ? rowsByThread.get(e.thread)?.sid : undefined);
      else if (!threads.has(e.thread)) sid = rowsByThread.get(e.thread)?.sid;
    }
    if (sid && placed.has(sid)) placement(e.exchange).folded.add(e.step.id);
  }
  for (const { cards } of by.values()) {
    cards.sort((a, b) => (ms(a.at) ?? Infinity) - (ms(b.at) ?? Infinity) || (a.sid < b.sid ? -1 : a.sid > b.sid ? 1 : 0));
  }
  return by;
}

/** Resolve both the public link and a jump to the launch after it became a card. */
export function childTarget(places: ReadonlyMap<string, ChildPlacement>, call: string) {
  const sid = childOfCall(call);
  for (const { cards, line, trace } of places.values()) {
    const card = cards.find((c) => sid ? c.sid === sid : c.call === call);
    // A supervision trace displays the original call, including its input and output.
    if (card) return { line, call: trace ? card.call : childCall(card.sid), launch: card.launch };
  }
}

/** Replace only the bound launch. A time-placed card borrows its neighbour's clock so it
 *  neither splits nor lengthens a stretch of work. */
export function withChildSessions(steps: Step[], plan?: ChildPlacement): Step[] {
  if (!plan) return steps;
  const out = steps.filter((step) => !plan.folded.has(step.id));
  for (const c of plan.cards) {
    const id = childCall(c.sid);
    if (c.launch) {
      const i = out.findIndex((s) => s.id === c.launch);
      const { seq, ts } = stepPosition(out[i]);
      out[i] = { kind: "child_session", id, sid: c.sid, seq, ts, prompt: c.prompt };
      continue;
    }
    const at = ms(c.at) ?? Infinity;
    const i = out.findLastIndex((step) => {
      const t = ms(stepPosition(step).ts);
      return t !== undefined && t <= at;
    }) + 1;
    const near = out[i - 1] ?? out[i];
    const position = near ? stepPosition(near) : undefined;
    out.splice(i, 0, { kind: "child_session", id, sid: c.sid, seq: position?.seq ?? 0, ts: position?.ts ?? (c.at || undefined) });
  }
  return out;
}
