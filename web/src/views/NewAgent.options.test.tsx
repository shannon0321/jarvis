// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { type AgentLaunch } from "../lib/new-agent";
import { loadRecentSetups, type RecentSetup, recentSetupsKey } from "../lib/recent-setups";
import { MANAGER_HEADER, resetManagerChoice, setRosterDefault } from "../lib/manager-choice";
import { resetModelListsForTests } from "../lib/session-models";
import type { Launcher, Machine, Session } from "../lib/types";
import { NewAgent } from "./NewAgent";
import { setupIn } from "../test-support/bar-values";
import { AgentModelPill } from "./chat/ModelPill";
import { t } from "../i18n";
import { Toasts } from "../ui/atoms";
import { isolateBlock } from "../test-support/shared-suite";
import { described } from "../test-support/launcher-fixture";

const mediaStub = await vi.hoisted(async () => (await import("../test-support/shared-suite")).installMediaStub());
const swapped = await vi.hoisted(async () => (await import("../test-support/shared-suite")).swappedModules());
const storeState = vi.hoisted(() => ({
  loaded: true,
  features: [] as string[],
  machines: [] as Machine[],
  sessions: {} as Record<string, Session[]>,
  launches: {} as Record<string, AgentLaunch>,
  interactions: [] as unknown[],
  answered: {} as Record<string, unknown>,
  mutes: {} as Record<string, unknown>,
  pins: {} as Record<string, unknown>,
  todos: [] as unknown[],
  todosSupported: false,
  todosLoaded: true,
  todosError: null as string | null,
  seen: {} as Record<string, unknown>,
  assistant: null,
}));
const launched = vi.hoisted(() => [] as Record<string, unknown>[]);
const state = vi.hoisted(() => ({ loaded: true, features: [] as string[], machines: [] as Machine[], sessions: {} as Record<string, unknown[]>, seen: {}, launches: {} }));
const statePresetUnblocks = vi.hoisted(() => ({ loaded: true, features: [] as string[], machines: [] as unknown[], sessions: {} as Record<string, unknown[]>, seen: {}, launches: {} }));
const stateUltracode = vi.hoisted(() => ({ loaded: true, features: ["ultracode"] as string[], machines: [] as Machine[], sessions: {} as Record<string, unknown[]>, seen: {}, launches: {} }));
vi.mock("../lib/current-assistant", () => swapped.mock("../lib/current-assistant", {}, ["useScopedMachines","useScope","useScoped","useScopedTodos","scoped"]));
vi.mock("../lib/store", async (importOriginal) => swapped.mock("../lib/store", await importOriginal<object>(), ["getState","useStore","hubHas","getSession","putLaunch"]));
vi.mock("react-dom", async (importOriginal) => swapped.mock("react-dom", await importOriginal<object>(), ["createPortal"]));
vi.mock("../lib/new-agent", async (importOriginal) => swapped.mock("../lib/new-agent", await importOriginal<object>(), ["launchAgent"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Regressions for #12379:
// 1. Follow model settings resolves from a single source of truth across Follow row, bottom model pill,
//    dropdown Current/Default badges, starting placeholder metadata, and launch payload.
// 2. Sidebar Starting placeholder shows the matching engine icon (never a mismatched launcher icon).
// 3. Newly opened session composer displays the resolved follow model instead of "Default (recommended)"
//    before the first reply reports session.model.
// 4. Opening / reopening New Agent resets scrollTop to 0, so its first step (the computer) is not clipped under the header.
describe("follow model", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/current-assistant", await (async () => {
      const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: typeof storeState) => T) => T };
      return {
        useScopedMachines: () => store.useStore((s) => s.machines),
        useScope: () => ({ several: false }),
        useScoped: <T,>(items: T[]) => items,
        useScopedTodos: () => [],
        scoped: <T,>(items: T[]) => items,
      };
    })());
  });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (async (original) => ({
      ...(await original<typeof import("../lib/store")>()),
      getState: () => storeState,
      useStore: (selector: (value: typeof storeState) => unknown) => selector(storeState),
      hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
      getSession: (mid: string, sid: string) => (storeState.sessions[mid] ?? []).find((s) => s.session_id === sid),
      putLaunch: (launch: AgentLaunch) => { storeState.launches = { ...storeState.launches, [launch.id]: launch }; },
    }))(<T,>() => vi.importActual<T>("../lib/store")));
  });

  beforeAll(async () => {
    swapped.current.set("react-dom", await (async (original) => ({
      ...(await original<typeof import("react-dom")>()),
      createPortal: (children: React.ReactNode) => children,
    }))(<T,>() => vi.importActual<T>("react-dom")));
  });

  beforeAll(async () => {
    swapped.current.set("../lib/new-agent", await (async (original) => ({
      ...(await original<typeof import("../lib/new-agent")>()),
      launchAgent: (input: Record<string, unknown>) => {
        launched.push(input);
        return "local-follow-1";
      },
    }))(<T,>() => vi.importActual<T>("../lib/new-agent")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const EFFORTS = ["low", "medium", "high", "xhigh", "max"];

  const LAUNCHERS: Launcher[] = [
    { name: "claude", agent: "claude" },
    { name: "agy", agent: "agy" },
  ];

  const CLAUDE_LIST = {
    agent: "claude",
    models: [
      { id: "default", name: "Default (recommended)", default: true, resolved: "deepseek-v4.1-flash", efforts: EFFORTS },
      { id: "deepseek-v4.1-flash", name: "deepseek-v4.1-flash", efforts: EFFORTS },
    ],
  };

  const AGY_LIST = {
    agent: "agy",
    models: [
      { id: "gemini-4-neon-high", name: "Gemini 4 Neon (High)", default: true, efforts: ["low", "high", "max"] },
    ],
  };

  let host: HTMLDivElement;

  let root: Root;

  let purposeHeaders: (string | null)[] = [];

  let purposeEffective: Record<string, string> = { provider: "launcher.agy", model: "gemini-4-neon-high", effort: "high" };

  let launchersDefault: Record<string, string> = { provider: "claude", model: "deepseek-v4.1-flash", effort: "max" };

  const flush = () => act(async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); });

  const q = <T extends HTMLElement = HTMLElement>(sel: string) => document.body.querySelector<T>(sel);

  const button = (text: string) => [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === text)!;

  const pill = () => q<HTMLButtonElement>("[data-testid=new-agent-model] [data-model-pill]")!;

  const followRow = () => q("[data-follow-row]")!;

  const launcherHeader = (id: string) => q<HTMLButtonElement>(`[data-panel-launcher="${id}"]`)!;

  async function openNewAgent(open = true) {
    act(() => root.render(<NewAgent open={open} onClose={() => {}} />));
    await flush();
  }

  async function openModelPanel() {
    act(() => pill().click());
    await act(async () => vi.dynamicImportSettled());
    await flush();
    expect(q("[data-model-panel]")).not.toBeNull();
  }

  beforeEach(() => {
    resetModelListsForTests();
    resetManagerChoice();
    setRosterDefault("assistant");
    storeState.machines = [{ id: "mac", name: "Mac", online: true, manager: "work-mgr" }];
    storeState.sessions = {};
    storeState.launches = {};
    launched.length = 0;
    purposeHeaders = [];
    purposeEffective = { provider: "launcher.agy", model: "gemini-4-neon-high", effort: "high" };
    launchersDefault = { provider: "claude", model: "deepseek-v4.1-flash", effort: "max" };
    localStorage.clear();
    localStorage.setItem("new.machine", "mac");
    localStorage.setItem("new.cwd.mac", "/code/app");
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("/model-config/purposes/")) {
        purposeHeaders.push(new Headers(init?.headers).get(MANAGER_HEADER));
        return json({ purpose: { id: "agent.new", effective: purposeEffective }, providers: [] });
      }
      if (url.includes("/launchers/claude/models")) return json(CLAUDE_LIST);
      if (url.includes("/launchers/agy/models")) return json(AGY_LIST);
      if (url.includes("/machines/mac/launchers")) {
        return json({ launchers: LAUNCHERS.map(described), default: launchersDefault });
      }
      return json({ path: "/code/app", entries: [] });
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    resetManagerChoice();
  });

  describe("New Agent Follow model settings single source of truth (#12379)", () => {
    it("aligns Follow row, bottom model pill, dropdown Current badge, and launch display metadata when launchers.default disagrees with purpose.effective", async () => {
      await openNewAgent();

      // Queries the machine's owning manager for model-config too.
      expect(purposeHeaders).toEqual(["work-mgr"]);

      // Bottom pill matches claude · deepseek-v4.1-flash · max (NOT agy / Gemini 4 Neon).
      expect(pill().querySelector("[data-pill-engine]")!.getAttribute("data-pill-engine")).toBe("claude");
      expect(pill().title).toBe("Claude Code · deepseek-v4.1-flash · claude · 最高");
      expect(pill().textContent).not.toContain("Gemini 4 Neon");

      // Dropdown: Follow row is checked and names claude · deepseek-v4.1-flash · 最高;
      // claude (NOT agy) carries the Current badge.
      await openModelPanel();
      expect(followRow().getAttribute("aria-pressed")).toBe("true");
      expect(followRow().textContent).toBe("跟随模型配置claude · deepseek-v4.1-flash · 最高");
      expect(launcherHeader("claude").textContent).toContain("当前");
      expect(launcherHeader("agy").textContent).not.toContain("当前");
      expect(launcherHeader("agy").textContent).not.toContain("默认");

      // Close panel and click Start: launch payload keeps Follow mode (launcher: "") while
      // recording unified display metadata for the Starting placeholder and session handoff.
      act(() => pill().click());
      act(() => button("启动").click());
      expect(launched).toHaveLength(1);
      expect(launched[0]).toMatchObject({
        machineId: "mac",
        cwd: "/code/app",
        launcher: "",
        displayLauncher: "claude",
        displayEngine: "claude",
        displayModel: "deepseek-v4.1-flash",
      });
      expect(launched[0].model).toBeUndefined();
      expect(launched[0].effort).toBeUndefined();
    });

    it("ignores stale recent setups with empty launcher so Follow model settings is not overridden by an old model", async () => {
      const staleFollow: RecentSetup = {
        machine: "mac",
        cwd: "/code/app",
        launcher: "",
        model: "stale-model-id",
        agent_type: "claude",
        mode: "",
        effort: "",
        at: "2026-11-20T00:00:00Z",
      };
      localStorage.setItem(recentSetupsKey(), JSON.stringify([staleFollow]));

      await openNewAgent();
      expect(pill().title).toBe("Claude Code · deepseek-v4.1-flash · claude · 最高");
      expect(pill().title).not.toContain("stale-model-id");
    });

    it("keeps the newly opened session composer pill aligned with the advertised follow model instead of Default (recommended)", async () => {
      const session: Session = {
        machine_id: "mac",
        session_id: "s-new-1",
        title: "New",
        cwd: "/code/app",
        status: "idle",
        state: "idle",
        launcher: "claude",
        agent: "claude",
        effort: "max",
        starting: true,
      };
      storeState.sessions = { mac: [session] };
      storeState.launches = {
        "local-follow-1": {
          id: "local-follow-1",
          machineId: "mac",
          cwd: "/code/app",
          launcher: "",
          displayLauncher: "claude",
          displayEngine: "claude",
          displayModel: "deepseek-v4.1-flash",
          text: "",
          attachments: [],
          phase: "ready",
          session,
          uploaded: {},
          startOpId: "op-1",
          startPromptOpId: "op-2",
          messageId: "msg-1",
        },
      };

      act(() => root.render(<AgentModelPill session={session} />));
      await flush();
      expect(setupIn(host)).toBe("deepseek-v4.1-flash · 最高");

      // Once the server reports an actual model, session.model takes over.
      act(() => root.render(<AgentModelPill session={{ ...session, model: "claude-sonnet-5-5" }} />));
      await flush();
      expect(setupIn(host)).toContain("Sonnet 5.5");
    });

    it("opens New Agent scrolled to the top so its first step is not clipped under the dialog header", async () => {
      // a recent setup: a preset under the first message box, far down the sheet
      const recent: RecentSetup = {
        machine: "mac",
        cwd: "/code/app",
        launcher: "",
        model: "",
        agent_type: "claude",
        mode: "",
        effort: "",
        at: "2026-11-20T00:00:00Z",
      };
      localStorage.setItem(recentSetupsKey(), JSON.stringify([recent]));

      await openNewAgent(true);
      const dialog = q<HTMLElement>('[role="dialog"]')!;
      const body = q<HTMLElement>("[data-dialog-body]")!;
      // the computer step is the body's first content
      const firstStep = (b: HTMLElement) => b.firstElementChild?.firstElementChild?.getAttribute("data-new-agent-step");

      expect(q('[data-testid="new-agent-presets"] [data-preset]')).not.toBeNull();
      expect(firstStep(body)).toBe("1");
      expect(body.scrollTop).toBe(0);
      expect(body.className).toContain("[overflow-anchor:none]");
      // Focus stays on the dialog container on open rather than scrolling down to the bottom textarea.
      expect(document.activeElement).toBe(dialog);
      expect(document.activeElement).not.toBe(q("textarea"));

      // Simulate the user scrolling down, closing, and reopening: scroll position resets to 0.
      body.scrollTop = 180;
      await openNewAgent(false);
      await openNewAgent(true);
      expect(q<HTMLElement>("[data-dialog-body]")!.scrollTop).toBe(0);
      expect(firstStep(q<HTMLElement>("[data-dialog-body]")!)).toBe("1");
      expect(document.activeElement).toBe(q<HTMLElement>('[role="dialog"]'));
    });
  });
});

