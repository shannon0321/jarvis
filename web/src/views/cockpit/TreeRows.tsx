// Presentational rows for the unified single work tree (UnifiedTree.tsx): the Root (Supervisor Agent or Main
// Conversation) with its optional `⋯` menu, and under it one node for every subtask and Agent, whatever brought it there:
// its one state mark on the trunk's axis and its name, and flush under the name what it runs on (static `folder · model ·
// effort`) or what holds it. A branch is drawn only to what a node owns: a topic's own subtasks and a node's collaborating
// sub-agents, both in the 3-tier gravity order (Running -> Waiting collapsible -> Completed collapsible).
import { Fragment, useEffect, useId, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { t } from "../../i18n";
import { agentLook } from "../../lib/agent-look";
import { agentKey } from "../../lib/agent-role";
import { runsOn } from "../../lib/agent-runs";
import { ownTitle, sameTitle, useAgentTitle, useTeamNames } from "../../lib/agent-title";
import { batonOf, type PartCounts } from "../../lib/baton";
import { foldedState } from "../../lib/child-sessions";
import { isMainSession } from "../../lib/conversation-role";
import { useScopedTodos } from "../../lib/current-assistant";
import { clock, shortDuration } from "../../lib/format";
import type { GoalCheck } from "../../lib/goal-check";
import { openAgentBeside, openTask, showMain } from "../../lib/handoff";
import { litBy, setLit, useIsLit } from "../../lib/lit";
import { mainHasIt, needAt, taskAnchorIds, type MissionNeed, type MissionRow } from "../../lib/mission";
import { safeHref } from "../../lib/peer-a2a";
import { placeOf, placePaths } from "../../lib/session-place";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import type { TaskReview } from "../../lib/supervision";
import { verdictLine, verdictWords } from "../../lib/supervision-log";
import type { AgentPart, calledIn } from "../../lib/task-tree";
import { timeMs } from "../../lib/times";
import { ownerAgent } from "../../lib/todo-members";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import type { TodoPlace } from "../../lib/todo-place";
import { handedIn } from "../../lib/todo-supervisor";
import type { TodoSupervisionLog } from "../../lib/todo-view-wire";
import type { SessionLookup, Todo } from "../../lib/todos";
import { memberAgentsList, staticRunsLine, type ClassifiedMember, type SubtaskMembers } from "../../lib/unified-tree";
import { waitEnd, waitLine } from "../../lib/waits";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { cx, Menu } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { VerdictMark } from "../todos/VerdictMark";
import { PartsStrip, partWords } from "./BatonLine";
import { DrawnTick } from "./Glide";
import { useLookOf, useMission, useMissionPart } from "./mission-context";
import { HEAD_ANSWER_DELAY_MS } from "./motion";
import type { AgentRef } from "./rail-context";
import { isOn } from "./rail-rows";
import { revealNeed } from "./reveal-need";
import { RollCount } from "./RollCount";
import { Mark } from "./Row";
import { closedEnd } from "./TaskRow";

const dots = (words: (string | false | undefined)[]) => words.filter(Boolean).join(" · ");
/** What gives way where the four runs-on parts have no room: directory first, then computer; model & effort stay whole. */
const GIVES = ["min-w-[5ch] shrink", "min-w-[3ch] shrink-[1000]", "shrink-0", "shrink-0"];

function concluded({ verdict }: TaskReview): { kind: string; word: string } {
  if (verdict === "accepted") return { kind: "verified", word: t("todos.verdict_accepted") };
  if (verdict === "ready_for_main_closeout") return { kind: "verified", word: t("todos.verdict_checked") };
  if (verdict === "rework") return { kind: "rework", word: t("todos.verdict_rework") };
  if (verdict === "parked") return { kind: "waiting", word: t("todos.verdict_waiting") };
  if (verdict === "needs_user") return { kind: "asks_owner", word: t("todos.verdict_asks_owner") };
  return { kind: "closed", word: t("todos.verdict_closed") };
}

/** Pure render signature of `TreeRoot` so `<Glide tree>` keys on what the root actually renders (zero height jumps). */
export function treeRootRenderKey({ todo, checks, goal, asks, log, reading }: {
  todo: Todo; checks?: AgentPart; goal?: GoalCheck; asks: readonly MissionNeed[]; log?: TodoSupervisionLog; reading: boolean;
}): string {
  const sup = todo.supervision, going = !todo.done_at, [need] = asks, verdict = need ? undefined : log?.verdict;
  const part = !need && !verdict && sup?.state !== "ready_for_main_closeout" && !handedIn(todo) ? goal?.latest : undefined;
  const of = part && concluded(part.review);
  const kind = need ? "asks_owner" : verdict ? verdict.kind === "escalated" && verdict.by.kind !== "run" ? "asks_owner" : verdict.kind : of?.kind ?? (going && handedIn(todo) ? "handed_in" : "none");
  const says = need ? need.ask : sup?.state === "ready_for_main_closeout" ? "closeout"
    : verdict ? `${verdict.kind}:${verdict.at}:${verdict.says ?? ""}` : of ? `${of.kind}:${part!.todoId}:${part!.review.at}` : kind === "handed_in" ? "handed_in" : "";
  const link = verdict?.kind === "waiting" ? Boolean(safeHref(verdict.link)) : false;
  const recorded = Boolean(sup?.state || sup?.runs?.length || sup?.reviews?.length);
  return [checks ? agentKey(checks.agent) : "main", kind, says, link ? "L" : "", !says && reading && recorded ? "R" : ""].join(":");
}

/** Root node of the unified tree: Supervisor Agent if assigned, else Main Conversation acting as supervisor. */
export function TreeRoot({ todo, checks, goal, asks, log, reading, place, now, named, busy, current, runs, lookup, online, onExpandAll, onCollapseAll }: {
  todo: Todo; checks?: AgentPart; goal?: GoalCheck; asks: readonly MissionNeed[]; log?: TodoSupervisionLog; reading: boolean;
  place: TodoPlace; now: number; named: ReturnType<typeof calledIn>; busy: boolean; current: boolean;
  runs?: (string | undefined)[]; lookup: SessionLookup; online: boolean;
  onExpandAll?: () => void; onCollapseAll?: () => void;
}) {
  const main = useStore((s) => s.assistant);
  const sup = todo.supervision, going = !todo.done_at, [need] = asks, verdict = need ? undefined : log?.verdict, last = log?.log[0];
  const part = !need && !verdict && sup?.state !== "ready_for_main_closeout" && !handedIn(todo) ? goal?.latest : undefined;
  const of = part && concluded(part.review);
  const kind = need ? "asks_owner" : verdict ? verdict.kind === "escalated" && verdict.by.kind !== "run" ? "asks_owner" : verdict.kind : of?.kind ?? (going && handedIn(todo) ? "handed_in" : "none");
  const who = t(verdict?.by.kind === "hub" ? "todos.verdict_by_hub" : checks ? "todos.verdict_by_agent" : "todos.verdict_by_main");
  const words = verdict && verdictWords(verdict, named);
  const says = need ? t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: need.ask }) : sup?.state === "ready_for_main_closeout" ? t("todos.verdict_closeout")
    : words ? verdict.kind === "closed" && words.says || verdictLine(verdict, words) : of ? t("todos.verdict_line", { word: of.word, says: part!.title }) : kind === "handed_in" ? t("todos.verdict_handed_in") : undefined;
  const next = timeMs(sup?.next_check_at), again = verdict && last?.kind === "heartbeat" && timeMs(last.at) > timeMs(verdict.at) ? last.at : undefined;
  const looks = going && !need && (checks?.at === "works" ? checks.does || t("todos.verdict_now") : sup?.run_started_at && t("todos.verdict_now"));
  const meta = need ? dots([asker(need), need.at > 0 && t("todos.verdict_asked", { time: clock(need.at) }), asks.length > 1 && t("todos.verdict_questions", { count: asks.length })])
    : dots([who, Boolean(goal?.count) && t("todos.verdict_parts", { count: goal!.count }),
      verdict ? checks && verdict.by.kind === "persona" ? t("todos.verdict_main_at", { time: clock(verdict.at) }) : clock(verdict.at) : part && clock(part.review.at),
      looks || again && t("todos.verdict_again", { time: clock(again) }), going && next > now && waitEnd({ kind: "check", until: sup?.next_check_at }, now), going && place.gate?.watched && t("todos.gate_watched")]);

  function asker({ session, action }: MissionNeed): string | undefined {
    if (!session) return action.kind === "decision" ? action.decision.card.source_label : undefined;
    if (isMainSession(main, session.sid)) return t("sidebar.main_chat");
    const ref = { machine_id: session.mid, session_id: session.sid };
    return checks && agentKey(checks.agent) === agentKey(ref) ? t("todos.verdict_by_agent") : named(ref);
  }

  const link = verdict?.kind === "waiting" ? safeHref(verdict.link) : undefined;
  const recorded = Boolean(sup?.state || sup?.runs?.length || sup?.reviews?.length);
  const leadSession = checks ? lookup(checks.agent.machine_id, checks.agent.session_id) : undefined;
  const hasMenu = Boolean(onExpandAll && onCollapseAll && !link);
  const [menuOpen, setMenuOpen] = useState(false);
  const menuBtn = useRef<HTMLButtonElement>(null);

  return (
    <div className="ut-root-wrap">
      <button
        type="button"
        data-supervisor={checks ? agentKey(checks.agent) : "main"}
        data-ask={need ? "" : undefined}
        data-rail-stop
        data-has-menu={hasMenu ? "" : undefined}
        aria-current={current || undefined}
        className="ut-root-row"
        onClick={() => need ? revealNeed(need.key) : checks ? openAgentBeside(checks.agent.machine_id, checks.agent.session_id) : showMain()}
        title={[says, dots([who, ...runs ?? []])].filter(Boolean).join("\n")}
      >
        <span className="ut-socket" data-trunk-anchor="" aria-hidden>
          {checks ? (leadSession ? <SessionMark s={leadSession} size={14} decorative /> : <AgentMark agent={checks.agent.agent} size={14} decorative />) : <Icon name="main" size={14} />}
        </span>
        <span className={cx("min-w-0 flex-1", link && "pr-10")}>
          {says && (
            <span className="flex items-start gap-1.5">
              <span className="mt-0.5 shrink-0">{looks && !busy ? <Mark state="live" calm={current || !online} /> : <VerdictMark kind={kind} />}</span>
              <span data-verdict-line data-flip-title className="line-clamp-2 text-card-title leading-5 font-medium text-ink [overflow-wrap:anywhere]">{says}</span>
            </span>
          )}
          <span className={cx("flex min-w-0 items-center tabular-nums", says ? "text-label leading-4 text-ink-3" : "min-h-6 text-card-title leading-5 font-medium text-ink-2", !says && reading && recorded && "mb-3")}>
            {!says && <span className="mr-1.5 shrink-0">{looks && !busy ? <Mark state="live" calm={current || !online} /> : <VerdictMark kind={kind} />}</span>}
            <span data-verdict-meta data-flip-title={!says ? "" : undefined} className="min-w-0 truncate">{meta}</span>
            {going && !need && place.nudge && <span className="ml-1.5 shrink-0 font-medium text-attention">{t("todos.gate_nudge")}</span>}
          </span>
        </span>
      </button>
      {link && <a href={link} target="_blank" rel="noreferrer noopener" className="touch-hit absolute top-1.5 right-2.5 rounded-chip text-label leading-5 text-accent-ink hover:underline">{t("todos.gate_open")}</a>}
      {hasMenu && (
        <span className="ut-root-menu">
          <button
            ref={menuBtn}
            type="button"
            aria-label={t("cockpit.tree_actions")}
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            onClick={() => setMenuOpen((v) => !v)}
            className="touch-hit ut-more-btn"
          >
            <Icon name="more" size={14} />
          </button>
          {menuOpen && (
            <Menu
              anchor={menuBtn.current}
              align="right"
              onClose={() => setMenuOpen(false)}
              items={[
                { key: "expand-all", label: t("cockpit.tree_expand_all"), onSelect: () => { setMenuOpen(false); onExpandAll!(); } },
                { key: "collapse-all", label: t("cockpit.tree_collapse_all"), onSelect: () => { setMenuOpen(false); onCollapseAll!(); } },
              ]}
            />
          )}
        </span>
      )}
    </div>
  );
}

