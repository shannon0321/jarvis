// @vitest-environment jsdom
// An open chat on a paging hub reads its row again only for a sessions_list hint about it (#6685): every other
// session's change used to cost one exact lookup per hint.
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useChildSessions } from "./use-child-sessions";
import { useRuntimeSession } from "./runtime-session";
import { connect, reset } from "./store";
import type { Session } from "./types";

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  constructor(public url: string) { Socket.last = this; }
  send() {}
  close() { this.readyState = 3; }
  push(value: unknown) { this.onmessage?.({ data: JSON.stringify(value) }); }
}
const open: Session = { machine_id: "demo", session_id: "open", title: "Open chat", cwd: "/demo", status: "idle", state: "idle" };
let lookups: number;
let indexAt: string;

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  vi.useFakeTimers();
  lookups = 0;
  indexAt = "r1";
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("localStorage", { getItem: () => "demo-token", setItem: () => {}, removeItem: () => {} });
  vi.stubGlobal("fetch", vi.fn(async (path: string) => {
    const url = new URL(path, "http://demo");
    if (url.pathname.endsWith("/api/v1/sessions") && url.searchParams.get("session_id") === "open") {
      lookups++;
      return Response.json({ sessions: [open], remove: [], total: 1, has_more: false, revision: indexAt });
    }
    if (url.pathname.endsWith("/api/v1/sessions")) {
      return Response.json({ sessions: [], remove: [], total: 0, has_more: false, revision: indexAt,
        counts: { total: 0, revision: indexAt, machine: {}, project: {}, group: {}, state: {} } });
    }
    if (url.pathname.endsWith("/agents/display-settings")) return Response.json({ show_botmux: true, configured: true });
    return Response.json({});
  }));
});
afterEach(() => { reset(); vi.useRealTimers(); vi.unstubAllGlobals(); });
const settle = () => act(() => vi.advanceTimersByTimeAsync(200));

