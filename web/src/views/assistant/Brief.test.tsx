// @vitest-environment jsdom
// A routine's `brief` item (Brief.tsx): the fixed part of a morning or evening run, drawn in the conversation, with
// read-only task verdicts and recommendations.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../lib/api";
import { askRow, briefBody, type BriefRow, type FeedItem } from "../../lib/feed";
import { loadPages } from "../../lib/lazy-page";
import type { Todo, TodoAsk } from "../../lib/todos";

const api = vi.hoisted(() => vi.fn());
vi.mock("../../lib/api", async (orig) => ({ ...(await orig<typeof import("../../lib/api")>()), api }));
const toast = vi.hoisted(() => vi.fn());
vi.mock("../../ui/atoms", async (orig) => ({ ...(await orig<typeof import("../../ui/atoms")>()), toast }));
const send = vi.hoisted(() => vi.fn());
vi.mock("../../lib/outbox", async (orig) => ({ ...(await orig<typeof import("../../lib/outbox")>()), sendToSession: send }));
import { FeedLineView } from "./Tasks";
import { TaskReviewRow, meta } from "./Brief";
import { getState, reset } from "../../lib/store";
import { getPanel } from "../../lib/panel";
import { t } from "../../i18n";
import UNSHIPPED from "../../../../server/internal/assistant/testdata/brief_unshipped.json";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
beforeAll(() => loadPages(), 60_000);

