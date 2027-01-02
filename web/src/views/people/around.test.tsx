// @vitest-environment jsdom
// What stands around a shared chat, through the real column, tray and stores: the tasks that came of it (their rows, their page,
// the chat's own list), what is done with the chat there, its questions with the exact words, the quick look, and a link to the
// conversation behind it. The hub is faked; the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia = ((query: string) => ({ matches: query.includes("fine") || query.includes("reduced-motion"), media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import samples from "../../../../spec/fixtures/wire/rooms.json";
import { setWhole } from "../../lib/cockpit";
import { clearEchoes } from "../../lib/decision-echo";
import { resetDecisionDrafts } from "../../lib/decision-drafts";
import { resetCachedDecisions } from "../../lib/decisions";
import { useColumn } from "../../lib/entry";
import { initI18n, t } from "../../i18n";
import { closePalette, openPalette, setPaletteQuery } from "../../lib/palette";
import { column } from "../../lib/entry";
import { openChatBeside } from "../../lib/panel";
import { useRoomNeeds } from "../../lib/rooms";
import { flushRows, resetRows, rowsHello } from "../../lib/rows/store";
import { stateName } from "../../lib/state-labels";
import { getState, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { ExternalDecision, Interaction, RoomRow, RoomTaskSummary, Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { ChatDockCards } from "../chat/ChatDock";
import { MissionProvider, useMissionPart } from "../cockpit/mission-context";
import { ColumnPage } from "../cockpit/RailHost";
import "../cockpit/DecisionDock";
import { useRail } from "../cockpit/use-rail";
import "../cockpit/TaskBrief";
import { Palette } from "../Palette";
import { PersonaAssistant } from "../PersonaAssistant";
import { ChatLink } from "./ChatLink";
import "./ChatPeek";
import "./ChatTasks";
import { DisconnectChat } from "./DisconnectChat";
import { RoomQuestions } from "./RoomQuestions";
import { SharedGoals } from "./SharedGoals";

function Questions() {
  const keys = useMissionPart((mission) => mission.needs.filter((need) => need.chat === ROOM).map((need) => need.key));
  return <RoomQuestions room={ROOM} needs={new Set(keys)} batchFooter />;
}

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const sample = samples.find((one) => one.name === "room_row_open")!.input as unknown as RoomRow;
const OPEN = { ...sample, prompts: undefined, paused: undefined };
const ROOM = OPEN.id;
const at = "2030-01-01T10:00:00.000Z";
const task = (id: string, title: string, patch: Partial<Todo> = {}): Todo =>
  ({ id, title, origin: "main", created_at: at, updated_at: at, agents: [{ machine_id: "mac", session_id: "s1", linked_at: at }], view: todoView("agent_running"), ...patch }) as Todo;
const todos = [
  task("t_for", "核对回填不锁表", { room_id: ROOM, public_title: "Check the backfill for table locks" }),
  task("t_with", "问清账单什么时候发布", { room_id: ROOM, agents: [], responsible: { kind: "session", name: "Kira" }, view: todoView("someone_else", { wait: { kind: "outside", who: "Kira", since: at } }) }),
  task("t_own", "整理重试策略"),
  task("t_answered", "问过账单什么时候发布", { room_id: ROOM, agents: [], responsible: { kind: "session", name: "Kira" }, done_at: at, view: todoView("completed") }),
];
const decision = (id: string, title: string, patch: Partial<ExternalDecision> = {}): ExternalDecision => ({
  id, source: "persona.internal", dedupe_key: `d/${id}`, state_hash: "v1", state: "pending", resume_policy: "wake_main", created_at: at, updated_at: at, ...patch,
  card: { title, actions: [{ id: "yes", label: "Yes", on_pick: "answer" }, { id: "no", label: "No", on_pick: "answer" }] },
}) as ExternalDecision;
const card = { id: "line_card", seq: 3, kind: "task", side: OPEN.me, assistant: true, at, body: { card: "card_1", title: "Check the backfill for table locks", state: "working" }, todo_id: "t_for" };

let host: HTMLDivElement, root: Root;
let decisions: ExternalDecision[];
let writes: { method: string; path: string; body: unknown }[];
let rooms: RoomRow[];
let readGoals: (url: URL) => Response;
/** The path whose writes the hub refuses. */
let fail: string;

const settle = async () => {
  for (let i = 0; i < 5; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); });
};
const click = async (el: Element | null | undefined) => {
  await act(async () => { (el as HTMLElement).focus(); (el as HTMLElement).click(); });
  await settle();
};
const push = async () => {
  await act(async () => { rowsHello({ sets: [{ kind: "room", scope: "assistant", digest: `d${writes.length}` }], legacy: ["session", "todo", "decision", "pairing"] }); });
  await settle();
  await act(async () => flushRows());
  await settle();
};
const row = (id: string) => host.querySelector<HTMLElement>(`[data-rail-task="${id}"]`)?.parentElement;
const rows = () => [...host.querySelectorAll<HTMLElement>("[data-rail-task]")].map((el) => el.dataset.railTask);
const back = () => host.querySelector<HTMLButtonElement>("[data-page-back]");

