// @vitest-environment jsdom
// The shared chat on screen, over the rows the hub pushes and the room routes: the box and its two tabs, the lines that can
// still be taken back or were kept, a chat that ended, and what counts as read.
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { initI18n, t } from "../../i18n";
import posts from "../../../../spec/fixtures/cockpit/room_posts.json";
import work from "../../../../spec/fixtures/cockpit/room_work.json";
import behind from "../../../../spec/fixtures/cockpit/room_work_behind.json";
import samples from "../../../../spec/fixtures/wire/rooms.json";
import injections from "../../../../spec/fixtures/injected/cases.json";
import { resetDecisionDrafts } from "../../lib/decision-drafts";
import { clearEchoes } from "../../lib/decision-echo";
import { resetCachedDecisions } from "../../lib/decisions";
import { storedValue } from "../../lib/compatibility";
import { storedDraft } from "../../lib/drafts";
import { column } from "../../lib/entry";
import { clock } from "../../lib/format";
import { stateName } from "../../lib/state-labels";
import { EMPTY_MISSION, MissionContext, missionStore } from "../../lib/mission-store";
import { BYPASS_MODE, modeTitle } from "../../lib/session-actions";
import { connect, endInteraction, reset } from "../../lib/store";
import { set } from "../../lib/store-state";
import type { ExternalDecision, Interaction, Item, RoomLine, RoomRow, RoomTaskSummary } from "../../lib/types";
import { ChatActionsContext } from "../chat/chat-actions";
import { MessageActions } from "../chat/MessageActions";
import { ChatTasks } from "./ChatTasks";
import { SharedChat } from "./SharedChat";
import { sharedDraft } from "./drafts";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME = "side_a", BOB = "side_b";
/** Each test a chat of its own: what was read of one stays with the page. */
let ID = "room_0", rooms = 0;
const people = [{ side: ME, name: "Alice", assistant: "Friday", hue: "orange" }, { side: BOB, name: "Bob", assistant: "Kira", hue: "teal" }];
const open = (patch: Partial<RoomRow> = {}): RoomRow => ({ id: ID, state: "open", calls: true, me: ME, people, rev: 1, at: "2030-01-01T11:00:00Z", unread: 0, session: { machine_id: "server", session_id: "s1" }, ...patch });
const said = (seq: number | undefined, side: string, text: string, patch: Partial<RoomLine> = {}): RoomLine =>
  ({ id: patch.id ?? `line_${seq}`, ...(seq !== undefined && { seq }), kind: "said", side, at: "2030-01-01T11:00:00Z", body: { text }, ...patch });

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  onclose?: (event: { code: number }) => void;
  constructor(public url: string) { Socket.last = this; }
  send() {}
  close() { this.readyState = 3; }
  push(value: unknown) { this.onmessage?.({ data: JSON.stringify(value) }); }
}

let reactionSet: { kind: string; scope: string; digest: string; rows: unknown[] } | undefined;
let room: RoomRow, lines: RoomLine[], calls: { method: string; path: string; body?: Record<string, unknown> }[];
let taskRead: (url: URL) => Response;
let items: Item[];
let decisions: ExternalDecision[];
let mission: ReturnType<typeof missionStore>;
/** What the hub does before it answers a leave; it may refuse. */
let leaving: () => Response | undefined;
let root: Root, host: HTMLDivElement;

const settle = (ms = 0) => act(async () => {
  await vi.advanceTimersByTimeAsync(ms + 400);
  await vi.dynamicImportSettled();
  await vi.advanceTimersByTimeAsync(50);
});
const sent = (method: string, path: string) => calls.filter((call) => call.method === method && call.path === path);
const box = () => host.querySelector<HTMLTextAreaElement>("[data-shared-composer] [data-composer-input]")!;
const side = () => host.querySelector<HTMLElement>("[data-shared-composer]")?.dataset.side;
const press = async (element: Element | null | undefined) => {
  expect(element).toBeTruthy();
  await act(async () => (element as HTMLElement).click());
  await settle();
};
const button = (label: string, within: ParentNode = host) => [...within.querySelectorAll("button")].find((one) => one.textContent === label);
const type = async (text: string, caret = text.length) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), text);
    box().setSelectionRange(caret, caret);
    box().dispatchEvent(new Event("input", { bubbles: true }));
  });
  await settle();
};
/** Whose assistants the chat shows at work, in its order. */
const atWork = () => [...host.querySelectorAll<HTMLElement>("[data-now]")].map((one) => one.dataset.now);
const enter = () => act(async () => { box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })); });
const send = async () => press(host.querySelector('[data-shared-composer] [data-testid="composer-send"]'));

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T12:00:00Z") });
  localStorage.clear();
  ID = `room_${++rooms}`;
  history.replaceState(null, "", `/chat/${ID}`);
  calls = [];
  lines = [];
  reactionSet = undefined;
  taskRead = () => Response.json({});
  items = [];
  decisions = [];
  mission = missionStore({ ...EMPTY_MISSION, fresh: [], online: true, known: true, reading: false, hold: () => {} });
  leaving = () => undefined;
  room = open();
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const path = new URL(url, "http://hub").pathname.replace("/api/v1", "");
    if (path === "/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "room", scope: "assistant", digest: "d1", rows: [{ id: ID, row: room }] }, ...(reactionSet ? [reactionSet] : [])] });
    if (path === "/decisions") return Response.json({ decisions });
    if (path === `/rooms/${ID}/lines` && !init.method) return Response.json({ lines, more: false });
    if (path === `/rooms/${ID}/tasks`) return Response.json({ tasks: [], more: false, complete: true, as_of_seq: 6 });
    if (path.startsWith(`/rooms/${ID}/tasks/`)) return taskRead(new URL(url, "http://hub"));
    if (path.endsWith("/items")) return Response.json({ items, has_more: false });
    const body = typeof init.body === "string" ? JSON.parse(init.body) as Record<string, unknown> : undefined;
    calls.push({ method: init.method ?? "GET", path, body });
    if (path === "/decisions/time/resolve") {
      decisions = decisions.map((d) => ({ ...d, state: "completed", action_id: String(body?.action_id), resolved_at: room.at }));
      return Response.json({});
    }
    if (path === "/decisions/batch-resolve") {
      const choices = new Map((body?.items as { id: string; action_id: string }[]).map((item) => [item.id, item.action_id]));
      decisions = decisions.map((d) => {
        const action_id = choices.get(d.id);
        return action_id ? { ...d, state: "completed", action_id, resolved_at: room.at } : d;
      });
      return Response.json({ results: [...choices.keys()].map((id) => ({ id, ok: true })) });
    }
    if (path === `/rooms/${ID}/leave`) {
      let refusal: Response | undefined;
      await act(async () => { refusal = leaving(); await Promise.resolve(); });
      if (refusal) return refusal;
    }
    if (path === `/rooms/${ID}/lines`) return Response.json(said(undefined, ME, String(body!.text), { id: String(body!.id), ...(typeof body?.reply_to === "string" && { reply_to: body.reply_to }), held: "five_seconds", leaves_at: "2030-01-01T12:00:05Z" }));
    return Response.json({});
  }));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  reset();
  clearEchoes();
  resetCachedDecisions();
  resetDecisionDrafts();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

async function show(rows = room, features: string[] = []) {
  room = rows;
  connect();
  Socket.last.onopen?.();
  Socket.last.push({ type: "hello", features: ["rows_v1", ...features], event_stream: "s", event_seq: 1, resumed: false,
    rows: { sets: [{ kind: "room", scope: "assistant", digest: "d1" }, ...(reactionSet ? [{ kind: "reaction", scope: "assistant", digest: reactionSet.digest }] : [])], legacy: ["session", "todo", "decision", "pairing"] } });
  await settle(200);
  await act(async () => root.render(createElement(MissionContext.Provider, { value: mission }, createElement(SharedChat, { id: ID }))));
  await settle(200);
}