/** What it runs on, a part at a time: where there is no room the directory gives way first, then the computer (GIVES). */
function RunsWords({ four }: { four: readonly string[] }) {
  return four.flatMap((word, i) => (word ? [{ word, gives: GIVES[i], i }] : [])).map(({ word, gives, i }, nth) => (
    <Fragment key={i}>
      {nth > 0 && <span className="ut-trunc-text shrink-0"> · </span>}
      <span className={cx("ut-trunc-text overflow-hidden text-ellipsis", gives)}>{word}</span>
    </Fragment>
  ));
}

/** Its maker's logo on a node's second line: the session's own, where the hub has one. */
function BrandSlot({ session, agent }: { session?: ReturnType<SessionLookup>; agent?: string }) {
  return (
    <span className="ut-brand-slot" aria-hidden>
      {session ? <SessionMark s={session} size={14} decorative /> : <AgentMark agent={agent} size={14} decorative />}
    </span>
  );
}

/** One subtask of a goal: one node however it stands (`tier`), its one Agent on its second line rather than on a branch
 *  of its own; only what it owns (collaborating sub-agents) is a branch. A completed one is one line. */
export function TreePartRow({ part, tier, now, agent, lookup, freshDone, hasChildBranch }: {
  part: MissionRow;
  tier: "run" | "wait" | "done";
  now: number;
  agent?: AgentRef;
  lookup: SessionLookup;
  freshDone: boolean;
  hasChildBranch: boolean;
}) {
  const { needs, online, tasks } = useMission();
  const todos = useScopedTodos();
  const machines = useStore((s) => s.machines);
  const look = useLookOf()(part);
  const { state } = look;
  const baton = batonOf(part, state, todos);
  const need = needAt(part.id, needs, tasks);
  const ids = taskAnchorIds(part, tasks);
  const lit = useIsLit(ids);

  // Restrained single --lit wash when supervision state changes on this subtask (Motion Director §6: 480ms opacity only).
  const verdictSig = `${part.todo?.supervision?.state ?? ""}:${part.todo?.supervision?.round ?? 0}`;
  const prevSig = useRef(verdictSig);
  const [litKey, setLitKey] = useState(0);
  useEffect(() => {
    if (prevSig.current !== verdictSig) {
      prevSig.current = verdictSig;
      setLitKey((n) => n + 1);
    }
  }, [verdictSig]);

  const todo = part.todo!;
  // Keep the primary worker line intact during the 700 ms DrawnTick hold so the row never collapses before descending.
  const works = baton?.works ?? (freshDone ? ownerAgent(todo) : undefined);
  const workerSession = works ? lookup(works.machine_id, works.session_id) : undefined;
  const workerMachine = works ? machines.find((m) => m.id === works.machine_id) : undefined;
  const workerAway = workerMachine?.online === false;
  const workerGone = Boolean(works && !workerSession && lookup.gone?.(works.machine_id, works.session_id));
  const workerTitle = useAgentTitle(works?.machine_id, works?.session_id ?? "");
  const worksFacts = works ? runsOn(works, workerSession, workerMachine?.name ?? "") : [];
  const staticRuns = staticRunsLine(worksFacts, false) || (works ? part.label : part.line);
  const long = baton && baton.since > 0 && now - baton.since >= 60_000 && shortDuration(now - baton.since);
  // Its own turn, not the task's: while only a helper is at work, the helper's mark turns and this one stands still.
  const idle = workerSession && agentLook(workerSession, part, foldedState(workerSession)).state !== "working";
  const turns = Boolean(!freshDone && baton?.has === "works" && baton.turns && !idle && !workerGone && !workerAway && online);
  const workerCurrent = Boolean(works && agent?.mid === works.machine_id && agent.sid === works.session_id);

  // What sits on the right end of the title row
  const endText = freshDone
    ? ""
    : tier === "done" || state === "done" || state === "undone"
      ? closedEnd(part)
      : tier === "wait" && !baton
        ? (part.place?.nudge ? waitLine(part.wait, now, t("cockpit.nudge")) : look.why)
        : "";

  // The second line under the title (omitted for Completed rows and workerless waiting rows whose wait reason is already
  // printed on the right end, so a waiting reason is never duplicated on the same row).
  const hasOwnerAsk = baton?.has === "owner" && Boolean(need) && !part.failed;
  const hasFailed = Boolean(part.failed);
  const rawWaitSubText = tier === "wait" && Boolean(baton || works)
    ? (part.place?.nudge ? waitLine(part.wait, now, t("cockpit.nudge")) : look.why || (works && workerAway ? t("cockpit.computer_offline", { name: workerMachine!.name }) : ""))
    : "";
  const lastWaitSub = useRef(rawWaitSubText);
  if (!freshDone && rawWaitSubText) lastWaitSub.current = rawWaitSubText;
  const waitSubText = freshDone && tier === "wait" ? lastWaitSub.current : rawWaitSubText;
  const showMeta = (tier !== "done" || freshDone) && (hasOwnerAsk || hasFailed || Boolean(works) || Boolean(waitSubText));

  // One light for one Agent, on the trunk: the arc while it turns, the ring where it is out of reach, else the task's state.
  const outOfReach = state === "live" && (workerAway || workerGone);
  const drawn = part.failed && part.asking ? "failed" : outOfReach ? "away" : state;
  const reachWords = workerAway ? t("sidebar.offline") : workerGone ? stateName("offline") : undefined;
  const markWords = turns ? stateName("working") : drawn === "away" ? reachWords : undefined;

  const goWorker = () => {
    if (hasOwnerAsk && need) revealNeed(need.key);
    else if (works) openAgentBeside(works.machine_id, works.session_id);
    else if (baton?.has === "outside") openTask(part.id, part.title);
    else showMain();
  };

  return (
    <div
      className="ut-node"
      data-two-line={showMeta ? "" : undefined}
      data-faint={!freshDone && (tier === "done" || state === "done" || state === "undone") ? "" : undefined}
      data-waiting={tier === "wait" ? "" : undefined}
      data-current={isOn(part, agent) || workerCurrent ? "" : undefined}
      data-lit={lit ? "" : undefined}
      data-worker-agent={works ? agentKey(works) : undefined}
    >
      {litKey > 0 && <span key={litKey} aria-hidden className="ut-lit-wash" />}
      <button
        type="button"
        data-rail-stop
        data-rail-task={part.id}
        aria-current={isOn(part, agent) && !workerCurrent ? "true" : undefined}
        title={part.title}
        onClick={() => openTask(part.id, part.title)}
        {...litBy(ids, "rail")}
        className="ut-node-btn"
      >
        <span className="ut-node-head">
          <span data-trunk-anchor={hasChildBranch ? "" : undefined} role={markWords && "img"} aria-label={markWords} className="ut-node-mark">
            {freshDone ? <span className="ck-mark-cell" data-flip-mark=""><DrawnTick /></span> : <Mark state={drawn} calm={!turns} />}
          </span>
          <span data-flip-title className="ck-title ut-trunc-text">{part.title}</span>
          <span className={cx("ck-end ut-trunc-text", part.place?.nudge && state === "waits" && "text-attention")}>{endText}</span>
        </span>
      </button>
      {need && <button type="button" data-ask aria-label={t("decisions.review")} title={t("decisions.review")} onClick={() => revealNeed(need.key)} className="ut-task-ask" />}

      {showMeta && (hasOwnerAsk ? (
        <button type="button" data-baton="owner" data-ask="" data-flip-sub="" onClick={() => revealNeed(need!.key)} className="ut-node-meta text-attention!">
          <span className="ck-words ut-trunc-text min-w-0 flex-1">{t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: need!.ask })}</span>
        </button>
      ) : hasFailed ? (
        <button type="button" data-baton={baton?.has ?? "nobody"} data-flip-sub="" onClick={() => openTask(part.id, part.title)} className="ut-node-meta text-red!">
          <span className="ck-words ut-trunc-text min-w-0 flex-1">{part.label}</span>
        </button>
      ) : tier === "wait" && waitSubText ? (
        <button type="button" data-baton={baton?.has ?? "outside"} data-flip-sub="" onClick={() => works ? openAgentBeside(works.machine_id, works.session_id) : openTask(part.id, part.title)} className={cx("ut-node-meta", part.place?.nudge && "text-attention!")}>
          <span className="ck-words ut-trunc-text min-w-0 flex-1">{waitSubText}</span>
        </button>
      ) : works ? (
        <button
          type="button"
          data-baton={baton?.has ?? "works"}
          data-agent-row={agentKey(works)}
          data-flip-sub=""
          aria-current={workerCurrent ? "true" : undefined}
          title={[workerTitle, dots(worksFacts)].filter(Boolean).join("\n")}
          onClick={goWorker}
          className="ut-node-meta"
        >
          <BrandSlot session={workerSession} agent={works.agent} />
          {reachWords && drawn !== "away" && (
            <span role="img" aria-label={reachWords} className="inline-flex shrink-0 items-center">
              <Mark inline state="away" calm />
            </span>
          )}
          <span className="ck-words ut-trunc-text min-w-0 flex-1">
            {mainHasIt(todo)
              ? t("cockpit.with_main")
              : workerAway
                ? t("cockpit.computer_offline", { name: workerMachine!.name })
                : tier === "wait"
                  ? dots([staticRuns, long])
                  : dots([todo.supervision?.state === "rework" && t("cockpit.baton_rework", { round: todo.supervision.round || 1 }), staticRuns])}
          </span>
        </button>
      ) : null)}
    </div>
  );
}

