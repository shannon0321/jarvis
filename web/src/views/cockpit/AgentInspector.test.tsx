// @vitest-environment jsdom
// Option A right-rail Agent Live Inspector & 32px sticky AgentLiveStrip behavioral tests:
// - Owner hard boundary: Main Chat NEVER renders the 32px live summary strip
// - Path A-1: Direct Agent entry lands in AgentInspector with ‹ Task (or ‹ Tasks for independent Agent)
// - Path A-2: Tree openAgentBeside keeps tree + shows 32px sticky strip → 1-click ColumnTurn into AgentInspector → Back/Esc returns
// - 4 live telemetry blocks (context meter + collapsed breakdown, foreground sanitized commands + jumpToCall,
//   3-tier background commands with 700ms DrawnTick hold & dual folding, 3-tier Model A + Model B internal subagents)
// - Zero-data auto-hide (0px empty blocks) & quiet copyable footer.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({
    matches: query.includes("reduce"),
    media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

import { t } from "../../i18n";
import { provideBackgroundChat } from "../../lib/background-panel";
import { column, useColumn } from "../../lib/entry";
import { openAgentBeside } from "../../lib/handoff";
import { provideInspectorChat } from "../../lib/inspector-chat";
import { getPanel } from "../../lib/panel";
import { resetPathPresence } from "../../lib/path-presence";
import { getState, reset, upsertSession } from "../../lib/store";
import { useSubagentLink } from "../../lib/subagent-link";
import type { ContextTelemetry, Item, Session } from "../../lib/types";
import { type Bar, PageBar } from "../../ui/PageHead";
import { AgentInspector } from "./AgentInspector";
import { AgentLiveStrip } from "./AgentLiveStrip";
import { MissionProvider } from "./mission-context";
import { ColumnPage, StandingRail } from "./RailHost";
import { TurnToItsTask } from "./use-agent-tasks";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

const baseSession = (over: Partial<Session> = {}): Session => ({
  machine_id: "m1",
  session_id: "s1",
  title: "Fix push latency",
  cwd: "/work/persona",
  repo_root: "/work/persona",
  branch: "fix/sync",
  status: "idle",
  state: "idle",
  model: "example-model",
  effort: "xhigh",
  ...over,
});

