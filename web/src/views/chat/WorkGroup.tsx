// A stretch of an exchange's work: one quiet collapsed line, the same for every agent, opening by hand to its steps on
// one rail (#2602). The tail stretch of a live exchange is the exchange's one live indicator: the spinner in its mark's
// place, what it does in words (the step it is at, on an Agent's page) and that work's clock; a finished one shows the
// mark of what it did first and how long it worked.
import { lazy, memo, type ReactElement, type ReactNode, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { RoomActivity } from "../../lib/room-activity";
import { useSessionLive } from "../../lib/live";
import { openBackgroundPanel } from "../../lib/background-panel";
import { helpersAtWork, helpersWords, type Helpers } from "../../lib/background-work";
import { foldedChildren } from "../../lib/child-sessions";
import { lazyPage } from "../../lib/lazy-page";
import { getSession, useStore } from "../../lib/store";
import { followChildSession } from "../../lib/subagent-link";
import { agentStatus, isNestedSubagentStep, nestedSubagentStatus, subagentCardKey, subagentFor } from "../../lib/tasks";
import type { Item, SessionLive } from "../../lib/types";
import { parseRetryAPIError } from "../../lib/api-errors";
import type { ArtifactFacet } from "../../lib/turn-model-wire";
import { personaCall } from "../../lib/turn-labels";
import { commandCallName, dispatchedTasks, groupHeading, groupSummary, groupOpens, isCommandCall, isSubagentCall, namedCalls, onlyCommand, toolDurationMs, tsMs, workDuration, type Activity, type Todo, type ToolStep, type WorkGroupNode, type WorkLineStyle, type WorkNode } from "../../lib/work-groups";
import { presentWorkStep, type StepPresentation } from "../../lib/work-step";
import type { WorkCallOutcomes } from "../../lib/work-actions";
import type { WorkflowCalls } from "../../lib/workflows";
import type { Step } from "../../lib/timeline-types";
import { Collapse, cx, Spinner, useNow } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { useArrivals } from "../../ui/motion";
import { TaskAnchorLine, useDispatchAnchors, useTaskAnchor } from "../cockpit/TaskAnchor";
import { useChatContext } from "./chat-context";
import { openExpanded, openFoldRange, useWorkOpen } from "./expanded";
import type { ExpandFold } from "./fold-expansion";
import { useReveal, useRevealTarget } from "./search-reveal";
import { useFoldLoader } from "./use-fold-loader";
import { TranscriptWindow } from "./transcript-window";
import { nodeItemIds } from "../../lib/chat-search";
import { useTerminalWait } from "../../lib/interactive-terminals";
import { ACTIVITY_ICON, ActionRow, rowWords, useTargetTitle } from "./ActionRow";
import { OrphanToolResult } from "./OrphanToolResult";
import { PlanCard } from "./PlanCard";
import { ThinkingRow } from "./ThinkingRow";
import { Answer } from "./Answer";
import { NoticeRow, Thumb } from "./Steps";
import { LiveThinking as LiveThinkingLine } from "./ThinkingCard";
import { formatNumber, t } from "../../i18n";

// Subagent cards sit inside the folded work (super rule 2), drawn only once a reader opens it: off the first screen.
const SubagentCard = lazy(() => import("./SubagentCard").then((m) => ({ default: m.SubagentCard })));
// A child session's card (#5120) the same way: drawn only once the work summary it sits in is opened.
const ChildSessionCard = lazy(() => import("./ChildSessionCard").then((m) => ({ default: m.ChildSessionCard })));
// A Codex visualization fragment (#10321) the same way: its runtime is a lazy chunk off the first screen.
const VisualizationCard = lazy(() => import("./VisualizationCard"));
const WorkOperationRow = lazyPage(() => import("./WorkOperationRow").then((m) => m.WorkOperationRow));
const WorkflowCallCard = lazyPage(() => import("./WorkflowCard").then((m) => m.WorkflowCallCard));

function ArtifactSummary({ artifact }: { artifact: ArtifactFacet }) {
  return (
    <div data-artifact-card={artifact.kind} className="flex min-w-0 items-center gap-2 px-2 py-1 text-[13px] text-tool-ink">
      <Icon name="file" size={14} />
      <span className="min-w-0 truncate" title={artifact.path}>{artifact.title || artifact.path || artifact.id}</span>
    </div>
  );
}

/** The header's mark (a spinner while live, then the mark of what it did first), the width of the rows' own marks
 *  (ActionRow). */
const STATE_SLOT = "inline-flex h-[18px] w-4 shrink-0 items-center justify-center";

/** The mark a stretch leads with: what it did first (a search for reading, a terminal for commands), as Codex does. */
const LEAD_ICON: Record<Activity | "schedule" | "warning", IconName> = { ...ACTIVITY_ICON, schedule: "clock", warning: "warning" };
/** A finished header's words and mark brighten with the row on hover, as its chevron does. */
const FADE_IN_HOVER = "transition-colors duration-150 ease-(--ease-out-strong) group-hover:text-ink motion-reduce:transition-none";
/** The header's clock, live or finished: digits of one width, so it does not jitter as it counts. */
const CLOCK = "shrink-0 font-mono text-label text-tool-ink tabular-nums";
/** The header's words at the chat's secondary size: one line, cut at its end. */
const WORDS = "min-w-0 text-[length:var(--chat-secondary)]";
export const HEADING = `${WORDS} truncate`;
/** The header's line: its mark and words on the left, its clock on the right. */
export const HEAD_LINE = "flex min-w-0 items-center gap-2";
/** Room for its focus ring beside the mark and the clock, which its margin leaves where they are. */
export const HEAD_ROOM = "-mx-1.5 w-[calc(100%+12px)] px-1.5 py-1";
/** On a touch screen the header is 40 tall, its margin taking back what it adds, so nothing around it moves. */
export const HEAD_TOUCH = "[@media(pointer:coarse)]:-my-[7.5px] [@media(pointer:coarse)]:min-h-10";

type LocalWorkClock = { localAt: number; serverAt: number | null };

export function localWorkStart(clock: LocalWorkClock, since?: number): number {
  const offset = since === undefined || clock.serverAt === null ? 0 : Math.max(0, since - clock.serverAt);
  return clock.localAt + offset;
}

export interface WorkProps {
  room?: RoomActivity & { name?: string; privacy: string; thinking: string };
  localClock?: LocalWorkClock;
  mid: string;
  sid: string;
  /** Keys the reader's open / closed state (expanded.ts) to this chat. */
  scope: string;
  expandFold: ExpandFold;
  /** The Workflow calls whose run the hub lists (#3434): those draw the run's card. */
  workflowCalls?: WorkflowCalls;
  /** Inside an open stretch. */
  nested?: boolean;
  /** The task that stretch's line names: the rows in it do not say the name again. */
  about?: string;
  foldPaused?: boolean;
  /** The exchange these steps are of (its segment's id): what of it the reader opened is kept under it. */
  segment?: string;
  /** Show every tool's original input/result in place in an opened supervision trace. */
  trace?: boolean;
  /** The exchange these steps are of is still running. */
  turnLive?: boolean;
  agentPlan?: { id: string; todos: Todo[] };
  /** What became of the exchange's agent_send and task_plan calls (reconcileDispatchSteps over all its steps): a failure
   *  a later call of the turn healed is drawn muted and left out of the headings' counts. */
  calls?: WorkCallOutcomes;
  /** When the exchange began: the helpers line counts what of it finished. */
  turnStart?: string;
  /** The exchange's failed subagent calls (failedSubagentSteps). */
  failedAgents?: string[];
}

/** What a stretch is about, where something started it that has a name (a task that came in to be supervised,
 *  SupervisionReportCard): its line says that instead of the kinds of work, and it opens to what was said before the steps. */
export interface WorkHead {
  name: string;
  /** What came in and why, before the name and quieter than it, as the line of a task handed out has its verb. */
  label: string;
  /** Where its spinner was, once it is over. */
  mark: ReactNode;
  /** What the mark does not say, after the name. */
  word?: string;
  said?: ReactNode;
  /** The task it names, and what a line that has nothing to open does. */
  task?: string;
  onGo?: () => void;
}

/** Between the name and what is being done about it. */
const AFTER_NAME = "\u00a0· ";

function foldsOf(g: WorkGroupNode): Item[] {
  return g.children.flatMap((c) => (c.kind === "group" ? foldsOf(c) : c.step.kind === "fold" ? [c.step.item] : []));
}

/** The screen's status line while this exchange is live (contract §3): a thinking line at the live group's end. Read
 *  here, not handed down: it changes about once a second while the agent works, and only this line shows it (#5417). */
function useThinkingNow(mid: string, sid: string) {
  const status = useSessionLive(mid, sid);
  return status?.thinking ? <LiveThinkingLine /> : null;
}

function LiveThinking({ mid, sid }: { mid: string; sid: string }) {
  return useThinkingNow(mid, sid);
}

/** The helpers at work, as a live line says them. Read from the store, not the chat's context: the list handed down is
 *  kept while only their time stamps move (stableSubagents), and those say whether they are quiet. */
export function useHelpers(mid: string, sid: string, turnStart: string | undefined, on: boolean) {
  const session = useStore(() => (on ? getSession(mid, sid) : undefined));
  const children = useStore((s) => (on ? foldedChildren(s.sessions[mid] ?? [], mid, sid) : undefined));
  const helpers = useMemo(() => helpersAtWork(session, turnStart, children), [session, turnStart, children]);
  const online = useStore((s) => s.conn === "online");
  const now = useNow(1000, online && helpers?.movedAt !== undefined);
  // out of reach nothing new can arrive, so silence says nothing of them
  return helpers && { helpers, ...helpersWords(helpers, online ? now : undefined) };
}

/** What a live line says while the model's service is asked once more, in the owner's words: what the service wrote is not
 *  for them. */
function retryWords(live: SessionLive | null): string | undefined {
  const { retry_error: error, retry_attempt: attempt = 0, retry_max: max = 0 } = live ?? {};
  return error && attempt > 0 && max > 0 ? t("chat-runningstatusbar.retrying", { attempt: formatNumber(attempt), max: formatNumber(max), reason: parseRetryAPIError(error)?.reason ?? t("lib-api-errors.failed") }) : undefined;
}

/** A live line's words. The status is read here and not in the line, which it would draw again every second. */
function LiveWords({ mid, sid, after, words }: { mid: string; sid: string; after?: string; words: string }) {
  const said = retryWords(useSessionLive(mid, sid)) ?? words;
  return said && <>{after}{said}</>;
}

/** An Agent's line names a call once it has run for this long. */
const NAMED_AFTER_MS = 1000;
/** The least time a live line says one thing. */
const STANDS_MS = 2000;

/** The call a live line is about: in Main the latest, whatever became of it; on an Agent's page the one that is running,
 *  once it has lasted. Without one the line says the kind of work it is at. */
function useCallNow(calls: ToolStep[], main: boolean): ToolStep | undefined {
  const running = main ? undefined : calls.findLast((call) => !call.result);
  const id = running?.id;
  const [lasted, setLasted] = useState(() => Date.now() - (tsMs(running?.use.ts) ?? Infinity) >= NAMED_AFTER_MS ? id : undefined);
  useEffect(() => {
    if (!id) return;
    const timer = setTimeout(() => setLasted(id), NAMED_AFTER_MS);
    return () => clearTimeout(timer);
  }, [id]);
  return main ? calls.at(-1) : lasted === id ? running : undefined;
}

/** What a live line says, the call it names or its words, each for STANDS_MS at least and then whatever it is by then: it
 *  does not flash by, and is never further behind the work. */
function useStanding(id: string | undefined, words: string): { id?: string; words: string } {
  const [said, setSaid] = useState(() => ({ id, words, at: Date.now() }));
  const same = said.id === id && (id !== undefined || said.words === words);
  useEffect(() => {
    if (same) return;
    // where nothing is said yet nothing has to stand
    const timer = setTimeout(() => setSaid({ id, words, at: Date.now() }), said.id || said.words ? said.at + STANDS_MS - Date.now() : 0);
    return () => clearTimeout(timer);
  }, [same, id, words, said]);
  return said;
}

/** What a finished line would say of one call alone. */
const kindOf = (step: ToolStep) => groupHeading({ kind: "group", id: step.id, children: [{ kind: "step", step }], live: false });

/** A step in the words of its row, a command by its name. Main names no command, file or outside tool (DESIGN_SYSTEM 5.6):
 *  there, as for a call with a card of its own, it is what the finished line would say of that step alone. */
function stepWords(step: ToolStep, title: string | undefined, lineStyle: WorkLineStyle | undefined): string {
  const main = lineStyle === "assistant", command = isCommandCall(step.use);
  const own = personaCall(step.use)?.tool;
  const row = !command && presentWorkStep(step, {}).kind === "action" && (!main || own && own.did !== "run");
  return row ? rowWords(step, title) : (command && !main && commandCallName(step.use)) || kindOf(step);
}

/** A live stretch is about its subagents while it holds a call that launched one and waits on no other call. */
function ofSubagents(g: WorkGroupNode): boolean {
  const steps = g.children.flatMap((c) => (c.kind === "step" ? [c.step] : []));
  return steps.some(isSubagentCall) && steps.every((s) => s.kind !== "tool" || Boolean(s.result) || isSubagentCall(s));
}

export const WorkGroup = memo(function WorkGroup({ g, p, head }: { g: WorkGroupNode; p: WorkProps; head?: WorkHead }) {
  const { room } = p;
  const turnLive = (p.turnLive ?? g.live) && !p.nested;
  const key = `${p.scope}${g.id}`;
  // The spinner may move on to prose or later tools before the exchange finishes.
  // One that opens to somebody's words stays as the reader left it: they may be reading.
  const [opened, setOpen] = useWorkOpen(p.scope, g, turnLive && !head, p.nested);
  // in the assistant's chat a stretch names the tasks it handed out: a single one in the line itself, whose card stands
  // among the steps, several on lines of their own
  const { lineStyle } = useChatContext();
  const tasks = useMemo(() => (lineStyle === "assistant" && !room && !p.nested ? dispatchedTasks(g, p.calls?.healedIds) : []), [lineStyle, room, p.nested, g, p.calls]);
  const handed = useDispatchAnchors(tasks);
  const anchors = head ? [] : handed;
  const primary = handed.length === 1 ? handed[0] : undefined;
  // a line with a name of its own stands for that task, and lights up for those it handed out as well
  const anchor = useTaskAnchor(head?.task ?? primary?.id, head?.label ?? primary?.verb ?? t("cockpit.anchor_dispatch"), p.turnStart,
    head ? tasks.map(({ id }) => id) : primary?.linked);
  const { heading: summary, handedOut, calls: counted, lead, outcomes, unresolvedFailures } = useMemo(() => groupSummary(g, p.calls, p.failedAgents, !head && tasks.length > 1), [g, p.calls, p.failedAgents, tasks.length, head]);
  const children = useMemo(() => {
    // handed out in several, each task has a line of its own over these steps; a call that is not settled still says how it stands
    const named = new Set(anchors.length > 1 ? tasks.flatMap(({ step }) => step ?? []) : []);
    return named.size ? g.children.filter((child) => child.kind !== "step" || !named.has(child.step.id)) : g.children;
  }, [g.children, tasks, anchors.length]);
  const atWork = useHelpers(p.mid, p.sid, p.turnStart, g.live && ofSubagents(g));
  const taskHeading = primary?.name && (primary.linked || primary.verb === t("cockpit.anchor_added")) ? `${primary.verb} · ${primary.name}` : undefined;
  // while it is at work the line names the call it is about, on an Agent's page with that call's own time while it runs
  const main = lineStyle === "assistant";
  const only = useMemo(() => g.live || main || head ? undefined : onlyCommand(g), [g, main, head]);
  // after a name of its own: what went wrong, else the tasks it handed out, else nothing
  const done = head && lead !== "warning" ? taskHeading ?? handedOut ?? "" : taskHeading ?? only?.words ?? summary;
  const calls = useMemo(() => g.live && !room ? namedCalls(g) : [], [g, room]);
  const now = useCallNow(calls, main), latest = main || head ? undefined : calls.at(-1);
  const said = useStanding(now?.id, room ? (g.live ? room.label : "") : latest ? kindOf(latest) : done);
  const named = calls.find((call) => call.id === said.id);
  const target = useTargetTitle(named?.use, head?.task);
  const heading = atWork?.text ?? (named ? stepWords(named, target, lineStyle) : g.live && !said.id ? said.words : done);
  // words and clock are one thing: the call an Agent's line names has its own time beside it, which stands once the call has
  // ended. Beside a name of its own it is that work's
  const own = atWork || main || head ? undefined : named;
  const since = (own && tsMs(own.use.ts)) ?? g.startedAt;
  const took = only ? only.ms : g.ms;
  // the row says what kinds of work it did; its hover title adds how many calls ran, unless the row already says it
  const says = head ? [head.label, head.name, head.word, summary].filter(Boolean).join(" · ") : heading;
  const title = counted && !says.includes(counted) ? `${says} · ${counted}` : says;
  const opens = Boolean(head?.said) || groupOpens(g) && children.length > 0;
  const press = opens || head?.onGo;
  const open = opened && opens;
  const trigger = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    const button = trigger.current;
    if (!open && button?.parentElement?.contains(document.activeElement)) button.focus({ preventScroll: true });
  }, [open]);
  const toggle = () => {
    const next = !open;
    setOpen(next);
    if (next) for (const f of foldsOf(g)) if (f.fold) openFoldRange(p.scope, f.seq, f.fold.through_seq);
  };
  // a search hit inside it (search-reveal.ts): it opens, its window draws the hit's row to land on, and "Back to where
  // you were" closes it again
  const ids = useMemo(() => nodeItemIds(g.children), [g.children]);
  useReveal(p.scope, ids, () => {
    if (open || !opens) return;
    toggle();
    return () => setOpen(false);
  });
  // an open group's folded steps are fetched: opened just now, or remembered open when the chat comes back (#1996: it
  // stayed at "Loading N steps" then); once in, the folds are gone and this has nothing left to do.
  const folds = useMemo(() => (open && !p.nested ? foldsOf(g) : []), [open, p.nested, g]);
  const { loading, status: foldStatus, retry: loadFolds } = useFoldLoader(folds, p.expandFold);
  const foldPaused = p.foldPaused || (foldStatus !== null && !loading);
  const inside = useMemo(() => ({ ...p, nested: true, about: head?.task, foldPaused, calls: outcomes }), [p, head?.task, foldPaused, outcomes]);
  // one line and one control: it opens the steps, where the task it handed out and the subagents have cards of their own
  const duration = g.live ? (since !== undefined || p.localClock) && <WorkElapsed key={own?.id} since={since} localSince={p.localClock && localWorkStart(p.localClock, since)} took={own?.result && (toolDurationMs(own) ?? undefined)} />
    : took !== undefined && <span data-work-duration className={CLOCK}>{workDuration(took)}</span>;
  const header = room ? (
    <button ref={trigger} type="button" data-activity-trigger aria-expanded={open} onClick={toggle}
      className="group flex min-h-11 max-w-full min-w-0 cursor-pointer items-center gap-1.5 self-end rounded-control text-tool-ink hover:text-ink">
      <Icon name="lock" size={12} className="shrink-0" />
      <span className="sr-only">{room.privacy}</span>
      {room.name && <span aria-hidden className={cx(HEADING, "shrink-[9999]")}>{room.name} ·</span>}
      {room.attention === "failed" ? <Icon name="warning" size={13} className="shrink-0 text-red" />
        : room.attention === "waiting" ? <Icon name="clock" size={13} className="shrink-0" />
        : !room.attention && (g.live || loading) && <LiveMark />}
      <span data-work-heading className={cx(HEADING, "whitespace-nowrap", room.attention === "failed" && "text-red")}>
        {g.live && !room.attention && said.words ? said.words : room.label}
      </span>
      {duration && <span aria-live="off" className={cx("shrink-0 whitespace-nowrap", g.live && "min-w-14 text-center")}>{duration}</span>}
      <Chevron open={open} from="down" size={13} />
    </button>
  ) : (
    <button
      type="button"
      {...anchor}
      onClick={opens ? toggle : head?.onGo}
      disabled={!press}
      aria-expanded={opens ? open : undefined}
      title={title}
      // its state and words on the left, its clock on the right. On a touch screen 40 tall, the margin taking back what
      // it adds, so nothing around it moves
      className={cx(
        "group", HEAD_LINE, "rounded-[8px] text-left select-none", HEAD_TOUCH,
        p.nested ? "w-full px-3.5 py-2 focus-ring-inset" : HEAD_ROOM,
        // the light with its ring is for a task pointed at on the rail; under the pointer the line itself takes no more than a tint
        (head || primary) && "enabled:hover:bg-(--rail-tint)! enabled:hover:shadow-none! focus-visible:bg-transparent! focus-visible:shadow-none!",
        press
          ? "cursor-pointer text-tool-ink transition-colors duration-150 ease-(--ease-out-strong) hover:text-ink motion-reduce:transition-none"
          : "cursor-default text-tool-ink",
      )}
    >
      <span aria-hidden data-work-state={g.live ? "live" : "done"} data-work-lead={lead} className={STATE_SLOT}>
        {g.live ? <LiveMark quiet={atWork?.quiet} /> : head && lead !== "warning" ? head.mark : <Icon name={lead ? LEAD_ICON[lead] : "sparkles"} size={14} className={cx(lead === "warning" ? "text-red" : "text-tool-ink", opens && lead !== "warning" && FADE_IN_HOVER)} />}
      </span>
      {/* a screen reader is told that it is still going: the spinner says it to the eye */}
      {g.live && <span className="sr-only">{t("lib-work-groups.in_progress")}</span>}
      {head && <span data-work-label className="shrink-0 text-[length:var(--chat-secondary)] whitespace-nowrap">{head.label}</span>}
      {/* one line: where it is cut, what it is doing gives way before the name does, and what came in never */}
      <span className="flex min-w-0">
        {head && <span data-work-name className={cx(HEADING, "text-ink-2", press && FADE_IN_HOVER)}>{head.name}</span>}
        <span data-work-heading className={cx(HEADING, head && "shrink-[9999]")}>
          {g.live ? <LiveWords mid={p.mid} sid={p.sid} after={head && AFTER_NAME} words={heading} />
            : <span className={cx(unresolvedFailures > 0 ? "text-ink" : "text-tool-ink", press && FADE_IN_HOVER)}>{head && heading && AFTER_NAME}{heading}</span>}
        </span>
      </span>
      {head?.word && !g.live && <span data-work-word className="shrink-0 text-label whitespace-nowrap text-tool-ink">{head.word}</span>}
      {/* the chevron right after the words, as Codex's: down to open, up to close */}
      {!opens && press && <Icon name="chevronRight" size={13} className="shrink-0 text-tool-ink/80" />}
      {opens && <Chevron open={open} from="down" size={13} className="text-tool-ink/80 group-hover:text-ink" />}
      <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-1">
        {loading && <Spinner size={11} className="text-tool-ink" />}
        {duration}
      </span>
    </button>
  );
  return (
    <div className="flex w-full min-w-0 flex-col" data-work-group={g.live ? "live" : "done"} data-group-id={g.id} data-work-unresolved-failure={unresolvedFailures > 0 ? String(unresolvedFailures) : undefined}>
      {header}
      {anchors.length > 1 && <div className="-mx-2 mt-0.5">{anchors.map((item) => <TaskAnchorLine key={item.linked?.[0] ?? item.id} {...item} at={p.turnStart} />)}</div>}
      {open && foldStatus && !loading && (
        <div className="mt-1 flex items-center gap-2 pl-0.5 text-[12px] text-ink-3" role="status">
          {foldStatus === "more" ? t("chat-workgroup.more_steps") : t("chat-workgroup.load_failed")}
          <button type="button" onClick={loadFolds} className="touch-hit rounded-control px-1.5 py-0.5 font-medium whitespace-nowrap text-accent-ink transition-colors duration-150 hover:text-ink">{foldStatus === "more" ? t("chat-workgroup.load_more") : t("chat-workgroup.retry")}</button>
        </div>
      )}
      <Collapse open={open} lazy>
        {/* the steps hang from one rail under the stretch's mark, each a line of its own, with no box around them */}
        <div
          className={cx("flex min-w-0 flex-col border-l border-tool-rail", room ? "pr-3 pl-[11px]" : p.nested ? "ml-2 pl-2" : "mt-1 ml-[7.5px] pl-2.5")}
          data-work-detail
        >
          {head?.said && <div className="px-1.5 pt-1 pb-2">{head.said}</div>}
          {/* a call without its result spins while the exchange runs, in a finished stretch too (it may still be going) */}
          <WorkNodes scope={key} nodes={children} p={inside} live={p.turnLive ?? g.live} />
          {g.live && !room && <LiveThinking mid={p.mid} sid={p.sid} />}
        </div>
      </Collapse>
    </div>
  );
});

