// The sidebar's To-dos badge and the To-dos page's marks (#11085, #11838): one set of to-dos, each with why it counts
// (todo-place ownerNeeds), worked out from the same inputs for both, so the number and the marked rows cannot disagree:
// the current assistant's to-dos and one minute clock, which turns an overdue wait into a nudge for both at once.

import { useMemo } from "react";
import { computerListed, pushedSession, pushedSessions } from "./rows/sessions";
import { answeredLookup } from "./session-answers";
import { sharedClock } from "./shared-clock";
import { useAgentSessions } from "./sessions";
import { useStore, withTaskRows } from "./store";
import { makeSessionLookup, type SessionLookup } from "./todos";

/** The minute the To-dos page places its to-dos at and the badge counts them at: one clock for both, ticking once a
 *  minute while either is drawn. */
export const useTodoMinute = sharedClock(60_000);

/** The to-dos' Agents as the To-dos page reads them: the Agents list's rows, an open task's Agent outside the list's
 *  window (`taskRows`), and an Agent whose card was just answered here counted as back at work until the hub catches
 *  up (lib/session-answers.ts). */
export function useTodoLookup(): SessionLookup {
  const sessions = useAgentSessions();
  const taskRows = useStore((s) => s.taskRows);
  const interactions = useStore((s) => s.interactions);
  const answered = useStore((s) => s.answered);
  return useMemo(() => {
    const lookup = answeredLookup(withTaskRows(makeSessionLookup(sessions), taskRows), interactions, answered);
    // A listed computer's pushed rows have every session it lists, folded and filtered ones too, under its id or among a row's
    // aliases. The lookup also has a session this page has just started, before its row.
    lookup.gone = (mid, sid) => computerListed(mid) && !pushedSession(mid, sid) && !lookup(mid, sid)
      && !pushedSessions().some((s) => s.machine_id === mid && s.aliases?.includes(sid));
    return lookup;
  }, [sessions, taskRows, interactions, answered]);
}