describe("room attachments", () => {
  const picker = () => host.querySelector<HTMLInputElement>('input[type="file"]')!;
  const chips = () => host.querySelectorAll("[data-shared-composer] [data-unsaved] button");
  const note = new File(["hi"], "notes.txt", { type: "text/plain" });
  const picture = new File(["png"], "screen.png", { type: "image/png" });
  let upload: Upload;
  class Upload {
    upload = { onprogress: (_event: Partial<ProgressEvent>) => {} };
    onload = () => {};
    status = 200;
    responseText = "";
    open(method: string, url: string) { expect([method, url]).toEqual(["POST", "/api/v1/rooms/" + ID + "/attachments"]); }
    headers = new Headers();
    setRequestHeader(key: string, value: string) { this.headers.set(key, value); }
    getResponseHeader() { return null; }
    send(data: string) {
      calls.push({ method: "POST", path: "/attachments", body: JSON.parse(data) });
      upload = this;
    }
  }
  beforeEach(() => {
    vi.stubGlobal("XMLHttpRequest", Upload);
    vi.stubGlobal("IntersectionObserver", class {
      constructor(private callback: (entries: { isIntersecting: boolean }[]) => void) {}
      observe() { this.callback([{ isIntersecting: true }]); }
      disconnect() {}
    });
    vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL: () => "blob:pic", revokeObjectURL: vi.fn() }));
    for (const [file, text] of [[picture, "png"], [note, "hi"]] as const) {
      Object.defineProperty(file, "arrayBuffer", { configurable: true, value: async () => new TextEncoder().encode(text).buffer });
    }
  });

  it("keeps the public box text-only without the capability", async () => {
    await show(open());
    expect(host.querySelector("[data-composer-plus]")).toBeNull();
    const paste = Object.assign(new Event("paste", { bubbles: true, cancelable: true }), { clipboardData: { files: [picture] } });
    await act(async () => { box().dispatchEvent(paste); });
    expect(paste.defaultPrevented).toBe(false);
    expect(chips()).toHaveLength(0);
  });

  it("rejects an oversized batch and accepts a subsequent composer drop once", async () => {
    await show(open({ attachments: true }));
    const drop = (files: File[]) => act(async () => {
      box().dispatchEvent(Object.assign(new Event("drop", { bubbles: true, cancelable: true }), { dataTransfer: { types: ["Files"], files } }));
    });
    await drop(Array(21).fill(note));
    expect(chips()).toHaveLength(0);
    await drop([note]);
    expect(chips()).toHaveLength(1);
    await press(chips()[0]);
  });

  it("picks several files locally, removes one, isolates the private draft and uploads a file alone with progress and retry", async () => {
    await show(open({ attachments: true, session: undefined }));
    const input = picker();
    expect(input.multiple).toBe(true);
    const click = vi.spyOn(input, "click").mockImplementation(() => {});
    const add = host.querySelector("[data-composer-plus]");
    expect(add?.getAttribute("aria-label")).toBe(t("chat-composerpanel.add_files"));
    await press(add);
    expect(click).toHaveBeenCalledOnce();
    Object.defineProperty(input, "files", { value: [picture, note] });
    await act(async () => { input.dispatchEvent(new Event("change", { bubbles: true })); });
    expect(chips()).toHaveLength(2);
    expect(host.querySelector('[data-shared-composer] img[alt="screen.png"]')).toBeTruthy();
    await press(chips()[0]);
    await press(host.querySelector('[data-tab="own"]'));
    expect(chips()).toHaveLength(0);
    await press(host.querySelector('[data-tab="all"]'));
    expect(chips()).toHaveLength(1);
    expect(sent("POST", "/attachments")).toHaveLength(0);
    await send();
    const body = sent("POST", "/attachments")[0].body!;
    expect(upload.headers.get("X-Persona-Manager")).toBe("assistant");
    expect(body).toEqual({ id: expect.stringMatching(/^line_/), text: "", attachments: [{ name: "notes.txt", data: "aGk=" }] });
    expect(chips()).toHaveLength(0);
    expect(sent("POST", "/rooms/" + ID + "/lines")).toHaveLength(0);
    await act(async () => upload.upload.onprogress({ lengthComputable: true, loaded: 8, total: 16 }));
    expect(host.querySelector("[data-sending]")?.textContent).toContain("50%");
    expect(host.querySelector(".room-acts")).toBeNull();
    await act(async () => {
      upload.status = 413;
      upload.responseText = JSON.stringify({ error: "File too large" });
      upload.onload();
    });
    expect(host.querySelector("[data-failed]")?.textContent).toContain("File too large");
    expect(host.querySelector(".room-acts")).toBeNull();
    await press(button(t("rooms.try_again")));
    expect(sent("POST", "/attachments")[1].body).toEqual(body);
    await act(async () => {
      upload.responseText = JSON.stringify(said(undefined, ME, "", { id: String(body.id), held: "five_seconds", leaves_at: "2030-01-01T12:00:30Z",
        body: { attachments: [{ name: note.name, mime: note.type, size: note.size }] } }));
      upload.onload();
    });
    expect(host.querySelector("[data-sending]")).toBeNull();
    expect(host.querySelector("[data-line]")?.textContent).toContain(note.name);
    await press(host.querySelector("[data-take-back]"));
    expect(chips()).toHaveLength(1);
    expect(chips()[0].getAttribute("aria-label")).toContain(note.name);
  });

  it("recovers the original file after a lost withdrawal receipt and a history refresh", async () => {
    await show(open({ attachments: true }));
    const input = picker();
    Object.defineProperty(input, "files", { value: [note] });
    await act(async () => { input.dispatchEvent(new Event("change", { bubbles: true })); });
    await send();
    const id = String(sent("POST", "/attachments")[0].body!.id);
    await act(async () => {
      upload.responseText = JSON.stringify(said(undefined, ME, "", { id, held: "five_seconds", leaves_at: "2030-01-01T12:00:30Z",
        body: { attachments: [{ name: note.name, mime: note.type, size: note.size }] } }));
      upload.onload();
    });
    vi.mocked(fetch).mockRejectedValueOnce(new TypeError("offline"));
    await press(host.querySelector("[data-take-back]"));
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2",
      rows: [{ id: ID, row: { ...room, rev: 2 } }] });
    await settle();
    expect(host.querySelector("[data-line]")?.textContent).toContain(t("lib-outbox.delivery_unknown"));
    vi.mocked(fetch).mockResolvedValueOnce(Response.json({ code: "room_unknown" }, { status: 404 }));
    await press(host.querySelector("[data-take-back]"));
    expect(chips()).toHaveLength(1);
    expect(chips()[0].getAttribute("aria-label")).toContain(note.name);
    expect(sent("POST", "/attachments")).toHaveLength(1);
  });

  it("pastes an image and drops a file on the room while replying with human and assistant mentions", async () => {
    lines = [said(1, BOB, "Check this")];
    await show(open({ attachments: true, people: people.map((p) => ({ ...p, human_mention: "@" + p.name })) }), ["room_calls_v1"]);
    await press(host.querySelector("[data-room-reply-trigger]"));
    await type("@Bob @Kira please check");
    const paste = Object.assign(new Event("paste", { bubbles: true, cancelable: true }), { clipboardData: { items: [{ kind: "file", getAsFile: () => picture }] } });
    const drop = Object.assign(new Event("drop", { bubbles: true, cancelable: true }), { dataTransfer: { types: ["Files"], files: [note] } });
    await act(async () => {
      box().dispatchEvent(paste);
      host.querySelector("[data-room-scroll]")!.dispatchEvent(drop);
    });
    expect([paste.defaultPrevented, drop.defaultPrevented]).toEqual([true, true]);
    expect(host.querySelector("[data-room-reply-bar]")).toBeTruthy();
    expect(chips()).toHaveLength(2);
    await act(async () => {
      box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true, cancelable: true }));
    });
    const body = sent("POST", "/attachments")[0].body!;
    expect(body).toMatchObject({ text: "@Bob @Kira please check", reply_to: "line_1",
      attachments: [{ name: picture.name, data: "cG5n" }, { name: note.name, data: "aGk=" }] });
    expect(host.querySelector("[data-room-reply-bar]")).toBeNull();
    expect(storedValue("persona.roomSending")).toBeNull();
    await act(async () => {
      upload.responseText = JSON.stringify(said(undefined, ME, String(body.text), { id: String(body.id), reply_to: "line_1" }));
      upload.onload();
    });
  });

  it("renders authenticated images, downloads files by original index and quotes a file-only line", async () => {
    lines = [said(1, BOB, "", { body: { attachments: [
      { name: note.name, mime: note.type, size: note.size },
      { name: picture.name, mime: picture.type, size: picture.size },
    ] } })];
    await show(open({ attachments: true }));
    expect(host.querySelector('[data-line] img[alt="screen.png"]')?.getAttribute("src")).toBe("blob:pic");
    const path = "/rooms/" + ID + "/lines/line_1/attachments/";
    expect(sent("GET", path + "1")).toHaveLength(1);
    expect(fetch).toHaveBeenCalledWith(expect.stringContaining(path + "1?inline=1"), expect.anything());
    let downloaded: string | undefined;
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      downloaded = this.download;
    });
    const card = [...host.querySelectorAll("[data-line] button")].find((b) => b.textContent.includes(note.name));
    expect(card?.textContent).toContain("2 B");
    await press(card);
    expect(sent("GET", path + "0")).toHaveLength(1);
    expect(downloaded).toBe(note.name);
    click.mockRestore();
    await press(host.querySelector("[data-room-reply-trigger]"));
    expect(host.querySelector("[data-room-reply-bar]")?.textContent).toContain(note.name);
  });
});

describe("room permissions", () => {
  const feature = ["room_permission_mode_v1"];
  const picker = () => host.querySelector("[data-room-permission]");
  const option = (title: string) => [...document.querySelectorAll('[role="menuitemradio"]')].find((item) => item.textContent?.includes(title));

  it("changes only this room and follows the owner row after a push", async () => {
    await show(open({ default_permission_mode: "plan" }), feature);
    expect(picker()?.getAttribute("aria-label")).toContain("Friday");
    expect(picker()?.getAttribute("aria-label")).toContain("计划模式");
    expect(host.querySelector("[data-shared-composer] [data-composer-setup]")?.lastElementChild).toBe(picker());
    expect(host.querySelectorAll("[data-room-permission]")).toHaveLength(1);
    expect(picker()?.textContent).toBe("");
    await press(picker());
    expect(option(modeTitle("plan"))?.getAttribute("aria-checked")).toBe("true");
    await press(option("自动审批"));
    expect(sent("PATCH", `/rooms/${ID}`).map((c) => c.body)).toEqual([{ permission_mode: "auto" }]);
    expect(picker()?.getAttribute("aria-label")).toContain("计划模式");
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2",
      rows: [{ id: ID, row: { ...room, permission_mode: "auto" } }] });
    await settle();
    expect(picker()?.getAttribute("aria-label")).toContain("自动审批");
    await press(picker());
    await press(option(modeTitle("plan")));
    expect(sent("PATCH", `/rooms/${ID}`).at(-1)?.body).toEqual({ permission_mode: "" });
    expect(sent("POST", `/rooms/${ID}/lines`)).toHaveLength(0);
  });

  it("confirms full access for this assistant before saving", async () => {
    await initI18n("en");
    try {
      await show(open({ default_permission_mode: "default", session: undefined }), feature);
      await press(picker());
      expect(document.body.textContent).toContain("Friday’s permissions in this chat");
      expect(option(modeTitle("default"))?.getAttribute("aria-checked")).toBe("true");
      await press(option(modeTitle(BYPASS_MODE)));
      expect(document.body.textContent).toContain("even when a colleague");
      expect(sent("PATCH", `/rooms/${ID}`)).toHaveLength(0);
      await press(option("Switch to Full access"));
      expect(sent("PATCH", `/rooms/${ID}`)[0]?.body).toEqual({ permission_mode: "bypassPermissions" });
    } finally {
      await initI18n("zh-Hans");
    }
  });

  it("stays hidden when an older hub has no feature", async () => {
    await show(open({ default_permission_mode: "default" }));
    expect(picker()).toBeNull();
  });

  it("stays hidden when an older manager has no room policy", async () => {
    await show(open(), feature);
    expect(picker()).toBeNull();
  });
});

describe("a goal shared in the room", () => {
  const step = { step_id: "card_1", version: 1, public_title: "Check", state: "working", updated_seq: 3, side: ME, local_todo_id: "todo_mine" };
  const task: RoomTaskSummary = {
    room_task_id: "line_1", creator_side: ME, title: "Release", goal: "Publish", acceptance: "All checks pass",
    state: "in_progress", rev: 2, updated_seq: 5, next_actor: { side: BOB, kind: "assistant" }, next_action: "Verify the build",
    steps: [step, { ...step, side: BOB, public_title: "Review", local_todo_id: "todo_theirs", updated_seq: 4, state: "done" },
      { ...step, public_title: "Prepare", updated_seq: 5, state: "done", step_id: "card_2", local_todo_id: undefined }],
  };
  const anchor = (patch: Partial<RoomTaskSummary> = {}) => said(1, ME, "", {
    kind: "room_task", assistant: true, body: { op: "create", room_task_id: task.room_task_id }, room_task: { ...task, ...patch },
  });
  const capable = (rev = 1) => open({ tasks_ready: true, active_tasks: 2, rev });
  const advance = async (rev: number) => {
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d" + (rev - 1), digest: "d" + rev, rows: [{ id: ID, row: capable(rev) }] });
    await settle();
  };

  const openDetail = async () => {
    await act(async () => root.render(<MissionContext.Provider value={mission}>
      <SharedChat id={ID} />
      <ChatTasks room={ID} goal={task.room_task_id} />
    </MissionContext.Provider>));
    await settle();
    return host.querySelector("[data-chat-tasks] [data-goal-detail]")!;
  };

  it("opens the shared goal from one short status line and keeps the steps in its paged detail", async () => {
    lines = [anchor(), said(6, BOB, "Still here")];
    const move = (seq: number, text: string) => said(seq, ME, "", { kind: "room_task", assistant: true, body: {
      op: "handoff", room_task_id: task.room_task_id, text, to: task.next_actor, links: [{ label: "Proof", url: "https://example.org/review" }],
    } });
    taskRead = (url) => url.searchParams.get("after") === "2"
      ? Response.json({ task, as_of_seq: 6, more: false, complete: true, history: [move(5, "Second")] })
      : Response.json({ task, as_of_seq: 6, more: true, complete: false, next: 2, history: [move(2, "First")] });
    await show(capable());
    const card = host.querySelector("[data-room-task]")!;
    expect(card.querySelector(".room-acts")).toBeNull();
    expect(host.querySelector("[data-room-goals]")?.textContent).toBe(t("rooms-tasks.count", { count: 2 }));
    expect(card.textContent).toBe(task.title + stateName("working"));
    expect(card.querySelector("[data-step-title], [data-face], [data-goal-detail]")).toBeNull();
    expect(button(t("rooms-tasks.my_work"))).toBeUndefined();
    await press(card);
    expect(column().chat).toEqual({ id: ID, view: "tasks", goal: task.room_task_id });
    const detail = await openDetail();
    expect(detail.textContent).toContain(task.acceptance);
    expect(detail.textContent).toContain(t("rooms-tasks.next", { actor: "Kira" }));
    expect(detail.textContent).toContain("Verify the build");
    expect(detail.querySelectorAll("[data-step-title]")).toHaveLength(3);
    expect(detail.querySelector("a")?.href).toBe("https://example.org/review");
    await press(button(t("rooms-tasks.more"), detail));
    expect([...detail.querySelectorAll("ol li p")].map((el) => el.textContent)).toEqual(["First", "Second"]);
    taskRead = (url) => url.searchParams.get("after") === "2"
      ? Response.json({ task, as_of_seq: 7, more: false, complete: true, history: [move(5, "Second"), move(7, "Third")] })
      : Response.json({ task, as_of_seq: 7, more: true, complete: false, next: 2, history: [move(2, "First")] });
    await advance(2);
    expect([...detail.querySelectorAll("ol li p")].map((el) => el.textContent)).toEqual(["First", "Second", "Third"]);
    expect(detail.querySelectorAll(".room-private button")).toHaveLength(1);
    await press(button(t("rooms-tasks.my_work"), detail));
    expect(column().task?.id).toBe("todo_mine");
  });

  it("shows last sync only on a disrupted connection, never during healthy publication", async () => {
    lines = [anchor({ sync_status: "synced", last_synced_at: open().at })];
    taskRead = () => Response.json({ task: lines[0].room_task, as_of_seq: 6, more: false, complete: true, history: [] });
    await show(capable());
    await openDetail();
    expect(host.querySelector("[data-task-delivery]")).toBeNull();
    lines = [anchor({ sync_status: "syncing", last_synced_at: open().at })];
    await advance(2);
    expect(host.querySelector("[data-task-delivery]")).toBeNull();
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d2", digest: "d3",
      rows: [{ id: ID, row: { ...capable(3), away_since: open().at } }] });
    await settle();
    expect(host.querySelector("[data-task-delivery]")?.textContent).toContain(t("rooms-tasks.syncing"));
    expect(host.querySelector("[data-task-delivery]")?.textContent).toContain(t("rooms-tasks.last_sync", { time: clock(open().at) }));
  });

  it("keeps exchange controls out of both the card and text, including on conflicts", async () => {
    const exchange = { exchange_line_id: "line_call", exchange_repeated: true };
    lines = [anchor({ ...exchange, sync_status: "syncing", last_synced_at: open().at }),
      said(6, BOB, "Please verify", { assistant: true, exchange_repeated: true, exchange_stopped: false })];
    taskRead = () => Response.json({ task: lines[0].room_task, as_of_seq: 6, more: false, complete: true, history: [] });
    await show(capable());
    const card = host.querySelector("[data-room-task]")!;
    expect(host.querySelector("[data-exchange]")).toBeNull();
    expect(card.querySelector("button, a, [tabindex]")).toBeNull();
    expect(card.textContent).not.toContain(t("rooms-tasks.repeated"));
    const detail = await openDetail();
    await press(button(t("rooms-tasks.stop"), detail));
    expect(button(t("rooms-tasks.undo"))).toBeUndefined();
    lines = [anchor({ ...exchange, exchange_stopped: true, sync_status: "failed", delivery_error: "room_task_conflict" })];
    await advance(2);
    expect(host.querySelector("[data-room-task]")).toBe(card);
    expect(detail.textContent).toContain(t("rooms-tasks.conflict"));
    expect(detail.textContent).toContain("Verify the build");
    expect(card.textContent).toBe(task.title + stateName("working"));
    expect(card.querySelector("button, a, [tabindex]")).toBeNull();
    await press(button(t("rooms-tasks.undo"), detail));
    expect(sent("POST", "/rooms/" + ID + "/lines/line_call").map((call) => call.body)).toEqual([{ do: "stop_exchange" }, { do: "resume_exchange" }]);
  });

  it("sends the named human's public reply with its goal across the ordinary composer", async () => {
    lines = [anchor({ state: "waiting_human", next_actor: { side: ME, kind: "human" }, next_action: "Ready?" })];
    taskRead = () => Response.json({ task: lines[0].room_task, as_of_seq: 6, more: false, complete: true, history: [] });
    await show(capable());
    expect(host.querySelector("[data-room-task]")?.textContent).toContain(stateName("needs_you"));
    await press(button(t("rooms.reply_action"), await openDetail()));
    await type("Yes");
    await send();
    const message = sent("POST", "/rooms/" + ID + "/lines")[0].body;
    expect(message).toMatchObject({ room_task_id: task.room_task_id, text: "Yes" });
    expect(message).not.toHaveProperty("reply_to");
  });
});