/** A topic, a subtask with subtasks of its own: one node that opens and shuts them where it stands, with its own page a
 *  button away. Its mark stands still whatever it says, since only what is at work turns. Shut, its second line counts its
 *  parts; open, they are there to be read. */
export function TreeGroupRow({ part, open, tier, counts, agent, freshDone, onToggle }: {
  part: MissionRow;
  open: boolean;
  tier: "run" | "wait" | "done";
  counts: PartCounts;
  agent?: AgentRef;
  freshDone: boolean;
  onToggle: () => void;
}) {
  const { needs, tasks } = useMission();
  const { state, word, why } = useLookOf()(part);
  const titled = useId();
  const over = !freshDone && (state === "done" || state === "undone");
  const drawn = state !== "needs" && !over && counts.failed ? "failed" : state;
  const markWords = drawn === "live" ? stateName("working") : drawn === "needs" ? stateName("needs_you") : drawn === "failed" ? stateName("failed") : drawn === "away" ? t("sidebar.offline") : undefined;
  // shut, a question of a part is reached from here; open, it is on the part's own row
  const need = open ? needs.find(({ todo }) => todo?.id === part.id) : needAt(part.id, needs, tasks);
  // open, its parts stand for themselves; shut, it stands for them too, in the chat and under the pointer
  const ids = open ? [part.id] : taskAnchorIds(part, tasks);
  const lit = useIsLit(ids);
  const total = counts.done + counts.live + counts.needs + counts.failed + counts.waits;
  const end = over ? closedEnd(part) : total > 0 ? `${counts.done}/${total}` : "";
  const status = state === "needs" || counts.needs ? stateName("needs_you") : counts.failed ? t("cockpit.parts_failed", { count: counts.failed })
    : counts.live ? t("cockpit.parts_live", { count: counts.live }) : state === "away" ? t("sidebar.offline")
    // at work with none of its parts at it, an Agent going on after one closed: the line says what the mark does
    : state === "live" ? word
    // under the Waiting head only what it waits for is left to say
    : why || tier !== "wait" && word;
  const shut = !open && !over;
  return (
    <div
      className="ut-node"
      data-group-node=""
      data-two-line={shut ? "" : undefined}
      data-faint={over ? "" : undefined}
      data-waiting={tier === "wait" ? "" : undefined}
      data-current={isOn(part, agent) ? "" : undefined}
      data-lit={lit ? "" : undefined}
    >
      <button
        type="button"
        data-rail-stop
        data-branch-head={`grp:${part.id}`}
        aria-expanded={open}
        title={[part.title, partWords(counts)].filter(Boolean).join("\n")}
        // what was lit while it stood for its parts goes out: open, they are their own rows
        onClick={() => { setLit(null); onToggle(); }}
        {...litBy(ids, "rail")}
        className="ut-node-btn ut-node-btn-stack"
      >
        <span className="ut-node-head">
          {/* shut too: what closes up in a fold draws back to the foot of this mark */}
          <span data-trunk-anchor="" role={markWords && "img"} aria-label={markWords} className="ut-node-mark">
            {freshDone ? <span className="ck-mark-cell" data-flip-mark=""><DrawnTick /></span> : <Mark state={drawn} calm />}
          </span>
          <span id={titled} data-flip-title className="ck-title ut-trunc-text">{part.title}</span>
          <span className="ck-end ut-node-end">
            {end && <span className="ut-trunc-text">{end}</span>}
            <Chevron open={open} from="down" />
          </span>
        </span>
        {shut && (
          <span data-flip-sub="" data-group-parts="" className="ut-node-meta-line">
            <PartsStrip counts={counts} />
            {status && <span className={cx("ck-words ut-trunc-text min-w-0 flex-1", (state === "needs" || counts.needs > 0) && "text-attention", state !== "needs" && !counts.needs && counts.failed > 0 && "text-red")}>{status}</span>}
          </span>
        )}
      </button>
      {need && <button type="button" data-ask aria-label={t("decisions.review")} title={t("decisions.review")} onClick={() => revealNeed(need.key)} className="ut-task-ask" />}
      <button
        type="button"
        data-rail-task={part.id}
        aria-label={t("cockpit.open_group")}
        aria-describedby={titled}
        title={t("cockpit.open_group")}
        onClick={() => openTask(part.id, part.title)}
        className="ut-node-action touch-hit"
      >
        <Icon name="chevronRight" size={12} />
      </button>
    </div>
  );
}

