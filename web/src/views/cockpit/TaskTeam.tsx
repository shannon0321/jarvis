// Who is on a task, as the tree they are: whoever checks it, whose line says what that came to, or what the task asks the owner; under it
// whoever does the work, and under each the Agents it brought in. A press on a line goes to that conversation, and the page stays beside it.
import { useState, type CSSProperties } from "react";
import { t } from "../../i18n";
import { agentLook } from "../../lib/agent-look";
import { agentKey } from "../../lib/agent-role";
import { runsOn } from "../../lib/agent-runs";
import { sameTitle } from "../../lib/agent-title";
import { foldedState } from "../../lib/child-sessions";
import { isMainSession } from "../../lib/conversation-role";
import { clock } from "../../lib/format";
import { openAgentBeside, openTask, showMain } from "../../lib/handoff";
import type { MissionNeed, MissionRow } from "../../lib/mission";
import { useModelLists } from "../../lib/session-models";
import { placeOf, placePaths } from "../../lib/session-place";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import { verdictLine, verdictWords } from "../../lib/supervision-log";
import type { GoalCheck } from "../../lib/goal-check";
import type { TaskReview } from "../../lib/supervision";
import { theWorker, type AgentPart, type calledIn, type TaskTeam as Team, type TeamRow } from "../../lib/task-tree";
import { safeHref } from "../../lib/peer-a2a";
import { timeMs } from "../../lib/times";
import type { TodoPlace } from "../../lib/todo-place";
import { handedIn } from "../../lib/todo-supervisor";
import type { TodoSupervisionLog } from "../../lib/todo-view-wire";
import type { SessionLookup, Todo } from "../../lib/todos";
import { waitEnd, waitLine } from "../../lib/waits";
import { cx } from "../../ui/atoms";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { Chevron } from "../../ui/icons/IconTurn";
import { VerdictMark } from "../todos/VerdictMark";
import type { AgentRef } from "./rail-context";
import { revealNeed } from "./reveal-need";
import { Mark, type MarkState } from "./Row";
import "./task-team.css";

const depthOf = (level: number) => ({ "--depth": level }) as CSSProperties;
const dots = (words: (string | false | undefined)[]) => words.filter(Boolean).join(" · ");

/** What a part's latest review came to, for the line of its goal. */
function concluded({ verdict }: TaskReview): { kind: string; word: string } {
  if (verdict === "accepted") return { kind: "verified", word: t("todos.verdict_accepted") };
  if (verdict === "ready_for_main_closeout") return { kind: "verified", word: t("todos.verdict_checked") };
  if (verdict === "rework") return { kind: "rework", word: t("todos.verdict_rework") };
  if (verdict === "parked") return { kind: "waiting", word: t("todos.verdict_waiting") };
  if (verdict === "needs_user") return { kind: "asks_owner", word: t("todos.verdict_asks_owner") };
  return { kind: "closed", word: t("todos.verdict_closed") };
}

/** `task`: how it stands. `names`: what each is called here, `named` in a line about them. `checked`: somebody checks it, who has the first line (isChecked). `asks`: the
 *  questions of the task itself that wait for the owner. `log`: what the supervision came to, undefined until the task is read (`reading`) and
 *  from an older manager. `agent`: whose conversation has the middle of the page. `root`: the task this one was handed out for. */