/** A live line's mark. It turns while something may still come: not where nothing was heard for a while (`quiet`), nor, as the clock
 *  beside it, with the hub out of reach. What `waits` has the clock of every wait. */
function LiveMark({ quiet, waits }: { quiet?: boolean; waits?: boolean }) {
  const online = useStore((s) => s.conn === "online");
  return waits ? <Icon name="clock" size={13} className="text-status-waiting" /> : <Spinner size={13} className="text-status-working" still={quiet || !online} />;
}

/** A live line of the stream that is no stretch of steps (WorkPending, the context's compaction), drawn as a live
 *  stretch's header: the same line with its spinner, words and clock in the same places, so whatever takes its place
 *  takes it without anything moving. Without `words` it says that it is in progress. The clock counts from `since`. A
 *  control only with `onOpen`, where the words name something to open. `whole`: they say who has the work, and wrap
 *  where a phone has no room for them on one line. */
export function LiveWorkLine({ words, preview, since, localSince, quiet, waits, whole, onOpen }: { words?: string; preview?: string; since?: number; localSince?: number; quiet?: boolean; waits?: boolean; whole?: boolean; onOpen?: () => void }) {
  const Line = onOpen ? "button" : "div";
  return (
    <Line type={onOpen ? "button" : undefined} onClick={onOpen} className={cx(HEAD_LINE, HEAD_TOUCH, HEAD_ROOM, "text-tool-ink", onOpen && "cursor-pointer rounded-[8px] text-left hover:text-ink")}>
      <span aria-hidden data-work-state="live" className={STATE_SLOT}>
        <LiveMark quiet={quiet} waits={waits} />
      </span>
      <span className={whole ? WORDS : HEADING} title={preview ?? (onOpen ? words : undefined)} data-turn-phase-label>
        {preview ? <><span className="sr-only">{words}</span>{preview}</> : words ?? t("lib-work-groups.in_progress")}
      </span>
      {onOpen && <Icon name="chevronRight" size={13} className="shrink-0 text-tool-ink/80" />}
      <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-1">{(since !== undefined || localSince !== undefined) && <WorkElapsed since={since} localSince={localSince} />}</span>
    </Line>
  );
}

