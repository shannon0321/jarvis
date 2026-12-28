// Presentational rows for the unified single work tree (UnifiedTree.tsx): the Root (Supervisor Agent or Main
// Conversation) with its optional `⋯` menu, and under it one node for every subtask and Agent, whatever brought it there:
// its one state mark on the trunk's axis and its name, and flush under the name what it runs on (static `folder · model ·
// effort`) or what holds it. A branch is drawn only to what a node owns: a topic's own subtasks and a node's collaborating
// sub-agents, at work first, then waiting, then over. What waits and what is over folds behind a dot each at the end of its
// owner's line (FoldDots): no row of the tree is there only to be pressed.
import { Fragment, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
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
import { href, onLinkClick } from "../../lib/router";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import type { TaskReview } from "../../lib/supervision";
import { verdictLine, verdictWords } from "../../lib/supervision-log";
import type { AgentPart, calledIn } from "../../lib/task-tree";
import { timeMs } from "../../lib/times";
import { ownerAgent } from "../../lib/todo-members";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import type { TodoPlace } from "../../lib/todo-place";
import { handedIn, sideConversationRoute, supervisingConversation, supervisionBy } from "../../lib/todo-supervisor";
import type { TodoSupervisionLog } from "../../lib/todo-view-wire";
import type { SessionLookup, Todo } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { byUrgency, dotsOf, memberAgentsList, staticRunsLine, type ClassifiedMember, type DotState, type SubtaskMembers } from "../../lib/unified-tree";
import { agentUpstream, type WaitUpstream } from "../../lib/wait-chain";
import { waitEnd, waitLine } from "../../lib/waits";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { cx, Menu } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { Mark, workMarkLabel } from "../../ui/WorkMark";
import { VerdictMark } from "../todos/VerdictMark";
import { PartsStrip, partWords } from "./BatonLine";
import { DrawnTick } from "./Glide";
import { useLookOf, useMission, useMissionPart } from "./mission-context";
import { HEAD_ANSWER_DELAY_MS, play } from "./motion";
import type { AgentRef } from "./rail-context";
import { isOn } from "./rail-rows";
import { revealNeed } from "./reveal-need";
import { RollCount } from "./RollCount";
import { closedEnd } from "./TaskRow";
import { useWaitTitle, waitTarget } from "./WaitChain";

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
  return JSON.stringify([checks && agentKey(checks.agent), todo.view?.supervising_conversation ?? goal?.conversation,
    verdict?.by, kind, says, link, !says && reading && recorded]);
}

