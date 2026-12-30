// The right column: every task, or one of them, and what stands on that. It stands beside the page, floats at its right edge where
// there is no room for it, and is a page of its own on a phone, always on the ground of the sides. What it shows is the history
// entry's to say (lib/entry.ts).
import { Suspense, useEffect, useId, useRef, useState } from "react";
import { t } from "../../i18n";
import { getCockpit } from "../../lib/cockpit";
import { goBack, overlayDepth } from "../../lib/back-close";
import { isChosen, stagedAction } from "../../lib/decision-batch";
import { useAway } from "../../lib/decision-echo";
import { address, type Column } from "../../lib/entry";
import { lazyPage } from "../../lib/lazy-page";
import type { MissionNeed } from "../../lib/mission";
import { panelLabel } from "../../lib/page-name";
import { backTo, chatBeside, inspectedSession, leaveColumn, showAllTasks } from "../../lib/panel";
import { useRoomName } from "../../lib/rooms";
import { EDITABLE, registerShortcut } from "../../lib/shortcuts";
import { getSession, getState, withTaskRows } from "../../lib/store";
import { cx, Loading } from "../../ui/atoms";
import { returnFocus, useEscapeClose } from "../../ui/overlay";
import { CLEAR_OF_EDGE, EmptyHead, PageBar, PHONE_PAGE, type Bar } from "../../ui/PageHead";
import { RailResize } from "../ColumnResize";
import { PageBoundary } from "../PageBoundary";
import { PanelBody, panelName, PanelPage } from "../SidePanel";
import { ColumnTurn, enter } from "./ColumnTurn";
import { useMissionPart } from "./mission-context";
import { leaveRail, MissionRail } from "./MissionRail";
import { DEPTH, play } from "./motion";
import type { AgentRef } from "./rail-context";
import { revealNeed } from "./reveal-need";

const TaskPage = lazyPage(() => import("./TaskBrief").then((m) => m.TaskPage), { routes: ["todos"] });
const AgentInspector = lazyPage(() => import("./AgentInspector").then((m) => m.AgentInspector));
const ChatTasks = lazyPage(() => import("../people/ChatTasks").then((m) => m.ChatTasks));
const ChatPeek = lazyPage(() => import("../people/ChatPeek").then((m) => m.ChatPeek));
const nears = {
  onPointerEnter: () => { void TaskPage.preload().catch(() => {}); void AgentInspector.preload().catch(() => {}); },
  onFocus: () => { void TaskPage.preload().catch(() => {}); void AgentInspector.preload().catch(() => {}); },
};

/** The key that goes to the open question, and from there on to the next one with no answer chosen, round and round (all
 *  chosen: to the next one); it does nothing while none waits. It reads the mission here, so that a count that moves draws
 *  nothing else. */
export function NeedShortcut() {
  const waiting = useRef<readonly MissionNeed[]>([]), away = useAway();
  waiting.current = useMissionPart((mission) => mission.needs).filter(({ action }) => !away(action));
  useEffect(() => registerShortcut("next-need", () => {
    const needs = waiting.current;
    // the floating column gives way to the question; a dialog and the palette are answered or left first
    if (!needs.length || document.querySelector("[role=dialog][aria-modal=true]:not([data-rail]), [data-shortcut-layer]")) return false;
    const open = Math.max(0, needs.findIndex((need) => need.key === getCockpit().openNeed));
    const onIt = Boolean(document.activeElement?.closest("[data-decision-dock]"));
    const sessionOf = withTaskRows(getSession, getState().taskRows);
    const chosen = ({ action }: MissionNeed) => {
      const card = stagedAction(action, (ix) => sessionOf(ix.machine_id, ix.session_id));
      return Boolean(card && isChosen(card));
    };
    let to = open;
    if (onIt || chosen(needs[open])) {
      const after = needs.map((_, i) => (open + 1 + i) % needs.length);
      to = after.find((i) => !chosen(needs[i])) ?? after[0];
    }
    revealNeed(needs[to].key);
  }), []);
  return null;
}

/** What the column's own bar says: from a panel to inspector/task/list, from inspector to its task/list,
 *  from a prerequisite or cross-goal jump back to the task that opened it, from a part to its goal,
 *  from a task to the list of all, from a shared chat to what it was opened from. */