// New agent when the chosen computer's launchers can't be read (#10952): the model pill leaves its spinner for its failed
// state (a warning, "Model loading failed"), the line under the first message box says why with Retry, a click on the
// pill or Retry reads them again (a success brings the pill back), Start still runs the computer's default, and a read
// still on its way for a computer picked before never lands on the one picked since.
describe("launchers failed", () => {
  isolateBlock({ swapped });

  // one assistant: its computers are the store's (lib/current-assistant.ts reads the roster, which this store stand-in has none of)
  beforeAll(async () => {
    swapped.current.set("../lib/current-assistant", await (async () => {
      const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
      return { useScopedMachines: () => store.useStore((s) => s.machines) };
    })());
  });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({
      getState: () => state,
      useStore: (selector: (value: typeof state) => unknown) => selector(state),
      hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
    }))());
  });

  beforeAll(async () => {
    swapped.current.set("react-dom", await (async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }))(<T,>() => vi.importActual<T>("react-dom")));
  });

  beforeAll(async () => {
    swapped.current.set("../lib/new-agent", await (async (original) => ({ ...(await original<typeof import("../lib/new-agent")>()), launchAgent: (input: Record<string, unknown>) => { launched.push(input); return "local-1"; } }))(<T,>() => vi.importActual<T>("../lib/new-agent")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const EFFORTS = ["low", "medium", "high", "xhigh", "max"];

  const LAUNCHERS: Launcher[] = [{ name: "claude", agent: "claude" }, { name: "relay", agent: "claude" }];

  const LIST = { agent: "claude", models: [{ id: "default", name: "Default", default: true, efforts: EFFORTS }, { id: "opus", name: "Opus 5.5", efforts: EFFORTS }] };

  // Model settings › New agent: Claude Code's Opus at High
  const PURPOSE = { purpose: { id: "agent.new", effective: { provider: "launcher.claude", model: "opus", effort: "high" } }, providers: [] };

  // what the hub answers when the computer doesn't answer within its time (models_launchers_routes.go, apierr "timeout")
  const TIMED_OUT = { code: "timeout", detail: "context deadline exceeded" };

  // computer → how its launcher read goes: answered, failed, or held until the test answers it
  let mode: Record<string, "ok" | "fail" | "hold">;

  let held: { signal?: AbortSignal | null; answer: (failed: boolean) => void }[];

  let launcherReads: string[];

  let host: HTMLDivElement;

  let root: Root;

  const flush = () => act(async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); });

  const q = <T extends HTMLElement = HTMLElement>(sel: string) => document.body.querySelector<T>(sel);

  const button = (text: string) => [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === text)!;

  const machineChip = (name: string) => [...document.body.querySelectorAll<HTMLButtonElement>("[data-computer]")].find((b) => b.title.split("\n")[0] === name)!;

  const pill = () => q<HTMLButtonElement>("[data-testid=new-agent-model] [data-model-pill]")!;

  // the pill's Spinner (ui/atoms.tsx), before the name or after it
  const spinning = () => Boolean(pill().querySelector("span.border-t-ink-2"));

  // read, and nothing on its way: no spinner, no warning, it opens
  const ready = () => pill().dataset.modelPill === "ready" && !pill().disabled && !spinning();

  const failedLine = () => q("[data-testid=new-agent-launchers-failed]");

  const start = () => act(() => button("启动").click());

  beforeEach(() => {
    resetModelListsForTests();
    state.machines = [{ id: "mac", name: "Mac", online: true }, { id: "studio", name: "Studio", online: true }];
    launched.length = 0;
    mode = { mac: "fail", studio: "ok" };
    held = [];
    launcherReads = [];
    localStorage.clear();
    localStorage.setItem("new.machine", "mac");
    localStorage.setItem("new.cwd.mac", "/code/app");
    localStorage.setItem("new.cwd.studio", "/code/studio-app");
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.includes("/model-config/purposes/")) return json(PURPOSE);
      if (/\/launchers\/[^/?]+\/models/.test(url)) return json(LIST);
      const ls = /\/machines\/([^/]+)\/launchers(?:\?|$)/.exec(url);
      if (ls) {
        const mid = decodeURIComponent(ls[1]);
        launcherReads.push(mid);
        const ok = () => json({ launchers: LAUNCHERS.map(described), default: { provider: "claude", model: "opus", effort: "high" } });
        if (mode[mid] === "hold") return new Promise<Response>((resolve) => held.push({ signal: init?.signal, answer: (failed) => resolve(failed ? json(TIMED_OUT, 502) : ok()) }));
        return mode[mid] === "fail" ? json(TIMED_OUT, 502) : ok();
      }
      return json({ path: "/code", entries: [] });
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

  async function open() {
    act(() => root.render(<NewAgent open onClose={() => {}} />));
    await flush();
  }

  describe("New agent when a computer's launchers can't be read (#10952)", () => {
    it("leaves the spinner for the pill's failed state, and says why under the box", async () => {
      await open();
      expect(launcherReads).toEqual(["mac"]);
      expect(pill().dataset.modelPill).toBe("failed");
      expect(pill().disabled).toBe(false);
      expect(spinning()).toBe(false);
      expect(pill().textContent).toContain("模型读取失败");
      expect(pill().querySelector("svg.text-red")).toBeNull(); // a quiet mark: red beside the box means Full access
      // the reason is on the page, not only in a toast that goes away
      expect(failedLine()!.textContent).toContain("没读到这台电脑的模型，仍可以用它的默认模型启动");
      expect(failedLine()!.textContent).toContain("请求超时");
      expect(failedLine()!.querySelector("button")!.textContent).toBe("重试");
    });

    it("still starts with the computer's default after the failure", async () => {
      await open();
      expect(button("启动").disabled).toBe(false);
      start();
      expect(launched).toHaveLength(1);
      expect(launched[0]).toMatchObject({ machineId: "mac", cwd: "/code/app", launcher: "" });
      expect(launched[0].model).toBeUndefined();
      expect(launched[0].effort).toBeUndefined();
    });

    it("Retry under the box reads the launchers again, and a success brings the pill back", async () => {
      await open();
      mode.mac = "hold";
      act(() => failedLine()!.querySelector("button")!.click());
      await flush();
      expect(launcherReads).toEqual(["mac", "mac"]);
      // reading again: the spinner, no failure line, Start waits as on the first read
      expect(spinning()).toBe(true);
      expect(pill().disabled).toBe(true);
      expect(failedLine()).toBeNull();
      expect(button("启动").disabled).toBe(true);
      await act(async () => held[0].answer(false));
      await flush();
      expect(ready()).toBe(true);
      expect(pill().title).toBe("Claude Code · Opus 5.5 · claude · 高");
      expect(failedLine()).toBeNull();
      expect(button("启动").disabled).toBe(false);
    });

    it("a click on the failed pill reads them again; failing again shows the failure again", async () => {
      await open();
      act(() => pill().click());
      await flush();
      expect(launcherReads).toEqual(["mac", "mac"]);
      expect(pill().dataset.modelPill).toBe("failed");
      expect(failedLine()).not.toBeNull();
      // no panel opens on a failed pill: there is nothing to list
      expect(q("[data-model-panel]")).toBeNull();
      mode.mac = "ok";
      act(() => pill().click());
      await flush();
      expect(ready()).toBe(true);
      expect(pill().title).toBe("Claude Code · Opus 5.5 · claude · 高");
      expect(failedLine()).toBeNull();
    });

    it("a read still on its way for the computer picked before doesn't land on the one picked since", async () => {
      mode.mac = "hold";
      await open();
      expect(spinning()).toBe(true);
      act(() => machineChip("Studio").click());
      await flush();
      expect(ready()).toBe(true);
      // the Mac's read fails now: the Studio's pill and lines stay as they are
      await act(async () => held[0].answer(true));
      await flush();
      expect(ready()).toBe(true);
      expect(pill().title).toBe("Claude Code · Opus 5.5 · claude · 高");
      expect(failedLine()).toBeNull();
      start();
      expect(launched[0]).toMatchObject({ machineId: "studio", cwd: "/code/studio-app" });
    });

    it("a computer's failure stays with it: another one picked reads its own, and going back reads again", async () => {
      await open();
      expect(failedLine()).not.toBeNull();
      act(() => machineChip("Studio").click());
      await flush();
      expect(ready()).toBe(true);
      expect(failedLine()).toBeNull();
      mode.mac = "ok";
      act(() => machineChip("Mac").click());
      await flush();
      expect(launcherReads).toEqual(["mac", "studio", "mac"]);
      expect(ready()).toBe(true);
      expect(failedLine()).toBeNull();
    });

    it("ignores a previous opening's launcher response even on the same computer", async () => {
      mode.mac = "hold";
      await open();
      await act(async () => root.render(<NewAgent open={false} onClose={() => {}} />));
      expect(held[0].signal?.aborted).toBe(true);

      await open();
      expect(launcherReads).toEqual(["mac", "mac"]);
      await act(async () => held[0].answer(false));
      expect(spinning()).toBe(true);
      expect(button("启动").disabled).toBe(true);

      await act(async () => held[1].answer(false));
      await flush();
      expect(ready()).toBe(true);
      start();
      expect(launched).toHaveLength(1);
      expect(launched[0]).toMatchObject({ machineId: "mac", cwd: "/code/app", displayLauncher: "claude" });
    });
  });
});

// A preset tapped is the user's choice: on a sheet a page opened for a desktop app this computer cannot run (its alert
// up, Start off), a preset of a launcher it can run takes over, and Start starts with it.
describe("preset unblocks", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../lib/current-assistant", await (async () => {
      const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
      return { useScopedMachines: () => store.useStore((s) => s.machines) };
    })());
  });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({
      getState: () => statePresetUnblocks,
      useStore: (selector: (value: typeof statePresetUnblocks) => unknown) => selector(statePresetUnblocks),
      hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
    }))());
  });

  beforeAll(async () => {
    swapped.current.set("react-dom", await (async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }))(<T,>() => vi.importActual<T>("react-dom")));
  });

  beforeAll(async () => {
    swapped.current.set("../lib/new-agent", await (async (original) => ({ ...(await original<typeof import("../lib/new-agent")>()), launchAgent: (input: Record<string, unknown>) => { launched.push(input); return "local-1"; } }))(<T,>() => vi.importActual<T>("../lib/new-agent")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  // the computer's codex-app is a terminal alias (no desktop source): the page's desktop start can't run here
  const LAUNCHERS = [{ name: "claude", agent: "claude" }, { name: "codex-app", agent: "codex" }];

  let host: HTMLDivElement;

  let root: Root;

  const flush = () => act(async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); await new Promise((r) => setTimeout(r, 0)); });

  const start = () => [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("newagent.start"))!;

  beforeEach(() => {
    resetModelListsForTests();
    statePresetUnblocks.machines = [{ id: "pc", name: "Computer", online: true }];
    statePresetUnblocks.sessions = { pc: [] };
    launched.length = 0;
    localStorage.clear();
    localStorage.setItem("new.machine", "pc");
    localStorage.setItem(recentSetupsKey(), JSON.stringify([{ machine: "pc", cwd: "/work/other", launcher: "claude", model: "", agent_type: "claude", mode: "", effort: "", at: "2026-11-13T03:00:00Z" }]));
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
      if (/\/launchers\/[^/]+\/models/.test(url)) return json({ models: [] });
      if (url.includes("/launchers")) return json({ launchers: LAUNCHERS.map(described) });
      if (url.includes("/dirs?")) return json({ path: "/work/sample", parent: "/work", entries: [] });
      return json({});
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

  describe("New agent: a preset over a desktop start this computer can't run", () => {
    it("takes over: the alert goes, Start starts with the preset's launcher where the page put it", async () => {
      await act(async () => root.render(<NewAgent open preset={{ machineId: "pc", cwd: "/work/sample", launcher: "codex-app" }} onClose={() => {}} />));
      await act(async () => vi.dynamicImportSettled());
      await flush();
      expect(host.querySelector('[role="alert"]')?.textContent).toContain("Codex");
      expect(start().disabled).toBe(true);
      const preset = host.querySelector<HTMLButtonElement>("[data-preset]")!;
      await act(async () => preset.click());
      await flush();
      expect(preset.getAttribute("aria-pressed")).toBe("true");
      expect(host.querySelector('[role="alert"]')).toBeNull();
      expect(start().disabled).toBe(false);
      await act(async () => start().click());
      expect(launched).toEqual([expect.objectContaining({ machineId: "pc", cwd: "/work/sample", launcher: "claude" })]);
    });
  });
});

// "New agent" and the permission modes its launcher lists (#8261): a launcher that names no mode of its own starts in its
// own approval ("Launcher default", sent as no mode) or Full access, picked on the sheet and never remembered, so a mode
// left from a Claude Code start never reaches it; a provider with its own alone shows no field; Claude Code keeps its five.
describe("provider modes", () => {
  isolateBlock({ swapped });

  // one assistant: its computers are the store's (lib/current-assistant.ts reads the roster, which this store stand-in has none of)
  beforeAll(async () => {
    swapped.current.set("../lib/current-assistant", await (async () => {
      const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
      return { useScopedMachines: () => store.useStore((s) => s.machines) };
    })());
  });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({
      getState: () => state,
      useStore: (selector: (value: typeof state) => unknown) => selector(state),
      hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
    }))());
  });

  beforeAll(async () => {
    swapped.current.set("react-dom", await (async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }))(<T,>() => vi.importActual<T>("react-dom")));
  });

  beforeAll(async () => {
    swapped.current.set("../lib/new-agent", await (async (original) => ({ ...(await original<typeof import("../lib/new-agent")>()), launchAgent: (input: Record<string, unknown>) => { launched.push(input); return "local-1"; } }))(<T,>() => vi.importActual<T>("../lib/new-agent")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const both = ["default", "bypassPermissions"];

  const LAUNCHERS: Launcher[] = [
    { name: "claude", agent: "claude" },
    { name: "grok", agent: "acme", source: "acme", display_name: "Grok", permission_modes: both },
    { name: "kimi", agent: "acme", source: "acme", display_name: "Kimi", permission_modes: ["default"] },
  ];

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  let host: HTMLDivElement;

  let root: Root;

  const flush = () => act(async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); });

  const button = (text: string) => [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === text)!;

  // the permission mode chip in the first message box's bottom row, and its menu's rows as [name, checked]
  const modeChip = () => document.body.querySelector<HTMLButtonElement>("[data-testid=new-agent-mode]");

  const menuRows = () => [...document.body.querySelectorAll<HTMLElement>("[role=menuitemradio]")];

  function choices() {
    act(() => modeChip()!.click());
    const rows = menuRows().map((r) => [r.textContent?.trim(), r.getAttribute("aria-checked")]);
    // picking the row already checked closes the menu and changes nothing
    act(() => menuRows().find((r) => r.getAttribute("aria-checked") === "true")!.click());
    return rows;
  }

  function pickMode(name: string) {
    act(() => modeChip()!.click());
    act(() => menuRows().find((r) => r.textContent?.trim() === name)!.click());
  }

  async function open(launcher: string, key: string) {
    localStorage.setItem("new.launcher.mac", launcher);
    act(() => root.render(<NewAgent key={key} open onClose={() => {}} />));
    await flush();
  }

  beforeEach(() => {
    resetModelListsForTests();
    state.machines = [{ id: "mac", name: "Mac", online: true }];
    launched.length = 0;
    localStorage.clear();
    localStorage.setItem("new.cwd.mac", "/code/app");
    // a mode remembered from this computer's last Claude Code start
    localStorage.setItem("new.mode.mac", "plan");
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
      if (url.includes("/launchers/") && url.includes("/models")) return json({ agent: url.includes("/claude/") ? "claude" : "acme", models: [] });
      if (url.includes("/launchers")) return json({ launchers: LAUNCHERS.map(described) });
      return json({ path: "/code", entries: [] });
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

  describe("New agent on a launcher that lists its permission modes", () => {
    it("offers its own and Full access, starts on its own by default, and never sends the mode remembered for Claude Code", async () => {
      await open("grok", "a");
      expect(modeChip()!.dataset.mode).toBeUndefined();
      expect([modeChip()!.textContent, modeChip()!.querySelector("svg")!.dataset.icon]).toEqual(["", "shield"]);
      expect(modeChip()!.getAttribute("aria-label")).toContain("跟随启动器");
      expect(choices()).toEqual([["跟随启动器", "true"], ["完全访问", "false"]]);
      act(() => button("启动").click());
      expect(launched).toHaveLength(1);
      expect(launched[0]).toMatchObject({ launcher: "grok" });
      expect(launched[0].permissionMode).toBeUndefined();
      expect(localStorage.getItem("new.mode.mac")).toBe("plan");
    });

    it("Full access picked goes with the start, is said in red under the box, and is not remembered", async () => {
      await open("grok", "b");
      pickMode("完全访问");
      expect(modeChip()!.dataset.mode).toBe("bypassPermissions");
      expect(choices()).toEqual([["跟随启动器", "false"], ["完全访问", "true"]]);
      expect(document.body.querySelector("[data-testid=new-agent-bypass]")!.textContent).toContain("完全访问：改文件、跑命令都不问你");
      act(() => button("启动").click());
      expect(launched[0]).toMatchObject({ launcher: "grok", permissionMode: "bypassPermissions" });
      expect(localStorage.getItem("new.mode.mac")).toBe("plan");
    });

    it("a provider with nothing but its own shows no chip and sends no mode", async () => {
      await open("kimi", "c");
      expect(modeChip()).toBeNull();
      act(() => button("启动").click());
      expect(launched[0]).toMatchObject({ launcher: "kimi" });
      expect(launched[0].permissionMode).toBeUndefined();
    });

    it("Claude Code keeps its five modes and the one remembered", async () => {
      await open("claude", "d");
      expect(modeChip()!.dataset.mode).toBe("plan");
      expect(choices().map(([name]) => name)).toEqual(["默认权限", "允许编辑", "计划模式", "自动审批", "完全访问"]);
      expect(document.body.querySelector("[data-testid=new-agent-bypass]")).toBeNull();
      act(() => button("启动").click());
      expect(launched[0]).toMatchObject({ launcher: "claude", permissionMode: "plan" });
    });
  });
});

// "New agent"'s recent setups (#2134): a start is remembered with its computer and folder; once a computer is picked its
// setups are offered as presets under the first message box, each configuration once and at most three, and a tap puts
// its launcher, model, permission mode and effort back (the model pill and its panel since #5104), never the computer or
// the folder, and never starts; picking a computer brings back its model with the launcher it restores; "Full access" is
// marked.
describe("recents", () => {
  isolateBlock({ swapped });

  // one assistant: its computers are the store's (lib/current-assistant.ts reads the roster, which this store stand-in has none of)
  beforeAll(async () => {
    swapped.current.set("../lib/current-assistant", await (async () => {
      const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
      return { useScopedMachines: () => store.useStore((s) => s.machines) };
    })());
  });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({
      getState: () => state,
      useStore: (selector: (value: typeof state) => unknown) => selector(state),
      hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
    }))());
  });

  beforeAll(async () => {
    swapped.current.set("react-dom", await (async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }))(<T,>() => vi.importActual<T>("react-dom")));
  });

  beforeAll(async () => {
    swapped.current.set("../lib/new-agent", await (async (original) => ({ ...(await original<typeof import("../lib/new-agent")>()), launchAgent: (input: Record<string, unknown>) => { launched.push(input); return "local-1"; } }))(<T,>() => vi.importActual<T>("../lib/new-agent")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const EFFORTS = ["low", "medium", "high", "xhigh", "max"];

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const LISTS: Record<string, unknown> = {
    claude: { agent: "claude", models: [{ id: "default", name: "Default", default: true, efforts: EFFORTS }, { id: "opus", name: "Opus 5.5", efforts: EFFORTS }, { id: "sonnet", name: "Sonnet 5", efforts: EFFORTS }] },
    work: { agent: "claude", models: [{ id: "default", name: "Default", default: true, efforts: EFFORTS }, { id: "sonnet", name: "Sonnet 5", efforts: EFFORTS }] },
    codex: { agent: "codex", models: [{ id: "default", name: "Default", default: true }, { id: "gpt-5.5", name: "Codex 5.5" }] },
  };

  const setup = (s: Partial<RecentSetup>): RecentSetup => ({ machine: "mac", cwd: "/code/app", launcher: "claude", model: "", agent_type: "claude", mode: "", effort: "", at: "2026-11-09T03:00:00Z", ...s });

  const seed = (entries: RecentSetup[]) => localStorage.setItem(recentSetupsKey(), JSON.stringify(entries));

  let host: HTMLDivElement;

  let root: Root;

  const flush = () => act(async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); });

  const q = <T extends HTMLElement = HTMLElement>(sel: string) => document.body.querySelector<T>(sel);

  const button = (text: string) => [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === text);

  const presets = () => [...document.body.querySelectorAll<HTMLButtonElement>("[data-preset]")];

  const preset = (text: string) => presets().find((c) => c.textContent?.includes(text))!;

  const machineChip = (name: string) => [...document.body.querySelectorAll<HTMLButtonElement>("[data-computer]")].find((b) => b.title.split("\n")[0] === name)!;

  const folder = () => q<HTMLInputElement>('[data-testid="new-agent-folder-path"]')!.value;

  const modeChip = () => q<HTMLButtonElement>('[data-testid="new-agent-mode"]')!;

  /** Picks a permission mode in the chip's menu. */
  function pickMode(title: string) {
    act(() => modeChip().click());
    act(() => [...document.body.querySelectorAll<HTMLElement>('[role="menuitemradio"]')].find((r) => r.textContent?.includes(title))!.click());
  }

  const textarea = () => q<HTMLTextAreaElement>("textarea")!;

  // the model pill (its tooltip: "engine · model · launcher · effort") and its panel's rows, by key (`model:<launcher>\n<id>`)
  const pill = () => q<HTMLButtonElement>("[data-testid=new-agent-model] [data-model-pill]")!;

  const pillEffort = () => q("[data-testid=new-agent-model] [data-pill-effort]")?.textContent ?? "";

  const row = (key: string) => [...document.body.querySelectorAll<HTMLElement>("[data-panel-row]")].find((r) => r.dataset.panelRow === key)!;

  async function openPanel() {
    act(() => pill().click());
    await act(async () => vi.dynamicImportSettled());
    await flush();
    // These caller tests inspect model actions; disclose the catalog first.
    for (const header of document.body.querySelectorAll<HTMLButtonElement>('[data-panel-launcher][aria-expanded="false"]')) act(() => header.click());
    await flush();
  }

  async function pick(key: string) {
    await openPanel();
    act(() => row(key).click());
    await flush();
  }

  /** One key on the effort slider of the open row flyout (the effort is the form's at once). */
  async function slide(key: string) {
    const slider = q('[data-model-flyout] [role="slider"]')!;
    act(() => { slider.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true })); });
    await flush();
  }

  /** Opens the panel and the flyout of the row that runs now. */
  async function customizeCurrent() {
    await openPanel();
    act(() => q('[data-panel-row][data-current] [data-row-customize]')!.click());
    await flush();
  }

  // The computer opens Codex with no first message too (#4961); false: an older one, whose Codex needs it.
  let codexOptional = true;

  beforeEach(() => {
    codexOptional = true;
    resetModelListsForTests();
    state.machines = [
      { id: "mac", name: "MacBook", online: true },
      { id: "studio", name: "Studio", online: true },
      { id: "nas", name: "NAS", online: false },
    ];
    launched.length = 0;
    localStorage.clear();
    localStorage.setItem("new.machine", "mac");
    localStorage.setItem("new.cwd.mac", "/code/app");
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
      const list = /\/launchers\/([^/]+)\/models/.exec(url);
      if (list) return json(LISTS[decodeURIComponent(list[1])] ?? { models: [] });
      if (url.includes("/launchers")) return json({ launchers: [{ name: "claude", display_name: "Claude", agent: "claude" }, { name: "work", agent: "claude" }, { name: "codex", display_name: "Codex", agent: "codex", agent_type: "codex", prompt_optional: codexOptional }].map(described) });
      return json({ path: "/code", entries: [] });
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

  async function open(key = "a", preset?: { machineId?: string; cwd?: string }) {
    act(() => root.render(<NewAgent key={key} open preset={preset} onClose={() => {}} />));
    await flush();
  }

  describe("New agent's first message for Codex (#4961)", () => {
    it("is required only where the computer needs it, and a Codex start takes it with the start", async () => {
      codexOptional = false;
      await open();
      await pick("model:codex\ngpt-5.5");
      expect(document.body.textContent).toContain("第一条消息");
      expect(document.body.textContent).not.toContain("第一条消息（可选）");
      expect(button("启动")!.disabled).toBe(true);

      codexOptional = true;
      await open("b");
      await pick("model:codex\ngpt-5.5");
      expect(document.body.textContent).toContain("第一条消息（可选）");
      expect(button("启动")!.disabled).toBe(false);
      act(() => button("启动")!.click());
      expect(launched).toEqual([expect.objectContaining({ launcher: "codex", agentType: "codex", inlinePrompt: true, text: "" })]);
    });
  });

  describe("New agent's recent setups (#2134)", () => {
    it("offers no presets before anything started, and remembers a start with the model, mode and effort it sent", async () => {
      await open();
      expect(q('[data-testid="new-agent-presets"]')).toBeNull();
      await pick("model:claude\nopus");
      // the effort in the picked model's flyout: none set, then up three levels
      await customizeCurrent();
      for (const k of ["ArrowRight", "ArrowRight", "ArrowRight"]) await slide(k);
      expect(pillEffort()).toBe("高");
      act(() => pill().click());
      pickMode("计划模式");
      act(() => button("启动")!.click());
      expect(launched).toHaveLength(1);
      expect(loadRecentSetups()).toEqual([{ ...setup({ model: "opus", mode: "plan", effort: "high" }), at: expect.stringMatching(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/) }]);
    });

    it("remembers a Codex start with its launcher and model only", async () => {
      await open();
      pickMode("计划模式"); // a Claude Code choice that stays for this computer's next one
      await pick("model:codex\ngpt-5.5");
      act(() => button("启动")!.click());
      expect(loadRecentSetups()).toEqual([expect.objectContaining({ launcher: "codex", model: "gpt-5.5", agent_type: "codex", mode: "", effort: "" })]);
    });

    it("a preset puts its launcher, model, mode and effort back, marks itself, focuses the first message, and does not start", async () => {
      seed([
        setup({ cwd: "/code/notes-app", launcher: "work", model: "sonnet", mode: "bypassPermissions", effort: "xhigh" }),
        setup({ cwd: "/code/app", launcher: "claude", model: "", mode: "", effort: "" }),
      ]);
      await open();
      expect(presets().map((c) => c.textContent)).toEqual(["work · sonnet · 完全访问 · 极高", "Claude"]);
      act(() => preset("sonnet").click());
      await flush();
      expect(pill().title).toBe("Claude Code · Sonnet 5 · work · 极高");
      expect(modeChip().dataset.mode).toBe("bypassPermissions");
      expect(preset("sonnet").getAttribute("aria-pressed")).toBe("true");
      expect(document.activeElement).toBe(textarea());
      expect(launched).toHaveLength(0);
      // never the computer or the folder: those are the steps before it
      expect(machineChip("MacBook").getAttribute("aria-pressed")).toBe("true");
      expect(folder()).toBe("/code/app");
      // the panel lights what the preset put in
      await openPanel();
      expect(row("model:work\nsonnet").getAttribute("aria-pressed")).toBe("true");
      act(() => pill().click());
      // the form changed by hand: no longer that preset
      await customizeCurrent();
      await slide("ArrowLeft");
      expect(pillEffort()).toBe("高");
      expect(preset("sonnet").getAttribute("aria-pressed")).toBe("false");
      // Start is the user's: it starts what the form holds, where the steps before put it
      await slide("ArrowRight");
      act(() => pill().click());
      act(() => button("启动")!.click());
      expect(launched[0]).toMatchObject({ machineId: "mac", cwd: "/code/app", launcher: "work", model: "sonnet", effort: "xhigh", permissionMode: "bypassPermissions" });
    });

    it("offers the chosen computer's presets only, each configuration once whatever the folder, at most three", async () => {
      seed([
        setup({ cwd: "/code/a", launcher: "claude", model: "opus" }),
        setup({ cwd: "/code/b", launcher: "claude", model: "opus" }), // the same configuration in another folder
        setup({ machine: "studio", launcher: "work", model: "sonnet" }),
        setup({ cwd: "/code/c", launcher: "codex", model: "gpt-5.5", agent_type: "codex" }),
        setup({ cwd: "/code/d", launcher: "claude", model: "sonnet", mode: "plan" }),
        setup({ cwd: "/code/e", launcher: "claude", model: "" }),
      ]);
      await open();
      expect(presets().map((c) => c.textContent)).toEqual(["Claude · opus", "Codex · gpt-5.5", "Claude · sonnet · 计划模式"]);
      act(() => machineChip("Studio").click());
      await flush();
      expect(presets().map((c) => c.textContent)).toEqual(["work · sonnet"]);
    });

    it("offers no preset that follows the model configuration on a hub that has none", async () => {
      seed([setup({ launcher: "", model: "" }), setup({ cwd: "/code/b", launcher: "codex", model: "gpt-5.5", agent_type: "codex" })]);
      await open();
      expect(presets().map((c) => c.textContent)).toEqual(["Codex · gpt-5.5"]);
    });

    it("offers no preset of a launcher the computer no longer has", async () => {
      seed([setup({ launcher: "retired", model: "opus" }), setup({ cwd: "/code/b", launcher: "codex", model: "gpt-5.5", agent_type: "codex" })]);
      await open();
      expect(presets().map((c) => c.textContent)).toEqual(["Codex · gpt-5.5"]);
    });

    it("a Codex preset fills the pill in place", async () => {
      seed([setup({ cwd: "/code/other", launcher: "codex", model: "gpt-5.5", agent_type: "codex" })]);
      await open();
      act(() => preset("gpt-5.5").click());
      await flush();
      expect(folder()).toBe("/code/app");
      expect(pill().title).toBe("Codex · Codex 5.5 · Codex");
      expect(pill().querySelector("[data-pill-engine]")!.getAttribute("data-pill-engine")).toBe("codex");
      expect(preset("gpt-5.5").getAttribute("aria-pressed")).toBe("true");
      expect(launched).toHaveLength(0);
    });

    it("picking a computer brings back its model with the launcher it restores; another launcher starts from the default", async () => {
      localStorage.setItem("new.launcher.studio", "claude");
      seed([
        setup({ machine: "studio", launcher: "codex", model: "gpt-5.5", agent_type: "codex" }),
        setup({ machine: "studio", launcher: "claude", model: "opus" }),
        setup({ machine: "studio", launcher: "claude", model: "sonnet" }),
      ]);
      await open();
      expect(pill().title).toBe("Claude Code · Default · Claude"); // the Mac has no recent setup: the default
      act(() => machineChip("Studio").click());
      await flush();
      expect(pill().title).toBe("Claude Code · Opus 5.5 · Claude");
      await pick("model:work\ndefault");
      expect(pill().title).toBe("Claude Code · Default · work");
      act(() => machineChip("MacBook").click());
      await flush();
      expect(pill().title).toContain("Default");
    });

    it("restores the model on open too", async () => {
      localStorage.setItem("new.launcher.mac", "claude");
      seed([setup({ model: "sonnet" })]);
      await open();
      expect(pill().title).toBe("Claude Code · Sonnet 5 · Claude");
    });

    it("marks Full access with the warning", async () => {
      seed([setup({ mode: "bypassPermissions" }), setup({ cwd: "/code/b", mode: "plan" })]);
      await open();
      const bypass = preset("完全访问");
      expect(bypass.dataset.bypass).toBe("true");
      const mark = [...bypass.querySelectorAll("span")].find((s) => s.textContent?.includes("完全访问") && s.className.includes("text-red"))!;
      expect(mark.querySelector("svg")).not.toBeNull();
      expect(preset("计划模式").dataset.bypass).toBeUndefined();
    });

    it("keeps a folder another page opened it on when a preset is picked", async () => {
      seed([setup({ machine: "studio", cwd: "/code/b", launcher: "work", model: "sonnet" })]);
      await open("p", { machineId: "studio", cwd: "/code/space" });
      expect(folder()).toBe("/code/space");
      act(() => preset("sonnet").click());
      await flush();
      expect(folder()).toBe("/code/space");
      expect(pill().title).toBe("Claude Code · Sonnet 5 · work");
    });
  });
});