function Column({ chat }: { chat?: string }) {
  return <ColumnPage column={useColumn()} chat={chat} />;
}
const draw = async (node: React.ReactNode) => {
  await act(async () => root.render(<MissionProvider>{node}</MissionProvider>));
  await push();
};

beforeEach(() => {
  history.replaceState(null, "", "/");
  localStorage.clear();
  decisions = [];
  writes = [];
  fail = "";
  rooms = [{ ...OPEN, muted: false }];
  readGoals = () => Response.json({ tasks: [], more: false, complete: true, as_of_seq: 0 });
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const path = new URL(url, "http://x").pathname.replace("/api/v1", "");
    if (init?.method && init.method !== "GET") {
      writes.push({ method: init.method, path, body: init.body ? JSON.parse(String(init.body)) : undefined });
      return path === fail ? Response.json({ error: "not now" }, { status: 500 }) : Response.json({});
    }
    if (path === "/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "room", scope: "assistant", digest: "d1", rows: rooms.map((room) => ({ id: room.id, row: room })) }] });
    if (path === "/decisions") return Response.json({ decisions });
    if (path.startsWith(`/rooms/${ROOM}/tasks`)) return readGoals(new URL(url, "http://x"));
    if (path === `/rooms/${ROOM}/lines`) return Response.json({ lines: [card], more: false });
    if (path.includes("/photos/")) return new Response(new Blob(["jpeg"]));
    return Response.json({});
  }));
  Element.prototype.scrollIntoView = vi.fn();
  URL.createObjectURL = vi.fn(() => "blob:bob");
  URL.revokeObjectURL = vi.fn();
  Object.assign(getState(), {
    assistant: { machine_id: "mac", main: "main", conversations: [] },
    todos, todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
    machines: [{ id: "mac", name: "MacBook", online: true }],
    sessions: { mac: [{ machine_id: "mac", session_id: "s1", title: "Worker", cwd: "/w", status: "working", state: "working", updated_at: at } as Session] },
    interactions: [],
  });
  for (const id of ["active", "waiting"]) setWhole(id, true);
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  for (const id of ["active", "waiting"]) setWhole(id, false);
  history.replaceState(null, "", "/");
  resetRows();
  resetCachedDecisions();
  resetDecisionDrafts();
  clearEchoes();
  reset();
  closePalette();
  vi.unstubAllGlobals();
});

