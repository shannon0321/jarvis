// @vitest-environment jsdom
// Cross-goal prerequisite navigation in the right column (RailHost.tsx + ColumnTurn.tsx): `<` returns directly to the
// originating waiting task and restores its scroll position and keyboard focus, while Goal -> child and list -> root keep
// their existing `< Goal` and `< Tasks` navigation.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: query.includes("reduced-motion"), media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { t } from "../../i18n";
import { setWhole } from "../../lib/cockpit";
import { useColumn } from "../../lib/entry";
import { getState, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "./mission-context";
import { ColumnPage } from "./RailHost";
import "./TaskBrief";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-12-01T10:00:00.000Z";
const task = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({ id, title, origin: "main", created_at: at, updated_at: at, agents: [], view: todoView("agent_running"), ...patch }) as Todo;
const session = (sid: string, title: string): Session => ({ machine_id: "mac", session_id: sid, title, cwd: "/w", status: "working", state: "working", updated_at: at }) as Session;

function RailHarness() {
  const col = useColumn();
  return <ColumnPage column={col} />;
}

let host: HTMLDivElement;
let root: Root;

const settle = async () => {
  for (let i = 0; i < 4; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); });
};
const click = async (el: Element) => {
  await act(async () => { (el as HTMLElement).focus(); (el as HTMLElement).click(); });
  await settle();
};
const backBtn = () => host.querySelector<HTMLButtonElement>("[data-page-back]");

beforeEach(() => {
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.endsWith("/repositories") ? { schema_version: 1, manager: "assistant", todo_id: "x", revision: 1, repositories: [] } : {})));
  const goal = task("goal_w", "发布扩展平台 Wave 2", { view: todoView("agent_running", { steps: { done: 0, total: 1, running: 1 } }) });
  const prereq = task("step_s54", "① 实现 S5.4 入站接缝与钩子评估", { part_of: "goal_w", agents: [{ machine_id: "mac", session_id: "s1", linked_at: at }] });
  const waitingTask = task("solo_wait", "同步上线公告", {
    view: todoView("parked", { reason: "queued", next_actor: "system", waiting_on: [{ id: "step_s54", title: "① 实现 S5.4 入站接缝与钩子评估", parent: "发布扩展平台 Wave 2" }], wait: { kind: "task", what: "① 实现 S5.4 入站接缝与钩子评估", since: at } }),
  });
  Object.assign(getState(), {
    assistant: { machine_id: "mac", main: "main", conversations: [] },
    todos: [goal, prereq, waitingTask],
    todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
    machines: [{ id: "mac", name: "MacBook", online: true }],
    sessions: { mac: [session("s1", "S5.4 Worker")] },
    interactions: [],
  });
  for (const id of ["active", "waiting"]) setWhole(id, true);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  for (const id of ["active", "waiting"]) setWhole(id, false);
  history.replaceState(null, "", "/");
  reset();
  vi.unstubAllGlobals();
});

async function mount() {
  await act(async () => root.render(<MissionProvider><RailHarness /></MissionProvider>));
  await settle();
}

describe("RailHost + ColumnTurn cross-goal Back navigation", () => {
  it("returns directly from a cross-goal prerequisite to the originating waiting task, restoring scrollTop and focus on its blocker row", async () => {
    await mount();
    // Open the waiting root task from the list; its `<` points to Tasks
    await click(host.querySelector('[data-rail-task="solo_wait"]')!);
    expect(backBtn()!.textContent).toBe(t("cockpit.palette_tasks"));

    // Scroll down before jumping into the cross-goal prerequisite
    const scroller = host.querySelector<HTMLElement>("[data-task-scroll]")!;
    scroller.scrollTop = 148;
    const blocker = host.querySelector<HTMLButtonElement>('[data-blocker="task:step_s54"]')!;
    await click(blocker);

    // On step_s54 (whose part_of is goal_w), `<` points back to solo_wait instead of goal_w
    expect(host.querySelector("h2")!.textContent).toBe("① 实现 S5.4 入站接缝与钩子评估");
    expect(backBtn()!.textContent).toBe("同步上线公告");

    // Clicking `<` pops back to solo_wait, restores scrollTop and focuses the originating blocker row
    await click(backBtn()!);
    expect(host.querySelector("h2")!.textContent).toBe("同步上线公告");
    expect(backBtn()!.textContent).toBe(t("cockpit.palette_tasks"));
    expect(host.querySelector<HTMLElement>("[data-task-scroll]")!.scrollTop).toBe(148);
    expect(document.activeElement).toBe(host.querySelector('[data-blocker="task:step_s54"]'));
  });

  it("restores scrollTop and focus to the Line 2 waiting button when returning from a cross-goal prerequisite opened directly from the list", async () => {
    await mount();
    const listScroll = host.querySelector<HTMLElement>("[data-rail-scroll]")!;
    listScroll.scrollTop = 92;
    const waitRow = host.querySelector<HTMLButtonElement>('[data-wait-row="step_s54"]')!;
    await click(waitRow);

    // Opened from the list (no originating task): step_s54 keeps its normal `< Goal` navigation
    expect(host.querySelector("h2")!.textContent).toBe("① 实现 S5.4 入站接缝与钩子评估");
    expect(backBtn()!.textContent).toBe("发布扩展平台 Wave 2");

    // Browser Back returns to the list with scrollTop and focus on `[data-wait-row="step_s54"]`
    await act(async () => {
      const done = new Promise((r) => addEventListener("popstate", r, { once: true }));
      history.back();
      await done;
    });
    await settle();
    expect(host.querySelector<HTMLElement>("[data-rail-scroll]")!.scrollTop).toBe(92);
    expect(document.activeElement).toBe(host.querySelector('[data-wait-row="step_s54"]'));
  });

  it("keeps normal Goal -> child `< Goal` and root `< Tasks` navigation unchanged", async () => {
    await mount();
    await click(host.querySelector('[data-rail-task="goal_w"]')!);
    expect(backBtn()!.textContent).toBe(t("cockpit.palette_tasks"));
    await click(host.querySelector('[data-rail-task="step_s54"]')!);
    expect(backBtn()!.textContent).toBe("发布扩展平台 Wave 2");
    await click(backBtn()!);
    expect(host.querySelector("h2")!.textContent).toBe("发布扩展平台 Wave 2");
    expect(document.activeElement).toBe(host.querySelector('[data-rail-task="step_s54"]'));
  });
});