/** A fold's head: what it holds and how many, opening downwards. `anchor`: its rows hang from its own mark. */
export function FoldHead({ name, state, count, open, anchor, more, onToggle }: {
  name: string;
  state: "waits" | "done";
  count: number;
  open: boolean;
  anchor?: boolean;
  more?: string;
  onToggle: () => void;
}) {
  return (
    <button
      type="button"
      data-rail-stop
      data-rail-more={more}
      data-branch-head={name}
      data-tone={state === "done" ? "done" : undefined}
      aria-expanded={open}
      onClick={onToggle}
      className="ut-branch-head"
    >
      <span data-head-lit aria-hidden />
      <span data-trunk-anchor={anchor ? "" : undefined} className="ut-node-mark"><Mark calm state={state} /></span>
      <span data-flip-title className="flex items-center gap-1.5">
        <span>{state === "done" ? t("cockpit.finished") : stateName("waiting")}</span>
        <span aria-hidden>·</span>
        <RollCount value={count} delay={open ? 0 : HEAD_ANSWER_DELAY_MS} />
      </span>
      <Chevron open={open} from="down" />
    </button>
  );
}

/** An Agent at work again after its subtask closed (or let go of it): the same node as a subtask, named by its title, with
 *  what it runs on under it, so that no row of the tree is built another way. */
