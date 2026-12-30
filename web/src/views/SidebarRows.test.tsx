// @vitest-environment jsdom
// The rows of the left column one by one: Main's, and an Agent's: its mark in every state, its tip, and what a push draws again.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
});
const ends = vi.hoisted(() => [] as string[]);
vi.mock("../lib/row-line", async (load) => {
  const real = await load<typeof import("../lib/row-line")>();
  return { ...real, rowEnd: (...a: Parameters<typeof real.rowEnd>) => (ends.push(a[0].session_id), real.rowEnd(...a)) };
});
import { t } from "../i18n";
import { markRead, resetAgents } from "../lib/agents";
import { storeValue } from "../lib/compatibility";
import { resetSessionAlertViews } from "../lib/session-list-state";
import { stateName } from "../lib/state-labels";
import { ariaKeyshortcuts, BINDINGS } from "../lib/shortcuts";
import { markResultSeen, reset, upsertSession } from "../lib/store";
import { set } from "../lib/store-state";
import type { Todo } from "../lib/todos";
import type { Session } from "../lib/types";
import { AgentList } from "./agents/AgentList";
import { MissionProvider } from "./cockpit/mission-context";
import { AgentRow, PersonaRow, SessionRow } from "./SidebarRows";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const NOW = Date.now(), ago = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();
const agent = (over: Partial<Session> = {}): Session => ({ machine_id: "m1", session_id: "s1", title: "改发布脚本", cwd: "/work/app", status: "idle", state: "idle", started_at: ago(90), updated_at: ago(44), ...over });

let host: HTMLDivElement, root: Root;
const go = () => () => {}, onMenu = () => {};
const show = async (over: Partial<Session> = {}, props: Partial<Parameters<typeof SessionRow>[0]> = {}) => {
  await act(async () => root.render(<SessionRow s={agent(over)} active={false} go={go} onMenu={onMenu} place="Dev box · app" {...props} />));
  return host.querySelector("a")!;
};
const state = () => host.querySelector("[data-state]")?.getAttribute("data-state");
beforeEach(() => {
  ends.length = 0;
  localStorage.clear();
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  resetSessionAlertViews();
  resetAgents();
  vi.unstubAllGlobals();
});

describe("an Agent's mark", () => {
  it.each<[string, Partial<Session>, string]>([
    ["at work", { state: "working", status: "working" }, "working"],
    ["asks the owner", { state: "needs_you", status: "needs_you" }, "needs_you"],
    ["finished, and nobody has looked", { state: "unread" }, "unread"],
    ["finished just now, seen as far as its state goes", { work: { phase: "done", just_finished: true } }, "just_finished"],
    ["finished after the owner last looked", { status: "done", work: { phase: "done" }, seen_at: ago(80) }, "unopened"],
    ["asked something in words", { awaits_reply: true }, "awaits_reply"],
    ["waits for its own commands", { state: "working", status: "working", waiting: true, background_waiting: true } as Partial<Session>, "waiting"],
    ["rests", {}, "idle"],
    ["not running", { state: "offline", status: "offline" }, "offline"],
    ["stopped by a usage limit: that is a wait", { state: "unread", turn_error: "limit", turn_error_kind: "usage_limit", turn_error_resets_at: ago(-90) }, "waiting"],
    ["cut off, with its task still open", { state: "offline", status: "offline", todo: { id: "t", title: "Release" }, turn_error: "boom" }, "ended_unexpectedly"],
    ["cut off, and nothing hangs on it", { state: "offline", status: "offline", turn_error: "boom" }, "offline"],
  ])("%s", async (_, over, mark) => {
    await show(over);
    expect(state()).toBe(mark);
    expect(host.querySelectorAll("[data-state]")).toHaveLength(1);
  });

  it("distinguishes standing by after a turn from an empty session and a disconnected computer", async () => {
    const dot = async (session: Partial<Session>, away = false) => {
      const row = await show(session, { away });
      const mark = row.querySelector<HTMLElement>(".status-mark")!;
      return [mark.dataset.shape, mark.style.getPropertyValue("--mark-color"), mark.getAttribute("aria-label")];
    };
    const finished = { agent: "codex", completed_at: ago(3), seen_at: ago(2) };
    const reaped = { ...finished, status: "offline", capabilities: { stop_cause: "idle" } };
    const read = ["blank", "var(--status-idle)", t("cockpit.turn_finished")];
    expect(await dot({ ...finished, agent: "agy" })).toEqual(read);
    expect(await dot(finished)).toEqual(read);
    expect(await dot(reaped)).toEqual(read);
    expect(await dot({ ...reaped, state: "unread", seen_at: ago(4) })).toEqual(["dot", "var(--status-unread)", stateName("unread")]);
    expect(await dot(reaped, true)).toEqual(["ring", "var(--status-offline)", null]);
    expect(await dot({ awaiting_first_message: true })).toEqual(["dot", "var(--status-idle)", stateName("not_started")]);
    expect(await dot({ completed_at: ago(3) }, true)).toEqual(["ring", "var(--status-offline)", null]);
  });

  it.each(["main", "agent"])("clears the %s dot for the observed turn only", async (kind) => {
    const turn = agent({ assistant: kind === "main", session_id: kind, state: "unread", status: "done", completed_at: ago(3) });
    const draw = async (s: Session) => {
      const go = () => (event: React.MouseEvent) => { event.preventDefault(); markResultSeen(s); };
      await act(async () => root.render(kind === "main"
        ? <PersonaRow main={s} active={false} seen={false} go={go} />
        : <SessionRow s={s} active={false} go={go} onMenu={onMenu} place="" />));
    };
    const dot = () => host.querySelector('.status-mark[data-state="unread"]');
    await draw(turn);
    expect(dot()?.matches('span[data-shape="dot"]:empty')).toBe(true);
    await act(async () => host.querySelector("a")!.click());
    expect(dot()).toBeNull();
    expect(host.querySelector('[style*="--green"]')).toBeNull();
    await draw({ ...turn, completed_at: ago(1) });
    expect(dot()).toBeTruthy();
  });

  it("is no alarm any more once its task is closed, or it was opened", async () => {
    const cut = { state: "offline", status: "offline", todo: { id: "t", title: "Release" }, turn_error: "boom" } as Partial<Session>;
    await show(cut);
    expect(state()).toBe("ended_unexpectedly");
    act(() => set({ todos: [{ id: "t", title: "Release", created_at: ago(90), updated_at: ago(1), done_at: ago(1) } as Todo] }));
    expect(state()).toBe("offline");
    act(() => set({ todos: [] }));
    expect(state()).toBe("ended_unexpectedly");
    await show(cut, { active: true });
    await show(cut);
    expect(state()).toBe("offline");
  });
});

