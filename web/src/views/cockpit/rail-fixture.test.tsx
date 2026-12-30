// @vitest-environment jsdom
// The shared data of the cockpit (spec/fixtures/cockpit/rail.json) through the real rail: every state it was written to
// show stands in its zone, on the one grid, and beside each kind of Agent the rail shows what that Agent is on.
import { act, Profiler } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { setWhole } from "../../lib/cockpit";
import { resetCachedDecisions } from "../../lib/decisions";
import { getState, putTodo, reset, upsertSession } from "../../lib/store";
import { useColumn } from "../../lib/entry";
import { taskLook, type MissionRow } from "../../lib/mission";
import { stateName } from "../../lib/state-labels";
import type { Interaction, Session } from "../../lib/types";
import { EntityReference } from "../../ui/EntityReference";
import { cockpitFixture, type CockpitFixture } from "../../test-support/cockpit-fixture";
import { MissionProvider, useMission } from "./mission-context";
import { MissionRail } from "./MissionRail";
import { TaskMark } from "./TaskAnchor";
import { ColumnPage } from "./RailHost";
import "./AgentInspector";
import "./TaskBrief";
import { TurnToItsTask } from "./use-agent-tasks";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ZONES = ["active", "waiting", "done", "reminders"] as const;
let data: CockpitFixture;
let host: HTMLDivElement;
let root: Root;
const settle = async () => { for (let i = 0; i < 5; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); }); };
const show = async (node: React.ReactNode) => { await act(async () => root.render(<MissionProvider>{node}</MissionProvider>)); await settle(); };
const zone = (id: string) => host.querySelector<HTMLElement>(`[data-rail-zone="${id}"]`)!;
const rows = (id: string) => [...zone(id).querySelectorAll<HTMLElement>("li")];
const row = (id: string) => host.querySelector<HTMLElement>(`[data-rail-task="${id}"]`)!;
/** The words of the line under a task. */
const line = (id: string) => row(id).parentElement!.querySelector(".ck-words")?.textContent;

beforeEach(() => {
  // only the calendar is fixed, at midday: a time a few minutes ahead reads without a date
  vi.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 10, 28, 12) });
  data = cockpitFixture();
  resetCachedDecisions();
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    const path = new URL(url, "http://x").pathname;
    return Response.json(path.endsWith("/decisions") && !path.includes("/todos/") ? { decisions: data.decisions } : path.endsWith("/interactive-terminals") ? { terminals: data.terminals } : {});
  }));
  Object.assign(getState(), { assistant: { machine_id: data.main.machine_id, main: data.main.session_id, conversations: [data.main] }, todos: data.todos, todosLoaded: true, todosError: null, conn: "online", loaded: true,
    machines: data.machines, interactions: data.interactions, sessions: Object.fromEntries(data.machines.map(({ id }) => [id, [data.main, ...data.sessions].filter((s) => s.machine_id === id)])) });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  for (const id of ZONES) setWhole(id, true);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  for (const id of ZONES) setWhole(id, false);
  history.replaceState(null, "", "/");
  reset();
  resetCachedDecisions();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("says of an Agent whose terminal waits what a hub says: it needs you, and its card is there", () => {
  for (const { id, session_id } of data.terminals.filter((x) => x.waiting)) {
    expect(data.sessions.find((s) => s.session_id === session_id)).toMatchObject({ state: "needs_you", status: "blocked" });
    expect(data.interactions.find((ix) => ix.interactive_terminal_id === id)).toMatchObject({ kind: "screen", session_id });
  }
});

