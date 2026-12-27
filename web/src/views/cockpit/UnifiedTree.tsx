// One Single Unified Tree for BOTH parent goals (`UnifiedGoalTree`) and single tasks (`UnifiedSingleTree`):
// - Unique Root: dedicated Supervisor Agent when assigned, else Main Conversation (`主对话`) acting as supervisor.
// - Strict 3-tier gravity ordering applied recursively to tasks AND collaborating sub-agents:
//   Top (Running, pinned on flat --rail-tint ground) -> Lower (Waiting) -> Most Bottom (Completed, green check).
// - Every row is a task or an Agent. What waits and what is over folds behind a dot each at the end of its owner's line
//   (`FoldDots`) and opens where it hangs; a topic, a fold itself, lists all of its own once open.
// - Zero duplicate right-side supervisor icons; permanent static `folder · model · effort` metadata; `#45` `lookup.gone` preserved.
// - Driven by ONE `<Glide tree>` transaction engine (440 ms DEPTH spring, velocity-preserving interruption, opaque plates,
//   card-into-slot tuck-in, per-parent solid trunks, rounded clip-path ground, 700 ms DrawnTick dwell).
import { Fragment, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { t } from "../../i18n";
import { agentKey } from "../../lib/agent-role";
import { runsOn } from "../../lib/agent-runs";
import { useTeamNames } from "../../lib/agent-title";
import { batonOf, partsOf } from "../../lib/baton";
import { exitsPlay, prefersReducedMotion } from "../../lib/busy-motion";
import { setWhole, useCockpit } from "../../lib/cockpit";
import { useScopedTodos } from "../../lib/current-assistant";
import type { GoalCheck } from "../../lib/goal-check";
import { openTask } from "../../lib/handoff";
import { mainHasIt, waitsForOwner, type MissionNeed, type MissionRow } from "../../lib/mission";
import { useModelLists } from "../../lib/session-models";
import { useStore } from "../../lib/store";
import type { AgentPart, calledIn, TaskTeam as Team } from "../../lib/task-tree";
import { ownerAgent } from "../../lib/todo-members";
import type { TodoPlace } from "../../lib/todo-place";
import { handedIn } from "../../lib/todo-supervisor";
import type { TodoSupervisionLog } from "../../lib/todo-view-wire";
import { closedUndone, todoClosedAt, type SessionLookup, type Todo } from "../../lib/todos";
import { dotsRoom, memberAgentsList, subtaskMembers, type ClassifiedMember, type SubtaskMembers } from "../../lib/unified-tree";
import { waitChainOf, type WaitUpstream } from "../../lib/wait-chain";
import { waitLine } from "../../lib/waits";
import { cx } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import { Glide } from "./Glide";
import { useLookOf, useMission } from "./mission-context";
import type { AgentRef } from "./rail-context";
import { isOn } from "./rail-rows";
import { Mark } from "./Row";
import { CollabBranchUnits, FoldDots, SingleWorkerRow, TreeGroupRow, TreePartRow, TreeRewokenAgentRow, TreeRoot, treeRootRenderKey } from "./TreeRows";
import { useFinishedHold, type OpenTier } from "./use-finished-hold";
import "./unified-tree.css";

/** A fold of the tree, by `key`: as it was last pressed (the cockpit's `whole`), else as it opens by itself (`auto`). */
const foldOpen = (whole: readonly string[], key: string, auto: boolean) => whole.includes(`xo:${key}`) || auto && !whole.includes(`xs:${key}`);
/** A press stands, whatever would open or shut that fold by itself. */
const setFold = (key: string, open: boolean) => { setWhole(`xo:${key}`, open); setWhole(`xs:${key}`, !open); };

const DONE_FIRST_BATCH = 16;
const DONE_ROW_ESTIMATE_PX = 32;
/** Healthy running rows shown before the rest fold behind one quiet line; trouble and focused rows never fold. */
const HEALTHY_RUN_VISIBLE = 6;
/** At or past the foot of a shut topic's two lines: 56 px high under a finger, 52 with a mouse (unified-tree.css). */
const SHUT_TOPIC_PX = 56;

/** Keeps running/held helpers in their exact prior slot order across `released_at` and the 700 ms DrawnTick hold. */
function keepSlotOrder(
  list: readonly ClassifiedMember[],
  priorOrder: readonly string[] | undefined,
): ClassifiedMember[] {
  if (!priorOrder?.length || list.length <= 1) return [...list];
  const rank = new Map(priorOrder.map((k, i) => [k, i]));
  const fallback = new Map(list.map((m, i) => [m.key, i]));
  return [...list].sort(
    (a, b) =>
      (rank.get(a.key) ?? (1_000_000 + (fallback.get(a.key) ?? 0)))
      - (rank.get(b.key) ?? (1_000_000 + (fallback.get(b.key) ?? 0))),
  );
}

export interface UnifiedGoalTreeProps {
  todo: Todo;
  row: MissionRow;
  rows: ReadonlyMap<string, MissionRow>;
  team: Team;
  named: ReturnType<typeof calledIn>;
  goal?: GoalCheck;
  asks: readonly MissionNeed[];
  log?: TodoSupervisionLog;
  reading: boolean;
  place: TodoPlace;
  now: number;
  lookup: SessionLookup;
  agent?: AgentRef;
  /** Optional header units (e.g. Option A 32 px AgentLiveStrip + task heading) participating in the same DEPTH transaction. */
  header?: ReactNode;
  headerKey?: string;
  /** Content standing below the tree (criteria, details) that glides in lockstep with the tree's bottom edge. */
  footer?: ReactNode;
}

/** Where a row stands in a goal's tree. */
interface Spot {
  tier: "run" | "wait" | "done";
  /** How far in: 1 under the root, 2 under a topic. */
  d: 1 | 2;
  /** The unit whose trunk it hangs on. */
  up: string;
  zone?: "run";
  /** Nothing else hangs on that trunk after it. */
  last: boolean;
  /** The outer trunks that go on past it. */
  rails: readonly string[];
  divided?: boolean;
  /** It lies on a sheet already, a topic's or the root's fold's: its own fold opens without one, as sheets do not nest. */
  onSheet?: boolean;
}

const ROW_CLASS = { 1: "ut-part-row", 2: "ut-child-row" } as const;
/** The trunk a row at depth `d` hangs on. */
const trunk = (d: number) => `var(--ut-x${d - 1})`;
const rails = (lefts: readonly string[]) => lefts.map((left) => <span key={left} aria-hidden className="ut-ancestor-rail" style={{ left } as CSSProperties} />);
const flipKey = (part: MissionRow) => part.group ? `grp:${part.id}` : part.id;
/** The helpers a row holds folded behind its dots: those that wait, then those that are through. */
const folded = (m?: SubtaskMembers): ClassifiedMember[] => m ? [...m.waitingHelpers, ...m.doneHelpers] : [];
/** What an owner holds while it is shut, so that a helper's row that goes in there slips under the owner's. */
const heldIn = (ownerId: string, helpers: readonly ClassifiedMember[]) => helpers.map((h) => `collab:${ownerId}:${h.key}`);

/**
 * Unified single tree for a goal (parent task with subtasks): Root -> Running subtasks (+ recursive collabs) -> behind the
 * root's dots, the Waiting ones (+ recursive collabs) and then the Completed ones (green ✓) at the very bottom. A subtask
 * with subtasks of its own, a topic, is one node that opens them where it stands, in the same order.
 */
export function UnifiedGoalTree({ todo, row, rows, team, named, goal, asks, log, reading, place, now, lookup, agent, header, headerKey, footer }: UnifiedGoalTreeProps) {
  const lookOf = useLookOf();
  const { online, needs } = useMission();
  const { whole } = useCockpit();
  const todos = useScopedTodos();
  const machines = useStore((s) => s.machines);
  useModelLists();

  const treeRef = useRef<HTMLElement>(null);
  const { children, agents } = row.group!;
  const parts = children.flatMap((child) => rows.get(child.id) ?? []);
  const topics = parts.filter((part) => part.group);
  const slicesOf = (topic: MissionRow) => topic.group!.children.flatMap((child) => rows.get(child.id) ?? []);
  const everyPart = parts.flatMap((part) => part.group ? [part, ...slicesOf(part)] : [part]);
  const counts = new Map(topics.map((topic) => [topic.id, partsOf(topic, rows, online)]));
  // A topic with a slice that failed, stalled or is in rework stays urgent on top and open.
  const failedIn = (part: MissionRow) => Boolean(counts.get(part.id)?.failed);
  const hasRework = (part: MissionRow) =>
    part.todo?.supervision?.state === "rework"
    || Boolean(part.group && slicesOf(part).some((slice) => slice.place?.zone !== "done" && slice.todo?.supervision?.state === "rework"));
  const hasStalled = (part: MissionRow) =>
    Boolean(part.todo?.stalled)
    || Boolean(part.group && slicesOf(part).some((slice) => slice.place?.zone !== "done" && Boolean(slice.todo?.stalled)));

  // Compute each open subtask's primary worker + recursive 3-tier collaborating sub-agents.
  const partMembers = useMemo(() => {
    const map = new Map<string, SubtaskMembers>();
    for (const part of everyPart) {
      if (part.group || !part.todo || part.place?.zone === "done") continue;
      const { state } = lookOf(part);
      const live = state === "live" || (state === "handed" && Boolean(part.goesOn));
      map.set(part.id, subtaskMembers(part.todo, todos, part, { asking: Boolean(part.asking), live, lookup, online }, machines));
    }
    return map;
  }, [everyPart, todos, lookOf, lookup, online, machines]);

  // What each open subtask waits for from upstream, which its second line says (TreeRows.tsx).
  const waitChains = useMemo(() => new Map(everyPart.flatMap((part) => part.group || !part.todo || part.place?.zone === "done" ? []
    : [[part.id, waitChainOf(part.todo, part, rows, lookup, machines, needs, online).waitingOn] as const])), [everyPart, rows, lookup, machines, needs, online]);

  // Classify every subtask AND every collaborating sub-agent into open (run | wait) vs done for unified 700 ms DrawnTick hold.
  const { openTiers, doneSet } = useMemo(() => {
    const open = new Map<string, OpenTier>();
    const finished = new Set<string>();
    for (const part of everyPart) {
      if (part.place?.zone === "done") {
        finished.add(flipKey(part));
        continue;
      }
      const { state } = lookOf(part);
      open.set(flipKey(part), state === "needs" || state === "failed" || state === "live" || state === "handed" || failedIn(part) ? "run" : "wait");
      const m = partMembers.get(part.id);
      if (!m) continue;
      for (const h of m.runningHelpers) open.set(`collab:${part.id}:${h.key}`, "run");
      for (const h of m.waitingHelpers) open.set(`collab:${part.id}:${h.key}`, "wait");
      for (const h of m.doneHelpers) finished.add(`collab:${part.id}:${h.key}`);
    }
    return { openTiers: open, doneSet: finished };
  }, [everyPart, partMembers, lookOf]);

  const held = useFinishedHold(openTiers, doneSet, treeRef);

  // Preserve collaborator trees of freshly completed subtasks during their 700 ms DrawnTick hold (zero height collapse
  // at t=0), and preserve helper slot order across `released_at` and the 700 ms hold before descending into Completed.
  const prevMembersRef = useRef<Map<string, SubtaskMembers>>(new Map());
  const effectiveMembers = useMemo(() => {
    const adjusted = new Map<string, SubtaskMembers>();
    for (const [partId, m] of partMembers) {
      const prior = prevMembersRef.current.get(partId);
      const heldRun: ClassifiedMember[] = [];
      const heldWait: ClassifiedMember[] = [];
      const restDone: ClassifiedMember[] = [];
      for (const h of m.doneHelpers) {
        const entry = held.get(`collab:${partId}:${h.key}`);
        if (entry?.from === "run") heldRun.push(h);
        else if (entry?.from === "wait") heldWait.push(h);
        else restDone.push(h);
      }
      adjusted.set(partId, {
        ...m,
        runningHelpers: keepSlotOrder([...m.runningHelpers, ...heldRun], prior?.runningHelpers.map((x) => x.key)),
        waitingHelpers: heldWait.length ? keepSlotOrder([...m.waitingHelpers, ...heldWait], prior?.waitingHelpers.map((x) => x.key)) : m.waitingHelpers,
        doneHelpers: restDone,
      });
    }
    for (const partId of held.keys()) {
      if (adjusted.has(partId)) continue;
      const prior = prevMembersRef.current.get(partId);
      if (prior) adjusted.set(partId, prior);
    }
    return adjusted;
  }, [partMembers, held]);

  useLayoutEffect(() => {
    prevMembersRef.current = effectiveMembers;
  }, [effectiveMembers]);

  // Owner Taste #5 ("one fact once"): an Agent that goes on after its subtask closed is never drawn a second time where it
  // already stands under a subtask (its primary worker, or one it brought in, including held subtasks).
  const rendered = useMemo(() => {
    const shown = new Set<string>();
    for (const part of everyPart) {
      if (part.group || part.place?.zone === "done" && !held.has(part.id)) continue;
      const primary = part.todo ? ownerAgent(part.todo) : undefined;
      if (primary) shown.add(agentKey(primary));
    }
    for (const m of effectiveMembers.values()) {
      for (const h of m.runningHelpers) shown.add(h.key);
      for (const h of m.waitingHelpers) shown.add(h.key);
      for (const h of m.doneHelpers) shown.add(h.key);
    }
    return shown;
  }, [everyPart, held, effectiveMembers]);
  const unshown = (list: readonly MissionRow[]) => list.filter((a) => !a.session || !rendered.has(`${a.session.mid}/${a.session.sid}`));
  const shownAgents = unshown(agents);
  const topicAgents = new Map(topics.map((topic) => [topic.id, unshown(topic.group!.agents)]));

  // Track arrival order so resumed rows land at the END of Running (shortest path, watched rows stay put) and newly
  // waiting rows land at the TOP of Waiting.
  const prevTiersRef = useRef<Map<string, "run" | "wait" | "done">>(new Map());
  const runOrderRef = useRef<Map<string, number>>(new Map());
  const waitOrderRef = useRef<Map<string, number>>(new Map());
  const seqRef = useRef(0);
  const tiers = new Map<string, "run" | "wait" | "done">();

  // A part showing its tick stays where it was until the tick has been seen, and so does a topic with one in it.
  const heldTier = (part: MissionRow): OpenTier | undefined => {
    const own = held.get(flipKey(part));
    if (own) return own.from;
    const inside = part.group ? slicesOf(part).flatMap((slice) => held.get(slice.id) ?? []) : [];
    if (!inside.length) return undefined;
    return inside.some((h) => h.from === "run") || prevTiersRef.current.get(part.id) === "run" ? "run" : "wait";
  };
  const hasTroubledHelper = (part: MissionRow) =>
    Boolean(effectiveMembers.get(part.id)?.runningHelpers.some((h) => h.mark === "needs" || h.mark === "failed"));
  const isUrgent = (p: MissionRow) => {
    const { state } = lookOf(p);
    return state === "needs" || state === "failed" || Boolean(p.failed) || failedIn(p) || hasStalled(p) || hasTroubledHelper(p);
  };
  const isTrouble = (p: MissionRow) => isUrgent(p) || hasRework(p);
  const urgentRank = (p: MissionRow) => {
    if (heldTier(p)) return 2;
    if (isUrgent(p)) return 0;
    if (hasRework(p)) return 1;
    return 2;
  };

  // Use one batch base per render so multiple rows entering Waiting together preserve their relative order
  // (p1, p2, p3 stay p1, p2, p3 — parallel plates never cross each other).
  let waitBatchBase: number | undefined;
  const split = (list: readonly MissionRow[]) => {
    const running: MissionRow[] = [];
    const waiting: MissionRow[] = [];
    const over: MissionRow[] = [];
    for (let i = 0; i < list.length; i++) {
      const part = list[i];
      const tier: "run" | "wait" | "done" = heldTier(part) ?? (openTiers.get(flipKey(part)) ?? "done");
      tiers.set(part.id, tier);
      const prevTier = prevTiersRef.current.get(part.id);
      if (tier === "run") {
        if (!runOrderRef.current.has(part.id)) runOrderRef.current.set(part.id, prevTier === "wait" || prevTier === "done" ? 1_000_000 + ++seqRef.current : i);
        else if (prevTier === "wait" || prevTier === "done") runOrderRef.current.set(part.id, 1_000_000 + ++seqRef.current);
        running.push(part);
      } else if (tier === "wait") {
        if (prevTier === "run") {
          waitBatchBase ??= -(++seqRef.current) * 1000;
          waitOrderRef.current.set(part.id, waitBatchBase + i);
        } else if (!waitOrderRef.current.has(part.id)) {
          waitOrderRef.current.set(part.id, i);
        }
        waiting.push(part);
      } else {
        over.push(part);
      }
    }
    running.sort((a, b) => urgentRank(a) - urgentRank(b) || (runOrderRef.current.get(a.id) ?? 0) - (runOrderRef.current.get(b.id) ?? 0));
    waiting.sort((a, b) => (waitOrderRef.current.get(a.id) ?? 0) - (waitOrderRef.current.get(b.id) ?? 0));
    over.sort((a, b) => Number(closedUndone(a.todo!)) - Number(closedUndone(b.todo!)) || todoClosedAt(b.todo!) - todoClosedAt(a.todo!));
    return { running, waiting, over };
  };
  const { running, waiting, over } = split(parts);
  const inside = new Map(topics.map((topic) => [topic.id, split(slicesOf(topic))]));

  useLayoutEffect(() => {
    prevTiersRef.current = tiers;
  });

  // Which topics open by themselves (anti-bloat, 5/20/100): every one with work under way while the tree is small, else
  // only one that asks or has failed, and the one with the Agent that has the middle of the page. A press stands.
  const all = partsOf(row, rows, online);
  const small = topics.filter((topic) => topic.place?.zone !== "done").length <= 2 && all.live + all.needs + all.failed <= 8;
  // A topic has that Agent while it is on one of its parts, unless that part is over and its tick seen; on a row of its
  // own beside them; or a helper in a fold the owner opened there. One that a part let go of opens nothing.
  const focus = agent && `${agent.mid}/${agent.sid}`;
  const holdsFocus = (helpers: readonly ClassifiedMember[]) => helpers.some((h) => h.key === focus);
  const hasFocus = (topic: MissionRow) => [topic, ...slicesOf(topic), ...topic.group!.agents].some((part) =>
    (part.place?.zone !== "done" || held.has(flipKey(part))) && isOn(part, agent)
    || foldOpen(whole, `x:${part.id}`, false) && holdsFocus(folded(effectiveMembers.get(part.id))));
  const isFocusedPart = (part: MissionRow): boolean => {
    if (!focus) return false;
    if (part.group) return hasFocus(part);
    const primary = part.todo ? ownerAgent(part.todo) : undefined;
    const m = effectiveMembers.get(part.id);
    return isOn(part, agent)
      || Boolean(primary && agentKey(primary) === focus)
      || Boolean(m && (holdsFocus(m.runningHelpers) || foldOpen(whole, `x:${part.id}`, false) && holdsFocus(folded(m))));
  };
  const isOpen = (topic: MissionRow) => foldOpen(whole, `grp:${topic.id}`,
    waitsForOwner(topic) || failedIn(topic) || hasRework(topic) || hasStalled(topic) || hasFocus(topic) || small && tiers.get(topic.id) === "run");

  // Trouble-first running collapse: never fold needs/failed/stalled/rework/focused rows; fold healthy running rows past 6
  // behind one quiet line that still names who holds the baton on them, with 1-click expand persisted in `whole`.
  const partitionRunning = (list: readonly MissionRow[], scopeId: string) => {
    const trouble: MissionRow[] = [];
    const healthy: MissionRow[] = [];
    for (const part of list) {
      if (isTrouble(part) || Boolean(heldTier(part))) trouble.push(part);
      else healthy.push(part);
    }
    const foldKey = `run:${scopeId}`;
    const overflow = healthy.slice(HEALTHY_RUN_VISIBLE);
    const pinnedOverflow = overflow.filter(isFocusedPart);
    const collapsible = overflow.filter((part) => !isFocusedPart(part));
    const hasFold = collapsible.length > 0;
    const open = hasFold && foldOpen(whole, foldKey, false);
    const head = [...trouble, ...healthy.slice(0, HEALTHY_RUN_VISIBLE), ...(open ? [] : pinnedOverflow)];
    const extra = open ? overflow : [];
    return { foldKey, hasFold, open, head, extra, hidden: collapsible };
  };
  const rootRun = partitionRunning(running, todo.id);
  const topicRuns = new Map(topics.map((topic) => [topic.id, partitionRunning(inside.get(topic.id)!.running, topic.id)]));

  const healthyFoldInfo = (hidden: readonly MissionRow[]) => {
    let agentsCount = 0;
    let supervisorCount = 0;
    let mainCount = 0;
    for (const part of hidden) {
      if (part.group) {
        agentsCount++;
        continue;
      }
      const { state } = lookOf(part);
      const baton = batonOf(part, state, todos);
      if (baton?.has === "checks" || state === "handed") {
        if (baton?.checks === "main" || (part.todo && mainHasIt(part.todo))) mainCount++;
        else supervisorCount++;
      } else {
        agentsCount++;
      }
    }
    const count = hidden.length;
    const mark: "live" | "handed" = agentsCount > 0 ? "live" : "handed";
    if (supervisorCount === 0 && mainCount === 0) return { label: t("cockpit.healthy_running_agents", { count }), mark };
    if (agentsCount === 0 && mainCount === 0) return { label: t("cockpit.healthy_running_supervisor", { count }), mark };
    if (agentsCount === 0 && supervisorCount === 0) return { label: t("cockpit.healthy_running_main", { count }), mark };
    const holders = [
      agentsCount > 0 && t("cockpit.healthy_holder_agents", { count: agentsCount }),
      supervisorCount > 0 && t("cockpit.healthy_holder_supervisor", { count: supervisorCount }),
      mainCount > 0 && t("cockpit.healthy_holder_main", { count: mainCount }),
    ].filter(Boolean).join(" · ");
    return { label: t("cockpit.healthy_running_mixed", { count, holders }), mark };
  };

  // What waits and what is over stands behind the root's dots. They open by themselves only where nothing under the root
  // is at work, which would else be a bare line, or where they hold the Agent in the middle of the page. A press stands.
  const rootHidden = [...waiting, ...over];
  const rootFold = `x:root:${todo.id}`;
  const rootOpen = foldOpen(whole, rootFold, running.length + shownAgents.length === 0 || rootHidden.some((part) =>
    (part.group ? [part, ...slicesOf(part), ...part.group.agents] : [part]).some((p) => isOn(p, agent) || holdsFocus(folded(effectiveMembers.get(p.id))))));
  const rootSheet = rootOpen && rootHidden.length > 0;
  const rootMarks = rootHidden.map((part) => lookOf(part).state);

  // Progressive render for long Completed lists (Section 5: first 16 rows in the press, the rest once settled;
  // under reduced motion or jsdom, render all rows immediately). "" is the tree's own list, a topic's id its own.
  const openLists = [...rootOpen && over.length ? [""] : [], ...topics.filter((topic) => isOpen(topic) && inside.get(topic.id)!.over.length).map((topic) => topic.id)];
  const [drawnWhole, setDrawnWhole] = useState<readonly string[]>(openLists);
  if (drawnWhole.some((key) => !openLists.includes(key))) setDrawnWhole(drawnWhole.filter((key) => openLists.includes(key)));
  const immediateAll = prefersReducedMotion() || !exitsPlay();
  const shownOf = (key: string, list: readonly MissionRow[]) => immediateAll || list.length <= DONE_FIRST_BATCH || drawnWhole.includes(key) ? list : list.slice(0, DONE_FIRST_BATCH);
  const handleSettled = () => {
    if (openLists.some((key) => !drawnWhole.includes(key))) setDrawnWhole(openLists);
  };
  const spacer = (list: readonly MissionRow[], shown: readonly MissionRow[]) =>
    shown.length < list.length && <div aria-hidden style={{ height: `${(list.length - shown.length) * DONE_ROW_ESTIMATE_PX}px` }} />;

  // Root identity: Supervisor Agent if assigned, else Main Conversation.
  const lead = team.checks?.agent ?? goal?.lead;
  const checksPart: AgentPart | undefined = team.checks ?? (lead ? { agent: lead, does: "", at: "waits", checks: true } : undefined);
  const leadComputer = checksPart ? machines.find((m) => m.id === checksPart.agent.machine_id)?.name ?? "" : "";
  const leadRuns = checksPart ? runsOn(checksPart.agent, lookup(checksPart.agent.machine_id, checksPart.agent.session_id), leadComputer) : undefined;
  const rootCurrent = Boolean(checksPart && agent?.mid === checksPart.agent.machine_id && agent.sid === checksPart.agent.session_id);

  // Every fold of the tree, for the root's menu: the root's, any healthy-running folds, each topic's, and each subtask's that holds helpers.
  const folds = [
    ...rootHidden.length ? [rootFold] : [],
    ...rootRun.hasFold ? [rootRun.foldKey] : [],
    ...topics.map((topic) => `grp:${topic.id}`),
    ...topics.flatMap((topic) => topicRuns.get(topic.id)!.hasFold ? [topicRuns.get(topic.id)!.foldKey] : []),
    ...[...effectiveMembers].flatMap(([partId, m]) => folded(m).length ? [`x:${partId}`] : []),
  ];
  const setAll = folds.length ? (open: boolean) => () => { for (const key of folds) setFold(key, open); } : undefined;

  const collabSig = (p: MissionRow) => {
    const m = effectiveMembers.get(p.id);
    if (!m) return "";
    const r = m.runningHelpers.map((h) => h.key).join(","), hidden = folded(m);
    const f = foldOpen(whole, `x:${p.id}`, holdsFocus(hidden)) ? `O:${hidden.map((h) => h.key).join(",")}` : `s:${hidden.length}`;
    return r || hidden.length ? `[${r};${f}]` : "";
  };

  // Key on what the root AND open subtask rows actually render so any height change (e.g. handed-in, verdict, lost wait
  // reason) triggers a smooth Glide transaction instead of a raw jump (G4).
  const rootSig = treeRootRenderKey({ todo, checks: checksPart, goal, asks, log, reading });
  const partHeightSig = (p: MissionRow, tier: "run" | "wait") => {
    const lk = lookOf(p);
    const baton = batonOf(p, lk.state, todos);
    const works = baton?.works ?? (held.has(p.id) ? ownerAgent(p.todo!) : undefined);
    const waitSub = tier === "wait"
      ? Boolean(waitChains.get(p.id)?.length || (p.place?.nudge ? waitLine(p.wait, now, t("cockpit.nudge")) : lk.why || (works && machines.find((m) => m.id === works.machine_id)?.online === false)))
      : false;
    return `${p.id}${p.asking ? "!" : ""}${p.failed ? "x" : ""}${works || waitSub ? "+2" : ""}${collabSig(p)}`;
  };
  const rowSig = (p: MissionRow, tier: "run" | "wait"): string => {
    if (!p.group) return partHeightSig(p, tier);
    // shut, it is two lines until it is over and its tick has been seen, then one
    if (!isOpen(p)) return `grp:${p.id}:shut:${p.place?.zone}${held.has(flipKey(p)) ? ":held" : ""}`;
    const inner = inside.get(p.id)!, innerRun = topicRuns.get(p.id)!;
    const list = (slices: readonly MissionRow[], at: "run" | "wait") => slices.map((s) => partHeightSig(s, at)).join(",");
    const runSig = `${list(innerRun.head, "run")}${innerRun.hasFold ? (innerRun.open ? `+O:${list(innerRun.extra, "run")}` : `+h:${innerRun.hidden.length}`) : ""}`;
    return `grp:${p.id}[${runSig};${topicAgents.get(p.id)!.map((a) => a.id).join(",")};W:${list(inner.waiting, "wait")};D:${inner.over.slice(0, DONE_FIRST_BATCH).map((s) => s.id).join(",")}]`;
  };

  // Structural order string for Glide (excludes what is drawn after settling so offscreen rows 17..N mount cleanly).
  const rootRunSig = `${rootRun.head.map((p) => rowSig(p, "run")).join(",")}${rootRun.hasFold ? (rootRun.open ? `+O:${rootRun.extra.map((p) => rowSig(p, "run")).join(",")}` : `+h:${rootRun.hidden.length}`) : ""}`;
  const order = [
    headerKey ?? "",
    rootSig,
    rootRunSig,
    shownAgents.map((a) => `${a.id}:${a.afterClose ? "c" : ""}:${a.away ? "a" : ""}`).join(","),
    rootOpen ? `W:${waiting.map((p) => rowSig(p, "wait")).join(",")};D:${over.slice(0, DONE_FIRST_BATCH).map((p) => p.group ? rowSig(p, "wait") : p.id).join(",")}` : `s:${rootHidden.length}`,
    dotsRoom(rootMarks),
  ].join("|");

  const heldKeys = useMemo(() => new Set(held.keys()), [held]);
  /** What a shut fold or topic holds, so that a row travelling into it slips under its head. */
  const hiddenIn = (part: MissionRow): string[] => part.group ? [flipKey(part), ...slicesOf(part).map((s) => s.id), ...part.group.agents.map((a) => a.id)] : [part.id];

  const renderPart = (part: MissionRow, spot: Spot) => {
    const { tier, d, up, zone, last, divided } = spot;
    const m = tier === "done" ? undefined : effectiveMembers.get(part.id);
    const collabs = m && (m.runningHelpers.length || m.waitingHelpers.length || m.doneHelpers.length) ? m : undefined;
    const hidden = folded(collabs), fold = `x:${part.id}`, open = foldOpen(whole, fold, holdsFocus(hidden)), marks = hidden.map((h) => h.mark);
    return (
      <Fragment key={part.id}>
        <div
          data-flip={part.id}
          data-up={up}
          data-d={d}
          data-zone={zone}
          data-last={last ? "" : undefined}
          data-elbow-y="10.5"
          data-holds={hidden.length && !open ? heldIn(part.id, hidden).join(" ") : undefined}
          data-has-dots={dotsRoom(marks)}
          className={cx("ut-u", ROW_CLASS[d], zone && d === 1 && "ut-run-row")}
        >
          {rails(spot.rails)}
          {divided && <span aria-hidden className="ut-divider" />}
          {/* the stem stands only where a row hangs from it; its mark stays the trunk's anchor while any is folded */}
          {collabs && (collabs.runningHelpers.length > 0 || open && hidden.length > 0) && <span aria-hidden className="ut-child-stem" />}
          <TreePartRow
            part={part} tier={tier} now={now} agent={agent} lookup={lookup}
            freshDone={tier !== "done" && held.has(part.id)} hasChildBranch={Boolean(collabs)} waits={waitChains.get(part.id)}
          />
          <FoldDots foldKey={fold} marks={marks} open={open} onToggle={() => setFold(fold, !open)} />
        </div>
        {collabs && (
          <CollabBranchUnits
            ownerId={part.id}
            foldKey={fold}
            taskTitle={part.title}
            members={collabs}
            parentUp={part.id}
            depth={d === 1 ? 2 : 3}
            zone={zone}
            ancestorRails={last ? spot.rails : [...spot.rails, trunk(d)]}
            open={open}
            flat={spot.onSheet}
            agent={agent}
            online={online}
            now={now}
            heldDone={heldKeys}
          />
        )}
      </Fragment>
    );
  };

  const renderHealthyFold = (
    partRun: ReturnType<typeof partitionRunning>,
    spot: Pick<Spot, "d" | "up" | "zone" | "last" | "rails" | "divided">,
  ) => {
    const { foldKey, open, hidden } = partRun;
    const { label, mark } = healthyFoldInfo(hidden);
    const text = open ? t("cockpit.show_less") : label;
    return (
      <div
        key={`more:${foldKey}`}
        data-flip={`more:${foldKey}`}
        data-up={spot.up}
        data-d={spot.d}
        data-zone={spot.zone}
        data-last={spot.last ? "" : undefined}
        data-elbow-y="10.5"
        data-holds={!open ? hidden.flatMap(hiddenIn).join(" ") : undefined}
        className={cx("ut-u", ROW_CLASS[spot.d], spot.zone && spot.d === 1 && "ut-run-row")}
      >
        {rails(spot.rails)}
        {spot.divided && <span aria-hidden className="ut-divider" />}
        <div className="ut-node">
          <button
            type="button"
            data-rail-stop
            data-branch-head={foldKey}
            data-healthy-fold={foldKey}
            aria-expanded={open}
            aria-label={text}
            title={open ? t("cockpit.show_less") : label}
            onClick={() => setFold(foldKey, !open)}
            className="ut-node-btn"
          >
            <span className="ut-node-head">
              <span aria-hidden className="ut-node-mark">
                {!open && <Mark state={mark} calm />}
              </span>
              <span data-flip-title className="ck-title ut-trunc-text text-label font-normal text-ink-3 tabular-nums">{text}</span>
              <span className="ck-end ut-node-end"><Chevron open={open} from="down" className="text-ink-3" /></span>
            </span>
          </button>
        </div>
      </div>
    );
  };

  const renderTopic = (topic: MissionRow, spot: Spot) => {
    const { tier, d, up, zone, last, divided } = spot;
    const key = flipKey(topic), open = isOpen(topic);
    const { waiting, over } = inside.get(topic.id)!, innerRun = topicRuns.get(topic.id)!, woken = topicAgents.get(topic.id)!;
    const childRails = last ? spot.rails : [...spot.rails, trunk(d)];
    const inner: Pick<Spot, "d" | "up" | "zone" | "rails" | "onSheet"> = { d: 2, up: key, zone, rails: childRails, onSheet: true };
    const shown = shownOf(topic.id, over);
    const afterRun = Boolean(woken.length || waiting.length || over.length);
    const content = (
      <>
        {innerRun.head.map((slice, i) => renderPart(slice, { ...inner, tier: "run", last: !innerRun.hasFold && !afterRun && i === innerRun.head.length - 1 }))}
        {innerRun.open && innerRun.extra.map((slice) => renderPart(slice, { ...inner, tier: "run", last: false }))}
        {innerRun.hasFold && renderHealthyFold(innerRun, { d: 2, up: key, zone, rails: childRails, last: !afterRun })}
        {woken.map(({ id, title, session, afterClose }, i) => (
          <div key={id} data-flip={id} data-up={key} data-d="2" data-zone={zone} data-last={i === woken.length - 1 && !waiting.length && !over.length ? "" : undefined} data-elbow-y="10.5" className={cx("ut-u", ROW_CLASS[2])}>
            {rails(childRails)}
            <TreeRewokenAgentRow {...session!} name={title} afterClose={afterClose} agent={agent} />
          </div>
        ))}
        {waiting.map((slice, i) => renderPart(slice, { ...inner, tier: "wait", last: i === waiting.length - 1 && !over.length }))}
        {shown.map((slice, i) => renderPart(slice, { ...inner, tier: "done", last: i === over.length - 1 }))}
        {spacer(over, shown)}
      </>
    );
    return (
      <Fragment key={topic.id}>
        <div
          data-flip={key}
          data-up={up}
          data-d={d}
          data-zone={zone}
          data-last={last ? "" : undefined}
          data-elbow-y="10.5"
          // Shutting, a running topic's sheet rolls up to the foot of this unit, so its trunk goes out there too: ending
          // under the mark, it would be left hanging beside the second line until the move is over.
          data-trunk-start={!open && zone && !spot.onSheet ? SHUT_TOPIC_PX : undefined}
          data-holds={open ? undefined : hiddenIn(topic).slice(1).join(" ")}
          className={cx("ut-u", ROW_CLASS[d], zone && d === 1 && "ut-run-row")}
        >
          {rails(spot.rails)}
          {divided && <span aria-hidden className="ut-divider" />}
          {open && <span aria-hidden className="ut-child-stem" />}
          <TreeGroupRow part={topic} open={open} tier={tier} counts={counts.get(topic.id)!} agent={agent} freshDone={held.has(key)} onToggle={() => setFold(`grp:${topic.id}`, !open)} />
        </div>
        {/* under a running topic its own sheet unrolls; inside an outer fold it lies on that one, as sheets do not nest */}
        {open && (zone && !spot.onSheet ? <div data-sheet={key} data-zone={zone} className="ut-sheet">{content}</div> : content)}
      </Fragment>
    );
  };

  const renderRow = (part: MissionRow, spot: Spot) => part.group ? renderTopic(part, spot) : renderPart(part, spot);
  const shownDone = rootOpen ? shownOf("", over) : [];

  return (
    <section ref={treeRef} data-task-team aria-label={t("cockpit.team")}>
      <Glide tree order={order} onSettled={handleSettled} className="ut-tree">
        {header}
        <div className="ut-run-wrap mx-2" data-has-below={rootSheet ? "" : undefined}>
          <div data-ground="run" data-ground-box="" aria-hidden className="ut-ground" />
          <div data-flip="root" data-zone="run" data-d="0" data-trunk-x="15.5" data-holds={rootHidden.length && !rootOpen ? rootHidden.flatMap(hiddenIn).join(" ") : undefined} data-has-dots={dotsRoom(rootMarks)} className="ut-u">
            {(running.length + shownAgents.length > 0 || rootSheet) && <span aria-hidden className="ut-root-stem" />}
            <TreeRoot
              todo={todo} checks={checksPart} goal={goal} asks={asks} log={log} reading={reading} place={place} now={now}
              named={named} busy={running.length > 0 || team.rows.some(({ at }) => at === "works")} current={rootCurrent}
              runs={leadRuns} lookup={lookup} online={online}
              fold={{ foldKey: rootFold, marks: rootMarks, open: rootOpen, onToggle: () => setFold(rootFold, !rootOpen) }}
              onExpandAll={setAll?.(true)}
              onCollapseAll={setAll?.(false)}
            />
          </div>

          {running.length + shownAgents.length > 0 && (
            <div data-task-parts>
              {rootRun.head.map((part, i) => renderRow(part, {
                tier: "run", d: 1, up: "root", zone: "run", rails: [], divided: i > 0,
                last: !rootRun.hasFold && !rootSheet && shownAgents.length === 0 && i === rootRun.head.length - 1,
              }))}
              {rootRun.open && rootRun.extra.length > 0 && (
                <div data-sheet={rootRun.foldKey} data-zone="run" className="ut-sheet">
                  {rootRun.extra.map((part) => renderRow(part, {
                    tier: "run", d: 1, up: "root", zone: "run", rails: [], divided: true, onSheet: true, last: false,
                  }))}
                </div>
              )}
              {rootRun.hasFold && renderHealthyFold(rootRun, {
                d: 1, up: "root", zone: "run", rails: [], divided: rootRun.head.length > 0 || rootRun.open,
                last: !rootSheet && shownAgents.length === 0,
              })}
              {shownAgents.map(({ id, title, session, afterClose }, i) => (
                <div key={id} data-flip={id} data-up="root" data-d="1" data-zone="run" data-last={!rootSheet && i === shownAgents.length - 1 ? "" : undefined} data-elbow-y="10.5" className="ut-u ut-part-row ut-run-row">
                  {(running.length > 0 || i > 0) && <span aria-hidden className="ut-divider" />}
                  <TreeRewokenAgentRow {...session!} name={title} afterClose={afterClose} agent={agent} />
                </div>
              ))}
            </div>
          )}
        </div>

        {rootSheet && (
          <div data-sheet={rootFold} className="ut-sheet mx-2">
            {waiting.length > 0 && (
              <div data-task-parts>
                {waiting.map((part, i) => renderRow(part, { tier: "wait", d: 1, up: "root", rails: [], onSheet: true, last: i === waiting.length - 1 && !over.length }))}
              </div>
            )}
            {over.length > 0 && (
              <div data-task-over>
                {shownDone.map((part, i) => renderRow(part, { tier: "done", d: 1, up: "root", rails: [], onSheet: true, last: i === over.length - 1 }))}
                {spacer(over, shownDone)}
              </div>
            )}
          </div>
        )}

        {footer && <div data-flip="task-body" className="ut-u mx-2">{footer}</div>}
      </Glide>
    </section>
  );
}

export interface UnifiedSingleTreeProps {
  todo: Todo;
  task: MissionRow;
  team: Team;
  named: ReturnType<typeof calledIn>;
  checked: boolean;
  asks: readonly MissionNeed[];
  log?: TodoSupervisionLog;
  reading: boolean;
  place: TodoPlace;
  now: number;
  online: boolean;
  lookup: SessionLookup;
  agent?: AgentRef;
  root?: Todo;
  header?: ReactNode;
  headerKey?: string;
  footer?: ReactNode;
  /** What the page's band says the task waits for, which its worker's line does not repeat. */
  waits?: readonly WaitUpstream[];
}

/**
 * Unified single tree for a standalone or subtask page (`!group`):
 * Uses the exact same grammar as `UnifiedGoalTree` — unique Root (Supervisor Agent or Main Conversation) connected to
 * primary worker(s) and recursive 3-tier collaborating sub-agents (Running on top -> Waiting, then Completed, behind the
 * dots of who brought them in).
 */
export function UnifiedSingleTree({ todo, task, team, named, checked, asks, log, reading, place, now, online, lookup, agent, root, header, headerKey, footer, waits }: UnifiedSingleTreeProps) {
  const { whole } = useCockpit();
  const todos = useScopedTodos();
  const machines = useStore((s) => s.machines);
  useModelLists();

  const treeRef = useRef<HTMLElement>(null);
  const members = useMemo(
    () => subtaskMembers(todo, todos, task, { asking: asks.length > 0, live: task.running || Boolean(task.goesOn), lookup, online }, machines),
    [todo, todos, task, asks.length, lookup, online, machines],
  );

  // 700 ms DrawnTick hold for collaborating sub-agents transitioning Running/Waiting -> Completed (Scene 11!).
  const { openTiers, doneSet } = useMemo(() => {
    const open = new Map<string, OpenTier>();
    const finished = new Set<string>();
    for (const h of members.runningHelpers) open.set(`collab:${todo.id}:${h.key}`, "run");
    for (const h of members.waitingHelpers) open.set(`collab:${todo.id}:${h.key}`, "wait");
    for (const h of members.doneHelpers) finished.add(`collab:${todo.id}:${h.key}`);
    return { openTiers: open, doneSet: finished };
  }, [todo.id, members]);

  const held = useFinishedHold(openTiers, doneSet, treeRef);

  const prevEffectiveRef = useRef<SubtaskMembers>(members);
  const effective = useMemo<SubtaskMembers>(() => {
    const prior = prevEffectiveRef.current;
    const heldRun: ClassifiedMember[] = [];
    const heldWait: ClassifiedMember[] = [];
    const restDone: ClassifiedMember[] = [];
    for (const h of members.doneHelpers) {
      const entry = held.get(`collab:${todo.id}:${h.key}`);
      if (entry?.from === "run") heldRun.push(h);
      else if (entry?.from === "wait") heldWait.push(h);
      else restDone.push(h);
    }
    return {
      ...members,
      runningHelpers: keepSlotOrder([...members.runningHelpers, ...heldRun], prior.runningHelpers.map((x) => x.key)),
      waitingHelpers: heldWait.length ? keepSlotOrder([...members.waitingHelpers, ...heldWait], prior.waitingHelpers.map((x) => x.key)) : members.waitingHelpers,
      doneHelpers: restDone,
    };
  }, [members, held, todo.id]);

  useLayoutEffect(() => {
    prevEffectiveRef.current = effective;
  }, [effective]);

  const allList = useMemo(() => memberAgentsList(effective), [effective]);
  const names = useTeamNames(allList, todo.title);
  const nameOf = (m: ClassifiedMember) => {
    const idx = allList.findIndex((a) => agentKey(a.agent) === m.key);
    return idx >= 0 ? names[idx] : m.row.called;
  };

  const heldKeys = useMemo(() => new Set(held.keys()), [held]);

  // Pure personal reminders with zero agents and zero supervision still participate in `<Glide tree>` for header/strip motion.
  const hasTree = checked || effective.workers.length > 0 || effective.runningHelpers.length > 0 || effective.waitingHelpers.length > 0 || effective.doneHelpers.length > 0 || effective.endedWorkers.length > 0;
  if (!hasTree) {
    return (
      <Glide tree order={headerKey ?? ""} className="ut-tree">
        {header}
        {footer && <div data-flip="task-body" className="ut-u mx-2">{footer}</div>}
      </Glide>
    );
  }

  const soleWorker = effective.workers.length === 1 ? effective.workers[0] : undefined;
  const hasCollabs = effective.runningHelpers.length > 0 || effective.waitingHelpers.length > 0 || effective.doneHelpers.length > 0;

  const checksPart = team.checks;
  const leadComputer = checksPart ? machines.find((m) => m.id === checksPart.agent.machine_id)?.name ?? "" : "";
  const leadRuns = checksPart ? runsOn(checksPart.agent, lookup(checksPart.agent.machine_id, checksPart.agent.session_id), leadComputer) : undefined;
  const rootCurrent = Boolean(checksPart && agent?.mid === checksPart.agent.machine_id && agent.sid === checksPart.agent.session_id);

  // The helpers that wait or are through fold behind the dots of who brought them in: the sole worker, else the root,
  // which holds the closed workers too. Its dots open by themselves where no one under it is at work or there to be seen,
  // and either fold where it holds the Agent in the middle of the page. A press stands.
  const focus = agent && `${agent.mid}/${agent.sid}`;
  const holdsFocus = (held: readonly ClassifiedMember[]) => held.some((h) => h.key === focus);
  const helpers = folded(effective), ended = effective.endedWorkers;
  const workerHidden = soleWorker ? helpers : [], rootHidden = soleWorker ? ended : [...helpers, ...ended];
  const workerFold = soleWorker ? `x:worker:${soleWorker.key}` : "", rootFold = `x:root:${todo.id}`;
  const workerOpen = foldOpen(whole, workerFold, holdsFocus(workerHidden));
  const rootOpen = foldOpen(whole, rootFold, effective.workers.length + effective.runningHelpers.length === 0 || holdsFocus(rootHidden));
  const rootSheet = rootOpen && rootHidden.length > 0;
  const workerMarks = workerHidden.map((h) => h.mark), rootMarks = rootHidden.map((h) => h.mark);
  const folds = [...workerHidden.length ? [workerFold] : [], ...rootHidden.length ? [rootFold] : []];
  const setAll = folds.length ? (open: boolean) => () => { for (const key of folds) setFold(key, open); } : undefined;

  const rootSig = treeRootRenderKey({ todo, checks: checksPart, asks, log, reading });
  const order = [
    headerKey ?? "",
    rootSig,
    effective.workers.map((w) => `${w.key}:${w.mark}:${w.row.failed ? "f" : ""}:${soleWorker && handedIn(todo) ? "h" : ""}`).join(","),
    effective.runningHelpers.map((h) => h.key).join(","),
    workerOpen ? `O:${workerHidden.map((h) => h.key).join(",")}` : `s:${workerHidden.length}`,
    rootOpen ? `O:${rootHidden.map((h) => h.key).join(",")}` : `s:${rootHidden.length}`,
    dotsRoom(rootMarks),
  ].join("|");

  // what stands on the root's trunk after its workers
  const afterWorkers = !soleWorker && effective.runningHelpers.length > 0 || rootSheet || Boolean(root);
  const collabParentUp = soleWorker ? `worker:${soleWorker.key}` : "root";
  const endedRows = ended.length > 0 && (
    <div data-task-ended>
      {ended.map((w, i) => (
        <div key={w.key} data-flip={`worker:${w.key}`} data-up="root" data-d="1" data-zone="run" data-last={!root && i === ended.length - 1 ? "" : undefined} data-elbow-y="10.5" className="ut-u">
          <SingleWorkerRow
            member={w}
            displayName={nameOf(w)}
            showName
            taskTitle={todo.title}
            current={Boolean(agent?.mid === w.row.agent.machine_id && agent.sid === w.row.agent.session_id)}
            online={online}
            now={now}
            hasCollabs={false}
          />
        </div>
      ))}
    </div>
  );

  return (
    <section ref={treeRef} data-task-team aria-label={t("cockpit.team")}>
      <Glide tree order={order} className="ut-tree">
        {header}
        <div className="ut-run-wrap mx-2">
          <div data-ground="run" data-ground-box="" aria-hidden className="ut-ground" />
          <div data-flip="root" data-zone="run" data-d="0" data-trunk-x="15.5" data-holds={rootHidden.length && !rootOpen ? [...soleWorker ? [] : heldIn(todo.id, helpers), ...ended.map((w) => `worker:${w.key}`)].join(" ") : undefined} data-has-dots={dotsRoom(rootMarks)} className="ut-u">
            {(effective.workers.length > 0 || afterWorkers) && <span aria-hidden className="ut-root-stem" />}
            <TreeRoot
              todo={todo} checks={checksPart} asks={asks} log={log} reading={reading} place={place} now={now}
              named={named} busy={team.rows.some(({ at }) => at === "works")} current={rootCurrent}
              runs={leadRuns} lookup={lookup} online={online}
              fold={{ foldKey: rootFold, marks: rootMarks, open: rootOpen, onToggle: () => setFold(rootFold, !rootOpen) }}
              onExpandAll={setAll?.(true)}
              onCollapseAll={setAll?.(false)}
            />
          </div>

          <div data-task-people>
            {effective.workers.map((w, i) => {
              const sole = w === soleWorker, attachCollabs = sole && hasCollabs;
              return (
                <div
                  key={w.key}
                  data-flip={`worker:${w.key}`}
                  data-up="root"
                  data-d="1"
                  data-zone="run"
                  data-last={!afterWorkers && i === effective.workers.length - 1 ? "" : undefined}
                  data-elbow-y="10.5"
                  data-holds={sole && workerHidden.length && !workerOpen ? heldIn(todo.id, workerHidden).join(" ") : undefined}
                  data-has-dots={sole ? dotsRoom(workerMarks) : undefined}
                  className="ut-u"
                >
                  {attachCollabs && (effective.runningHelpers.length > 0 || workerOpen && workerHidden.length > 0) && <span aria-hidden className="ut-child-stem" />}
                  <SingleWorkerRow
                    member={w}
                    displayName={nameOf(w)}
                    showName={!(soleWorker && w.four.some(Boolean))}
                    taskTitle={todo.title}
                    current={Boolean(agent?.mid === w.row.agent.machine_id && agent.sid === w.row.agent.session_id)}
                    online={online}
                    now={now}
                    since={soleWorker && handedIn(todo) ? todo.supervision?.pending_since ?? todo.supervision?.progress?.at : undefined}
                    hasCollabs={attachCollabs}
                    told={Boolean(waits?.length) && w.ownWait?.kind === "agent"}
                  />
                  {sole && <FoldDots foldKey={workerFold} marks={workerMarks} open={workerOpen} onToggle={() => setFold(workerFold, !workerOpen)} />}
                </div>
              );
            })}

            {(hasCollabs || !soleWorker && ended.length > 0) && (
              <CollabBranchUnits
                ownerId={todo.id}
                foldKey={soleWorker ? workerFold : rootFold}
                taskTitle={todo.title}
                members={effective}
                parentUp={collabParentUp}
                depth={soleWorker ? 2 : 1}
                zone="run"
                ancestorRails={soleWorker && (rootSheet || root) ? ["var(--ut-x0)"] : []}
                followed={!soleWorker && Boolean(root)}
                open={soleWorker ? workerOpen : rootOpen}
                after={!soleWorker && endedRows}
                agent={agent}
                online={online}
                now={now}
                heldDone={heldKeys}
              />
            )}
          </div>

          {soleWorker && rootSheet && (
            <div data-sheet={rootFold} data-zone="run" className="ut-sheet">{endedRows}</div>
          )}

          {root && (
            <div data-flip={`sup-root:${root.id}`} data-up="root" data-d="1" data-zone="run" data-last="" data-elbow-y="10.5" className="ut-u">
              <button
                type="button"
                data-open-todo={root.id}
                data-rail-stop
                onClick={() => openTask(root.id, root.title)}
                className="ut-branch-head text-accent-ink!"
              >
                <span className="min-w-0 truncate text-label">{t("todos.supervised_by", { title: root.title })}</span>
              </button>
            </div>
          )}
        </div>

        {footer && <div data-flip="task-body" className="ut-u mx-2">{footer}</div>}
      </Glide>
    </section>
  );
}
