// Going to a task or to an Agent. A task turns the right column (lib/panel.ts), an Agent takes the middle of the page, and
// neither moves the other: the entry they are left from says how it was (lib/entry.ts), so Back is there again. The main chat
// keeps its own place meanwhile (views/chat/chat-scroll-place.ts).
import { useSyncExternalStore } from "react";
import { goBack } from "./back-close";
import { column, entriesOver, onSidebar, underEntry, withColumn } from "./entry";
import { getFeedState } from "./feed";
import { expandSidebarColumn } from "./layout";
import { flashLit } from "./lit";
import { leaveColumn, panelHeld, turnColumn } from "./panel";
import { navigate, routeAt, routePath, type Route } from "./router";
import { getState, type State } from "./store";
import { followSubagentLink } from "./subagent-link";
import type { Session } from "./types";

/** The state of an entry whose link leads to this very session, not to the conversation its row is listed under. */
const SESSION = "handoffSession";
export const directly = (to: Extract<Route, { name: "session" }>): Record<string, unknown> => ({ [SESSION]: routePath(to) });
export const isDirectHandoff = (route: Extract<Route, { name: "session" }>): boolean =>
  (history.state as Record<string, unknown> | null)?.[SESSION] === routePath(route);

/** Down to Main in one step, whatever lies over it. False where it does not lie under this page. */
export function goHome(): boolean {
  if (panelHeld(goHome)) return true;
  const main = routeAt(location.href)?.name === "persona" ? 0 : underEntry()?.main, over = entriesOver();
  if (main === undefined || !(main + over)) return false;
  goBack(main + over);
  return true;
}

/** Brings Main into the middle. The column stays as it stands beside it; one that lies over it makes room, and so does a phone's sidebar. */
export function showMain() {
  if (routeAt(location.href)?.name !== "persona") navigate({ name: "persona" }, false, withColumn({ task: column().task }));
  else if (onSidebar()) goBack(entriesOver());
  else if (document.querySelector("[data-rail]:not([data-rail=standing])")) leaveColumn();
}

/** Back to what this page was opened from, whatever was opened on it since. */
export function leavePage() {
  if (panelHeld(leavePage)) return;
  const under = underEntry();
  if (under) goBack(under.steps + entriesOver());
  else navigate({ name: "persona" });
}

/** How long a task that is on the screen already stays lit when it is asked for. */
const POINTED_MS = 1800;

/** Turns the right column to a task. One that stands there already is pointed out. `title`: what it is called where it was named. */
export function openTask(id: string, title = "") {
  if ([...document.querySelectorAll<HTMLElement>("[data-rail]")].some((el) => el.dataset.task === id && !el.inert)) return flashLit(id, POINTED_MS);
  turnColumn({ id, title: getState().todos.find((x) => x.id === id)?.title.trim() ?? title });
}

/** Goes to an Agent as a click on its row in the sidebar does: its conversation takes the middle, and its row there is lit and in
 *  sight. */
export function openAgent(mid: string, sid: string, state: Record<string, unknown> | null = null) {
  navigate({ name: "session", mid, sid: followSubagentLink(mid, sid) }, false, state);
}

/** The same from the right column, which stays where it is. */
export const openAgentBeside = (mid: string, sid: string) => openAgent(mid, sid, withColumn({ task: column().task ?? null }));

// ── the sidebar, asked from elsewhere ────────────────────

const openDrawerListeners = new Set<() => void>();

/** The sidebar's column registers here, so that a page's own button opens its drawer on a narrow screen. */
export function onOpenSidebarDrawer(listener: () => void): () => void {
  openDrawerListeners.add(listener);
  return () => { openDrawerListeners.delete(listener); };
}

/** Opens the sidebar: its column on a wide screen, the drawer on a narrow one. */
export function showSidebar(): void {
  expandSidebarColumn();
  openDrawerListeners.forEach((open) => open());
}

export interface DispatchMessageTarget {
  mid: string;
  sid: string;
  todoId?: string;
  planId?: string;
  feedItemId?: string;
  seq: number;
}

let pendingDispatchJump: DispatchMessageTarget | null = null;
let dispatchJumpSeq = 0;
const dispatchJumpListeners = new Set<() => void>();

function notifyDispatchJump() {
  dispatchJumpListeners.forEach((listener) => listener());
}

/** Resolves the main-chat dispatch target for a sidebar agent session, or null if it has no known dispatch origin. */
export function findDispatchTarget(
  s: Pick<Session, "machine_id" | "session_id" | "todo" | "completed_todo" | "started_by_persona">,
  state: State = getState(),
  feedState = getFeedState(),
): Omit<DispatchMessageTarget, "seq"> | null {
  const main = state.assistant?.main;
  if (!main) return null;
  const linkedTodo =
    (s.todo?.id ? state.todos.find((td) => td.id === s.todo!.id) : undefined)
    ?? (s.completed_todo?.id ? state.todos.find((td) => td.id === s.completed_todo!.id) : undefined)
    ?? state.todos.find((td) => (td.agents ?? []).some((a) => a.machine_id === s.machine_id && a.session_id === s.session_id));
  const todoId = linkedTodo?.id ?? s.todo?.id ?? s.completed_todo?.id;
  if (!todoId && !s.started_by_persona) return null;

  const planId = linkedTodo?.plan_id
    ?? (todoId
      ? Object.values(feedState.plans).find((p) =>
          p.conversation === main && p.tasks.some((task) => task.todo_id === todoId || task.reuse_todo === todoId),
        )?.id
      : undefined);
  const feed = feedState.feeds[main] ?? [];
  const feedItem =
    feed.find((item) => item.kind === "routed" && item.body?.new_agent === s.session_id)
    ?? (planId ? feed.find((item) => item.kind === "plan" && item.ref === planId) : undefined)
    ?? (todoId ? feed.find((item) => item.kind === "task" && item.ref === todoId) : undefined);

  return {
    mid: s.machine_id,
    sid: s.session_id,
    ...(todoId ? { todoId } : {}),
    ...(planId ? { planId } : {}),
    ...(feedItem ? { feedItemId: feedItem.id } : {}),
  };
}

/** Navigates back to Main Chat and signals ChatView to scroll to and highlight the message/card that dispatched `s`. */
export function jumpToDispatchMessage(s: Pick<Session, "machine_id" | "session_id" | "todo" | "completed_todo" | "started_by_persona">): boolean {
  const found = findDispatchTarget(s);
  if (!found) return false;
  pendingDispatchJump = { ...found, seq: ++dispatchJumpSeq };
  notifyDispatchJump();
  showMain();
  return true;
}

export function useDispatchMessageJump(): DispatchMessageTarget | null {
  return useSyncExternalStore(
    (listener) => {
      dispatchJumpListeners.add(listener);
      return () => { dispatchJumpListeners.delete(listener); };
    },
    () => pendingDispatchJump,
    () => pendingDispatchJump,
  );
}

export function consumeDispatchMessageJump(seq: number) {
  if (pendingDispatchJump?.seq !== seq) return;
  pendingDispatchJump = null;
  notifyDispatchJump();
}