describe("public posts from Main", () => {
  // This page comes from the Manager's room_send and GET /lines replay.
  const [owner, , peer, post] = posts.page.lines;
  const profile = { me: posts.me, people: posts.people };

  function checkAuthors() {
    const message = host.querySelector(`[data-line="${post.id}"][data-said="assistant"][data-side="ours"]`);
    expect(message?.querySelector("[data-face=persona-headphones]")).toBeTruthy();
    expect(message?.querySelector("[data-room-reply-trigger]")).toBeTruthy();
    expect(message?.textContent).toContain("Friday");
    expect(message?.textContent).toContain(t("rooms.your_assistant"));
    expect(message?.querySelector("[data-reply]")?.textContent).toContain(post.body.text);
    expect(host.querySelectorAll(`[data-line="${post.id}"]`)).toHaveLength(1);
    const person = host.querySelector(`[data-line="${owner.id}"][data-said="person"]`);
    expect(person?.querySelector("[data-person]")).toBeTruthy();
    expect(person?.textContent).toContain("Alice");
    expect(person?.textContent).toContain(t("rooms.you"));
    expect(host.querySelector(`[data-line="${peer.id}"][data-side="theirs"]`)?.textContent).toContain("Kira");
  }

  it("keeps the post visible under the assistant as the room and peer replies arrive", async () => {
    lines = posts.page.lines.slice(0, 3);
    await show(open({ ...profile, last_read_seq: peer.seq }));
    for (const [index, next] of posts.page.lines.slice(3).entries()) {
      const rev = index + 2;
      lines.push(next);
      Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d" + (rev - 1), digest: "d" + rev,
        rows: [{ id: ID, row: open({ ...profile, rev, unread: 1, last_read_seq: next.seq - 1 }) }] });
      await settle();
      expect(host.querySelector(`[data-line="${next.id}"]`)).toBeTruthy();
      checkAuthors();
    }
  });

  it.each([0, 5])("shows the same speakers on a fresh load after both replies (%i unread)", async (unread) => {
    lines = posts.page.lines;
    await show(open({ ...profile, unread, last_read_seq: posts.page.lines.at(-1)!.seq - unread }));
    checkAuthors();
  });
});

describe("direct room actions", () => {
  it("answers the original line, shows who tapped and grants another three calls", async () => {
    const prompt = { line: "line_1", at: open().at, text: "Start now?" };
    const ask = said(1, BOB, "", { kind: "ask", assistant: true, body: { question: prompt.text, people: [ME] },
      ask: { over: false, agreed: false, missing: [ME], answers: [] } });
    lines = [ask, said(2, BOB, "", { kind: "event", body: { what: "stopped" } })];
    await show(open({ prompts: [prompt], paused: "line_2" }), ["room_calls_v1"]);
    await press(button(t("rooms.yes")));
    expect(sent("POST", "/rooms/" + ID + "/lines/line_1")[0]?.body).toEqual({ do: "yes" });
    await press(button(t("rooms.continue_calls")));
    expect(sent("POST", "/rooms/" + ID + "/lines/line_2")[0]?.body).toEqual({ do: "continue" });
    lines = [{ ...ask, ask: { missing: [], answers: [{ side: ME, at: prompt.at, yes: true, person: true }], over: true, agreed: true } }];
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2", rows: [{ id: ID, row: open({ rev: 2 }) }] });
    await settle();
    expect(host.querySelector("[data-answer-room]")).toBeNull();
    expect(sent("POST", "/sessions/server/s1/messages")).toEqual([]);
  });

  it("quotes an earlier call and never echoes a public answer as private", async () => {
    lines = [said(1, ME, "@Kira time?"), said(2, BOB, "Morning."), said(3, BOB, "", {
      assistant: true, body: { text: "At noon.", answers: "line_1" },
    })];
    await show();
    expect(host.querySelector("blockquote")?.textContent).toContain("@Kira time?");
    expect(host.querySelector("[data-private]")).toBeNull();
  });

  it("says that a new call is worked on and keeps its unpublished draft out of the room", async () => {
    lines = [said(1, ME, "", { assistant: true, body: { text: "Earlier reply", answers: "previous" } })];
    items = [
      { id: "turn", seq: 1, role: "user", kind: "text", text: "New input", source: { kind: "room", turn_id: `room:${ID}:next` } },
      { id: "draft", seq: 2, role: "assistant", kind: "text", text: "Private draft" },
    ];
    await show(open({ now: [{ side: ME, doing: "writing", answers: "next" }] }));
    await act(async () => Socket.last.push({ type: "session", session: {
      ...room.session, title: "Room", cwd: "", origin: "room", assistant: true, state: "working", status: "working",
    } }));
    await settle();
    expect(atWork()).toEqual([ME]);
    expect(host.querySelector("[data-work-group], [data-private]")).toBeNull();
    expect(host.textContent).not.toContain("Private draft");
  });

  it("shows the published messages and who is at work through live room work and completion", async () => {
    const at = (minute: number) => new Date(Date.UTC(2030, 0, 1, 11, minute)).toISOString();
    lines = [
      said(1, BOB, "@Friday time?", { at: at(1) }),
      said(2, BOB, "New update.", { at: at(2) }),
    ];
    items = [
      { id: "input", seq: 1, role: "user", kind: "text", ts: at(3), text: "Room input", source: { kind: "room", turn_id: `room:${ID}:line_1` } },
      { id: "read", seq: 2, role: "assistant", kind: "tool_use", ts: at(3), tool_name: "mcp__persona__room_read", tool_use_id: "read", tool_input: {} },
    ];
    const conversation = { ...room.session, title: "Room", cwd: "", origin: "room", assistant: true };
    const order = () => [...host.querySelectorAll<HTMLElement>("[data-line], [data-work-group], [data-now]")].map(({ dataset }) => dataset.line ?? dataset.workGroup ?? dataset.now);
    await show(open({ now: [{ side: ME, doing: "checking", answers: "line_1" }] }));
    await act(async () => Socket.last.push({ type: "session", session: { ...conversation, status: "working", state: "working" } }));
    await settle();
    expect(order()).toEqual(["line_1", "line_2", ME]);
    expect(host.querySelector("[data-private]")).toBeNull();
    lines.push(said(3, BOB, "One more thing.", { at: at(4) }));
    await act(async () => Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2",
      rows: [{ id: ID, row: open({ rev: 2, now: [{ side: ME, doing: "checking" }, { side: BOB, doing: "writing" }] }) }] }));
    await settle();
    expect(order()).toEqual(["line_1", "line_2", "line_3", ME, BOB]);

    const completed: Item[] = [
      { id: "result", seq: 3, role: "user", kind: "tool_result", ts: at(4), tool_use_id: "read", text: "Room history" },
      { id: "reply", seq: 4, role: "assistant", kind: "text", ts: at(5), text: "At noon." },
    ];
    items.push(...completed);
    lines.push(said(4, ME, "", { at: at(5), assistant: true, body: { text: "At noon.", answers: "line_1" } }));
    await act(async () => {
      Socket.last.push({ type: "items", ...room.session, items: completed, from_seq: 3, to_seq: 4 });
      Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d2", digest: "d3", rows: [{ id: ID, row: open({ rev: 3 }) }] });
    });
    await settle(200);
    expect(order()).toEqual(["line_1", "line_2", "line_3", "line_4"]);
    expect(host.textContent).not.toContain("Room history");
    expect(host.querySelector("[data-private]")).toBeNull();
    expect(host.querySelector("[data-private-words]")).toBeNull();
    expect(host.querySelector("blockquote")?.textContent).toContain("@Friday time?");
  });
});