export function TaskTeam({ todo, task, team, names, named, checked, goal, asks, log, reading, place, now, online, lookup, agent, root }: {
  todo: Todo; task: MissionRow; team: Team; names: readonly string[]; named: ReturnType<typeof calledIn>; checked: boolean; goal?: GoalCheck; asks: readonly MissionNeed[];
  log?: TodoSupervisionLog; reading: boolean; place: TodoPlace; now: number; online: boolean; lookup: SessionLookup; agent?: AgentRef; root?: Todo;
}) {
  const [open, setOpen] = useState(false);
  const machines = useStore((s) => s.machines), one = theWorker(team);
  useModelLists();
  const base = checked ? 1 : 0;
  if (!checked && !team.rows.length && !team.ended.length) return null;
  const computer = ({ agent: { machine_id: mid } }: AgentPart) => machines.find((m) => m.id === mid);
  const runs = (part: AgentPart) => runsOn(part.agent, lookup(part.agent.machine_id, part.agent.session_id), computer(part)?.name ?? "");
  // one that left stands where it did: a helper under whoever does the work
  const gone = ({ agent }: TeamRow) => base + Number(team.rows.length > 0 && agent.source === "spawned"), fold = Math.max(base, ...team.ended.map(gone));
  const line = (row: TeamRow, i: number) => {
    const key = agentKey(row.agent), above = row.depth ? team.rows.slice(0, i).findLast(({ depth }) => depth === row.depth - 1) : undefined;
    const four = runs(row), beside = above ?? (row === one ? undefined : one), over = beside ? runs(beside) : [];
    return <Member key={key} row={row} level={row.ended ? gone(row) : row.depth + base} base={base} current={agent?.mid === row.agent.machine_id && agent.sid === row.agent.session_id} session={lookup(row.agent.machine_id, row.agent.session_id)}
      name={row === one && four.some(Boolean) ? undefined : names[i]} title={sameTitle(names[i], row.called) && row === one ? todo.title : names[i]} four={four}
      news={row === one || row.ended ? [] : four.filter((word, at) => word && word !== over[at])} away={computer(row)?.online === false} online={online} task={task} now={now}
      since={row === one && handedIn(todo) ? todo.supervision?.pending_since ?? todo.supervision?.progress?.at : undefined} />;
  };
  return (
    <section data-task-team aria-label={t("cockpit.team")} className="tm mx-2 mb-2 rounded-[14px] bg-(--rail-tint) p-1">
      {checked && <Supervisor todo={todo} checks={team.checks} goal={goal} asks={asks} log={log} reading={reading} place={place} now={now} named={named} leads={team.rows.length > 0} busy={team.rows.some(({ at }) => at === "works")}
        current={Boolean(team.checks && agent?.mid === team.checks.agent.machine_id && agent.sid === team.checks.agent.session_id)} runs={team.checks && runs(team.checks)} />}
      {team.rows.length > 0 && <ul data-task-people>{team.rows.map((row, i) => <li key={agentKey(row.agent)}>{line(row, i)}</li>)}</ul>}
      {team.ended.length > 0 && <>
        <button type="button" data-team-ended aria-expanded={open} onClick={() => setOpen(!open)} style={depthOf(fold)} className="tm-row text-label text-ink-3 tabular-nums">
          <span className="flex items-center gap-2">{t("todos.workers_closed", { count: team.ended.length })}<Chevron open={open} from="down" /></span>
        </button>
        {open && <ul data-task-ended>{team.ended.map((row, i) => <li key={agentKey(row.agent)}>{line(row, team.rows.length + i)}</li>)}</ul>}
      </>}
      {root && <button type="button" data-open-todo={root.id} onClick={() => openTask(root.id, root.title)} style={depthOf(base)} className="tm-row text-label text-accent-ink">
        <span className="w-4" /><span className="min-w-0 truncate">{t("todos.supervised_by", { title: root.title })}</span>
      </button>}
    </section>
  );
}

/** What gives way where the four have no room: the directory first, then the computer. A model and how hard it thinks stand whole. */
const GIVES = ["min-w-[5ch] shrink", "min-w-[3ch] shrink-[1000]", "shrink-0", "shrink-0"];

/** An Agent on the task: whose it is, how it stands, and what it runs on, or its name where several are on it. Under that only what there is
 *  to say: of a helper what it runs on that is not what it stands under does, what it waits for, that it handed in, that it is out of reach,
 *  or why it did not start. */
