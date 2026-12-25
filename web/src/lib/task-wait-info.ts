import { formatDate, t } from "../i18n";
import { startOfDay } from "./feed";
import { type ParkContact, type Parked, type ParkEvidence } from "./supervision";
import { sentWaitContact, waitSource, waitStart } from "./task-wait";
import { openAsk, type Todo } from "./todos";

export interface TaskWait {
  kind: ParkEvidence["kind"] | "todo_handoff";
  target?: string;
  since?: number;
  sinceRequest: boolean;
  contact?: ParkContact;
  wake?: string;
  reason?: string;
  until?: number;
  overdue: boolean;
  sources: string[];
  handoff?: Parked["handoff"];
}

/** What a parked to-do waits on, from its park's recorded evidence; undefined for any other to-do, and for a park that
 *  recorded none: its gate says what it waits on (views/todos/TodoGate.tsx). */
export function taskWait(todo: Todo, now: number): TaskWait | undefined {
  if (todo.done_at) return undefined;
  const p = todo.supervision?.state === "parked" ? todo.supervision.parked : undefined;
  if (!p || openAsk(todo)) return undefined;
  const deadline = p.until ? Date.parse(p.until) : NaN;
  const until = Number.isFinite(deadline) && deadline > 0 ? deadline : undefined;
  const start = waitStart(todo, now);
  if (p.handoff) {
    return {
      kind: "todo_handoff", handoff: p.handoff, since: start.at, sinceRequest: true,
      until, overdue: until !== undefined && until <= now, sources: [],
    };
  }
  const e = p.evidence;
  const kind = e?.kind;
  if (!kind || !["person_reply", "merge_review", "external_event", "date"].includes(kind)) return undefined;
  const contact = kind === "person_reply" || kind === "merge_review" ? sentWaitContact(e, now) : undefined;
  const contactDue = contact ? Date.parse(contact.sent_at) + (kind === "merge_review" ? 72 : 24) * 3_600_000 : undefined;
  return {
    kind,
    target: e.target?.trim() || undefined,
    since: start.at,
    sinceRequest: start.request,
    contact,
    wake: e.wake?.trim() || undefined,
    reason: p.reason,
    until,
    overdue: until !== undefined && until <= now || contactDue !== undefined && contactDue <= now,
    sources: [waitSource(e.url)].filter((url): url is string => !!url),
  };
}

/** Whether two sayings are one: the same words, or one holding the other (a wait's target, its wake and its reason are
 *  often the same sentence, said once). */
export function sameWords(a: string | undefined, b: string | undefined): boolean {
  const x = (a ?? "").replace(/\s+/g, " ").trim().toLowerCase();
  const y = (b ?? "").replace(/\s+/g, " ").trim().toLowerCase();
  if (!x || !y) return false;
  return x === y || (Math.min(x.length, y.length) >= 8 && (x.includes(y) || y.includes(x)));
}

/** When a wait is looked at again, in words a person uses: "today at 18:00", "tomorrow", "on Dec 4". */
export function recheckWords(until: number, now: number): string {
  const days = Math.round((startOfDay(until).getTime() - startOfDay(now).getTime()) / 86_400_000);
  if (!Number.isFinite(days)) return "";
  if (days <= 0) return t("task-wait.recheck_today", { time: formatDate(until, { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }) });
  if (days === 1) return t("task-wait.recheck_tomorrow");
  return t("task-wait.recheck_on", { date: formatDate(until, { month: "short", day: "numeric" }) });
}

/** A link a wait names that only leads back to this to-do's own page: it says nothing the page does not. */
export function selfLink(url: string, todoId: string): boolean {
  try {
    const u = new URL(url);
    const path = u.pathname.replace(/\/+$/, "");
    return path.endsWith(`/todos/${todoId}`) || (path.endsWith("/todos") && u.searchParams.get("id") === todoId);
  } catch {
    return false;
  }
}
