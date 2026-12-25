// The line under a task in a list: who has it now, and how they stand; at its end, dim, the other of the two that share it, whoever does the
// work and whoever checks it. Once the task is handed on the two trade places, and nothing else moves. A goal has a dot for each of its
// parts there.
import { useState, type CSSProperties } from "react";
import { t } from "../../i18n";
import { agentKey } from "../../lib/agent-role";
import { runsOn, useStep } from "../../lib/agent-runs";
import { useAgentTitle } from "../../lib/agent-title";
import type { Baton, PartCounts } from "../../lib/baton";
import { clock, shortDuration } from "../../lib/format";
import { jumpToDispatchMessage, openAgentBeside, openTask, showMain } from "../../lib/handoff";
import { mainHasIt, type MissionNeed, type MissionRow } from "../../lib/mission";
import { useModelLists } from "../../lib/session-models";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import { timeMs } from "../../lib/times";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import type { TodoAgent } from "../../lib/todos";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { revealNeed } from "./reveal-need";

const dots = (...words: (string | false | undefined)[]) => words.filter(Boolean).join(" · ");

/** `need`: the task's question to its owner. */
export function BatonLine({ row, baton: { has, works, checks, turns, since }, need, now }: { row: MissionRow; baton: Baton; need?: MissionNeed; now: number }) {
  const lookup = useTodoLookup(), machines = useStore((s) => s.machines);
  useModelLists();
  // handed on while it is looked at, its words come once the two have passed each other
  const [was, setWas] = useState({ has, fresh: false });
  if (was.has !== has) setWas({ has, fresh: true });
  const todo = row.todo!, sup = todo.supervision;
  const session = (agent: TodoAgent) => lookup(agent.machine_id, agent.session_id);
  const computer = (agent: TodoAgent) => machines.find((m) => m.id === agent.machine_id);
  const facts = (agent: TodoAgent) => runsOn(agent, session(agent), computer(agent)?.name ?? "");
  const step = useStep(has === "works", works && session(works)?.activity);
  // where one has the row to itself the computer is in the tip: it is on the task's own page
  const own = works ? facts(works) : [], runs = dots(...own.slice(1)) || own[0] || row.line;
  const long = since > 0 && shortDuration(now - since);
  const [words, tone] = ((): [string, string?] => {
    if (has === "owner" && need && !row.failed) return [t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: need.ask }), "text-attention"];
    if (row.failed) return [row.label, "text-red"];
    if (has === "works") return [dots(sup?.state === "rework" && t("cockpit.baton_rework", { round: sup.round || 1 }), step ?? runs)];
    if (has === "outside") return waits(row, now);
    if (has !== "checks") return [row.away || todo.view?.reason === "usage_limit" ? row.line : works && computer(works)?.online === false ? t("cockpit.computer_offline", { name: computer(works)!.name }) : dots(runs, long)];
    if (mainHasIt(todo)) return [t("cockpit.with_main")];
    if (sup?.state === "ready_for_main_closeout") return [dots(t(turns ? "cockpit.baton_main_closes" : "cockpit.baton_main_to_close"), long)];
    if (checks === "main") return [dots(t(turns ? "cockpit.baton_main_checks" : "cockpit.baton_main_to_check"), long)];
    return [turns ? t("cockpit.baton_agent_checks", { round: (sup?.round ?? 0) + 1 }) : dots(t("cockpit.baton_agent_to_check"), long)];
  })();
  const holds = has === "works" || has === "nobody" ? works : has === "checks" && checks !== "main" ? checks : undefined;
  const called = useAgentTitle(holds?.machine_id, holds?.session_id ?? "");
  const go = () => {
    if (has === "owner" && need) revealNeed(need.key);
    else if (holds) openAgentBeside(holds.machine_id, holds.session_id);
    else if (has === "outside") openTask(row.id, row.title);
    else if (!works || !jumpToDispatchMessage({ ...works, todo })) showMain(); // where Main gave it out
  };
  const done = timeMs(sup?.pending_since ?? sup?.progress?.at), who = holds ? [called, dots(...facts(holds))] : [has === "checks" && t("sidebar.main_chat")];
  return (
    <button type="button" data-baton={has} data-agent-row={holds && agentKey(holds)} data-ask={has === "owner" && need ? "" : undefined} aria-label={dots(...who, words)} title={[...who, words].filter(Boolean).join("\n")} onClick={go} className="ck-holder">
      {works && <span data-side="works" data-slot={has === "works" || has === "nobody" ? "left" : "right"} title={has === "checks" ? dots(...own, dots(t("cockpit.turn_handed_in"), done > 0 && clock(done))) : undefined} className="ck-side">
        {has === "checks" && <Icon name="check" size={11} className="ck-tick" />}{session(works) ? <SessionMark s={session(works)!} size={14} decorative /> : <AgentMark agent={works.agent} size={14} decorative />}
      </span>}
      {checks && <span data-side="checks" data-slot={has === "checks" ? "left" : has === "works" || has === "nobody" ? "right" : "out"} title={has === "checks" ? undefined : checks === "main" ? t("todos.verdict_by_main") : dots(t("todos.verdict_by_agent"), ...facts(checks))} className="ck-side">
        {checks === "main" ? <Icon name="main" size={14} /> : session(checks) ? <SessionMark s={session(checks)!} size={14} decorative /> : <AgentMark agent={checks.agent} size={14} decorative />}
      </span>}
      {turns && <span key={`turns ${has}`} data-fresh={was.fresh || undefined} role="img" aria-label={stateName("working")} className="ck-turns"><Spinner size={10} className="text-status-working" /></span>}
      <span key={has} data-fresh={was.fresh || undefined} className={cx("ck-words", tone)} style={{ "--before": has === "owner" || has === "outside" ? "0px" : turns ? "36px" : "20px", "--after": has === "checks" ? "36px" : checks || has === "owner" || has === "outside" ? "22px" : "0px" } as CSSProperties}>{words}</span>
    </button>
  );
}

