// What a task was checked on: the files its criteria evidence names, each on the computer whose session recorded it. The
// proof strip draws them where the owner decides about the task, on the card that asks and on its page
// (views/cockpit/ProofStrip.tsx). Pure.
import { prLink } from "./pr-link";
import { checkStanding } from "./supervision";
import { criterionRows } from "./todo-acceptance";
import { ownerAgent } from "./todo-members";
import { heldDelivery, isCancelled, type Todo } from "./todos";
import { replyPaths } from "./turn-labels";

/** The paths one computer's evidence names, and the session whose work it is there. */
export interface ProofPaths {
  mid: string;
  sid: string;
  cwd?: string;
  paths: string[];
}

/** The session that recorded it (`agent:` or `supervisor:` <machine>/<session>); a conversation is on no computer. */
function recordedOn(by: string | undefined): { mid: string; sid: string } | undefined {
  const at = /^(?:agent|supervisor):([^/]+)\/(.+)$/.exec(by?.trim() ?? "");
  return at ? { mid: at[1], sid: at[2] } : undefined;
}

export function proofPaths(todo: Todo): ProofPaths[] {
  const owner = ownerAgent(todo);
  const computers = new Map<string, { sid: string; notes: string[] }>();
  for (const { evidence, by } of criterionRows(todo)) {
    // evidence of nobody on a computer is about the work of whoever does the task
    const at = recordedOn(by) ?? (owner && { mid: owner.machine_id, sid: owner.session_id });
    if (!evidence || !at) continue;
    const computer = computers.get(at.mid) ?? { sid: at.sid, notes: [] };
    computer.notes.push(evidence);
    computers.set(at.mid, computer);
  }
  return [...computers].flatMap(([mid, { sid, notes }]) => {
    const paths = replyPaths(notes.join("\n"));
    const cwd = todo.agents?.find((a) => a.machine_id === mid && a.session_id === sid)?.cwd ?? (owner?.machine_id === mid ? owner.cwd : undefined);
    return paths.length ? [{ mid, sid, cwd, paths }] : [];
  });
}

/** How far it shipped, where that is worth saying: live, or held short of it. A cancelled task shipped nothing. */
export const shipped = (todo: Todo) => heldDelivery(todo) ?? (todo.delivery?.state === "live" && !isCancelled(todo) ? todo.delivery : null);

/** Whether the strip has anything to say or show of it, known at once. A row without evidence still has its checks. */
export function hasProof(todo: Todo): boolean {
  return Boolean(checkStanding(todo.supervision) || shipped(todo) || prLink(todo.pr_url) || proofPaths(todo).length);
}