function useBar(column: Column, agent?: AgentRef, chat?: string): Bar {
  const { task, inspector, panel, was } = column, beside = chatBeside(column, chat);
  const besideName = useRoomName(beside?.id ?? ""), wasName = useRoomName(was?.chat?.id ?? "");
  const from = !was?.panel && !was?.inspector && !was?.chat ? was?.task ?? undefined : undefined;
  const [title, goal, fromTitle] = useMissionPart(({ tasks }) => {
    const todo = tasks.get(task?.id ?? "")?.todo;
    return [
      todo?.title ?? task?.title,
      todo?.part_of === todo?.id ? undefined : tasks.get(todo?.part_of ?? "")?.todo,
      from ? tasks.get(from.id)?.todo?.title ?? from.title : undefined,
    ] as const;
  });
  const all = t("cockpit.palette_tasks");
  const live = t("cockpit.inspector_title");
  const chatPage = (view: "peek" | "tasks", name: string) => view === "tasks" ? t("rooms-tasks.tasks_in_chat") : name || t("rooms-tasks.chat");
  if (panel) {
    const shared = column.chat, onInspector = !shared && inspectedSession({ task, inspector }, agent);
    return {
      name: panelLabel(panel),
      under: shared ? chatPage(shared.view, besideName) : onInspector ? live : task ? title || t("assistant-tasks.task_fallback") : all,
      back: () => backTo({ task, ...(inspector && { inspector }), ...(shared && { chat: shared }) }),
    };
  }
  if (beside) {
    const tasks = beside.view === "tasks";
    if (beside.goal) return { name: t("rooms-tasks.tasks_in_chat"), under: t("rooms-tasks.tasks_in_chat"), back: () => goBack() };
    // the chat's own tasks lead to all of them; anything else leads back to what it was opened from
    const under = was?.chat ? chatPage(was.chat.view, wasName) : was?.inspector ? live : was?.task ? fromTitle || t("assistant-tasks.task_fallback")
      : tasks ? t("rooms-tasks.all_tasks") : all;
    return {
      name: chatPage(beside.view, besideName),
      under,
      back: tasks && !was?.chat && !was?.task && !was?.inspector ? showAllTasks : () => backTo(was ?? { task: null }),
    };
  }
  if (inspectedSession(column, agent)) {
    return {
      name: live,
      under: task ? title || t("assistant-tasks.task_fallback") : all,
      back: () => backTo({ task: task ?? null }),
    };
  }
  if (!task) return { name: all };
  if (was?.chat && !goal) return { name: title ?? "", under: was.chat.view === "peek" ? chatPage("peek", wasName) : all, back: () => backTo(was) };
  if (from && from.id !== task.id && from.id !== goal?.id) {
    return { name: title ?? "", under: fromTitle || t("assistant-tasks.task_fallback"), backTask: from.id, back: () => backTo({ task: from }) };
  }
  return { name: title ?? "", under: goal?.title ?? all, backTask: goal?.id, back: () => backTo({ task: goal ? { id: goal.id, title: goal.title } : null }) };
}

/** `chat`: the shared chat that has the middle. */
interface RailProps { column: Column; agent?: AgentRef; chat?: string }

/** One page of the column. `bar`: a phone's, which leads where the history does. `hidden`: it is there, out of sight. */
export function ColumnPage({ column, agent, chat, bar, hidden }: RailProps & { bar?: Bar | null; hidden?: boolean }) {
  const own = useBar(column, agent, chat), { task, panel, over = 0, at } = column;
  const beside = chatBeside(column, chat), inspecting = beside ? undefined : inspectedSession(column, agent);
  const page = panel ? panelName(panel) : beside ? `chat:${beside.id}:${beside.view}` : inspecting ? `inspector:${inspecting.mid}/${inspecting.sid}` : task?.id ?? "list";
  const body = (
    <PageBoundary bar page={page}>
      <Suspense fallback={<><EmptyHead /><div className="flex flex-1 items-center justify-center"><Loading /></div></>}>
        {panel ? <PanelBody panel={panel} />
          : beside ? beside.view === "tasks" ? <ChatTasks key={beside.id} room={beside.id} goal={beside.goal} agent={agent} /> : <ChatPeek key={beside.id} room={beside.id} />
          : inspecting ? <AgentInspector agent={inspecting} task={task} /> : task ? <TaskPage id={task.id} title={task.title} agent={agent} /> : <MissionRail agent={agent} className="flex flex-1" />}
      </Suspense>
    </PageBoundary>
  );
  return (
    <PageBar.Provider value={bar ?? own}>
      <ColumnTurn page={page} depth={over} at={at} beside={bar ? null : address()}>{panel ? <PanelPage hidden={hidden}>{body}</PanelPage> : body}</ColumnTurn>
    </PageBar.Provider>
  );
}