describe("a task that came from a chat", () => {
  it("says on its row whom it is for, or whose answer it waits for, and the badge is a quick look into the chat", async () => {
    await draw(<Column />);
    expect(row("t_for")!.querySelector("[data-peer]")!.textContent).toContain("帮 Bob");
    expect(row("t_with")!.querySelector("[data-peer-line]")!.textContent).toContain("Bob 的助手 Kira 在处理");
    // said once: the line that names the other side stands in place of the one that said it waits for them
    expect(row("t_with")!.textContent!.split("Kira")).toHaveLength(2);
    expect(row("t_own")!.querySelector("[data-peer], [data-peer-line]")).toBeNull();

    await click(row("t_for")!.querySelector("[data-peer]"));
    expect(host.querySelector("[data-chat-peek]")!.getAttribute("data-chat-peek")).toBe(ROOM);
    expect(host.querySelector("[data-pair]")!.textContent).toBe("Bob和Kira");
    await click(back());
    expect(rows()).toEqual(["t_for", "t_own", "t_with", "t_answered"]);
  });

  it("names whom it waits for once on its page", async () => {
    await draw(<Column />);
    await click(host.querySelector('[data-rail-task="t_with"]'));
    expect(host.querySelector("[data-task-origin]")!.textContent).toBe("Bob 的助手 Kira 在处理，来自与 Bob 和 Kira 的聊天");
    expect(host.querySelector("[data-task-body]")).not.toBeNull();
    expect(host.querySelector("[data-testid=todo-detail-responsible]")).toBeNull();
  });

  it("is no longer with the other side once answered: its page names the chat alone", async () => {
    await draw(<Column />);
    await click(host.querySelector('[data-rail-task="t_answered"]'));
    expect(host.querySelector("[data-task-origin]")!.textContent).toBe("来自与 Bob 和 Kira 的聊天");
  });

  it.each([
    ["en", "For Bob, from the chat with Bob & Kira", "Working"],
    ["zh-Hans", "帮 Bob，来自与 Bob 和 Kira 的聊天", "工作中"],
  ] as const)("links to the chat from the task page and shows the public card in the chat (%s)", async (lang, origin, state) => {
    await initI18n(lang);
    try {
      await draw(<Column />);
      await click(host.querySelector('[data-rail-task="t_for"]'));
      expect(host.querySelector("[data-task-origin]")?.textContent).toBe(origin);
      expect(host.textContent).not.toContain(card.body.title);

      await click(host.querySelector("[data-task-origin]"));
      expect(host.querySelector('[data-chat-peek] [data-task-card="working"]')?.textContent).toBe(card.body.title + state);
    } finally {
      await initI18n("zh-Hans");
    }
  });
});