function Member({ row, name, title, level, base, current, session, four, news, away, online, task, now, since }: {
  row: TeamRow; name?: string; title: string; level: number; base: number; current: boolean; session?: ReturnType<SessionLookup>;
  /** What it runs on (lib/agent-runs.ts), and of that what is news here. */
  four: string[]; news: string[];
  away: boolean; online: boolean; task: MissionRow; now: number;
  /** When it handed in. */
  since?: string;
}) {
  const { agent: who, at, does, rails, leads, failed, ended, called } = row;
  // one that writes is at work, whoever's move it is; one the page has no row of is where its task says
  const look = session && !session.archived ? agentLook(session, task, foldedState(session)) : undefined, is = away ? "offline" : look?.state ?? (at === "works" ? "working" : "offline");
  const state: MarkState = failed ? "failed" : at === "handed" ? "done" : is === "needs_you" ? "needs" : is === "offline" ? "away" : is === "working" ? "live" : is === "waits" ? "waits" : "agent";
  // the part it was given is what the criteria call it by
  const part = name && who.assignment && !name.includes(called) && called;
  const says = failed ? does : ended ? "" : dots([part, ...news, state === "waits" ? !look?.shared && waitLine(look?.wait, now) : state === "away" ? away ? t("sidebar.offline") : stateName("offline") : state === "done" && !who.released_at && dots([t("cockpit.turn_handed_in"), clock(since)])]);
  const { branch } = placeOf({ cwd: "", ...session }, "");
  return (
    <button type="button" data-agent-row={agentKey(who)} data-rail-stop aria-current={current || undefined} onClick={() => openAgentBeside(who.machine_id, who.session_id)}
      title={[title, name && dots(four), ...placePaths({ cwd: who.cwd ?? "", ...session }), branch, failed && does].filter(Boolean).join("\n")} style={depthOf(level)} className="tm-row">
      {rails.map((on, i) => {
        const own = i === rails.length - 1, at = i + base - 1;
        return at >= 0 && (own || on) && !ended && <span key={i} aria-hidden className="tm-rail" data-own={own ? on ? "fork" : "last" : undefined} style={{ "--at": at } as CSSProperties} />;
      })}
      {leads && <span aria-hidden className="tm-stem" />}
      <span className="flex h-5 w-4 shrink-0 items-center justify-center">{session ? <SessionMark s={session} size={14} decorative /> : <AgentMark agent={who.agent} size={14} decorative />}</span>
      {!ended && <span role="img" aria-label={state === "done" ? t("cockpit.turn_handed_in") : stateName(state === "failed" ? "failed" : is === "waits" ? "waiting" : is)} className="tm-mark"><Mark state={state} calm={current || !online} /></span>}
      <span className="min-w-0 flex-1">
        {name ? <span data-agent-name className={cx("block truncate text-[13.5px] leading-5", ended ? "text-ink-3" : "text-ink")}>{name}</span>
          : <span data-agent-runs className="flex min-w-0 text-[13.5px] leading-5 whitespace-pre text-ink">{four.flatMap((word, i) => word ? [{ word, gives: GIVES[i], i }] : [])
            .map(({ word, gives, i }, nth) => <span key={i} className={cx("overflow-hidden text-ellipsis", gives)}>{nth ? ` · ${word}` : word}</span>)}</span>}
        {says && <span data-agent-step className={cx("block text-label leading-4", failed ? "line-clamp-2 text-red" : "truncate text-ink-3")}>{says}</span>}
      </span>
      {ended && <time dateTime={who.released_at ?? undefined} className="shrink-0 text-label leading-5 text-ink-3 tabular-nums">{clock(who.released_at ?? undefined)}</time>}
    </button>
  );
}

/** The first line of a task somebody checks. While the task asks the owner it is that question, with who asks, and a press puts it in front of
 *  them. Else it is what whoever checks it, Main as well as an Agent of its own, last concluded. */
