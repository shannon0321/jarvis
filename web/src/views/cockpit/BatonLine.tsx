// The line under a task in a list: who has it now, and how they stand; at its end, dim, the other of the two that share it, whoever does the
// work and whoever checks it. Once the task is handed on the two trade places, and nothing else moves. A goal has a dot for each of its
// parts there. While a task waits on an upstream task or Agent, the line names that blocker and leads straight to it.
import { useState, type CSSProperties, type MouseEvent } from "react";
import { t } from "../../i18n";
import { agentKey } from "../../lib/agent-role";
import { runsOn } from "../../lib/agent-runs";
import { ownTitle, useAgentTitle } from "../../lib/agent-title";
import type { Baton, PartCounts } from "../../lib/baton";
import { exitsPlay, prefersReducedMotion } from "../../lib/busy-motion";
import { clock, shortDuration } from "../../lib/format";
import { jumpToDispatchMessage, jumpToSupervisionMessage, openAgentBeside, openTask, showMain } from "../../lib/handoff";
import { litBy, setLit } from "../../lib/lit";
import { mainHasIt, type MissionNeed, type MissionRow } from "../../lib/mission";
import { navigate } from "../../lib/router";
import { useModelLists } from "../../lib/session-models";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import { timeMs } from "../../lib/times";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import { sideConversationRoute, supervisingConversation, supervisionBy } from "../../lib/todo-supervisor";
import type { TodoAgent } from "../../lib/todos";
import { waitChainOf, type WaitUpstream } from "../../lib/wait-chain";
import { waitLine } from "../../lib/waits";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { cx, EASE, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { scrollBehavior } from "../../ui/stream/motion";
import { Mark, workMarkLabel } from "../../ui/WorkMark";
import { useMission } from "./mission-context";
import { revealNeed } from "./reveal-need";

const dots = (...words: (string | false | undefined)[]) => words.filter(Boolean).join(" · ");

let stopLocate: (() => void) | undefined;

/** Finds `todoId` already visible in the same scrollable rail, brings it into comfort view, focuses it, and plays a
 *  single-winner one-shot wash (compositor-only opacity; static 1500 ms `[data-located]` under reduced motion). */
function locateTaskInRail(origin: HTMLElement, todoId: string): boolean {
  const scroller = origin.closest("[data-rail-scroll], [data-task-scroll]");
  if (!scroller) return false;
  const target = [...scroller.querySelectorAll<HTMLElement>("[data-rail-task]")].find((el) => el.dataset.railTask === todoId);
  if (!target || target.closest(".ck-row") === origin.closest(".ck-row")) return false;
  const sr = scroller.getBoundingClientRect(), tr = target.getBoundingClientRect();
  const dist = tr.top < sr.top + 32 ? sr.top + 32 - tr.top : tr.bottom > sr.bottom - 32 ? tr.bottom - (sr.bottom - 32) : 0;
  if (dist > 0) target.scrollIntoView?.({ block: "center", behavior: scrollBehavior() });
  target.focus({ preventScroll: true });
  stopLocate?.();
  const host = target.closest<HTMLElement>(".ck-row") ?? target;
  if (prefersReducedMotion() || !exitsPlay() || typeof host.animate !== "function") {
    host.setAttribute("data-located", "");
    const timer = setTimeout(() => { host.removeAttribute("data-located"); stopLocate = undefined; }, 1500);
    stopLocate = () => { clearTimeout(timer); host.removeAttribute("data-located"); stopLocate = undefined; };
  } else {
    const wash = document.createElement("span");
    wash.setAttribute("aria-hidden", "true");
    wash.className = "ck-locate-wash";
    host.append(wash);
    const anim = wash.animate(
      [{ opacity: 0, offset: 0 }, { opacity: 1, offset: 0.12 }, { opacity: 1, offset: 0.45 }, { opacity: 0, offset: 1 }],
      { duration: 1200, delay: dist > 80 ? 120 : 0, iterations: 1, easing: EASE, fill: "both" },
    );
    const remove = () => { wash.remove(); if (stopLocate === cancel) stopLocate = undefined; };
    const cancel = () => { anim.cancel(); remove(); };
    stopLocate = cancel;
    void anim.finished.then(remove, remove);
  }
  return true;
}

/** A task's Line 2 waiting branch: "Waits ● <Unified Blocker Title> +N", routing directly to the upstream task or Agent. */
export function WaitBranch({ waits, baton = "outside", nudge }: { waits: readonly WaitUpstream[]; baton?: string; nudge?: boolean }) {
  const [first] = waits, more = waits.length - 1;
  const ref = first.kind === "agent" ? first.agent : undefined;
  const named = useAgentTitle(ref?.mid, ref?.sid ?? "");
  const title = first.kind === "agent" ? ownTitle(named ?? first.title) : first.title;
  const said = workMarkLabel(first.state);
  const broken = first.kind === "task" && first.broken;
  const clickable = first.kind === "task" || Boolean(ref);
  const lit = first.kind === "task" ? [first.todoId] : first.on ? [first.on.id] : [];
  const go = (e: MouseEvent<HTMLButtonElement>) => {
    setLit(null);
    if (first.kind === "task") {
      if (!locateTaskInRail(e.currentTarget, first.todoId)) openTask(first.todoId, first.title);
    } else if (ref) {
      openAgentBeside(ref.mid, ref.sid);
    }
  };
  const body = (
    <>
      <span className="shrink-0">{t("cockpit.waits_for")}</span>
      <span role="img" aria-label={said} className="inline-flex shrink-0"><Mark state={first.state} inline calm /></span>
      <span className="ck-wait-title" data-broken={broken || undefined}>{title}</span>
      {more > 0 && <span className="shrink-0 tabular-nums">+{more}</span>}
      {clickable && <Icon name="chevronRight" size={10} className="ck-wait-go" />}
    </>
  );
  const label = `${t("cockpit.waits_for")} ${title}${more > 0 ? ` +${more}` : ""}`;
  const attrs = {
    "data-wait-row": first.kind === "task" ? first.todoId : "",
    "data-baton": baton,
    "data-flip-sub": "",
    title: more > 0 ? `${title} (+${more})` : title,
    className: cx("ck-holder ck-wait", nudge && "text-attention!"),
  };
  if (!clickable) return <div {...attrs}>{body}</div>;
  return <button type="button" {...attrs} aria-label={label} onClick={go} {...litBy(lit, "rail")}>{body}</button>;
}

/** `why`: what there is to say of how the task stands (lib/mission.ts taskLook). `need`: its question to its owner. */
export function BatonLine({ row, why, baton, need, now, waits }: { row: MissionRow; why: string; baton: Baton; need?: MissionNeed; now: number; waits?: readonly WaitUpstream[] }) {
  const { tasks, needs, online } = useMission(), lookup = useTodoLookup(), machines = useStore((s) => s.machines);
  const ownerAsk = baton.has === "owner" && Boolean(need) && !row.failed;
  const waiting = !ownerAsk && (baton.has === "nobody" || baton.has === "outside");
  const resolved = waits ?? (waiting && row.todo ? waitChainOf(row.todo, row, tasks, lookup, machines, needs, online).waitingOn : undefined);
  const leads = resolved?.length && waiting && (!row.failed || resolved[0].kind === "task" && resolved[0].broken) ? resolved : undefined;
  if (leads) return <WaitBranch waits={leads} baton={baton.has} nudge={row.place?.nudge} />;
  return <BatonHolder row={row} why={why} baton={baton} need={need} now={now} />;
}

function BatonHolder({ row, why, baton: { has, works, checks, turns: under, since }, need, now }: { row: MissionRow; why: string; baton: Baton; need?: MissionNeed; now: number }) {
  const lookup = useTodoLookup(), machines = useStore((s) => s.machines);
  const assistant = useStore((s) => s.assistant);
  useModelLists();
  const holds = has === "works" || has === "nobody" ? works : has === "checks" && checks !== "main" ? checks : undefined;
  // nothing turns beside one that is not there any more
  const turns = under && !(holds && lookup.gone?.(holds.machine_id, holds.session_id));
  // handed on while it is looked at, its words come once the two have passed each other
  const [was, setWas] = useState({ has, fresh: false });
  if (was.has !== has) setWas({ has, fresh: true });
  const todo = row.todo!, sup = todo.supervision;
  const conversation = supervisingConversation(todo, assistant);
  const to = sideConversationRoute(conversation);
  const recoveringInMain = mainHasIt(todo) && conversation?.is_main !== false;
  const session = (agent: TodoAgent) => lookup(agent.machine_id, agent.session_id);
  const computer = (agent: TodoAgent) => machines.find((m) => m.id === agent.machine_id);
  const facts = (agent: TodoAgent) => runsOn(agent, session(agent), computer(agent)?.name ?? "");
  // where one has the row to itself the computer is in the tip: it is on the task's own page
  const own = works ? facts(works) : [], runs = dots(...own.slice(1)) || own[0] || (works ? row.label : row.line);
  const long = since > 0 && now - since >= 60_000 && shortDuration(now - since);
  const [words, tone] = ((): [string, string?] => {
    if (has === "owner" && need && !row.failed) return [t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: need.ask }), "text-attention"];
    if (row.failed) return [row.label, "text-red"];
    if (has === "works") return [dots(sup?.state === "rework" && t("cockpit.baton_rework", { round: sup.round || 1 }), runs)];
    // overdue, somebody should be asked
    if (has === "outside" && row.place?.nudge) return [waitLine(row.wait, now, t("cockpit.nudge")), "text-attention"];
    // where nothing can say what it waits for, who it was with stands, and for how long nothing has moved
    if (has !== "checks") return [why || (works && computer(works)?.online === false ? t("cockpit.computer_offline", { name: computer(works)!.name }) : dots(runs, long))];
    if (recoveringInMain) return [t("cockpit.with_main")];
    if (checks === "main") {
      if (sup?.state === "ready_for_main_closeout") {
        const title = conversation?.title;
        if (title) return [dots(t("todos.verdict_closeout_conversation", { title }), long)];
        if (conversation?.is_main) return [dots(t(turns ? "cockpit.baton_main_closes" : "cockpit.baton_main_to_close"), long)];
        return [dots(t("todos.verdict_closeout_ready"), long)];
      }
      if (!conversation?.is_main) return [dots(supervisionBy(conversation), long)];
      return [dots(t(turns ? "cockpit.baton_main_checks" : "cockpit.baton_main_to_check"), long)];
    }
    return [turns ? t("cockpit.baton_agent_checks", { round: (sup?.round ?? 0) + 1 }) : dots(t("cockpit.baton_agent_to_check"), long)];
  })();
  const called = useAgentTitle(holds?.machine_id, holds?.session_id ?? "");
  const mainCheck = has === "checks" && !holds && (recoveringInMain || conversation?.is_main);
  const go = () => {
    if (has === "owner" && need) revealNeed(need.key);
    else if (holds) openAgentBeside(holds.machine_id, holds.session_id);
    else if (has === "checks" && to) navigate(to);
    else if (mainCheck) jumpToSupervisionMessage(todo);
    else if (has === "outside" || has === "checks") openTask(row.id, row.title);
    else if (!works || !jumpToDispatchMessage({ ...works, todo })) showMain();
  };
  const done = timeMs(sup?.pending_since ?? sup?.progress?.at), who = holds ? [called, dots(...facts(holds))] : [mainCheck && t("sidebar.main_chat")];
  return (
    <button type="button" data-baton={has} data-main-supervision={mainCheck ? "" : undefined} data-flip-sub="" data-agent-row={holds && agentKey(holds)} data-ask={has === "owner" && need ? "" : undefined} aria-label={dots(...who, words)} title={[...who, words].filter(Boolean).join("\n")} onClick={go} className="ck-holder">
      {works && <span data-side="works" data-slot={has === "works" || has === "nobody" ? "left" : "right"} title={has === "checks" ? dots(...own, dots(t("cockpit.turn_handed_in"), done > 0 && clock(done))) : undefined} className="ck-side">
        {has === "checks" && <Icon name="check" size={11} className="ck-tick" />}{session(works) ? <SessionMark s={session(works)!} size={14} decorative /> : <AgentMark agent={works.agent} size={14} decorative />}
      </span>}
      {checks && <span data-side="checks" data-slot={has === "checks" ? "left" : has === "works" || has === "nobody" ? "right" : "out"} title={has === "checks" ? undefined : checks === "main" ? supervisionBy(conversation) : dots(t("todos.verdict_by_agent"), ...facts(checks))} className="ck-side">
        {checks === "main" ? <Icon name="main" size={14} /> : session(checks) ? <SessionMark s={session(checks)!} size={14} decorative /> : <AgentMark agent={checks.agent} size={14} decorative />}
      </span>}
      {turns && <span key={`turns ${has}`} data-fresh={was.fresh || undefined} role="img" aria-label={stateName("working")} className="ck-turns"><Spinner size={10} className="text-status-working" /></span>}
      <span key={has} data-fresh={was.fresh || undefined} className={cx("ck-words", tone)} style={{ "--before": has === "owner" || has === "outside" ? "0px" : turns ? "36px" : "20px", "--after": has === "checks" ? "36px" : checks || (has === "owner" || has === "outside") && works ? "22px" : "0px" } as CSSProperties}>{words}</span>
    </button>
  );
}