/** A live exchange with nothing of it live to show: its first step is on its way (the message just went), or its words
 *  just landed and its next stretch has not begun. The spinner alone, where that stretch's spinner will be, and the
 *  clock of the current run of work, where its clock will be: the stretch comes in its place. `responding` has no words
 *  of its own: the arriving words say it. */
export function turnPhaseWords(phase: string | undefined): string | undefined {
  switch (phase) {
    case "starting": return t("chat-workgroup.starting_cli");
    case "submitting": return t("chat-segmentview.sending");
    case "thinking": return t("chat-workgroup.model_thinking");
    case "executing": return t("chat-workgroup.executing_tools");
  }
}

export function useTurnPhase(mid: string, sid: string) {
  return useStore(() => {
    const session = getSession(mid, sid);
    return session?.facets?.turn_phase ?? (session?.facets?.start_phase === "first_turn_sent" ? "submitting" : session?.starting ? "starting" : undefined);
  });
}

export function WorkPending({ mid, sid, since, localSince, applied, turnStart }: { mid: string; sid: string; since?: number; localSince?: number; applied?: boolean; turnStart?: string }) {
  const phase = useTurnPhase(mid, sid);
  const nativeLine = useSessionLive(mid, sid);
  const preview = useStore(() => getSession(mid, sid)?.facets?.turn_thinking_preview);
  // a message still on its way in says that; otherwise helpers at work are the news
  const sending = phase === "starting" || phase === "submitting";
  const atWork = useHelpers(mid, sid, turnStart, !sending);
  const open = useOpenHelpers(mid, sid, atWork?.helpers);
  const { handedOn } = useChatContext();
  const terminalWaits = Boolean(useTerminalWait(mid, sid));
  const words = retryWords(nativeLine) ?? atWork?.text ?? (applied && phase === "submitting" ? t("chat-segmentview.processing")
    : turnPhaseWords(phase ?? (nativeLine?.thinking ? "thinking" : undefined)));
  if (terminalWaits || handedOn && !words) return null; // that line says more than that something is in progress
  return (
    <div className="flex w-full min-w-0 flex-col" data-work-group="live" data-work-pending>
      <LiveWorkLine words={words} preview={!atWork && phase === "thinking" ? preview : undefined} since={since} localSince={localSince} quiet={atWork?.quiet} onOpen={open} />
    </div>
  );
}