describe("an assistant at work", () => {
  const bubble = (side: string) => host.querySelector<HTMLElement>(`[data-now="${side}"]`);
  const line = (n: number) => host.querySelector(`[data-line="line_${n}"]`);
  let digest = 1;
  beforeEach(() => { digest = 1; });
  const push = (patch: Partial<RoomRow>) => act(async () => Socket.last.push({ type: "rows", kind: "room", scope: "assistant",
    base: `d${digest}`, digest: `d${++digest}`, rows: [{ id: ID, row: open(patch) }] }));

  it("stands after the messages as the next of its own, with whose it is and the mark of work", async () => {
    // Kira spoke last, but Friday at work stands between that and her
    lines = [said(1, BOB, "@Friday @Kira time?"), said(2, BOB, "", { assistant: true, body: { text: "One moment.", answers: "line_1" } })];
    await show(open({ now: [{ side: ME, doing: "checking", answers: "line_1" }, { side: BOB, doing: "thinking", answers: "line_1" }] }));
    expect(atWork()).toEqual([ME, BOB]);
    for (const [side, stands, name, whose] of [[ME, "ours", "Friday", t("rooms.your_assistant")], [BOB, "theirs", "Kira", t("sidebar.owner_assistant", { person: "Bob" })]]) {
      const one = bubble(side)!;
      // the same word for every kind of work, and nothing of what it does
      expect([one.dataset.side, one.textContent]).toEqual([stands, `${name}${whose}${stateName("working")}`]);
      expect(one.querySelector("[data-face]")).toBeTruthy();
      expect(one.querySelector<HTMLElement>("[data-spinner]")!.dataset.spinner).toBe("");
      expect(line(2)!.compareDocumentPosition(one) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
    act(() => set({ conn: "offline" })); // nothing pretends to go on out of the hub's reach
    expect(bubble(ME)!.querySelector<HTMLElement>("[data-spinner]")!.dataset.spinner).toBe("still");
  });

  // What two installations of a group read, at every change of the call (TestAReplyTakesThePlaceOfTheAssistantAtWork).
  it.each(["ours", "theirs"] as const)("replays what the Manager says of %s from the call to the reply", async (whose) => {
    const [first, ...next] = work[whose] as { row: RoomRow; lines: RoomLine[] }[];
    const shown = () => [atWork(), [...host.querySelectorAll("[data-said=assistant] [data-reply]")].map((reply) => reply.textContent)];
    lines = first.lines;
    await show({ ...first.row, id: ID });
    const seen = [shown()];
    for (const page of next) {
      lines = page.lines;
      await push({ ...page.row, id: ID });
      await settle(200);
      seen.push(shown());
    }
    const { me, now } = next[0].row;
    expect(now![0].side === me).toBe(whose === "ours");
    expect(seen).toEqual([[[], []], [[now![0].side], []], [[], ["At noon."]]]);
  });

  // What a colleague reads while files come ahead of the reply, one with each call (TestAReplyLeftForTheNextCallKeepsItsAssistantAtWork).
  it("stands after what comes ahead of its reply, until that is there", async () => {
    const [first, ...next] = behind.theirs as { row: RoomRow; lines: RoomLine[] }[];
    const [{ side }] = first.row.now!;
    const last = () => [...host.querySelectorAll("[data-line]")].at(-1)!;
    const replied = () => host.querySelector("[data-said=assistant] [data-reply]")?.textContent;
    lines = first.lines;
    await show({ ...first.row, id: ID });
    const shown = new Set([atWork().join()]);
    const observer = new MutationObserver(() => shown.add([...atWork(), replied()].filter(Boolean).join()));
    observer.observe(host, { childList: true, subtree: true });
    for (const page of next) {
      lines = page.lines;
      await push({ ...page.row, id: ID });
      await settle(200);
      expect(last().getAttribute("data-line")).toBe(page.lines.at(-1)!.id);
      if (page !== next.at(-1)) expect(last().compareDocumentPosition(bubble(side)!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
    observer.disconnect();
    expect([...shown]).toEqual([side, "At noon."]);
  });

  it("gives its place to the reply in one step, however long the reply takes to be read", async () => {
    lines = [said(1, BOB, "@Friday time?")];
    await show(open({ now: [{ side: ME, doing: "checking", answers: "line_1" }] }));
    let read!: () => void;
    const reading = new Promise<void>((resolve) => { read = resolve; }), answer = vi.mocked(fetch).getMockImplementation()!;
    vi.mocked(fetch).mockImplementation(async (...asked) => {
      if (String(asked[0]).includes("/lines")) await reading;
      return answer(...asked);
    });
    const shown = new Set<string>();
    const observer = new MutationObserver(() => shown.add([bubble(ME) && "at work", line(2) && "replied"].filter(Boolean).join()));
    observer.observe(host, { childList: true, subtree: true });
    lines.push(said(2, ME, "", { assistant: true, body: { text: "At noon.", answers: "line_1" } }));
    await push({ rev: 2 });
    await settle(1000);
    expect([atWork(), line(2)]).toEqual([[ME], null]);
    read();
    await settle();
    observer.disconnect();
    expect([atWork(), line(2)?.textContent]).toEqual([[], expect.stringContaining("At noon.")]);
    expect([...shown].filter((state) => state !== "at work")).toEqual(["replied"]);
  });

  it("goes on under what it says on the way, and folds when it ends without another word", async () => {
    const now = [{ side: ME, doing: "checking", answers: "line_1" }];
    lines = [said(1, BOB, "@Friday time?")];
    await show(open({ now }));
    lines.push(said(2, ME, "", { assistant: true, body: { text: "One moment.", answers: "line_1" } }));
    await push({ rev: 2, now });
    await settle();
    const one = bubble(ME)!;
    expect(line(2)!.compareDocumentPosition(one) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(one.textContent).toBe(`Friday${stateName("working")}`); // whose it is, the message over it says
    await push({ rev: 2 });
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    expect(one.isConnected && one.closest<HTMLElement>("[style*=grid-template-rows]")!.style.gridTemplateRows).toBe("0fr"); // folding
    await settle(200);
    expect(atWork()).toEqual([]);
  });

  it("is not there while the assistant waits for its owner's answer", async () => {
    lines = [said(1, BOB, "@Friday time?")];
    await show(open({ now: [{ side: ME, doing: "asking", answers: "line_1" }] }));
    expect(atWork()).toEqual([]);
  });
});

describe("the message box", () => {
  it("writes to everybody under the line's own id, keeps names in the room, and brings words over only when asked", async () => {
    await show(open(), ["room_calls_v1"]);
    expect(host.querySelector('[data-tab="all"]')?.textContent).toBe("房间");
    expect([side(), box().placeholder]).toEqual(["all", "发到房间… @ 可以叫助手"]);
    await type("See you then");
    await send();
    const [post] = sent("POST", `/rooms/${ID}/lines`);
    expect(post.body).toMatchObject({ text: "See you then", id: expect.stringMatching(/^line_[0-9a-f]{24}$/) });
    await type("Friday, hold the release");
    expect([side(), box().value]).toEqual(["all", "Friday, hold the release"]);
    await press(host.querySelector('[data-tab="own"]'));
    expect([side(), box().value]).toEqual(["own", ""]);
    expect(host.querySelector("[data-left]")!.textContent).toContain("Friday, hold the release");
    await press(button(t("rooms.bring")));
    expect(box().value).toBe("Friday, hold the release");
    expect(sent("POST", `/rooms/${ID}/lines`)).toHaveLength(1);
  });

  it("picks a visible address without changing the audience", async () => {
    await show(open({ away_since: "2030-01-01T10:00:00Z" }), ["room_calls_v1"]);
    await act(async () => box().focus());
    await type("@");
    const rows = [...document.querySelectorAll("[data-room-address]")];
    expect(rows.map((row) => row.getAttribute("data-room-address"))).toEqual([ME, BOB]);
    expect(rows[1].textContent).toContain("离线");
    await enter();
    await settle();
    expect([side(), box().value]).toEqual(["all", "@Friday "]);
    expect(host.querySelector("[data-composer-mirror] .composer-mention")?.textContent).toBe("@Friday");
    await press(host.querySelector('[data-tab="own"]'));
    await type("Bob, are you there?");
    expect(side()).toBe("own");
    await send();
    expect(sent("POST", "/sessions/server/s1/messages")[0].body).toMatchObject({ text: "Bob, are you there?" });
    expect(sent("POST", `/rooms/${ID}/lines`)).toEqual([]);
  });

  it.each(["typing", "IME"])("keeps a picked CJK address closed during subsequent %s", async (method) => {
    await show(open({ people: [{ ...people[0], assistant: "星河" }, { ...people[1], assistant: "小雨" }] }), ["room_calls_v1"]);
    const picker = () => host.querySelector('[data-composer-panel="at"]');
    const highlights = () => [...host.querySelectorAll("[data-composer-mirror] .composer-mention")].map((row) => row.textContent);
    const compose = (event: string, data = "") => act(() => {
      box().dispatchEvent(new CompositionEvent(event, { bubbles: true, data }));
    });
    await act(async () => box().focus());
    await type("@");
    await press(picker()?.querySelector('[data-room-address="side_a"]'));
    expect(box().value).toBe("@星河 ");
    expect(highlights()).toEqual(["@星河"]);
    expect(picker()).toBeNull();
    await type("@星河  ");
    expect(picker()).toBeNull();

    if (method === "IME") compose("compositionstart");
    await type("@星河 你好你好");
    if (method === "IME") {
      expect(picker()).toBeNull();
      compose("compositionend", "你好你好");
      await settle();
    }
    expect(picker()).toBeNull();
    await type("@星河 你好你好，");
    expect(picker()).toBeNull();

    await type("@星河 你好你好， @");
    expect(picker()?.querySelectorAll("[data-room-address]")).toHaveLength(2);
    await type("@星河 你好你好， @小");
    await press(picker()?.querySelector('[data-room-address="side_b"]'));
    expect(box().value).toBe("@星河 你好你好， @小雨 ");
    await type(box().value + "你好");
    expect(highlights()).toEqual(["@星河", "@小雨"]);
    expect(picker()).toBeNull();
  });

  it("completes an address with spaces and lets an edited address be picked again", async () => {
    await show(open({ people: [{ ...people[0], assistant: "Kira" }, { ...people[1], assistant: "Kira Moon" }] }), ["room_calls_v1"]);
    const picker = () => host.querySelector('[data-composer-panel="at"]');
    await act(async () => box().focus());

    await type("Mail me@example.com");
    expect(picker()).toBeNull();
    await type("Mail me@example.com @Kira M");
    await press(picker()?.querySelector('[data-room-address="side_b"]'));
    expect(box().value).toBe("Mail me@example.com @Kira Moon ");
    await type(box().value + "hello!");
    expect(host.querySelector("[data-composer-mirror] .composer-mention")?.textContent).toBe("@Kira Moon");
    expect(picker()).toBeNull();

    // Delete part of the address, leaving the following words in place.
    await type("Mail me@example.com @Kira Moo hello!", "Mail me@example.com @Kira Moo".length);
    await press(picker()?.querySelector('[data-room-address="side_b"]'));
    expect(box().value).toBe("Mail me@example.com @Kira Moon hello!");
    expect(picker()).toBeNull();
  });

  it("keeps a picked short address closed when the following word matches a longer address", async () => {
    await show(open({ people: [{ ...people[0], assistant: "Kira" }, { ...people[1], assistant: "Kira Moon" }] }), ["room_calls_v1"]);
    const picker = () => host.querySelector('[data-composer-panel="at"]');
    await act(async () => box().focus());
    await type("@Kira");
    await press(picker()?.querySelector('[data-room-address="side_a"]'));
    await type(box().value + "M");
    expect(picker()).toBeNull();
  });

  it.each(["Kiran", "Kira-Moon", "Kira.Moon"])("offers %s after editing past the end of an address", async (name) => {
    await show(open({ people: [{ ...people[0], assistant: "Kira" }, { ...people[1], assistant: name }] }), ["room_calls_v1"]);
    const picker = () => host.querySelector('[data-composer-panel="at"]');
    await act(async () => box().focus());
    await type("@Kira");
    await press(picker()?.querySelector('[data-room-address="side_a"]'));

    const backspace = new KeyboardEvent("keydown", { key: "Backspace", bubbles: true, cancelable: true });
    act(() => { box().dispatchEvent(backspace); });
    expect(backspace.defaultPrevented).toBe(false);
    await type("@Kira");
    await type("@" + name.slice(0, 6));
    await press(picker()?.querySelector('[data-room-address="side_b"]'));
    expect(box().value).toBe("@" + name + " ");
    expect(picker()).toBeNull();
  });

  it("keeps a qualified address with an internal @ closed and sends only the draft text", async () => {
    await show(open({ people: [{ ...people[0], assistant: "Blue" }, { ...people[1], assistant: "Blue", name: "Bob @Studio" }] }), ["room_calls_v1"]);
    const picker = () => host.querySelector('[data-composer-panel="at"]');
    await act(async () => box().focus());
    await type("@");
    await press(picker()?.querySelector('[data-room-address="side_b"]'));
    expect(box().value).toBe("@Blue (Bob @Studio) ");
    await type(box().value + "hello");
    expect(picker()).toBeNull();
    expect(storedDraft(sharedDraft(ID))).toBe("@Blue (Bob @Studio) hello");

    await press(host.querySelector('[data-tab="own"]'));
    expect(host.querySelector("[data-left]")?.textContent).toContain("@Blue (Bob @Studio) hello");
    await press(host.querySelector('[data-tab="all"]'));
    await act(async () => box().focus());
    const text = "@Blue (Bob @Studio) hello again";
    await type(text);
    expect(picker()).toBeNull();
    await send();
    expect(sent("POST", `/rooms/${ID}/lines`)[0].body).toMatchObject({ text });
  });

  it("addresses a namesake person without calling an assistant", async () => {
    const namesake = { side: "side_c", name: "Kira", assistant: "Otto", hue: "teal" };
    await show(open({ name: "Group", people: [...people, namesake] }), ["room_calls_v1"]);
    await act(async () => box().focus());
    await type("@");
    await press(document.querySelector('[data-room-address="person-side_c"]'));
    expect(box().value).toBe("@ Kira ");
    await type("@");
    await press(document.querySelector('[data-room-address="side_b"]'));
    expect(box().value).toBe("@Kira ");
  });

  it("offers real human members alongside assistants in a two-person room, dismisses cleanly without empty-state flicker, and supports multiple mentions", async () => {
    const withMentions = [
      { side: ME, name: "Alice", assistant: "Friday", hue: "orange", human_mention: "@Alice" },
      { side: BOB, name: "林小满", assistant: "Kira", hue: "teal", team: "Billing", human_mention: "@林小满" },
    ];
    await show(open({ people: withMentions }), ["room_calls_v1"]);
    const picker = () => host.querySelector('[data-composer-panel="at"]');
    await act(async () => box().focus());
    await type("@");
    const rows = [...document.querySelectorAll<HTMLElement>("[data-room-address]")];
    expect(rows.map((r) => [r.dataset.roomAddress, r.dataset.addressKind])).toEqual([
      [ME, "assistant"],
      [BOB, "assistant"],
      ["person-" + BOB, "person"],
    ]);
    expect(rows[2].textContent).toContain("林小满");
    expect(rows[2].textContent).toContain("Billing");
    expect(picker()?.querySelector('[data-room-address="person-' + ME + '"]')).toBeNull();

    // Substring CJK search matches real human first and selecting dismisses popup cleanly.
    await type("@小满");
    expect([...document.querySelectorAll<HTMLElement>("[data-room-address]")][0]?.dataset.roomAddress).toBe("person-" + BOB);
    await press(document.querySelector('[data-room-address="person-' + BOB + '"]'));
    expect(box().value).toBe("@林小满 ");
    expect(picker()).toBeNull();

    // Continuing to type never flashes an empty "No matching items" popup.
    await type("@林小满 麻烦看一下，顺便叫 @");
    expect(picker()?.querySelectorAll("[data-room-address]")).toHaveLength(3);
    await type("@林小满 麻烦看一下，顺便叫 @Ki");
    await press(document.querySelector('[data-room-address="' + BOB + '"]'));
    expect(box().value).toBe("@林小满 麻烦看一下，顺便叫 @Kira ");
    expect(picker()).toBeNull();
    await type(box().value + "一起确认");
    expect(picker()).toBeNull();
    expect([...host.querySelectorAll("[data-composer-mirror] .composer-mention")].map((el) => el.textContent)).toEqual(["@林小满", "@Kira"]);

    // Manual @Human typing (with spaces OR spaceless CJK/punctuation) never sticks open an empty popup.
    await type("@Alice check this please");
    expect(picker()).toBeNull();
    await type("@林小满，请看一下这个问题");
    expect(picker()).toBeNull();
    await type("@Alice,");
    expect(picker()).toBeNull();
    // Searching the owner's name cannot bring their own human address back.
    await type("@Alice");
    expect(document.querySelector('[data-room-address="person-' + ME + '"]')).toBeNull();
    await type("@Ki");
    expect(picker()?.querySelector('[data-room-address="' + BOB + '"]')).not.toBeNull();
  });

  it("highlights human and assistant @-mentions in rendered room messages without touching code", async () => {
    const withMentions = [
      { side: ME, name: "Alice", assistant: "Friday", hue: "orange", human_mention: "@Alice" },
      { side: BOB, name: "林小满", assistant: "Kira", hue: "teal", human_mention: "@林小满" },
    ];
    lines = [
      said(1, BOB, "@Alice and @Friday check `@Alice` please", { human_mentions: [ME] }),
      said(2, ME, "@林小满 noted, asking @Kira now", { human_mentions: [BOB] }),
    ];
    await show(open({ people: withMentions }), ["room_calls_v1"]);
    const firstMentions = [...host.querySelectorAll<HTMLElement>('[data-line="line_1"] .room-mention')];
    expect(firstMentions.map((el) => [el.textContent, el.dataset.roomMention, el.dataset.mentionMe])).toEqual([
      ["@Alice", "person", "true"],
      ["@Friday", "assistant", undefined],
    ]);
    expect(host.querySelector('[data-line="line_1"] code')?.textContent).toBe("@Alice");
    const secondMentions = [...host.querySelectorAll<HTMLElement>('[data-line="line_2"] .room-mention')];
    expect(secondMentions.map((el) => [el.textContent, el.dataset.roomMention, el.dataset.mentionMe])).toEqual([
      ["@林小满", "person", undefined],
      ["@Kira", "assistant", undefined],
    ]);
  });

  it("attaches, cancels (X and Escape), submits reply_to, renders quoted-reply header, and smoothly scrolls/highlights original message", async () => {
    const scrolled = vi.fn();
    Element.prototype.scrollIntoView = scrolled;
    const withMentions = [
      { side: ME, name: "Alice", assistant: "Friday", hue: "orange", human_mention: "@Alice" },
      { side: BOB, name: "Bob", assistant: "Kira", hue: "teal", human_mention: "@Bob" },
    ];
    lines = [
      said(1, BOB, "Can we **ship** at 22:00 tonight?"),
      said(2, ME, "Checking now.", { id: "line_held", seq: undefined, held: "five_seconds", leaves_at: "2030-01-01T12:00:05Z" }),
    ];
    await show(open({ people: withMentions }), ["room_calls_v1"]);

    // Held/unnumbered messages have no Reply trigger; numbered public messages do.
    expect(host.querySelector('[data-room-reply-trigger="line_held"]')).toBeNull();
    const trigger = host.querySelector<HTMLButtonElement>('[data-room-reply-trigger="line_1"]')!;
    expect(trigger).toBeTruthy();

    // Even when starting on the private tab, clicking Reply switches back to Room, shows strip, and focuses composer.
    await press(host.querySelector('[data-tab="own"]'));
    expect(side()).toBe("own");
    await press(trigger);
    expect(side()).toBe("all");
    const bar = () => host.querySelector<HTMLElement>('[data-room-reply-bar="line_1"]');
    expect(bar()?.textContent).toContain("Bob");
    expect(bar()?.textContent).toContain("Can we ship at 22:00 tonight?");
    expect(document.activeElement).toBe(box());

    // Escape closes an open @-mention popup first, then a second Escape cancels the reply strip.
    await type("@");
    expect(host.querySelector('[data-composer-panel="at"]')).not.toBeNull();
    await act(async () => { box().dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })); });
    await settle();
    expect(host.querySelector('[data-composer-panel="at"]')).toBeNull();
    expect(bar()).not.toBeNull();
    await act(async () => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })); });
    await settle();
    expect(bar()).toBeNull();

    // Re-attach, cancel via X button, then re-attach and submit.
    await press(trigger);
    expect(bar()).not.toBeNull();
    await press(host.querySelector("[data-room-reply-cancel]"));
    expect(bar()).toBeNull();

    await press(trigger);
    await type("Yes, 22:00 works.");
    await send();
    expect(bar()).toBeNull();
    const [post] = sent("POST", `/rooms/${ID}/lines`);
    expect(post.body).toMatchObject({ text: "Yes, 22:00 works.", reply_to: "line_1" });

    // Rendered quoted-reply header appears on the sent reply and clicking it scrolls + briefly highlights original.
    const quoteBtn = host.querySelector<HTMLButtonElement>('[data-reply-quote="line_1"] button')!;
    expect(quoteBtn.textContent).toContain("Bob");
    expect(quoteBtn.textContent).toContain("Can we ship at 22:00 tonight?");
    await press(quoteBtn);
    expect(scrolled).toHaveBeenCalledWith({ block: "center", behavior: "smooth" });
    const targetBubble = host.querySelector<HTMLElement>('[data-line="line_1"] .room-prose')!;
    expect(targetBubble.hasAttribute("data-search-hit")).toBe(true);
    await settle(3000);
    expect(targetBubble.hasAttribute("data-search-hit")).toBe(false);
  });

  it("re-expands a folded quoted message even after collapsing it again, and stops cleanly on an older-page fetch failure", async () => {
    const scrolled = vi.fn();
    Element.prototype.scrollIntoView = scrolled;
    const at = (m: number) => `2030-01-01T11:0${m}:00Z`;
    lines = [
      said(1, BOB, "First assistant note", { assistant: true, at: at(1) }),
      said(2, ME, "", { assistant: true, at: at(2), body: { text: "Second assistant note", answers: "line_1" } }),
      said(3, BOB, "Third assistant note", { assistant: true, at: at(3) }),
      said(4, ME, "", { assistant: true, at: at(4), body: { text: "Fourth assistant note", answers: "line_3" } }),
      said(5, ME, "Referring back to the first note", { at: at(5), reply_to: "line_1" }),
    ];
    await show(open(), ["room_calls_v1"]);
    const foldToggle = () => host.querySelector<HTMLButtonElement>("[data-fold] > button")!;
    expect(foldToggle().getAttribute("aria-expanded")).toBe("false");

    // First jump expands the fold and highlights line_1.
    await press(host.querySelector('[data-reply-quote="line_1"] button'));
    expect(foldToggle().getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector("[data-fold] .room-acts")).toBeNull();
    expect(host.querySelector('[data-line="line_1"]')?.hasAttribute("data-search-hit")).toBe(true);

    // Collapsing the fold and clicking the same quote again re-expands and highlights line_1.
    await press(foldToggle());
    expect(foldToggle().getAttribute("aria-expanded")).toBe("false");
    await press(host.querySelector('[data-reply-quote="line_1"] button'));
    expect(foldToggle().getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector('[data-line="line_1"]')?.hasAttribute("data-search-hit")).toBe(true);
    expect(scrolled).toHaveBeenCalledTimes(2);
  });

  it("waits for the assistant's conversation on its tab, and is gone from a chat that ended", async () => {
    await show(open({ session: undefined }));
    await press(host.querySelector('[data-tab="own"]'));
    expect([box().disabled, box().placeholder]).toEqual([true, "Friday 马上就来…"]);
    await act(async () => root.unmount());
    root = createRoot(host);
    reset();
    await show(open({ state: "closed", closed_by: "them" }));
    expect(host.querySelector("[data-shared-composer]")).toBeNull();
  });

  it("is removed from a chat that ended, after asking, and only then left for Main", async () => {
    await show(open({ state: "closed", closed_by: "them" }));
    const confirm = () => document.querySelector<HTMLElement>('[data-testid="chat-leave-confirm"]');
    await press(button(t("rooms.remove_chat")));
    await press(button(t("common.cancel"), document));
    expect([confirm(), sent("POST", `/rooms/${ID}/leave`), location.pathname]).toEqual([null, [], `/chat/${ID}`]);
    await press(button(t("rooms.remove_chat")));
    leaving = () => Response.json({ error: "not now" }, { status: 503 });
    await press(confirm());
    expect([confirm() !== null, location.pathname]).toEqual([true, `/chat/${ID}`]);
    // the hub drops the chat's row before it answers: the page still leaves for Main
    leaving = () => {
      Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2", rows: [], gone: [ID] });
      return undefined;
    };
    await press(confirm());
    expect(sent("POST", `/rooms/${ID}/leave`)).toHaveLength(2);
    expect([host.querySelector("[data-ended]"), location.pathname]).toEqual([null, "/"]);
  });
});