describe("the column beside a chat", () => {
  it("keeps finished work under a disclosure when a downgrade omits readiness and the zero active count", async () => {
    rooms = [{ ...OPEN, tasks_ready: undefined, active_tasks: undefined }];
    const closed = { room_task_id: "line_done", creator_side: OPEN.me, title: "Earlier work", goal: "Publish", acceptance: "Pass",
      state: "done", result: "Released", rev: 5, updated_seq: 5, steps: [] };
    readGoals = ({ searchParams }) => Response.json({ as_of_seq: 6, complete: true, more: false,
      tasks: searchParams.get("filter") === "recent" ? [closed] : [] });
    await draw(<Column chat={ROOM} />);
    expect(host.querySelector("[data-shared-goal]")).toBeNull();
    await click(host.querySelector("[data-finished-goals]"));
    expect(host.querySelector("[data-shared-goal]")?.textContent).toContain("Released");
  });

  it("clears only the opened shared result, including after remount, until a later update", async () => {
    const done: RoomTaskSummary = { room_task_id: "line_done", creator_side: OPEN.me, title: "Earlier work", goal: "Publish",
      acceptance: "Pass", state: "done", result: "Released", rev: 5, updated_seq: 5, steps: [] };
    const other = { ...done, room_task_id: "line_other" };
    readGoals = ({ pathname, searchParams }) => {
      const page = { more: false, complete: true, as_of_seq: 9 };
      return Response.json(pathname.endsWith("/line_done") ? { ...page, task: done, history: [] }
        : { ...page, tasks: searchParams.get("filter") === "recent" ? [done, other] : [] });
    };
    const dots = () => [...host.querySelectorAll('[data-shared-goal] span[data-state="unread"][data-shape="dot"]:empty')]
      .map((mark) => mark.closest<HTMLElement>("[data-shared-goal]")!.dataset.sharedGoal);
    await draw(<Column chat={ROOM} />);
    await click(host.querySelector("[data-finished-goals]"));
    expect(dots()).toEqual(["line_done", "line_other"]);
    await click(host.querySelector("[data-shared-goal=line_done] button"));
    expect(host.querySelector("[data-goal-detail]")?.textContent).toContain(done.result);
    expect(dots()).toEqual(["line_other"]);
    await act(async () => root.render(null));
    const reload = async (rev: number) => {
      await act(async () => root.render(<SharedGoals room={{ ...OPEN, rev }} />));
      await settle();
    };
    await reload(7);
    await click(host.querySelector("[data-finished-goals]"));
    expect(dots()).toEqual(["line_other"]);
    done.updated_seq = 8;
    await reload(8);
    expect(dots()).toEqual(["line_done", "line_other"]);
  });

  it("shows a completed goal once when the live refresh fails and the finished list advances", async () => {
    const ask: RoomTaskSummary = { room_task_id: "line_1", creator_side: OPEN.me, title: "Review", goal: "Publish", acceptance: "Pass",
      state: "waiting_human", next_actor: { side: OPEN.me, kind: "human" }, next_action: "Confirm", rev: 3, updated_seq: 3, steps: [] };
    const other = { ...ask, room_task_id: "line_2", title: "Another goal" };
    const done = { ...ask, state: "done", result: "Released", next_actor: undefined, rev: 5, updated_seq: 5 };
    const page = (tasks: RoomTaskSummary[], seq: number) => Response.json({ tasks, as_of_seq: seq, more: false, complete: true });
    readGoals = (url) => page(url.searchParams.get("filter") === "active" ? [ask, other] : [], 4);
    await act(async () => root.render(<SharedGoals room={{ ...OPEN, rev: 4, active_tasks: 2 }} />));
    await settle();
    expect(host.querySelector("[data-shared-goal=line_1]")?.textContent).toContain(stateName("needs_you"));
    readGoals = (url) => url.searchParams.get("filter") === "recent" ? page([done], 5)
      : Response.json({ code: "room_task_conflict", error: "Changed" }, { status: 409 });
    await act(async () => root.render(<SharedGoals room={{ ...OPEN, rev: 5, active_tasks: 1 }} />));
    await settle();
    await click(host.querySelector("[data-finished-goals]"));
    expect(host.querySelector("[role=alert]")).not.toBeNull();
    expect(host.querySelectorAll("[data-shared-goal=line_1]")).toHaveLength(1);
    expect(host.querySelector("[data-shared-goal=line_1]")?.textContent).toContain("Released");
    expect(host.querySelector("[data-rail-zone=shared] [data-shared-goal=line_2]")).not.toBeNull();
  });

  it("groups live work and human waits above local tasks and pages finished work without mixing revisions", async () => {
    const active: RoomTaskSummary = { room_task_id: "line_1", creator_side: OPEN.me, title: "Review", goal: "Release", acceptance: "OK",
      state: "in_progress", next_actor: { side: OPEN.people[1].side, kind: "assistant" }, next_action: "Verify the build", rev: 2, updated_seq: 5, steps: [
        { side: OPEN.me, step_id: "card_one", public_title: "Check the release", state: "working", version: 1, updated_seq: 5 },
        { side: OPEN.people[1].side, step_id: "card_one", public_title: "Review changes", state: "done", version: 1, updated_seq: 4 },
      ] };
    const wait: RoomTaskSummary = { ...active, room_task_id: "line_3", state: "waiting_human", steps: [], title: "Confirm", next_action: "Check", next_actor: { side: OPEN.me, kind: "human" } };
    const done: RoomTaskSummary = { ...active, room_task_id: "line_2", title: "Publish", state: "done", next_actor: undefined, result: "Passed" };
    rooms = [{ ...OPEN, tasks_ready: true, active_tasks: 2 }];
    readGoals = ({ searchParams: params }) => {
      const filter = params.get("filter");
      const page = { as_of_seq: 7, more: false, complete: true };
      if (params.get("before") === "4") return Response.json({ ...page, as_of_seq: 8, tasks: [active] });
      if (filter === "recent") return Response.json({ ...page, more: true, complete: false, tasks: [done], next: 4 });
      return Response.json({ ...page, tasks: [active, wait] });
    };
    await draw(<Column chat={ROOM} />);
    const goals = () => [...host.querySelectorAll<HTMLElement>("[data-shared-goal]")].map((el) => el.dataset.sharedGoal);
    expect(host.querySelector("[data-shared-goals] :is([role=radio], [role=tab])")).toBeNull();
    expect(host.querySelector("[data-rail-zone=shared] h2")?.textContent).toBe(t("rooms-tasks.shared") + "2");
    expect(goals()).toEqual(["line_1", "line_3"]);
    expect(rows()).toEqual(["t_for", "t_with", "t_answered"]);
    const next = host.querySelector("[data-shared-goal=line_1] [data-next-action]")!;
    expect(next.textContent).toContain(t("rooms-tasks.next", { actor: "Kira" }));
    expect(next.textContent).toContain("Verify the build");
    const children = host.querySelectorAll("[data-shared-goal=line_1] [data-task-tree] > li");
    expect([...children].map((child) => [child.querySelector("[data-step-title]")?.textContent, child.querySelector("[data-mark]")?.getAttribute("data-mark")]))
      .toEqual([["Check the release", "live"], ["Review changes", "done"]]);
    for (const child of children) expect(child.querySelector("[data-face], img")).not.toBeNull();
    const request = host.querySelector("[data-shared-goal=line_3]")!;
    expect(request.querySelector("[data-task-tree] [data-person]")).not.toBeNull();
    expect(request.querySelector("[data-step-title]")?.textContent).toBe("Check");
    expect(request.textContent).toContain("Alice");
    expect(request.textContent).toContain(stateName("needs_you"));
    expect(host.querySelector("[data-local-tasks]")?.textContent).toBe(t("rooms.only_you"));
    await click(host.querySelector("[data-finished-goals]"));
    expect(goals()).toEqual(["line_1", "line_3", "line_2"]);
    expect(host.querySelector("[data-shared-goal=line_2]")?.textContent).toContain("Passed");
    await click([...host.querySelectorAll("[data-shared-goals] button")].find((el) => el.textContent === t("rooms-tasks.more")));
    expect(host.querySelector("[data-shared-goals] [role=alert]")?.textContent).toContain(t("rooms-tasks.changed"));
    expect(goals()).toEqual(["line_1", "line_3", "line_2"]);
  });

  it("lists the chat's own tasks and who reads it, and leads to all tasks and back", async () => {
    await draw(<Column chat={ROOM} />);
    expect(host.querySelector("[data-chat-tasks]")).not.toBeNull();
    expect(rows()).toEqual(["t_for", "t_with", "t_answered"]);
    // in the chat's own list a row does not say it is from this chat
    expect(host.querySelector("[data-peer]")).toBeNull();
    expect([...host.querySelectorAll("[data-reader]")].map((el) => el.textContent)).toEqual(["AlAlice 你Friday你的助手", "BobKiraBob 的助手"]);
    expect(host.querySelector("[data-reader] img, [data-reader] + [data-reader] img")).not.toBeNull();
    expect(host.querySelector("[data-chat-readers] h3")!.textContent).toBe("谁在看这个聊天4");

    expect(back()!.textContent).toBe("全部任务");
    await click(back());
    expect(rows()).toEqual(["t_for", "t_own", "t_with", "t_answered"]);

    // the chat's header button brings its own list back, which leads to all of them again
    await act(async () => openChatBeside(ROOM, "tasks"));
    await settle();
    expect(rows()).toEqual(["t_for", "t_with", "t_answered"]);
    await click(back());
    expect(rows()).toEqual(["t_for", "t_own", "t_with", "t_answered"]);
  });

  it.each([
    ["en", "Only you see these. The chat shows a title and a state.", ["t_for", "t_with", "t_answered"]],
    ["en", "Only you see this panel.", []],
    ["zh-Hans", "这些只有你看得到，聊天里只显示标题和状态。", ["t_for", "t_with", "t_answered"]],
    ["zh-Hans", "这一栏只有你看得到。", []],
  ] as const)("shows the tasks and readers without the privacy note (%s, %s)", async (lang, note, taskIds) => {
    await initI18n(lang);
    try {
      if (taskIds.length === 0) getState().todos = todos.filter((todo) => todo.room_id !== ROOM);
      await draw(<Column chat={ROOM} />);
      const rail = host.querySelector("[data-chat-tasks]")!;
      expect(rows()).toEqual(taskIds);
      if (taskIds.length === 0) {
        expect(rail.querySelector("[data-local-tasks], [data-rail-zone], [data-shared-goals]")).toBeNull();
        expect(rail.querySelector("[data-chat-readers]")?.previousElementSibling).toBeNull();
      }
      expect(rail.querySelector("[data-chat-readers] h3")?.textContent).toBe(t("rooms-tasks.who_reads") + "4");
      expect(rail.textContent).not.toContain(note);
    } finally {
      await initI18n("zh-Hans");
    }
  });

  it("mutes the chat, and asks once before it disconnects", async () => {
    await draw(<Column chat={ROOM} />);
    await click(host.querySelector('[data-testid="chat-mute"]'));
    expect(writes).toEqual([{ method: "PATCH", path: `/rooms/${ROOM}`, body: { muted: true } }]);
    await click(host.querySelector('[data-testid="chat-leave"]'));
    expect(writes).toHaveLength(1);
    const confirm = document.querySelector<HTMLElement>('[data-testid="chat-leave-confirm"]')!;
    expect(confirm.closest("[role=dialog]")!.textContent).toContain("与 Bob 断开连接？");
    await click(confirm);
    expect(writes.at(-1)).toEqual({ method: "POST", path: `/rooms/${ROOM}/leave`, body: {} });
    expect(document.querySelector('[data-testid="chat-leave-confirm"]')).toBeNull();
  });
});