/** Where a helpers line leads: Model B child session jumps directly to its ChildSessionCard;
 *  otherwise the Background tasks panel where it lists them, else the named Model A call card in the chat. */
export function useOpenHelpers(mid: string, sid: string, helpers: Helpers | undefined): (() => void) | undefined {
  const { scope, jumpToCall, embedded } = useChatContext();
  if (!helpers) return;
  if (helpers.childSessionId) return () => { followChildSession(mid, helpers.childSessionId!, sid); };
  if (helpers.listed && !embedded) return () => openBackgroundPanel(mid, sid);
  const call = helpers.call;
  if (!call || !jumpToCall) return;
  return () => {
    openExpanded([subagentCardKey(scope, call)]);
    jumpToCall(call);
  };
}

type WorkRow = WorkGroupNode | { kind: "step"; step: Step; presentation: StepPresentation };

function workRow(node: WorkNode, p: WorkProps): WorkRow {
  return node.kind === "group" ? node : { ...node, presentation: p.room?.steps.get(node.step.id) ?? presentWorkStep(node.step, p) };
}

const workId = (row: WorkRow) => row.kind === "group" ? row.id : row.step.id;
const isProcessRow = (row: WorkRow) => row.kind === "step" &&
  row.presentation.kind === "work_operation";
const workHeight = (row: WorkRow) => isProcessRow(row) ? 74 : row.kind === "step" && row.step.kind === "tool" ? 35 : 40;