// "New agent" as three steps: the computer (online ones first; an offline one dimmed, not pickable, saying since when),
// the folder on it (its recent folders at once from the sessions the hub listed for it, then its own list; picking
// another computer reads its folders and launchers again), then the first message. No branch or worktree option
// anywhere: a start carries the computer and the folder alone.
describe("steps", () => {
  isolateBlock({ swapped });

  // one assistant: its computers are the store's (lib/current-assistant.ts reads the roster, which this store stand-in has none of)
  beforeAll(async () => {
    swapped.current.set("../lib/current-assistant", await (async () => {
      const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
      return { useScopedMachines: () => store.useStore((s) => s.machines) };
    })());
  });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({ getState: () => state, useStore: (selector: (value: typeof state) => unknown) => selector(state), hubHas: () => false }))());
  });

  beforeAll(async () => {
    swapped.current.set("react-dom", await (async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }))(<T,>() => vi.importActual<T>("react-dom")));
  });

  beforeAll(async () => {
    swapped.current.set("../lib/new-agent", await (async (original) => ({ ...(await original<typeof import("../lib/new-agent")>()), launchAgent: (input: Record<string, unknown>) => { launched.push(input); return "local-1"; } }))(<T,>() => vi.importActual<T>("../lib/new-agent")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const hoursAgo = (h: number) => new Date(Date.now() - h * 3600_000).toISOString();

  // each computer's folders as its node lists them (home, with the folders its sessions ran in)
  const LISTINGS: Record<string, unknown> = {
    mac: { path: "/Users/demo", entries: [{ name: "notes", path: "/Users/demo/notes" }], recent: [{ path: "/Users/demo/app", name: "app", last_used: hoursAgo(1) }] },
    box: { path: "/home/build", entries: [{ name: "ci", path: "/home/build/ci" }], recent: [{ path: "/home/build/pipeline", name: "pipeline", last_used: hoursAgo(2) }] },
  };

  let calls: string[];

  let held: Record<string, ((body: unknown) => void) | undefined>;

  let host: HTMLDivElement;

  let root: Root;

  const flush = () => act(async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); });

  const q = <T extends HTMLElement = HTMLElement>(sel: string) => document.body.querySelector<T>(sel);

  const tile = (id: string) => q<HTMLButtonElement>(`[data-computer="${id}"]`)!;

  const tiles = () => [...document.body.querySelectorAll<HTMLButtonElement>("[data-computer]")].map((b) => b.dataset.computer);

  const rows = () => [...document.body.querySelectorAll<HTMLElement>('[role="option"]')].map((r) => r.dataset.folder);

  const button = (text: string) => [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === text)!;

  async function open() {
    await act(async () => root.render(<NewAgent open onClose={() => {}} />));
    await flush();
  }

  beforeEach(() => {
    resetModelListsForTests();
    state.machines = [
      { id: "nas", name: "Archive NAS", online: false, last_seen: hoursAgo(3), error_code: "link_offline" },
      { id: "mac", name: "Studio Mac", online: true },
      { id: "box", name: "Build box", online: true },
    ];
    state.sessions = {};
    launched.length = 0;
    calls = [];
    held = {};
    localStorage.clear();
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = new URL(String(input), "http://hub.invalid");
      calls.push(url.pathname);
      const mid = url.pathname.split("/")[4];
      if (url.pathname.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
      if (url.pathname.endsWith("/dirs")) {
        if (mid in held) return new Promise<Response>((resolve) => { held[mid] = (body) => resolve(json(body)); });
        return json(LISTINGS[mid] ?? { path: "/", entries: [] });
      }
      if (url.pathname.includes("/launchers/") && url.pathname.endsWith("/models")) return json({ agent: "claude", models: [] });
      if (url.pathname.endsWith("/launchers")) return json({ launchers: [described({ name: "claude", agent: "claude" })] });
      return json({});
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

  describe("New agent's computer step", () => {
    it("lists the computers online first; an offline one is dimmed, can't be picked and says since when, the hub's reason on hover", async () => {
      await open();
      expect(tiles()).toEqual(["mac", "box", "nas"]);
      expect(tile("mac").getAttribute("aria-pressed")).toBe("true");
      const away = tile("nas");
      expect(away.disabled).toBe(true);
      expect(away.textContent).toContain(t("newagent.offline_since", { ago: "3小时前" }));
      expect(away.title).toContain(t("lib-add-computer.code_link_offline"));
      expect(tile("box").textContent).toContain(t("machines.online"));
      act(() => away.click());
      await flush();
      expect(tile("mac").getAttribute("aria-pressed")).toBe("true");
    });

    it("picking another computer reads its folders and launchers, showing its sessions' folders until it answers", async () => {
      state.sessions = { box: [{ machine_id: "box", session_id: "s1", cwd: "/home/build/from-session", activity_at: hoursAgo(1), status: "idle" }] };
      await open();
      expect(rows()).toEqual(["/Users/demo/app"]);
      held.box = undefined; // the box's folders wait until the test answers
      act(() => tile("box").click());
      await flush();
      expect(tile("box").getAttribute("aria-pressed")).toBe("true");
      expect(calls).toContain("/api/v1/machines/box/dirs");
      expect(calls).toContain("/api/v1/machines/box/launchers");
      expect(rows()).toEqual(["/home/build/from-session"]); // at once, from the sessions the hub listed for it
      await act(async () => held.box!(LISTINGS.box));
      await flush();
      expect(rows()).toEqual(["/home/build/pipeline"]); // then the computer's own list
      expect(q('[data-testid="new-agent-summary"]')!.textContent).toContain("Build box");
    });

    it("with no computer online, says so and asks for none of its folders", async () => {
      state.machines = state.machines.map((m) => ({ ...m, online: false }));
      await open();
      expect(q('[data-testid="new-agent-all-offline"]')!.textContent).toBe(t("newagent.all_offline"));
      expect(q('[data-testid="new-agent-folder"]')).toBeNull();
      expect(q('[data-testid="new-agent-folder-waits"]')!.textContent).toBe(t("newagent.folder_needs_computer"));
      expect(calls.some((c) => c.endsWith("/dirs"))).toBe(false);
      expect(button(t("newagent.start")).disabled).toBe(true);
      expect(calls.some((c) => c.endsWith("/launchers"))).toBe(false);
      const model = q<HTMLButtonElement>('[data-testid="new-agent-model"] [data-model-pill]')!;
      expect(model.disabled).toBe(false);
      await act(async () => {
        model.click();
        await vi.dynamicImportSettled();
      });
      expect(q("[data-model-panel]")).not.toBeNull();
    });
  });

  describe("New agent starts with the computer and the folder alone", () => {
    it("offers no branch or worktree, asks the computer nothing about Git, and sends no branch with the start", async () => {
      await open();
      const text = document.body.textContent ?? "";
      expect(text).not.toMatch(/worktree|分支|branch/i);
      expect(document.body.querySelector('[role="switch"]')).toBeNull();
      act(() => [...document.body.querySelectorAll<HTMLElement>('[role="option"]')].find((r) => r.dataset.folder === "/Users/demo/app")!.click());
      await flush();
      expect(q('[data-testid="new-agent-summary"]')!.textContent).toBe("Studio Mac·~/app");
      act(() => button(t("newagent.start")).click());
      expect(launched).toHaveLength(1);
      expect(launched[0]).toMatchObject({ machineId: "mac", cwd: "/Users/demo/app", launcher: "claude" });
      expect(Object.keys(launched[0]).filter((k) => /branch|worktree/i.test(k))).toEqual([]);
      expect(calls.some((c) => c.includes("worktree"))).toBe(false);
      expect(localStorage.getItem("new.cwd.mac")).toBe("/Users/demo/app");
    });

    it("starts from the folder field with ⌘↵", async () => {
      await open();
      const path = q<HTMLInputElement>('[data-testid="new-agent-folder-path"]')!;
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(path, "/Users/demo/notes");
        path.dispatchEvent(new Event("input", { bubbles: true }));
      });
      await act(async () => { path.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", metaKey: true, bubbles: true })); });
      expect(launched).toEqual([expect.objectContaining({ machineId: "mac", cwd: "/Users/demo/notes" })]);
    });
  });
});

// "New agent" with a model ID typed by hand (#1644), in the model panel (#5104): a search that names no listed model
// offers "Use “…”", and the pick survives the lists being read again (each opening reads them) and goes with the start;
// a launcher that fixes its own --model offers its Default row alone and no typed ID; the IDs typed before can be
// forgotten (off at once, back where they were when the hub says no).
describe("typed", () => {
  isolateBlock({ swapped });

  // one assistant: its computers are the store's (lib/current-assistant.ts reads the roster, which this store stand-in has none of)
  beforeAll(async () => {
    swapped.current.set("../lib/current-assistant", await (async () => {
      const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
      return { useScopedMachines: () => store.useStore((s) => s.machines) };
    })());
  });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({
      getState: () => state,
      useStore: (selector: (value: typeof state) => unknown) => selector(state),
      hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
    }))());
  });

  beforeAll(async () => {
    swapped.current.set("react-dom", await (async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }))(<T,>() => vi.importActual<T>("react-dom")));
  });

  beforeAll(async () => {
    swapped.current.set("../lib/new-agent", await (async (original) => ({ ...(await original<typeof import("../lib/new-agent")>()), launchAgent: (input: Record<string, unknown>) => { launched.push(input); return "local-1"; } }))(<T,>() => vi.importActual<T>("../lib/new-agent")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  const models = () => ({ agent: "claude", models: [
    { id: "default", name: "Default", default: true },
    { id: "opus", name: "Opus 5.5" },
    { id: "vendor/model-x", name: "vendor/model-x", description: "之前用过的模型 ID", custom: true },
  ] });

  let host: HTMLDivElement;

  let root: Root;

  let forgetStatus = 200;

  let listBody: () => unknown = models;

  const requests: { method: string; url: string }[] = [];

  const flush = () => act(async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); });

  const button = (text: string) => [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === text)!;

  const pill = () => document.body.querySelector<HTMLButtonElement>("[data-testid=new-agent-model] [data-model-pill]")!;

  const panel = () => document.body.querySelector<HTMLElement>("[data-model-panel]");

  const search = () => panel()!.querySelector<HTMLInputElement>("input")!;

  const rows = () => [...document.body.querySelectorAll<HTMLElement>("[data-panel-row]")];

  const row = (key: string) => rows().find((r) => r.dataset.panelRow === key);

  const listReads = () => requests.filter((r) => r.url.includes("/launchers/claude/models")).length;

  function type(el: HTMLInputElement, value: string) {
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    act(() => {
      setter.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  beforeEach(() => {
    resetModelListsForTests();
    state.machines = [{ id: "mac", name: "Mac", online: true }];
    launched.length = 0;
    requests.length = 0;
    forgetStatus = 200;
    listBody = models;
    localStorage.clear();
    localStorage.setItem("new.cwd.mac", "/code/app");
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      requests.push({ method: init?.method ?? "GET", url });
      if (url.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
      if (url.includes("/models/custom")) return forgetStatus === 200 ? json({ ok: true }) : json({ error: "数据库暂时不可用" }, forgetStatus);
      if (url.includes("/launchers/") && url.includes("/models")) return json(listBody());
      if (url.includes("/launchers")) return json({ launchers: [described({ name: "claude", agent: "claude" })] });
      return json({ path: "/code", entries: [] });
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

  async function open() {
    act(() => root.render(<><NewAgent open onClose={() => {}} /><Toasts /></>));
    await flush();
  }

  async function openPanel() {
    act(() => pill().click());
    await act(async () => vi.dynamicImportSettled());
    await flush();
    // These caller tests inspect model actions; disclose the catalog first.
    for (const header of document.body.querySelectorAll<HTMLButtonElement>('[data-panel-launcher][aria-expanded="false"]')) act(() => header.click());
    await flush();
  }

  describe("New agent: a typed model ID (#1644)", () => {
    it("keeps the typed pick when the lists are read again, and starts with it", async () => {
      await open();
      await openPanel();
      type(search(), "acme/coder-9");
      const use = row("typed:claude\nacme/coder-9")!;
      expect(use.textContent).toContain("使用「acme/coder-9」");
      act(() => use.click());
      await flush();
      expect(panel()).toBeNull();
      expect(pill().title).toContain("coder-9");
      // the next opening reads the list again: the ID isn't in it, and stays the pick, on a row of its own
      const reads = listReads();
      await openPanel();
      expect(listReads()).toBe(reads + 1);
      expect(row("model:claude\nacme/coder-9")!.getAttribute("aria-pressed")).toBe("true");
      act(() => pill().click());
      expect(pill().title).toContain("coder-9");
      act(() => button("启动").click());
      expect(launched[0]).toMatchObject({ machineId: "mac", launcher: "claude", model: "acme/coder-9" });
    });

    it("offers only the Default row, with why, for a launcher that passes its own --model, also with an empty list", async () => {
      listBody = () => ({ agent: "claude", models: [], locked: "启动器固定了模型参数" });
      await open();
      await openPanel();
      expect(rows().map((r) => r.dataset.panelRow)).toEqual(["model:claude\ndefault"]);
      // Expanded launcher rows keep the existing description of the fixed model.
      expect(row("model:claude\ndefault")!.textContent).toContain("启动器固定了模型参数");
      // and a search for an ID offers no "Use …"
      type(search(), "acme/coder-9");
      expect(rows().some((r) => r.dataset.panelRow?.startsWith("typed:"))).toBe(false);
      act(() => pill().click());
      act(() => button("启动").click());
      expect(launched[0]?.model).toBeUndefined();
    });

    it("forgets an ID typed before at once, and puts it back with why when the hub says no", async () => {
      forgetStatus = 500;
      await open();
      await openPanel();
      const forget = () => document.body.querySelector<HTMLButtonElement>('button[aria-label="忘记「vendor/model-x」"]');
      act(() => forget()!.click());
      expect(forget()).toBeNull(); // gone before the hub answers
      await flush();
      const del = requests.find((r) => r.method === "DELETE")!;
      expect(del.url).toContain("/machines/mac/launchers/claude/models/custom?model=vendor%2Fmodel-x");
      expect(forget()).not.toBeNull(); // back
      expect(document.body.textContent).toMatch(/没能忘记「vendor\/model-x」：.*数据库暂时不可用/);
    });
  });
});

// "New agent"'s ultracode switch (#3428): in the flyout of the model that runs (#5104: the model panel's, under its
// thinking effort) for Claude Code on a hub that has it, off each time the sheet opens (never remembered), marked on the
// model pill while on, grayed with why when the computer's Claude Code is too old, and sent only when on.
describe("ultracode", () => {
  isolateBlock({ swapped });

  // one assistant: its computers are the store's (lib/current-assistant.ts reads the roster, which this store stand-in has none of)
  beforeAll(async () => {
    swapped.current.set("../lib/current-assistant", await (async () => {
      const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
      return { useScopedMachines: () => store.useStore((s) => s.machines) };
    })());
  });

  beforeAll(async () => {
    swapped.current.set("../lib/store", await (() => ({
      getState: () => stateUltracode,
      useStore: (selector: (value: typeof stateUltracode) => unknown) => selector(stateUltracode),
      hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
    }))());
  });

  beforeAll(async () => {
    swapped.current.set("react-dom", await (async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }))(<T,>() => vi.importActual<T>("react-dom")));
  });

  beforeAll(async () => {
    swapped.current.set("../lib/new-agent", await (async (original) => ({ ...(await original<typeof import("../lib/new-agent")>()), launchAgent: (input: Record<string, unknown>) => { launched.push(input); return "local-1"; } }))(<T,>() => vi.importActual<T>("../lib/new-agent")));
  });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  let host: HTMLDivElement;

  let root: Root;

  let launcher: Launcher = { name: "claude", agent: "claude" };

  const flush = () => act(async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); });

  const theSwitch = () => document.body.querySelector<HTMLButtonElement>('[data-testid="new-agent-ultracode"] [role="switch"]');

  const button = (text: string) => [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === text)!;

  const pill = () => document.body.querySelector<HTMLButtonElement>("[data-testid=new-agent-model] [data-model-pill]")!;

  /** The workflow mark, after the thinking effort. */
  const mark = () => document.body.querySelector("[data-testid=new-agent-model] [data-level-pill] [data-ultracode-mark]");

  const flyout = () => document.body.querySelector<HTMLElement>("[data-model-flyout]");

  /** Opens the sheet, then the model pill's panel and the flyout of the model that runs (where the switch is). */
  async function open(key: string) {
    act(() => root.render(<NewAgent key={key} open onClose={() => {}} />));
    await flush();
    act(() => pill().click());
    await act(async () => vi.dynamicImportSettled());
    await flush();
    act(() => document.body.querySelector<HTMLButtonElement>("[data-panel-row][data-current] [data-row-customize]")!.click());
    await flush();
    expect(flyout()).not.toBeNull();
  }

  beforeEach(() => {
    resetModelListsForTests();
    stateUltracode.features = ["ultracode"];
    stateUltracode.machines = [{ id: "mac", name: "Mac", online: true, claude_version: "2.1.320" }];
    launcher = { name: "claude", agent: "claude" };
    launched.length = 0;
    localStorage.clear();
    localStorage.setItem("new.cwd.mac", "/code/app");
    (mediaStub.use = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("/model-config/purposes/")) return json({ error: "not found" }, 404);
      if (url.includes("/launchers/") && url.includes("/models")) return json({ models: [] });
      if (url.includes("/launchers")) return json({ launchers: [described(launcher)] });
      if (url.includes("/usage/windows")) return json({ accounts: [] });
      return json({ path: "/code", entries: [] });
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

  describe("New agent's ultracode switch", () => {
    it("is off, and a start with it left off sends nothing", async () => {
      await open("a");
      expect(theSwitch()!.getAttribute("aria-checked")).toBe("false");
      expect(document.body.querySelector('[data-testid="new-agent-ultracode"]')!.textContent).toContain("每个任务都编排多 Agent workflow · 很费额度 · 只对本会话");
      act(() => button("启动").click());
      expect(launched).toHaveLength(1);
      expect(launched[0].ultracode).toBeUndefined();
    });

    it("turned on, the pill shows it and the start asks for it", async () => {
      await open("b");
      expect(mark()).toBeNull();
      act(() => theSwitch()!.click());
      expect(theSwitch()!.getAttribute("aria-checked")).toBe("true");
      expect(mark()).not.toBeNull();
      act(() => button("启动").click());
      expect(launched[0]).toMatchObject({ machineId: "mac", cwd: "/code/app", ultracode: true });
    });

    it("is off again the next time the sheet opens: the choice is not remembered", async () => {
      await open("c");
      act(() => theSwitch()!.click());
      act(() => root.render(<NewAgent key="c" open={false} onClose={() => {}} />));
      await open("c");
      expect(theSwitch()!.getAttribute("aria-checked")).toBe("false");
      expect(mark()).toBeNull();
      expect(JSON.stringify({ ...localStorage })).not.toContain("ultracode");
    });

    it("grayed with why when this computer's Claude Code is too old, and not sent", async () => {
      stateUltracode.machines = [{ id: "mac", name: "Mac", online: true, claude_version: "2.1.250" }];
      await open("d");
      expect(theSwitch()!.disabled).toBe(true);
      expect(document.body.querySelector('[data-testid="new-agent-ultracode"] [data-ultracode-line]')!.textContent).toBe("这台电脑的 Claude Code 是 2.1.250，要 2.1.284 或更新才能开 ultracode");
      act(() => theSwitch()!.click());
      expect(mark()).toBeNull();
      act(() => button("启动").click());
      expect(launched[0].ultracode).toBeUndefined();
    });

    it("uses the advertised decision even when a legacy version check would disagree", async () => {
      stateUltracode.machines[0] = { ...stateUltracode.machines[0], claude_version: "2.1.250", ultracode_start: { agent: "claude" } };
      await open("declared");
      expect(theSwitch()!.disabled).toBe(false);
    });

    it.each(["persona", "zshrc"])("honors companion routing for a %s launcher", async (source) => {
      launcher = { ...launcher, source };
      stateUltracode.machines[0].ultracode_start = { agent: "" };
      await open(source);
      expect(theSwitch()).toBeNull();
    });

    it("does not offer a terminal workflow to a runtime that starts the same agent", async () => {
      launcher = { ...launcher, source: "example-runtime" };
      stateUltracode.machines[0].ultracode_start = { agent: "claude" };
      await open("runtime");
      expect(theSwitch()).toBeNull();
    });

    it("not there on an older hub, nor for a Codex launcher", async () => {
      stateUltracode.features = [];
      // the flyout is open (open() checks it), without the switch
      await open("e");
      expect(theSwitch()).toBeNull();
      act(() => root.unmount());
      root = createRoot(host);
      stateUltracode.features = ["ultracode"];
      launcher = { name: "codex", agent: "codex" };
      await open("f");
      expect(theSwitch()).toBeNull();
    });
  });
});