export function TreeRewokenAgentRow({ mid, sid, name, afterClose, agent }: { mid: string; sid: string; name: string; afterClose?: boolean; agent?: AgentRef }) {
  const session = useTodoLookup()(mid, sid), online = useMissionPart((mission) => mission.online);
  const machine = useStore((s) => s.machines.find((m) => m.id === mid)), away = machine?.online === false;
  const four = runsOn({ cwd: session?.cwd ?? "" }, session, machine?.name ?? "");
  const runs = staticRunsLine(four, false);
  // the conversation in the middle shows itself whether it moves
  const current = agent?.mid === mid && agent.sid === sid;
  const { branch } = placeOf({ cwd: "", ...session }, "");

  return (
    <div className="ut-node" data-two-line="" data-current={current ? "" : undefined}>
      <button
        type="button"
        data-rail-stop
        data-agent-row={`${mid}/${sid}`}
        aria-current={current ? "true" : undefined}
        title={[ownTitle(name), dots(four), ...placePaths({ cwd: "", ...session }), branch, afterClose && t("cockpit.agent_goes_on")].filter(Boolean).join("\n")}
        onClick={() => openAgentBeside(mid, sid)}
        className="ut-node-btn ut-node-btn-stack"
      >
        <span className="ut-node-head">
          <span role="img" aria-label={away ? t("sidebar.offline") : stateName("working")} className="ut-node-mark">
            <Mark state={away ? "away" : "live"} calm={current || !online} />
          </span>
          <span data-flip-title className="ck-title ut-trunc-text">{ownTitle(name)}</span>
        </span>
        <span data-flip-sub="" className="ut-node-meta-line">
          <BrandSlot session={session} />
          <span className="flex min-w-0 items-center">
            <span className="ck-words min-w-0">
              {away ? <span className="ut-trunc-text block truncate">{dots([t("cockpit.computer_offline", { name: machine!.name }), runs])}</span>
                : runs ? <span className="flex min-w-0 whitespace-pre"><RunsWords four={four.slice(1).some(Boolean) ? ["", ...four.slice(1)] : four} /></span>
                  : <span className="ut-trunc-text block truncate">{afterClose ? t("cockpit.agent_after_close") : stateName("working")}</span>}
            </span>
            {afterClose && !away && runs && <span data-after-close className="ut-trunc-text shrink-0 whitespace-pre">{` · ${t("cockpit.agent_after_close")}`}</span>}
          </span>
        </span>
      </button>
    </div>
  );
}

