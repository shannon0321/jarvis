// @vitest-environment jsdom
// The People page, "New group", the sidebar's five rows, ⌘K over groups and what stands around a group (its column, its tasks
// elsewhere, the quick look), through the real stores: rows the hub pushes, the cards that wait, the tasks of the chats. The
// hub is faked; the world made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia = ((query: string) => ({ matches: query.includes("fine") || query.includes("reduced-motion"), media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { t } from "../../i18n";
import { resetCachedDecisions } from "../../lib/decisions";
import { closePalette, openPalette, setPaletteQuery } from "../../lib/palette";
import { flushRows, resetRows, rowsHello } from "../../lib/rows/store";
import { useColumn } from "../../lib/entry";
import { openChatBeside } from "../../lib/panel";
import { peerOf } from "../../lib/room-task";
import { getState, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { ExternalDecision, RoomPerson, RoomRow } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "../cockpit/mission-context";
import { ColumnPage } from "../cockpit/RailHost";
import { Palette } from "../Palette";
import "./ChatPeek";
import { ChatTasks } from "./ChatTasks";
import "./ConnectDialog";
import "./DisconnectChat";
import "./NewGroup";
import "./TaskMarks";
import { TaskOrigin } from "./TaskPeer";
import { PeopleList } from "./PeopleList";
import { PeoplePage } from "./PeoplePage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const NOW = new Date(2030, 0, 10, 15, 0).getTime();
const at = (days: number, hour: number, minute = 0) => new Date(2030, 0, 10 - days, hour, minute).toISOString();
const person = (side: string, name: string, assistant: string, team = ""): RoomPerson => ({ side, name, assistant, hue: "teal", ...(team && { team }) });
const me = person("side_a", "Alice", "Friday", "Order storage"), bob = person("side_b", "Bob", "Kira", "Billing"), carol = person("side_c", "Carol", "Otto", "Traffic"),
  dan = person("side_d", "王小明", "小满", "数据平台"), eve = person("side_e", "Eve", "Milo");
const room = (id: string, people: RoomPerson[], patch: Partial<RoomRow> = {}): RoomRow =>
  ({ id, state: "open", me: me.side, host: me.side, people: [me, ...people], rev: 1, at: at(0, 12), unread: 0, ...patch }) as RoomRow;
const WORLD = (): RoomRow[] => [
  room("room_g", [bob, carol], { name: "Rollout tonight", at: at(0, 14, 50) }),
  room("room_b", [bob], { at: at(0, 14, 41), groups: true }),
  room("room_c", [carol], { at: at(1, 18), groups: true }),
  room("room_e", [eve], { at: at(3, 9), groups: true }),
  room("room_d", [dan], { at: at(9, 9), groups: false }),
  room("room_x", [bob, dan, carol], { name: "Incident", state: "closed", at: at(0, 10, 31) }),
];
const todo = (id: string, title: string, patch: Partial<Todo>): Todo =>
  ({ id, title, origin: "main", created_at: at(0, 9), updated_at: at(0, 9), view: todoView("someone_else", { wait: { kind: "outside", who: "Kira", since: at(0, 9) } }), ...patch }) as Todo;
const question = (id: string, title: string, room_id: string): ExternalDecision => ({
  id, source: "persona.internal", dedupe_key: `d/${id}`, state_hash: "v1", state: "pending", room_id, resume_policy: "wake_main", created_at: at(0, 14), updated_at: at(0, 14),
  card: { title, actions: [{ id: "ok", label: "OK", on_pick: "answer" }] },
}) as ExternalDecision;

let host: HTMLDivElement, root: Root, rooms: RoomRow[], decisions: ExternalDecision[];
let writes: { path: string; body: unknown }[];
let answer: (path: string) => Response;

const settle = async () => {
  for (let i = 0; i < 5; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); });
};
/** What the hub says its rooms are now. */
let digest = "d1";
const push = async () => {
  await act(async () => { rowsHello({ sets: [{ kind: "room", scope: "assistant", digest }], legacy: ["session", "todo", "decision", "pairing"] }); });
  await settle();
  await act(async () => flushRows());
  await settle();
};
const draw = async (node: React.ReactNode) => {
  await act(async () => root.render(<MissionProvider>{node}</MissionProvider>));
  await push();
};
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => { (el as HTMLElement).focus(); (el as HTMLElement).click(); });
  await settle();
};
const type = async (input: HTMLInputElement, value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
};
const key = async (el: Element | null, name: string) => {
  await act(async () => { el!.dispatchEvent(new KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true })); });
  await settle();
};
const q = <E extends Element = HTMLElement>(selector: string) => document.querySelector<E>(selector);
const all = (selector: string) => [...document.querySelectorAll<HTMLElement>(selector)];
const listed = () => all("[data-people-row]").map((row) => row.dataset.peopleRow);
const says = (id: string) => q(`[data-people-row="${id}"] [data-says]`)?.textContent;
const sections = () => all("[data-section]").map((one) => [one.dataset.section, [...one.querySelectorAll<HTMLElement>("[data-people-row]")].map((row) => row.dataset.peopleRow)]);
const filters = () => all("[data-filter]").map((one) => [one.dataset.filter, one.textContent!.replace(/\D/g, "")]);