/** Beside the page, as wide as its left edge was dragged and no wider than leaves the page its least (lib/layout.ts). */
export function StandingRail({ column, agent, chat }: RailProps) {
  const id = useId();
  const beside = chatBeside(column, chat), inspecting = beside ? undefined : inspectedSession(column, agent);
  const onKeyDown = (e: React.KeyboardEvent) => {
    // a session and a quick look into a chat are left by Escape, a look not from a field written in
    const leaves = inspecting || beside?.view === "peek" && !(e.target as Element).closest(EDITABLE);
    if (e.key === "Escape" && !e.defaultPrevented && leaves && column.was && !document.querySelector("[role=dialog],[role=menu]")) {
      e.preventDefault();
      e.stopPropagation();
      backTo(beside ? column.was : { task: column.task ?? null });
      return;
    }
    leaveRail(e);
  };
  return <div {...nears} id={id} data-rail="standing" data-task={inspecting || beside ? undefined : column.task?.id} onKeyDown={onKeyDown} className="relative flex w-[var(--column-w,372px)] min-w-75 flex-col border-l border-line bg-canvas">
    <ColumnPage column={column} agent={agent} chat={chat} />
    <RailResize column={id} />
  </div>;
}

/** Over the page for now: at its right edge, or on a phone all of the screen (`bar`: its), where the page under it takes no input.
 *  It takes the keyboard with it and gives it back. Esc is the way the history goes. */
export function FloatingRail({ column, agent, chat, bar, connection }: RailProps & { bar: Bar | null; connection?: React.ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const [opener] = useState(() => document.activeElement);
  const { panel } = column, phone = bar !== null;
  const beside = chatBeside(column, chat), inspecting = beside ? undefined : inspectedSession(column, agent);
  const chatName = useRoomName(beside?.id ?? "");
  useEscapeClose(!panel, () => goBack(1 + overlayDepth()));
  useEffect(() => {
    const el = box.current!;
    enter(el.querySelector<HTMLElement>("[data-column-page]") ?? el);
    return () => {
      // On a phone, let the page underneath become visible again before restoring focus.
      const restore = () => returnFocus(el, opener, () => document.querySelector<HTMLElement>("[data-strip-message]")?.focus({ preventScroll: true }));
      const reveal = phone && opener?.closest("main")?.getAnimations?.().find((a) => a instanceof CSSTransition && a.transitionProperty === "visibility");
      if (reveal) void reveal.finished.then(restore, restore);
      else restore();
    };
  }, [opener, phone]);
  useEffect(() => {
    if (phone) return;
    play(box.current, [{ opacity: 0, transform: "translateX(24px)" }, { opacity: 1, offset: .4 }, { opacity: 1, transform: "none" }], DEPTH);
    const down = (e: PointerEvent) => {
      const at = e.target as Element;
      // a dialog or a menu opened from it stands over it: a press there leaves it where it is
      if (!box.current?.contains(at) && !at.closest("[data-rail-toggle], [data-context-value], [role=dialog], [role=menu]")) leaveColumn();
    };
    document.addEventListener("pointerdown", down);
    return () => document.removeEventListener("pointerdown", down);
  }, [phone]);
  return (
    <div {...nears} ref={box} data-rail={phone ? "page" : "floating"} data-task={inspecting || beside ? undefined : column.task?.id} role="dialog" aria-modal={phone || undefined}
      aria-label={panel ? panelLabel(panel) : beside ? beside.view === "tasks" ? t("rooms-tasks.tasks_in_chat") : chatName || t("rooms-tasks.chat") : inspecting ? t("cockpit.inspector_title") : t("cockpit.rail")} tabIndex={-1}
      className={phone ? cx("z-30 bg-canvas!", PHONE_PAGE, (panel || !column.task || inspecting) && beside?.view !== "peek" && CLEAR_OF_EDGE)
        : cx("absolute top-14 right-3 bottom-3 z-20 flex max-w-[calc(100%-24px)] flex-col overflow-hidden rounded-[18px] bg-canvas shadow-sheet outline-none", panel ? "w-130" : "w-93")}>
      {connection}
      <ColumnPage column={column} agent={agent} chat={chat} bar={bar} />
    </div>
  );
}