/** Dots a line has at most; a narrower line takes fewer. */
const ROOM = 36;

/** The counts in words, for a tip, a screen reader and the goal's own page. */
export const partWords = ({ done, live, needs, failed, waits }: PartCounts) => dots(done > 0 && t("cockpit.parts_done", { count: done }), live > 0 && t("cockpit.parts_at", { count: live }), needs > 0 && t("cockpit.parts_needs", { count: needs }),
  failed > 0 && t("cockpit.parts_failed", { count: failed }), waits > 0 && t("cockpit.parts_waiting", { count: waits }));

/** The room a line has for the strip: its own box where the styles set that (a goal's row), else what the line leaves beside
 *  whatever else stands on it, which has half at most. 0 where it is not laid out. */
function roomOn(strip: HTMLElement) {
  const line = strip.parentElement!;
  if (line.classList.contains("ck-row")) return strip.clientWidth;
  const css = getComputedStyle(line), px = (value: string) => parseFloat(value) || 0;
  let room = line.clientWidth - px(css.paddingLeft) - px(css.paddingRight);
  for (const other of line.children) if (other !== strip) room -= Math.min(other.scrollWidth, line.clientWidth / 2) + px(css.columnGap);
  return Math.max(0, room);
}

/** A goal's parts, a dot for each: what is over, what somebody is at, what waits for the owner, what failed, what waits. Where
 *  they are too many for the line what is over is one bar, by its share, and what is left of the rest is a number. */
