// @vitest-environment jsdom
// The head of the left column: the current assistant, its menu with the pages, and the roster where there are several (status, where each
// runs, what waits there, the default tagged, the current one checked), switching, an installing one's install commands, and the
// product in its place without a roster.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

const hub = vi.hoisted(() => ({ calls: [] as { path: string; method: string; json?: unknown }[], roster: null as unknown, error: null as unknown }));
vi.mock("../lib/api", async (orig) => ({
  ...(await orig<typeof import("../lib/api")>()),
  api: (path: string, init?: { method?: string; json?: unknown }) => {
    const method = init?.method ?? "GET";
    hub.calls.push({ path, method, json: init?.json });
    if (path === "/managers") return hub.error ? Promise.reject(hub.error) : Promise.resolve(hub.roster);
    if (path === "/managers/m-3/code") return Promise.resolve({ code: "mi_again", expires_at: soon(10) });
    return Promise.resolve({});
  },
}));
const toast = vi.fn();
vi.mock("../ui/atoms", async (original) => ({ ...(await original<typeof import("../ui/atoms")>()), toast: (...args: unknown[]) => toast(...args) }));
const navigate = vi.fn();
vi.mock("../lib/router", async (original) => ({ ...(await original<typeof import("../lib/router")>()), navigate: (...args: unknown[]) => navigate(...args) }));

import { t } from "../i18n";
import { ApiError } from "../lib/api";
import { parse } from "../lib/router";
import { chooseManager, noteShownIdentity, pickedName, resetManagerChoice, shownManager } from "../lib/manager-choice";
import { loadRoster, resetRoster, setRoster, type ManagerList } from "../lib/managers";
import { connect, flushPushes, getState, patchAssistant, reset } from "../lib/store";
import type { Interaction, Session } from "../lib/types";
import { needsYouLabel } from "../lib/needs-you";
import type { Todo } from "../lib/todos";
import { loadPages } from "../lib/lazy-page";
import { AssistantSwitcher } from "./AssistantSwitcher";
import type { NavPage } from "./SidebarParts";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
// The install code is a lazy dialog: its chunk is loaded before the clicks that open it
beforeAll(() => loadPages(), 60_000);

function soon(min: number) {
  return new Date(Date.now() + min * 60_000).toISOString();
}
const ROSTER: ManagerList = {
  default: "assistant",
  managers: [
    { id: "assistant", name: "助手", online: true, default: true, builtin: true, host: "server", inbox_needs_you: 1 },
    { id: "m-1", name: "工作", online: true, host: "MacBook", inbox_needs_you: 2 },
    { id: "m-2", name: "家里", online: false, host: "NAS", last_seen: new Date(Date.now() - 3 * 3600_000).toISOString() },
    { id: "m-3", name: "测试", online: false, installing: soon(7.2) },
  ],
};

class FakeSocket {
  static OPEN = 1;
  static last: FakeSocket;
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  constructor() {
    FakeSocket.last = this;
  }
  send() {}
  close() {
    this.readyState = 3;
  }
}

const PAGES: NavPage[] = [{ k: "inbox", to: { name: "inbox" }, icon: "inbox", label: t("sidebar.nav_inbox") }, { k: "settings", to: { name: "settings" }, icon: "gear", label: t("sidebar.nav_settings") }];
let root: Root;
let host: HTMLDivElement;
const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
};
const render = async () => {
  act(() => root.render(<AssistantSwitcher pages={PAGES} route={parse(location.pathname)} phase="online" online={2} total={3} />));
  await flush();
};
const head = () => host.querySelector<HTMLButtonElement>("[data-assistant-switcher]")!;
const open = async () => {
  await act(async () => head().click());
  await flush();
};
const rows = () => [...document.body.querySelectorAll<HTMLElement>("[role=menuitemradio], [role=menuitem]")];
const expectDescribedStatus = (text: string) => {
  const id = head().getAttribute("aria-describedby");
  expect(id).toBeTruthy();
  const line = document.getElementById(id!);
  expect(line).not.toBeNull();
  expect(head().contains(line!)).toBe(true);
  expect(line!.textContent).toBe(text);
};
const dot = (el: Element) => el.querySelector("[data-menu-waiting]");
const row = (name: string) => rows().find((r) => r.textContent?.includes(name))!;
const choose = async (name: string) => {
  await act(async () => row(name).click());
  await flush();
};

