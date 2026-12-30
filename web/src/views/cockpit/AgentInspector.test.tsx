// @vitest-environment jsdom
// Session info opens from the composer in Main and Agent chats. The real column owns Back and Escape.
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
import { useColumn } from "../../lib/entry";
import { provideInspectorChat } from "../../lib/inspector-chat";
import { getPanel } from "../../lib/panel";
import { resetPathPresence } from "../../lib/path-presence";
import { getState, reset, upsertSession } from "../../lib/store";
import { useSubagentLink } from "../../lib/subagent-link";
import type { ContextTelemetry, Item, Machine, Session } from "../../lib/types";
import { type Bar, PageBar } from "../../ui/PageHead";
import { AgentInspector, peripheralScreenTarget } from "./AgentInspector";
import { ContextRing } from "../chat/ConversationBar";
import { RailContext, type AgentRef } from "./rail-context";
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

function RailHarness({ agent }: { agent?: AgentRef }) {
  const col = useColumn();
  const session = getState().sessions.m1.find((row) => row.session_id === (agent?.sid ?? "main-chat"))!;
  return (
    <MissionProvider>
      <RailContext.Provider value={{ shown: true, stands: true, floating: false, agent, toggle: () => {}, show: () => {}, openTerminal: () => {} }}>
        <ContextRing session={session} main={!agent} />
        {agent && col.task === undefined && <TurnToItsTask agent={agent} />}
        <StandingRail column={col} agent={agent} />
      </RailContext.Provider>
    </MissionProvider>
  );
}
const ring = () => host.querySelector<HTMLButtonElement>("[data-context-value]")!;

describe("the composer opens Session info", () => {
  it("keeps Main on tasks until the ring is pressed, then groups live and past work under its rollover reading", async () => {
    upsertSession(baseSession({
      session_id: "main-chat", assistant: true, cwd: "/home/me/.persona/assistant", repo_root: "", branch: "",
      facets: {
        context_telemetry: { state: "effective", limit_kind: "main_rollover", used_tokens: 500, limit_tokens: 400 },
        background_tasks: { items: [{ id: "watch", title: "Watch tests", detail_command: "npm test", kind: "async_command", status: "running", can_stop: false }] },
      },
      subagents: [
        { id: "one", session_id: "main-chat@one", type: "Reviewer", running: true },
        { id: "two", session_id: "main-chat@two", description: "Check links", status: "failed" },
        { id: "three", session_id: "main-chat@three", description: "Read docs", status: "completed" },
      ],
    }));
    await act(async () => root.render(<RailHarness />));
    await settle();
    expect(host.querySelector("[data-mission-rail]")).not.toBeNull();
    expect(ring().textContent).toBe("");
    expect(ring().getAttribute("aria-expanded")).toBe("false");
    await act(async () => ring().click());
    await settle();
    expect(ring().getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelectorAll("[data-agent-inspector]")).toHaveLength(1);
    const place = host.querySelector("[data-session-location]")!;
    expect([...place.querySelectorAll("dd")].map((row) => row.textContent)).toEqual(["devbox", "/home/me/.persona/assistant"]);
    expect(place.querySelector("[title='/home/me/.persona/assistant'] [data-rail-stop]")).toBeNull();
    expect(host.querySelector("[data-overview-outlook]")?.textContent).toBe(t("chat-modelpill.context_rollover"));
    expect(host.querySelector("[data-inspector-background]")?.textContent).toContain("npm test");
    expect(host.querySelector("[data-inspector-subagents]")?.textContent).toContain("Reviewer");
    await act(async () => host.querySelector<HTMLButtonElement>("[data-sub-ended-toggle]")!.click());
    expect(host.querySelector('[data-inspector-subagent="two"] .text-red')?.closest("button")?.textContent).toContain(t("chat-sessionoverview.task_failed"));
    const finished = host.querySelector('[data-inspector-subagent="three"]')!;
    expect(finished.textContent).toContain(t("chat-sessionoverview.task_completed"));
    expect(finished.querySelector('.text-green, [data-state="unread"]')).toBeNull();
    await act(async () => {
      const pop = new Promise<void>((done) => addEventListener("popstate", () => done(), { once: true }));
      ring().click();
      await pop;
    });
    await settle();
    expect(host.querySelector("[data-mission-rail]")).not.toBeNull();
  });

  it("returns from the Agent inspector to its task, reopens with the ring and closes on Escape", async () => {
    const todo = { id: "t1", title: "Release Sync", created_at: "2026-12-25T09:00:00Z", updated_at: "2026-12-25T10:00:00Z", agents: [{ machine_id: "m1", session_id: "s1" }] };
    Object.assign(getState(), { todos: [todo] });
    upsertSession(baseSession({
      todo: { id: "t1", title: "Release Sync" },
      facets: { context_telemetry: { used_tokens: 200_000, limit_tokens: 500_000 } },
    }));

    history.replaceState(null, "", "/s/m1/s1");
    await act(async () => root.render(<RailHarness agent={{ mid: "m1", sid: "s1" }} />));
    await settle();
    expect(host.querySelector("[data-agent-inspector]")).not.toBeNull();
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
    expect(host.querySelector("[data-page-back]")?.textContent).toBe("Release Sync");

    await act(async () => host.querySelector<HTMLButtonElement>("[data-page-back]")!.click());
    await settle();
    expect(host.querySelector("[data-agent-inspector]")).toBeNull();
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();

    await act(async () => ring().click());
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
    expect(host.querySelector("[data-agent-live-strip]")).toBeNull();
  });
});

