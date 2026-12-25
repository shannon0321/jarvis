// @vitest-environment jsdom
import { act, StrictMode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../i18n";
import {
  agentsChanged,
  type AgentSession,
  type AgentSourceStatus,
  refreshAgentSessions,
  resetAgents,
} from "../lib/agents";
import { reset } from "../lib/store";
import { Sidebar } from "./Sidebar";
import { PersonalAgents } from "./SidebarRows";
import { isolateBlock } from "../test-support/shared-suite";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((media: string) => ({ matches: false, media, addEventListener() {}, removeEventListener() {} })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The paged list draws the rows that fit its scroll parent, which jsdom gives no size.
function sizeScrollParent() {
  const css = document.createElement("style");
  css.textContent = ".overflow-y-auto { overflow-y: auto }";
  document.head.append(css);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(700);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(300);
  return () => { css.remove(); vi.restoreAllMocks(); };
}

// Exercise the real sidebar and REST client: failures must be readable without hover and recover in place.
describe("personal error", () => {
  isolateBlock({ language: true });

  const example: AgentSession = { id: "example:agent", source: "example", sessionKey: "agent", provider: "example", title: "Example personal agent", canSend: true, unreadCount: 0, rankTimeMs: 1 };

  const response = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

  let host: HTMLDivElement, root: Root, unsize: () => void;

  let sessions: () => Promise<Response>;

  let calls: number;

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  const retry = () => [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("sidebar.retry"));

  const open = async () => {
    // A cold failure now hides this optional entry; retry UI belongs to previously loaded conversations.
    const next = sessions;
    sessions = async () => response({ sessions: [example] });
    await act(async () => { await refreshAgentSessions(); });
    sessions = next;
    calls = 0;
    await act(async () => { await refreshAgentSessions(); });
    await act(async () => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
    await flush();
  };

  beforeEach(async () => {
    await initI18n("en");
    unsize = sizeScrollParent();
    localStorage.clear();
    resetAgents();
    calls = 0;
    sessions = async () => response({ error: "Example gateway is unavailable" }, 503);
    vi.stubGlobal("fetch", async (url: string) => {
      const path = new URL(url, "https://example.invalid").pathname;
      if (path === "/api/v1/agents/sessions") { calls++; return sessions(); }
      if (path === "/api/v1/agents") return response({ sources: [{ source: "example", enabled: true }] });
      return response({});
    });
    history.replaceState(null, "", "/");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    resetAgents();
    unsize();
    vi.unstubAllGlobals();
  });

  describe("personal agents load failures in the sidebar", () => {
    it("shows the reason in the page and retries once while the request is pending", async () => {
      await open();
      expect(host.textContent).toContain("Example gateway is unavailable");
      expect(retry()).toBeTruthy();

      let answer!: (value: Response) => void;
      sessions = () => new Promise<Response>((resolve) => { answer = resolve; });
      const button = retry()!;
      await act(async () => button.click());
      await flush();
      expect(button.disabled).toBe(true);
      expect(button.textContent).toBe(t("sidebar.loading"));
      expect(host.textContent).toContain("Example gateway is unavailable");
      await act(async () => { button.click(); button.click(); });
      expect(calls).toBe(2);

      await act(async () => answer(response({ sessions: [example] })));
      await flush();
      expect(host.textContent).not.toContain("Example gateway is unavailable");
      expect(retry()).toBeUndefined();
      expect(host.querySelector('a[href*="example%3Aagent"]')?.textContent).toContain(example.title);
      expect(calls).toBe(2);
    });

    it("keeps a failed retry available and uses the shared network error explanation", async () => {
      await open();
      expect(retry()).toBeTruthy();
      sessions = async () => { throw new TypeError("Failed to fetch"); };
      await act(async () => retry()!.click());
      await flush();
      expect(host.textContent).toContain(t("lib-api.cant_reach_hub"));
      expect(host.textContent).not.toContain("Failed to fetch");
      expect(retry()?.disabled).toBe(false);

      sessions = async () => response({ sessions: [example] });
      await act(async () => retry()!.click());
      await flush();
      expect(host.textContent).toContain(example.title);
      expect(host.textContent).not.toContain(t("lib-api.cant_reach_hub"));
      expect(calls).toBe(3);
    });

    it("keeps previously loaded agents visible on failure and preserves the successful empty state", async () => {
      sessions = async () => response({ sessions: [example] });
      await open();
      sessions = async () => response({ error: "Example refresh failed" }, 503);
      await act(async () => { await refreshAgentSessions(); });
      await flush();
      expect(host.textContent).toContain(example.title);
      expect(host.textContent).toContain("Example refresh failed");

      sessions = async () => response({ sessions: [] });
      await act(async () => retry()!.click());
      await flush();
      expect(host.textContent).not.toContain(example.title);
      expect(host.textContent).not.toContain(t("sidebar.personal_agents"));
      expect(retry()).toBeUndefined();
    });
  });
});

// Through the real sidebar and REST client: a personal agent's ⋯ / right click offers "Remove from list", which posts
// the hide, takes the row out at once and keeps it out once the hub's list no longer has it.
describe("personal hide", () => {
  isolateBlock({ language: true });

  const keep: AgentSession = { id: "example:keep", source: "example", sessionKey: "keep", provider: "example", title: "Kept agent", canSend: true, unreadCount: 0, rankTimeMs: 2 };

  const gone: AgentSession = { id: "example:gone", source: "example", sessionKey: "gone", provider: "example", title: "Removed agent", canSend: true, unreadCount: 3, rankTimeMs: 1 };

  const response = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

  let host: HTMLDivElement, root: Root, unsize: () => void;

  let listed: AgentSession[];

  let posts: string[];

  let hideStatus: number;

  const flush = async () => { for (let i = 0; i < 10; i++) await act(async () => { await Promise.resolve(); }); };

  const rowOf = (title: string) => [...host.querySelectorAll<HTMLAnchorElement>("aside a")].find((a) => a.textContent?.includes(title));

  beforeEach(async () => {
    await initI18n("en");
    unsize = sizeScrollParent();
    localStorage.clear();
    resetAgents();
    listed = [keep, gone];
    posts = [];
    hideStatus = 200;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      const path = new URL(url, "https://example.invalid").pathname;
      if (init?.method === "POST") {
        posts.push(path);
        if (path.endsWith("/hide")) {
          if (hideStatus !== 200) return response({ error: "gateway refused" }, hideStatus);
          listed = listed.filter((s) => s.id !== gone.id);
        }
        return response({ ok: true });
      }
      if (path === "/api/v1/agents/sessions") return response({ sessions: listed });
      if (path === "/api/v1/agents") return response({ sources: [{ source: "example", enabled: true }] });
      return response({});
    });
    history.replaceState(null, "", "/");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () => { await refreshAgentSessions(); });
    await act(async () => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
    await flush();
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    document.body.querySelectorAll("[role=menu]").forEach((m) => m.remove());
    reset();
    resetAgents();
    unsize();
    vi.unstubAllGlobals();
  });

  const removeFromMenu = async (title: string) => {
    const row = rowOf(title)!;
    await act(async () => row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true })));
    await flush();
    const item = [...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find((b) => b.textContent?.includes(t("lib-agents.remove")));
    expect(item).toBeTruthy();
    await act(async () => item!.click());
    await flush();
  };

  describe("removing a personal agent from the sidebar", () => {
    it("posts the hide and the row leaves the list", async () => {
      expect(rowOf("Removed agent")).toBeTruthy();
      await removeFromMenu("Removed agent");
      expect(posts).toEqual(["/api/v1/agents/sessions/example%3Agone/hide"]);
      expect(rowOf("Removed agent")).toBeUndefined();
      expect(rowOf("Kept agent")).toBeTruthy();
    });

    it("keeps the row when the hub refuses", async () => {
      hideStatus = 404;
      await removeFromMenu("Removed agent");
      expect(rowOf("Removed agent")).toBeTruthy();
    });
  });
});