beforeEach(() => {
  hub.calls = [];
  hub.roster = ROSTER;
  hub.error = null;
  toast.mockClear();
  navigate.mockClear();
  resetManagerChoice();
  setRoster(ROSTER);
  // one agent of 工作 waits (a card), none of the others
  Object.assign(getState(), {
    interactions: [{ id: "x1", manager: "m-1", machine_id: "mac", session_id: "s1", kind: "question" } as Interaction],
    sessions: { mac: [{ machine_id: "mac", session_id: "s1", manager: "m-1", state: "needs_you" } as Session] },
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  document.body.innerHTML = "";
  reset();
  resetRoster();
  resetManagerChoice();
});

describe("the sidebar's assistant switcher", () => {
  it("is the current assistant by name, and a mark when another one has something waiting", async () => {
    await render();
    expect(head().textContent).toBe("助手");
    // in order it carries no mark of its own
    expect(head().querySelector("[data-avatar-status]")).toBeNull();
    expect(head().querySelector("[data-avatar-waiting]")).not.toBeNull();
    expect(head().getAttribute("aria-label")).toBe("助手。别的助手有事要你处理");
    // on 工作 itself: what waits is its own (its pages count it), and the default's one inbox item is another's
    act(() => chooseManager("m-1"));
    await flush();
    expect(head().textContent).toMatch(/工作$/);
    expect(head().querySelector("[data-avatar-waiting]")).not.toBeNull();
  });

  it("lists every assistant: status and where, the default tagged, the current checked, a dot at the others something waits at", async () => {
    await render();
    await open();
    const radios = [...document.body.querySelectorAll<HTMLElement>("[role=menuitemradio]")];
    expect(radios.map((r) => r.getAttribute("aria-checked"))).toEqual(["true", "false", "false"]);
    expect(radios[0].textContent).toContain("助手默认");
    expect(radios[0].textContent).toContain("在线 · server");
    // 工作: one agent waiting and two inbox items. A dot: how many, its own page says, and counts another way
    expect(dot(radios[1])?.getAttribute("aria-label")).toBe(needsYouLabel());
    expect(radios[1].textContent).not.toMatch(/\d/);
    expect(dot(radios[0])).toBeNull();
    expect(dot(radios[2])).toBeNull();
    expect(radios[2].textContent).toContain("离线 · 最后同步于");
    expect(row("测试").textContent).toContain("安装中 · 码 7 分钟后过期");
  });

  it("marks one whose only waiting thing is a task for the user to decide", async () => {
    Object.assign(getState(), { interactions: [], sessions: {} });
    setRoster({ ...ROSTER, managers: ROSTER.managers.map(({ inbox_needs_you: _n, ...m }) => m) });
    const decide = { id: "t1", title: "Pick a vendor", manager: "m-1", view: { section: "needs_you", reason: "owner_decides" } } as unknown as Todo;
    Object.assign(getState(), { todos: [{ ...decide, view: { ...decide.view!, section: "working" } }] });
    await render();
    expect(head().querySelector("[data-avatar-waiting]")).toBeNull();
    act(() => root.unmount());
    root = createRoot(host);
    Object.assign(getState(), { todos: [decide] });
    await render();
    expect(head().querySelector("[data-avatar-waiting]")).not.toBeNull();
    await open();
    expect(dot(row("工作"))).not.toBeNull();
    // its own page says so once it is shown: no dot at the current one, none at the head
    await choose("工作");
    expect(head().querySelector("[data-avatar-waiting]")).toBeNull();
  });

  it("leaves out the built-in assistant while it is hidden, still counting it, and goes back to the default from it (#9055)", async () => {
    const hidden: ManagerList = {
      default: "m-1",
      managers: ROSTER.managers.map((m) =>
        m.id === "assistant" ? { ...m, default: false, hide: true, hidden: true } : m.id === "m-1" ? { ...m, default: true } : m,
      ),
    };
    act(() => chooseManager("assistant")); // picked before it was hidden
    hub.roster = hidden;
    act(() => setRoster(hidden));
    expect(shownManager()).toBe("m-1");
    await render();
    await open();
    const radios = [...document.body.querySelectorAll<HTMLElement>("[role=menuitemradio]")];
    expect(radios).toHaveLength(2);
    expect(radios.some((r) => r.textContent?.includes("助手"))).toBe(false);
    expect(radios[1].textContent).toContain("家里");
    // the hidden one still runs: the Default tag still goes by every installed assistant
    expect(radios[0].textContent).toContain("工作默认");
    expect(radios[0].getAttribute("aria-checked")).toBe("true");
  });

  it("switches the whole app to the one picked, and leaves another assistant's page for its own", async () => {
    history.replaceState(null, "", "/s/mac/s9");
    await render();
    await open();
    await choose("工作");
    expect(shownManager()).toBe("m-1");
    expect(navigate).toHaveBeenCalledWith({ name: "persona" });
    expect(toast).toHaveBeenCalledWith("已切换到工作", "ok");
    expect(head().textContent).toContain("工作");
    // an offline one can be picked too: its pages show what was last read
    await open();
    await choose("家里");
    expect(shownManager()).toBe("m-2");
    expect(head().querySelector("[data-avatar-status=grey]")).not.toBeNull();
  });

  it("shows an installing assistant's install code instead of switching to it", async () => {
    await render();
    await open();
    await choose("测试");
    expect(shownManager()).toBe("assistant");
    expect(hub.calls.find((c) => c.path === "/managers/m-3/code")?.method).toBe("POST");
    expect(document.body.textContent).toContain("安装「测试」");
    expect(document.body.textContent).toContain("mi_again");
  });

  it("has the pages and the assistant's own profile in its menu; one assistant is no list to choose from", async () => {
    const left = vi.fn();
    setRoster({ default: "assistant", managers: [ROSTER.managers[0]] });
    act(() => root.render(<AssistantSwitcher pages={PAGES} route={{ name: "inbox" }} phase="online" online={2} total={3} onNavigate={left} />));
    await flush();
    expect(head().textContent).toBe("助手");
    expect(head().getAttribute("data-assistant-switcher")).toBe("assistant");
    // The default assistant's head is the look's face, not the first-letter disc (#6401).
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
    expect(head().querySelector("[data-avatar-status], [data-avatar-waiting]")).toBeNull();
    await open();
    expect(rows().map((r) => r.textContent)).toEqual(["收件箱", "设置", "助手资料"]);
    await choose("设置");
    expect(navigate).toHaveBeenLastCalledWith({ name: "settings" });
    await open();
    await choose("助手资料");
    expect(navigate).toHaveBeenLastCalledWith({ name: "profile" });
    // the drawer it is in goes with it
    expect(left).toHaveBeenCalledTimes(2);
  });

  it("shows a renamed sole assistant's identity even when it is not built in and is offline", async () => {
    setRoster({ default: "m-only", managers: [{ id: "m-only", name: "Home helper", online: false }] });
    await render();
    expect(head().textContent).toContain("Home helper");
    expect(head().textContent).toContain("离线");
    expect(head().textContent).not.toContain("Persona");
    expect(head().getAttribute("data-assistant-switcher")).toBe("m-only");
    // It is the roster's default, so its head is the look's face even with a custom name (#6401).
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
    expect(head().querySelector("svg")).not.toBeNull();
    expect(head().querySelector("[data-avatar-status=grey]")).not.toBeNull();
    expectDescribedStatus("离线");
  });

  it("shows one installed and one installing assistant in the roster, still without a dot", async () => {
    setRoster({ default: "assistant", managers: [ROSTER.managers[0], ROSTER.managers[3]] });
    await render();
    expect(head().textContent).toContain("助手");
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
    expect(head().querySelector("svg")).not.toBeNull();
    expect(head().querySelector("[data-avatar-waiting]")).toBeNull();
    await open();
    expect(document.body.querySelector("[role=menu]")!.textContent).toMatch(/^助手/);
    const radios = [...document.body.querySelectorAll<HTMLElement>("[role=menuitemradio]")];
    expect(radios).toHaveLength(1);
    expect(radios[0].textContent).not.toContain("默认");
    expect(row("测试").textContent).toContain("安装中");
    expect(dot(document.body)).toBeNull();
  });

  it("moves a mounted head from no roster to one, two and one assistant without a reload", async () => {
    resetRoster();
    resetManagerChoice(); // the first read, or an old hub: there is no remembered head identity
    hub.roster = new Promise(() => {}); // keep the read out while the test supplies each fresh roster
    await render();
    expect(head().textContent).toContain("Persona");
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();

    const one = { default: "assistant", managers: [ROSTER.managers[0]] };
    act(() => setRoster(one));
    await flush();
    expect(head().textContent).toContain("助手");
    expect(head().textContent).not.toContain("Persona");
    await open();
    expect(document.body.querySelectorAll("[role=menuitemradio]")).toHaveLength(0);
    await open(); // closed again

    act(() => setRoster({ default: "assistant", managers: ROSTER.managers.slice(0, 2) }));
    await flush();
    await open();
    expect(document.body.querySelectorAll("[role=menuitemradio]")).toHaveLength(2);
    await choose("工作");
    expect(shownManager()).toBe("m-1");
    expect(head().textContent).toContain("工作");

    act(() => setRoster(one));
    await flush();
    expect(shownManager()).toBe("assistant");
    expect(head().textContent).toContain("助手");
    expect(head().textContent).not.toContain("Persona");
    await open();
    expect(document.body.querySelectorAll("[role=menuitemradio]")).toHaveLength(0);
    expect(document.body.textContent).not.toContain("工作");
  });

  it("is the product where a fresh roster is empty", async () => {
    const empty = { default: "assistant", managers: [] };
    hub.roster = empty;
    setRoster(empty);
    await render();
    expect(head().textContent).toContain("Persona");
    expect(head().textContent).not.toContain("助手");
    expect(head().getAttribute("data-assistant-switcher")).toBe("");
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
    await open();
    expect(rows().map((r) => r.textContent)).toEqual(["收件箱", "设置"]);
  });

  it("uses the same product form when the fresh roster has only an installing assistant", async () => {
    const installing = { default: "m-3", managers: [ROSTER.managers[3]] };
    hub.roster = installing;
    setRoster(installing);
    await render();
    expect(head().textContent).toContain("Persona");
    expect(head().textContent).not.toContain("测试");
    expect(head().getAttribute("data-assistant-switcher")).toBe("");
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
  });

  it("keeps its identity when two assistants become one", async () => {
    setRoster({ default: "assistant", managers: [ROSTER.managers[0], ROSTER.managers[1]] });
    await render();
    expect(head().textContent).toContain("助手");
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
    expect(head().querySelector("svg")).not.toBeNull();
    await open();
    expect(document.body.querySelectorAll("[role=menuitemradio]")).toHaveLength(2);
    await choose("工作");
    expect(shownManager()).toBe("m-1");
    expect(head().textContent).toContain("工作");
    act(() => setRoster({ default: "assistant", managers: [ROSTER.managers[0]] }));
    await flush();
    expect(shownManager()).toBe("assistant");
    expect(head().textContent).toContain("助手");
    expect(head().textContent).not.toContain("Persona");
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
    expect(head().querySelector("svg")).not.toBeNull();
    expect(head().querySelector("[data-avatar-waiting]")).toBeNull();
    await open();
    expect(document.body.querySelectorAll("[role=menuitemradio]")).toHaveLength(0);
    expect(document.body.textContent).not.toContain("工作");
  });

  it("is the product on a hub without a roster", async () => {
    resetRoster();
    resetManagerChoice(); // no roster has ever supplied an identity on this old hub
    hub.roster = new Promise(() => {});
    await render();
    expect(head().textContent).toBe("Persona");
    expect(head().getAttribute("data-assistant-switcher")).toBe("");
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
    await open();
    expect(rows().map((r) => r.textContent)).toEqual(["收件箱", "设置"]);
  });

  it("fades an offline assistant's whole row, which can still be picked", async () => {
    await render();
    await open();
    expect(row("家里").className).toContain("opacity-55");
    expect(row("家里").querySelector("[data-assistant-avatar]")?.className).not.toContain("opacity");
    expect(row("工作").className).not.toContain("opacity-55");
    expect(row("测试").className).not.toContain("opacity-55"); // installing: its own line says so
    await choose("家里");
    expect(shownManager()).toBe("m-2");
  });

  it("looks again when the hub pushes `managers` (an inbox count moved)", async () => {
    Object.assign(getState(), { interactions: [], sessions: {} });
    const quiet = { ...ROSTER, managers: ROSTER.managers.map((m) => (m.id === "m-1" ? { ...m, inbox_needs_you: 0 } : m)) };
    hub.roster = quiet;
    setRoster(quiet);
    vi.stubGlobal("WebSocket", FakeSocket);
    await render();
    await open();
    expect(dot(row("工作"))).toBeNull();
    act(() => connect());
    act(() => {
      FakeSocket.last.readyState = 1;
      FakeSocket.last.onopen?.();
    });
    await flush();
    hub.roster = { ...ROSTER, managers: ROSTER.managers.map((m) => (m.id === "m-1" ? { ...m, inbox_needs_you: 5 } : m)) };
    const asked = hub.calls.filter((c) => c.path === "/managers").length;
    act(() => FakeSocket.last.onmessage?.({ data: JSON.stringify({ type: "managers" }) }));
    act(() => flushPushes());
    await flush();
    expect(hub.calls.filter((c) => c.path === "/managers").length).toBeGreaterThan(asked);
    // five inbox items now, in the list as it was left open
    expect(dot(row("工作"))).not.toBeNull();
    vi.unstubAllGlobals();
  });

  it("keeps a remembered default through a temporary failure, and clears it for a hub without a roster", async () => {
    const one = { default: "assistant", managers: [ROSTER.managers[0]] };
    setRoster(one);
    resetRoster(); // a reload: the roster is gone, the default assistant's display identity is not
    hub.error = new ApiError(503, "unavailable", { error: "unavailable" });
    await render();
    expect(head().textContent).toContain("助手");
    expect(head().textContent).not.toContain("Persona");
    expect(head().getAttribute("data-assistant-switcher")).toBe("assistant");

    await act(async () => { await loadRoster(); });
    await flush();
    expect(head().textContent).toContain("助手");
    expect(head().getAttribute("data-assistant-switcher")).toBe("assistant");

    hub.error = new ApiError(404, "not found", { error: "not found" }); // no code: the roster endpoint is unsupported
    await act(async () => { await loadRoster(); });
    await flush();
    expect(head().textContent).toContain("Persona");
    expect(head().textContent).not.toContain("助手");
    expect(head().getAttribute("data-assistant-switcher")).toBe("");
    expect(head().querySelector("[data-assistant-avatar]")).toBeNull();
  });

  it("shows a kept pick by the name the roster last gave it until the roster is read again", async () => {
    act(() => chooseManager("m-1"));
    expect(pickedName()).toBe("工作");
    noteShownIdentity(null); // a pick from before the display identity cache existed still has its own name
    resetRoster(); // a reload: the pick and its name are kept, the roster not read yet
    await render();
    expect(head().textContent).toContain("工作");
    expect(head().textContent).not.toContain("Persona");
    expect(head().getAttribute("data-assistant-switcher")).toBe("m-1");
    act(() => setRoster(ROSTER));
    await flush();
    expect(head().textContent).toMatch(/工作$/);
  });

  it("says the hub is out of reach instead of the assistant's own status", async () => {
    act(() => root.render(<AssistantSwitcher pages={PAGES} route={{ name: "persona" }} phase="unreachable" online={0} total={3} />));
    await flush();
    expect(head().textContent).toContain("助手");
    expect(head().textContent).toContain("连接断开");
    expect(head().querySelector("[data-avatar-status]")).toBeNull();
    expectDescribedStatus("连接断开");
  });

  const owned = (name: string) => Object.assign(getState(), { assistant: { manager: "assistant", machine_id: "box", conversations: [], owner: { name, hue: "orange", chosen: true } } });
  const whose = () => head().querySelector("[data-assistant-owner]")?.textContent;

  it("shows the shared assistant photo with its waiting mark and returns to the look on removal", async () => {
    owned("Alice");
    await render();
    const profile = { name: "Alice", hue: "orange", chosen: true, assistant_photo: "data:image/jpeg;base64,AQ==" };
    act(() => patchAssistant({ owner: profile }));
    expect(head().querySelector("img[data-assistant-photo]")?.getAttribute("src")).toBe(profile.assistant_photo);
    expect(head().querySelector("[data-avatar-waiting]")).not.toBeNull();
    act(() => patchAssistant({ owner: { ...profile, assistant_photo: "" } }));
    expect(head().querySelector("img[data-assistant-photo]")).toBeNull();
  });

  it("says under the name whose assistant it is, while there is nothing wrong to say there", async () => {
    owned("Alice");
    await render();
    expect(whose()).toBe(t("sidebar.owner_assistant", { person: "Alice" }));
    act(() => setRoster({ ...ROSTER, managers: ROSTER.managers.map((m) => m.id === "assistant" ? { ...m, online: false } : m) }));
    await flush();
    expect(whose()).toBeUndefined();
    expect(head().querySelector("[data-assistant-line]")!.textContent).toContain("离线");
  });

  it("puts no space after a name written in Chinese, and keeps it after a Latin one", async () => {
    owned("王小明");
    await render();
    expect(whose()).toBe("王小明的助手");
    act(() => patchAssistant({ owner: { name: "Alice", hue: "orange", chosen: true } }));
    await flush();
    expect(whose()).toBe("Alice 的助手");
  });

  it("says nothing of an owner without a name", async () => {
    owned("");
    await render();
    expect(whose()).toBeUndefined();
  });

  it("calls an assistant that was never named Persona, in the head and in the list", async () => {
    setRoster({ ...ROSTER, managers: ROSTER.managers.map((m) => m.id === "assistant" ? { ...m, unnamed: true } : m) });
    await render();
    expect(head().textContent).toContain("Persona");
    expect(head().textContent).not.toContain("助手");
    await open();
    expect([...document.body.querySelectorAll<HTMLElement>("[role=menuitemradio]")][0].textContent).toContain("Persona");
  });
});
