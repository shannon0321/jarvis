import { describe, expect, it } from "vitest";
import { contextProgress } from "./context-progress";
import { foregroundTools, liveStripSummary } from "./agent-live-summary";
import { inspectorBackgroundItems, inspectorSubagents } from "./agent-inspector";
import { helpersAtWork } from "./background-work";
import type { Item, Session } from "./types";

const baseSession = (over: Partial<Session> = {}): Session => ({
  machine_id: "m1",
  session_id: "s1",
  title: "Fix sync latency",
  cwd: "/work/persona",
  status: "working",
  state: "working",
  ...over,
});

describe("foregroundTools", () => {
  it("extracts unfinished foreground shell commands using sanitized commandName() and excludes aside/subagent/background calls", () => {
    const items: Item[] = [
      { id: "u1", seq: 1, role: "user", kind: "text", text: "Run tests" },
      // Completed tool — excluded
      { id: "t1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call_done", tool_name: "Bash", tool_input: { command: "echo hi" }, facets: { tool: { name: "Bash", kind: "execute" } } },
      { id: "r1", seq: 3, role: "user", kind: "tool_result", tool_use_id: "call_done", text: "hi" },
      // Aside tool — excluded
      { id: "t2", seq: 4, role: "assistant", kind: "tool_use", tool_use_id: "call_aside", tool_name: "ToolSearch", tool_input: { query: "select:Bash" } },
      // Subagent launch — excluded
      { id: "t3", seq: 5, role: "assistant", kind: "tool_use", tool_use_id: "call_sub", tool_name: "Agent", tool_input: { description: "Explore" }, facets: { subagent: { id: "sub1", relation: "spawn" } } },
      // Already listed in background — excluded
      { id: "t4", seq: 6, role: "assistant", kind: "tool_use", tool_use_id: "bg1", tool_name: "Bash", tool_input: { command: "tail -f /tmp/log" }, facets: { tool: { name: "Bash", kind: "execute" } } },
      // Active foreground shell command with secret token — sanitized by commandName()
      { id: "t5", seq: 7, role: "assistant", kind: "tool_use", tool_use_id: "call_fg_cmd", tool_name: "Bash", ts: "2026-12-25T10:00:00Z", tool_input: { command: "API_KEY=secret123 go test ./internal/hub -count=1" }, facets: { tool: { name: "Bash", kind: "execute" } } },
      // Active foreground file read
      { id: "t6", seq: 8, role: "assistant", kind: "tool_use", tool_use_id: "call_fg_read", tool_name: "Read", ts: "2026-12-25T10:00:05Z", tool_input: { file_path: "/work/persona/web/src/views/cockpit/RailHost.tsx" }, facets: { tool: { name: "Read", kind: "read", locations: [{ path: "/work/persona/web/src/views/cockpit/RailHost.tsx" }] } } },
    ];
    const s = baseSession({
      background: [{ id: "bg1", kind: "shell", command: "tail -f /tmp/log", started_at: "2026-12-25T09:59:00Z" }],
    });
    const tools = foregroundTools(items, s);
    expect(tools).toHaveLength(2);
    expect(tools[0]).toMatchObject({ id: "call_fg_cmd", label: "go test ./internal/hub", isCommand: true });
    expect(tools[0].label).not.toContain("secret123");
    expect(tools[1]).toMatchObject({ id: "call_fg_read", isCommand: false });
    expect(tools[1].label).toContain("RailHost.tsx");
  });

  it("never prints generic KIND_TITLES ('Execute') or raw cwd paths, and shows a second line only for real Claude/AGY descriptions", () => {
    const s = baseSession();
    const items: Item[] = [
      { id: "u1", seq: 1, role: "user", kind: "text", text: "Check commands" },
      // Legacy facet-less Bash (itemFacets synthesizes title: "Execute") — must omit detail!
      { id: "t1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "legacy_bash", tool_name: "Bash", tool_input: { command: "npm test" } },
      // Real Claude Bash without description — must omit detail!
      { id: "t2", seq: 3, role: "assistant", kind: "tool_use", tool_use_id: "claude_plain", tool_name: "Bash", tool_input: { command: "npm test" }, facets: { tool: { kind: "execute", name: "Bash", status: "running" } } },
      // Real Claude Bash WITH its own description — shows description on second line!
      { id: "t3", seq: 4, role: "assistant", kind: "tool_use", tool_use_id: "claude_desc", tool_name: "Bash", tool_input: { command: "npm test", description: "Run frontend unit tests" }, facets: { tool: { kind: "execute", name: "Bash", status: "running" } } },
      // Real Claude Bash whose description repeats the command — must omit duplicate detail!
      { id: "t4", seq: 5, role: "assistant", kind: "tool_use", tool_use_id: "claude_dup", tool_name: "Bash", tool_input: { command: "npm test", description: "npm test" }, facets: { tool: { kind: "execute", name: "Bash", status: "running" } } },
      // Real AGY run_command WITH toolSummary — shows toolSummary on second line!
      { id: "t5", seq: 6, role: "assistant", kind: "tool_use", tool_use_id: "agy_summary", tool_name: "Bash", tool_input: { command: "go test ./...", description: "Run Go suite" }, facets: { tool: { kind: "execute", name: "Bash", title: "Run Go suite" }, native: { agent: "agy", type: "tool_call", name: "run_command" } } },
      // Real AGY run_command WITHOUT toolSummary (agy/tools.go falls back description to Cwd path) — must omit raw path!
      { id: "t6", seq: 7, role: "assistant", kind: "tool_use", tool_use_id: "agy_cwd", tool_name: "Bash", tool_input: { command: "go test ./...", description: "/work/persona" }, facets: { tool: { kind: "execute", name: "Bash", title: "" }, native: { agent: "agy", type: "tool_call", name: "run_command" } } },
      // Generic KIND_TITLES word passed explicitly in facet.title — must omit!
      { id: "t7", seq: 8, role: "assistant", kind: "tool_use", tool_use_id: "explicit_exec", tool_name: "Bash", tool_input: { command: "npm test" }, facets: { tool: { kind: "execute", name: "Bash", title: "Execute" } } },
    ];
    const tools = foregroundTools(items, s);
    expect(tools.map((tool) => [tool.id, tool.label, tool.detail])).toEqual([
      ["legacy_bash", "npm test", undefined],
      ["claude_plain", "npm test", undefined],
      ["claude_desc", "npm test", "Run frontend unit tests"],
      ["claude_dup", "npm test", undefined],
      ["agy_summary", "go test ./...", "Run Go suite"],
      ["agy_cwd", "go test ./...", undefined],
      ["explicit_exec", "npm test", undefined],
    ]);
  });
});

describe("inspectorBackgroundItems", () => {
  it("merges and deduplicates shell, monitor, loop, and workflows into 3 tiers (running / waiting / ended)", () => {
    const now = Date.parse("2026-12-25T10:10:00Z");
    const s = baseSession({
      background: [
        { id: "b-run", kind: "shell", description: "Mock hub", command: "python3 scripts/mock_hub.py", started_at: "2026-12-25T10:00:00Z", can_stop: true, output_file: "/tmp/hub.log" },
        { id: "b-wait", kind: "shell", description: "Watch CI", command: "gh run watch 12345", started_at: "2026-12-25T10:02:00Z" },
        { id: "m-1", kind: "monitor", description: "File watcher", command: "fswatch .", started_at: "2026-12-25T10:05:00Z" },
      ],
      background_ended: [
        { id: "b-done", kind: "shell", description: "Build", command: "npm run build", started_at: "2026-12-25T09:50:00Z", ended_at: "2026-12-25T09:52:00Z", status: "completed" },
      ],
      workflows: [
        { task_id: "wf-1", name: "Audit", status: "running", running: true, phase: "Scan", started_at: "2026-12-25T10:01:00Z" },
        { task_id: "wf-2", name: "Old", status: "completed", running: false, started_at: "2026-12-25T09:00:00Z", ended_at: "2026-12-25T09:10:00Z" },
      ],
      loop: { kind: "interval", prompt: "Check deploy", interval_seconds: 600, next_at: "2026-12-25T10:20:00Z" },
    });
    const bg = inspectorBackgroundItems(s, [], now);
    expect(bg.running.map((i) => i.id)).toEqual(["b-run", "wf:wf-1"]);
    expect(bg.running[0]).toMatchObject({ canStop: true, opensDetail: true, outputFile: "/tmp/hub.log" });
    expect(bg.waiting.map((i) => i.id)).toEqual(["b-wait", "m-1", "loop:active"]);
    expect(bg.ended.map((i) => i.id)).toEqual(["b-done", "wf:wf-2"]);
  });
});

describe("inspectorSubagents & Model B helpersAtWork parity", () => {
  it("merges Model A embedded and Model B folded child sessions with model and activity preserved across 3 tiers", () => {
    const parent = baseSession({
      agent: "codex",
      subagents: [
        { id: "sub-a-run", session_id: "s1@sub-a-run", description: "Code explorer", running: true, model: "claude-sonnet-4-5", last_tool: { id: "c1", name: "Read", summary: "Reading RailHost.tsx" }, started_at: "2026-12-25T10:00:00Z" },
        { id: "sub-a-end", session_id: "s1@sub-a-end", description: "Old researcher", running: false, status: "completed", started_at: "2026-12-25T09:50:00Z" },
      ],
    });
    const childRunning: Session = {
      machine_id: "m1", session_id: "child-codex-1", parent_session_id: "s1", is_subagent: true,
      title: "Codex Worker", cwd: "/work/persona", status: "working", state: "working",
      model: "gpt-5.3-codex", activity: "Running vitest", started_at: "2026-12-25T10:02:00Z", updated_at: "2026-12-25T10:03:00Z",
    };
    const childWaiting: Session = {
      machine_id: "m1", session_id: "child-agy-wait", parent_session_id: "s1", is_subagent: true,
      title: "AGY Reviewer", cwd: "/work/persona", status: "blocked", state: "needs_you",
      model: "gemini-3-pro", activity: "Waiting for permission", started_at: "2026-12-25T10:01:00Z",
    };
    const childDone: Session = {
      machine_id: "m1", session_id: "child-codex-done", parent_session_id: "s1", is_subagent: true,
      title: "Done helper", cwd: "/work/persona", status: "idle", state: "idle",
      started_at: "2026-12-25T09:40:00Z",
    };

    const subs = inspectorSubagents(parent, [childRunning, childWaiting, childDone], []);
    expect(subs.running.map((r) => r.id)).toEqual(["child-codex-1", "sub-a-run"]);
    expect(subs.running[0]).toMatchObject({ embedded: false, doing: "Running vitest" });
    expect(subs.running[0].model).toBeTruthy();
    expect(subs.waiting.map((w) => w.id)).toEqual(["child-agy-wait"]);
    expect(subs.ended.map((e) => e.id)).toEqual(["sub-a-end", "child-codex-done"]);

    // Model B footer helper jump resolves childSessionId for Codex / live AGY child sessions
    const helpers = helpersAtWork(baseSession({ agent: "codex" }), "2026-12-25T09:55:00Z", [childRunning, childDone]);
    expect(helpers).toMatchObject({ running: 1, name: "Codex Worker", childSessionId: "child-codex-1" });
  });
});

describe("liveStripSummary", () => {
  it("leaves the context percentage to the composer and reports foreground, background and idle state", () => {
    const now = Date.parse("2026-12-25T10:10:00Z");
    const busy = baseSession({
      facets: { context_telemetry: { used_tokens: 340_000, limit_tokens: 850_000 } },
      background: [{ id: "b1", kind: "shell", command: "tail -f /tmp/hub.log" }],
      subagents: [{ id: "sa1", session_id: "s1@sa1", description: "Research", running: true }],
    });
    const summary = liveStripSummary(busy, [{ id: "c1", label: "go test ./internal/hub", startedAt: now - 72_000, isCommand: true }], now);
    expect(summary).toMatchObject({
      backgroundActive: 1,
      subagentsActive: 1,
      hasTelemetry: true,
      foreground: { kind: "tool", text: "go test ./internal/hub", waiting: false },
    });

    const high = baseSession({ facets: { context_telemetry: { used_tokens: 920_000, limit_tokens: 1_000_000 } } });
    expect(contextProgress(busy).percent).toBe(40);
    expect(contextProgress(high).percent).toBe(92);
    expect(summary).not.toHaveProperty("contextPercent");

    const blank = baseSession({ status: "idle", state: "idle" });
    expect(liveStripSummary(blank, [], now)).toMatchObject({
      foreground: undefined,
      backgroundActive: 0,
      subagentsActive: 0,
      hasTelemetry: false,
    });
  });
});
