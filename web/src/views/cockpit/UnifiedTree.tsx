// One Single Unified Tree for BOTH parent goals (`UnifiedGoalTree`) and single tasks (`UnifiedSingleTree`):
// - Unique Root: dedicated Supervisor Agent when assigned, else Main Conversation (`主对话`) acting as supervisor.
// - Strict 3-tier gravity ordering applied recursively to tasks AND collaborating sub-agents:
//   Top (Running, pinned on flat --rail-tint ground) -> Lower (Waiting, collapsible) -> Most Bottom (Completed, green check, collapsible).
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
import { waitsForOwner, type MissionNeed, type MissionRow } from "../../lib/mission";
import { useModelLists } from "../../lib/session-models";
import { useStore } from "../../lib/store";
import type { AgentPart, calledIn, TaskTeam as Team } from "../../lib/task-tree";
import { ownerAgent } from "../../lib/todo-members";
import type { TodoPlace } from "../../lib/todo-place";
import { handedIn } from "../../lib/todo-supervisor";
import type { TodoSupervisionLog } from "../../lib/todo-view-wire";
import { closedUndone, todoClosedAt, type SessionLookup, type Todo } from "../../lib/todos";
import { memberAgentsList, subtaskMembers, type ClassifiedMember, type SubtaskMembers } from "../../lib/unified-tree";
import { waitLine } from "../../lib/waits";
import { cx } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import { Glide } from "./Glide";
import { useLookOf, useMission } from "./mission-context";
import type { AgentRef } from "./rail-context";
import { isOn } from "./rail-rows";
import { Mark } from "./Row";
import { CollabBranchUnits, FoldHead, SingleWorkerRow, TreeGroupRow, TreePartRow, TreeRewokenAgentRow, TreeRoot, treeRootRenderKey } from "./TreeRows";
import { useFinishedHold, type OpenTier } from "./use-finished-hold";
import "./unified-tree.css";

const DONE_FIRST_BATCH = 16;
const DONE_ROW_ESTIMATE_PX = 32;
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
  /** How far in: 1 under the root, 2 under one of its folds or a topic, 3 under a topic in a fold. */
  d: 1 | 2 | 3;
  /** The unit whose trunk it hangs on. */
  up: string;
  zone?: "run";
  /** Nothing else hangs on that trunk after it. */
  last: boolean;
  /** The outer trunks that go on past it. */
  rails: readonly string[];
  divided?: boolean;
  /** It is inside a topic, on whatever sheet the topic is on. */
  inTopic?: boolean;
}

const ROW_CLASS = { 1: "ut-part-row", 2: "ut-child-row", 3: "ut-deep-row" } as const;
/** The trunk a row at depth `d` hangs on. */
const trunk = (d: number) => `var(--ut-x${d - 1})`;
const rails = (lefts: readonly string[]) => lefts.map((left) => <span key={left} aria-hidden className="ut-ancestor-rail" style={{ left } as CSSProperties} />);
const flipKey = (part: MissionRow) => part.group ? `grp:${part.id}` : part.id;
/** At the deepest level what a part brought in hangs on its trunk beside it, marked with the arrow of a deeper one. */
const indented = (m: SubtaskMembers): SubtaskMembers => {
  const deeper = (h: ClassifiedMember) => ({ ...h, nestedDepth: h.nestedDepth + 1 });
  return { ...m, runningHelpers: m.runningHelpers.map(deeper), waitingHelpers: m.waitingHelpers.map(deeper), doneHelpers: m.doneHelpers.map(deeper) };
};

/**
 * Unified single tree for a goal (parent task with subtasks): Root -> Running subtasks (+ recursive collabs) ->
 * collapsible Waiting branch (+ recursive collabs) -> collapsible Completed branch (green ✓) at the very bottom.
 * A subtask with subtasks of its own, a topic, is one node that opens them where it stands, in the same order.
 */