describe("a line of ours", () => {
  it("can be taken back in its five seconds, its words returning to the box", async () => {
    lines = [said(1, BOB, "Ready?"), said(undefined, ME, "Nearly", { id: "line_mine", held: "five_seconds", leaves_at: "2030-01-01T12:00:05Z" })];
    await show();
    await press(host.querySelector('[data-line="line_mine"]')!.querySelector("[data-take-back]") ?? host.querySelector("[data-take-back]"));
    expect(sent("POST", `/rooms/${ID}/lines/line_mine`).map((call) => call.body)).toEqual([{ do: "take_back" }]);
    expect(box().value).toBe("Nearly");
  });

  it("stops counting down once the hold expires without claiming delivery", async () => {
    lines = [said(undefined, ME, "Nearly", { id: "line_mine", held: "five_seconds", leaves_at: "2030-01-01T12:00:05Z" })];
    await show();
    expect(host.querySelector("[data-leaves]")).toBeTruthy();
    await settle(5_000);
    expect(host.querySelector("[data-leaves]")).toBeNull();
    expect(host.querySelector("[data-sending]")?.textContent).toBe(t("rooms.sending"));
  });

  it("that the assistant kept asks its one question; one with a secret never leaves", async () => {
    lines = [
      said(undefined, ME, "remind me at 22:15", { id: "line_a", held: "for_assistant" }),
      said(undefined, ME, "my salary is low", { id: "line_b", held: "private" }),
      said(undefined, ME, "the password is x", { id: "line_c", held: "secret" }),
    ];
    await show();
    const kept = (id: string) => host.querySelector<HTMLElement>(`[data-line="${id}"][data-kept]`)!;
    expect([...kept("line_c").querySelectorAll("button")].map((one) => one.textContent)).toEqual([t("rooms.take_back_line")]);
    await press(button(t("rooms.send_anyway"), kept("line_b")));
    expect(sent("POST", `/rooms/${ID}/lines/line_b`)[0].body).toEqual({ do: "send" });
    await press(button(t("rooms.yes_for_you"), kept("line_a")));
    expect(sent("POST", `/rooms/${ID}/lines/line_a`)[0].body).toEqual({ do: "take_back" });
    expect(sent("POST", "/sessions/server/s1/messages")[0].body).toMatchObject({ text: "remind me at 22:15" });
  });
});