describe("an open chat and sessions_list hints", () => {
  it("bounds one minute of hints with a chat, its panel and an embedded side chat", async () => {
    connect();
    Socket.last.push({ type: "hello", features: ["sessions_list", "sessions_lookup", "sessions_agents_only", "sessions_hierarchy", "sessions_page_counts"] });
    await settle();
    function Probe({ panel }: { panel: boolean }) {
      useRuntimeSession("demo", "open");
      useChildSessions("demo", "open", true);
      useChildSessions("demo", "open", true, panel);
      useChildSessions("demo", "side", true, panel, "open");
      return null;
    }
    const root = createRoot(document.createElement("div"));
    const reads = () => vi.mocked(fetch).mock.calls.map(([url]) => new URL(String(url), "http://demo"))
      .filter((url) => url.pathname.endsWith("/sessions")).map((url) => url.searchParams);
    try {
      await act(async () => root.render(createElement(Probe, { panel: true })));
      await settle();
      expect(reads().filter((q) => q.has("parent_session_id"))).toHaveLength(1);
      vi.mocked(fetch).mockClear();
      for (let i = 1; i <= 60; i++) {
        indexAt = `r${i + 1}`;
        Socket.last.push({ type: "sessions_list", revision: indexAt, since: `r${i}`, changed: [["demo", "open"]] });
        // Stop just before the next minute. Its first tick delivers the trailing read.
        await act(() => vi.advanceTimersByTimeAsync(i === 60 ? 999 : 1_000));
      }
      const minute = reads();
      const children = minute.filter((q) => q.has("parent_session_id"));
      expect({ total: minute.length, children: children.length }).toEqual({ total: 60, children: 15 });
      expect(children.every((q) => q.get("parent_session_id") === "open" && q.has("since") && !q.has("with_counts"))).toBe(true);
      await act(async () => root.render(createElement(Probe, { panel: false })));
      await act(() => vi.advanceTimersByTimeAsync(5000));
      expect(reads().filter((q) => q.has("parent_session_id"))).toHaveLength(16);
    } finally { act(() => root.unmount()); }
  });

  it("holds hidden child hints and releases the transport with its final reader", async () => {
    connect();
    Socket.last.push({ type: "hello", features: ["sessions_list", "sessions_hierarchy"] });
    await settle();
    const Probe = () => { useChildSessions("demo", "open", true); return null; };
    const root = createRoot(document.createElement("div"));
    const visibility = vi.spyOn(document, "visibilityState", "get");
    const children = () => vi.mocked(fetch).mock.calls.filter(([url]) => String(url).includes("parent_session_id=open"));
    try {
      await act(async () => root.render(createElement(Probe)));
      await settle();
      expect(children()).toHaveLength(1);
      visibility.mockReturnValue("hidden");
      for (let i = 0; i < 5; i++) Socket.last.push({ type: "sessions_list" });
      await act(() => vi.advanceTimersByTimeAsync(5_000));
      expect(children()).toHaveLength(1);
      visibility.mockReturnValue("visible");
      document.dispatchEvent(new Event("visibilitychange"));
      await settle();
      expect(children()).toHaveLength(2);
      Socket.last.push({ type: "sessions_list" });
      await settle();
      await act(async () => root.render(null));
      await act(() => vi.advanceTimersByTimeAsync(5_000));
      expect(children()).toHaveLength(2);
    } finally { visibility.mockRestore(); act(() => root.unmount()); }
  });

  it("bounds repeated per-task hints, shares the list reads and delivers the trailing detail", async () => {
    connect();
    Socket.last.push({ type: "hello", features: ["sessions_list", "sessions_lookup", "sessions_agents_only", "sessions_hierarchy", "sessions_page_counts"] });
    await settle();
    const Probe = () => { useRuntimeSession("demo", "open"); return null; };
    const root = createRoot(document.createElement("div"));
    try {
      await act(async () => root.render(createElement(Probe)));
      await settle();
      const count = (path: string) => vi.mocked(fetch).mock.calls.filter(([url]) => String(url).split("?")[0].endsWith(path)).length;
      for (let i = 1; i <= 372; i++) {
        indexAt = `r${i + 1}`;
        Socket.last.push({ type: "sessions_list", revision: indexAt, since: `r${i}`, changed: [["demo", "open"]] });
        await act(() => vi.advanceTimersByTimeAsync(160));
      }
      await act(() => vi.advanceTimersByTimeAsync(3000));
      expect(lookups).toBeGreaterThan(1);
      expect(lookups).toBeLessThanOrEqual(33);
      expect(count("/sessions")).toBeLessThanOrEqual(100);
      expect(count("/agents/display-settings")).toBeGreaterThan(0);
      expect(count("/agents/display-settings")).toBeLessThanOrEqual(4);
      const before = lookups;
      Socket.last.push({ type: "sessions_list", revision: indexAt });
      await act(() => vi.advanceTimersByTimeAsync(3000));
      expect(lookups).toBe(before);
    } finally { act(() => root.unmount()); }
  });

  it("asks for the changed rows, and reads its row only when a hint names it or cannot say", async () => {
    connect();
    expect(new URL(Socket.last.url).searchParams.get("features")?.split(",")).toContain("sessions_list_changes");
    Socket.last.push({ type: "hello", features: ["sessions_list", "sessions_lookup"] });
    await settle();
    const Probe = () => { useRuntimeSession("demo", "open"); return null; };
    const root = createRoot(document.createElement("div"));
    try {
      await act(async () => root.render(createElement(Probe)));
      await settle();
      expect(lookups).toBe(1);

      // ten other sessions change, one hint each, in an unbroken chain from the revision the answer stands at
      for (let i = 1; i <= 10; i++) {
        indexAt = `r${i + 1}`;
        Socket.last.push({ type: "sessions_list", revision: indexAt, since: `r${i}`, changed: [["demo", `other-${i}`]] });
        await settle();
      }
      expect(lookups).toBe(1);

      // this chat changes
      indexAt = "r12";
      Socket.last.push({ type: "sessions_list", revision: "r12", since: "r11", changed: [["demo", "other-11"], ["demo", "open"]] });
      await settle();
      expect(lookups).toBe(2);

      // a gap in the chain (a hint this page missed or a change no hint listed), then a hint without the fields
      indexAt = "r14";
      Socket.last.push({ type: "sessions_list", revision: "r14", since: "r13", changed: [["demo", "other-12"]] });
      await act(() => vi.advanceTimersByTimeAsync(2_000));
      expect(lookups).toBe(3);
      indexAt = "r15";
      Socket.last.push({ type: "sessions_list", revision: "r15" });
      await act(() => vi.advanceTimersByTimeAsync(2_000));
      expect(lookups).toBe(4);
      // and back in the chain
      Socket.last.push({ type: "sessions_list", revision: "r16", since: "r15", changed: [["other-machine", "open"]] });
      await settle();
      expect(lookups).toBe(4);
    } finally {
      act(() => root.unmount());
    }
  });

  it("reads the current chat when a chained hint carries a malformed session ID", async () => {
    connect();
    Socket.last.push({ type: "hello", features: ["sessions_list", "sessions_lookup"] });
    await settle();
    const Probe = () => { useRuntimeSession("demo", "open"); return null; };
    const root = createRoot(document.createElement("div"));
    try {
      await act(async () => root.render(createElement(Probe)));
      await settle();
      expect(lookups).toBe(1);
      Socket.last.push({ type: "sessions_list", revision: "r2", since: "r1", changed: [["demo", "other"]] });
      await settle();
      expect(lookups).toBe(1);

      indexAt = "r3";
      Socket.last.push({ type: "sessions_list", revision: "r3", since: "r2", changed: [["demo", "other"], ["demo", 5]] });
      await settle();
      expect(lookups).toBe(2);
      Socket.last.push({ type: "sessions_list", revision: "r4", since: "r3", changed: [["demo", "other"]] });
      await settle();
      expect(lookups).toBe(2);
    } finally { act(() => root.unmount()); }
  });
});
