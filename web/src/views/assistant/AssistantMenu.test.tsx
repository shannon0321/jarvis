// @vitest-environment jsdom
// What becomes of the main conversation, from the menu under its name (ConversationTitle.tsx): what the hub cannot do is not offered,
// and what it would refuse while an answer is on its way waits for the turn.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Session } from "../../lib/types";
import type { MenuItem } from "../../ui/atoms";

const hub = vi.hoisted(() => ({
  calls: [] as { path: string; method?: string; json?: unknown }[],
  error: undefined as Error | undefined,
}));
const toast = vi.hoisted(() => vi.fn());
vi.mock("../../lib/api", async (original) => ({
  ...(await original<typeof import("../../lib/api")>()),
  api: (path: string, init?: { method?: string; json?: unknown }) => {
    hub.calls.push({ path, method: init?.method, json: init?.json });
    if (hub.error) return Promise.reject(hub.error);
    return Promise.resolve(path === "/assistant" ? { machine_id: "example", main: "", conversations: [] } : { ok: true });
  },
}));
vi.mock("../../ui/atoms", async (original) => ({
  ...(await original<typeof import("../../ui/atoms")>()),
  toast,
}));

const navigate = vi.hoisted(() => vi.fn());
vi.mock("../../lib/router", async (orig) => ({ ...(await orig<typeof import("../../lib/router")>()), navigate }));

import { forgetMainCleared } from "../../lib/main-clear";
import { getState, reset } from "../../lib/store";
import { getToasts } from "../../lib/toast";
import { useMainActions } from "./AssistantChat";

const MAIN = "example-main";
const SESSION = { machine_id: "example", session_id: MAIN, title: "Example chat", assistant: true, status: "idle" } as Session;
let root: Root;
let items: MenuItem[] = [];
let info = "";
function Probe({ session }: { session: Session }) {
  const menu = useMainActions(session);
  items = menu.items;
  info = menu.info();
  return null;
}
function render(session: Session) {
  act(() => root.render(<Probe session={session} />));
}
const keys = () => items.map((item) => item.key);
const row = (key: string) => items.find((item) => item.key === key);
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

beforeEach(() => {
  reset();
  hub.calls.length = 0;
  hub.error = undefined;
  root = createRoot(document.createElement("div"));
  navigate.mockClear();
  toast.mockClear();
  Object.assign(getState(), {
    features: ["assistant_compact", "assistant_main_new", "assistant_main_clear"],
    assistant: { machine_id: "example", main: MAIN, leaders: ["example-direction"], conversations: [] },
  });
});
afterEach(() => {
  act(() => root.unmount());
  forgetMainCleared();
  reset();
});

describe("the main conversation's menu", () => {
  it("has one word for each thing, and on hover what becomes of the conversation", () => {
    render(SESSION);
    expect(items.map((item) => [item.key, item.label])).toEqual([["newmain", "新建主对话…"], ["compact", "压缩"], ["clear", "清空"]]);
    expect(items.every((item) => item.tip && !item.detail && !item.disabled)).toBe(true);
  });

  it("offers what the hub can do", () => {
    getState().features = ["assistant_compact"];
    render(SESSION);
    expect(keys()).toEqual(["compact"]);
    getState().features = [];
    render({ ...SESSION });
    expect(keys()).toEqual([]);
  });

  it("holds New and Compact until the turn ends, for the hub refuses both; Clear says it stops the answer", () => {
    render({ ...SESSION, status: "working" });
    for (const key of ["newmain", "compact"]) expect(row(key)).toMatchObject({ disabled: true, detail: "等这一轮结束" });
    expect(row("clear")?.disabled).toBeFalsy();
    expect(row("clear")?.detail).toContain("停下现在的回答");
    render({ ...SESSION, compaction: { state: "running", started_at: "2026-11-01T10:00:00Z" } });
    expect(row("compact")).toMatchObject({ disabled: true, detail: "正在压缩上下文…" });
  });

  it("puts everything the details say in one text to copy", () => {
    render(SESSION);
    expect(info).toContain(MAIN);
    expect(info).toContain("example");
  });
});

describe("Compact context", () => {
  it("asks the hub, and says so to the page", async () => {
    render(SESSION);
    const requested = vi.fn();
    window.addEventListener("persona:compact-requested", requested);
    try {
      await act(async () => { row("compact")!.onSelect?.(); });
      expect(hub.calls).toEqual([{ path: `/assistant/conversations/${MAIN}/compact`, method: "POST", json: { machine_id: "example" } }]);
      expect((requested.mock.calls[0][0] as CustomEvent).detail).toEqual({ mid: "example", sid: MAIN });
    } finally {
      window.removeEventListener("persona:compact-requested", requested);
    }
  });

  it("passes the hub's refusal through to the error toast", async () => {
    const error = "Answering; wait for this reply.";
    hub.error = new Error(error);
    render(SESSION);
    await act(async () => { row("compact")!.onSelect?.(); });
    expect(toast).toHaveBeenCalledWith(expect.stringContaining(error), "error");
  });
});

describe("Clear context", () => {
  it("clears at once, with no confirmation, then says where the old conversation is and opens it there", async () => {
    render(SESSION);
    await act(async () => { row("clear")!.onSelect?.(); });
    expect(hub.calls).toContainEqual({ path: "/assistant/main/clear", method: "POST", json: { expect: MAIN } });
    expect(navigate).toHaveBeenCalledWith({ name: "persona" });
    const said = getToasts().at(-1)!;
    expect(said.text).toBe("已清空，旧对话在已归档");
    expect(said.action?.label).toBe("查看");
    said.action!.run();
    expect(navigate).toHaveBeenLastCalledWith(expect.objectContaining({ name: "agent-archives" }));
  });
});