// Exercise the mounted entry through the real REST client and both list stores, including cold and live updates.
describe("personal visibility", () => {
  isolateBlock({ language: true });

  const example: AgentSession = { id: "example:agent", source: "example", sessionKey: "agent", provider: "example", title: "Example personal agent", canSend: true, unreadCount: 0, rankTimeMs: 1 };

  const ready: AgentSourceStatus = { source: "example", enabled: true, accounts: [{ id: "example-account" }] };

  const response = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

  let host: HTMLDivElement, root: Root;

  let listed: AgentSession[];

  let sources: AgentSourceStatus[];

  let readSessions: () => Promise<Response>;

  let readSources: () => Promise<Response>;

  const hidden = () => expect(host.innerHTML).toBe("");

  const shown = () => expect(host.textContent).toContain(t("sidebar.personal_agents"));

  const update = () => act(async () => agentsChanged([]));

  beforeEach(async () => {
    await initI18n("en");
    localStorage.clear();
    resetAgents();
    listed = [example];
    sources = [ready];
    readSessions = async () => response({ sessions: listed });
    readSources = async () => response({ sources });
    vi.stubGlobal("fetch", async (url: string) => {
      const path = new URL(url, "https://example.invalid").pathname;
      if (path === "/api/v1/agents/sessions") return readSessions();
      if (path === "/api/v1/agents") return readSources();
      return response({});
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    resetAgents();
    vi.unstubAllGlobals();
  });

  async function mount() {
    await act(async () => root.render(<StrictMode><PersonalAgents activeKey="" go={() => () => {}} /></StrictMode>));
  }

  const load = () => act(async () => { await refreshAgentSessions(); });

  // Setup gates the entire section before the list store is selected.
  describe("Personal agents setup with stale sessions", () => {
    it.each(["missing", "disabled", "no_accounts"])("hides the entire section for setup %s even with stale sessions", async (setup) => {
      sources = [{ ...ready, setup }];
      await mount();
      await load();
      hidden();
    });

    it.each([
      { status: [] as AgentSourceStatus[] },
      { status: [{ ...ready, accounts: [] }] },
      { status: [{ ...ready, enabled: false }] },
    ])("hides unconfigured sources %j", async ({ status }) => {
      sources = status;
      await mount();
      await load();
      hidden();
    });
  });

  describe("Personal agents visibility", () => {
    it("hides a configured source with no sessions", async () => {
      listed = [];
      await mount();
      await load();
      hidden();
    });

    it("shows configured sessions only after setup finishes loading", async () => {
      let answer!: (value: Response) => void;
      readSources = () => new Promise<Response>((resolve) => { answer = resolve; });
      await mount();
      hidden();
      let pull!: Promise<void>;
      await act(async () => { pull = refreshAgentSessions(); });
      hidden();
      await act(async () => { answer(response({ sources })); await pull; });
      shown();
      expect(host.querySelector("[data-paged-sessions=personal]")?.getAttribute("data-loaded-sessions")).toBe("1");
    });

    it("waits for sessions when setup arrives first", async () => {
      const answers: ((value: Response) => void)[] = [];
      readSessions = () => new Promise<Response>((resolve) => answers.push(resolve));
      await mount();
      let pull!: Promise<void>;
      await act(async () => { pull = refreshAgentSessions(); });
      hidden();
      await act(async () => { answers.forEach((answer) => answer(response({ sessions: listed }))); await pull; });
      shown();
    });

    it("stays hidden after a cold failure and appears after an agents event recovers", async () => {
      readSessions = async () => response({ error: "Example load failed" }, 503);
      await mount();
      await load();
      hidden();
      readSessions = async () => response({ sessions: listed });
      await update();
      shown();
    });

    it("waits for a failed source read to recover", async () => {
      readSources = async () => response({ error: "Example source failed" }, 503);
      await mount();
      await load();
      hidden();
      readSources = async () => response({ sources });
      await update();
      shown();
    });

    it("reacts to setup and session changes without remounting or a page reload", async () => {
      sources = [{ ...ready, setup: "disabled" }];
      listed = [];
      await mount();
      await load();
      hidden();
      sources = [ready];
      await update();
      hidden();
      listed = [example];
      await update();
      shown();
      sources = [{ ...ready, setup: "no_accounts" }];
      await update();
      hidden();
      sources = [ready];
      await update();
      shown();
      listed = [];
      await update();
      hidden();
    });
  });
});
