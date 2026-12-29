// @vitest-environment jsdom
// The pill over the page once the socket dropped (#2970): its words follow the phase or the cause the page found, a
// click opens the details (why, the next try, since when), "Reconnect now" beside the pill and in the details tries now,
// and Escape or a click elsewhere closes them.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { NO_LINK, type ConnLink } from "../lib/connection";
import type { Conn } from "../lib/store";

const fake = vi.hoisted(() => ({ conn: "offline" as string, link: null as unknown, reconnect: () => {} }));
vi.mock("../lib/store", () => ({
  useStore: <T,>(sel: (s: { conn: string; link: unknown }) => T) => sel({ conn: fake.conn, link: fake.link }),
  reconnectNow: () => fake.reconnect(),
}));

import { ConnectionDetails, ConnectionPill } from "./ConnectionPill";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const now = 1_000_000;
let host: HTMLDivElement;
let root: Root;
const pill = () => host.querySelector<HTMLButtonElement>("[data-connection-pill]")!;
const reconnectButton = () => host.querySelector<HTMLButtonElement>("[data-connection-reconnect]");
const details = () => host.querySelector("[data-connection-details]");

beforeEach(() => {
  fake.conn = "offline";
  fake.link = { ...NO_LINK, nextTry: Date.now() + 4_200, lastOnline: Date.now() - 75_000 } satisfies ConnLink;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("ConnectionPill", () => {
  it("says the phase; a click opens the details with the facts, a second click closes them", () => {
    act(() => root.render(<ConnectionPill />));
    expect(pill().textContent).toBe("连接断开，正在重连…");
    expect(pill().getAttribute("aria-expanded")).toBe("false");
    expect(details()).toBeNull();
    act(() => pill().click());
    expect(pill().getAttribute("aria-expanded")).toBe("true");
    expect(details()?.textContent).toContain("秒后重试");
    expect(details()?.textContent).toContain("上次连上：1 分钟前");
    act(() => pill().click());
    expect(details()).toBeNull();
  });

  it("shows a stopped retry loop even after a timeout, with an action and no countdown", () => {
    fake.link = { ...NO_LINK, paused: true, cause: "timeout" } satisfies ConnLink;
    act(() => root.render(<ConnectionPill />));
    expect(pill().textContent).toBe("已暂停自动重连");
    act(() => pill().click());
    expect(details()?.textContent).not.toMatch(/秒后重试|正在自动重试/);
    expect(reconnectButton()?.textContent).toBe("立即重连");
  });

  it("Escape and a pointerdown outside close the details; one inside does not", () => {
    act(() => root.render(<ConnectionPill />));
    act(() => pill().click());
    act(() => details()!.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true })));
    expect(details()).not.toBeNull();
    act(() => document.body.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true })));
    expect(details()).toBeNull();
    act(() => pill().click());
    act(() => window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })));
    expect(details()).toBeNull();
  });

  it("names the cause the page found, in the pill and in the details", () => {
    fake.link = { ...NO_LINK, cause: "handshake" } satisfies ConnLink;
    act(() => root.render(<ConnectionPill />));
    expect(pill().textContent).toBe("实时连接失败");
    expect(pill().getAttribute("aria-label")).toBe("实时连接失败，查看连接详情");
    act(() => pill().click());
    expect(details()?.textContent).not.toMatch(/WebSocket|hub|代理|隧道/);
    act(() => pill().click());
    fake.link = { ...NO_LINK, cause: "timeout" } satisfies ConnLink;
    act(() => root.render(<ConnectionPill />));
    expect(pill().textContent).toBe("连接超时");
    fake.link = { ...NO_LINK, cause: "signin" } satisfies ConnLink;
    act(() => root.render(<ConnectionPill />));
    expect(pill().textContent).toBe("登录已过期");
    act(() => pill().click());
    expect(details()?.textContent).toContain("请刷新页面重新登录");
    // trying again can never get back in
    expect(reconnectButton()?.textContent).toBe("刷新页面");
    expect(details()?.textContent).not.toContain("立即重连");
  });

  it("立即重连 beside the pill tries at once without opening the details, and ignores taps while it tries", () => {
    vi.useFakeTimers();
    try {
      const reconnect = vi.fn();
      fake.reconnect = reconnect;
      act(() => root.render(<ConnectionPill />));
      const button = reconnectButton()!;
      expect(button.textContent).toBe("立即重连");
      act(() => button.click());
      expect(reconnect).toHaveBeenCalledTimes(1);
      expect(details()).toBeNull();
      expect(button.disabled).toBe(true);
      act(() => button.click());
      expect(reconnect).toHaveBeenCalledTimes(1);
      act(() => void vi.advanceTimersByTime(900));
      expect(button.disabled).toBe(false);
      act(() => button.click());
      expect(reconnect).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
    }
  });

  it("online: no 立即重连 beside the pill", () => {
    fake.conn = "online";
    act(() => root.render(<ConnectionPill />));
    expect(reconnectButton()).toBeNull();
  });

  it("a restarting hub has its own words and a breathing dot", () => {
    fake.conn = "offline";
    fake.link = { ...NO_LINK, restarting: true };
    act(() => root.render(<ConnectionPill />));
    expect(pill().textContent).toBe("正在更新…");
    const dot = pill().querySelector("span[aria-hidden]") as HTMLElement;
    expect(dot.className).toContain("bg-orange");
    expect(dot.style.animation).toContain("breathe");
  });
});

describe("ConnectionDetails", () => {
  const render = (conn: Conn, link: ConnLink) => act(() => root.render(<ConnectionDetails conn={conn} link={link} now={now} />));

  it("立即重连 tries now and shows that it is trying", () => {
    const reconnect = vi.fn();
    fake.reconnect = reconnect;
    render("offline", { ...NO_LINK, nextTry: now + 4_200, lastOnline: now - 12_000 });
    expect(details()?.textContent).toContain("5 秒后重试");
    expect(details()?.textContent).toContain("上次连上：12 秒前");
    const button = details()!.querySelector("button")!;
    expect(button.textContent).toContain("立即重连");
    act(() => button.click());
    expect(reconnect).toHaveBeenCalledTimes(1);
    expect(button.disabled).toBe(true); // busy: a spinner while it tries
  });

  it("online: no facts and no 立即重连", () => {
    render("online", { ...NO_LINK, nextTry: now + 1_000 });
    expect(details()?.querySelector("button")).toBeNull();
    expect(details()?.querySelector("ul")).toBeNull();
  });
});
