// External decisions (server/internal/assistant/decisions): what a source asks the owner to decide, shown in the
// chat's trays beside the to-dos. Only the list and how it is sorted into the trays are here; the cards and their
// buttons are views/assistant/TaskDecision.tsx's (lazy).
import { api, ApiError, enc } from "./api";
import { itemHeaders } from "./manager-choice";
import { listManager, ManagerList } from "./manager-list";
import { compareListIds, newerFirst, rowTime } from "./session-identity";
import type { RawRow } from "./rows/tables";
import { id, list, record, string } from "./wire-guards";
import type { ExternalDecision } from "./types";

export const isActionable = (d: ExternalDecision, now: number) => d.state === "pending" || (d.state === "snoozed" && Date.parse(d.snooze_until ?? "") <= now);

/** The window event the store fires on a {"type":"todos"} push (the manager sends one when a decision changes), and
 *  the cards after a pick. */
export const DECISIONS_CHANGED = "persona:decisions";

/** Stored questions used numbered facts for the full text of clipped answers. */
export function restoreDecisionOptions(d: ExternalDecision): ExternalDecision {
  const { card } = d;
  if (d.source !== "persona.internal" || !card.facts?.length) return d;
  const facts = [...card.facts];
  const actions = card.actions.map((action, index) => {
    if (action.on_pick !== "answer" || !action.label.endsWith("…")) return action;
    const prefix = action.label.slice(0, -1);
    const match = facts.findIndex((fact) => fact.k === String(index + 1) && fact.v.startsWith(prefix));
    if (match < 0) return action;
    const [option] = facts.splice(match, 1);
    return { ...action, label: option.v };
  });
  return { ...d, card: { ...card, actions, facts } };
}

export interface DecisionTrays {
  needs: ExternalDecision[];
  parked: ExternalDecision[];
  running: ExternalDecision[];
  finished: ExternalDecision[];
}

/** The decisions by tray: waiting for the owner (a snooze that ran out too), put off, being acted on, and closed in
 *  the last day, less the ones the owner ignored or the source dropped as obsolete. */
export function decisionTrays(list: ExternalDecision[], now: number): DecisionTrays {
  const out: DecisionTrays = { needs: [], parked: [], running: [], finished: [] };
  for (const d of list) {
    if (isActionable(d, now)) out.needs.push(d);
    else if (d.state === "snoozed") out.parked.push(d);
    else if (d.state === "executing") out.running.push(d);
    else if (d.state !== "dismissed" && d.withdraw_resolution !== "obsolete") out.finished.push(d);
  }
  return out;
}

const isDecision = (row: RawRow): row is RawRow & ExternalDecision => id(row.id) && string(row.source) && string(row.state) &&
  string(row.created_at) && string(row.updated_at) && record(row.card) && string(row.card.title) && list(record)(row.card.actions);
const awake = new WeakMap<ExternalDecision, ExternalDecision>();

const decisions = new ManagerList<ExternalDecision>({
  kind: "decision", path: "/decisions", field: "decisions", event: DECISIONS_CHANGED,
  decode: (row) => isDecision(row) ? row : undefined,
  compare: (a, b) => newerFirst(rowTime(a.updated_at), rowTime(b.updated_at)) || compareListIds(a.id, b.id),
  at(row, now) {
    if (row.state !== "snoozed" || !row.snooze_until) return { row };
    if (!isActionable(row, now)) return { row, next: Date.parse(row.snooze_until) };
    // A snooze that ran out is pending again, as the manager reads it.
    let pending = awake.get(row);
    if (!pending) awake.set(row, pending = { ...row, state: "pending", snooze_until: undefined });
    return { row: pending };
  },
});

/** Last known decision queue for `manager` (or the shown manager); empty when not yet loaded. */
export const getCachedDecisions = (manager?: string): ExternalDecision[] => decisions.peek(listManager(manager));

/** Subscribes to passive updates of the known decision queue. */
export const subscribeCachedDecisions = (manager: string | undefined, listener: () => void): (() => void) => decisions.subscribe(listManager(manager), listener);

/** Lazily fetches a single decision (including historical closed decisions) via GET /decisions/{id}. */
export async function fetchDecision(id: string, manager?: string): Promise<ExternalDecision | null> {
  try {
    return await api<ExternalDecision>(`/decisions/${enc(id)}`, { headers: itemHeaders(manager) });
  } catch (e) {
    if (e instanceof ApiError && (e.status === 404 || e.status === 405)) return null;
    throw e;
  }
}

/** Tests: clear cached decision snapshots. */
export const resetCachedDecisions = (): void => decisions.reset();

/** The manager's decisions, shared by every screen that shows them: a late read never undoes a newer push or answer. */
export const useDecisions = (manager: string) => decisions.use(listManager(manager));
