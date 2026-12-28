// @vitest-environment jsdom
// What an entry of the history says of the screen, whichever way it was made: the page under its own, and the steps of the right
// column. Back, Forward and a reload show what it says; nothing else remembers anything.
import { beforeEach, describe, expect, it } from "vitest";
import { openOverlay, overlayDepth } from "./back-close";
import { column, columnScroll, entriesOver, lastMove, onSidebar, openSidebarPage, pushInner, underEntry } from "./entry";
import { leavePage, openAgentBeside, openTask } from "./handoff";
import { backTo, chatBeside, closePanel, leaveColumn, openChatBeside, openInspector, openPanel, sayPlace, showAllTasks, turnColumn } from "./panel";
import { navigate, putMainUnder } from "./router";

const at = () => location.pathname + location.search;
const step = (go: () => void) => new Promise<void>((done) => {
  addEventListener("popstate", () => done(), { once: true });
  go();
});
const back = (n = 1) => step(() => history.go(-n));
const A = { id: "a", title: "Ship the release" }, B = { id: "b", title: "Write the notes" };
const file = { kind: "file", mid: "mac", path: "/code/plan.md" } as const, files = { kind: "files", mid: "mac", sid: "s", cwd: "/code" } as const;

beforeEach(() => { history.pushState(null, "", "/"); });

describe("the page under a page", () => {
  it("is what it was opened from, and every entry knows how far down Main is", async () => {
    navigate("/s/mac/b");
    expect(underEntry()).toEqual({ path: "/", steps: 1, main: 1 });
    navigate("/settings");
    pushInner({}, "/settings?tab=models");
    expect(underEntry()).toEqual({ path: "/settings", steps: 1, main: 3 });
    // an address that takes another's place lies on the same page
    navigate("/routines", true);
    expect(underEntry()).toEqual({ path: "/settings", steps: 1, main: 3 });
    await back(3);
    expect([at(), underEntry()]).toEqual(["/", undefined]);
  });

  it("the same page at another place in it lies on what it lay on", () => {
    navigate("/s/mac/b");
    navigate("/s/mac/b?at=m1");
    expect(underEntry()).toEqual({ path: "/", steps: 2, main: 2 });
  });

  it("a page is left for what it was opened from, whatever was opened on it since; one opened by its own address, for Main", async () => {
    navigate("/s/mac/b");
    navigate("/settings");
    turnColumn(A);
    turnColumn(B);
    await step(leavePage);
    expect(at()).toBe("/s/mac/b");
    history.pushState(null, "", "/settings");
    leavePage();
    expect(at()).toBe("/");
  });

  it("a phone's sidebar is an entry of its own: what is picked there comes over it, but the page under it", async () => {
    navigate("/s/mac/a");
    openSidebarPage();
    openSidebarPage();
    expect([at(), onSidebar(), entriesOver(), underEntry()]).toEqual(["/s/mac/a", true, 1, { path: "/", steps: 1, main: 1 }]);
    navigate("/machines");
    expect([onSidebar(), underEntry()]).toEqual([false, { path: "/s/mac/a", steps: 1, main: 3, on: "sidebar" }]);
    await back();
    expect([at(), onSidebar()]).toEqual(["/s/mac/a", true]);
    const entries = history.length;
    await step(() => navigate("/s/mac/a"));
    expect([at(), onSidebar(), history.length]).toEqual(["/s/mac/a", false, entries]);
  });

  it.each(["/s/mac/b?at=m1", "/machines"])("a phone that starts on %s has Main under it", async (address) => {
    history.pushState(null, "", address);
    const entries = history.length;
    putMainUnder();
    expect([at(), history.length, underEntry()]).toEqual([address, entries + 1, { path: "/", steps: 1, main: 1 }]);
    // a reload finds it there already
    putMainUnder();
    expect(history.length).toBe(entries + 1);
    await back();
    expect(at()).toBe("/");
  });

  it.each(["/", "/todos?id=t1", "/todos"])("%s needs nothing under it: it is Main, or opens beside it", (address) => {
    history.pushState(null, "", address);
    const entries = history.length;
    putMainUnder();
    expect([at(), history.length]).toEqual([address, entries]);
  });
});