describe("what else there is to know of an Agent", () => {
  it("is in its tip: where it works, its task by another name, why it stands, words of yours that wait", async () => {
    storeValue("draft:m1/s1", "再看一眼");
    const row = await show({ state: "needs_you", status: "needs_you", attention_reason: "等你确认发布", last_text: "都改好了", todo: { id: "t", title: "发布 2.18" } });
    expect(row.title.split("\n")).toEqual(["改发布脚本", "Dev box · app", "待办：发布 2.18", "等你确认发布", "草稿：再看一眼"]);
    // and none of it on the row
    expect(row.textContent).toBe("改发布脚本");
  });

  it("does not say its task's name twice, and says whose supervisor it is", async () => {
    expect((await show({ state: "working", status: "working", todo: { id: "t", title: "改发布脚本" } })).title.split("\n")).toEqual(["改发布脚本", "Dev box · app", "工作中"]);
    act(() => set({ todos: [{ id: "t", title: "发布 2.18", created_at: ago(90), updated_at: ago(1), agents: [{ machine_id: "m1", session_id: "s1", linked_at: ago(80), source: "leader" }] } as unknown as Todo] }));
    expect((await show({ todo_role: "leader" })).title).toContain("督办：发布 2.18");
  });
});

it("shows a single personal Agent dot for unread messages and drops it after a read", async () => {
  const row = { id: "ex:one", sessionKey: "one", provider: "example", source: "example", title: "Notes", rankTimeMs: NOW, canSend: true };
  const render = (unreadCount: number, rankTimeMs = NOW) => act(async () => root.render(
    <AgentRow s={{ ...row, unreadCount, rankTimeMs }} active={false} go={go} onMenu={onMenu} />));
  await render(7);
  expect(host.querySelectorAll('span[data-state="unread"][data-shape="dot"]:empty')).toHaveLength(1);
  expect(host.textContent).not.toContain("7");
  await act(async () => markRead(row.id, { ...row, unreadCount: 7 }));
  expect(state()).toBeUndefined();
  await render(0);
  expect(state()).toBeUndefined();
  await render(1, NOW + 1);
  expect(state()).toBe("unread");
});

describe("Main's row", () => {
  const main = agent({ session_id: "main", assistant: true, state: "working", status: "working" });
  const draw = (active: boolean, seen = active) => act(async () => root.render(<MissionProvider><PersonaRow active={active} seen={seen} go={go} main={main} chord={BINDINGS.persona} /></MissionProvider>));
  it("says how it stands only while it is not on the screen", async () => {
    await draw(false);
    const row = host.querySelector("a")!;
    expect([row.getAttribute("href"), row.textContent, state()]).toEqual(["/", "主对话", "working"]);
    expect(row.getAttribute("aria-keyshortcuts")).toBe(ariaKeyshortcuts(BINDINGS.persona!));
    await draw(true);
    expect([row.getAttribute("aria-current"), state()]).toEqual(["page", undefined]);
    // open, and under this column
    await draw(true, false);
    expect([row.getAttribute("aria-current"), state()]).toEqual(["page", "working"]);
  });
});

it("draws again only the row that a push changed, and the two that the lit one moves between", async () => {
  const many = Array.from({ length: 6 }, (_, i) => agent({ session_id: `s${i}`, title: `Agent ${i}`, started_at: ago(90 + i) }));
  let open = "";
  const draw = () => act(async () => { root.render(<AgentList activeKey={open} go={go} />); });
  act(() => set({ loaded: true, conn: "online", machines: [{ id: "m1", name: "Dev box", online: true }], sessions: { m1: many } }));
  await draw();
  ends.length = 0;
  await act(async () => { upsertSession({ ...many[2]!, updated_at: ago(1) }); });
  expect([...new Set(ends)]).toEqual(["s2"]);
  open = "s:m1/s4";
  await draw();
  ends.length = 0;
  open = "s:m1/s1";
  await draw();
  expect([...new Set(ends)].sort()).toEqual(["s1", "s4"]);
});