describe("the column of a chat's page", () => {
  it("is there without any task, and its toggle brings the chat's own list", async () => {
    let rail: ReturnType<typeof useRail> | undefined;
    function Toggle() {
      rail = useRail(useColumn(), { apart: false, maximized: false, bare: true, chat: ROOM });
      return null;
    }
    await draw(<Toggle />);
    expect(rail!.shown).toBe(true);
    await act(async () => rail!.toggle());
    expect(column().chat).toEqual({ id: ROOM, view: "tasks" });
  });

  it("offers nothing for a chat that ended: its page removes it", async () => {
    rooms = [{ ...OPEN, state: "closed", closed_by: "them" }];
    await draw(<Column chat={ROOM} />);
    expect(host.querySelector("[data-chat-readers]")).not.toBeNull();
    expect(host.querySelector('[data-testid="chat-mute"], [data-testid="chat-leave"]')).toBeNull();
    expect(host.querySelector("[data-chat-readers] ~ div")).toBeNull();
  });

  it("asks before removing an ended chat, and says it was left only once it was", async () => {
    let left = 0, closed = 0;
    await draw(<DisconnectChat open room={ROOM} person="Bob" closed onClose={() => { closed++; }} onLeft={() => { left++; }} />);
    const confirm = () => document.querySelector<HTMLElement>('[data-testid="chat-leave-confirm"]')!;
    expect(confirm().closest("[role=dialog]")!.textContent).toContain("删除这个聊天？");
    expect(confirm().textContent).toBe("删除");
    // refused: nothing was left, and the question stays
    fail = "/rooms/" + ROOM + "/leave";
    await click(confirm());
    expect([left, closed]).toEqual([0, 0]);
    fail = "";
    await click(confirm());
    expect([left, closed]).toEqual([1, 1]);
  });
});