beforeEach(() => {
  // only the calendar is fixed: what a time reads depends on the day it is
  vi.useFakeTimers({ toFake: ["Date"], now: NOW });
  history.replaceState(null, "", "/people");
  localStorage.clear();
  rooms = WORLD();
  digest = "d1";
  decisions = [question("d1", "Can we start at 22:00?", "room_g")];
  writes = [];
  answer = () => Response.json({ id: "room_new" });
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    const path = new URL(url, "http://x").pathname.replace("/api/v1", "");
    if (init?.method && init.method !== "GET") {
      writes.push({ path, body: init.body ? JSON.parse(String(init.body)) : undefined });
      return answer(path);
    }
    if (path === "/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "room", scope: "assistant", digest, rows: rooms.map((one) => ({ id: one.id, row: one })) }] });
    if (path === "/decisions") return Response.json({ decisions });
    return Response.json({});
  }));
  Element.prototype.scrollIntoView = vi.fn();
  Object.assign(getState(), {
    assistant: { machine_id: "mac", main: "main", conversations: [] },
    todos: [todo("t_wait", "Release notes", { room_id: "room_b", responsible: { kind: "session", name: "Kira" } }), todo("t_done", "Checked billing", { room_id: "room_c", done_at: at(0, 11), view: todoView("completed") })],
    todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
    machines: [{ id: "mac", name: "MacBook", online: true }], sessions: {}, interactions: [],
  });
  resetRows();
  resetCachedDecisions();
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  closePalette();
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the People page", () => {
  it("reads the two profile pictures through the room and frames the assistant separately", async () => {
    const create = vi.fn().mockReturnValueOnce("blob:one").mockReturnValueOnce("blob:two");
    URL.createObjectURL = create;
    URL.revokeObjectURL = vi.fn();
    rooms = [room("room_b", [{ ...bob, photo: "first", assistant_photo: "second" }])];
    await draw(<PeoplePage />);
    const images = all('[data-people-row="room_b"] img');
    expect(images.map((img) => img.getAttribute("src"))).toEqual(["blob:one", "blob:two"]);
    expect(images[0].classList.contains("rounded-full")).toBe(true);
    expect(images[1].classList.contains("rounded-[26%]")).toBe(true);
    expect(images[1].classList.contains("object-cover")).toBe(true);
    expect(vi.mocked(fetch).mock.calls.map(([url]) => String(url)).filter((url) => url.includes("/photos/")))
      .toEqual([expect.stringContaining("/rooms/room_b/photos/first"), expect.stringContaining("/rooms/room_b/photos/second")]);
    rooms = [room("room_b", [{ ...bob, photo: "first", look: "persona-cap" }])];
    digest = "d2";
    await push();
    expect(q('[data-people-row="room_b"] [data-face="persona-cap"]')).not.toBeNull();
    expect(q("[data-assistant-photo]")).toBeNull();
  });

  it("lists what waits first, then by the days, and says how each chat stands", async () => {
    await draw(<PeoplePage />);
    expect(sections()).toEqual([["needs", ["room_g"]], ["today", ["room_b", "room_x"]], ["week", ["room_c", "room_e"]], ["earlier", ["room_d"]]]);
    expect([says("room_g"), says("room_b"), says("room_x"), says("room_c"), says("room_e")])
      .toEqual(["Can we start at 22:00?", "等 Kira：Release notes", "10:31 结束", "已完成：Checked billing", `${new Intl.DateTimeFormat("zh-Hans", { weekday: "short" }).format(new Date(at(3, 9)))}起没有新动静`]);
    // a group: its faces and how many are in it, the owner among them
    expect(q('[data-people-row="room_g"]')!.textContent).toContain("3");
    expect(q('[data-people-row="room_b"]')!.textContent).toContain("Billing");
  });

  it("narrows by the filters that hold somebody, and by what is typed, with the arrows and Enter", async () => {
    await draw(<PeoplePage />);
    expect(filters()).toEqual([["all", "6"], ["needs", "1"], ["waiting", "1"], ["people", "4"], ["groups", "2"]]);
    await click(q('[data-filter="groups"]'));
    expect(listed()).toEqual(["room_g", "room_x"]);
    await click(q('[data-filter="all"]'));
    const search = q<HTMLInputElement>("[data-people-page] input")!;
    await type(search, "traffic");
    expect(listed()).toEqual(["room_g", "room_x", "room_c"]);
    await type(search, "小满");
    expect(listed()).toEqual(["room_x", "room_d"]);
    await type(search, "nobody at all");
    expect([listed(), q("[data-nobody]")?.textContent]).toEqual([[], "没有找到与「nobody at all」匹配的人或群聊。"]);
    await type(search, "");
    search.focus();
    await key(search, "ArrowDown");
    expect((document.activeElement as HTMLElement).dataset.peopleRow).toBe("room_g");
    await key(document.activeElement, "ArrowDown");
    expect((document.activeElement as HTMLElement).dataset.peopleRow).toBe("room_b");
    await key(document.activeElement, "ArrowUp");
    await key(document.activeElement, "ArrowUp");
    expect(document.activeElement).toBe(search);
    await key(search, "Enter");
    expect(location.pathname).toBe("/chat/room_g");
  });

  it("offers only the filters that hold somebody, and shows everybody once the picked one empties", async () => {
    decisions = [];
    Object.assign(getState(), { todos: [] });
    await draw(<PeoplePage />);
    expect(filters()).toEqual([["all", "6"], ["people", "4"], ["groups", "2"]]);
    await click(q('[data-filter="groups"]'));
    rooms = rooms.filter((one) => !one.name);
    digest = "d2";
    await push();
    expect([filters().map(([one]) => one), listed().length]).toEqual([["all", "people"], 4]);
  });

  it("says where to begin while nobody is there", async () => {
    rooms = [];
    await draw(<PeoplePage />);
    expect([q("[data-testid=people-first]")?.textContent, listed(), q("[data-testid=people-new-group]")]).toEqual([t("rooms.connect"), [], null]);
  });

  it("offers no group where the assistant's server knows none", async () => {
    rooms = WORLD().map(({ host: _host, ...one }) => one as RoomRow);
    await draw(<PeoplePage />);
    expect([q("[data-testid=people-new-group]"), q("[data-testid=people-connect]")?.textContent]).toEqual([null, "和同事连接"]);
  });
});