export function PartsStrip({ counts, said }: { counts: PartCounts; /** The words stand beside it. */ said?: boolean }) {
  const { done, live, needs, failed, waits } = counts, total = done + live + needs + failed + waits, left = total - done;
  const [width, setWidth] = useState(0);
  // a new function at each draw, so it measures then, as what stands beside it may have changed, and again on every resize. It
  // always hands back its cleanup: React calls a ref without one once more, with nothing
  const watch = (strip: HTMLSpanElement | null) => {
    const measure = () => setWidth(roomOn(strip!));
    measure();
    const sized = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(measure);
    sized?.observe(strip!);
    sized?.observe(strip!.parentElement!);
    return () => sized?.disconnect();
  };
  // nothing measured yet: the most a line ever takes
  const line = width || Infinity, folds = total > ROOM || total * 8 - 3 > line;
  // "+N" takes its width off first, 8 px a character at most, so it is always whole; the bar gives way on a narrow line
  const plus = (String(left).length + 1) * 8;
  const bar = folds && done > 0 && line >= plus + 28 ? Math.round(Math.max(24, Math.min(72, 120 * done / total, line / 4))) : 0;
  const beside = line - (bar && bar + 4);
  // what asks for somebody is never the part that is left out
  let room = !folds ? total : left <= ROOM && left * 8 - 3 <= beside ? left : Math.max(0, Math.min(ROOM, Math.floor((beside - plus) / 8)));
  const fit = (count: number) => { const shown = Math.min(count, room); room -= shown; return shown; };
  const [asks, broke] = [fit(needs), fit(failed)], [at, rest] = [fit(live), fit(waits)], over = left - asks - broke - at - rest;
  const row = (state: string, count: number) => Array.from({ length: count }, (_, i) => <i key={`${state}${i}`} data-part={state} />);
  return (
    <span ref={watch} data-parts={total} {...said ? { "aria-hidden": true } : { role: "img", "aria-label": partWords(counts) }} className="ck-parts">
      {folds ? bar > 0 && <i data-part="bar" style={{ width: bar }} /> : row("done", done)}
      {row("live", at)}{row("needs", asks)}{row("failed", broke)}{row("rest", rest)}{over > 0 && <span>+{over}</span>}
    </span>
  );
}