export function UnifiedGoalTree({ todo, row, rows, team, named, goal, asks, log, reading, place, now, lookup, agent, header, headerKey, footer }: UnifiedGoalTreeProps) {
  const lookOf = useLookOf();
  const { online } = useMission();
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
  // A topic with a slice that failed is as urgent as one that asks: both stay on top and open.
  const failedIn = (part: MissionRow) => Boolean(counts.get(part.id)?.failed);

  // Compute each open subtask's primary worker + recursive 3-tier collaborating sub-agents.
  const partMembers = useMemo(() => {
    const map = new Map<string, SubtaskMembers>();
    for (const part of everyPart) {
      if (part.group || !part.todo || part.place?.zone === "done") continue;
      const { state } = lookOf(part);
      const live = state === "live" || (state === "handed" && Boolean(part.goesOn));
      map.set(part.id, subtaskMembers(part.todo, todos, part, { asking: Boolean(part.asking), live, lookup }, machines));
    }
    return map;
  }, [everyPart, todos, lookOf, lookup, machines]);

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
  const urgentRank = (p: MissionRow) => {
    if (heldTier(p)) return 1;
    const { state } = lookOf(p);
    return state === "needs" || state === "failed" || failedIn(p) ? 0 : 1;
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

  // Completed collapsed by default unless no open work exists.
  const hasOpen = running.length + shownAgents.length + waiting.length > 0;
  const doneOpen = whole.includes(row.id) || !hasOpen;

  // Which topics open by themselves (anti-bloat, 5/20/100): every one with work under way while the tree is small, else
  // only one that asks or has failed, and the one with the Agent that has the middle of the page. A press stands.
  const all = partsOf(row, rows, online);
  const small = topics.filter((topic) => topic.place?.zone !== "done").length <= 2 && all.live + all.needs + all.failed <= 8;
  // A topic has that Agent while it is on one of its parts, unless that part is over and its tick seen; on a row of its
  // own beside them; or a finished helper in a fold the owner opened there. One that a part let go of opens nothing.
  const focus = agent && `${agent.mid}/${agent.sid}`;
  const hasFocus = (topic: MissionRow) => [topic, ...slicesOf(topic), ...topic.group!.agents].some((part) =>
    (part.place?.zone !== "done" || held.has(flipKey(part))) && isOn(part, agent)
    || whole.includes(`cdone:${part.id}`) && effectiveMembers.get(part.id)?.doneHelpers.some((h) => h.key === focus));
  const isOpen = (topic: MissionRow) => whole.includes(`grp-open:${topic.id}`) || !whole.includes(`grp-shut:${topic.id}`)
    && (waitsForOwner(topic) || failedIn(topic) || hasFocus(topic) || small && tiers.get(topic.id) === "run");
  const setTopic = (topic: MissionRow, open: boolean) => {
    setWhole(`grp-open:${topic.id}`, open);
    setWhole(`grp-shut:${topic.id}`, !open);
  };
  // The goal's Waiting fold goes by the same rule: open while the tree is small, else only where it holds the Agent that
  // has the middle of the page. A press stands.
  const waitOpen = whole.includes(`wait-open:${row.id}`) || !whole.includes(`wait:${row.id}`)
    && (small || waiting.some((part) => part.group ? hasFocus(part) : isOn(part, agent)));
  const setWait = (open: boolean) => {
    setWhole(`wait-open:${row.id}`, open);
    setWhole(`wait:${row.id}`, !open);
  };
  // In a topic a fold has a head only where something else stands over it, and then it starts shut.
  const foldsOf = (topic: MissionRow) => {
    const { running, waiting, over } = inside.get(topic.id)!, woken = topicAgents.get(topic.id)!;
    const waitHead = waiting.length > 0 && running.length + woken.length > 0;
    const doneHead = over.length > 0 && running.length + woken.length + waiting.length > 0;
    return { waitHead, doneHead, waitShown: !waitHead || whole.includes(`gwait:${topic.id}`), doneShown: !doneHead || whole.includes(`gdone:${topic.id}`) };
  };

  // Progressive render for long Completed lists (Section 5: first 16 rows in the press, the rest once settled;
  // under reduced motion or jsdom, render all rows immediately). "" is the tree's own list, a topic's id its own.
  const openLists = [...doneOpen && over.length ? [""] : [], ...topics.filter((topic) => isOpen(topic) && foldsOf(topic).doneShown && inside.get(topic.id)!.over.length).map((topic) => topic.id)];
  const [drawnWhole, setDrawnWhole] = useState<readonly string[]>(openLists);
  if (drawnWhole.some((key) => !openLists.includes(key))) setDrawnWhole(drawnWhole.filter((key) => openLists.includes(key)));
  const immediateAll = prefersReducedMotion() || !exitsPlay();
  const shownOf = (key: string, list: readonly MissionRow[]) => immediateAll || list.length <= DONE_FIRST_BATCH || drawnWhole.includes(key) ? list : list.slice(0, DONE_FIRST_BATCH);
  const handleSettled = () => {
    if (openLists.some((key) => !drawnWhole.includes(key))) setDrawnWhole(openLists);
  };
  const spacer = (list: readonly MissionRow[], shown: readonly MissionRow[]) =>
    shown.length < list.length && <div aria-hidden style={{ height: `${(list.length - shown.length) * DONE_ROW_ESTIMATE_PX}px` }} />;

  const hasWait = waiting.length > 0;
  const hasDone = over.length > 0;
  const hasAnyChildren = running.length + shownAgents.length > 0 || hasWait || hasDone;

  // Root identity: Supervisor Agent if assigned, else Main Conversation.
  const lead = team.checks?.agent ?? goal?.lead;
  const checksPart: AgentPart | undefined = team.checks ?? (lead ? { agent: lead, does: "", at: "waits", checks: true } : undefined);
  const leadComputer = checksPart ? machines.find((m) => m.id === checksPart.agent.machine_id)?.name ?? "" : "";
  const leadRuns = checksPart ? runsOn(checksPart.agent, lookup(checksPart.agent.machine_id, checksPart.agent.session_id), leadComputer) : undefined;
  const rootCurrent = Boolean(checksPart && agent?.mid === checksPart.agent.machine_id && agent.sid === checksPart.agent.session_id);

  // Collab fold helpers per subtask (collapsed by default inside crowded P1 goals).
  const isCollabWaitOpen = (partId: string) => whole.includes(`cwait:${partId}`);
  const isCollabDoneOpen = (partId: string) => whole.includes(`cdone:${partId}`);
  const hasAnyCollabFold = [...effectiveMembers.values()].some((m) => m.waitingHelpers.length > 0 || m.doneHelpers.length > 0);
  const hasExpandableBranches = hasWait || hasDone || hasAnyCollabFold || topics.length > 0;

  const handleExpandAll = () => {
    setWait(true);
    if (hasDone) setWhole(row.id, true);
    for (const topic of topics) {
      setTopic(topic, true);
      const { waitHead, doneHead } = foldsOf(topic);
      if (waitHead) setWhole(`gwait:${topic.id}`, true);
      if (doneHead) setWhole(`gdone:${topic.id}`, true);
    }
    for (const [partId, m] of effectiveMembers) {
      if (m.waitingHelpers.length) setWhole(`cwait:${partId}`, true);
      if (m.doneHelpers.length) setWhole(`cdone:${partId}`, true);
    }
  };
  const handleCollapseAll = () => {
    if (hasWait) setWait(false);
    setWhole(row.id, false);
    for (const topic of topics) {
      setTopic(topic, false);
      setWhole(`gwait:${topic.id}`, false);
      setWhole(`gdone:${topic.id}`, false);
    }
    for (const partId of effectiveMembers.keys()) {
      setWhole(`cwait:${partId}`, false);
      setWhole(`cdone:${partId}`, false);
    }
  };

  const collabSig = (p: MissionRow) => {
    const m = effectiveMembers.get(p.id);
    if (!m) return "";
    const r = m.runningHelpers.map((h) => h.key).join(",");
    const w = isCollabWaitOpen(p.id) ? `W:${m.waitingHelpers.map((h) => h.key).join(",")}` : `w:${m.waitingHelpers.length}`;
    const d = isCollabDoneOpen(p.id) ? `D:${m.doneHelpers.map((h) => h.key).join(",")}` : `d:${m.doneHelpers.length}`;
    return r || m.waitingHelpers.length || m.doneHelpers.length ? `[${r};${w};${d}]` : "";
  };

  // Key on what the root AND open subtask rows actually render so any height change (e.g. handed-in, verdict, lost wait
  // reason) triggers a smooth Glide transaction instead of a raw jump (G4).
  const rootSig = treeRootRenderKey({ todo, checks: checksPart, goal, asks, log, reading });
  const partHeightSig = (p: MissionRow, tier: "run" | "wait") => {
    const lk = lookOf(p);
    const baton = batonOf(p, lk.state, todos);
    const works = baton?.works ?? (held.has(p.id) ? ownerAgent(p.todo!) : undefined);
    const waitSub = tier === "wait"
      ? Boolean(p.place?.nudge ? waitLine(p.wait, now, t("cockpit.nudge")) : lk.why || (works && machines.find((m) => m.id === works.machine_id)?.online === false))
      : false;
    return `${p.id}${p.asking ? "!" : ""}${p.failed ? "x" : ""}${works || waitSub ? "+2" : ""}${collabSig(p)}`;
  };
  const rowSig = (p: MissionRow, tier: "run" | "wait"): string => {
    if (!p.group) return partHeightSig(p, tier);
    // shut, it is two lines until it is over and its tick has been seen, then one
    if (!isOpen(p)) return `grp:${p.id}:shut:${p.place?.zone}${held.has(flipKey(p)) ? ":held" : ""}`;
    const inner = inside.get(p.id)!, { waitShown, doneShown } = foldsOf(p);
    const list = (slices: readonly MissionRow[], at: "run" | "wait") => slices.map((s) => partHeightSig(s, at)).join(",");
    return `grp:${p.id}[${list(inner.running, "run")};${topicAgents.get(p.id)!.map((a) => a.id).join(",")};${waitShown ? `W:${list(inner.waiting, "wait")}` : `w:${inner.waiting.length}`};${doneShown ? `D:${inner.over.slice(0, DONE_FIRST_BATCH).map((s) => s.id).join(",")}` : `d:${inner.over.length}`}]`;
  };

  // Structural order string for Glide (excludes what is drawn after settling so offscreen rows 17..N mount cleanly).
  const order = [
    headerKey ?? "",
    rootSig,
    running.map((p) => rowSig(p, "run")).join(","),
    shownAgents.map((a) => `${a.id}:${a.afterClose ? "c" : ""}:${a.away ? "a" : ""}`).join(","),
    waitOpen ? `W:${waiting.map((p) => rowSig(p, "wait")).join(",")}` : `w:${waiting.length}`,
    doneOpen ? `D:${over.slice(0, DONE_FIRST_BATCH).map((p) => p.group ? rowSig(p, "wait") : p.id).join(",")}` : `d:${over.length}`,
  ].join("|");

  const doneCount = held.size ? over.length : over.filter((p) => !closedUndone(p.todo!)).length || over.length;
  const heldKeys = useMemo(() => new Set(held.keys()), [held]);
  /** What a shut fold or topic holds, so that a row travelling into it slips under its head. */
  const hiddenIn = (part: MissionRow): string[] => part.group ? [flipKey(part), ...slicesOf(part).map((s) => s.id), ...part.group.agents.map((a) => a.id)] : [part.id];

  const renderPart = (part: MissionRow, spot: Spot) => {
    const { tier, d, up, zone, last, divided } = spot;
    const m = tier === "done" ? undefined : effectiveMembers.get(part.id);
    const collabs = m && (m.runningHelpers.length || m.waitingHelpers.length || m.doneHelpers.length) ? m : undefined;
    const deepest = d === 3, branch = Boolean(collabs) && !deepest;
    return (
      <Fragment key={part.id}>
        <div
          data-flip={part.id}
          data-up={up}
          data-d={d}
          data-zone={zone}
          data-last={last && !(deepest && collabs) ? "" : undefined}
          data-elbow-y="10.5"
          className={cx("ut-u", ROW_CLASS[d], zone && d === 1 && "ut-run-row")}
        >
          {rails(spot.rails)}
          {divided && <span aria-hidden className="ut-divider" />}
          {branch && <span aria-hidden className="ut-child-stem" />}
          <TreePartRow
            part={part} tier={tier} now={now} agent={agent} lookup={lookup}
            freshDone={tier !== "done" && held.has(part.id)} hasChildBranch={branch}
          />
        </div>
        {collabs && (
          <CollabBranchUnits
            ownerId={part.id}
            taskTitle={part.title}
            members={deepest ? indented(collabs) : collabs}
            parentUp={deepest ? up : part.id}
            depth={deepest ? 3 : d === 2 ? 3 : 2}
            zone={zone}
            ancestorRails={deepest || last ? spot.rails : [...spot.rails, trunk(d)]}
            followed={deepest && !last}
            flat={spot.inTopic}
            waitOpen={isCollabWaitOpen(part.id)}
            doneOpen={isCollabDoneOpen(part.id)}
            onToggleWait={() => setWhole(`cwait:${part.id}`, !isCollabWaitOpen(part.id))}
            onToggleDone={() => setWhole(`cdone:${part.id}`, !isCollabDoneOpen(part.id))}
            agent={agent}
            online={online}
            now={now}
            heldDone={heldKeys}
          />
        )}
      </Fragment>
    );
  };

  const renderTopic = (topic: MissionRow, spot: Spot) => {
    const { tier, d, up, zone, last, divided } = spot;
    const key = flipKey(topic), open = isOpen(topic);
    const { running, waiting, over } = inside.get(topic.id)!, woken = topicAgents.get(topic.id)!;
    const { waitHead, doneHead, waitShown, doneShown } = foldsOf(topic);
    const childD = d === 1 ? 2 : 3;
    const childRails = last ? spot.rails : [...spot.rails, trunk(d)];
    const inner: Pick<Spot, "d" | "up" | "zone" | "rails" | "inTopic"> = { d: childD, up: key, zone, rails: childRails, inTopic: true };
    const shown = doneShown ? shownOf(topic.id, over) : [];
    const fold = (id: string, state: "waits" | "done", list: readonly MissionRow[], open: boolean, ends: boolean) => (
      <div key={id} data-flip={id} data-up={key} data-d={childD} data-zone={zone} data-last={ends ? "" : undefined} data-elbow-y="10.5" data-holds={open ? undefined : list.flatMap(hiddenIn).join(" ")} className="ut-u">
        {rails(childRails)}
        <FoldHead name={id} state={state} count={list.length} open={open} onToggle={() => setWhole(id, !open)} />
      </div>
    );
    const content = (
      <>
        {running.map((slice, i) => renderPart(slice, { ...inner, tier: "run", last: i === running.length - 1 && !woken.length && !waiting.length && !over.length }))}
        {woken.map(({ id, title, session, afterClose }, i) => (
          <div key={id} data-flip={id} data-up={key} data-d={childD} data-zone={zone} data-last={i === woken.length - 1 && !waiting.length && !over.length ? "" : undefined} data-elbow-y="10.5" className={cx("ut-u", ROW_CLASS[childD])}>
            {rails(childRails)}
            <TreeRewokenAgentRow {...session!} name={title} afterClose={afterClose} agent={agent} />
          </div>
        ))}
        {waitHead && fold(`gwait:${topic.id}`, "waits", waiting, waitShown, !waitShown && !over.length)}
        {waitShown && waiting.map((slice, i) => renderPart(slice, { ...inner, tier: "wait", last: i === waiting.length - 1 && !over.length }))}
        {doneHead && fold(`gdone:${topic.id}`, "done", over, doneShown, !doneShown)}
        {shown.map((slice, i) => renderPart(slice, { ...inner, tier: "done", last: i === over.length - 1 }))}
        {doneShown && spacer(over, shown)}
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
          data-trunk-start={!open && zone ? SHUT_TOPIC_PX : undefined}
          data-holds={open ? undefined : hiddenIn(topic).slice(1).join(" ")}
          className={cx("ut-u", ROW_CLASS[d], zone && d === 1 && "ut-run-row")}
        >
          {rails(spot.rails)}
          {divided && <span aria-hidden className="ut-divider" />}
          {open && <span aria-hidden className="ut-child-stem" />}
          <TreeGroupRow part={topic} open={open} tier={tier} counts={counts.get(topic.id)!} agent={agent} freshDone={held.has(key)} onToggle={() => setTopic(topic, !open)} />
        </div>
        {/* under a running topic its own sheet unrolls; inside a fold it lies on that fold's, as sheets do not nest */}
        {open && (zone ? <div data-sheet={key} data-zone={zone} className="ut-sheet">{content}</div> : content)}
      </Fragment>
    );
  };

  const renderRow = (part: MissionRow, spot: Spot) => part.group ? renderTopic(part, spot) : renderPart(part, spot);
  const shownDone = doneOpen ? shownOf("", over) : [];

  return (
    <section ref={treeRef} data-task-team aria-label={t("cockpit.team")}>
      <Glide tree order={order} onSettled={handleSettled} className="ut-tree">
        {header}
        <div className="ut-run-wrap mx-2" data-has-below={hasWait || hasDone ? "" : undefined}>
          <div data-ground="run" data-ground-box="" aria-hidden className="ut-ground" />
          <div data-flip="root" data-zone="run" data-d="0" data-trunk-x="15.5" data-trunk-start="30" className="ut-u">
            {hasAnyChildren && <span aria-hidden className="ut-root-stem" />}
            <TreeRoot
              todo={todo} checks={checksPart} goal={goal} asks={asks} log={log} reading={reading} place={place} now={now}
              named={named} busy={running.length > 0 || team.rows.some(({ at }) => at === "works")} current={rootCurrent}
              runs={leadRuns} lookup={lookup} online={online}
              onExpandAll={hasExpandableBranches ? handleExpandAll : undefined}
              onCollapseAll={hasExpandableBranches ? handleCollapseAll : undefined}
            />
          </div>

          {running.length + shownAgents.length > 0 ? (
            <div data-task-parts>
              {running.map((part, i) => renderRow(part, {
                tier: "run", d: 1, up: "root", zone: "run", rails: [], divided: i > 0,
                last: !hasWait && !hasDone && shownAgents.length === 0 && i === running.length - 1,
              }))}
              {shownAgents.map(({ id, title, session, afterClose }, i) => (
                <div key={id} data-flip={id} data-up="root" data-d="1" data-zone="run" data-last={!hasWait && !hasDone && i === shownAgents.length - 1 ? "" : undefined} data-elbow-y="10.5" className="ut-u ut-part-row ut-run-row">
                  {(running.length > 0 || i > 0) && <span aria-hidden className="ut-divider" />}
                  <TreeRewokenAgentRow {...session!} name={title} afterClose={afterClose} agent={agent} />
                </div>
              ))}
            </div>
          ) : (hasWait || hasDone) ? (
            <div data-flip="empty-run" data-up="root" data-d="1" data-zone="run" data-elbow-y="10.5" className="ut-u ut-empty-running">
              {t("cockpit.tree_no_running")}
            </div>
          ) : null}
        </div>

        {hasWait && (
          <>
            <div
              data-flip="wait"
              data-up="root"
              data-d="1"
              data-last={!hasDone ? "" : undefined}
              data-elbow-y="10.5"
              data-holds={waitOpen ? undefined : waiting.flatMap(hiddenIn).join(" ")}
              className="ut-u mx-2"
            >
              {waitOpen && <span aria-hidden className="ut-head-stem" />}
              <FoldHead name="wait" state="waits" count={waiting.length} open={waitOpen} anchor onToggle={() => setWait(!waitOpen)} />
            </div>
            {waitOpen && (
              <div data-sheet="wait" data-has-next={hasDone ? "" : undefined} data-task-parts className="ut-sheet mx-2">
                {waiting.map((part, i) => renderRow(part, { tier: "wait", d: 2, up: "wait", rails: hasDone ? [trunk(1)] : [], last: i === waiting.length - 1 }))}
              </div>
            )}
          </>
        )}

        {hasDone && (
          <>
            {hasOpen && (
              <div
                data-flip="done"
                data-up="root"
                data-d="1"
                data-last=""
                data-elbow-y="10.5"
                data-holds={doneOpen ? undefined : over.flatMap(hiddenIn).join(" ")}
                className="ut-u mx-2"
              >
                {doneOpen && <span aria-hidden className="ut-head-stem" />}
                <FoldHead name="done" state="done" count={doneCount} open={doneOpen} anchor more="over" onToggle={() => setWhole(row.id, !doneOpen)} />
              </div>
            )}
            {doneOpen && (
              <div data-sheet="done" data-task-over className="ut-sheet mx-2">
                {shownDone.map((part, i) => renderRow(part, { tier: "done", d: hasOpen ? 2 : 1, up: hasOpen ? "done" : "root", rails: [], last: i === shownDone.length - 1 }))}
                {spacer(over, shownDone)}
              </div>
            )}
          </>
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
}

/**
 * Unified single tree for a standalone or subtask page (`!group`):
 * Uses the exact same grammar as `UnifiedGoalTree` — unique Root (Supervisor Agent or Main Conversation) connected to
 * primary worker(s) and recursive 3-tier collaborating sub-agents (Running on top -> Waiting collapsible [open by default
 * here so all open/away helpers are immediately visible] -> Completed collapsible at the very bottom).
 */
export function UnifiedSingleTree({ todo, task, team, named, checked, asks, log, reading, place, now, online, lookup, agent, root, header, headerKey, footer }: UnifiedSingleTreeProps) {
  const { whole } = useCockpit();
  const todos = useScopedTodos();
  const machines = useStore((s) => s.machines);
  useModelLists();

  const treeRef = useRef<HTMLElement>(null);
  const members = useMemo(
    () => subtaskMembers(todo, todos, task, { asking: asks.length > 0, live: task.running || Boolean(task.goesOn), lookup }, machines),
    [todo, todos, task, asks.length, lookup, machines],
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
  const hasEndedWorkers = effective.endedWorkers.length > 0;
  const endedOpen = whole.includes(`ended:${todo.id}`);
  // In single-task focus view, waiting/idle/away helpers start expanded (1-click collapsible); completed helpers start collapsed.
  const collabWaitOpen = !whole.includes(`cwait-shut:${todo.id}`);
  const collabDoneOpen = whole.includes(`cdone:${todo.id}`);

  const checksPart = team.checks;
  const leadComputer = checksPart ? machines.find((m) => m.id === checksPart.agent.machine_id)?.name ?? "" : "";
  const leadRuns = checksPart ? runsOn(checksPart.agent, lookup(checksPart.agent.machine_id, checksPart.agent.session_id), leadComputer) : undefined;
  const rootCurrent = Boolean(checksPart && agent?.mid === checksPart.agent.machine_id && agent.sid === checksPart.agent.session_id);

  const hasExpandable = effective.waitingHelpers.length > 0 || effective.doneHelpers.length > 0 || hasEndedWorkers;
  const handleExpandAll = () => {
    setWhole(`cwait-shut:${todo.id}`, false);
    if (effective.doneHelpers.length) setWhole(`cdone:${todo.id}`, true);
    if (hasEndedWorkers) setWhole(`ended:${todo.id}`, true);
  };
  const handleCollapseAll = () => {
    if (effective.waitingHelpers.length) setWhole(`cwait-shut:${todo.id}`, true);
    setWhole(`cdone:${todo.id}`, false);
    setWhole(`ended:${todo.id}`, false);
  };

  const rootSig = treeRootRenderKey({ todo, checks: checksPart, asks, log, reading });
  const order = [
    headerKey ?? "",
    rootSig,
    effective.workers.map((w) => `${w.key}:${w.mark}:${w.row.failed ? "f" : ""}:${soleWorker && handedIn(todo) ? "h" : ""}`).join(","),
    effective.runningHelpers.map((h) => h.key).join(","),
    collabWaitOpen ? `W:${effective.waitingHelpers.map((h) => h.key).join(",")}` : `w:${effective.waitingHelpers.length}`,
    collabDoneOpen ? `D:${effective.doneHelpers.map((h) => h.key).join(",")}` : `d:${effective.doneHelpers.length}`,
    endedOpen ? `E:${effective.endedWorkers.map((w) => w.key).join(",")}` : `e:${effective.endedWorkers.length}`,
  ].join("|");

  const hasAnyChildren = effective.workers.length > 0 || hasCollabs || hasEndedWorkers || Boolean(root);
  const collabParentUp = soleWorker ? `worker:${soleWorker.key}` : "root";

  return (
    <section ref={treeRef} data-task-team aria-label={t("cockpit.team")}>
      <Glide tree order={order} className="ut-tree">
        {header}
        <div className="ut-run-wrap mx-2">
          <div data-ground="run" data-ground-box="" aria-hidden className="ut-ground" />
          <div data-flip="root" data-zone="run" data-d="0" data-trunk-x="15.5" data-trunk-start="30" className="ut-u">
            {hasAnyChildren && <span aria-hidden className="ut-root-stem" />}
            <TreeRoot
              todo={todo} checks={checksPart} asks={asks} log={log} reading={reading} place={place} now={now}
              named={named} busy={team.rows.some(({ at }) => at === "works")} current={rootCurrent}
              runs={leadRuns} lookup={lookup} online={online}
              onExpandAll={hasExpandable ? handleExpandAll : undefined}
              onCollapseAll={hasExpandable ? handleCollapseAll : undefined}
            />
          </div>

          <div data-task-people>
            {effective.workers.map((w, i) => {
              const attachCollabs = Boolean(soleWorker && w.key === soleWorker.key && hasCollabs);
              // without a sole worker the helpers hang on the root too, after the workers
              const isLast = (!hasCollabs || Boolean(soleWorker)) && !hasEndedWorkers && !root && i === effective.workers.length - 1;
              return (
                <div
                  key={w.key}
                  data-flip={`worker:${w.key}`}
                  data-up="root"
                  data-d="1"
                  data-zone="run"
                  data-last={isLast ? "" : undefined}
                  data-elbow-y="10.5"
                  className="ut-u"
                >
                  {attachCollabs && <span aria-hidden className="ut-child-stem" />}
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
                  />
                </div>
              );
            })}

            {hasCollabs && (
              <CollabBranchUnits
                ownerId={todo.id}
                taskTitle={todo.title}
                members={effective}
                parentUp={collabParentUp}
                depth={soleWorker ? 2 : 1}
                zone="run"
                ancestorRails={soleWorker && (hasEndedWorkers || root) ? ["var(--ut-x0)"] : []}
                followed={!soleWorker && (hasEndedWorkers || Boolean(root))}
                waitOpen={collabWaitOpen}
                doneOpen={collabDoneOpen}
                onToggleWait={() => setWhole(`cwait-shut:${todo.id}`, collabWaitOpen)}
                onToggleDone={() => setWhole(`cdone:${todo.id}`, !collabDoneOpen)}
                agent={agent}
                online={online}
                now={now}
                heldDone={heldKeys}
              />
            )}
          </div>

          {hasEndedWorkers && (
            <>
              <div
                data-flip={`ended:${todo.id}`}
                data-up="root"
                data-d="1"
                data-zone="run"
                data-last={!root ? "" : undefined}
                data-elbow-y="10.5"
                data-holds={endedOpen ? undefined : effective.endedWorkers.map((w) => `worker:${w.key}`).join(" ")}
                className="ut-u"
              >
                {endedOpen && <span aria-hidden className="ut-head-stem" />}
                <button
                  type="button"
                  data-team-ended
                  data-rail-stop
                  aria-expanded={endedOpen}
                  onClick={() => setWhole(`ended:${todo.id}`, !endedOpen)}
                  className="ut-branch-head"
                  data-tone="done"
                >
                  <span data-head-lit aria-hidden />
                  <span data-trunk-anchor="" className="ut-node-mark"><Mark calm state="done" /></span>
                  <span data-flip-title className="flex items-center gap-1.5">
                    <span>{t("todos.workers_closed", { count: effective.endedWorkers.length })}</span>
                  </span>
                  <Chevron open={endedOpen} from="down" />
                </button>
              </div>
              {endedOpen && (
                <div data-sheet={`ended:${todo.id}`} data-has-next={root ? "" : undefined} data-task-ended data-zone="run" className="ut-sheet">
                  {effective.endedWorkers.map((w, i) => (
                    <div
                      key={w.key}
                      data-flip={`worker:${w.key}`}
                      data-up={`ended:${todo.id}`}
                      data-d="2"
                      data-zone="run"
                      data-last={i === effective.endedWorkers.length - 1 ? "" : undefined}
                      data-elbow-y="10.5"
                      className="ut-u"
                    >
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
              )}
            </>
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