describe("what stands beside the chat", () => {
  it("opens with the title and with whom it is shared", async () => {
    await show();
    await press(host.querySelector("[data-audience]"));
    expect(column().chat).toEqual({ id: ID, view: "tasks" });
  });
});

describe("what the owner has read", () => {
  it.each([false, true])("opens a room unread boundary only for arrivals while scrolled away (%s)", async (away) => {
    lines = [said(1, BOB, "Already read")];
    await show(open({ last_read_seq: 1 }));
    const scroll = host.querySelector<HTMLElement>("[data-room-scroll]")!;
    if (away) {
      Object.defineProperties(scroll, { scrollHeight: { value: 900 }, clientHeight: { value: 400 } });
      scroll.scrollTop = 100;
      await act(async () => scroll.dispatchEvent(new Event("scroll")));
    }
    lines.push(said(2, BOB, "New reply"));
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2",
      rows: [{ id: ID, row: { ...room, rev: 2, unread: 1 } }] });
    await settle();
    expect(Boolean(host.querySelector("[data-unread-divider]"))).toBe(away);
    expect(sent("PATCH", `/rooms/${ID}`).map((call) => call.body)).toEqual(away ? [] : [{ seen: 2 }]);
  });

  it("keeps a room's unread boundary above the viewport until the reader jumps and returns", async () => {
    let top = -90;
    const rect = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      return new DOMRect(0, this.hasAttribute("data-unread-divider") ? top : 0, 360, this.hasAttribute("data-room-scroll") ? 400 : 20);
    });
    const jump = vi.fn();
    const original = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = jump;
    try {
      lines = [said(1, BOB, "Already read"), said(2, ME, "Mine"), said(3, ME, "First", { assistant: true }), said(4, BOB, "Second")];
      await show(open({ unread: 2, last_read_seq: 1 }));
      expect(sent("PATCH", `/rooms/${ID}`)).toEqual([]);
      const divider = host.querySelector("[data-unread-divider]")!;
      expect(divider.nextElementSibling?.getAttribute("data-line")).toBe("line_3");
      await press(host.querySelector("[data-unread-jump]"));
      expect(jump).toHaveBeenCalledOnce();
      const scroll = host.querySelector("[data-room-scroll]")!;
      Object.defineProperties(scroll, { scrollHeight: { value: 900 }, clientHeight: { value: 400 } });
      top = 20;
      await act(async () => { scroll.dispatchEvent(new Event("scroll")); });
      expect(host.querySelector("[data-unread-jump]")).toBeNull();
      expect(sent("PATCH", `/rooms/${ID}`)).toEqual([]);
      top = -90;
      scroll.scrollTop = 500;
      await act(async () => { scroll.dispatchEvent(new Event("scroll")); });
      expect(sent("PATCH", `/rooms/${ID}`).map((c) => c.body)).toEqual([{ seen: 4 }]);
    } finally {
      rect.mockRestore();
      HTMLElement.prototype.scrollIntoView = original;
    }
  });

  it("acknowledges the tail only after the phone uncovers the mounted chat", async () => {
    host.setAttribute("inert", "");
    lines = [said(24, BOB, "First")];
    await show(open({ unread: 1 }));
    lines.push(said(25, BOB, "Second"));
    Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2",
      rows: [{ id: ID, row: { ...room, rev: 2, unread: 2 } }] });
    await settle();
    expect(host.querySelector('[data-line="line_25"]')).toBeTruthy();
    expect(sent("PATCH", `/rooms/${ID}`)).toEqual([]);
    host.removeAttribute("inert");
    await act(async () => root.render(createElement(MissionContext.Provider, { value: mission }, createElement(SharedChat, { id: ID }))));
    expect(sent("PATCH", `/rooms/${ID}`).map((call) => call.body)).toEqual([{ seen: 25 }]);
  });

  it("counts the owner's assistant as a sender and skips the owner's own message", async () => {
    lines = [said(4, ME, "Report", { assistant: true }), said(5, ME, "Thanks")];
    await show(open({ unread: 1 }));
    expect(sent("PATCH", `/rooms/${ID}`).map((call) => call.body)).toEqual([{ seen: 4 }]);
  });

  it("is told the newest line of the others once it is on screen", async () => {
    lines = [said(3, BOB, "one"), said(4, ME, "mine"), said(5, BOB, "two")];
    await show(open({ unread: 2 }));
    expect(sent("PATCH", `/rooms/${ID}`).map((call) => call.body)).toEqual([{ seen: 5 }]);
  });
});