function Supervisor({ todo, checks, goal, asks, log, reading, place, now, named, leads, busy, current, runs }: {
  todo: Todo; checks?: AgentPart; goal?: GoalCheck; asks: readonly MissionNeed[]; log?: TodoSupervisionLog; reading: boolean; place: TodoPlace; now: number; named: ReturnType<typeof calledIn>; leads: boolean;
  /** Somebody under it is at work: the baton is theirs, and a look meanwhile is only said. */
  busy: boolean; current: boolean; runs?: (string | undefined)[];
}) {
  const main = useStore((s) => s.assistant);
  const sup = todo.supervision, going = !todo.done_at, [need] = asks, verdict = need ? undefined : log?.verdict, last = log?.log[0];
  // of a goal nothing was concluded as a whole yet: the latest of its parts stands for it
  const part = !need && !verdict && sup?.state !== "ready_for_main_closeout" && !handedIn(todo) ? goal?.latest : undefined, of = part && concluded(part.review);
  const kind = need ? "asks_owner" : verdict ? verdict.kind === "escalated" && verdict.by.kind !== "run" ? "asks_owner" : verdict.kind : of?.kind ?? (going && handedIn(todo) ? "handed_in" : "none");
  const who = t(verdict?.by.kind === "hub" ? "todos.verdict_by_hub" : checks ? "todos.verdict_by_agent" : "todos.verdict_by_main");
  const words = verdict && verdictWords(verdict, named);
  // that it was called off stands over it; until something was concluded the line is whose task it is to look, and when they do
  const says = need ? t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: need.ask }) : sup?.state === "ready_for_main_closeout" ? t("todos.verdict_closeout")
    : words ? verdict.kind === "closed" && words.says || verdictLine(verdict, words) : of ? t("todos.verdict_line", { word: of.word, says: part!.title }) : kind === "handed_in" ? t("todos.verdict_handed_in") : undefined;
  const next = timeMs(sup?.next_check_at), again = verdict && last?.kind === "heartbeat" && timeMs(last.at) > timeMs(verdict.at) ? last.at : undefined;
  const looks = going && !need && (checks?.at === "works" ? checks.does || t("todos.verdict_now") : sup?.run_started_at && t("todos.verdict_now"));
  // Main can rule on what an Agent supervises
  const meta = need ? dots([asker(need), need.at > 0 && t("todos.verdict_asked", { time: clock(need.at) }), asks.length > 1 && t("todos.verdict_questions", { count: asks.length })])
    : dots([who, verdict ? checks && verdict.by.kind === "persona" ? t("todos.verdict_main_at", { time: clock(verdict.at) }) : clock(verdict.at) : part && clock(part.review.at),
      looks || again && t("todos.verdict_again", { time: clock(again) }), going && next > now && waitEnd({ kind: "check", until: sup?.next_check_at }, now), going && place.gate?.watched && t("todos.gate_watched"),
      Boolean(goal?.count) && t("todos.verdict_parts", { count: goal!.count })]);
  function asker({ session, action }: MissionNeed): string | undefined {
    if (!session) return action.kind === "decision" ? action.decision.card.source_label : undefined;
    if (isMainSession(main, session.sid)) return t("sidebar.main_chat");
    const ref = { machine_id: session.mid, session_id: session.sid };
    return checks && agentKey(checks.agent) === agentKey(ref) ? t("todos.verdict_by_agent") : named(ref);
  }
  const link = verdict?.kind === "waiting" ? safeHref(verdict.link) : undefined;
  // what is on its way has its place: nothing under the line moves once it is read
  const recorded = Boolean(sup?.state || sup?.runs?.length || sup?.reviews?.length);
  return (
    <div className="relative">
    <button type="button" data-supervisor={checks ? agentKey(checks.agent) : "main"} data-ask={need ? "" : undefined} data-rail-stop aria-current={current || undefined} style={depthOf(0)} className="tm-row"
      onClick={() => need ? revealNeed(need.key) : checks ? openAgentBeside(checks.agent.machine_id, checks.agent.session_id) : showMain()} title={[says, dots([who, ...runs ?? []])].filter(Boolean).join("\n")}>
      {leads && <span aria-hidden className="tm-stem" />}
      {looks && !busy ? <span className="flex w-4 shrink-0 justify-center"><Mark state="live" calm={current} /></span> : <VerdictMark kind={kind} />}
      <span className={cx("min-w-0 flex-1", link && "pr-10")}>
        {says && <span data-verdict-line className="line-clamp-2 text-[13.5px] leading-5 font-medium text-ink [overflow-wrap:anywhere]">{says}</span>}
        <span className={cx("flex min-w-0 items-center tabular-nums", says ? "text-label leading-4 text-ink-3" : "text-[13.5px] leading-5 text-ink-2", !says && reading && recorded && "mb-4")}>
          <span data-verdict-meta className="min-w-0 truncate">{meta}</span>{going && !need && place.nudge && <span className="ml-1.5 shrink-0 font-medium text-attention">{t("todos.gate_nudge")}</span>}
        </span>
      </span>
    </button>
    {link && <a href={link} target="_blank" rel="noreferrer noopener" className="touch-hit absolute top-1.5 right-2.5 rounded-chip text-label leading-5 text-accent-ink hover:underline">{t("todos.gate_open")}</a>}
    </div>
  );
}