describe("a chat's questions", () => {
  it("in a quick look takes no number key pressed elsewhere", async () => {
    decisions = [decision("d_other", "Reset the phone?"), decision("d_time", "Move the meeting?", { room_id: ROOM })];
    await draw(<>
      <div data-chat-dock id="main-dock"><ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={{ compactDock: false, short: false, keyboard: false, cardField: false, dismissKeyboard: () => {} }} /></div>
      <div id="look"><Questions /></div>
    </>);
    expect(host.querySelector("#look [data-decision-dock]")).not.toBeNull();
    // long after both cards came up
    const later = performance.now() + 60_000;
    vi.spyOn(performance, "now").mockReturnValue(later);
    await act(async () => { document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "2", bubbles: true, cancelable: true })); });
    await settle();
    // Main's deck takes it, as one choice of two; the chat's card, which a key alone would send, does not
    expect(host.querySelector('#main-dock [data-seg="chosen"]')).not.toBeNull();
    expect(writes).toEqual([]);
  });

  it("one answer in the room settles the question in Main's tray too", async () => {
    decisions = [decision("d_time", "Move the meeting?", { room_id: ROOM }), decision("d_other", "Reset the phone?")];
    const focus = { compactDock: false, short: false, keyboard: false, cardField: false, dismissKeyboard: () => {} };
    await draw(<>
      <div data-chat-dock id="main-dock"><ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={focus} /></div>
      <div data-chat-dock id="chat-dock"><Questions /></div>
    </>);
    const main = () => host.querySelector("#main-dock [data-decision-dock]")!, chat = () => host.querySelector("#chat-dock [data-decision-dock]");
    expect(chat()!.getAttribute("data-decision-dock")).toBe("one");
    expect(chat()!.textContent).toContain("Move the meeting?");
    expect(main().getAttribute("data-decision-dock")).toBe("deck");

    await click([...chat()!.querySelectorAll("button[aria-pressed]")].find((button) => button.textContent!.includes("Yes")));
    expect(writes.map(({ path }) => path)).toEqual(["/decisions/d_time/resolve"]);
    expect(chat()).toBeNull();
    expect(main().getAttribute("data-decision-dock")).toBe("one");
    expect(main().textContent).toContain("Reset the phone?");
  });
});