/** One collaborating sub-agent row: one axis in from its owner (52 px under a running subtask and in a single task, 68 px
 *  under a waiting one).
 *  Permanently displays static `folder · model · effort` (never `session.activity`), honors `#45` `away`/`gone`,
 *  and clamps depth >= 4 at the same axis with a subtle `↳` prefix. */
export function CollabMemberRow({ member, displayName, taskTitle, depthLevel, current, online, freshDone, now }: {
  member: ClassifiedMember;
  displayName: string;
  taskTitle: string;
  depthLevel: number;
  current: boolean;
  online: boolean;
  freshDone: boolean;
  now: number;
}) {
  const { row, mark, nestedDepth, session, away, four, staticMeta, ownWait, sharedWait } = member;
  const { agent: who, does, failed, ended, called } = row;
  const part = who.assignment && !displayName.includes(called) && called;
  const statusNote = failed
    ? does
    : ended
      ? staticMeta
      : dots([
          part,
          staticMeta,
          mark === "waits" ? !sharedWait && waitLine(ownWait, now)
            : mark === "away" ? (away ? t("sidebar.offline") : stateName("offline"))
            : undefined,
        ]);
  const { branch } = placeOf({ cwd: "", ...session }, "");
  const tipTitle = sameTitle(displayName, called) ? taskTitle : displayName;
  const markLabel = mark === "done" ? t("cockpit.finished") : stateName(mark === "failed" ? "failed" : mark === "waits" ? "waiting" : mark === "away" ? "offline" : mark === "needs" ? "needs_you" : mark === "live" ? "working" : "idle");

  return (
    <button
      type="button"
      data-agent-row={member.key}
      data-rail-stop
      aria-current={current ? "true" : undefined}
      onClick={() => openAgentBeside(who.machine_id, who.session_id)}
      title={[tipTitle, dots(four), ...placePaths({ cwd: who.cwd ?? "", ...session }), branch, failed && does].filter(Boolean).join("\n")}
      style={{ "--depth": depthLevel } as CSSProperties}
      data-two-line={statusNote ? "" : undefined}
      className="ut-collab-btn"
    >
      <span className="ut-node-head">
        {freshDone ? (
          <span className="ut-node-mark"><span className="ck-mark-cell" data-flip-mark=""><DrawnTick /></span></span>
        ) : (
          <span role="img" aria-label={markLabel} className="ut-node-mark">
            <Mark state={mark} calm={current || !online || ended} />
          </span>
        )}
        <span className={cx("flex min-w-0 items-center", ended && "text-ink-3")}>
          {nestedDepth >= 1 && <span aria-hidden className="ut-tight-text mr-1 shrink-0 text-ink-3">↳</span>}
          <span data-agent-name data-flip-title className="ck-title ut-trunc-text">{displayName}</span>
        </span>
        {ended && who.released_at && <time dateTime={who.released_at} className="ck-end ut-tight-text">{clock(who.released_at)}</time>}
      </span>
      {statusNote && (
        <span data-flip-sub="" className={cx("ut-node-meta-line", failed && "items-start!")}>
          <BrandSlot session={session} agent={who.agent} />
          <span data-agent-step className={cx("min-w-0 flex-1", failed ? "line-clamp-2 leading-4 text-red" : "ck-words ut-trunc-text")}>{statusNote}</span>
        </span>
      )}
    </button>
  );
}