function railSpacing(row: WorkRow, next: WorkRow | undefined): string | undefined {
  if (!next) return;
  return isProcessRow(row) || isProcessRow(next) ? "pb-1.5" : "pb-1";
}

/** The steps of an open group in a chat, windowed once there are many of them. `scope`: the group's key. */
function WorkNodes({ scope, nodes, p, live }: { scope: string; nodes: WorkNode[]; p: WorkProps; live: boolean }) {
  const rows = useMemo(() => nodes.map((node) => workRow(node, p)), [nodes, p]);
  const item = useRevealTarget(p.scope);
  const target = useMemo(() => item ? rows.find((row) => nodeItemIds([row]).includes(item)) : undefined, [item, rows]);
  // a step that joins an open stretch arrives; those that come with it are brought by its fold
  const fresh = useArrivals(rows.map(workId));
  return <TranscriptWindow
    scope={scope}
    rows={rows}
    idOf={workId}
    estimate={workHeight}
    kind="work"
    gap={0}
    target={target && workId(target)}
    draw={(row, index, windowed) => <WorkStep row={row} spacing={railSpacing(row, rows[index + 1])} p={p} live={live} arrives={!windowed && fresh.has(workId(row))} />}
  />;
}

/** Each rail row owns the space after it, including when rows are virtualized. */
function WorkStep({ row, spacing, p, live, arrives }: { row: WorkRow; spacing?: string; p: WorkProps; live?: boolean; arrives?: boolean }) {
  return (
    <div className={cx("min-w-0", spacing, arrives && "motion-arrive")}>
      {row.kind === "group" ? <WorkGroup g={row} p={p} /> : <StepBody presentation={row.presentation} p={p} live={live} rail />}
    </div>
  );
}

