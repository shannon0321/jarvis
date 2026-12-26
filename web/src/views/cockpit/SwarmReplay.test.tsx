// @vitest-environment jsdom
// The manager's own answer for a goal of two topics and a subtask of its own, through the mission to the list and the
// goal's page. testdata/three-level-swarm.json is GET /api/v1/todos?rows=1 as the manager wrote it after task_plan made the
// topics with `group` (open), and again once one topic's subtasks were closed and live and the manager had closed the topic
// (closed). The sessions and the question stand in for what the hub pushes beside it.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import replay from "../../../testdata/three-level-swarm.json";
import { partsOf } from "../../lib/baton";
import { getCockpit, setWhole } from "../../lib/cockpit";
import type { Mission } from "../../lib/mission";
import { getState, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { Interaction, Session } from "../../lib/types";
import { partWords } from "./BatonLine";
import { useMission } from "./mission-context";
import { MissionProvider } from "./mission-context";
import { MissionRail } from "./MissionRail";
import { TaskPage } from "./TaskBrief";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Snapshot = { todos: Todo[]; counts: { open: number; sections: Record<string, number> } };
const before = replay.open as unknown as Snapshot, after = replay.closed as unknown as Snapshot;
const named = (snapshot: Snapshot, title: string) => snapshot.todos.find((todo) => todo.title === title)!;
const swarm = named(before, "Release train").id;

/** What the hub says of the Agents beside the list, and the question the one that asks has open. */
function hub({ todos }: Snapshot) {
  const sessions = todos.flatMap((todo) => (todo.agents ?? []).map((a) => {
    const state = todo.view?.asks?.length ? "needs_you" : todo.done_at || a.source === "leader" ? "idle" : "working";
    return { machine_id: a.machine_id, session_id: a.session_id, title: a.title, cwd: a.cwd, agent: a.agent, state, status: state, updated_at: todo.updated_at } as Session;
  }));
  const interactions = todos.flatMap((todo) => (todo.view?.asks ?? []).map((ask) => ({
    id: ask.interaction, kind: "question", machine_id: todo.agents![0].machine_id, session_id: todo.agents![0].session_id, created_at: todo.updated_at,
    questions: [{ question: "Which accent should the badges use?" }],
  }) as Interaction));
  return { sessions, interactions };
}

let host: HTMLDivElement, root: Root, mission: Mission;
const Read = () => { mission = useMission(); return null; };
const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
const show = async (snapshot: Snapshot, page?: string) => {
  const { sessions, interactions } = hub(snapshot);
  Object.assign(getState(), { assistant: { machine_id: "server", main: "conv1", conversations: [] }, todos: snapshot.todos, todosLoaded: true, todosSupported: true, todosError: null,
    conn: "online", loaded: true, machines: [{ id: "box", name: "box", online: true }], sessions: { box: sessions }, interactions });
  await act(async () => root.render(<MissionProvider><Read />{page ? <TaskPage key={page} id={page} title="" /> : <MissionRail />}</MissionProvider>));
  await settle();
};
const q = <T extends HTMLElement = HTMLElement>(sel: string) => host.querySelector<T>(sel);
const rows = () => [...host.querySelectorAll<HTMLElement>("[data-rail-task]")].map((el) => el.dataset.railTask);
const topics = () => [...host.querySelectorAll<HTMLElement>("[data-group-node]")].map((el) => [el.querySelector(".ck-title")!.textContent, el.querySelector("button")!.getAttribute("aria-expanded")]);
/** The mission's count of a goal or topic beside the manager's own (`view.steps`): the same done, running and total. */
const counts = (snapshot: Snapshot, title: string) => {
  const todo = named(snapshot, title), { total, done, running = 0 } = todo.view!.steps!, group = mission.tasks.get(todo.id)!.group!;
  expect([title, group.total, group.done, group.running]).toEqual([title, total, done, running]);
  return { needs: group.needs, waiting: group.waiting };
};

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(Math.max(...after.todos.map((todo) => Date.parse(todo.updated_at))) + 60_000);
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.endsWith("/repositories") ? { schema_version: 1, manager: "assistant", todo_id: url.split("/").at(-2), revision: 1, repositories: [] } : {})));
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  for (const name of getCockpit().whole) setWhole(name, false);
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("a three-level goal as the manager answers it", () => {
  it("lists the goal alone, counts it as the manager does, and keeps the asking part one question", async () => {
    await show(before);
    expect([mission.active.map((row) => row.id), rows()]).toEqual([[swarm], [swarm]]);
    // one for the owner, one request at work: what the manager counts beside the list
    expect([mission.needs.map((need) => need.todo?.title), before.counts.sections.needs_you, before.counts.sections.working]).toEqual([["VC-3"], mission.needs.length, mission.active.length]);
    expect(counts(before, "Release train")).toEqual({ needs: 1, waiting: 2 });
    expect(counts(before, "Visual Polish")).toEqual({ needs: 1, waiting: 1 });
    expect(counts(before, "Inbox")).toEqual({ needs: 0, waiting: 1 });
    const goal = mission.tasks.get(swarm)!;
    expect(partsOf(goal, mission.tasks, true)).toEqual({ done: 1, live: 3, needs: 1, failed: 0, waits: 2 });
    expect(q("[data-rail-task]")!.parentElement!.querySelectorAll("[data-part]")).toHaveLength(7);

    await show(before, swarm);
    expect(q("[data-supervisor]")!.dataset.supervisor).toBe("box/s5");
    expect(topics()).toEqual([["Visual Polish", "true"], ["Inbox", "true"]]);
    expect(q(`[data-rail-task="${named(before, "VC-3").id}"]`)!.closest(".ut-node")!.querySelector("[data-ask]")).not.toBeNull();
    expect(q("[data-task-parts-line]")!.textContent).toBe(partWords(partsOf(goal, mission.tasks, true)));
  });

  it("has the topic the manager closed among the finished, its parts counted as done and no question about it", async () => {
    expect(named(after, "Visual Polish")).toMatchObject({ done_by: "auto" });
    await show(after);
    expect([mission.needs, rows()]).toEqual([[], [swarm]]);
    expect(counts(after, "Release train")).toEqual({ needs: 0, waiting: 1 });
    await show(after, swarm);
    expect(topics()).toEqual([["Inbox", "true"]]);
    // the finished topic stands behind the root's dots
    const finished = q<HTMLButtonElement>('[data-fold-dots^="x:root:"]')!;
    expect(finished.getAttribute("aria-expanded")).toBe("false");
    await act(async () => finished.click());
    await settle();
    expect(topics()).toEqual([["Inbox", "true"], ["Visual Polish", "false"]]);
  });
});