describe("a new group", () => {
  const boxes = () => all("[data-candidate]").map((one) => {
    const box = one.querySelector("input")!;
    return [one.dataset.candidate, box.disabled, box.checked];
  });
  const start = () => q<HTMLButtonElement>("[data-testid=group-start]")!;

  it("ticks only those whose version knows groups, warns of those who meet for the first time, and opens the group", async () => {
    // one without groups whose chat moved lately is still listed after those who can be ticked
    rooms = WORLD().map((one) => one.id === "room_d" ? { ...one, at: at(0, 13) } : one);
    await draw(<PeoplePage />);
    await click(q("[data-testid=people-new-group]"));
    // those who can be ticked first; one whose Persona has no groups is listed with why
    expect(boxes()).toEqual([["side_b", false, false], ["side_c", false, false], ["side_e", false, false], ["side_d", true, false]]);
    expect(q('[data-candidate="side_d"] [data-no-groups]')?.textContent).toBe("对方的 Persona 还不支持群聊");
    expect([start().disabled, start().textContent]).toEqual([true, "建群"]);
    await click(q('[data-candidate="side_b"] input'));
    await click(q('[data-candidate="side_c"] input'));
    // Bob and Carol have a group with us already: nobody meets for the first time, and the name is still missing
    expect(q("[data-reads-all]")!.textContent).toBe("群里的每个人都能看到全部内容。");
    expect([start().disabled, start().textContent]).toEqual([true, "和 2 人建群"]);
    await click(q('[data-candidate="side_e"] input'));
    // Eve has no group with us: each of the three has somebody new, though Bob and Carol know each other
    expect(q("[data-reads-all]")!.textContent).toContain("Bob、Carol和Eve 当中，有些人可能会第一次在这里看到彼此的消息。");
    await click(q('[data-candidate="side_c"] input'));
    expect(q("[data-reads-all]")!.textContent).toContain("Bob和Eve 可能会第一次在这里看到彼此的消息。");
    await click(q('[data-candidate="side_c"] input'));
    await type(q<HTMLInputElement>("[data-group-name]")!, "  Checkout release ");
    answer = () => Response.json({ error: "Choose 2 to 19 people.", code: "room_people" }, { status: 400 });
    await click(start());
    expect([q("[role=alert]")?.textContent, location.pathname]).toEqual(["Choose 2 to 19 people.", "/people"]);
    // one the server did not answer is asked for again as the same group
    answer = () => Response.json({ error: "Your assistant is restarting.", code: "assistant_offline" }, { status: 503 });
    await click(start());
    answer = () => Response.json({ id: "room_new" });
    await click(start());
    const posted = writes.filter((one) => one.path === "/rooms/groups").map((one) => one.body as { id: string; name: string; people: string[] });
    expect(posted.map((one) => [one.name, [...one.people].sort()])).toEqual(Array(3).fill(["Checkout release", ["side_b", "side_c", "side_e"]]));
    expect([posted[0]!.id === posted[1]!.id, posted[1]!.id === posted[2]!.id]).toEqual([false, true]);
    // the group opens once its row is in, not before
    expect([location.pathname, q("[data-group-name]") !== null]).toEqual(["/people", true]);
    rooms = [...rooms, room("room_new", [bob, carol, eve], { name: "Checkout release" })];
    digest = "d2";
    await push();
    expect(location.pathname).toBe("/chat/room_new");
  });
});