describe("every task beside the main conversation", () => {
  it("files all 28 in the four zones, what waits for the owner first, each heading counting its rows", async () => {
    await show(<MissionRail />);
    expect([...host.querySelectorAll<HTMLElement>("[data-rail-zone]")].map((el) => el.dataset.railZone)).toEqual([...ZONES]);
    expect(ZONES.map((id) => rows(id).length)).toEqual([13, 5, 6, 4]);
    expect(ZONES.filter((id) => zone(id).querySelector(".ck-ground"))).toEqual(["active"]);
    for (const id of ZONES) expect(zone(id).querySelector("h2")?.textContent).toMatch(new RegExp(`${data.rail[id].length}$`));
    for (const id of ZONES) expect(rows(id).map((li) => li.querySelector<HTMLElement>("[data-rail-task]")!.dataset.railTask).sort()).toEqual([...data.rail[id]].sort());
    // one grid: every line has its mark and its words on it, and nothing stands in a box of its own
    for (const line of host.querySelectorAll(".ck-open")) expect([...line.children].map((el) => el.className.split(" ")[0])).toEqual(["ck-mark-cell", "ck-title", "ck-end"]);
    expect(host.querySelector("footer, [data-reminders-toggle], [data-done-toggle]")).toBeNull();
    // Main Chat iron rule: never render the 32px live summary strip on Main Chat
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
  });

  it("has tasks alone: an Agent that somebody started without one gets no row here, and is in no number", async () => {
    await show(<MissionRail />);
    const heading = () => zone("active").querySelector("h2")!.textContent;
    const before = heading();
    let alone: string[] = [];
    const Alone = () => { alone = useMission().agents.map(({ title }) => title); return null; };
    await act(async () => upsertSession({ machine_id: "machine-1", session_id: "from-a-chat", title: "群聊里的一句话", agent: "codex", cwd: "/w", status: "working", state: "working", updated_at: new Date().toISOString() } as Session));
    await show(<><MissionRail /><Alone /></>);
    expect(alone).toContain("群聊里的一句话");
    expect([heading(), host.textContent!.includes("群聊里的一句话")]).toEqual([before, false]);
  });

  it("marks work that broke off or never began, and leaves why to the question that asks about it", async () => {
    await show(<MissionRail />);
    for (const id of ["todo_archive", "todo_upgrade"]) expect([row(id).querySelector("[data-mark]")!.getAttribute("data-mark"), row(id).querySelector(".ck-end")!.textContent, row(id).parentElement!.querySelector("[data-ask]") !== null]).toEqual(["failed", "", true]);
    expect(host.textContent).not.toContain("API Error");
  });

  it("answers none of the seven questions itself: a task has its own as the line under it, before the rest, and one that is no task's stands in the tray alone", async () => {
    let asks: { ask: string; task?: string }[] = [];
    const Asks = () => { asks = useMission().needs.map(({ ask, todo }) => ({ ask, task: todo?.id })); return null; };
    await show(<><MissionRail /><Asks /></>);
    expect(asks).toHaveLength(7);
    // a reminder and a task that stopped are asked about by their own names
    for (const { ask, task } of asks.filter(({ ask }) => !ask.includes("回复供应商报价") && !ask.startsWith("「"))) {
      if (task) expect(line(task)).toBe(t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: ask }));
      else expect(host.textContent).not.toContain(ask);
    }
    expect(host.querySelector("[data-need], [data-card-frame], [data-open-need]")).toBeNull();
    const waiting = data.asked.filter((id) => id !== "todo_quote");
    expect(rows("active").slice(0, waiting.length).map((li) => li.querySelector<HTMLElement>("[data-rail-task]")!.dataset.railTask).sort()).toEqual([...waiting].sort());
    for (const id of ["todo_gateway", "todo_release", "todo_report", "todo_mirror"]) {
      expect([row(id).querySelector("[data-mark]")!.getAttribute("data-mark"), row(id).querySelector(".ck-end")!.textContent, row(id).parentElement!.querySelector<HTMLElement>(".ck-holder")?.dataset.baton]).toEqual(["needs", "", "owner"]);
    }
  });

  it("says of each task its name and, once it has begun, who has it and how they stand, with the other of the two at the end of that line; a goal has a dot for each part", async () => {
    await show(<MissionRail />);
    const holder = (id: string) => row(id).parentElement!.querySelector<HTMLElement>(".ck-holder");
    const sides = (id: string) => [...holder(id)!.querySelectorAll<HTMLElement>("[data-side]")].map(({ dataset }) => `${dataset.side} ${dataset.slot}`);
    const end = (id: string) => row(id).querySelector(".ck-end")!.textContent;
    const mark = (id: string) => row(id).querySelector("[data-mark]")!.getAttribute("data-mark");
    expect([line("todo_export"), holder("todo_export")!.dataset.agentRow, mark("todo_export"), end("todo_export")]).toEqual(["app", "machine-1/agent-export", "live", ""]);
    expect(line("todo_export")).not.toContain("正在跑导出测试");
    // its supervisor has it: the line is theirs, and whoever did the work stands at its end
    expect([line("todo_retry"), mark("todo_retry"), sides("todo_retry")]).toEqual([t("cockpit.baton_agent_checks", { round: 2 }), "handed", ["works right", "checks left"]]);
    for (const id of ["todo_plan", "todo_verify"]) expect([mark(id), holder(id)!.dataset.baton, sides(id).at(-1)]).toEqual(["handed", "checks", "checks left"]);
    // a mark is still, but for whoever is at it
    expect(host.querySelector(".ck-mark-cell [data-spinner]")).toBeNull();
    expect([...row("todo_billing").parentElement!.querySelectorAll<HTMLElement>("[data-part]")].filter((dot) => dot.dataset.part === "done")).toHaveLength(1);
    expect(row("todo_billing").title).toContain(t("cockpit.parts_done", { count: 1 }));
    expect(line("todo_login")).toMatch(/^等@reviewer PR 评审 · \d\d:\d\d 再看$/);
    expect(line("todo_cert")).toContain(t("cockpit.nudge"));
    expect(end("todo_search")).toMatch(/^PR #512 · /);
    expect(end("todo_i18n")).toContain(t("todos.delivery_pr"));
    expect(end("todo_legacy")).toContain(t("lib-todos.review_cancelled"));
    expect(end("todo_cache")).toContain(t("cockpit.superseded"));
    expect(["todo_search", "todo_legacy", "todo_cache"].map(mark)).toEqual(["done", "undone", "undone"]);
    expect(end("todo_renew")).toBe(t("cockpit.tomorrow_at", { time: "09:00" }));
    expect(end("todo_read")).toBe("");
  });
});