beforeEach(() => {
  reset();
  resetPathPresence();
  history.replaceState(null, "", "/");
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  Object.assign(getState(), {
    conn: "online",
    loaded: true,
    todosLoaded: true,
    todosSupported: true,
    machines: [{ id: "m1", name: "devbox", online: true }],
    assistant: { machine_id: "m1", main: "main-chat", conversations: [{ machine_id: "m1", session_id: "main-chat", assistant: true, cwd: "/work/persona", status: "idle" }] },
    sessions: { m1: [{ machine_id: "m1", session_id: "main-chat", assistant: true, cwd: "/work/persona", status: "idle" } as Session] },
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  history.replaceState(null, "", "/");
  reset();
  resetPathPresence();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const settle = async () => {
  for (let i = 0; i < 4; i++) {
    await act(async () => {
      await vi.dynamicImportSettled();
      await Promise.resolve();
    });
  }
};

describe("Owner hard boundary: 32px AgentLiveStrip", () => {
  it("NEVER renders on Main Chat (neither when agent is undefined nor when agent points to Main)", async () => {
    await act(async () => root.render(<AgentLiveStrip agent={undefined} />));
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();

    await act(async () => root.render(<AgentLiveStrip agent={{ mid: "m1", sid: "main-chat" }} />));
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
  });

  it("renders fixed 32px sticky bar ONLY when focused on a specific Agent and opens Option A inspector on click", async () => {
    upsertSession(baseSession({
      status: "working",
      state: "working",
      facets: { context_telemetry: { used_tokens: 340_000, limit_tokens: 850_000 } },
      background: [{ id: "bg1", kind: "shell", command: "tail -f /tmp/hub.log" }],
      subagents: [{ id: "sub1", session_id: "s1@sub1", description: "Explorer", running: true }],
    }));
    const release = provideInspectorChat("m1", "s1", {
      items: [
        { id: "u1", seq: 1, role: "user", kind: "text", text: "Test" },
        { id: "c1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call_1", tool_name: "Bash", tool_input: { command: "go test ./internal/hub" }, facets: { tool: { name: "Bash", kind: "execute" } } },
      ],
      hasEarlier: false,
      children: [],
    });
    try {
      openAgentBeside("m1", "s1");
      await act(async () => root.render(<AgentLiveStrip agent={{ mid: "m1", sid: "s1" }} />));
      const strip = host.querySelector<HTMLElement>("[data-agent-live-strip]")!;
      expect(strip).not.toBeNull();
      expect(strip.className).toContain("h-8");
      expect(strip.className).toContain("sticky");
      expect(strip.textContent).toContain("40%");
      expect(strip.textContent).toContain("go test ./internal/hub");
      expect(strip.textContent).toContain("1 后台");
      expect(strip.textContent).toContain("1 子代理");

      await act(async () => strip.querySelector<HTMLButtonElement>("[data-agent-live-open]")!.click());
      expect(column().inspector).toBe(true);
    } finally {
      release();
    }
  });
});

describe("Option A A-1 & A-2 drilldown in StandingRail", () => {
  it("supports A-2 tree → 32px bar → Inspector → Esc back to tree, and A-1 direct Agent → Inspector → ‹ Task", async () => {
    const todo = { id: "t1", title: "Release Sync", created_at: "2026-12-25T09:00:00Z", updated_at: "2026-12-25T10:00:00Z", agents: [{ machine_id: "m1", session_id: "s1" }] };
    Object.assign(getState(), { todos: [todo] });
    upsertSession(baseSession({
      todo: { id: "t1", title: "Release Sync" },
      facets: { context_telemetry: { used_tokens: 200_000, limit_tokens: 500_000 } },
    }));

    function RailHarness({ agent }: { agent?: { mid: string; sid: string } }) {
      const col = useColumn();
      return (
        <MissionProvider>
          {agent && col.task === undefined && <TurnToItsTask agent={agent} />}
          <StandingRail column={col} agent={agent} />
        </MissionProvider>
      );
    }

    // A-1: Direct open of Agent s1 lands straight in AgentInspector with ‹ Release Sync
    history.replaceState(null, "", "/s/m1/s1");
    await act(async () => root.render(<RailHarness agent={{ mid: "m1", sid: "s1" }} />));
    await settle();
    expect(host.querySelector("[data-agent-inspector]")).not.toBeNull();
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
    expect(host.querySelector("[data-page-back]")?.textContent).toBe("Release Sync");

    // Click ‹ Release Sync → slides back to TaskPage with 32px AgentLiveStrip
    await act(async () => host.querySelector<HTMLButtonElement>("[data-page-back]")!.click());
    await settle();
    expect(host.querySelector("[data-agent-inspector]")).toBeNull();
    expect(host.querySelector("[data-agent-live-strip]")).not.toBeNull();

    // A-2: Click 32px strip → enters AgentInspector (with column.was = task)
    await act(async () => host.querySelector<HTMLButtonElement>("[data-agent-live-open]")!.click());
    await settle();
    expect(host.querySelector("[data-agent-inspector]")).not.toBeNull();

    // Press Esc inside StandingRail → pops back to TaskPage!
    const pop = new Promise<void>((done) => addEventListener("popstate", () => done(), { once: true }));
    const backBtn = host.querySelector<HTMLButtonElement>("[data-page-back]")!;
    backBtn.focus();
    await act(async () => {
      backBtn.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
      await pop;
    });
    await settle();
    expect(host.querySelector("[data-agent-inspector]")).toBeNull();
    expect(host.querySelector("[data-agent-live-strip]")).not.toBeNull();

    // Switch middle screen to Main Chat (agent = undefined) → 32px bar MUST disappear completely!
    await act(async () => root.render(<RailHarness agent={undefined} />));
    await settle();
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
  });
});

describe("AgentInspector telemetry blocks and zero-data auto-hide", () => {
  it("renders context meter with Manager limit_tokens and default-collapsed breakdown", async () => {
    const renderContext = async (reading: Partial<ContextTelemetry>) => {
      upsertSession(baseSession({
        agent: "claude",
        facets: { context_telemetry: { used_tokens: 340_000, context_window: 1_000_000, limit_tokens: 850_000, compact_threshold_tokens: 850_000, ...reading } },
      }));
      await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
    };

    await renderContext({
      segments: [
        { key: "tools", label_kind: "tool_definitions", tokens: 80_000, exact: false },
        { key: "messages", label_kind: "messages", tokens: 230_000, exact: false },
      ],
    });
    expect(host.querySelector("[data-overview-context] strong")?.textContent).toBe("40% 已用");
    expect(host.querySelector("[data-overview-outlook]")?.textContent).toBe("还剩 510K，满了会自动压缩");
    // Breakdown starts collapsed!
    expect(host.querySelector("[data-overview-segment]")).toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>("[data-overview-breakdown-toggle]")!.click());
    expect(host.querySelectorAll("[data-overview-segment]").length).toBeGreaterThanOrEqual(2);
    // Removed duplicate RuntimeAndEnvironment block never appears!
    expect(host.querySelector("[data-overview-environment]")).toBeNull();
    expect(host.querySelector("[data-overview-runtime]")).toBeNull();
  });

  it("hides foreground, background, and subagents completely (0px) when idle with zero live data", async () => {
    upsertSession(baseSession({
      status: "idle",
      state: "idle",
      facets: { context_telemetry: { used_tokens: 153_000, limit_tokens: 850_000 } },
    }));
    await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
    expect(host.querySelector("[data-overview-context]")).not.toBeNull();
    expect(host.querySelector("[data-inspector-foreground]")).toBeNull();
    expect(host.querySelector("[data-inspector-background]")).toBeNull();
    expect(host.querySelector("[data-inspector-subagents]")).toBeNull();
    // Quiet path footer stays present
    expect(host.querySelector("[data-inspector-footer]")?.textContent).toContain("fix/sync");
  });

  it("jumps to foreground tool card on click and opens background command detail & Model A/B subagent links", async () => {
    const jumpToCall = vi.fn();
    const stopLoop = vi.fn();
    upsertSession(baseSession({
      status: "working",
      state: "working",
      background: [{ id: "bg-1", kind: "shell", description: "Tail hub log", command: "tail -f /tmp/hub.log", started_at: "2026-12-25T10:00:00Z", can_stop: true, output_file: "/tmp/hub.log" }],
      background_ended: [{ id: "bg-2", kind: "shell", description: "Done build", command: "npm run build", status: "completed", started_at: "2026-12-25T09:50:00Z", ended_at: "2026-12-25T09:51:00Z" }],
      subagents: [{ id: "sa-1", session_id: "s1@sa-1", description: "Explorer", running: true, model: "claude-sonnet-4-5", last_tool: { id: "t1", name: "Grep", summary: "Searching syncrows" } }],
    }));
    upsertSession({
      machine_id: "m1", session_id: "child-b", parent_session_id: "s1", is_subagent: true,
      title: "Codex Child", cwd: "/work/persona", status: "working", state: "working",
      model: "gpt-5.3-codex", activity: "Editing RailHost.tsx",
    } as Session);

    const items: Item[] = [
      { id: "u1", seq: 1, role: "user", kind: "text", text: "Check" },
      { id: "c1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call_go_test", tool_name: "Bash", tool_input: { command: "go test ./internal/hub" }, facets: { tool: { name: "Bash", kind: "execute" } } },
    ];
    const r1 = provideBackgroundChat("m1", "s1", { stopLoop, jumpToCall });
    const r2 = provideInspectorChat("m1", "s1", { items, hasEarlier: false, children: [] });

    let linked: string | undefined;
    function LinkSpy() {
      linked = useSubagentLink("m1", "s1");
      return null;
    }

    try {
      await act(async () => root.render(<><AgentInspector agent={{ mid: "m1", sid: "s1" }} /><LinkSpy /></>));

      // Foreground command clicks jumpToCall
      const fgBtn = host.querySelector<HTMLButtonElement>('[data-inspector-fg-tool="call_go_test"] button')!;
      expect(fgBtn.textContent).toContain("go test ./internal/hub");
      expect(fgBtn.textContent).not.toContain("Execute");
      await act(async () => fgBtn.click());
      expect(jumpToCall).toHaveBeenCalledWith("call_go_test");

      // Background ended is collapsed by default; expanding shows ended item
      expect(host.querySelector('[data-bg-task="bg-2"]')).toBeNull();
      await act(async () => host.querySelector<HTMLButtonElement>("[data-bg-ended-toggle]")!.click());
      expect(host.querySelector('[data-bg-task="bg-2"]')).not.toBeNull();

      // Clicking running background command opens BackgroundPanel detail
      await act(async () => host.querySelector<HTMLButtonElement>('[data-bg-task="bg-1"] [data-bg-row-button]')!.click());
      expect(getPanel()).toEqual({ kind: "background", mid: "m1", sid: "s1", task: "bg-1", from: "overview" });

      // Both Model A and Model B running subagents are shown straight out (not collapsed!) with model & doing
      const subB = host.querySelector<HTMLElement>('[data-inspector-subagent="child-b"]')!;
      expect(subB).not.toBeNull();
      expect(subB.textContent).toContain("Codex Child");
      expect(subB.textContent).toContain("Editing RailHost.tsx");
      await act(async () => subB.querySelector("button")!.click());
      expect(linked).toContain("child-b");
    } finally {
      r1();
      r2();
    }
  });

  it("holds a newly finished background task in its exact slot with the same data-flip key and DrawnTick for 700ms before gliding into the ended fold", async () => {
    vi.useFakeTimers();
    upsertSession(baseSession({
      background: [
        { id: "bg-live", kind: "shell", description: "Test suite", command: "npm test", started_at: "2026-12-25T10:00:00Z", can_stop: true },
        { id: "bg-second", kind: "shell", description: "Log tail", command: "tail -f /tmp/hub.log", started_at: "2026-12-25T10:01:00Z", can_stop: true },
      ],
    }));
    await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
    expect([...host.querySelectorAll("[data-bg-task]")].map((e) => e.getAttribute("data-flip"))).toEqual(["bg:bg-live", "bg:bg-second"]);

    // Transition bg-live (index 0) from running → ended
    await act(async () => {
      upsertSession(baseSession({
        background: [
          { id: "bg-second", kind: "shell", description: "Log tail", command: "tail -f /tmp/hub.log", started_at: "2026-12-25T10:01:00Z", can_stop: true },
        ],
        background_ended: [{ id: "bg-live", kind: "shell", description: "Test suite", command: "npm test", status: "completed", started_at: "2026-12-25T10:00:00Z", ended_at: "2026-12-25T10:01:00Z" }],
      }));
    });
    // Still held at index 0 with IDENTICAL data-flip="bg:bg-live" (no fresh: prefix, no reordering!)
    expect([...host.querySelectorAll("[data-bg-task]")].map((e) => e.getAttribute("data-flip"))).toEqual(["bg:bg-live", "bg:bg-second"]);
    expect(host.querySelector('[data-bg-task="bg-live"]')?.getAttribute("data-fresh-done")).toBe("true");
    // After 700ms it glides into the collapsed ended fold
    await act(async () => { vi.advanceTimersByTime(720); });
    expect([...host.querySelectorAll("[data-bg-task]")].map((e) => e.getAttribute("data-flip"))).toEqual(["bg:bg-second"]);
    expect(host.querySelector("[data-bg-ended-toggle]")?.textContent).toContain("1");
  });

  it("retains /overview/background receipts across session.rev updates without flickering", async () => {
    let resolveNext: ((res: Response) => void) | undefined;
    let calls = 0;
    vi.stubGlobal("fetch", vi.fn(() => {
      calls++;
      if (calls === 1) {
        return Promise.resolve(Response.json({
          items: [{ id: "legacy-1", kind: "async_command", title: "Previous build", status: "completed", duration_ms: 4000, can_stop: false }],
        }));
      }
      return new Promise<Response>((resolve) => { resolveNext = resolve; });
    }));
    upsertSession(baseSession({ rev: 1 }));
    await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
    await act(async () => { await Promise.resolve(); });
    expect(host.querySelector("[data-bg-ended-toggle]")?.textContent).toContain("1");

    // Bump session.rev while the new /overview/background fetch is still pending — ended row must NOT disappear!
    await act(async () => {
      upsertSession(baseSession({ rev: 2, last_text: "Updated reply" }));
    });
    expect(host.querySelector("[data-bg-ended-toggle]")?.textContent).toContain("1");
    resolveNext?.(Response.json({
      items: [{ id: "legacy-1", kind: "async_command", title: "Previous build", status: "completed", duration_ms: 4000, can_stop: false }],
    }));
  });

  it("shows phone task shortcut row and phone rename entry when rendered as a phone page", async () => {
    upsertSession(baseSession({ capabilities: { rename: true } }));
    const bar: Bar = { name: t("cockpit.inspector_title"), under: "Fix push latency", phone: {} };
    await act(async () => root.render(
      <PageBar.Provider value={bar}>
        <ColumnPage column={{ task: { id: "t1", title: "Release Sync" }, inspector: true, over: 1 }} agent={{ mid: "m1", sid: "s1" }} bar={bar} />
      </PageBar.Provider>,
    ));
    await settle();
    expect(host.querySelector("[data-inspector-phone-task]")?.textContent).toContain("Release Sync");
    expect(host.querySelector("[data-overview-more]")?.textContent).toContain(t("chat-chatview.rename"));
  });

  it("omits the $ command line when a background task has no distinct description and omits generic 'Execute' under foreground commands", async () => {
    upsertSession(baseSession({
      status: "working",
      state: "working",
      background: [
        // No description (or description equals command) -> command shown once, no $ line
        { id: "bg-nodup", kind: "shell", description: "npm run e2e -- export", command: "npm run e2e -- export", started_at: "2026-12-25T10:00:00Z" },
        // Distinct description -> shows title AND $ command line
        { id: "bg-named", kind: "shell", description: "Tail integration log", command: "tail -f /tmp/hub.log", started_at: "2026-12-25T10:01:00Z" },
      ],
    }));
    const release = provideInspectorChat("m1", "s1", {
      items: [
        { id: "u1", seq: 1, role: "user", kind: "text", text: "Test" },
        // Facet-less legacy Bash (itemFacets synthesizes "Execute")
        { id: "c1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "fg-plain", tool_name: "Bash", tool_input: { command: "npm test" } },
        // Claude Bash with its own description
        { id: "c2", seq: 3, role: "assistant", kind: "tool_use", tool_use_id: "fg-desc", tool_name: "Bash", tool_input: { command: "go test ./...", description: "Run server checks" }, facets: { tool: { kind: "execute", name: "Bash", status: "running" } } },
      ],
      hasEarlier: false,
      children: [],
    });
    try {
      await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
      const noDup = host.querySelector<HTMLElement>('[data-bg-task="bg-nodup"]')!;
      expect(noDup.textContent).toContain("npm run e2e -- export");
      expect(noDup.querySelector("[data-overview-command]")).toBeNull();

      const named = host.querySelector<HTMLElement>('[data-bg-task="bg-named"]')!;
      expect(named.textContent).toContain("Tail integration log");
      expect(named.querySelector("[data-overview-command]")?.textContent).toBe("$ tail -f /tmp/hub.log");

      const fgPlain = host.querySelector<HTMLElement>('[data-inspector-fg-tool="fg-plain"]')!;
      expect(fgPlain.textContent).toContain("npm test");
      expect(fgPlain.textContent).not.toContain("Execute");

      const fgDesc = host.querySelector<HTMLElement>('[data-inspector-fg-tool="fg-desc"]')!;
      expect(fgDesc.textContent).toContain("go test ./...");
      expect(fgDesc.textContent).toContain("Run server checks");
    } finally {
      release();
    }
  });
});