describe("AgentInspector telemetry blocks and zero-data auto-hide", () => {
  it.each([
    ["claude", 512000, 400000, 367000],
    ["codex", 600000, 570000, 480000],
    ["agy", 900000, 786432, 786432],
  ] as const)("shows %s's window before usage, then its current limit through idle", async (agent, window, usable, limit) => {
    const show = async (context_telemetry: ContextTelemetry, status: "working" | "idle") => {
      await act(async () => {
        upsertSession(baseSession({ agent, status, state: status, facets: { context_telemetry } }));
        root.render(<RailHarness agent={{ mid: "m1", sid: "s1" }} />);
      });
      await settle();
    };
    const facts = () => host.querySelector("[data-context-facts]")?.textContent;
    const bar = () => host.querySelector("[data-overview-context] [role=progressbar]");
    history.replaceState(null, "", "/s/m1/s1");
    await show({ state: "awaiting_confirmation", context_window: window }, "idle");
    expect(ring().title).toContain(window.toLocaleString("en"));
    expect(facts()).toContain(window.toLocaleString("en"));
    expect(bar()).toBeNull();
    const reading: ContextTelemetry = {
      state: "effective", usable_window_tokens: usable, context_window: usable, limit_tokens: limit,
      limit_kind: limit === usable ? "window_capacity" : "regular_compaction",
      auto_compact_at_tokens: limit === usable ? undefined : limit,
    };
    await show({ ...reading, used_tokens: 0 }, "working");
    expect(bar()?.getAttribute("aria-valuenow")).toBe("0");
    expect(facts()).toContain(usable.toLocaleString("en"));
    expect(facts()).toContain(limit.toLocaleString("en"));
    await show({ ...reading, used_tokens: limit / 2 }, "idle");
    expect(bar()?.getAttribute("aria-valuenow")).toBe("50");
    expect(ring().title).toContain(` / ${limit.toLocaleString("en")}`);
  });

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
    expect(host.querySelector("[data-overview-context] [role=progressbar]")?.getAttribute("aria-valuetext")).toBe("40% 已用");
    expect(host.querySelector("[data-overview-context]")?.textContent).toContain("340K / 850K");
    expect(host.querySelector("[data-overview-outlook]")?.textContent).toBe("还剩 510K，满了会自动压缩");
    // Breakdown starts collapsed!
    expect(host.querySelector("[data-overview-segment]")).toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>("[data-overview-breakdown-toggle]")!.click());
    expect(host.querySelectorAll("[data-overview-segment]").length).toBeGreaterThanOrEqual(2);
    // Removed duplicate RuntimeAndEnvironment block never appears!
    expect(host.querySelector("[data-overview-environment]")).toBeNull();
    expect(host.querySelector("[data-overview-runtime]")).toBeNull();
  });

  it("calls a window the model's capacity only once the runtime names that", async () => {
    const facts = async (selected?: number) => {
      upsertSession(baseSession({ facets: {
        context_telemetry: { state: "effective", basis: "total", used_tokens: 215_400, limit_tokens: 367_000, limit_kind: "regular_compaction", usable_window_tokens: 400_000, auto_compact_at_tokens: 367_000 },
        native_context: { native_thread: "s1", generation: "g1", sequence: 3, cycle: 0, usable_window_tokens: 400_000, selected_window_tokens: selected },
      } }));
      await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
      return [...host.querySelectorAll("[data-context-facts] > div")].map((row) => [...row.children].map((cell) => cell.textContent));
    };
    const threshold = [t("context-policy.compact"), "367,000 tokens"], usable = [t("context-policy.usable"), "400,000 tokens"];
    expect(await facts()).toEqual([usable, threshold]);
    expect(await facts(1_000_000)).toEqual([[t("context-policy.capacity"), "1,000,000 tokens"], usable, threshold]);
    expect(await facts(400_000)).toEqual([[t("context-policy.capacity"), "400,000 tokens"], threshold]);
  });

  it("lists the instruction files the runtime says it loaded, and the ones its folder has only for an engine that never says", async () => {
    vi.useFakeTimers();
    const file = (path: string) => ({ path, kind: path.endsWith(".claude/CLAUDE.md") ? "missing" : "file" });
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
      const paths = new URL(String(input), location.href).searchParams.get("paths")?.split("\n");
      return Response.json(paths ? { stats: paths.map(file) } : {});
    }));
    const listed = async (agent: string, instruction_files?: string[]) => {
      upsertSession(baseSession({ agent, facets: { context_telemetry: { used_tokens: 1_000, limit_tokens: 10_000 }, instruction_files } }));
      await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
      await act(async () => { await vi.advanceTimersByTimeAsync(200); });
      for (const label of ["breakdown", "rule_files"] as const) {
        const fold = [...host.querySelectorAll("button")].find((b) => b.textContent?.includes(t(`chat-sessionoverview.${label}`)));
        if (fold?.getAttribute("aria-expanded") === "false") await act(async () => fold.click());
      }
      return [...host.querySelectorAll<HTMLElement>("[data-overview-context] li button span[title]")].map((row) => row.title);
    };
    expect(await listed("codex")).toEqual(["/work/persona/AGENTS.md", "/work/persona/CLAUDE.md"]);
    expect(await listed("claude", ["/work/persona/AGENTS.md"])).toEqual(["/work/persona/AGENTS.md"]);
    expect(await listed("claude", [])).toEqual([]);
  });

  it("shows pending and mismatch context states from contextProgress without a provisional progress bar", async () => {
    upsertSession(baseSession({
      facets: {
        context_telemetry: { state: "awaiting_confirmation", limit_tokens: 900_000 },
        native_context: { native_thread: "s1", generation: "prior", sequence: 1, cycle: 0, binding_fingerprint: "prior", selected_window_tokens: 512_000 },
        context_binding: { fingerprint: "f1", catalog_fingerprint: "c1", launcher: "claude", model: "sonnet", policy: { context_window_tokens: 900_000 }, window_source: "call" },
      },
    }));
    await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
    expect(host.querySelector("[data-overview-context] [role=progressbar]")).toBeNull();
    const pending = host.querySelector("[data-overview-context-state=pending]")!;
    expect(pending.textContent).toContain(t("chat-modelpill.context_wait"));
    expect(pending.textContent).toContain(t("context-policy.awaiting"));
    expect(host.querySelector("[data-context-facts]")?.textContent).not.toContain("512,000");

    upsertSession(baseSession({
      facets: {
        context_telemetry: { state: "mismatch", used_tokens: 20_000, limit_tokens: 80_000, usable_window_tokens: 200_000 },
        context_binding: { fingerprint: "f2", catalog_fingerprint: "c1", launcher: "claude", model: "sonnet", policy: { context_window_tokens: 900_000 }, window_source: "call" },
      },
    }));
    await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
    expect(host.querySelector("[data-overview-context] [role=progressbar]")).toBeNull();
    const mismatch = host.querySelector("[data-overview-context-state=mismatch]")!;
    expect(mismatch.textContent).toContain(t("chat-modelpill.context_mismatch"));
    expect(mismatch.textContent).toContain(t("context-policy.difference"));
    expect(mismatch.innerHTML).toContain("text-red");
    expect(host.querySelector("[data-context-facts]")?.textContent).toContain("900,000");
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
    expect(host.querySelector("[data-session-location]")?.textContent).toContain("fix/sync");
  });

  it.each([false, true])("copies the full working directory and opens its files (Main %s)", async (main) => {
    const sid = main ? "main-chat" : "s1";
    const cwd = "/home/me/.herdr/worktrees/persona/test/src";
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    upsertSession(baseSession({ session_id: sid, assistant: main, cwd }));
    await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid }} />));
    const place = host.querySelector("[data-session-location]")!;
    expect([...place.querySelectorAll("dd")].map((row) => row.textContent)).toEqual(["devbox", cwd, "fix/sync"]);
    const folder = place.querySelector(`[title='${cwd}']`)!;
    await act(async () => folder.querySelector<HTMLButtonElement>(`[aria-label="${t("chat-sessioninfo.copy_folder")}"]`)!.click());
    expect(writeText).toHaveBeenCalledWith(cwd);
    await act(async () => folder.querySelector<HTMLButtonElement>("[data-rail-stop]")!.click());
    expect(getPanel()).toMatchObject({ kind: "files", mid: "m1", sid, cwd });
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

  it("holds a newly finished background task in its exact slot with the same data-flip key for 700ms before gliding into the ended fold", async () => {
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
    expect(host.querySelector('[data-bg-task="bg-live"] svg.text-green')).toBeNull();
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

describe("a running desktop, browser or phone tool gets its computer's live screen one press away", () => {
  const devbox: Machine = { id: "m1", name: "devbox", online: true };
  const mac: Machine = {
    id: "m-mac", name: "mac-mini", online: true,
    computer: { enabled: true, screen_sharing: true, desktop: "locked", accessibility: "missing", screen_recording: "granted" },
  };
  const call = (id: string, seq: number, tool_name: string, tool_input: Record<string, unknown>): Item =>
    ({ id: `i-${id}`, seq, role: "assistant", kind: "tool_use", tool_use_id: id, tool_name, tool_input });
  const rows = () => [...host.querySelectorAll<HTMLElement>("[data-inspector-screen]")];
  const rowTool = (row: HTMLElement) => row.closest("[data-inspector-fg-tool]")?.getAttribute("data-inspector-fg-tool");

  it("tells the peripheral tools apart and takes only the computer the tool names", () => {
    const target = (tool: string, key?: string, machines: Machine[] = [devbox, mac], own = "m-mac") => peripheralScreenTarget(tool, key, own, machines);
    for (const tool of [
      "computer_run", "computer_state", "browser_run", "browser_look", "android_mobile_click_on_screen_at_coordinates",
      "mcp__persona__computer_run", "mcp__playwright__browser_click", "mcp__chrome-devtools__click", "mcp__mobile__mobile_take_screenshot",
    ]) expect(target(tool)?.mid, tool).toBe("m-mac");
    for (const tool of ["Bash", "Read", "machine_exec", "persona_call", "mcp__github__get_issue", ""]) expect(target(tool), tool).toBeNull();

    expect(target("computer_run", "Mac-Mini", [devbox, mac], "m1")?.href).toBe("/screen/m-mac"); // computer_run takes an id or a name
    expect(target("computer_run", undefined, [devbox, mac], "m1")).toBeNull(); // the Agent's own computer has no screen
    expect(target("computer_run", "gone")).toBeNull(); // never another computer's screen
    expect(target("computer_run", "mac-mini", [mac, { ...mac, id: "m-other" }])).toBeNull(); // two go by that name
    expect(target("computer_run", undefined, [{ ...mac, online: false }])).toBeNull();
    expect(target("computer_run", undefined, [{ ...mac, computer: { ...mac.computer!, screen_sharing: false } }])).toBeNull();
    expect(target("computer_run")).toMatchObject({ name: "mac-mini", locked: true, missingPerms: ["辅助功能"] });
    expect(target("browser_run")).toMatchObject({ locked: true, missingPerms: [] }); // a browser needs no macOS permission
    expect(target("browser_run", undefined, [{ ...devbox, id: "m-mac", browser: { enabled: true, screen_sharing: true } }])).toMatchObject({ locked: false, missingPerms: [] });
  });

  it("says it once a computer, under its first tool, with a new-tab link in Session info", async () => {
    Object.assign(getState(), { machines: [devbox, mac] });
    upsertSession(baseSession({ status: "working", state: "working" }));
    const release = provideInspectorChat("m1", "s1", {
      items: [
        { id: "u1", seq: 1, role: "user", kind: "text", text: "Sign in" },
        call("shell", 2, "Bash", { command: "ls" }),
        call("browse", 3, "mcp__persona__browser_run", { machine: "m-mac", script: "return 1" }),
        call("look", 4, "mcp__persona__persona_call", { name: "computer_state", arguments: { machine: "Mac-Mini" } }),
      ],
      hasEarlier: false,
      children: [],
    });
    try {
      await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
      await settle();
      // Bash has none; the Mac's second tool adds no row of its own.
      expect(rows().map(rowTool)).toEqual(["browse"]);
      expect(rows()[0]!.textContent).toBe("mac-mini 已锁屏查看屏幕");
      const link = rows()[0]!.querySelector<HTMLAnchorElement>("a[data-inspector-view-screen]")!;
      expect(link.textContent).toBe("查看屏幕");
      expect(link.getAttribute("href")).toBe("/screen/m-mac");
      expect(link.target).toBe("_blank");
      expect(link.rel).toBe("noopener noreferrer");
    } finally {
      release();
    }
  });

  it("states a missing permission where computer control runs, and draws nothing without a screen", async () => {
    const unlocked: Machine = { ...mac, id: "m1", name: "laptop", computer: { ...mac.computer!, desktop: "active" } };
    Object.assign(getState(), { machines: [unlocked] });
    upsertSession(baseSession({ status: "working", state: "working" }));
    const items = [
      { id: "u1", seq: 1, role: "user" as const, kind: "text" as const, text: "Click" },
      call("browse", 2, "mcp__persona__browser_run", { script: "return 1" }),
      call("click", 3, "mcp__persona__computer_run", { steps: [] }),
    ];
    let release = provideInspectorChat("m1", "s1", { items, hasEarlier: false, children: [] });
    try {
      await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
      await settle();
      // The browser's row, with what the computer control behind it lacks.
      expect(rows().map(rowTool)).toEqual(["browse"]);
      expect(rows()[0]!.textContent).toBe("laptop 还没有辅助功能权限查看屏幕");

      // The same calls on a computer whose screen cannot be shown: no link, no words.
      release();
      Object.assign(getState(), { machines: [devbox] });
      release = provideInspectorChat("m1", "s1", { items: [...items], hasEarlier: false, children: [] });
      await act(async () => root.render(<AgentInspector agent={{ mid: "m1", sid: "s1" }} />));
      await settle();
      expect(host.querySelectorAll("[data-inspector-fg-tool]")).toHaveLength(2);
      expect(rows()).toHaveLength(0);
    } finally {
      release();
    }
  });
});