describe("the sidebar's People with groups", () => {
  const go = () => (e: React.MouseEvent) => e.preventDefault();
  const rows = () => all("[data-chat-row]").map((row) => row.dataset.chatRow);

  it("lists five at most, what waits first and the open one among them, and leads to the rest", async () => {
    rooms = [...WORLD(), room("room_7", [person("side_f", "Fay", "Nova")], { at: at(12, 9), groups: true })];
    await draw(<PeopleList activeKey="c:room_7" go={go} />);
    expect(rows()).toEqual(["room_g", "room_b", "room_x", "room_c", "room_7"]);
    expect([q("[data-all-people]")?.getAttribute("href"), q("[data-all-people]")?.textContent]).toEqual(["/people", "全部同事和群聊7"]);
    // a group says how many people are in it; one that ended says so instead
    expect([q('[data-chat-row="room_x"]')?.textContent, q('[data-chat-row="room_g"]')?.textContent]).toEqual([expect.stringContaining("已结束"), expect.stringContaining("1 件等你处理")]);
    decisions = [];
    await act(async () => resetCachedDecisions());
    await draw(<PeopleList activeKey="persona" go={go} />);
    // the number shown, then the same as it is said
    expect(q('[data-chat-row="room_g"]')?.textContent).toMatch(/33 人$/);
    expect(rows()).toEqual(["room_g", "room_b", "room_x", "room_c", "room_e"]);
  });

  it("offers a group and a connection from +, or only a connection where the server knows no groups", async () => {
    rooms = WORLD().slice(0, 3);
    await draw(<PeopleList activeKey="persona" go={go} />);
    expect(q("[data-all-people]")).toBeNull();
    await click(q("[data-people-add]"));
    expect(all("[role=menuitem]").map((item) => item.textContent)).toEqual(["新建群聊", t("rooms.connect")]);
    await click(all("[role=menuitem]")[0]);
    expect(q("[data-group-name]")).not.toBeNull();
    await act(async () => root.unmount());
    root = createRoot(host);
    resetRows();
    rooms = WORLD().slice(1, 3).map(({ host: _host, ...one }) => one as RoomRow);
    await draw(<PeopleList activeKey="persona" go={go} />);
    await click(q("[data-people-add]"));
    expect([q("[role=menuitem]"), q("[data-group-name]")]).toEqual([null, null]);
    expect(q("[data-connect]")).not.toBeNull();
  });
});