/** The column beside an Agent whose page has just come (Option A-1): lands directly on AgentInspector
 *  with Back leading to the owning task (or all tasks for an independent Agent). */
function Beside({ agent }: { agent: { mid: string; sid: string } }) {
  const column = useColumn();
  return <>{column.task === undefined && <TurnToItsTask agent={agent} />}<div data-shown={column.task?.id ?? "every task"} data-inspector={column.inspector ? "yes" : "no"}><ColumnPage column={column} agent={agent} /></div></>;
}
const beside = async (key: string) => {
  const [mid, sid] = key.split("/");
  history.replaceState(null, "", `/s/${mid}/${sid}`);
  await show(<Beside key={sid} agent={{ mid, sid }} />);
  return host.querySelector<HTMLElement>("[data-shown]")!.dataset.shown;
};

describe("a goal", () => {
  it("counts its parts as the hub does, each once", async () => {
    let goals: MissionRow[] = [];
    const Read = () => { goals = [...useMission().tasks.values()].filter((x) => x.group); return null; };
    const goal = data.todos.find(({ id }) => id === "todo_billing")!;
    await show(<><MissionRail /><Read /></>);
    expect(goals.map((x) => x.id)).toEqual([goal.id]);
    const { queued, ...steps } = goal.view!.steps!;
    expect(goals[0].group).toMatchObject({ ...steps, waiting: queued });
  });

  it("keeps an Agent that goes on after its part was accepted, in the list and beside that Agent alike", async () => {
    const id = "agent-billing-data";
    expect(data.sessions.find((s) => s.session_id === id)).toMatchObject({ state: "working", completed_todo: { id: "todo_billing-1" } });
    await show(<MissionRail />);
    // no row for it, and none for its part
    expect(rows("active").map((li) => li.dataset.flip)).not.toContain(`agent:machine-1/${id}`);
    expect(zone("active").textContent).not.toContain("账单接口");
    // a click on it from the sidebar lands straight in AgentInspector (A-1) with Back leading to its part (done, Agent still working)
    expect(await beside(`machine-1/${id}`)).toBe("todo_billing-1");
    expect(host.querySelector("[data-agent-inspector]")).not.toBeNull();
    expect(host.querySelector("[data-page-back]")!.textContent).toBe("① 定账单明细接口");
    // Back leads directly to the task heading.
    await act(async () => host.querySelector<HTMLButtonElement>("[data-page-back]")!.click());
    await settle();
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
    expect(host.querySelector("[data-page-back]")!.textContent).toBe("账单中心改版");
    expect(host.querySelector("[data-task-heading] [data-mark]")!.getAttribute("data-mark")).toBe("done");
    expect(host.querySelector(`[data-task-people] [data-agent-row="machine-1/${id}"]`)!.getAttribute("aria-current")).toBe("true");
  });
});