describe("a link to the conversation behind a chat", () => {
  it("opens the chat", async () => {
    await draw(<ChatLink mid="m_example" sid="s_example"><p data-bare /></ChatLink>);
    expect(location.pathname).toBe(`/chat/${ROOM}`);
  });

  it("shows any other conversation as it is, and holds a chat's until the chats are in", async () => {
    await draw(<ChatLink mid="mac" sid="s1"><p data-bare /></ChatLink>);
    expect(host.querySelector("[data-bare]")).not.toBeNull();
    resetRows();
    Object.assign(getState(), { sessions: { mac: [{ machine_id: "mac", session_id: "s9", origin: "room" } as Session] } });
    await act(async () => root.render(<ChatLink mid="mac" sid="s9"><p data-bare /></ChatLink>));
    await settle();
    expect(host.querySelector("[data-bare]")).toBeNull();
    const loadingPage = host.querySelector<HTMLElement>("[data-page-loading]");
    expect(loadingPage).not.toBeNull();
    expect(loadingPage!.querySelector(":scope > header")).not.toBeNull();
    const center = loadingPage!.querySelector<HTMLElement>('[role="status"]')?.parentElement;
    expect(center?.className).toContain("flex-1");
    expect(center?.className).toContain("items-center");
    expect(center?.className).toContain("justify-center");
    expect(location.pathname).toBe("/");
  });
});

describe("the palette", () => {
  it("finds a chat by the colleague's name or their assistant's", async () => {
    await draw(<Column />);
    await act(async () => { openPalette("jump"); root.render(<MissionProvider><Palette open onClose={() => {}} onNewAgent={() => {}} /></MissionProvider>); });
    await settle();
    const found = () => [...document.querySelectorAll<HTMLElement>("[role=option]")].find((option) => option.textContent!.includes("Bob 和 Kira"));
    for (const typed of ["kira", "bob"]) {
      await act(async () => setPaletteQuery(typed));
      await settle();
      expect(found(), typed).toBeDefined();
    }
    await click(found());
    expect(location.pathname).toBe(`/chat/${ROOM}`);
  });
});

