// @vitest-environment jsdom
// "Computer control" on a Mac's page: the switch that turns computer use on for the hub asks first.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
// api() reads the token from localStorage, which this jsdom has none of
vi.hoisted(() => {
  const kept = new Map<string, string>();
  const g = globalThis as unknown as { localStorage: Pick<Storage, "getItem" | "setItem" | "removeItem"> };
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});
// the allowed apps are their own component (and their own requests); only whether they are there is this test's
vi.mock("./AllowedComputerApps", () => ({ AllowedComputerApps: () => <div data-testid="allowed-computer-apps" /> }));
import type { MachineComputer } from "../../lib/computer";
import { ComputerSection } from "./ComputerSection";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let sent: { method: string; path: string; body?: unknown }[] = [];
let host: HTMLDivElement;
let root: Root;
const sw = () => host.querySelector<HTMLButtonElement>('[role="switch"]')!;
const dialog = () => document.body.querySelector('[role="dialog"]');
const dialogButton = (label: string) => [...document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find((b) => b.textContent?.trim() === label)!;
const apps = () => host.querySelector('[data-testid="allowed-computer-apps"]');
const render = (mid: string, computer: MachineComputer) => act(() => root.render(<ComputerSection mid={mid} computer={computer} online />));

beforeEach(() => {
  sent = [];
  vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    sent.push({ method: init?.method ?? "GET", path: String(input).split("?")[0]!, body: init?.body ? JSON.parse(String(init.body)) : undefined });
    return new Promise<Response>(() => {});
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

describe("Computer control first enable", () => {
  it("shows only the switch while computer use is off for the hub, and asks before turning it on", () => {
    render("mac", { enabled: false, plugin_off: true });
    expect(apps()).toBeNull();
    act(() => sw().click());
    expect(dialog()?.textContent).toContain("允许助手操控这台电脑？");
    expect(sent).toHaveLength(0);
    act(() => dialogButton("取消").click());
    expect(dialog()).toBeNull();
    expect(sent).toHaveLength(0);

    act(() => sw().click());
    act(() => dialogButton("允许").click());
    expect(sent).toEqual([{ method: "PUT", path: "/api/v1/machines/mac/computer", body: { enabled: true } }]);
  });

  it("turns on at once, with the allowed apps in sight, when computer use is on already", () => {
    render("mac", { enabled: false });
    expect(apps()).not.toBeNull();
    act(() => sw().click());
    expect(dialog()).toBeNull();
    expect(sent).toEqual([{ method: "PUT", path: "/api/v1/machines/mac/computer", body: { enabled: true } }]);
  });

  it("drops the question when another Mac is shown", () => {
    render("a", { enabled: false, plugin_off: true });
    act(() => sw().click());
    render("b", { enabled: false, plugin_off: true });
    expect(dialog()).toBeNull();
    expect(sent).toHaveLength(0);
  });
});
