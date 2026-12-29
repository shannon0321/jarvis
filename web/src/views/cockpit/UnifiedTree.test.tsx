// @vitest-environment jsdom
// 30+ concurrency trouble-first folding in UnifiedGoalTree: needs, failed, stalled, rework and focused rows never fold;
// healthy running rows fold past 6 behind one quiet line that still names who holds the baton on them, expand on one
// click with persisted state, keep WAIT-1 Line 2 upstream links, and never nest Glide sheets.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { getCockpit, setWhole } from "../../lib/cockpit";
import { setLit } from "../../lib/lit";
import { getState, putTodo, reset } from "../../lib/store";
import type { Todo, TodoAgent } from "../../lib/todos";
import type { Interaction, Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "./mission-context";
import { TaskPage } from "./TaskBrief";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = new Date().toISOString();
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const link = (id: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id: "mac", session_id: id, linked_at: at, ...patch }) as TodoAgent;
const session = (id: string, state = "working", patch: Partial<Session> = {}): Session => ({
  machine_id: "mac", session_id: id, title: `Agent ${id}`, cwd: "/w/app", status: state, state, updated_at: at, ...patch,
}) as Session;
let seq = 0;
const task = (id: string, patch: Partial<Todo> = {}): Todo => ({
  id, title: `Task ${id}`, origin: "main", created_at: ago(600 - seq++), updated_at: at, view: todoView("agent_running"), ...patch,
}) as Todo;
const question = (id: string, sid: string): Interaction => ({
  id, kind: "question", machine_id: "mac", session_id: sid, created_at: at, questions: [{ question: `Question ${id}?` }],
}) as Interaction;

let host: HTMLDivElement;
let root: Root;
const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
const open = async (todos: Todo[], sessions: Session[], interactions: Interaction[] = [], agentSid?: string) => {
  Object.assign(getState(), {
    assistant: { machine_id: "mac", main: "main", conversations: [] },
    todos, todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
    machines: [{ id: "mac", name: "MacBook", online: true }],
    sessions: { mac: sessions },
    interactions,
  });
  await act(async () => root.render(
    <MissionProvider>
      <TaskPage id={todos[0].id} title="" agent={agentSid ? { mid: "mac", sid: agentSid } : undefined} />
    </MissionProvider>,
  ));
  await settle();
};
const q = <T extends HTMLElement = HTMLElement>(sel: string) => host.querySelector<T>(sel);
const click = async (el: Element | null | undefined) => { await act(async () => { (el as HTMLElement).click(); }); await settle(); };
const visiblePartIds = () => [...host.querySelectorAll<HTMLElement>("[data-task-parts] [data-rail-task]")].map((el) => el.dataset.railTask!);
const healthyFoldBtn = (scopeId = "goal") => q<HTMLButtonElement>(`[data-healthy-fold="run:${scopeId}"]`);