/** A standalone step keeps its props stable while the rest of the exchange streams. */
export const StepView = memo(function StepView({ step, p, live }: { step: Step; p: WorkProps; live?: boolean }) {
  return <StepBody presentation={presentWorkStep(step, p)} p={p} live={live} />;
});

function StepBody({ presentation, p, live, rail }: { presentation: StepPresentation; p: WorkProps; live?: boolean; rail?: boolean }): ReactElement | null {
  switch (presentation.kind) {
    case "agent_plan":
      return <PlanCard id={presentation.plan.id} todos={presentation.plan.todos} live={p.turnLive} />;
    case "child_session":
      return <Suspense fallback={null}><ChildSessionCard mid={p.mid} sid={presentation.sid} scope={p.scope} prompt={presentation.prompt} /></Suspense>;
    case "work_operation":
      return <Suspense fallback={null}><WorkOperationRow operation={presentation.operation} receipt={p.room?.receipts.get(presentation.stepId)} mid={p.mid} healed={p.calls?.healedIds.has(presentation.stepId)} /></Suspense>;
    case "action": {
      const { step } = presentation;
      return <ActionRow step={step} conceal={Boolean(p.room)} running={live && !step.result} mid={p.mid} sid={p.sid} trace={p.trace} inlineEdit={!p.trace || rail} about={p.about} />;
    }
    case "tool_result":
      return <OrphanToolResult item={presentation.item} mid={p.mid} sid={p.sid} scope={p.scope} />;
    case "artifact": {
      const { step, artifact } = presentation;
      return (
        <>
          <ArtifactSummary artifact={artifact} />
          {step.use.facets?.tool?.locations?.length ? <ActionRow step={step} mid={p.mid} sid={p.sid} inlineEdit /> : null}
        </>
      );
    }
    case "subagent":
      return <SubagentStep step={presentation.step} p={p} />;
    case "workflow":
      return <Suspense fallback={null}><WorkflowCallCard step={presentation.step} mid={p.mid} sid={p.sid} scope={p.scope} /></Suspense>;
    case "thinking":
      return <ThinkingRow item={presentation.item} scope={p.scope} summaryLabel={p.room?.thinking} />;
    case "text":
      return <Answer item={presentation.item} mid={p.mid} sid={p.sid} />;
    case "notice":
      return <NoticeRow item={presentation.item} mid={p.mid} sid={p.sid} />;
    case "image":
      return (
        <div className="py-1">
          <Thumb item={presentation.item} mid={p.mid} sid={p.sid} />
        </div>
      );
    case "visualization":
      return (
        <div className="py-1">
          <Suspense fallback={null}><VisualizationCard item={presentation.item} mid={p.mid} sid={p.sid} /></Suspense>
        </div>
      );
    case "fold":
      if (p.foldPaused) return null;
      return (
        <div className="flex h-7 items-center gap-2 px-2 text-[13px] text-tool-ink">
          <Spinner size={11} /> {t("chat-workgroup.loading_steps", { count: presentation.item.fold?.items ?? 0 })}
        </div>
      );
  }
}