describe("while the Agents work", () => {
  it("one Agent's next step draws no mark of the chat again, and measures nothing in the rail", async () => {
    let marks = 0;
    await show(<>
      <MissionRail />
      {data.todos.map(({ id }) => <Profiler key={id} id={id} onRender={() => { marks++; }}><TaskMark id={id} always /></Profiler>)}
    </>);
    expect(marks).toBeGreaterThan(0);
    marks = 0;
    const measured = vi.spyOn(Element.prototype, "getBoundingClientRect");
    const working = data.sessions.find((s) => s.session_id === data.agents.one_task.split("/")[1])!;
    for (let i = 1; i <= 10; i++) await act(async () => { upsertSession({ ...working, updated_at: new Date(Date.now() + i).toISOString() }); });
    expect(marks).toBe(0);
    expect(measured).not.toHaveBeenCalled();
    measured.mockRestore();
  });

  it("a task's own change draws its mark again, and only that one", async () => {
    const drawn: string[] = [];
    await show(<>{data.todos.map(({ id }) => <Profiler key={id} id={id} onRender={(mark) => { drawn.push(mark); }}><TaskMark id={id} always /></Profiler>)}</>);
    const mark = () => host.querySelectorAll("[data-mark]")[data.todos.findIndex(({ id }) => id === "todo_export")];
    expect(mark().getAttribute("data-mark")).toBe("live");
    drawn.length = 0;
    const now = new Date().toISOString();
    await act(async () => { putTodo({ ...data.todos.find(({ id }) => id === "todo_export")!, done_at: now, cancelled_at: now, updated_at: now }); });
    expect(mark().getAttribute("data-mark")).toBe("undone");
    expect(new Set(drawn)).toEqual(new Set(["todo_export"]));
  });
});

describe("the arrow keys", () => {
  it.each([["the list", {}], ["a goal", { task: { id: "todo_billing", title: "" } }]])("reach every line of %s", async (_, column) => {
    vi.spyOn(Element.prototype, "getClientRects").mockReturnValue([new DOMRect(0, 0, 10, 10)] as unknown as DOMRectList);
    await show(<ColumnPage column={column} />);
    const stops = [...host.querySelectorAll<HTMLButtonElement>("[data-rail-stop]")];
    expect(stops.length).toBeGreaterThan(3);
    stops[0].focus();
    const walked = [document.activeElement];
    for (let i = 1; i < stops.length; i++) {
      await act(async () => void document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true, cancelable: true })));
      walked.push(document.activeElement);
    }
    expect(walked).toEqual(stops);
    vi.restoreAllMocks();
  });
});