describe("what the assistant's conversation of a chat asks", () => {
  const chat = OPEN.session!;
  // as the server sends a chat conversation's card: it keeps no Always (assistant/fleet_ix.go)
  const asks = { id: "ix_command", machine_id: chat.machine_id, session_id: chat.session_id, kind: "permission", created_at: at, agent: "codex",
    tool_name: "run_command", tool_input: { command: "echo ready" }, always_honored: false } as Interaction;
  const conversation = { machine_id: chat.machine_id, session_id: chat.session_id, title: "Room conversation", cwd: "/w", status: "working", state: "needs_you",
    assistant: true, origin: "room", updated_at: at } as unknown as Session;
  const focus = { compactDock: false, short: false, keyboard: false, cardField: false, dismissKeyboard: () => {} };
  function Count() {
    return <output data-count>{useRoomNeeds()(OPEN)}</output>;
  }
  const waits = () => Object.assign(getState(), {
    machines: [...getState().machines, { id: chat.machine_id, name: "Server", online: true }],
    sessions: { ...getState().sessions, [chat.machine_id]: [conversation] },
    interactions: [asks],
  });

  it.each([
    ["en", "Friday", "Bob & Kira", "Friday (your assistant) · on Server · in “Bob & Kira”"],
    ["zh-Hans", "Friday", "Bob 和 Kira", "Friday（你的助手） · 在 Server 上 · 来自「Bob 和 Kira」"],
    ["en", "", "Bob & Kira", "Your assistant · on Server · in “Bob & Kira”"],
    ["zh-Hans", "", "Bob 和 Kira", "你的助手 · 在 Server 上 · 来自「Bob 和 Kira」"],
  ] as const)("attributes the local tool request in both trays (%s, name %j) and settles it once", async (lang, assistant, roomTitle, subtitle) => {
    await initI18n(lang);
    try {
      const [me, ...peers] = OPEN.people;
      rooms = [{ ...OPEN, people: [{ ...me, assistant }, ...peers] }];
      waits();
      await draw(<>
        <div data-chat-dock id="main-dock"><ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={focus} /></div>
        <div data-chat-dock id="chat-dock"><Questions /></div>
        <Count />
      </>);
      const main = () => host.querySelector("#main-dock [data-decision-dock]"), over = () => host.querySelector("#chat-dock [data-decision-dock]");
      expect(over()!.textContent).toContain("echo ready");
      expect(over()!.querySelector("[data-permission-where]")?.textContent).toBe(subtitle);
      expect(main()!.querySelector("[data-permission-where]")?.textContent).toBe(subtitle);
      const offered = [...over()!.querySelectorAll("button")].map((button) => button.textContent);
      expect(offered).not.toContain(t("chat-interactions.always_allow"));
      expect(offered).not.toContain(t("chat-interactions.hand_back"));
      expect(main()!.querySelector("[data-need-source]")!.textContent).toBe(roomTitle);
      expect(over()!.querySelector("[data-need-source]")).toBeNull();
      expect(host.querySelector("[data-count]")!.textContent).toBe("1");

      await click([...over()!.querySelectorAll("button")].find((button) => button.textContent!.startsWith(t("chat-interactions.allow"))));
      expect(writes.map(({ path }) => path)).toEqual([`/interactions/${asks.id}/resolve`]);
      expect(over()).toBeNull();
      expect(main()).toBeNull();
    } finally {
      await initI18n("zh-Hans");
    }
  });

  it("leads from Main's tray to the chat", async () => {
    waits();
    await draw(<div data-chat-dock id="main-dock"><ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={focus} /></div>);
    await click(host.querySelector("#main-dock [data-need-source]"));
    expect(location.pathname).toBe(`/chat/${ROOM}`);
  });

  it("can be answered on Main before Main has said its first word", async () => {
    waits();
    Object.assign(getState(), { assistant: { machine_id: "mac", main: "", conversations: [] } });
    await draw(<PersonaAssistant />);
    expect(host.querySelector("[data-new-conversation] [data-decision-dock]")!.textContent).toContain("echo ready");
  });
});