/** What it waits for outside, and for how long yet; when it is overdue, that somebody should be asked. */
function waits({ place }: MissionRow, now: number): [string, string?] {
  const who = place?.gate?.actor?.trim(), what = place?.gate?.label?.trim(), left = timeMs(place?.gate?.until) - now, since = place?.since ?? 0;
  const words = who && what ? t("cockpit.baton_waits_for", { who, what }) : who || what ? t("cockpit.baton_waits_on", { who: (who || what)! }) : t("todos.gate_waiting");
  if (place?.nudge) return [dots(words, t("cockpit.nudge")), "text-attention"];
  return [dots(words, left > 0 ? t("cockpit.time_left", { duration: shortDuration(left) }) : since > 0 && shortDuration(now - since))];
}

/** Dots a line has room for, and beside a bar. */
const ROOM = 36, BESIDE = 24;

/** The counts in words, for a tip, a screen reader and the goal's own page. */
export const partWords = ({ done, live, needs, failed, waits, next }: PartCounts) => dots(done > 0 && t("cockpit.parts_done", { count: done }), live > 0 && t("cockpit.parts_at", { count: live }), needs > 0 && t("cockpit.parts_needs", { count: needs }),
  failed > 0 && t("cockpit.parts_failed", { count: failed }), waits > 0 && t("cockpit.parts_waiting", { count: waits }), next > 0 && t("cockpit.parts_next", { count: next }));

/** A goal's parts, a dot for each: what is over, what somebody is at, what waits for the owner, what failed, what waits or has not begun. Where
 *  they are too many for the line what is over is one bar, by its share, and what is left of the rest is a number. */
export function PartsStrip({ counts, said }: { counts: PartCounts; /** The words stand beside it. */ said?: boolean }) {
  const { done, live, needs, failed, waits, next } = counts, total = done + live + needs + failed + waits + next, folds = total > ROOM;
  // what asks for somebody is never the part that is left out
  let room = folds ? BESIDE : ROOM;
  const fit = (count: number) => { const shown = Math.min(count, room); room -= shown; return shown; };
  const [asks, broke] = [fit(needs), fit(failed)], [at, rest] = [fit(live), fit(waits + next)], over = total - done - asks - broke - at - rest;
  const row = (state: string, count: number) => Array.from({ length: count }, (_, i) => <i key={`${state}${i}`} data-part={state} />);
  return (
    <span data-parts={total} {...said ? { "aria-hidden": true } : { role: "img", "aria-label": partWords(counts) }} className="ck-parts">
      {folds ? <i data-part="bar" style={{ width: Math.round(Math.min(96, Math.max(28, 150 * done / total))) }} /> : row("done", done)}
      {row("live", at)}{row("needs", asks)}{row("failed", broke)}{row("rest", rest)}{over > 0 && <span>+{over}</span>}
    </span>
  );
}
