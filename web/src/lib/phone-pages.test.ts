// The pages of a phone, which lie on each other: which one is on top, where Back leads, and when a page turns.
import { expect, it } from "vitest";
import type { Column } from "./entry";
import { pageOn, pageUnder, turnBetween, type Screen } from "./phone-pages";
import type { Route } from "./router";

const main: Route = { name: "persona" }, agent = (sid: string): Route => ({ name: "session", mid: "m", sid });
const screen = (over: Partial<Screen> = {}): Screen => ({ route: main, column: {}, sidebar: false, ...over });
const task = (id: string) => ({ id, title: id });
/** The column after these steps, each a task by its id, the list ("") or a panel. */
const steps = (...shown: (string | Column["panel"])[]) => shown.reduce<Column>(({ was: _, ...was }, now, i) =>
  ({ ...(typeof now === "string" ? { task: now ? task(now) : null } : { task: was.task, panel: now }), over: i + 1, was }), {});
const under = (s: Screen) => pageUnder(s)?.place;

it("Main is the bottom, and what was opened last is on top", () => {
  expect([pageOn(screen()), under(screen())]).toEqual([{ route: main }, undefined]);
  expect(pageOn(screen({ column: steps("", "a", "b") }))).toEqual({ task: "b", title: "b" });
  expect(pageOn(screen({ column: steps("") }))).toEqual({ panel: "tasks" });
  expect(pageOn(screen({ route: agent("s"), column: steps({ kind: "files", mid: "m", sid: "s", cwd: "/" }) }))).toEqual({ panel: "files" });
  // what stands beside the page on a wide window is not on the screen of a phone
  expect(pageOn(screen({ route: agent("s"), column: { task: task("a") } }))).toEqual({ route: agent("s") });
});

it("Back is the page below, step by step", () => {
  expect(under(screen({ column: steps("", "a", "b") }))).toEqual({ task: "a", title: "a" });
  expect(under(screen({ column: steps("", "a") }))).toEqual({ panel: "tasks" });
  expect(under(screen({ column: steps("") }))).toEqual({ route: main });
  expect(under(screen({ column: steps("a") }))).toEqual({ route: main });
});

it("a page with an address of its own has under it what its entry says: a task, the list, another page, or Main", () => {
  expect(pageUnder(screen({ route: agent("s"), under: { path: "/", steps: 1, main: 3, task: task("b"), on: "task" } }))).toEqual({ place: { task: "b", title: "b" }, steps: 1 });
  expect(under(screen({ route: agent("s"), under: { path: "/", steps: 1, on: "tasks" } }))).toEqual({ panel: "tasks" });
  expect(pageUnder(screen({ route: agent("s"), under: { path: "/s/m/first", steps: 2 } }))).toEqual({ place: { route: { name: "session", mid: "m", sid: "first" } }, steps: 2 });
  // a task that only stood beside the page is not what lies under this one
  expect(under(screen({ route: { name: "machine", mid: "m" }, under: { path: "/machines", steps: 1, task: task("a") } }))).toEqual({ route: { name: "machines" } });
  expect(under(screen({ route: agent("s") }))).toEqual({ route: main });
});

it("what is picked in the sidebar lies over it, and the sidebar over the page it was opened on", () => {
  const side = screen({ sidebar: true });
  expect([pageOn(side), under(side)]).toEqual([{ panel: "sidebar" }, { route: main }]);
  expect(under(screen({ route: agent("s"), sidebar: true, under: { path: "/", steps: 1, main: 1 } }))).toEqual({ route: agent("s") });
  expect(under(screen({ route: agent("t"), under: { path: "/", steps: 1, on: "sidebar", main: 2 } }))).toEqual({ panel: "sidebar" });
  // it slides in and out from the left by itself; a page picked there turns
  expect([turnBetween(screen(), side, "on"), turnBetween(side, screen(), "back")]).toEqual([undefined, undefined]);
  expect([turnBetween(side, screen({ route: agent("s") }), "on"), turnBetween(screen({ route: agent("s") }), side, "back")]).toEqual(["on", "back"]);
  // down to Main from the one over an Agent
  expect(turnBetween(screen({ route: agent("s"), sidebar: true }), screen(), "back")).toBe("back");
});

it("an Agent's live inspector is a native column step that lies under panels opened from it", () => {
  const s = screen({ route: agent("s") });
  const inspector: Screen = { ...s, column: { task: task("a"), inspector: true, over: 1, was: { task: task("a") } } };
  const file: Screen = { ...s, column: { task: task("a"), inspector: true, panel: { kind: "changes", mid: "m", sid: "s", scope: "session" }, over: 2, was: inspector.column } };
  expect([pageOn(inspector), under(inspector)]).toEqual([{ panel: "inspector" }, { route: agent("s") }]);
  expect(under(file)).toEqual({ panel: "inspector" });
  expect([turnBetween(s, inspector, "on"), turnBetween(inspector, s, "back")]).toEqual(["on", "back"]);
  expect([turnBetween(inspector, file, "on"), turnBetween(file, inspector, "back")]).toEqual(["on", "back"]);
});

it("a page turns when another one is on top, the way the entries went", () => {
  const list = screen({ column: steps("") }), open = screen({ column: steps("", "a") }), sub = screen({ column: steps("", "a", "b") });
  expect([turnBetween(screen(), list, "on"), turnBetween(open, sub, "on"), turnBetween(sub, open, "back")]).toEqual(["on", "on", "back"]);
  // into the Agent of a subtask, and back into the pile it was left from
  expect([turnBetween(sub, screen({ route: agent("s") }), "on"), turnBetween(screen({ route: agent("s") }), sub, "back")]).toEqual(["on", "back"]);
  // an entry that only says something else does not turn
  expect(turnBetween(open, sub, undefined)).toBeUndefined();
});

it("the same page under another address is no turn: its tab, a view of it, a message in it, or what stands beside it", () => {
  const at = (over: object) => screen({ route: { ...agent("s"), ...over } as Route });
  expect(turnBetween(at({}), at({ view: "term" }), "on")).toBeUndefined();
  expect(turnBetween(at({}), at({ at: "m1" }), "on")).toBeUndefined();
  expect(turnBetween(at({}), screen({ route: { name: "tab", mid: "m", space: "w", slot: "1", sid: "s" } }), "on")).toBeUndefined();
  expect(turnBetween(screen(), screen({ route: { name: "persona", at: "m1" } }), "on")).toBeUndefined();
  expect(turnBetween(at({}), { ...at({}), column: { task: task("a") } }, "on")).toBeUndefined();
});

it("a shared chat in the column is a page of its own: a quick look, or the tasks that came of it", () => {
  const room: Route = { name: "chat", id: "room_a" }, chat = (view: "peek" | "tasks") => ({ id: "room_a", view });
  const listed: Column = { task: null, chat: chat("tasks"), over: 1, was: {} };
  expect([pageOn(screen({ route: room, column: listed })), under(screen({ route: room, column: listed }))]).toEqual([{ chat: chat("tasks") }, { route: room }]);
  expect(under(screen({ route: room, column: { task: task("a"), over: 2, was: listed } }))).toEqual({ chat: chat("tasks") });
  // from the quick look into the chat's own page: back is the look
  expect(under(screen({ route: room, under: { path: "/", steps: 2, chat: chat("peek"), on: "chat" } }))).toEqual({ chat: chat("peek") });
  const looked = screen({ column: { task: null, chat: chat("peek"), over: 1, was: {} } });
  expect(turnBetween(looked, screen({ column: { task: null, chat: chat("tasks"), over: 1, was: {} } }), "on")).toBe("on");
});