describe("⌘K", () => {
  it("finds a group by its name or a member's, and the page of everybody", async () => {
    await draw(<div />);
    await act(async () => { openPalette("jump"); root.render(<MissionProvider><Palette open onClose={() => {}} onNewAgent={() => {}} /></MissionProvider>); });
    await settle();
    const options = () => all("[role=option]").map((option) => option.textContent!);
    for (const typed of ["rollout", "数据平台"]) {
      await act(async () => setPaletteQuery(typed));
      await settle();
      expect(options().some((one) => one.includes(typed === "rollout" ? "Rollout tonight" : "Incident")), typed).toBe(true);
    }
    await act(async () => setPaletteQuery("全部同事"));
    await settle();
    await click(all("[role=option]").find((option) => option.textContent!.includes("全部同事和群聊")));
    expect(location.pathname).toBe("/people");
  });
});

describe("around a group", () => {
  const rollout = (patch: Partial<RoomRow> = {}) => room("room_g", [bob, { ...carol, left: true }, dan], { name: "Rollout tonight", at: at(0, 14, 50), ...patch });
  const readers = () => all("[data-reader]").map((one) => [one.dataset.reader, one.querySelector("[data-team]")?.textContent ?? ""]);
  const leave = async (hostSide: string) => {
    rooms = [rollout({ host: hostSide })];
    await draw(<ChatTasks room="room_g" />);
    await click(q('[data-testid="chat-leave"]'));
    return [q("[role=dialog]")!.textContent, q('[data-testid="chat-leave-confirm"]')!.textContent];
  };

  it("lists who reads it now, with their teams, and asks before leaving; the starter ends it for everybody", async () => {
    const [body, confirm] = await leave(me.side);
    expect(readers()).toEqual([["side_a", "Order storage"], ["side_b", "Billing"], ["side_d", "数据平台"]]);
    expect(q("[data-chat-readers] h3")!.textContent).toContain("6");
    expect([body, confirm]).toEqual([expect.stringContaining("这个群是你发起的，你退出后对所有人结束"), "退出并结束"]);
    await click(q('[data-testid="chat-leave-confirm"]'));
    expect(writes.map((one) => one.path)).toContain("/rooms/room_g/leave");
  });

  it("says that a member only leaves", async () => {
    const [body, confirm] = await leave(bob.side);
    expect([body, confirm]).toEqual([expect.stringContaining("退出「Rollout tonight」？"), "退出"]);
    expect(body).not.toContain("对所有人结束");
  });

  it("marks a task with the group, names the member who has it, and heads the quick look with its name", async () => {
    rooms = [rollout()];
    Object.assign(getState(), { todos: [todo("t_ours", "Run the tickets", { room_id: "room_g", view: todoView("agent_running") }),
      todo("t_theirs", "Ship billing", { room_id: "room_g", responsible: { kind: "session", name: "Kira" } })] });
    const Column = () => <ColumnPage column={useColumn()} />;
    await draw(<Column />);
    expect(q('[data-peer="room_g"] [data-group-mark]')).not.toBeNull();
    expect(q('[data-peer="room_g"]')?.textContent).toMatch(/来自 Rollout tonight$/);
    expect(q('[data-peer-line="room_g"]')?.textContent).toContain("Bob 的助手 Kira 在处理");
    await act(async () => openChatBeside("room_g"));
    await settle();
    expect(q("[data-chat-peek] h2 [data-group-mark]")).not.toBeNull();
    expect(q("[data-chat-peek] h2")?.textContent).toMatch(/Rollout tonight$/);
  });

  it("says on a task's page which group it came from", async () => {
    await draw(<TaskOrigin peer={peerOf(todo("t", "Run", { room_id: "room_g" }), rollout())!} done={false} />);
    expect(q("[data-task-origin]")?.textContent).toMatch(/^[^帮]*来自群聊「Rollout tonight」$/);
    await draw(<TaskOrigin peer={peerOf(todo("t", "Ship", { room_id: "room_g", responsible: { kind: "person", name: "王小明" } }), rollout())!} done={false} />);
    expect(q("[data-task-origin]")?.textContent).toContain("王小明在处理，来自群聊「Rollout tonight」");
  });
});