let root: Root;
let host: HTMLDivElement;
beforeEach(() => {
  api.mockReset();
  toast.mockReset();
  send.mockReset();
  api.mockResolvedValue({});
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const ASKED = "2026-11-06T01:02:03.123456789Z";
const body = (over: Record<string, unknown> = {}): Record<string, unknown> => ({
  title: "早报",
  at: "2026-11-07T01:00:00Z",
  hours: 12,
  waiting: [{ id: "ix1", title: "先发预发还是直接上线？", from: "来自 Agent「登录修复」", link: "https://hub.example/s/box/ag1", waited_s: 4800, nudged: true }],
  failed: [{ kind: "task", id: "todo_f", title: "修登录崩溃", at: "2026-11-07T00:10:00Z", why: "machine offline" }, { kind: "routine", id: "patrol", title: "检查", at: "2026-11-07T00:20:00Z", skipped: true }],
  failed_total: 2,
  done: [{ id: "todo_d", title: "整理周报", at: "2026-11-06T22:00:00Z" }],
  done_total: 4,
  accept: [{ id: "todo_v1", title: "改设置页", detail: "设置页多了一个开关", from: "来自某个 Agent", waited_s: 7200, asked_at: ASKED }],
  ...over,
});
const askedLater = (n = 1): Record<string, unknown>[] => [
  { id: `lt_${n}`, title: "新接口用 snake_case 还是 camelCase？", from: "来自 Agent「网络层」", link: "https://hub.example/s/box/ag7", waited_s: 93600 },
  { id: `lt_${n + 1}`, title: "图标要不要换？", waited_s: 3600 },
];
const item = (b: Record<string, unknown> = body()): FeedItem => ({ id: "f1", conversation: "c1", at: "2026-11-07T01:00:05Z", kind: "brief", ref: "morning", body: b });

function draw(it: FeedItem) {
  act(() => root.render(<FeedLineView item={it} />));
}
function drawDecision(row: BriefRow) {
  act(() => root.render(<TaskReviewRow row={row} stacked />));
}
const rows = (kind: string) => [...host.querySelectorAll(`[data-brief-row=${kind}]`)];

describe("a brief item", () => {
  it("draws the sections: what waits, the last hours (failed first), what is to be verified", () => {
    draw(item());
    const text = host.textContent ?? "";
    for (const want of ["早报", "要你处理（1）", "先发预发还是直接上线？", "已等 1 小时 20 分", "已催过", "过去 12 小时：做完 4 · 没成 2", "修登录崩溃", "没开起来", "machine offline", "检查", "被跳过", "整理周报", "待验收（1）", "改设置页", "设置页多了一个开关"]) {
      expect(text, want).toContain(want);
    }
    expect(text.indexOf("修登录崩溃")).toBeLessThan(text.indexOf("整理周报"));
    expect(host.querySelector<HTMLAnchorElement>("a[href='https://hub.example/s/box/ag1']")).not.toBeNull();
    expect(rows("accept")).toHaveLength(1);
    expect(rows("setup")).toEqual([]);
    expect(text).toContain("还有 3 项"); // 4 done + 2 failed in all, 3 listed
  });

  it("draws a link only when it is a web address", () => {
    draw(item(body({ waiting: [{ id: "ix1", title: "一个问题", waited_s: 60, link: "javascript:alert(1)" }, { id: "ix2", title: "另一个", waited_s: 60, link: "https://hub.example/s/box/ag2" }] })));
    expect([...host.querySelectorAll("a")].map((a) => a.getAttribute("href"))).toEqual(["https://hub.example/s/box/ag2"]);
  });

  it("draws what is in progress last, with its stage bar and how many more there are", () => {
    draw(item(body({ progress: [{ id: "todo_w1", title: "重构设置页", stage: "develop" }, { id: "todo_w2", title: "整理文档" }], progress_total: 3 })));
    const text = host.textContent ?? "";
    expect(text).toContain("进行中（3）");
    expect(text.indexOf("待验收（1）")).toBeLessThan(text.indexOf("进行中（3）"));
    expect(rows("progress")).toHaveLength(2);
    expect(rows("progress")[0].querySelector("ol[aria-label]")).not.toBeNull(); // the stage bar
    expect(rows("progress")[1].querySelector("ol[aria-label]")).toBeNull(); // no stage known: no bar
    expect(text).toContain("还有 1 项");
    draw(item()); // nothing running: no section
    expect(host.textContent).not.toContain("进行中");
  });

  it("says so when nothing is there, and does not say that nothing waits when the cards were not read", () => {
    draw(item(body({ waiting: [], failed: [], failed_total: 0, done: [], done_total: 0, accept: [] })));
    expect(host.textContent).toContain("要你处理（0）");
    expect(host.querySelectorAll("[data-brief-section]")).toHaveLength(3);
    expect(host.textContent).not.toContain("还有");
    draw(item(body({ waiting: [], waiting_unknown: true })));
    expect(host.textContent).toContain("还没读到要你处理的卡片");
    expect(host.textContent).not.toContain("要你处理（0）");
  });

  it("draws the questions that can wait after what is to be verified and before what is in progress, with how many more", () => {
    draw(item(body({ later: askedLater(), later_total: 3, progress: [{ id: "todo_w1", title: "重构设置页" }], progress_total: 1 })));
    const text = host.textContent ?? "";
    for (const want of ["可以晚点答（3）", "新接口用 snake_case 还是 camelCase？", "已等 26 小时", "来自 Agent「网络层」", "图标要不要换？", "还有 1 项"]) {
      expect(text, want).toContain(want);
    }
    expect(text.indexOf("待验收（1）")).toBeLessThan(text.indexOf("可以晚点答（3）"));
    expect(text.indexOf("可以晚点答（3）")).toBeLessThan(text.indexOf("进行中（1）"));
    expect(text).not.toContain("还有 1 项，到任务页看"); // the queue's rest is not on the Tasks page
    expect(rows("later")).toHaveLength(2);
    expect(host.querySelector<HTMLAnchorElement>("a[href='https://hub.example/s/box/ag7']")).not.toBeNull(); // the Agent's chat
  });

  describe("Open on a waiting or later row that names its chat (#12055)", () => {
    const open = (title: string) => host.querySelector<HTMLButtonElement>(`button[title="${t("assistant-brief.open_row", { title })}"]`)!;
    const waiting = { id: "ix1", title: "先发预发还是直接上线？", link: "https://hub.example/s/box/ag1", waited_s: 60, machine_id: "box", session_id: "ag1" };
    const later = { id: "lt_1", title: "图标要不要换？", link: "https://hub.example/s/box/ag7", waited_s: 60, machine_id: "box", session_id: "ag7" };
    afterEach(() => {
      reset();
      history.replaceState(null, "", "/");
    });

    it("opens the Agent in the app, not the hub's link in a new tab: its page", () => {
      history.replaceState(null, "", "/persona/c1");
      draw(item(body({ waiting: [waiting], later: [later], later_total: 1 })));
      expect(host.querySelector("a[href^='https://hub.example/']")).toBeNull();
      act(() => open(waiting.title).click());
      expect(location.pathname).toBe("/s/box/ag1");
      act(() => open(later.title).click());
      expect(location.pathname).toBe("/s/box/ag7");
      expect(getPanel()).toBeNull();
    });

    it("opens a card waiting in a Persona conversation as the main conversation's page", () => {
      Object.assign(getState(), { assistant: { ...getState().assistant!, machine_id: "box", main: "main-1", conversations: [{ machine_id: "box", session_id: "c9", title: "Trip", cwd: "", status: "idle" }] } });
      history.replaceState(null, "", "/persona/c1");
      draw(item(body({ waiting: [{ ...waiting, session_id: "c9", link: "https://hub.example/persona/c9" }] })));
      act(() => open(waiting.title).click());
      expect(getPanel()).toBeNull();
      expect(location.pathname).toBe("/");
    });
  });

  it("has no such section without questions, as for a hub that does not know them", () => {
    draw(item());
    expect(host.textContent).not.toContain("晚点答");
    expect(rows("later")).toHaveLength(0);
    draw(item(body({ later: "x", later_total: 5 }))); // not a list: nothing to draw
    expect(rows("later")).toHaveLength(0);
    expect(host.textContent).not.toContain("晚点答");
  });

  it("Handled posts the question's id, then says it is marked", async () => {
    draw(item(body({ later: askedLater(), later_total: 2 })));
    const btn = [...host.querySelectorAll("button")].filter((b) => b.textContent === "已处理")[0];
    await act(async () => btn.click());
    expect(api).toHaveBeenCalledWith("/later/lt_1/handled", { method: "POST" });
    expect(host.querySelectorAll("[data-brief-marked=marked]")).toHaveLength(1);
    expect(host.querySelector("[data-brief-marked=marked]")?.textContent).toBe("已标记为处理过");
    expect([...host.querySelectorAll("button")].filter((b) => b.textContent === "已处理")).toHaveLength(1); // the other one is still there
  });

  it("a question that is gone (409) says it was handled; another failure keeps the button for a retry", async () => {
    draw(item(body({ later: askedLater(), later_total: 2 })));
    api.mockRejectedValueOnce(new ApiError(409, "已经处理过了", {}));
    await act(async () => [...host.querySelectorAll("button")].filter((b) => b.textContent === "已处理")[0].click());
    expect(host.querySelector("[data-brief-marked=handled]")?.textContent).toBe("已经处理过了");

    draw(item(body({ later: askedLater(3), later_total: 2 }))); // other ids: a new row, not the one that was marked
    api.mockRejectedValueOnce(new ApiError(500, "boom", {}));
    await act(async () => [...host.querySelectorAll("button")].filter((b) => b.textContent === "已处理")[0].click());
    expect(host.querySelector("[data-brief-marked]")).toBeNull();
    expect([...host.querySelectorAll("button")].filter((b) => b.textContent === "已处理" && !b.disabled)).toHaveLength(2);
  });

  it("says a lost connection in the page's words when Handled does not go through", async () => {
    draw(item(body({ later: askedLater(), later_total: 2 })));
    api.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    await act(async () => [...host.querySelectorAll("button")].filter((b) => b.textContent === "已处理")[0].click());
    expect(toast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining("连不上服务器"), "error");
    expect(toast.mock.calls[0][0]).not.toContain("Failed to fetch");
  });

  it("draws nothing for a body that is not one", () => {
    draw({ ...item(), body: undefined });
    expect(host.querySelector("[data-testid=brief-card]")).toBeNull();
    draw(item(body({ waiting: null, failed: "x", done: undefined, accept: 7 })));
    expect(host.querySelector("[data-testid=brief-card]")).not.toBeNull(); // lists it does not understand are empty ones
  });

  it("shows the verdict and recommendation with only navigation", () => {
    drawDecision({ id: "todo_review", title: "Demo rollout", outcome: "decide", verdict: "Choose the rollout", recommend: "Stage it", waited_s: 60, asked_at: ASKED });
    expect(rows("accept")[0].textContent).toContain("Choose the rollout");
    expect(rows("accept")[0].textContent).toContain("Stage it");
    expect([...rows("accept")[0].querySelectorAll("button")].map((b) => b.textContent)).toEqual(["打开"]);
    expect(api).not.toHaveBeenCalled();
  });
});

// Finished work that is not live: the brief asks once, ship or leave. The fixture is what the Go test
// (server/internal/assistant/briefing_unshipped_test.go) says the hub writes.

describe("finished work that is not live", () => {
  const CLOSED = "2026-11-07T00:30:00Z";
  const todo = (id: string, state: string, over: Partial<Todo> = {}): Todo =>
    ({ id, title: id, created_at: CLOSED, done_at: CLOSED, delivery: { state }, ...over }) as Todo;
  const seed = (over: Partial<Todo> = {}) => Object.assign(getState(), {
    assistant: { ...getState().assistant, machine_id: "box", main: "c1", conversations: [{ machine_id: "box", session_id: "c1" }] },
    todos: [todo("todo_pr", "pr", over), todo("todo_merged", "merged"), todo("todo_off", "off")],
  });
  const row = () => rows("unshipped")[0];
  const press = async (label: string) => act(async () => [...row().querySelectorAll("button")].find((b) => b.textContent === label)!.click());
  const seenReply = { todo: todo("todo_pr", "pr", { seen_at: "2026-11-07T01:05:00Z" }) };
  afterEach(() => reset());

  it("lists each with its stage, PR and two answers, after what is to be verified", () => {
    seed();
    draw(item(body(UNSHIPPED)));
    const text = host.textContent!;
    expect(text).toContain("3 项做完了，还没上线");
    expect(text.indexOf("待验收（1）")).toBeLessThan(text.indexOf("3 项做完了"));
    expect(rows("unshipped").map((r) => r.querySelector(".text-label")!.textContent)).toEqual(["待合入 · PR", "已合未上线", "默认关待启用"]);
    expect(row().querySelector("a")!.getAttribute("href")).toBe("https://git.example.com/o/r/pull/7");
    expect([...row().querySelectorAll("button")].map((b) => b.textContent)).toEqual(["上线", "不用了"]);
  });

  it("has no section for a brief without the field", () => {
    draw(item());
    expect(host.textContent).not.toContain("还没上线");
    expect(rows("unshipped")).toHaveLength(0);
  });

  it("Ship sends one message to the card's conversation, then marks the task seen", async () => {
    seed();
    send.mockResolvedValue(true);
    api.mockResolvedValue(seenReply);
    draw(item(body(UNSHIPPED)));
    await press("上线");
    expect(send).toHaveBeenCalledTimes(1);
    expect(send.mock.calls[0].slice(0, 3)).toEqual(["box", "c1", { text: "请把做完的任务「修登录崩溃」（todo_pr）上线。现在：待合入。PR：https://git.example.com/o/r/pull/7" }]);
    expect(api).toHaveBeenCalledWith("/todos/todo_pr/seen", expect.objectContaining({ method: "PUT" }));
    expect(row().querySelector("[data-brief-settled]")!.textContent).toBe("已答复");
    expect(row().querySelectorAll("button")).toHaveLength(0);
  });

  it("Leave only marks it seen", async () => {
    seed();
    api.mockResolvedValue(seenReply);
    draw(item(body(UNSHIPPED)));
    await press("不用了");
    expect(send).not.toHaveBeenCalled();
    expect(api).toHaveBeenCalledWith("/todos/todo_pr/seen", expect.objectContaining({ method: "PUT" }));
    expect(row().querySelector("[data-brief-settled]")).not.toBeNull();
  });

  it("is answered when the task was seen since it closed, not before", () => {
    seed({ seen_at: "2026-11-07T00:31:00Z" });
    draw(item(body(UNSHIPPED)));
    expect(row().querySelector("[data-brief-settled]")).not.toBeNull();
    expect(row().querySelectorAll("button")).toHaveLength(0);
    seed({ seen_at: "2026-11-07T00:29:00Z" });
    draw({ ...item(body(UNSHIPPED)), id: "f2" });
    expect(row().querySelectorAll("button")).toHaveLength(2);
  });

  it("keeps the buttons and says so when the send fails", async () => {
    seed();
    send.mockResolvedValue(false);
    draw(item(body(UNSHIPPED)));
    await press("上线");
    expect(api).not.toHaveBeenCalled();
    expect(toast).toHaveBeenCalledWith(t("assistant-brief.unshipped_send_failed"), "error");
    expect(row().querySelectorAll("button:not(:disabled)")).toHaveLength(2);
  });

  it("keeps the buttons when the save fails, and does not send the message again", async () => {
    seed();
    send.mockResolvedValue(true);
    api.mockRejectedValueOnce(new ApiError(500, "the disk is full", {}));
    draw(item(body(UNSHIPPED)));
    await press("上线");
    expect(toast).toHaveBeenCalledWith(expect.stringContaining("the disk is full"), "error");
    expect(row().querySelectorAll("button:not(:disabled)")).toHaveLength(2);
    api.mockResolvedValue(seenReply);
    await press("上线");
    expect(send).toHaveBeenCalledTimes(1);
    expect(row().querySelector("[data-brief-settled]")).not.toBeNull();
  });
});

// A row's meta line is "waited · nudged · from" and only text goes into it: a to-do's `ask.from` is an object (where the
// task came from), and a hub row's fields are not checked by TypeScript, so a field of another type once read
// "[object Object]" in the Needs you tray.
describe("a row's meta line", () => {
  const ASK: TodoAsk = {
    outcome: "decide", verdict: "🤔 要你拍板：旧接口留不留", recommend: "先合入", asked_at: ASKED,
    from: { conversation: "c1", title: "发版群", main: true, at: ASKED, message: "今天能发吗", by_assistant: false, started_by: "me" },
  };

  it("never carries a to-do's ask.from into its accept row", () => {
    const row = askRow({ id: "todo_1", title: "检查 PR" }, ASK, Date.parse(ASKED) + 12.5 * 3_600_000);
    expect(row.from).toBeUndefined();
    drawDecision(row);
    const meta = host.querySelector("[data-brief-meta]")!.textContent!;
    expect(meta).toBe("已等 12 小时 30 分");
    expect(host.textContent).not.toContain("[object Object]");
    expect(host.querySelector("[data-brief-recommend]")!.textContent).toContain("先合入");
  });

  it("drops a wire field that is not text before any row draws it", () => {
    const wire = body({
      accept: [{ id: "todo_v1", title: "改设置页", from: { conversation: "c1" }, detail: ["x"], verdict: 3, recommend: {}, waited_s: 60, nudged: {}, asked_at: ASKED }, { title: "no id" }, "nope"],
      waiting: [{ id: "ix1", title: "问题", from: 7, waited_s: "soon" }],
    });
    const got = briefBody(item(wire))!;
    expect(got.accept).toEqual([{ id: "todo_v1", title: "改设置页", waited_s: 60, asked_at: ASKED }]);
    expect(got.waiting).toEqual([{ id: "ix1", title: "问题", waited_s: 0 }]);
    draw(item(wire));
    expect(host.textContent).not.toContain("[object Object]");
  });

  // The tray of a web build from before #3403 drew `{ id, title, waited_s, ...todo.ask }`: the live row read
  // "已等 38 小时 3 分 · [object Object]" (#11794). That row does not compile any more; the tray builds it with askRow.
  it("cannot be handed a to-do's ask spread into a row: the live row's shape is a type error", () => {
    const waited_s = 38 * 3600 + 3 * 60;
    // @ts-expect-error -- ask.from is an object, BriefRow.from is text: spreading the ask into a row does not compile
    const spread: BriefRow = { id: "todo_ce", title: "搭 persona PR watcher", waited_s, ...ASK };
    expect(typeof spread.from).toBe("object");
    const row = askRow({ id: "todo_ce", title: "搭 persona PR watcher" }, ASK, Date.parse(ASKED) + waited_s * 1000);
    expect(meta(row)).toBe("已等 38 小时 3 分");
    drawDecision(row);
    expect(host.querySelector("[data-brief-meta]")!.textContent).toBe("已等 38 小时 3 分");
    expect(host.textContent).not.toContain("[object Object]");
  });

  it("keeps the fields a row is declared with", () => {
    const got = briefBody(item(body()))!;
    expect(got.waiting[0]).toEqual({ id: "ix1", title: "先发预发还是直接上线？", from: "来自 Agent「登录修复」", link: "https://hub.example/s/box/ag1", waited_s: 4800, nudged: true });
    // the chat a waiting or later row came from, which Open opens in the app (#12055)
    expect(briefBody(item(body({ waiting: [{ id: "ix2", title: "x", waited_s: 1, machine_id: "box", session_id: "ag1" }] })))!.waiting[0]).toMatchObject({ machine_id: "box", session_id: "ag1" });
    expect(briefBody(item(body({ waiting: [{ id: "ix3", title: "x", waited_s: 1, machine_id: 7, session_id: {} }] })))!.waiting[0]).toEqual({ id: "ix3", title: "x", waited_s: 1 });
  });
});