/** Primary worker row for a single-task unified tree (Axis 1 = 36 px): the same node, its logo beside what it runs on
 *  where that is its name, else on the second line under its name. */
export function SingleWorkerRow({ member, displayName, showName, taskTitle, current, online, now, since, hasCollabs }: {
  member: ClassifiedMember;
  displayName: string;
  showName: boolean;
  taskTitle: string;
  current: boolean;
  online: boolean;
  now: number;
  since?: string;
  hasCollabs: boolean;
}) {
  const { row, mark, session, away, four, ownWait, sharedWait } = member;
  const { agent: who, does, failed, ended, called } = row;
  const part = showName && who.assignment && !displayName.includes(called) && called;
  const says = failed
    ? does
    : ended
      ? ""
      : dots([
          part,
          showName && dots(four),
          mark === "waits" ? !sharedWait && waitLine(ownWait, now)
            : mark === "away" ? (away ? t("sidebar.offline") : stateName("offline"))
            : mark === "done" && !who.released_at && dots([t("cockpit.turn_handed_in"), clock(since)]),
        ]);
  const { branch } = placeOf({ cwd: "", ...session }, "");
  const tipTitle = sameTitle(displayName, called) && !showName ? taskTitle : displayName;
  const markLabel = ended ? t("cockpit.finished") : mark === "done" ? t("cockpit.turn_handed_in") : stateName(mark === "failed" ? "failed" : mark === "waits" ? "waiting" : mark === "away" ? "offline" : mark === "needs" ? "needs_you" : mark === "live" ? "working" : "idle");
  const brand = <BrandSlot session={session} agent={who.agent} />;

  return (
    <button
      type="button"
      data-agent-row={member.key}
      data-rail-stop
      aria-current={current ? "true" : undefined}
      onClick={() => openAgentBeside(who.machine_id, who.session_id)}
      title={[tipTitle, showName && dots(four), ...placePaths({ cwd: who.cwd ?? "", ...session }), branch, failed && does].filter(Boolean).join("\n")}
      style={{ "--depth": 1 } as CSSProperties}
      data-two-line={says ? "" : undefined}
      className="ut-member-btn"
    >
      <span className="ut-node-head">
        <span role="img" aria-label={markLabel} data-trunk-anchor={hasCollabs ? "" : undefined} className="ut-node-mark">
          <Mark state={mark} calm={current || !online} />
        </span>
        <span className={cx("flex min-w-0 items-center gap-1.5", ended && "text-ink-3")}>
          {(!showName || !says) && brand}
          {showName ? (
            <span data-agent-name data-flip-title className="ck-title ut-trunc-text">{displayName}</span>
          ) : (
            <span data-agent-runs data-flip-title className="flex min-w-0 whitespace-pre">
              <RunsWords four={four} />
            </span>
          )}
        </span>
        {ended && who.released_at && <time dateTime={who.released_at} className="ck-end ut-tight-text">{clock(who.released_at)}</time>}
      </span>
      {says && (
        <span data-flip-sub="" className={cx("ut-node-meta-line", failed && "items-start!")}>
          {showName && brand}
          <span data-agent-step className={cx("min-w-0 flex-1", failed ? "line-clamp-2 leading-4 text-red" : "ck-words ut-trunc-text")}>{says}</span>
        </span>
      )}
    </button>
  );
}