beforeEach(() => {
  seq = 0;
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
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("lights the linked task from chat while its subtask title has keyboard focus", async () => {
  const goal = task("goal");
  const part = task("part", { part_of: goal.id, agents: [link("worker")] });
  await open([goal, part], [session("worker")]);

  const title = q<HTMLButtonElement>('[data-rail-task="part"]')!;
  const node = title.closest(".ut-node")!;
  await act(async () => title.focus());
  expect(document.activeElement).toBe(title);
  expect(node.hasAttribute("data-lit")).toBe(false);

  await act(async () => setLit({ ids: [part.id], from: "chat" }));
  expect(document.activeElement).toBe(title);
  expect(node.hasAttribute("data-lit")).toBe(true);
  await act(async () => setLit(null));
});

describe("UnifiedGoalTree 30+ concurrency trouble-first folding", () => {
  it("shows up to 6 healthy running rows without folding", async () => {
    const goal = task("goal", { title: "Swarm" });
    const healthy = Array.from({ length: 6 }, (_, i) => task(`h${i + 1}`, { part_of: "goal", agents: [link(`h${i + 1}`)] }));
    await open([goal, ...healthy], healthy.map((p) => session(p.id)));
    expect(visiblePartIds()).toEqual(["h1", "h2", "h3", "h4", "h5", "h6"]);
    expect(healthyFoldBtn()).toBeNull();
  });

  it("never folds needs, failed, stalled, rework, or focused rows under 32 concurrent subtasks, folds excess healthy rows past 6, and expands in one click", async () => {
    const goal = task("goal", { title: "Swarm 32" });
    const healthy = Array.from({ length: 28 }, (_, i) => task(`h${i + 1}`, { part_of: "goal", agents: [link(`h${i + 1}`)] }));
    const needsRow = task("t-needs", { part_of: "goal", agents: [link("t-needs")], view: todoView("agent_asks") });
    const failedRow = task("t-failed", { part_of: "goal", agents: [link("t-failed")], start_error: "Build failed", view: todoView("failed_start") });
    const stalledRow = task("t-stalled", { part_of: "goal", agents: [link("t-stalled")], stalled: { reason: "worker_interrupted", since: ago(10) } });
    const reworkRow = task("t-rework", { part_of: "goal", agents: [link("t-rework")], supervision: { supervisor: "main", state: "rework", round: 2 } });

    // Place trouble rows after healthy rows in input order to verify trouble-first ordering; focus h20 (deep in overflow).
    const allParts = [...healthy, needsRow, failedRow, stalledRow, reworkRow];
    const allSessions = allParts.map((p) => session(p.id, p.id === "t-needs" ? "needs_you" : "working"));
    await open([goal, ...allParts], allSessions, [question("q1", "t-needs")], "h20");

    // 4 trouble rows pinned at the top (needs/failed/stalled before rework), first 6 healthy rows, plus focused h20 = 11 visible.
    const visible = visiblePartIds();
    expect(visible.slice(0, 3).sort()).toEqual(["t-failed", "t-needs", "t-stalled"]);
    expect(visible[3]).toBe("t-rework");
    expect(visible.slice(4)).toEqual(["h1", "h2", "h3", "h4", "h5", "h6", "h20"]);

    // Remaining 21 healthy rows (28 - 6 - 1 focused) sit behind one quiet fold row naming who has them (Agents).
    const btn = healthyFoldBtn()!;
    expect(btn).not.toBeNull();
    expect(btn.getAttribute("aria-expanded")).toBe("false");
    expect(btn.textContent).toBe(t("cockpit.healthy_running_agents", { count: 21 }));
    // Glide data-holds lists the hidden rows so rows entering/leaving slip cleanly under the fold row.
    const holds = btn.closest(".ut-u")!.getAttribute("data-holds")!.split(" ");
    expect(holds).toContain("h7");
    expect(holds).toContain("h28");
    expect(holds).not.toContain("h20");
    expect(holds).not.toContain("t-rework");

    // One click expands all 28 healthy + 4 trouble = 32 rows inside a Glide sheet, with persisted state in `whole`.
    await click(btn);
    expect(healthyFoldBtn()!.getAttribute("aria-expanded")).toBe("true");
    expect(healthyFoldBtn()!.textContent).toBe(t("cockpit.show_less"));
    expect(visiblePartIds()).toHaveLength(32);
    expect(getCockpit().whole).toContain("xo:run:goal");
    expect(q('[data-sheet="run:goal"]')).not.toBeNull();

    // Update persists expanded state; clicking Show less collapses back cleanly.
    await act(async () => { putTodo({ ...healthy[0], title: "Renamed h1", updated_at: new Date(Date.now() + 1000).toISOString() }); });
    await settle();
    expect(visiblePartIds()).toHaveLength(32);

    await click(healthyFoldBtn());
    expect(healthyFoldBtn()!.getAttribute("aria-expanded")).toBe("false");
    expect(visiblePartIds()).toHaveLength(11);
  });

  it("names who holds the baton on folded running rows (Agents, supervisor, Main, or mixed)", async () => {
    const goal = task("goal", { title: "Baton fold" });
    const head = Array.from({ length: 6 }, (_, i) => task(`h${i + 1}`, { part_of: "goal", agents: [link(`h${i + 1}`)] }));
    const withAgent = task("o-agent", { part_of: "goal", agents: [link("o-agent")] });
    const withSup = task("o-sup", {
      part_of: "goal",
      agents: [link("o-sup"), link("lead", { source: "leader" })],
      view: todoView("finished_unseen", { next_actor: "supervisor" }),
      supervision: { supervisor: "mac/lead", state: "pending_review" },
    });
    const withMain = task("o-main", {
      part_of: "goal",
      agents: [link("o-main")],
      view: todoView("finished_unseen"),
      supervision: { supervisor: "main", state: "pending_review" },
    });
    const all = [...head, withAgent, withSup, withMain];
    await open([goal, ...all], [...all.map((p) => session(p.id)), session("lead", "working")]);

    const wantHolders = [
      t("cockpit.healthy_holder_agents", { count: 1 }),
      t("cockpit.healthy_holder_supervisor", { count: 1 }),
      t("cockpit.healthy_holder_main", { count: 1 }),
    ].join(" · ");
    expect(healthyFoldBtn()!.textContent).toBe(t("cockpit.healthy_running_mixed", { count: 3, holders: wantHolders }));

    // When all folded rows are with Main alone, says Main explicitly.
    const mainOnly = Array.from({ length: 3 }, (_, i) => task(`m${i + 1}`, {
      part_of: "goal",
      agents: [link(`m${i + 1}`)],
      view: todoView("finished_unseen"),
      supervision: { supervisor: "main", state: "pending_review" },
    }));
    await open([goal, ...head, ...mainOnly], [...head, ...mainOnly].map((p) => session(p.id)));
    expect(healthyFoldBtn()!.textContent).toBe(t("cockpit.healthy_running_main", { count: 3 }));
  });

  it("root menu Expand all / Collapse all toggles healthy running folds and preserves WAIT-1 upstream links without nesting sheets", async () => {
    const goal = task("goal", { title: "Topics + waits" });
    const topics = Array.from({ length: 8 }, (_, i) => task(`top${i + 1}`, { part_of: "goal", title: `Topic ${i + 1}` }));
    const slices = topics.flatMap((top) => [task(`${top.id}-s1`, { part_of: top.id, agents: [link(`${top.id}-s1`)] })]);
    const waiting = task("w1", {
      part_of: "goal",
      agents: [link("w1")],
      view: todoView("parked", { reason: "queued", next_actor: "system", waiting_on: [{ id: "top1-s1", title: "Task top1-s1" }] }),
    });
    await open([goal, ...topics, ...slices, waiting], [...slices.map((s) => session(s.id)), session("w1", "idle")]);

    // 8 healthy running topics -> 6 shown + 2 folded behind run:goal
    expect(healthyFoldBtn()!.getAttribute("aria-expanded")).toBe("false");

    // Expand all from root menu opens healthy fold, topics, and root waiting/done fold — with ZERO nested [data-sheet].
    await click(q(".ut-more-btn"));
    await click([...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find((el) => el.textContent === t("cockpit.tree_expand_all")));
    expect(healthyFoldBtn()!.getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelectorAll("[data-sheet] [data-sheet]")).toHaveLength(0);
    // WAIT-1 Line 2 upstream link stays intact on waiting row.
    expect(q('[data-rail-task="w1"]')!.closest(".ut-node")!.querySelector("[data-wait-row]")!.textContent).toContain("Task top1-s1");

    // Collapse all shuts healthy fold again.
    await click(q(".ut-more-btn"));
    await click([...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find((el) => el.textContent === t("cockpit.tree_collapse_all")));
    expect(healthyFoldBtn()!.getAttribute("aria-expanded")).toBe("false");
  });
});