describe("the right column", () => {
  it("goes on a step at a time and Back the same way, without the page's address moving", async () => {
    expect(column()).toEqual({});
    turnColumn(A);
    turnColumn(B);
    openPanel(file);
    expect([at(), column().task, column().panel, column().over]).toEqual(["/", B, file, 3]);
    const seen = [];
    for (let i = 0; i < 3; i++) { await back(); seen.push([column().task?.id, column().panel, column().over]); }
    expect(seen).toEqual([["b", undefined, 2], ["a", undefined, 1], [undefined, undefined, undefined]]);
    await step(() => history.forward());
    expect(column().task).toEqual(A);
  });

  it("one file gives its place to the next, and what a panel shows of itself makes no step", () => {
    turnColumn(A);
    openPanel(files);
    const entries = history.length;
    openPanel(file);
    expect([column().panel, column().task, history.length]).toEqual([file, A, entries]);
    openPanel(files);
    sayPlace(files, "/code/docs", "/code/docs/plan.md");
    expect([column().panel, history.length]).toEqual([{ ...files, path: "/code/docs", file: "/code/docs/plan.md" }, entries]);
    // another folder's does not speak for it
    sayPlace({ ...files, sid: "other" }, "/tmp", undefined);
    expect(column().panel).toMatchObject({ path: "/code/docs" });
  });

  it("‹ goes back to the entry that shows it, and where none does this one shows it", async () => {
    turnColumn(null);
    turnColumn(A);
    const entries = history.length;
    await step(() => backTo({ task: null }));
    expect([column().task, column().over, history.length]).toEqual([null, 1, entries]);
    // a part opened from a link: its goal was never on the screen
    turnColumn(B);
    backTo({ task: A });
    expect([column().task, column().over, lastMove()]).toEqual([A, 2, "back"]);
    await step(closeAll);
    expect([column().over, at()]).toEqual([undefined, "/"]);
  });
  const closeAll = () => leaveColumn();

  it("stands as it was beside whatever comes into the middle, an Agent of one's own choice excepted, and Back finds it so", async () => {
    turnColumn(A);
    openAgentBeside("mac", "s1");
    expect([at(), column().task, column().over]).toEqual(["/s/mac/s1", A, undefined]);
    expect(underEntry()).toMatchObject({ path: "/", steps: 1, main: 2, task: A, on: "task" });
    navigate("/settings");
    expect(column().task).toEqual(A);
    // nobody has said what stands beside this one: its page turns the column to the task it is on
    navigate("/s/mac/s2");
    expect(column()).toEqual({});
    await back();
    await back();
    await back();
    expect([at(), column().task, column().over]).toEqual(["/", A, 1]);
  });

  it("a panel its page opens by itself makes no step, one the owner opens does, and closing leaves the task", async () => {
    turnColumn(A);
    const entries = history.length;
    openPanel(files, true);
    expect([column().panel, history.length]).toEqual([files, entries]);
    openPanel(null, true);
    expect([column().panel, column().task]).toEqual([undefined, A]);
    openPanel(files);
    expect(history.length).toBe(entries + 1);
    await step(closePanel);
    expect([column().panel, column().task, column().over]).toEqual([undefined, A, 1]);
  });

  it("knows how far down a page of it was when something was opened from there", async () => {
    let down = 90;
    columnScroll(() => down);
    turnColumn(A);
    down = 40;
    turnColumn(B);
    down = 0;
    await back();
    expect(column()).toMatchObject({ task: A, at: 40 });
    await back();
    expect(column()).toMatchObject({ at: 90 });
    columnScroll(undefined);
  });

  it("the page showing now, asked for again, is there as it came", async () => {
    navigate("/s/mac/s1");
    turnColumn(A);
    turnColumn(B);
    await step(() => navigate("/s/mac/s1"));
    expect([at(), column()]).toEqual(["/s/mac/s1", {}]);
  });

  it("a menu or a dialog gives its entry to what is opened from it; opening inspector from a task keeps scroll and Back returns to it", async () => {
    turnColumn(A);
    openOverlay(() => {});
    turnColumn(B);
    expect([overlayDepth(), column().over]).toEqual([0, 2]);
    await back();
    expect(column().task).toEqual(A);
    openAgentBeside("mac", "s1");
    let down = 140;
    columnScroll(() => down);
    const session = { mid: "mac", sid: "s1" };
    openInspector(session);
    expect([column().task, column().inspector, column().over]).toEqual([A, session, 1]);
    down = 45;
    openPanel(file);
    expect([column().task, column().inspector, column().panel, column().over]).toEqual([A, session, file, 2]);
    await step(closePanel);
    expect([column().task, column().inspector, column().panel, column().at]).toEqual([A, session, undefined, 45]);
    await step(() => backTo({ task: A }));
    expect([column().task, column().inspector, column().at]).toEqual([A, undefined, 140]);
    columnScroll(undefined);
  });
});

it("a task that is on the screen already is pointed out, not opened once more", () => {
  const rail = document.body.appendChild(document.createElement("div"));
  Object.assign(rail.dataset, { rail: "standing", task: "a" });
  const entries = history.length;
  openTask("a", A.title);
  expect([column(), history.length]).toEqual([{}, entries]);
  rail.remove();
  openTask("a", A.title);
  expect([column().task, history.length]).toEqual([A, entries + 1]);
});

describe("a shared chat in the column", () => {
  const room = "room_a", own = { id: room, view: "tasks" } as const;

  it("is the chat's page's own until somebody says otherwise, and leads to all tasks and back", async () => {
    navigate("/chat/room_a");
    expect([column(), chatBeside(column(), room)]).toEqual([{}, own]);
    showAllTasks();
    expect([column().task, chatBeside(column(), room)]).toEqual([null, undefined]);
    // the chat's header brings its own list over that one; "all tasks" then goes back to it
    openChatBeside(room, "tasks");
    expect(chatBeside(column(), room)).toEqual(own);
    await step(showAllTasks);
    expect([column(), chatBeside(column(), room)]).toEqual([{ task: null }, undefined]);
  });

  it("leads to all tasks, not back to itself, when its header opened it over the page's own list", () => {
    navigate("/chat/room_a");
    openChatBeside(room, "tasks");
    showAllTasks();
    expect([column().task, chatBeside(column(), room)]).toEqual([null, undefined]);
  });

  it("stays under what is opened on it, and the page opened from it says it was on it", async () => {
    navigate("/");
    openChatBeside(room);
    openPanel(file);
    await step(closePanel);
    expect(column().chat).toEqual({ id: room, view: "peek" });
    navigate("/chat/room_a");
    expect(underEntry()).toMatchObject({ path: "/", chat: { id: room, view: "peek" }, on: "chat" });
  });
});