/** Reads how its subagent is going itself. Handed down, a push about any subagent drew every stretch of work again. */
function SubagentStep({ step, p }: { step: ToolStep; p: WorkProps }) {
  const { subagents, tasks } = useChatContext();
  const meta = subagentFor(subagents, step);
  const notes = step.use.tool_use_id ? tasks.notes.get(step.use.tool_use_id) : undefined;
  const status = isNestedSubagentStep(step) ? nestedSubagentStatus(meta)
    : agentStatus(step.result, meta, Boolean(p.turnLive), notes, step.child?.event === "started");
  return <Suspense fallback={null}><SubagentCard step={step} status={status} mid={p.mid} sid={p.sid} scope={p.scope} /></Suspense>;
}

/** A live group's clock. Its own leaf redraws while the rest of the work summary stays still. `took`: what it counts has
 *  ended after this long, and it stands there. */
export function WorkElapsed({ since, localSince, took }: { since?: number; localSince?: number; took?: number }) {
  const online = useStore((s) => s.conn === "online");
  const [now, setNow] = useState(() => ({ wall: Date.now(), local: performance.now() }));
  useEffect(() => {
    if (!online) return;
    const timer = window.setInterval(() => setNow({ wall: Date.now(), local: performance.now() }), 500);
    return () => window.clearInterval(timer);
  }, [online]);
  const elapsed = took ?? (localSince === undefined ? now.wall - (since ?? now.wall) : now.local - localSince);
  return <span data-work-elapsed className={CLOCK}>{workDuration(Math.floor(Math.max(0, elapsed) / 1000) * 1000, { minimumSeconds: 0 })}</span>;
}