describe("beside an Agent", () => {
  it("lands straight in Option A AgentInspector with Back leading to each Agent's owning task or global list", async () => {
    const { one_task, subtask, supervisor, several_tasks, finished, no_task } = data.agents;
    expect(await beside(one_task)).toBe("todo_export");
    expect(host.querySelector("[data-agent-inspector]")).not.toBeNull();
    expect(await beside(subtask)).toBe("todo_billing-3");
    expect(host.querySelector("[data-agent-inspector]")).not.toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>("[data-page-back]")!.click());
    await settle();
    expect(host.querySelector("[data-page-back]")?.textContent).toBe("账单中心改版");
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
    expect(await beside(supervisor)).toBe("todo_retry");
    expect(await beside(several_tasks)).toBe("todo_disk");
    expect(await beside(finished)).toBe("todo_search");
    // no task: independent Agent lands in AgentInspector with ‹ Tasks leading back to all 28 tasks
    expect(await beside(no_task)).toBe("every task");
    expect(host.querySelector("[data-agent-inspector]")).not.toBeNull();
    expect(host.querySelector("[data-page-back]")?.textContent).toBe(t("cockpit.palette_tasks"));
    await act(async () => host.querySelector<HTMLButtonElement>("[data-page-back]")!.click());
    await settle();
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
    expect(ZONES.map((id) => rows(id).length)).toEqual([13, 5, 6, 4]);
  });

  it("gives each of them a transcript long enough to read", () => {
    for (const key of Object.values(data.agents)) expect(data.items[key].length, key).toBeGreaterThanOrEqual(20);
  });
});

describe("a task named in a reply", () => {
  const Named = () => <>{getState().todos.map(({ id }) => <EntityReference key={id} kind="todo" raw={id} id={id} />)}</>;
  const name = (id: string) => host.querySelector<HTMLElement>(`[data-entity-id="${id}"]`)!;
  const tone = (id: string) => name(id).querySelector<HTMLElement>("[data-mark]")?.dataset.mark;
  const says = (id: string) => name(id).querySelector("a")!.getAttribute("aria-label")!;

  it("needs the owner exactly when the rail asks them about it, and has the rail's word for the rest", async () => {
    let words = new Map<string, string>(), needs = new Set<string>();
    const Read = () => { const m = useMission(); words = new Map([...m.tasks].map(([id, r]) => [id, taskLook(r, true).word])); needs = new Set(m.needs.flatMap((need) => need.todo?.id ?? [])); return null; };
    await show(<><MissionRail /><Named /><Read /></>);
    expect(needs.size).toBeGreaterThan(3);
    for (const { id } of data.todos) {
      expect([id, tone(id) === "needs"]).toEqual([id, needs.has(id)]);
      expect(says(id)).toContain(words.get(id)!);
    }
  });

  it("follows a worker's question from Main, who holds it, to the owner, in step with the rail", async () => {
    const id = "todo_export", todo = data.todos.find((x) => x.id === id)!;
    const card = { id: "ix_confirm", kind: "question", machine_id: "machine-1", session_id: "agent-export", created_at: new Date().toISOString(), questions: [{ question: "确认发布到生产？", options: [{ label: "确认" }] }], delegating: true, supervisor_pending: true } as Interaction;
    const zoneOf = () => [row(id)?.closest<HTMLElement>("[data-rail-zone]")?.dataset.railZone, row(id)?.querySelector("[data-mark]")?.getAttribute("data-mark")];
    // even a view filed under Needs you, as a manager from before the fix sends it, asks nothing without its question
    putTodo({ ...todo, view: { ...todo.view!, phase: "needs_you", section: "needs_you", reason: "agent_asks", next_actor: "owner" } });
    Object.assign(getState(), { interactions: [...data.interactions, card] });
    await show(<><MissionRail /><Named /></>);
    expect([tone(id) === "needs", says(id).includes(stateName("needs_you")), ...zoneOf()]).toEqual([false, false, "waiting", "waits"]);
    await act(async () => { Object.assign(getState(), { interactions: [...data.interactions, { ...card, delegating: false, supervisor_pending: false }] }); putTodo({ ...getState().todos.find((x) => x.id === id)!, updated_at: new Date().toISOString() }); });
    await settle();
    expect([tone(id), says(id).includes(stateName("needs_you")), ...zoneOf()]).toEqual(["needs", true, "active", "needs"]);
  });
});

it("claims no work on a computer that is offline", async () => {
  await show(<MissionRail />);
  await act(async () => { Object.assign(getState(), { machines: data.machines.map((m) => ({ ...m, online: false })) }); putTodo({ ...data.todos.find((x) => x.id === "todo_export")! }); });
  expect(row("todo_export").querySelector("[data-mark]")?.getAttribute("data-mark")).toBe("away");
  expect(line("todo_export")).toBe(t("cockpit.computer_offline", { name: "电脑 01" }));
});