describe("the private side of a shared chat", () => {
  it("never displays public-turn tool receipts or thinking, including on replay", async () => {
    const at = (s: number) => new Date(Date.UTC(2030, 0, 1, 11, 0, s)).toISOString();
    items = [
      { id: "prompt", seq: 1, role: "user", kind: "text", ts: at(1), text: "Room input", source: { kind: "room", turn_id: ID } },
      { id: "summary", seq: 2, role: "assistant", kind: "thinking", ts: at(2), text: "Private thought" },
      { id: "send", seq: 3, role: "assistant", kind: "tool_use", ts: at(3), tool_name: "mcp__persona__agent_send", tool_use_id: "notice", tool_input: { session_id: "main", text: "Secret preview" } },
      { id: "sent", seq: 4, role: "user", kind: "tool_result", ts: at(10), tool_use_id: "notice",
        work_receipt: { v: 1, tool: "agent_send", machine_id: "server", session_id: "main", input_id: "notice", delivery: "delivered" } },
    ];
    lines = [said(1, BOB, "Can you check?", { at: at(0) }), said(2, ME, "All set.", { at: at(11), assistant: true })];
    await show();
    const clean = () => {
      expect(host.querySelector("[data-work-group], [data-activity], [data-thinking], [data-work-detail], [data-private]")).toBeNull();
      expect(host.innerHTML).not.toMatch(/Private thought|Secret preview|agent_send|Room input/);
      expect(host.querySelector('[data-line="line_2"]')?.textContent).toContain("All set.");
    };
    clean();
    await act(async () => root.render(null));
    await act(async () => root.render(createElement(MissionContext.Provider, { value: mission }, createElement(SharedChat, { id: ID }))));
    await settle();
    clean();
  });

  it("keeps only the owner's private exchange across historical and live room notices", async () => {
    const notice = (name: string) => injections.cases.find((sample) => sample.name === name)!;
    const item = (seq: number, role: Item["role"], text: string, extra: Partial<Item> = {}): Item => ({
      id: `i${seq}`, seq, role, kind: "text", ts: `2030-01-01T11:0${seq}:00Z`, text, ...extra,
    });
    const legacy = notice("room_task_end");
    items = [
      item(1, "user", legacy.input.text, { ...legacy.input, facets: { input: { via: "typed" } } }),
      item(2, "assistant", "Noted and closed."),
      item(3, "user", notice("room_task_cancelled").input.text, { facets: { input: { via: "typed" } } }),
      item(4, "assistant", "Cancellation noted."),
      item(5, "user", "Check my draft in private.", { client_msg_id: "private" }),
      item(6, "assistant", "Your draft is ready."),
    ];
    lines = [said(1, ME, "", { kind: "task", assistant: true, body: { card: "check", title: "Export", state: "done" } })];
    await show();
    const check = () => {
      expect([...host.querySelectorAll("[data-private-words]")].map((row) =>
        [row.getAttribute("data-private-words"), row.querySelector(".prose-j")?.textContent])).toEqual([
        ["owner", "Check my draft in private."], ["assistant", "Your draft is ready."],
      ]);
      expect(host.querySelector('[data-task-card="done"]')?.textContent).toContain("Export");
    };
    check();
    const live = [
      item(7, "user", legacy.input.text, { injected: legacy.expected as Item["injected"] }),
      item(8, "assistant", "Acknowledged."),
    ];
    await act(async () => Socket.last.push({ type: "items", ...room.session, items: live, from_seq: 7, to_seq: 8 }));
    await settle();
    check();
  });

  it.each([["en", "Only you see this"], ["zh-Hans", "只有你看得到"]] as const)(
    "keeps approvals and private messages together and says that they are worked on, without the work, in %s",
    async (language, heading) => {
      await initI18n(language);
      try {
        const at = (minute: number) => new Date(Date.UTC(2030, 0, 1, 11, minute)).toISOString();
        items = [
          { id: "prompt", seq: 1, role: "user", kind: "text", ts: at(1), text: "Can we ship today?" },
          { id: "search", seq: 2, role: "assistant", kind: "tool_use", ts: at(2), tool_name: "mcp__persona__knowledge_search", tool_use_id: "search", tool_input: { query: "release window" } },
        ];
        lines = [
          said(1, BOB, "The window is open.", { at: at(0) }),
          said(2, BOB, "A shared update.", { at: at(8) }),
        ];
        const conversation = { machine_id: "server", session_id: "s1", title: "Room", cwd: "", origin: "room", assistant: true };
        await show();
        await act(async () => Socket.last.push({ type: "session", session: { ...conversation, status: "working", state: "working" } }));
        await settle();
        const frames = () => [...host.querySelectorAll("[data-private]")];
        // the working mark stays in the same private frame as the question it answers, even when a public line follows
        const works = () => [...host.querySelectorAll("[data-private] [data-spinner]")].map((mark) => mark.closest("[data-private-words]")?.textContent);
        expect([frames().length, works(), atWork()]).toEqual([1, [`Friday${stateName("working")}`], []]);
        // once the room has the assistant everybody sees it, and it is not said twice
        const push = (base: string, digest: string, patch: Partial<RoomRow>) => act(async () => Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base, digest, rows: [{ id: ID, row: open(patch) }] }));
        await push("d1", "d2", { now: [{ side: ME, doing: "checking" }] });
        await settle();
        expect([frames().length, works(), atWork()]).toEqual([1, [], [ME]]);
        await push("d2", "d3", {});
        await settle(200);
        expect([frames().length, works(), atWork()]).toEqual([1, [`Friday${stateName("working")}`], []]);
        const [frame] = frames();
        expect(frame.textContent).toContain(heading);
        expect(frame.querySelector('[data-private-words="owner"]')?.textContent).toContain("Can we ship today?");
        expect(host.querySelector("[data-work-group], [data-trace], [data-thinking]")).toBeNull();
        expect(host.querySelector('[data-line="line_2"]')?.closest("[data-private]")).toBeNull();
        const interaction: Interaction = { id: "check", ...conversation, kind: "permission", created_at: at(3), tool_name: "Bash", tool_input: { command: "ls" } };
        await act(async () => {
          mission.publish({ ...mission.read(), needs: [{
            key: "interaction:check@1", at: Date.parse(at(3)), chat: ID, ask: "List files?", from: "Room",
            action: { kind: "interaction", id: "check", revision: "1", interaction },
          }] });
        });
        await settle();
        expect(frame.querySelector("[data-open-need]")?.textContent).toContain("ls");
        expect(host.querySelector("[data-chat-dock] [data-open-need]")).toBeNull();

        const completed: Item[] = [
          { id: "result", seq: 3, role: "user", kind: "tool_result", ts: at(4), tool_use_id: "search", text: "One page" },
          { id: "reply", seq: 4, role: "assistant", kind: "text", ts: at(5), text: "Yes, this evening." },
          { id: "next", seq: 5, role: "user", kind: "text", ts: at(6), text: "Let me know when." },
          { id: "next-reply", seq: 6, role: "assistant", kind: "text", ts: at(7), text: "At nine." },
          { id: "notice", seq: 7, role: "assistant", kind: "text", ts: at(9), text: "I will be here." },
          { id: "after", seq: 8, role: "user", kind: "text", ts: at(10), text: "Anything else?" },
          { id: "after-reply", seq: 9, role: "assistant", kind: "text", ts: at(11), text: "All clear." },
        ];
        items.push(...completed);
        await act(async () => {
          mission.publish({ ...mission.read(), needs: [] });
          endInteraction("check", { ix: interaction, resolution: { allow: true } });
          Socket.last.push({ type: "items", machine_id: "server", session_id: "s1", items: completed, from_seq: 3, to_seq: 9 });
          Socket.last.push({ type: "session", session: { ...conversation, status: "done", state: "idle" } });
        });
        await settle();
        expect(frames()).toHaveLength(2);
        expect(frames()[0]).toBe(frame);
        expect(host.querySelector("[data-work-group], [data-trace], [data-private] [data-spinner]")).toBeNull();
        expect(frame.textContent).not.toContain("One page");
        expect(frame.querySelector('[data-answered="check"]')).not.toBeNull();
        expect(frame.querySelector("[data-open-need]")).toBeNull();
        expect([...frame.querySelectorAll("[data-private-words]")].map((row) => row.querySelector(".prose-j")?.textContent)).toEqual([
          "Can we ship today?", "Yes, this evening.", "Let me know when.", "At nine.", "I will be here.",
        ]);
        expect([...frame.querySelectorAll("time[datetime]")].map((stamp) => stamp.getAttribute("datetime"))).toEqual([at(1), at(5), at(6), at(7), at(9)]);
        const shared = host.querySelector('[data-line="line_2"]')!;
        expect(frame.nextElementSibling).toBe(shared);
        expect(shared.nextElementSibling).toBe(frames()[1]);
        expect([...frames()[1].querySelectorAll("[data-private-words]")].map((row) => row.querySelector(".prose-j")?.textContent)).toEqual([
          "Anything else?", "All clear.",
        ]);
      } finally {
        await initI18n("zh-Hans");
      }
    },
  );

  it("keeps a queued private reply paired with the owner message above an interleaved public reply across live work, completion and reload", async () => {
    const at = (sec: number) => new Date(Date.UTC(2030, 0, 1, 16, 1, sec)).toISOString();
    const conversation = { machine_id: "server", session_id: "s1", title: "Room", cwd: "", origin: "room", assistant: true };
    lines = [
      said(1, BOB, "@Friday check the gateway issue", { at: at(0) }),
    ];
    items = [
      { id: "room-in", seq: 1, role: "user", kind: "text", ts: at(1), text: "Room call", source: { kind: "room", turn_id: `room:${ID}:line_1` } },
      { id: "priv-in", seq: 2, role: "user", kind: "text", ts: at(5), text: "Report this to Main chat too" },
    ];
    await show(open({ now: [{ side: ME, doing: "checking", answers: "line_1" }] }));
    await act(async () => Socket.last.push({ type: "session", session: { ...conversation, status: "working", state: "working" } }));
    await settle();

    // While Friday is still finishing Bob's public turn, the public Working bubble is active and the private box holds only the owner's prompt.
    const frames = () => [...host.querySelectorAll("[data-private]")];
    expect(frames()).toHaveLength(1);
    expect(atWork()).toEqual([ME]);
    expect(frames()[0].querySelector("[data-spinner]")).toBeNull();

    // Friday finishes Bob's public reply at t=20s, then starts processing the owner's queued private message.
    lines.push(said(2, ME, "", { at: at(20), assistant: true, body: { text: "Started a read-only investigation.", answers: "line_1" } }));
    items = [
      { id: "room-in", seq: 1, role: "user", kind: "text", ts: at(1), text: "Room call", source: { kind: "room", turn_id: `room:${ID}:line_1` } },
      { id: "room-out", seq: 2, role: "assistant", kind: "text", ts: at(20), text: "Started a read-only investigation." },
      { id: "priv-in", seq: 3, role: "user", kind: "text", ts: at(5), text: "Report this to Main chat too" },
    ];
    await act(async () => {
      Socket.last.push({ type: "items", ...conversation, items: items.slice(1), from_seq: 2, to_seq: 3 });
      Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: "d1", digest: "d2", rows: [{ id: ID, row: open({ rev: 2 }) }] });
    });
    await settle(200);

    // Working renders inside the SAME dashed box under the owner's message above, with no disconnected second box below the public reply.
    expect(atWork()).toEqual([]);
    expect(frames()).toHaveLength(1);
    expect(frames()[0].querySelector('[data-private-words="owner"]')?.textContent).toContain("Report this to Main chat too");
    expect(frames()[0].querySelector('[data-private-words="assistant"] [data-spinner]')).not.toBeNull();
    const publicReply = host.querySelector('[data-line="line_2"]')!;
    expect(frames()[0].nextElementSibling).toBe(publicReply);

    // Friday finishes its private reply at t=35s -> replaces Working in place inside the same dashed box.
    const replyItem: Item = { id: "priv-out", seq: 4, role: "assistant", kind: "text", ts: at(35), text: "Reported to Main chat." };
    items.push(replyItem);
    await act(async () => {
      Socket.last.push({ type: "items", ...conversation, items: [replyItem], from_seq: 4, to_seq: 4 });
      Socket.last.push({ type: "session", session: { ...conversation, status: "done", state: "idle" } });
    });
    await settle();

    const verifySettled = () => {
      const boxes = frames();
      expect(boxes).toHaveLength(1);
      expect(boxes[0].querySelector("[data-spinner]")).toBeNull();
      expect([...boxes[0].querySelectorAll("[data-private-words]")].map((row) => [
        row.getAttribute("data-private-words"),
        row.querySelector(".prose-j")?.textContent,
      ])).toEqual([
        ["owner", "Report this to Main chat too"],
        ["assistant", "Reported to Main chat."],
      ]);
      expect(boxes[0].nextElementSibling).toBe(host.querySelector('[data-line="line_2"]'));
    };
    verifySettled();

    // Reload preserves the exact paired private box with zero fragmentation.
    await act(async () => root.render(null));
    await act(async () => root.render(createElement(MissionContext.Provider, { value: mission }, createElement(SharedChat, { id: ID }))));
    await settle();
    verifySettled();
  });

  it("folds a new room question while typing and scopes its keys", async () => {
    const askedAt = "2030-01-01T11:12:00Z";
    const question: ExternalDecision = {
      id: "time", source: "persona.internal", dedupe_key: "time", state_hash: "1", state: "pending", resume_policy: "wake_main",
      room_id: ID, created_at: askedAt, updated_at: askedAt,
      card: { title: "Move the meeting?", actions: [{ id: "move", label: "Move it", on_pick: "answer" }, { id: "keep", label: "Keep it", on_pick: "answer" }] },
    };
    decisions = [question];
    items = [{ id: "ask", seq: 1, role: "user", kind: "text", ts: "2030-01-01T11:11:00Z", text: "Draft an update." }];
    lines = [said(1, BOB, "A public update.", { at: "2030-01-01T11:14:00Z" })];
    await show(open({ at: "2030-01-01T11:15:00Z" }));
    await act(async () => box().focus());
    await act(async () => {
      mission.publish({ ...mission.read(), needs: [{
        key: "decision:time@1", at: Date.parse(askedAt), chat: ID, ask: question.card.title, from: "",
        action: { kind: "decision", id: question.id, revision: question.state_hash, decision: question },
      }] });
    });
    await settle();
    const frame = host.querySelector("[data-private]")!;
    expect(frame.querySelector('[data-decision-dock="folded"]')).not.toBeNull();

    await act(async () => box().blur());
    await settle(2000);
    expect(frame.querySelector("[data-open-need]")).not.toBeNull();
    await act(async () => document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "1", bubbles: true, cancelable: true })));
    await settle();
    expect(sent("POST", "/decisions/time/resolve")).toEqual([]);

    await press([...frame.querySelectorAll("button[aria-pressed]")].find((one) => one.textContent?.includes("Keep it")));
    expect(sent("POST", "/decisions/time/resolve").map((call) => call.body?.action_id)).toEqual(["keep"]);
    await act(async () => mission.publish({ ...mission.read(), needs: [] }));
    await settle();
    expect(host.querySelector("[data-open-need]")).toBeNull();
  });

  it("stages and submits both room questions together across an intervening public line", async () => {
    const at = (minute: number) => new Date(Date.UTC(2030, 0, 1, 11, minute)).toISOString();
    decisions = [1, 3].map((minute) => ({
      id: `time-${minute}`, source: "persona.internal", dedupe_key: `time-${minute}`, state_hash: "1", state: "pending",
      resume_policy: "wake_main", room_id: ID, created_at: at(minute), updated_at: at(minute),
      card: { title: `Move meeting ${minute}?`, actions: [{ id: "move", label: "Move it", on_pick: "answer" }, { id: "keep", label: "Keep it", on_pick: "answer" }] },
    }));
    lines = [said(1, BOB, "A public update.", { at: at(2) })];
    await show(open({ at: at(4) }));
    await act(async () => mission.publish({ ...mission.read(), needs: decisions.map((decision) => ({
      key: `decision:${decision.id}@1`, at: Date.parse(decision.created_at), chat: ID, ask: decision.card.title, from: "",
      action: { kind: "decision", id: decision.id, revision: decision.state_hash, decision },
    })) }));
    await settle();
    const [first, second] = host.querySelectorAll("[data-private]");
    expect(first.nextElementSibling?.getAttribute("data-line")).toBe("line_1");
    expect(first.nextElementSibling?.nextElementSibling).toBe(second);

    await press([...first.querySelectorAll("button[aria-pressed]")].find((one) => one.textContent?.includes("Move it")));
    await press([...second.querySelectorAll("button[aria-pressed]")].find((one) => one.textContent?.includes("Keep it")));
    expect(calls.filter(({ method, path }) => method === "POST" && path.startsWith("/decisions"))).toEqual([]);
    expect(first.querySelector('[aria-pressed="true"]')?.textContent).toContain("Move it");
    expect(second.querySelector('[aria-pressed="true"]')?.textContent).toContain("Keep it");
    expect(host.querySelectorAll('[data-testid="tray-send"]')).toHaveLength(1);
    await press(second.querySelector('[data-testid="tray-send"]'));
    expect(sent("POST", "/decisions/batch-resolve").map((call) => call.body?.items)).toEqual([[
      { id: "time-1", action_id: "move", expected_state_hash: "1" },
      { id: "time-3", action_id: "keep", expected_state_hash: "1" },
    ]]);
  });
});