/** Renders the recursive 3-tier collaborating sub-agents of a task directly as flat sibling units inside `<Glide tree>`. */
export function CollabBranchUnits({
  ownerId,
  taskTitle,
  members,
  parentUp,
  depth,
  zone,
  ancestorRails,
  waitOpen,
  doneOpen,
  onToggleWait,
  onToggleDone,
  agent,
  online,
  now,
  heldDone,
  followed,
  flat,
}: {
  ownerId: string;
  taskTitle: string;
  members: SubtaskMembers;
  parentUp: string;
  depth: 1 | 2 | 3;
  zone?: string;
  /** CSS left offsets (e.g. ["var(--ut-x0)"]) of outer ancestor trunks continuing past these rows at rest. */
  ancestorRails: readonly string[];
  waitOpen: boolean;
  doneOpen: boolean;
  onToggleWait: () => void;
  onToggleDone: () => void;
  agent?: AgentRef;
  online: boolean;
  now: number;
  heldDone?: ReadonlySet<string>;
  /** More of their parent's branch comes after them: none of them ends its trunk. */
  followed?: boolean;
  /** They lie on a topic's sheet already: a fold of theirs opens without one of its own, since sheets do not nest. */
  flat?: boolean;
}) {
  const all = memberAgentsList(members);
  const names = useTeamNames(all, taskTitle);
  const nameOf = (m: ClassifiedMember) => {
    const idx = all.findIndex((a) => agentKey(a.agent) === m.key);
    return ownTitle(idx >= 0 ? names[idx] : m.row.called);
  };

  const { runningHelpers, waitingHelpers, doneHelpers } = members;
  const hasWait = waitingHelpers.length > 0;
  const hasDone = doneHelpers.length > 0;
  if (!runningHelpers.length && !hasWait && !hasDone) return null;

  const rails = ancestorRails.map((left) => (
    <span key={left} aria-hidden className="ut-ancestor-rail" style={{ left } as CSSProperties} />
  ));

  const waitHeadKey = `cwait:${ownerId}`;
  const doneHeadKey = `cdone:${ownerId}`;

  return (
    <>
      {runningHelpers.map((m, i) => (
        <div
          key={m.key}
          data-flip={`collab:${ownerId}:${m.key}`}
          data-up={parentUp}
          data-d={depth}
          data-zone={zone}
          data-last={!followed && !hasWait && !hasDone && i === runningHelpers.length - 1 ? "" : undefined}
          data-elbow-y="10.5"
          className="ut-u"
        >
          {rails}
          <CollabMemberRow
            member={m}
            displayName={nameOf(m)}
            taskTitle={taskTitle}
            depthLevel={depth + m.nestedDepth}
            current={Boolean(agent?.mid === m.row.agent.machine_id && agent.sid === m.row.agent.session_id)}
            online={online}
            freshDone={Boolean(heldDone?.has(`collab:${ownerId}:${m.key}`))}
            now={now}
          />
        </div>
      ))}

      {hasWait && (
        <>
          <div
            data-flip={waitHeadKey}
            data-up={parentUp}
            data-d={depth}
            data-zone={zone}
            data-last={!followed && !hasDone && !waitOpen ? "" : undefined}
            data-elbow-y="10.5"
            data-holds={waitOpen ? undefined : waitingHelpers.map((m) => `collab:${ownerId}:${m.key}`).join(" ")}
            className="ut-u"
          >
            {rails}
            <button
              type="button"
              data-rail-stop
              data-toggle-collab={waitHeadKey}
              aria-expanded={waitOpen}
              onClick={onToggleWait}
              className="ut-collab-head"
            >
              <span data-head-lit aria-hidden />
              <Mark inline calm state="waits" />
              <span data-flip-title className="flex items-center gap-1">
                <span>{t("cockpit.collab_waiting")}</span>
                <span aria-hidden>·</span>
                <RollCount value={waitingHelpers.length} delay={waitOpen ? 0 : HEAD_ANSWER_DELAY_MS} />
              </span>
              <Chevron open={waitOpen} from="down" />
            </button>
          </div>
          {waitOpen && (
            <Sheet flat={flat} name={waitHeadKey} zone={zone}>
              {waitingHelpers.map((m, i) => (
                <div
                  key={m.key}
                  data-flip={`collab:${ownerId}:${m.key}`}
                  data-up={parentUp}
                  data-d={depth}
                  data-zone={zone}
                  data-last={!followed && !hasDone && i === waitingHelpers.length - 1 ? "" : undefined}
                  data-elbow-y="10.5"
                  className="ut-u"
                >
                  {rails}
                  <CollabMemberRow
                    member={m}
                    displayName={nameOf(m)}
                    taskTitle={taskTitle}
                    depthLevel={depth + m.nestedDepth}
                    current={Boolean(agent?.mid === m.row.agent.machine_id && agent.sid === m.row.agent.session_id)}
                    online={online}
                    freshDone={Boolean(heldDone?.has(`collab:${ownerId}:${m.key}`))}
                    now={now}
                  />
                </div>
              ))}
            </Sheet>
          )}
        </>
      )}

      {hasDone && (
        <>
          <div
            data-flip={doneHeadKey}
            data-up={parentUp}
            data-d={depth}
            data-zone={zone}
            data-last={!followed && !doneOpen ? "" : undefined}
            data-elbow-y="10.5"
            data-holds={doneOpen ? undefined : doneHelpers.map((m) => `collab:${ownerId}:${m.key}`).join(" ")}
            className="ut-u"
          >
            {rails}
            <button
              type="button"
              data-rail-stop
              data-toggle-collab={doneHeadKey}
              data-team-ended=""
              aria-expanded={doneOpen}
              onClick={onToggleDone}
              className="ut-collab-head"
            >
              <span data-head-lit aria-hidden />
              <Mark inline calm state="done" />
              <span data-flip-title className="flex items-center gap-1">
                <span>{t("cockpit.collab_done")}</span>
                <span aria-hidden>·</span>
                <RollCount value={doneHelpers.length} delay={doneOpen ? 0 : HEAD_ANSWER_DELAY_MS} />
              </span>
              <Chevron open={doneOpen} from="down" />
            </button>
          </div>
          {doneOpen && (
            <Sheet flat={flat} name={doneHeadKey} zone={zone} ended>
              {doneHelpers.map((m, i) => (
                <div
                  key={m.key}
                  data-flip={`collab:${ownerId}:${m.key}`}
                  data-up={parentUp}
                  data-d={depth}
                  data-zone={zone}
                  data-last={!followed && i === doneHelpers.length - 1 ? "" : undefined}
                  data-elbow-y="10.5"
                  className="ut-u"
                >
                  {rails}
                  <CollabMemberRow
                    member={m}
                    displayName={nameOf(m)}
                    taskTitle={taskTitle}
                    depthLevel={depth + m.nestedDepth}
                    current={Boolean(agent?.mid === m.row.agent.machine_id && agent.sid === m.row.agent.session_id)}
                    online={online}
                    freshDone={false}
                    now={now}
                  />
                </div>
              ))}
            </Sheet>
          )}
        </>
      )}
    </>
  );
}

/** The rows a fold opens, on a sheet of their own, which unrolls with them. */
function Sheet({ flat, name, zone, ended, children }: { flat?: boolean; name: string; zone?: string; ended?: boolean; children: ReactNode }) {
  return flat ? <>{children}</> : <div data-sheet={name} data-task-ended={ended ? "" : undefined} data-zone={zone} className="ut-sheet">{children}</div>;
}