/** Root node of the unified tree: who supervises the task and what they concluded. */
export function TreeRoot({ todo, checks, goal, asks, log, reading, place, now, named, busy, current, runs, lookup, online, fold, onExpandAll, onCollapseAll }: {
  todo: Todo; checks?: AgentPart; goal?: GoalCheck; asks: readonly MissionNeed[]; log?: TodoSupervisionLog; reading: boolean;
  place: TodoPlace; now: number; named: ReturnType<typeof calledIn>; busy: boolean; current: boolean;
  runs?: (string | undefined)[]; lookup: SessionLookup; online: boolean;
  /** What the root holds folded. */
  fold?: Fold;
  onExpandAll?: () => void; onCollapseAll?: () => void;
}) {
  const main = useStore((s) => s.assistant);
  const sup = todo.supervision, going = !todo.done_at, [need] = asks, verdict = need ? undefined : log?.verdict, last = log?.log[0];
  const part = !need && !verdict && sup?.state !== "ready_for_main_closeout" && !handedIn(todo) ? goal?.latest : undefined;
  const of = part && concluded(part.review);
  const kind = need ? "asks_owner" : verdict ? verdict.kind === "escalated" && verdict.by.kind !== "run" ? "asks_owner" : verdict.kind : of?.kind ?? (going && handedIn(todo) ? "handed_in" : "none");
  const supervisor = supervisingConversation(todo, main) ?? goal?.conversation;
  const reviewer = verdict?.by.conversation;
  const closing = sup?.state === "ready_for_main_closeout";
  const conversation = todo.done_at ? reviewer ?? supervisor : supervisor;
  const extra = need ? undefined : closing && checks ? supervisor :
    reviewer && (checks || reviewer.conversation_id !== conversation?.conversation_id) ? reviewer : undefined;
  const extraRoute = sideConversationRoute(extra);
  const extraLabel = extra?.title && t(closing ? "todos.verdict_closeout_conversation" :
    verdict?.kind === "verified" || verdict?.kind === "rework" ? "todos.recorded_by_conversation" : "todos.verdict_from_conversation", { title: extra.title });
  const to = !need && !checks ? sideConversationRoute(conversation) : undefined;
  const onOpen = need ? () => revealNeed(need.key) : checks ? () => openAgentBeside(checks.agent.machine_id, checks.agent.session_id)
    : conversation?.is_main ? showMain : undefined;
  const who = verdict?.by.kind === "hub" ? t("todos.verdict_by_hub") : checks ? t("todos.verdict_by_agent") : supervisionBy(conversation);
  const words = verdict && verdictWords(verdict, named);
  const says = need ? t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: need.ask }) : closing
    ? t(supervisor?.is_main ? "todos.verdict_closeout" : extraLabel ? "todos.verdict_checked" : "todos.verdict_closeout_ready")
    : words ? verdict.kind === "closed" && words.says || verdictLine(verdict, words) : of ? t("todos.verdict_line", { word: of.word, says: part!.title }) : kind === "handed_in" ? t("todos.verdict_handed_in") : undefined;
  const next = timeMs(sup?.next_check_at), again = verdict && last?.kind === "heartbeat" && timeMs(last.at) > timeMs(verdict.at) ? last.at : undefined;
  const looks = going && !need && (checks?.at === "works" ? checks.does || t("todos.verdict_now") : sup?.run_started_at && t("todos.verdict_now"));
  const meta = need ? dots([asker(need), need.at > 0 && t("todos.verdict_asked", { time: clock(need.at) }), asks.length > 1 && t("todos.verdict_questions", { count: asks.length })])
    : dots([who, Boolean(goal?.count) && t("todos.verdict_parts", { count: goal!.count }),
      verdict ? checks && reviewer?.is_main ? t("todos.verdict_main_at", { time: clock(verdict.at) }) : clock(verdict.at) : part && clock(part.review.at),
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
  const attrs = {
    "data-supervisor": checks ? agentKey(checks.agent) : conversation?.is_main ? "main" : conversation?.conversation_id ?? "",
    "data-ask": need ? "" : undefined,
    "data-rail-stop": to || onOpen ? "" : undefined,
    "data-has-menu": hasMenu ? "" : undefined,
    "aria-current": current || undefined,
    className: "ut-root-row",
    title: [says, dots([who, ...runs ?? []])].filter(Boolean).join("\n"),
  };
  const body = (
    <>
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
            <span data-verdict-meta data-flip-title={!says ? "" : undefined} className={cx("min-w-0", to ? "[overflow-wrap:anywhere]" : "truncate")}>{meta}</span>
            {going && !need && place.nudge && <span className="ml-1.5 shrink-0 font-medium text-attention">{t("todos.gate_nudge")}</span>}
          </span>
        </span>
    </>
  );

  return (
    <div className="ut-root-wrap">
      {to ? <a {...attrs} href={href(to)} onClick={(e) => onLinkClick(e, to)}>{body}</a> :
        onOpen ? <button type="button" {...attrs} onClick={onOpen}>{body}</button> : <div {...attrs}>{body}</div>}
      {extraLabel && (extraRoute ? <a href={href(extraRoute)} onClick={(e) => onLinkClick(e, extraRoute)}
        className="touch-hit text-link ml-9 mr-3 inline-block text-label [overflow-wrap:anywhere]">{extraLabel}</a> :
        <span className="ml-9 mr-3 block text-label text-ink-3 [overflow-wrap:anywhere]">{extraLabel}</span>)}
      {fold && <FoldDots {...fold} />}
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
export function TreePartRow({ part, tier, now, agent, lookup, freshDone, hasChildBranch, waits }: {
  part: MissionRow;
  tier: "run" | "wait" | "done";
  now: number;
  agent?: AgentRef;
  lookup: SessionLookup;
  freshDone: boolean;
  hasChildBranch: boolean;
  /** What it waits for from upstream (lib/wait-chain.ts). */
  waits?: readonly WaitUpstream[];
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

  // What it waits for has a line of its own, which leads there, while it waits and where one that ended is why it failed.
  // Its line stays through the 700 ms DrawnTick hold as the worker's does.
  const lastWaits = useRef(waits);
  if (!freshDone) lastWaits.current = waits;
  const upstream = freshDone && tier === "wait" ? lastWaits.current : waits, first = upstream?.[0];
  const leads = first && (tier === "wait" || part.failed && first.kind === "task" && first.broken) ? upstream : undefined;

  // What sits on the right end of the title row
  const endText = freshDone
    ? ""
    : tier === "done" || state === "done" || state === "undone"
      ? closedEnd(part)
      : tier === "wait" && !baton && !leads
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
  const showMeta = (tier !== "done" || freshDone) && (hasOwnerAsk || hasFailed || Boolean(works) || Boolean(waitSubText) || Boolean(leads));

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
      ) : leads ? (
        <WaitRow waits={leads} baton={baton?.has ?? "outside"} nudge={part.place?.nudge} />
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

/** "Waits ● <title>": the words of a wait, by the mark and the name of what is waited for. */
function WaitWords({ item }: { item: WaitUpstream }) {
  const title = useWaitTitle(item);
  return (
    <>
      <span className="shrink-0">{t("cockpit.wait_row")}</span>
      <span role="img" aria-label={workMarkLabel(item.state)} className="inline-flex shrink-0"><Mark state={item.state} inline calm /></span>
      <span className={cx("ck-words ut-trunc-text min-w-0", item.kind === "task" && item.broken ? "line-through" : "text-ink-2")}>{title}</span>
    </>
  );
}

/** A subtask's second line while it waits for another task or Agent: the first of them, and how many more. A mouse is led
 *  to that one, never to whoever waits; under a finger the whole node is the one target, as with every second line. */
function WaitRow({ waits, baton, nudge }: { waits: readonly WaitUpstream[]; baton: string; nudge?: boolean }) {
  const [first] = waits, more = waits.length - 1, title = useWaitTitle(first), { open, lit } = waitTarget(first);
  const words = <><WaitWords item={first} />{more > 0 && <span className="shrink-0 tabular-nums">+{more}</span>}</>;
  const line = { "data-wait-row": "", "data-baton": baton, "data-flip-sub": "", title, className: cx("ut-node-meta", nudge && "text-attention!") };
  return open ? <button type="button" {...line} onClick={open} {...litBy(lit, "rail")}>{words}</button> : <div {...line}>{words}</div>;
}

/** Whom an Agent waits for, on its own second line. */
function AgentWaitedFor({ agent }: { agent: NonNullable<NonNullable<Session["work"]>["agent"]> }) {
  const { tasks, needs, online } = useMission(), lookup = useTodoLookup(), machines = useStore((s) => s.machines);
  return <WaitWords item={agentUpstream(agent, "", { tasks, lookup, machines, needs, online })} />;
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

/** A row's fold: what it holds, by each one's mark, and how to open it. */
interface Fold { foldKey: string; marks: readonly DotState[]; open: boolean; onToggle: () => void }

/** "20 more · Waiting 2 · Done 18": how many rows a fold holds and how they stand, the most urgent first. */
function foldWords(marks: readonly DotState[]): string {
  const counts = new Map<string, number>();
  for (const word of [...marks].sort(byUrgency).map(workMarkLabel)) counts.set(word, (counts.get(word) ?? 0) + 1);
  return dots([t("cockpit.fold_more", { count: marks.length }), ...[...counts].map(([word, count]) => `${word} ${count}`)]);
}

/** The rows an owner holds folded, one dot each at the end of its first line (`dotsOf`: each up to five, past that four and
 *  how many more). A press opens them under it, where the dots give way to an arrow that shuts them, at the same width.
 *  It stands on its owner while it holds nothing too, so that a dot that joins later comes in as the row slips under. */
export function FoldDots({ foldKey, marks, open, onToggle }: Fold) {
  const standing = useRef(false);
  useLayoutEffect(() => { standing.current = true; }, []);
  if (!marks.length) return null;
  const { dots: shown, more } = dotsOf(marks), words = foldWords(marks), nth = new Map<DotState, number>();
  const arrive = (dot: HTMLElement | null) => {
    if (!dot || dot.dataset.drawn) return;
    dot.dataset.drawn = "true";
    if (standing.current) play(dot, [{ opacity: 0, transform: "scale(0.5)" }, { opacity: 1, transform: "scale(1)" }], { duration: 200, delay: HEAD_ANSWER_DELAY_MS, fill: "backwards" });
  };
  return (
    <button type="button" data-rail-stop data-fold-dots={foldKey} aria-expanded={open} aria-label={words} title={words} onClick={onToggle} className="ut-fold-dots touch-hit">
      <span data-head-lit aria-hidden />
      <span aria-hidden className="ut-fold-face">
        <span data-dots="">
          {shown.map((state) => {
            const i = nth.get(state) ?? 0;
            nth.set(state, i + 1);
            return <i key={`${state}:${i}`} data-state={state} ref={arrive} />;
          })}
          {more > 0 && <span data-more="">+<RollCount value={more} delay={open ? 0 : HEAD_ANSWER_DELAY_MS} /></span>}
        </span>
        <span className="ut-fold-up"><Chevron open from="down" /></span>
      </span>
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
  // one that waits for another Agent's answer says whose, ahead of what it runs on, which is in its tip
  const waitsOn = mark === "waits" && ownWait?.kind === "agent" ? session?.work?.agent : undefined;
  const line = waitsOn ? <AgentWaitedFor agent={waitsOn} /> : statusNote;

  return (
    <button
      type="button"
      data-agent-row={member.key}
      data-rail-stop
      aria-current={current ? "true" : undefined}
      onClick={() => openAgentBeside(who.machine_id, who.session_id)}
      title={[tipTitle, waitsOn && part, dots(four), ...placePaths({ cwd: who.cwd ?? "", ...session }), branch, failed && does].filter(Boolean).join("\n")}
      style={{ "--depth": depthLevel } as CSSProperties}
      data-two-line={line ? "" : undefined}
      className="ut-collab-btn"
    >
      <span className="ut-node-head">
        {freshDone ? (
          <span className="ut-node-mark"><span className="ck-mark-cell" data-flip-mark=""><DrawnTick /></span></span>
        ) : (
          <span role="img" aria-label={workMarkLabel(mark)} className="ut-node-mark">
            <Mark state={mark} calm={current || !online || ended} />
          </span>
        )}
        <span className={cx("flex min-w-0 items-center", ended && "text-ink-3")}>
          {nestedDepth >= 1 && <span aria-hidden className="ut-tight-text mr-1 shrink-0 text-ink-3">↳</span>}
          <span data-agent-name data-flip-title className="ck-title ut-trunc-text">{displayName}</span>
        </span>
        {ended && who.released_at && <time dateTime={who.released_at} className="ck-end ut-tight-text">{clock(who.released_at)}</time>}
      </span>
      {line && (
        <span data-flip-sub="" className={cx("ut-node-meta-line", failed && "items-start!")}>
          <BrandSlot session={session} agent={who.agent} />
          <span data-agent-step className={cx("min-w-0 flex-1", waitsOn ? "flex items-center gap-1.5" : failed ? "line-clamp-2 leading-4 text-red" : "ck-words ut-trunc-text")}>{line}</span>
        </span>
      )}
    </button>
  );
}

/** Primary worker row for a single-task unified tree (Axis 1 = 36 px): the same node, its logo beside what it runs on
 *  where that is its name, else on the second line under its name. */
export function SingleWorkerRow({ member, displayName, showName, taskTitle, current, online, now, since, hasCollabs, told }: {
  member: ClassifiedMember;
  displayName: string;
  showName: boolean;
  taskTitle: string;
  current: boolean;
  online: boolean;
  now: number;
  since?: string;
  hasCollabs: boolean;
  /** What it waits for is said above it, by the page's band (WaitChain.tsx). */
  told?: boolean;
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
          mark === "waits" ? !sharedWait && !told && waitLine(ownWait, now)
            : mark === "away" ? (away ? t("sidebar.offline") : stateName("offline"))
            : mark === "done" && !who.released_at && dots([t("cockpit.turn_handed_in"), clock(since)]),
        ]);
  const { branch } = placeOf({ cwd: "", ...session }, "");
  const tipTitle = sameTitle(displayName, called) && !showName ? taskTitle : displayName;
  const markLabel = mark === "done" && !ended ? t("cockpit.turn_handed_in") : workMarkLabel(mark);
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

/** The Agents an owner brought in, as flat sibling units under it inside `<Glide tree>`: those at work as they are; on the sheet of
 *  its fold, while that is open, those that wait, then those that are through, then `after`. */
export function CollabBranchUnits({
  ownerId,
  foldKey,
  taskTitle,
  members,
  parentUp,
  depth,
  zone,
  ancestorRails,
  open,
  after,
  agent,
  online,
  now,
  heldDone,
  followed,
  flat,
}: {
  ownerId: string;
  foldKey: string;
  taskTitle: string;
  members: SubtaskMembers;
  parentUp: string;
  depth: 1 | 2 | 3;
  zone?: string;
  /** CSS left offsets (e.g. ["var(--ut-x0)"]) of outer ancestor trunks continuing past these rows at rest. */
  ancestorRails: readonly string[];
  open: boolean;
  /** Rows that lie behind the same dots and follow them: a task's closed workers. */
  after?: ReactNode;
  agent?: AgentRef;
  online: boolean;
  now: number;
  heldDone?: ReadonlySet<string>;
  /** More of their parent's branch comes after them: none of them ends its trunk. */
  followed?: boolean;
  /** They lie on a sheet already (a topic's, the root's fold): their fold opens without one of its own, since sheets do not nest. */
  flat?: boolean;
}) {
  const all = memberAgentsList(members);
  const names = useTeamNames(all, taskTitle);
  const nameOf = (m: ClassifiedMember) => {
    const idx = all.findIndex((a) => agentKey(a.agent) === m.key);
    return ownTitle(idx >= 0 ? names[idx] : m.row.called);
  };

  const { runningHelpers, waitingHelpers, doneHelpers } = members;
  const folded = open ? [...waitingHelpers, ...doneHelpers] : [];
  const sheet = folded.length > 0 || Boolean(open && after);
  if (!runningHelpers.length && !sheet) return null;

  const rails = ancestorRails.map((left) => (
    <span key={left} aria-hidden className="ut-ancestor-rail" style={{ left } as CSSProperties} />
  ));
  const unit = (m: ClassifiedMember, last: boolean) => (
    <div
      key={m.key}
      data-flip={`collab:${ownerId}:${m.key}`}
      data-up={parentUp}
      data-d={depth}
      data-zone={zone}
      data-last={!followed && last ? "" : undefined}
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
  );

  return (
    <>
      {runningHelpers.map((m, i) => unit(m, !sheet && i === runningHelpers.length - 1))}
      {sheet && (
        <Sheet flat={flat} name={foldKey} zone={zone}>
          {folded.map((m, i) => unit(m, !after && i === folded.length - 1))}
          {after}
        </Sheet>
      )}
    </>
  );
}

/** The rows a fold opens, on a sheet of their own, which unrolls with them. */
function Sheet({ flat, name, zone, children }: { flat?: boolean; name: string; zone?: string; children: ReactNode }) {
  return flat ? <>{children}</> : <div data-sheet={name} data-zone={zone} className="ut-sheet">{children}</div>;
}