describe("message reactions", () => {
  const chat = "machine/main";
  async function showNarration() {
    reactionSet = { kind: "reaction", scope: "assistant", digest: "r0", rows: [] };
    await show();
    await act(async () => root.render(
      <ChatActionsContext.Provider value={{ assistant: true, draftKey: chat, canCompose: true, speaker: "Friday", title: "Main", images: () => [] }}>
        <MessageActions itemId="narration" text="Checking the next file."><p data-narration>Checking the next file.</p></MessageActions>
        <MessageActions itemId="final" text="Done." bar><p>Done.</p></MessageActions>
      </ChatActionsContext.Provider>,
    ));
    await settle();
    return host.querySelector<HTMLElement>("[data-narration]")!;
  }

  it("keeps narration flush until a reaction pill gives the inline trigger a row", async () => {
    const narration = await showNarration();
    const content = narration.parentElement!;
    expect(content.nextElementSibling).toBeNull();
    expect(host.querySelector("[data-reply-bar] [data-react]")).toBeTruthy();
    await act(async () => {
      Socket.last.push({ type: "rows", kind: "reaction", scope: "assistant", base: "r0", digest: "r1",
        rows: [{ id: chat + "\nnarration", row: { reactions: [{ emoji: "👍", actors: ["me"] }] } }] });
      await vi.advanceTimersByTimeAsync(200);
    });
    const pill = content.nextElementSibling?.querySelector("[data-reaction]");
    expect(pill?.getAttribute("aria-pressed")).toBe("true");
    expect(pill?.parentElement?.querySelector("[data-react]")).toBeTruthy();
  });

  it.each(["right-click", "long press"])("offers React for narration from a %s and opens one picker", async (gesture) => {
    const narration = await showNarration();
    await act(async () => {
      if (gesture === "long press") {
        narration.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, pointerType: "touch", clientX: 24, clientY: 30 }));
        await vi.advanceTimersByTimeAsync(450);
        narration.dispatchEvent(new PointerEvent("pointerup", { bubbles: true, pointerType: "touch" }));
      } else {
        narration.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 24, clientY: 30 }));
      }
    });
    await settle();
    const action = [...document.querySelectorAll('[role="menuitem"]')].find((item) => item.textContent?.trim() === t("chat-messageactions.react"));
    await press(action);
    expect(document.querySelector('[role="menu"]')).toBeNull();
    expect(document.querySelectorAll("[data-reaction-picker]")).toHaveLength(1);
    await press(document.querySelector("[data-reaction-picker] button"));
    expect(sent("PUT", "/assistant/reactions").map((c) => c.body)).toEqual([
      { chat, target_id: "narration", emoji: "👍", action: "add" },
    ]);
  });

  it("waits for the reaction set and renders the Go wire sample after the manager comes online", async () => {
    const sample = samples.find((s) => s.name === "room_row_open")!.input as unknown as RoomRow;
    ID = sample.id;
    lines = [said(2, sample.people[1].side, "Done", { id: "line_000000000000000000000002" })];
    await show({ ...sample, unread: 0, prompts: [], now: [] });
    expect(host.querySelector("[data-react]")).toBeNull();
    const page = samples.find((s) => s.name === "message_reaction_row")!.input;
    if (!("sets" in page)) throw new Error("missing rows page");
    reactionSet = page.sets![0];
    Socket.last.push({ type: "rows", ready: true, kind: "reaction", scope: "assistant", digest: reactionSet!.digest });
    await settle();
    const chip = host.querySelector("[data-reaction]");
    expect(chip?.getAttribute("title")).toMatch(/Alice.*Bob/);
    expect(chip?.getAttribute("aria-pressed")).toBe("true");
  });


  it.each(["room", "main"])("only writes a reaction, then follows the live %s row", async (kind) => {
    reactionSet = { kind: "reaction", scope: "assistant", digest: "r0", rows: [] };
    const shared = kind === "room";
    const chat = shared ? ID : "machine/main";
    const path = shared ? `/rooms/${ID}/reactions` : "/assistant/reactions";
    lines = [said(1, BOB, "Done"), said(undefined, ME, "Held", { held: "five_seconds" })];
    await show();
    if (!shared) await act(async () => root.render(
      <ChatActionsContext.Provider value={{ assistant: true, draftKey: chat, canCompose: true, speaker: "Friday", title: "Main", images: () => [] }}>
        <MessageActions itemId="line_1" text="Done" bar><p>Done</p></MessageActions>
        <MessageActions messageId="u2" isUser text="Next" side><p>Next</p></MessageActions>
      </ChatActionsContext.Provider>,
    ));
    await settle();
    const trigger = host.querySelector("[data-react]");
    expect(host.querySelectorAll("[data-react]")).toHaveLength(1);
    await press(trigger);
    const choices = document.querySelectorAll("[data-reaction-picker] button");
    expect([...choices].map((b) => b.textContent)).toEqual(["👍", "✅", "❤️", "😂", "👀", "🔥"]);
    await press(choices[0]);
    expect(document.querySelector("[data-reaction-picker]")).toBeNull();
    const change = { target_id: "line_1", emoji: "👍", ...(shared ? {} : { chat }) };
    expect(sent("PUT", path).map((c) => c.body)).toEqual([{ ...change, action: "add" }]);
    const id = chat + "\nline_1";
    const row = { reactions: [{ emoji: "👍", actors: shared ? [ME, BOB] : ["me"] }] };
    const push = (base: string, digest: string, present: boolean) => act(async () => {
      Socket.last.push({ type: "rows", kind: "reaction", scope: "assistant", base, digest,
        ...(present ? { rows: [{ id, row }] } : { gone: [id] }) });
      await vi.advanceTimersByTimeAsync(200);
    });
    await push("r0", "r1", true);
    const pill = host.querySelector("[data-reaction]");
    expect(pill?.getAttribute("aria-pressed")).toBe("true");
    expect(pill?.textContent).toContain(shared ? "2" : "1");
    if (shared) expect(pill?.getAttribute("title")).toContain("Bob");
    await press(pill);
    expect(sent("PUT", path)[1].body).toEqual({ ...change, action: "remove" });
    await push("r1", "r2", false);
    expect(host.querySelector("[data-reaction]")).toBeNull();
    expect(sent("POST", `/rooms/${ID}/lines`)).toHaveLength(0);
  });
});

describe("room message actions", () => {
  const card = () => host.querySelector<HTMLElement>(".room-card");
  const bubble = (id = "line_1") => host.querySelector<HTMLElement>(`[data-line="${id}"] .room-prose`)!;
  const pointer = (type: string, el = bubble(), x = 30, primary = true) => {
    const event = new MouseEvent(type, { bubbles: true, clientX: x, clientY: 50 });
    Object.assign(event, { pointerType: "touch", isPrimary: primary });
    act(() => { el.dispatchEvent(event); });
  };
  const advance = (ms: number) => act(() => { vi.advanceTimersByTime(ms); });
  const hold = (el = bubble()) => {
    pointer("pointerdown", el);
    advance(400);
    pointer("pointerup", el);
  };
  const offer = (rows: unknown[] = []) => {
    reactionSet = { kind: "reaction", scope: "assistant", digest: "r0", rows };
  };

  it("offers one ordered pair under public words only, including joined messages and conclusions", async () => {
    offer();
    lines = [
      said(1, BOB, "Ready?"), said(2, BOB, "Still there?"),
      said(3, ME, "", { assistant: true, body: { text: "Yes.", answers: "line_2" } }),
      said(4, BOB, "", { assistant: true, body: { text: "Tomorrow.", decided: true } }),
      said(5, BOB, "", { kind: "task", body: { card: "card", title: "Check", state: "working" } }),
      said(6, BOB, "", { kind: "ask", body: { question: "Shall we?", people: [ME] } }),
      said(7, BOB, "", { kind: "event", body: { what: "stopped" } }),
      said(undefined, ME, "Private", { id: "kept", held: "private" }),
      said(undefined, ME, "Leaving", { id: "held", held: "five_seconds", leaves_at: "2030-01-01T12:00:05Z" }),
      said(undefined, ME, "Waiting", { id: "waiting" }),
    ];
    await show(open({ away_since: room.at, now: [{ side: ME, doing: "checking", answers: "line_2" }] }));
    for (const part of ["data-task-card", "data-ask", "data-note", "data-private", "data-leaves", "data-waits", "data-now"])
      expect(host.querySelector(`[${part}]`)).toBeTruthy();
    expect([...host.querySelectorAll<HTMLElement>("[data-room-reply-trigger]")].map((el) => el.dataset.roomReplyTrigger))
      .toEqual(["line_1", "line_2", "line_3", "line_4"]);
    expect(host.querySelectorAll("[data-react]")).toHaveLength(4);
    expect(host.querySelectorAll(".room-col > .room-foot .room-acts > [data-room-reply-trigger] + [data-react]")).toHaveLength(4);
    expect(bubble("line_4").nextElementSibling?.hasAttribute("data-rests")).toBe(true);
    hold(bubble("held"));
    hold(bubble("waiting"));
    expect(card()).toBeNull();
  });

  it("keeps Reply without a reaction set and gives file-only messages just Reply", async () => {
    lines = [said(1, BOB, "", { body: { attachments: [{ name: "notes.txt", size: 2, mime: "text/plain" }] } })];
    await show();
    expect(host.querySelectorAll(".room-acts button")).toHaveLength(1);
    expect(host.querySelector("[data-react]")).toBeNull();
    hold();
    expect(card()?.textContent).toBe(t("rooms.reply_action"));
    await act(async () => button(t("rooms.reply_action"), card()!)!.click());
    expect(document.activeElement).toBe(box());
    expect(host.querySelector("[data-room-reply-bar]")?.textContent).toContain("notes.txt");
    expect(card()).toBeNull();
  });

  it("disables pills and offers neither gesture nor buttons after the room ends", async () => {
    offer([{ id: ID + "\nline_1", row: { reactions: [{ emoji: "👍", actors: [ME] }] } }]);
    lines = [said(1, BOB, "Done")];
    await show(open({ state: "closed" }));
    expect(host.querySelector<HTMLButtonElement>("[data-reaction]")?.disabled).toBe(true);
    expect(host.querySelector(".room-acts")).toBeNull();
    hold();
    expect(card()).toBeNull();
  });

  it("cancels on a 9px move, pointer cancellation, release, scroll or a second finger anywhere", async () => {
    lines = [said(1, BOB, "Hold")];
    await show();
    for (const cancel of [
      () => pointer("pointermove", bubble(), 39),
      () => pointer("pointercancel"), () => pointer("pointerup"),
      () => host.querySelector("[data-room-scroll]")!.dispatchEvent(new Event("scroll")),
      () => pointer("pointerdown", host, 30, false),
    ]) {
      pointer("pointerdown");
      advance(140);
      cancel();
      expect(bubble().hasAttribute("data-pressed")).toBe(false);
      advance(300);
      expect(card()).toBeNull();
    }
  });

  it("opens at 400ms, preserves draft focus, and sends the chosen reaction once", async () => {
    offer();
    lines = [said(1, BOB, "Hold")];
    await show();
    act(() => box().focus());
    pointer("pointerdown");
    pointer("pointermove", bubble(), 38);
    advance(399);
    expect(card()).toBeNull();
    advance(1);
    expect(document.activeElement).toBe(box());
    expect(bubble().hasAttribute("data-pressed")).toBe(false);
    expect(bubble().parentElement?.hasAttribute("data-lifted")).toBe(true);
    expect(card()?.querySelectorAll("[aria-pressed]")).toHaveLength(6);
    await press(button("🔥", card()!));
    expect(sent("PUT", `/rooms/${ID}/reactions`).map((call) => call.body)).toEqual([{ target_id: "line_1", emoji: "🔥", action: "add" }]);
    expect(host.querySelector(".room-veil, .room-card, [data-lifted]")).toBeNull();
  });

  it("copies with page addresses and opens the original text for selection", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { onLine: true, clipboard: { writeText } });
    const text = "See [plan](/todos/plan)";
    lines = [said(1, BOB, text)];
    await show();
    hold();
    await press(button(t("chat-messageactions.copy"), card()!));
    expect(writeText).toHaveBeenCalledWith(`See [plan](${location.origin}/todos/plan)`);
    expect(card()).toBeNull();
    hold();
    await press(button(t("chat-messageactions.select_text"), card()!));
    expect(card()).toBeNull();
    expect(document.querySelector('[aria-modal="true"] .select-text')?.textContent).toBe(text);
  });

  it("keeps the held column lifted until the veil finishes its exit", async ({ onTestFinished }) => {
    lines = [said(1, BOB, "Hold")];
    await show();
    hold();
    const column = bubble().parentElement!;
    const veil = host.querySelector<HTMLElement>(".room-veil")!;
    let finish!: () => void;
    const finished = new Promise<void>((resolve) => { finish = resolve; });
    const animate = vi.fn(() => ({ finished, cancel: vi.fn() }));
    Object.defineProperty(Element.prototype, "animate", { configurable: true, value: animate });
    onTestFinished(() => { delete (Element.prototype as Partial<Element>).animate; });

    act(() => veil.click());
    expect(card()).toBeNull();
    expect(animate.mock.contexts).toContain(veil);
    expect(veil.isConnected).toBe(true);
    expect(host.querySelector("[data-lifted]")).toBe(column);

    await act(async () => { finish(); await finished; });
    expect(veil.isConnected).toBe(false);
    expect(host.querySelector("[data-lifted]")).toBeNull();
  });

  it("dismisses on Escape or a completed backdrop tap without invoking an action", async () => {
    lines = [said(1, BOB, "Hold")];
    await show();
    hold();
    act(() => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", cancelable: true })); });
    expect(card()).toBeNull();
    hold();
    const veil = host.querySelector<HTMLElement>(".room-veil")!;
    pointer("pointerdown", veil);
    expect(card()).toBeTruthy();
    await press(veil);
    expect(host.querySelector(".room-card, .room-veil, [data-room-reply-bar]")).toBeNull();
  });
});
