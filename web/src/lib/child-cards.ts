// A child session (a Codex subagent; #5120, after cindy) as a card in its parent's chat:
// never a conversation of its own. Its parent's transcript names no call for it, so the card is built from the child's
// own row and placed by when the child started: in the exchange that was going on then, after the last step that started
// before it, inside that exchange's folded work (super rule 2), the way `withNestedSubagents` places a nested subagent.
// What a card says is views/chat/ChildSessionCard.tsx's (loaded with the card); this is what the chat needs to place it.
import { stateOf } from "./format";
import type { AgentStatus } from "./work-groups";
import { codexChildThread } from "./agent-kind";
import { codexActivity as upcastCodexActivity, codexTaskName } from "./turn-upcast";
import { exchangeSteps } from "./turn-segments";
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

/** An exchange a chat draws, and when it started (its message, else its first step). */
export interface ExchangeStart {
  id: string;
  start?: string;
  spawned?: string[];
}

/** The exchanges a chat draws, in order. */
export function exchangeStarts(lines: readonly ChatLine[]): ExchangeStart[] {
  const out: ExchangeStart[] = [];
  const walk = (ls: readonly ChatLine[]) => {
    for (const l of ls) {
      if (l.kind === "segment") {
        const spawned = exchangeSteps(l.seg).flatMap((s) => codexSpawn(s)?.thread || []);
        out.push({ id: l.seg.id, start: l.seg.user?.ts ?? l.seg.start, ...(spawned.length ? { spawned } : {}) });
      }
      else if (isRoundLine(l)) walk(l.lines);
    }
  };
  walk(lines);
  return out;
}

const ms = (ts: string | undefined) => {
  const v = Date.parse(ts ?? "");
  return Number.isFinite(v) ? v : undefined;
};

/** Each child's exchange: the last one that started before it. One that started after the last exchange started is in
 *  that one; one that started before the first exchange loaded is drawn only once the history is `complete` (then in the
 *  first exchange), since its own is still to be loaded. A child without a time goes to the latest exchange. */
export function placeChildren(exchanges: readonly ExchangeStart[], children: readonly ChildPlace[], complete: boolean): Map<string, ChildPlace[]> {
  const by = new Map<string, ChildPlace[]>();
  if (!exchanges.length) return by;
  for (const c of children) {
    const at = ms(c.at);
    let home = c.thread ? exchanges.find((e) => e.spawned?.includes(c.thread!))?.id : undefined;
    if (home !== undefined) {
      by.set(home, [...(by.get(home) ?? []), c]);
      continue;
    }
    if (at === undefined) home = exchanges[exchanges.length - 1].id;
    else {
      for (const e of exchanges) {
        const start = ms(e.start);
        if (start !== undefined && start <= at) home = e.id;
      }
      if (home === undefined && complete) home = exchanges[0].id;
    }
    if (home === undefined) continue;
    by.set(home, [...(by.get(home) ?? []), c]);
  }
  // in the chat's order, each exchange's oldest first: the same children give the same map in any order (the chat keeps
  // the last one while it holds the same, stable-lines.ts stableValue)
  const out = new Map<string, ChildPlace[]>();
  for (const e of exchanges) {
    const list = by.get(e.id);
    if (list) out.set(e.id, list.sort((a, b) => (ms(a.at) ?? Infinity) - (ms(b.at) ?? Infinity) || (a.sid < b.sid ? -1 : a.sid > b.sid ? 1 : 0)));
  }
  return out;
}

/** An exchange's steps with a card for each child placed in it: after the last step that started before the child (the
 *  exchange's start when none did), in the order the children started. A card takes the time of the step it follows (the
 *  next one's at the start): it moves no clock of the exchange's work, and a child that started long after the
 *  exchange's last step does not split its work in two (work-groups.ts HISTORY_GAP_MS). */
export function codexActivity(step: Step) {
  return step.kind === "tool" ? upcastCodexActivity(step.use, step.result) : undefined;
}

function codexSpawn(step: Step) {
  const activity = codexActivity(step);
  return activity?.event === "started" ? activity : undefined;
}

function sameChild(activity: ReturnType<typeof codexActivity>, child: ChildPlace): boolean {
  if (!activity || !child.thread) return false;
  return activity.thread ? activity.thread === child.thread : Boolean(activity.taskName && activity.taskName === child.taskName);
}

export function withChildSessions(steps: Step[], places: readonly ChildPlace[] | undefined, known: readonly ChildPlace[] = places ?? []): Step[] {
  if (!known.length && !places?.length) return steps;
  const kept = steps.filter((step) => {
    const activity = codexActivity(step);
    return !activity || activity.event === "started" || !known.some((child) => sameChild(activity, child));
  });
  if (!places?.length) return kept.length === steps.length ? steps : kept;
  const out = kept;
  for (const c of places) {
    const matched = out.flatMap((step, index) => sameChild(codexSpawn(step), c) ? [index] : []);
    const proven = matched.filter((i) => codexSpawn(out[i])?.thread === c.thread);
    if (matched.length === 1 || proven.length) {
      const [i] = proven.length ? proven : matched;
      const position = stepPosition(out[i]);
      const prompt = matched.map((m) => codexSpawn(out[m])?.prompt).find(Boolean);
      out[i] = { kind: "child_session", id: childCall(c.sid), sid: c.sid, seq: position.seq, ts: position.ts, prompt };
      for (const other of matched.toReversed()) if (other !== i) out.splice(other, 1);
      continue;
    }
    const at = ms(c.at) ?? Infinity;
    let i = 0;
    for (let j = 0; j < out.length; j++) {
      const t = ms(stepPosition(out[j]).ts);
      if (t !== undefined && t <= at) i = j + 1;
    }
    const near = out[i - 1] ?? out[i];
    const id = childCall(c.sid);
    const position = near ? stepPosition(near) : undefined;
    out.splice(i, 0, { kind: "child_session", id, sid: c.sid, seq: position?.seq ?? 0, ts: position?.ts ?? (c.at || undefined) });
  }
  return out;
}
