// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { isA2ACardStep } from "../../lib/a2a-cards";
import { parseA2ACall, parseResultJson } from "../../lib/work-collaboration";
import { resolveA2ASession } from "../../lib/session-address";
import { column } from "../../lib/entry";
import { applyCompleteSessions, getState, putTodo, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import { segments } from "../../lib/turn-segments";
import type { Item, Session } from "../../lib/types";
import { groupHeading, workBlocks } from "../../lib/work-groups";
import { displayLines, type FeedItem, type TaskPlan } from "../../lib/feed";
import { loadPages } from "../../lib/lazy-page";
import { emptyTaskIndex } from "../../lib/tasks";
import { ChatContext, type ChatContextValue } from "./chat-context";
import { forgetExpanded } from "./expanded";
import { SegmentView } from "./SegmentView";
import { MissionProvider } from "../cockpit/mission-context";

beforeAll(async () => {
  await import("../assistant/WorkFeedCard");
  await loadPages();
}, 60_000);
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

function openWork() {
  const group = host.querySelector<HTMLElement>("[data-work-group]")!;
  const header = group.querySelector<HTMLButtonElement>("button[aria-expanded]")!;
  expect(host.querySelectorAll("[data-work-group]")).toHaveLength(1);
  expect(header.getAttribute("aria-expanded")).toBe("false");
  expect(host.querySelector("[data-work-process-card]")).toBeNull();
  act(() => header.click());
  return group;
}

const baseCtx = (lineStyle: "agents" | "assistant" = "agents"): ChatContextValue => ({
  subagents: [],
  tasks: emptyTaskIndex(),
  scope: "test:",
  lineStyle,
});

beforeEach(() => {
  reset();
  forgetExpanded();
  history.replaceState(null, "", "/s/devbox/caller-session");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  history.replaceState(null, "", "/");
  vi.restoreAllMocks();
});

describe("A2A inline collaboration cards", () => {
  it.each(["delivered", "unconfirmed", "failed"] as const)("shows the %s Claude send after native receipt normalization", (status) => {
    const receipt = { v: 1, tool: "agent_send", machine_id: "box", session_id: "peer", delivery: status,
      ...(status === "unconfirmed" ? {} : { input_id: "received", todo_id: "todo_new" }) };
    const [seg] = segments([
      { id: "call", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "native-send", tool_name: "mcp__persona__agent_send",
        tool_input: { session_id: "peer", text: "Review" }, facets: { collaboration: { kind: "send", status: "sending" } } },
      { id: "result", seq: 2, role: "user", kind: "tool_result", tool_use_id: "native-send",
        text: JSON.stringify({ persona_work_receipt: receipt }),
        ...(status === "failed" ? { is_error: true } : { work_receipt: receipt }) },
    ]);
    const [step] = seg.steps;
    if (step.kind !== "tool") throw new Error("missing send step");
    expect(parseA2ACall(step)).toMatchObject({
      delivery: status,
      todoId: status === "delivered" ? "todo_new" : undefined,
      at: status === "delivered" ? "input:received" : undefined,
    });
  });

  it.each(["visible", "unconfirmed", "wrong_tool"] as const)("uses the structured agent_send result for %s", (status) => {
    const [seg] = segments([
      { id: "call", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "same-title", tool_name: "mcp__persona__agent_send",
        tool_input: { machine_id: "request-box", session_id: "requested", text: "Review", task: { title: "Same title" } } },
      { id: "result", seq: 2, role: "user", kind: "tool_result", tool_use_id: "same-title",
        text: 'Sent. It is now your task todo_old ("Same title").',
        facets: { collaboration: { kind: "send", status: "delivered", target_machine: "old-box", target_session_id: "old-peer", input_id: "old-input" } },
        work_receipt: { v: 1, tool: status === "wrong_tool" ? "a2a_send" : "agent_send", delivery: status,
          machine_id: "actual-box", session_id: "actual-peer", input_id: "actual-input", todo_id: "todo_new" } },
    ]);
    const [step] = seg.steps;
    if (step.kind !== "tool") throw new Error("missing send step");
    expect(parseA2ACall(step)).toMatchObject({
      kind: "send", todoId: status === "visible" ? "todo_new" : undefined,
      delivery: status === "visible" ? "visible" : status === "unconfirmed" ? "unconfirmed" : "unknown",
      at: status === "visible" ? "input:actual-input" : undefined,
      machineId: status === "wrong_tool" ? "request-box" : "actual-box",
      sessionId: status === "wrong_tool" ? "requested" : "actual-peer",
    });
  });

  it.each([
    ["agent_send", { text: "Check the result" }, "发送消息", "1 次发送消息失败"],
    ["agent_send", { interrupt: true }, "停止 Agent", "1 次停止 Agent 失败"],
    ["agent_send", { text: "Check the result", task: { title: "Review" } }, "派发任务", "1 项任务没派出去"],
    ["agent_send", { text: "Continue", task: { todo_id: "todo_abcd", replace_leader: "oldagent" } }, "交接任务", "1 次任务交接失败"],
    ["agent_create", { prompt: "Check the result" }, "新建 Agent", "1 次新建 Agent 失败"],
  ] as const)("uses the actual %s action for %s when an old result disagrees", (name, args, badge, heading) => {
    const [seg] = segments([
      { id: "call", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "action",
        tool_name: "persona_call", tool_input: { name, arguments: { session_id: "worker01", ...args } } },
      { id: "result", seq: 2, role: "user", kind: "tool_result", tool_use_id: "action", is_error: true,
        text: "the current leader is still running; stop it with agent_send interrupt before replacing it",
        facets: { collaboration: { kind: name === "agent_send" ? "create" : "send", status: "failed", error: "not_main_chat" } } },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = openWork();
    expect(group.querySelector("[data-work-heading]")?.textContent).toBe(heading);
    expect(group.querySelector("[data-work-process-badge]")?.textContent).toBe(badge);
    expect(group.querySelector("[data-a2a-status]")?.textContent).toBe("失败");
    expect(group.textContent).not.toMatch(/agent_send|not_main_chat|replace_leader/);
    if (name === "agent_send") expect(group.textContent).not.toContain("新建");
    if (badge === "交接任务") expect(group.textContent).toContain("请先停止");
  });

  it.each([
    ["Refused.", "leader_busy", "原负责人仍在工作"],
    // the code wins over words that name another cause; a code this page does not know says to check
    ["the current leader is still running", "todo_closed", "任务已关闭"],
    // a code this page does not know shows the refusal's own reason
    ["the current leader is still running", "a_newer_code", "没发出去：the current leader is still running"],
    // a result with no code: written before refusals had one, or recorded as its text alone
    ["the current leader is still running; stop it with agent_send interrupt before replacing it", undefined, "原负责人仍在工作"],
  ] as const)("says what to check after a refused handoff (%s, code %s) by its refusal code first", (text, code, hint) => {
    const [seg] = segments([
      { id: "call", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "action", tool_name: "mcp__persona__agent_send",
        tool_input: { session_id: "worker01", text: "Continue", task: { todo_id: "todo_abcd", replace_leader: "oldagent" } } },
      { id: "result", seq: 2, role: "user", kind: "tool_result", tool_use_id: "action", is_error: true, text,
        ...(code ? { work_receipt: { v: 1, tool: "agent_send", error_code: code } } : {}) },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    expect(openWork().textContent).toContain(hint);
  });

  it("identifies handoffs encoded as gateway arguments and preserves uncertain delivery", () => {
    const [seg] = segments([
      { id: "u", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "handoff",
        tool_name: "call_mcp_tool", tool_input: { ServerName: "persona", ToolName: "agent_send",
          Arguments: JSON.stringify({ session_id: "worker01", text: "Continue", task: { todo_id: "todo_abcd", replace_leader: "oldagent" } }) } },
      { id: "r", seq: 2, role: "user", kind: "tool_result", tool_use_id: "handoff", is_error: true,
        text: "Timeout (to-do todo_abcd remains assigned to the replacement Agent; check delivery before sending again)" },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = openWork();
    expect(group.querySelector("[data-work-heading]")?.textContent).toBe("交接了 1 项任务");
    expect(group.querySelector("[data-work-process-badge]")?.textContent).toBe("交接任务");
    expect(group.querySelector("[data-a2a-status]")?.textContent).toBe("送达待确认");
  });

  it("nests a text agent_send and opens the exact received input", () => {
    const fullId = "peer-1234-567890";
    const [seg] = segments([
      { id: "u", seq: 1, role: "user", kind: "text", text: "Send a follow-up" },
      { id: "t", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "send", tool_name: "mcp__persona__agent_send", tool_input: { session_id: "peer-1234", text: "Check the sample again." } },
      { id: "r", seq: 3, role: "user", kind: "tool_result", tool_use_id: "send", text: 'Sent.\nPersona delivery: ' + JSON.stringify({ machine_id: "other", session_id: fullId, title: "Sample review", delivery: "delivered", at: "input:agent-send-example" }) },
      { id: "opts", seq: 4, role: "assistant", kind: "tool_use", tool_use_id: "settings", tool_name: "mcp__persona__agent_send", tool_input: { session_id: fullId, text: " ", effort: "high" } },
    ]);
    expect(seg.steps.map(isA2ACardStep)).toEqual([true, false]);
    history.replaceState(null, "", "/");
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}><SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => {}} /></ChatContext.Provider>));
    const group = openWork();
    expect(group.querySelector("[data-work-heading]")?.textContent).toContain("发送了 1 条协作消息");
    expect(group.querySelectorAll("[data-work-process-card]")).toHaveLength(1);
    const card = group.querySelector<HTMLElement>('[data-a2a-card="send"]')!;
    // a row as the calls around it are: what was done and with whom. That it arrived goes without saying, and what was sent is read there
    expect(card.textContent).toBe("发送消息 · Sample review");
    expect(card.title).toBe("Sample review\nCheck the sample again.");
    act(() => (card instanceof HTMLButtonElement ? card : card.querySelector("button")!).click());
    expect(location.pathname).toBe(`/s/other/${fullId}`);
    expect(new URLSearchParams(location.search).get("at")).toBe("input:agent-send-example");
  });

  it.each(["plain", "task"] as const)("settles a %s send that resumed a stopped Agent as delivered, never as still sending", (kind) => {
    const task = kind === "task";
    const sending = { kind: "send", status: "sending", target_session_id: "resumed-peer", text: "Pick the work up again." };
    const said = task ? ' It is now your task todo_abcd "Resume the review" [open, task] (done_when: 1), its card is in the conversation: check it.' : "";
    const [seg] = segments([
      { id: "u", seq: 1, role: "user", kind: "text", text: "Wake the reviewer" },
      { id: "t", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "resume", tool_name: "mcp__persona__agent_send",
        tool_input: { session_id: "resumed-peer", text: "Pick the work up again.", ...(task ? { task: { title: "Resume the review", done_when: ["Report"] } } : {}) },
        facets: { collaboration: sending } },
      { id: "r", seq: 3, role: "user", kind: "tool_result", tool_use_id: "resume",
        text: "Resumed Reviewer on example-box (same session, directory and launcher) and sent." + said,
        facets: { collaboration: sending } },
    ]);
    const step = seg.steps.find((s) => s.kind === "tool")!;
    if (step.kind !== "tool") throw new Error("missing send");
    expect(parseA2ACall(step)).toMatchObject({ kind: "send", delivery: "delivered", todoId: task ? "todo_abcd" : undefined });
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}><SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => {}} /></ChatContext.Provider>));
    const group = openWork();
    expect(group.querySelector("[data-a2a-card]")).not.toBeNull();
    expect(group.querySelector("[data-a2a-status]")).toBeNull();
    // a returned call with nothing to read its fate from says so, not that it is still on its way
    const silent = { ...step, result: { ...step.result!, text: "Done." } };
    expect(parseA2ACall(silent)).toMatchObject({ delivery: "unknown" });
    expect(parseA2ACall({ ...step, result: undefined })).toMatchObject({ delivery: "sending" });
  });

  it("recognises all CLI and wrapper formats for a2a_create and a2a_send while keeping a2a_sessions/a2a_read folded", () => {
    const items: Item[] = [
      { id: "u1", seq: 1, role: "user", kind: "text", text: "并行排查" },
      { id: "t1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "c1", tool_name: "mcp__persona__a2a_sessions", tool_input: { presets: true } },
      { id: "r1", seq: 3, role: "user", kind: "tool_result", tool_use_id: "c1", text: "[]" },
      { id: "t2", seq: 4, role: "assistant", kind: "tool_use", tool_use_id: "c2", tool_name: "mcp_persona_a2a_a2a_create", tool_input: { prompt: "检查网关超时", launcher: "codex" } },
      { id: "r2", seq: 5, role: "user", kind: "tool_result", tool_use_id: "c2", text: JSON.stringify({ machine_id: "devbox", session_id: "peer-1", title: "检查网关超时", launcher: "codex" }) },
      { id: "t3", seq: 6, role: "assistant", kind: "tool_use", tool_use_id: "c3", tool_name: "Bash", tool_input: { command: `/usr/local/bin/personad tool a2a_send '{"session_id":"peer-1","machine_id":"devbox","text":"请顺便把 p99 指标贴过来"}'` } },
      { id: "r3", seq: 7, role: "user", kind: "tool_result", tool_use_id: "c3", text: JSON.stringify({ machine_id: "devbox", session_id: "peer-1", title: "检查网关超时", delivery: "delivered" }) },
      { id: "t4", seq: 8, role: "assistant", kind: "tool_use", tool_use_id: "c4", tool_name: "a2a_read", tool_input: { session_id: "peer-1" } },
      { id: "r4", seq: 9, role: "user", kind: "tool_result", tool_use_id: "c4", text: " Peer reply" },
      { id: "t5", seq: 10, role: "assistant", kind: "tool_use", tool_use_id: "c5", tool_name: "call_mcp_tool", tool_input: { ServerName: "persona", ToolName: "a2a_send", Arguments: { session_id: "peer-1", text: "收到" } } },
    ];
    const [seg] = segments(items);
    const blocks = workBlocks(seg.steps, { live: false });
    expect(blocks).toHaveLength(1);
    expect(blocks[0]).toMatchObject({ kind: "group", children: seg.steps.map((step) => ({ kind: "step", step })) });
    expect(isA2ACardStep(seg.steps[0])).toBe(false);
    expect(isA2ACardStep(seg.steps[3])).toBe(false);
  });

  it("renders starting -> clickable a2a_create and expandable a2a_send cards, resolves live titles, and jumps on click", () => {
    const peer: Session = {
      machine_id: "devbox",
      session_id: "9a8b7c6d-1111-2222-3333-444455556666",
      title: "Codex 性能压测分析",
      agent: "codex",
      state: "working",
      status: "working",
    } as Session;
    act(() => applyCompleteSessions([peer]));

    const longMessage = [
      "第一行：请核对过去 30 分钟 Gateway 的连接池排队曲线。",
      "第二行：对比开启连接复用前后的 p99 延迟变化。",
      "第三行：确认无误后通过 a2a_send 把结论发回给我。",
    ].join("\n");

    // 1. In-flight a2a_create (no session_id yet) -> compact starting state, non-clickable
    const startingSeg = segments([
      { id: "u1", seq: 1, role: "user", kind: "text", text: "拉个协作 Agent" },
      { id: "t1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call-create", tool_name: "a2a_create", tool_input: { prompt: "分析 Gateway 连接池延迟", launcher: "codex" } },
    ])[0];

    act(() => {
      root.render(
        <ChatContext.Provider value={baseCtx("agents")}>
          <SegmentView seg={startingSeg} live mid="devbox" sid="caller-session" expandFold={async () => true} />
        </ChatContext.Provider>,
      );
    });
    openWork();
    const startingCard = host.querySelector<HTMLElement>('[data-a2a-card="create"]')!;
    expect(startingCard).toBeTruthy();
    expect(startingCard.tagName).toBe("DIV");
    expect(startingCard.textContent).toContain("创建中");

    // 2. The settled cards still appear in step order with the resolved title and preview.
    const settledSeg = segments([
      { id: "u1", seq: 1, role: "user", kind: "text", text: "拉个协作 Agent" },
      { id: "t1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call-create", tool_name: "a2a_create", tool_input: { prompt: "分析 Gateway 连接池延迟", launcher: "codex" } },
      { id: "r1", seq: 3, role: "user", kind: "tool_result", tool_use_id: "call-create", text: JSON.stringify({ machine_id: "devbox", session_id: peer.session_id, title: "初始标题", launcher: "codex" }) },
      { id: "t2", seq: 4, role: "assistant", kind: "tool_use", tool_use_id: "call-send", tool_name: "persona:a2a_send", tool_input: { session_id: peer.session_id, text: longMessage } },
      { id: "r2", seq: 5, role: "user", kind: "tool_result", tool_use_id: "call-send", text: JSON.stringify({ machine_id: "devbox", session_id: peer.session_id, delivery: "delivered" }) },
      { id: "a1", seq: 6, role: "assistant", kind: "text", text: "已经派发并同步补充说明。" },
    ])[0];

    act(() => {
      root.render(
        <ChatContext.Provider value={{ ...baseCtx("agents"), scope: "settled:" }}>
          <SegmentView key="settled" seg={settledSeg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
        </ChatContext.Provider>,
      );
    });

    openWork();
    const createCard = host.querySelector<HTMLButtonElement>('[data-a2a-card="create"]')!;
    const sendCard = host.querySelector<HTMLElement>('[data-a2a-card="send"]')!;
    expect(createCard.tagName).toBe("BUTTON");
    // Resolves live session title from store instead of bare UUID
    expect(createCard.textContent).toContain("Codex 性能压测分析");
    expect(createCard.textContent).not.toContain("9a8b7c6d-1111");
    expect(sendCard.textContent).toContain("发送消息");
    expect(sendCard.textContent).toContain("Codex 性能压测分析");

    // Clicking the row jumps directly to the peer Agent conversation
    act(() => createCard.click());
    expect(location.pathname).toBe(`/s/devbox/${peer.session_id}`);
    expect(column()).toEqual({});
  });

  it("parses terminal personad/persona-node JSON containing ; & |, POSIX quotes, and stdin heredocs without truncation", () => {
    const quotedWithMetachars: Item = {
      id: "t-meta",
      seq: 1,
      role: "assistant",
      kind: "tool_use",
      tool_use_id: "c-meta",
      tool_name: "Bash",
      tool_input: {
        command: `/opt/persona/bin/persona-node tool a2a_send '{"session_id":"peer-meta","machine_id":"devbox","text":"step 1: curl https://example.com?a=1&b=2; step 2: grep foo | wc -l; it'\\''s ready"}' 2>&1; echo ok`,
      },
    };
    const stepMeta = { kind: "tool" as const, id: "t-meta", use: quotedWithMetachars, images: [] };
    expect(isA2ACardStep(stepMeta)).toBe(true);
    expect(parseA2ACall(stepMeta, "devbox")).toMatchObject({
      kind: "send",
      sessionId: "peer-meta",
      machineId: "devbox",
      text: "step 1: curl https://example.com?a=1&b=2; step 2: grep foo | wc -l; it's ready",
      delivery: "sending",
    });

    const doubleQuotedCmd: Item = {
      id: "t-dq",
      seq: 2,
      role: "assistant",
      kind: "tool_use",
      tool_use_id: "c-dq",
      tool_name: "Bash",
      tool_input: {
        command: `personad tool a2a_create "{\\"prompt\\":\\"check a; check b & verify | report\\",\\"launcher\\":\\"agy\\"}"`,
      },
    };
    const stepDq = { kind: "tool" as const, id: "t-dq", use: doubleQuotedCmd, images: [] };
    expect(isA2ACardStep(stepDq)).toBe(true);
    expect(parseA2ACall(stepDq, "devbox")).toMatchObject({
      kind: "create",
      prompt: "check a; check b & verify | report",
      launcher: "agy",
    });

    const heredocCmd: Item = {
      id: "t-hd",
      seq: 3,
      role: "assistant",
      kind: "tool_use",
      tool_use_id: "c-hd",
      tool_name: "exec_command",
      tool_input: {
        cmd: [
          "personad tool a2a_send - <<'EOF'",
          "{",
          '  "session_id": "peer-heredoc",',
          '  "machine_id": "devbox",',
          '  "text": "run test_a; collect logs & compare | send summary"',
          "}",
          "EOF",
        ].join("\n"),
      },
    };
    const stepHd = { kind: "tool" as const, id: "t-hd", use: heredocCmd, images: [] };
    expect(isA2ACardStep(stepHd)).toBe(true);
    expect(parseA2ACall(stepHd, "devbox")).toMatchObject({
      kind: "send",
      sessionId: "peer-heredoc",
      machineId: "devbox",
      text: "run test_a; collect logs & compare | send summary",
    });
  });

  it("parses multi-line pretty-printed result JSON surrounded by wrapper output lines", () => {
    const wrappedOutput = [
      "[personad] connecting to local socket...",
      "{",
      '  "machine_id": "devbox",',
      '  "session_id": "peer-pretty-01",',
      '  "title": "多行包装解析验证",',
      '  "launcher": "codex",',
      '  "note": "started cleanly {ok}"',
      "}",
      "[exit status: 0]",
    ].join("\n");

    expect(parseResultJson(wrappedOutput)).toEqual({
      machine_id: "devbox",
      session_id: "peer-pretty-01",
      title: "多行包装解析验证",
      launcher: "codex",
      note: "started cleanly {ok}",
    });

    const step = {
      kind: "tool" as const,
      id: "t-pretty",
      use: { id: "t-pretty", seq: 1, role: "assistant" as const, kind: "tool_use" as const, tool_use_id: "c-p", tool_name: "a2a_create", tool_input: { prompt: "验证多行结果" } },
      result: { id: "r-pretty", seq: 2, role: "user" as const, kind: "tool_result" as const, tool_use_id: "c-p", text: wrappedOutput },
      images: [],
    };
    expect(parseA2ACall(step, "devbox")).toMatchObject({
      kind: "create",
      state: "started",
      sessionId: "peer-pretty-01",
      title: "多行包装解析验证",
      launcher: "codex",
    });
  });

  it("resolves live peer title and status from state.taskRows when absent from paged sessions and sessionSummaries", () => {
    const taskRowPeer: Session = {
      machine_id: "devbox",
      session_id: "deadbeef-9999-8888-7777-666655554444",
      title: "后台长任务协作节点",
      agent: "agy",
      state: "needs_you",
      status: "needs_you",
    } as Session;

    expect(
      resolveA2ASession(
        { sessions: {}, sessionSummaries: [], taskRows: { "\u0000devbox\u0000deadbeef-9999-8888-7777-666655554444": taskRowPeer } },
        undefined,
        taskRowPeer.session_id,
        "devbox",
      ),
    ).toEqual({
      session: taskRowPeer,
      mid: "devbox",
      sid: taskRowPeer.session_id,
    });

    act(() => {
      Object.assign(getState(), {
        sessions: {},
        sessionSummaries: [],
        taskRows: { [`devbox/${taskRowPeer.session_id}`]: taskRowPeer },
      });
    });

    const seg = segments([
      { id: "u1", seq: 1, role: "user", kind: "text", text: "给长任务发消息" },
      { id: "t1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "c-tr", tool_name: "a2a_send", tool_input: { session_id: taskRowPeer.session_id, text: "请确认最新状态" } },
      { id: "r1", seq: 3, role: "user", kind: "tool_result", tool_use_id: "c-tr", text: JSON.stringify({ session_id: taskRowPeer.session_id, delivery: "delivered" }) },
    ])[0];

    act(() => {
      root.render(
        <ChatContext.Provider value={baseCtx("assistant")}>
          <SegmentView seg={seg} live={false} mid="devbox" sid="main-conv" expandFold={async () => true} />
        </ChatContext.Provider>,
      );
    });

    const sendCard = openWork().querySelector<HTMLElement>('[data-a2a-card="send"]')!;
    expect(sendCard).toBeTruthy();
    expect(sendCard.textContent).toContain("后台长任务协作节点");
    expect(sendCard.textContent).not.toContain("deadbeef");
    expect(sendCard.querySelector("[data-a2a-status]")).toBeNull();
  });
});

describe("A message to an external Agent", () => {
  const answer = (task: string, peer: string) => JSON.stringify({ task_id: task, session_id: peer, state: "accepted", callback_ref: { kind: "conversation", id: "main" } });
  const card = (session: string, result: Partial<Item>) => {
    const [seg] = segments([
      { id: "u", seq: 1, role: "user", kind: "text", text: "Ask them" },
      { id: "call", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "s", tool_name: "mcp__persona__a2a_send", tool_input: { session_id: session, text: "Check the report" } },
      { id: "result", seq: 3, role: "user", kind: "tool_result", tool_use_id: "s", ...result },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}><SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} /></ChatContext.Provider>));
    openWork();
    return host.querySelector<HTMLElement>('[data-a2a-card="send"]')!;
  };
  const name = (el: HTMLElement) => el.querySelector("[data-work-process-title]")?.textContent;
  const opened = (el: HTMLElement) => {
    act(() => el.click());
    return location.pathname + location.search;
  };

  it.each([
    ["a new task", "peer:alpha#skill:web", answer("xa2a_1f2e", "peer:alpha#skill:web")],
    ["a reply to a task", "xa2a_1f2e", answer("xa2a_1f2e", "peer:alpha")],
  ])("names the Agent %s went to and opens that delegation, never a session page", (_what, session, text) => {
    const el = card(session, { text });
    expect([el.tagName, name(el), el.getAttribute("aria-label")]).toEqual(["BUTTON", "alpha", "打开交给「alpha」的任务"]);
    expect(el.getAttribute("data-a2a-target")).toBeNull();
    expect(opened(el)).toBe("/todos?view=external&task=xa2a_1f2e");
  });

  it("opens the external assistants in Settings for a message that made no task", () => {
    const el = card("peer:alpha", { text: "not sent: alpha is disabled", is_error: true });
    expect([name(el), el.getAttribute("aria-label")]).toEqual(["alpha", "在外部助手中打开「alpha」"]);
    expect(opened(el)).toBe("/settings?tab=connections&connection=alpha");
  });

  it("is no button when there is nothing to open", () => {
    const el = card("peer:", { text: "not sent: no such Agent", is_error: true });
    expect([el.tagName, name(el)]).toEqual(["DIV", "外部助手"]);
  });
});

describe("Collaboration transcript receipts", () => {
  it("nests canonical receipts and uses the exact input anchor and CLI", () => {
    const [seg] = segments([
      { id: "u", seq: 1, role: "user", kind: "text", text: "Review the sample" },
      { id: "create", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "c", tool_name: "native-wrapper",
        facets: { collaboration: { kind: "create", status: "starting", text: "Review the pool", launcher: "agy" } } },
      { id: "created", seq: 3, role: "user", kind: "tool_result", tool_use_id: "c",
        facets: { collaboration: { kind: "create", status: "started", text: "Review the pool", target_machine: "example", target_session_id: "agy-peer", title: "Review", launcher: "agy", input_id: "created-1" } } },
      { id: "send", seq: 4, role: "assistant", kind: "tool_use", tool_use_id: "s", tool_name: "native-wrapper" },
      { id: "sent", seq: 5, role: "user", kind: "tool_result", tool_use_id: "s",
        facets: { collaboration: { kind: "send", status: "delivered", text: "Check the retry", target_machine: "example", target_session_id: "agy-peer", input_id: "received-2" } } },
    ]);
    expect(workBlocks(seg.steps, { live: false }).map((node) => node.kind)).toEqual(["group"]);
    act(() => root.render(<ChatContext.Provider value={baseCtx()}><SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} /></ChatContext.Provider>));
    openWork();
    const create = host.querySelector<HTMLButtonElement>('[data-a2a-card="create"]')!;
    const send = host.querySelector('[data-a2a-card="send"]')!;
    expect(create.textContent).toContain("新建");
    expect(create.title).toContain("Review the pool");
    expect(send.textContent).toContain("发送消息");
    expect(send.getAttribute("title")).toContain("Check the retry");
    expect(create.querySelector('[data-agent-mark="agy"]')).not.toBeNull();
    act(() => create.click());
    expect(new URLSearchParams(location.search).get("at")).toBe("input:created-1");
    act(() => (send instanceof HTMLButtonElement ? send : send.querySelector("button")!).click());
    expect(location.pathname).toBe("/s/example/agy-peer");
    expect(new URLSearchParams(location.search).get("at")).toBe("input:received-2");
  });

  it("accepts only Persona wrappers and cards for addressed question answers", () => {
    const [seg] = segments([
      { id: "u", seq: 1, role: "user", kind: "text", text: "Continue with the peer" },
      { id: "x", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "x", tool_name: "call_mcp_tool",
        tool_input: { ServerName: "unrelated", ToolName: "a2a_create", Arguments: { prompt: "Unrelated" } } },
      { id: "a", seq: 3, role: "assistant", kind: "tool_use", tool_use_id: "a", tool_name: "mcp__persona__interaction_answer",
        tool_input: { session_id: "codex-peer", answers: { "Proceed?": "Yes" } } },
      { id: "b", seq: 4, role: "assistant", kind: "tool_use", tool_use_id: "b", tool_name: "mcp__persona__interaction_answer",
        tool_input: { answers: { "Proceed?": "Yes" } } },
    ]);
    expect(seg.steps.map(isA2ACardStep)).toEqual([false, true, false]);
  });
});


describe("Work process cards", () => {
  it.each(["plain receipt", "canonical receipt with another send", "unconfirmed delivery"] as const)(
    "counts one task handoff and draws it as one live card with its instruction (%s)", (scenario) => {
      const mixed = scenario === "canonical receipt with another send";
      const uncertain = scenario === "unconfirmed delivery";
      const when = "2026-11-19T08:00:00Z";
      const todoId = "todo_abcdef0123456789";
      const target = { machine_id: "worker-box", session_id: "codex-review", title: "Queue review Agent", state: "working" } as Session;
      const text = ["Review the queue configuration.", "Compare the recorded timings.", "Summarize what changed."].join("\n");
      const receipt = { machine_id: target.machine_id, session_id: target.session_id, input_id: "assignment", delivery: "delivered" };
      const todo = { id: todoId, title: "Review the queue", created_at: when, updated_at: when,
        agents: [{ machine_id: target.machine_id, session_id: target.session_id, linked_at: when }] };
      Object.assign(getState(), { todos: [todo] });
      act(() => {
        applyCompleteSessions([target]);
      });
      const items: Item[] = [
        { id: "u", seq: 1, ts: when, role: "user", kind: "text", text: "Assign a review" },
        { id: "task-send", seq: 2, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "assign", tool_name: "mcp__persona__agent_send",
          tool_input: { machine_id: target.machine_id, session_id: target.session_id, text, task: { title: todo.title } } },
        { id: "task-result", seq: mixed ? 6 : 3, ts: when, role: "user", kind: "tool_result", tool_use_id: "assign",
          text: uncertain
            ? `send timed out (task ${todoId} stays: the message may have arrived or may still arrive; check with agent_read before sending again)`
            : `Sent. It is now your task ${todoId} ("Review the queue", its card is in the conversation): check the result.\nPersona delivery: ${JSON.stringify(receipt)}`,
          is_error: uncertain,
          facets: mixed ? { collaboration: { kind: "send", status: "delivered", target_machine: target.machine_id,
            target_session_id: target.session_id, input_id: "assignment", text: "Review the queue configuration." } } : undefined },
        ...(mixed ? [
          { id: "note", seq: 4, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "note", tool_name: "agent_send",
            tool_input: { machine_id: "reader-box", session_id: "codex-reader", text: "Please send the reference.", task: {} } },
          { id: "note-result", seq: 5, ts: when, role: "user", kind: "tool_result", tool_use_id: "note",
            text: JSON.stringify({ delivery: "delivered", title: "Reference Agent" }) },
        ] satisfies Item[] : []),
      ];
      const [seg] = segments(items.sort((a, b) => a.seq - b.seq));
      const feed: FeedItem = { id: "assigned", conversation: "caller-session", kind: "task", ref: todoId, at: when,
        after_seq: mixed ? 5 : 2, body: { wake: "active" } };
      const row = displayLines([{ kind: "segment", id: seg.id, seg, live: false }], [feed]).find((item) => item.kind === "chat");
      if (row?.line.kind !== "segment") throw new Error("missing work segment");
      const displaySeg = row.line.seg;
      act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
        <SegmentView seg={displaySeg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
      </ChatContext.Provider>));

      const group = openWork();
      expect(group.querySelector("[data-work-heading]")?.textContent).toBe(mixed ? "派发 · Review the queue · 发送了 1 条协作消息" : "派发 · Review the queue");
      expect(group.querySelectorAll("[data-work-process-card]")).toHaveLength(mixed ? 2 : 1);
      const send = group.querySelector('[data-a2a-card="send"]');
      if (mixed) {
        expect(send?.getAttribute("data-a2a-target")).toBe("reader-box/codex-reader");
        expect(send?.getAttribute("title")).toContain("Please send the reference.");
      } else {
        expect(send).toBeNull();
      }
      if (!uncertain) {
        // the send and the task's card are one hand-off: the live card where the send was, nothing drawn twice
        expect(group.querySelector('[data-a2a-card="dispatch"]')).toBeNull();
        const cards = group.querySelectorAll(`[data-handoff-card="${target.machine_id}/${target.session_id}"]`);
        expect(cards).toHaveLength(1);
        const card = cards[0]!;
        expect(card.querySelector("[data-work-process-title]")?.textContent).toBe(target.title);
        expect(card.querySelector("[data-handoff-wake]")?.textContent).toBe("已在运行");
        expect(card.querySelector("[data-handoff-state=working]")?.textContent).toBe("工作中");
        expect(card.getAttribute("title")).toContain(text);
        act(() => (card instanceof HTMLButtonElement ? card : card.querySelector("button")!).click());
        expect(location.pathname).toBe(`/s/${target.machine_id}/${target.session_id}`);
        return;
      }
      // a delivery in doubt keeps the send's own card, which says so; the task's card is not drawn beside it
      expect(group.querySelector("[data-handoff-card]")).toBeNull();
      const card = group.querySelector('[data-a2a-card="dispatch"]')!;
      expect(card.querySelector("[data-work-process-title]")?.textContent).toBe(target.title);
      expect(card.querySelector("[data-work-process-badge]")?.textContent).toBe("派发任务");
      expect(card.querySelector("[data-a2a-status]")?.textContent).toBe("送达待确认");
      expect(card.getAttribute("title")).toContain(text);
      act(() => (card as HTMLButtonElement).click());
      expect(location.pathname).toBe(`/s/${target.machine_id}/${target.session_id}`);
      expect(new URLSearchParams(location.search).get("at")).toBeNull();
    },
  );

  it("draws two tasks dispatched to existing Agents as two task lines and counts two, with or without receipts", () => {
    const when = "2026-11-19T08:00:00Z";
    const running = { machine_id: "box-a", session_id: "agent-running", title: "Running reviewer", state: "idle" } as Session;
    const resumed = { machine_id: "box-b", session_id: "agent-resumed", title: "Resumed builder", state: "working" } as Session;
    const todos = [
      { id: "todo_0a0a", title: "Review", created_at: when, updated_at: when, agents: [{ machine_id: running.machine_id, session_id: running.session_id, linked_at: when }] },
      { id: "todo_0b0b", title: "Build", created_at: when, updated_at: when, agents: [{ machine_id: resumed.machine_id, session_id: resumed.session_id, linked_at: when }] },
    ];
    Object.assign(getState(), { todos });
    act(() => applyCompleteSessions([running, resumed]));
    const line = (id: string, title: string) => ` It is now your task ${id} "${title}" [open, task] (done_when: 1), its card is in the conversation: check it.`;
    const sending = (session: Session) => ({ collaboration: { kind: "send", status: "sending", target_machine: session.machine_id, target_session_id: session.session_id } });
    const items: Item[] = [
      { id: "u", seq: 1, ts: when, role: "user", kind: "text", text: "Hand out both" },
      { id: "a", seq: 2, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "a", tool_name: "mcp__persona__agent_send", facets: sending(running),
        tool_input: { machine_id: running.machine_id, session_id: running.session_id, text: "Review the change.", task: { title: "Review", done_when: ["Report"] } } },
      { id: "a-r", seq: 3, ts: when, role: "user", kind: "tool_result", tool_use_id: "a", facets: sending(running),
        text: `Sent to Running reviewer on box-a.${line("todo_0a0a", "Review")}` },
      { id: "b", seq: 4, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "b", tool_name: "mcp__persona__agent_send", facets: sending(resumed),
        tool_input: { machine_id: resumed.machine_id, session_id: resumed.session_id, text: "Build it.", task: { title: "Build", done_when: ["Green"] } } },
      { id: "b-r", seq: 5, ts: when, role: "user", kind: "tool_result", tool_use_id: "b", facets: sending(resumed),
        text: `Resumed Resumed builder on box-b (same session, directory and launcher) and sent.${line("todo_0b0b", "Build")}` },
    ];
    const [seg] = segments(items);
    const feed: FeedItem[] = [
      { id: "card-a", conversation: "caller-session", kind: "task", ref: "todo_0a0a", at: when, after_seq: 3, body: { wake: "active" } },
      { id: "card-b", conversation: "caller-session", kind: "task", ref: "todo_0b0b", at: when, after_seq: 5, body: { wake: "resumed" } },
    ];
    const row = displayLines([{ kind: "segment", id: seg.id, seg, live: false }], feed).find((item) => item.kind === "chat");
    if (row?.line.kind !== "segment") throw new Error("missing work segment");
    const displaySeg = row.line.seg;
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={displaySeg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = host.querySelector<HTMLElement>("[data-work-group]")!;
    expect(group.querySelector("[data-work-heading]")?.textContent).toBe("派发了 2 项任务");
    expect(group.querySelector("button[aria-expanded]")).toBeNull(); // nothing more to open
    const anchors = [...group.querySelectorAll<HTMLElement>("[data-task-anchor]")];
    expect(anchors.map((anchor) => anchor.dataset.taskAnchor)).toEqual(todos.map((todo) => todo.id));
    expect(anchors[0].textContent).toContain("Review");
    expect(anchors[1].textContent).toContain("Build");
    // each task's own line says who has it: a second card for the same dispatch would say it twice
    expect(group.querySelector("[data-work-process-card], [data-a2a-card]")).toBeNull();
  });

  it("is one line with one arrow for a single dispatched task at work, and opens the task from its card in the steps", async () => {
    const when = new Date().toISOString();
    const title = "Check the client against the latest release and say whether the switch is ready to go";
    Object.assign(getState(), { conn: "online", loaded: true, todosLoaded: true });
    applyCompleteSessions([{ machine_id: "box", session_id: "w", title, cwd: "/repo", state: "working", status: "working", updated_at: when } as Session]);
    putTodo({ id: "todo_one", title, origin: "caller-session", created_at: when, updated_at: when, agents: [{ machine_id: "box", session_id: "w", linked_at: when }],
      view: { phase: "working", section: "working", reason: "agent_running", rank: 0, next_actor: "system" } } as Todo);
    const [seg] = segments([
      { id: "plan", seq: 1, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "plan", tool_name: "task_plan", tool_input: { tasks: [{ title, prompt: "Compare the two" }] } },
      { id: "done", seq: 2, ts: when, role: "user", kind: "tool_result", tool_use_id: "plan", text: "Planned", work_receipt: { v: 1, tool: "task_plan", plan_id: "plan_one", count: 1, todo_ids: ["todo_one"] } },
      { id: "read", seq: 3, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "read", tool_name: "Read", tool_input: { file_path: "/repo/a.ts" } },
      { id: "read-done", seq: 4, ts: when, role: "user", kind: "tool_result", tool_use_id: "read", text: "ok" },
    ]);
    await act(async () => root.render(<MissionProvider><ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="example-box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider></MissionProvider>));
    const group = host.querySelector<HTMLElement>("[data-work-group]")!;
    const [line, ...others] = group.querySelectorAll("button");
    expect(others).toEqual([]);
    expect(line.getAttribute("aria-expanded")).toBe("false");
    // its own mark says what the stretch did; how the task stands is the rail's and the reply's to say
    expect(line.querySelectorAll(":scope > svg")).toHaveLength(1);
    expect(line.querySelector("[data-mark], [data-spinner]")).toBeNull();
    const words = line.querySelector<HTMLElement>("[data-work-heading]")!;
    expect(words.textContent).toContain(title);
    expect(words.className).toContain("truncate");
    expect(line.title).toContain(title);
    expect(line.dataset.taskAnchor).toBe("todo_one");
    act(() => line.click());
    expect([line.getAttribute("aria-expanded"), column()]).toEqual(["true", {}]);
    act(() => group.querySelector<HTMLButtonElement>('[data-work-todo="todo_one"]')!.click());
    expect(column().task).toMatchObject({ id: "todo_one" });
  });

  it.each(["agents", "assistant"] as const)("shows one expandable failure for a rejected five-task plan (%s)", (lineStyle) => {
    const when = "2026-11-19T08:00:00Z";
    const tasks = Array.from({ length: 5 }, (_, i) => ({ title: `Task ${i + 1}`, prompt: "Review the queue" }));
    const error = "Task plan rejected. Nothing was written.\n- task 3.done_when[1]: should be at most 300 characters\n- task 5: after dependency cycle #4 -> #5 -> #4";
    const [seg] = segments([
      { id: "plan", seq: 1, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "plan",
        tool_name: "persona_call", tool_input: { name: "task_plan", arguments: { tasks } } },
      { id: "result", seq: 2, ts: when, role: "user", kind: "tool_result", tool_use_id: "plan", text: error, is_error: true },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx(lineStyle)}>
      <SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = openWork();
    expect(group.querySelector("[data-work-heading]")?.textContent).toBe("1 项任务没派出去");
    expect(group.querySelectorAll("[data-work-process-card]")).toHaveLength(1);
    const card = group.querySelector('[data-work-tool="task_plan"]')!;
    expect(card.textContent).toContain("任务没派出去：参数超长");
    // the raw error stays hidden until the row is opened
    expect(card.textContent).not.toContain("Nothing was written");
    const expand = card.querySelector<HTMLButtonElement>("button")!;
    expect(expand.getAttribute("aria-expanded")).toBe("false");
    act(() => expand.click());
    expect(expand.getAttribute("aria-expanded")).toBe("true");
    expect(card.textContent).toContain("Nothing was written");
    expect(card.textContent).toContain("task 3.done_when");
    expect(card.textContent).toContain("task 5: after dependency cycle");
    expect(card.textContent).not.toContain("Review the queue");
  });

  it("hides self-healed task_plan retry failures from the collapsed heading and renders a neutral gray row when expanded", () => {
    const when = "2026-11-19T08:00:00Z";
    const err = "Task plan rejected (written=false). Nothing was written.\n- task 1.done_when[1]: should be at most 300 characters";
    const [seg] = segments([
      { id: "read", seq: 1, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "r1", tool_name: "Read", tool_input: { file_path: "src/app.ts" } },
      { id: "read-r", seq: 2, ts: when, role: "user", kind: "tool_result", tool_use_id: "r1", text: "ok" },
      { id: "plan-fail", seq: 3, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "pf", tool_name: "mcp__persona__task_plan",
        tool_input: { tasks: [{ title: "Ship fix", prompt: "Fix it", todo_id: "todo_ok" }] } },
      { id: "plan-fail-r", seq: 4, ts: when, role: "user", kind: "tool_result", tool_use_id: "pf", text: err, is_error: true },
      { id: "plan-ok", seq: 5, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "po", tool_name: "mcp__persona__task_plan",
        tool_input: { tasks: [{ title: "Ship fix", prompt: "Fix it cleanly" }] } },
      { id: "plan-ok-r", seq: 6, ts: when, role: "user", kind: "tool_result", tool_use_id: "po", text: "Queued 1 task",
        work_receipt: { v: 1, tool: "task_plan", plan_id: "plan_ok", count: 1, todo_ids: ["todo_ok"] } },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = openWork();
    expect(group.querySelector("[data-work-heading]")?.textContent).toBe("派发 · Ship fix · 查看了文件");
    expect(group.getAttribute("data-work-unresolved-failure")).toBeNull();
    const healed = group.querySelector('[data-work-healed="true"]')!;
    expect(healed).not.toBeNull();
    expect(healed.querySelector("[data-work-healed-label]")?.textContent).toBe("参数超长，已自动改好重发");
    expect(healed.textContent).not.toContain("失败");
    expect(healed.textContent).not.toContain("Nothing was written");
    act(() => healed.querySelector<HTMLButtonElement>("[data-raw-error-toggle]")!.click());
    expect(healed.querySelector("[data-raw-error-text]")?.textContent).toContain("should be at most 300 characters");
  });

  it("keeps a validation example behind an explicit details button when the same plan is retried", () => {
    const error = 'Task plan rejected (written=false). Nothing was written.\n- task 1: An effect task needs after naming verify tasks. Example: [{"title":"Check"}]';
    const plan = { title: "Publish" };
    const [seg] = segments([
      { id: "attempt", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "attempt", tool_name: "task_plan", tool_input: { tasks: [plan] } },
      { id: "failure", seq: 2, role: "user", kind: "tool_result", tool_use_id: "attempt", is_error: true, text: error },
      { id: "retry", seq: 3, role: "assistant", kind: "tool_use", tool_use_id: "retry", tool_name: "task_plan", tool_input: { tasks: [{ ...plan, after: ["todo_check"] }] } },
      { id: "success", seq: 4, role: "user", kind: "tool_result", tool_use_id: "retry", text: "Queued 1 task for dispatch:",
        work_receipt: { v: 1, tool: "task_plan", plan_id: "plan_docs", count: 1, todo_ids: ["todo_publish"] } },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = openWork();
    const rejected = group.querySelector('[data-work-unresolved]')!;
    expect(rejected.textContent).not.toMatch(/verify tasks|Example:|written=false/);
    const details = rejected.querySelector<HTMLButtonElement>("[data-raw-error-toggle]")!;
    expect(details.getAttribute("aria-expanded")).toBe("false");
    act(() => details.click());
    expect(rejected.querySelector("[data-raw-error-text]")?.textContent).toBe(error);
    act(() => details.click());
    expect(rejected.textContent).not.toContain("Example:");
  });

  it("names a refused plan's reason by its refusal code", () => {
    const when = "2026-11-19T08:00:00Z";
    const [seg] = segments([
      { id: "plan-fail", seq: 1, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "pf", tool_name: "mcp__persona__task_plan",
        tool_input: { tasks: [{ title: "Deploy", prompt: "Deploy it" }] } },
      { id: "plan-fail-r", seq: 2, ts: when, role: "user", kind: "tool_result", tool_use_id: "pf", is_error: true,
        text: "Task plan rejected (written=false). Nothing was written.\n- task 1: done_when is too long",
        work_receipt: { v: 1, tool: "task_plan", error_code: "dependency_cycle" } },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const card = openWork().querySelector("[data-work-unresolved='true']");
    expect(card?.textContent).toContain("任务没派出去：任务依赖顺序有冲突");
  });

  it("says calmly that a plan was held because an agent already knows the subject, and opens to the offer", () => {
    const when = "2026-11-19T08:00:00Z";
    const offer = "Nothing started. Someone already knows this, so choose who does it.\n“Deploy”\n- free Agent know0001 on box.";
    const [seg] = segments([
      { id: "plan-held", seq: 1, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "ph", tool_name: "mcp__persona__task_plan",
        tool_input: { tasks: [{ title: "Deploy", prompt: "Deploy it" }] } },
      { id: "plan-held-r", seq: 2, ts: when, role: "user", kind: "tool_result", tool_use_id: "ph", text: offer, is_error: true },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = openWork();
    expect(group.getAttribute("data-work-unresolved-failure")).toBeNull();
    expect(group.querySelector("[data-work-unresolved], [data-work-healed], .text-red")).toBeNull();
    const card = group.querySelector<HTMLElement>('[data-work-tool="task_plan"]')!;
    expect(card.querySelector("[data-work-process-title]")?.textContent).toBe("已有 Agent 了解这件事，先不开工");
    expect(card.textContent).not.toContain("know0001");
    act(() => card.querySelector<HTMLButtonElement>("button[aria-expanded]")!.click());
    expect(card.textContent).toContain("free Agent know0001 on box");
  });

  it("leads with unresolved dispatch failures in the heading and keeps the steps in order", () => {
    const when = "2026-11-19T08:00:00Z";
    const [seg] = segments([
      { id: "read", seq: 1, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "r1", tool_name: "Read", tool_input: { file_path: "src/app.ts" } },
      { id: "read-r", seq: 2, ts: when, role: "user", kind: "tool_result", tool_use_id: "r1", text: "ok" },
      { id: "plan-fail", seq: 3, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "pf", tool_name: "mcp__persona__task_plan",
        tool_input: { tasks: [{ title: "Deploy", prompt: "Deploy it" }] } },
      { id: "plan-fail-r", seq: 4, ts: when, role: "user", kind: "tool_result", tool_use_id: "pf", text: "direct_owner_input_required", is_error: true },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = openWork();
    expect(group.getAttribute("data-work-unresolved-failure")).toBe("1");
    expect(group.querySelector("[data-work-heading]")?.textContent).toBe("1 项任务没派出去 · 查看了文件");
    const steps = group.querySelectorAll("[data-work-detail] [data-work-unresolved='true'], [data-work-detail] [data-action-row]");
    expect(steps[0].hasAttribute("data-action-row")).toBe(true);
    expect(steps[1].getAttribute("data-work-tool")).toBe("task_plan");
    expect(steps[1].textContent).toContain("任务没派出去：这一步必须你本人确认，Persona 不能代点");
  });

  it("folds a failed dispatch that a later message to the same Agent in the turn healed, even after words between them", () => {
    const when = "2026-11-19T08:00:00Z";
    const receipt = (input: string) => ({ v: 1, tool: "agent_send", delivery: "accepted", machine_id: "box", session_id: "worker01", input_id: input });
    const [seg] = segments([
      { id: "u", seq: 1, ts: when, role: "user", kind: "text", text: "Tell the worker the next step" },
      { id: "s1", seq: 2, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "s1", tool_name: "mcp__persona__agent_send",
        tool_input: { session_id: "worker01", text: "Next step", task: { title: "Review" } } },
      { id: "s1-r", seq: 3, ts: when, role: "user", kind: "tool_result", tool_use_id: "s1", is_error: true,
        text: "An Agent with an open task already has an assignment." },
      { id: "w", seq: 4, ts: when, role: "assistant", kind: "text", text: "It already has the task; sending a plain message." },
      { id: "s2", seq: 5, ts: when, role: "assistant", kind: "tool_use", tool_use_id: "s2", tool_name: "mcp__persona__agent_send",
        tool_input: { session_id: "worker01", text: "Next step" } },
      { id: "s2-r", seq: 6, ts: when, role: "user", kind: "tool_result", tool_use_id: "s2", text: "Sent.", work_receipt: receipt("in-2") },
      { id: "done", seq: 7, ts: when, role: "assistant", kind: "text", text: "Sent." },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const [failed, retried] = host.querySelectorAll<HTMLElement>("[data-work-group]");
    expect(retried.querySelector("[data-work-heading]")?.textContent).toBe("发送了 1 条协作消息");
    expect(failed.getAttribute("data-work-unresolved-failure")).toBeNull();
    expect(failed.querySelector("[data-work-heading]")?.textContent).not.toMatch(/没派出去|失败/);
    expect(host.textContent).not.toContain("没派出去");
    act(() => failed.querySelector<HTMLButtonElement>("button[aria-expanded]")!.click());
    const row = failed.querySelector('[data-work-healed="true"]')!;
    expect(row.querySelector("[data-work-healed-label]")?.textContent).toBe("已自动改好重发");
    expect(failed.querySelector("[data-a2a-status]")).toBeNull();
  });

  it("says a failed follow-up about an existing task was not sent, not that a task was not dispatched", () => {
    const [seg] = segments([
      { id: "s1", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "s1", tool_name: "mcp__persona__agent_send",
        tool_input: { session_id: "worker01", text: "Status?", task: { todo_id: "todo_abcd", supervisor: true } } },
      { id: "s1-r", seq: 2, role: "user", kind: "tool_result", tool_use_id: "s1", is_error: true,
        text: "task.supervisor conflicts with to-do todo_abcd; omit it or use supervisor: false. Nothing was sent" },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const group = openWork();
    expect(group.querySelector("[data-work-heading]")?.textContent).toBe("1 次发送消息失败");
    expect(group.querySelector("[data-work-process-badge]")?.textContent).toBe("发送消息");
    expect(group.querySelector("[data-a2a-status]")?.textContent).toBe("失败");
    expect(group.textContent).not.toMatch(/没派出去|派发任务/);
  });

  it.each([true, false])("opens only plan rows with proven target IDs (all admitted: %s)", (complete) => {
    const tasks = [{ title: "Same title", prompt: "First" }, { title: "Same title", prompt: "Second" }];
    const [seg] = segments([
      { id: "plan", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "plan",
        tool_name: "mcp__persona__task_plan", tool_input: { tasks } },
      { id: "result", seq: 2, role: "user", kind: "tool_result", tool_use_id: "plan",
        text: "- Same title → todo todo_old_a on box\n- Same title → todo todo_old_b on box",
        work_receipt: { v: 1, tool: "task_plan", plan_id: "plan_a", count: 2,
          todo_ids: complete ? ["todo_new_a", "todo_new_b"] : ["todo_new_b"] } },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="example-box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    // handed out for certain, each task has its own line, which stands for its row; else the rows say what was asked
    if (!complete) {
      const rows = [...openWork().querySelectorAll('[data-work-tool="task_plan"]')];
      expect(rows.map((row) => row.tagName === "BUTTON")).toEqual([false, false]);
      return;
    }
    expect(host.querySelector('[data-work-tool="task_plan"]')).toBeNull();
    const targets = [...host.querySelectorAll<HTMLButtonElement>("button[data-task-anchor]")];
    expect(targets).toHaveLength(2);
    for (const [i, button] of targets.entries()) {
      act(() => button.click());
      expect(column().task).toMatchObject({ id: i === 0 ? "todo_new_a" : "todo_new_b" });
    }
  });

  it.each(["agents", "assistant"] as const)("keeps commands, task dispatch, both collaboration cards and follow-ups in one rail (%s)", (lineStyle) => {
    const when = "2026-11-19T08:00:00Z";
    const tool = (seq: number, id: string, name: string, input: Record<string, unknown>, output: object | string = "Done"): Item[] => [
      { id, seq, ts: when, role: "assistant", kind: "tool_use", tool_use_id: id, tool_name: name, tool_input: input },
      { id: `r-${id}`, seq: seq + 1, ts: when, role: "user", kind: "tool_result", tool_use_id: id, text: typeof output === "string" ? output : JSON.stringify(output) },
    ];
    const tasks = [{ title: "Review the queue", prompt: "Measure the timeout.<persona-context>Hidden</persona-context>", cwd: "", machine: "devbox", todo_id: "todo_review" }];
    const plan: TaskPlan = { id: "plan_review", conversation: "caller-session", state: "started", created_at: when, tasks };
    const [seg] = segments([
      { id: "u", seq: 1, ts: when, role: "user", kind: "text", text: "Review the queue" },
      ...tool(2, "cmd-before", "Bash", { command: "pwd" }),
      ...tool(4, "cmd-second", "Bash", { command: "ls" }),
      ...tool(6, "plan", "mcp__persona__task_plan", { tasks }, "Queued 1 task for dispatch:\n- Review the queue → todo todo_review on devbox"),
      ...tool(8, "new", "a2a_create", { prompt: "Compare the baseline" }, { session_id: "codex-review", launcher: "codex", input_id: "first" }),
      ...tool(10, "read", "Read", { file_path: "queue.md" }),
      ...tool(12, "send", "agent_send", { session_id: "codex-review", text: "Check the timeout too." }, { input_id: "received", delivery: "delivered" }),
      ...tool(14, "schedule", "persona_call", { name: "schedule_followup", arguments: { title: "Check again", prompt: "Review the new results.", at: "30m" } }),
      ...tool(16, "cancel", "schedule_cancel", { id: "once_review" }),
      ...tool(18, "cmd-after", "Bash", { command: "git status" }),
    ]);
    const feed: FeedItem[] = [
      { id: "plan-receipt", conversation: plan.conversation, kind: "plan", ref: plan.id, at: when, after_seq: 6, body: { plan } },
      { id: "task-receipt", conversation: plan.conversation, kind: "task", ref: "todo_review", at: when, after_seq: 7 },
    ];
    const rows = displayLines([{ kind: "segment", id: seg.id, seg, live: false }], feed);
    expect(rows.filter((row) => row.kind !== "day")).toHaveLength(1);
    const row = rows.find((row) => row.kind === "chat");
    if (row?.line.kind !== "segment") throw new Error("missing work segment");
    const displaySeg = row.line.seg;
    const [node, ...outside] = workBlocks(displaySeg.steps, { live: false });
    expect(outside).toEqual([]);
    if (node.kind !== "group") throw new Error("work escaped the group");
    expect(groupHeading(node)).toBe("派发 · Review the queue · 运行了命令和新建了 1 个 Agent"); // three kinds at the most, the dispatch is one of them
    act(() => root.render(<ChatContext.Provider value={baseCtx(lineStyle)}><SegmentView seg={displaySeg} live={false} trace={lineStyle === "assistant"} mid="devbox" sid="caller-session" expandFold={async () => true} /></ChatContext.Provider>));
    const group = openWork();
    const steps = [...group.querySelectorAll("[data-action-row], [data-work-process-card]")].map((el) =>
      el.getAttribute("data-tool-use") ?? el.getAttribute("data-handoff-card"));
    expect(steps).toEqual(["cmd-before", "cmd-second", "plan_review/0", "new", "read", "send", "schedule", "cancel", "cmd-after"]);
    // one that leads nowhere yet opens in place to what was sent
    act(() => group.querySelector<HTMLButtonElement>("[data-handoff-card] > button")!.click());
    expect(group.textContent).toContain("Measure the timeout.");
    expect(group.textContent).not.toContain("Hidden");
  });

  it.each(["claude", "codex", "agy"] as const)("uses the registered %s mark and exact destination from the canonical receipt", (agent) => {
    const peer = { machine_id: "devbox", session_id: `${agent}-worker`, title: "Worker session", agent, state: "idle" } as Session;
    act(() => applyCompleteSessions([peer]));
    const [seg] = segments([
      { id: "call", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "send", tool_name: "wrapped" },
      { id: "receipt", seq: 2, role: "user", kind: "tool_result", tool_use_id: "send", facets: {
        collaboration: { kind: "send", status: "delivered", target_machine: peer.machine_id, target_session_id: peer.session_id, input_id: "message-1" },
      } },
    ]);
    act(() => root.render(<ChatContext.Provider value={{ ...baseCtx(), scope: `${agent}:` }}>
      <SegmentView seg={seg} live={false} mid="devbox" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    const card = openWork().querySelector<HTMLButtonElement>('[data-a2a-card="send"]')!;
    expect(card.querySelector(`[data-agent-mark="${agent}"]`)).not.toBeNull();
    act(() => card.click());
    expect(location.pathname).toBe(`/s/devbox/${peer.session_id}`);
    expect(new URLSearchParams(location.search).get("at")).toBe("input:message-1");
  });
});

describe("native delivery receipts", () => {
  it.each(["accepted", "held", "expired", "unconfirmed", "visible"] as const)("preserves %s from both a facet and a legacy tool result", (status) => {
    const input = "example-input";
    const reason = status === "held" ? "bypass_permissions" : undefined;
    const step = {
      kind: "tool" as const,
      id: "peer-delivery",
      use: { id: "request", seq: 1, role: "assistant" as const, kind: "tool_use" as const, tool_name: "a2a_send",
        tool_use_id: "call-peer", tool_input: { session_id: "peer-session", text: "Inspect the receipt" } },
      result: { id: "receipt", seq: 2, role: "user" as const, kind: "tool_result" as const, tool_use_id: "call-peer",
        text: JSON.stringify({ session_id: "peer-session", input_id: input, delivery: status, reason }) },
      images: [],
    };
    const expected = { kind: "send", delivery: status, reason, at: status === "visible" ? `input:${input}` : undefined };
    expect(parseA2ACall(step)).toMatchObject(expected);
    expect(parseA2ACall({ ...step, result: { ...step.result, facets: { collaboration: {
      kind: "send", status, target_session_id: "peer-session", input_id: input, reason,
    } } } })).toMatchObject(expected);
  });
});

describe("queued tasks and refusal reasons", () => {
  const send = (result: Partial<Item>) => {
    const [seg] = segments([
      { id: "call", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "q", tool_name: "mcp__persona__agent_send",
        tool_input: { session_id: "peer", text: "Do the second part", task: { title: "Second part" } } },
      { id: "result", seq: 2, role: "user", kind: "tool_result", tool_use_id: "q", ...result } as Item,
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    return openWork();
  };
  const receipt = { v: 1, tool: "agent_send", machine_id: "box", session_id: "peer", delivery: "accepted", input_id: "queued-input",
    at: "input:queued-input", todo_id: "todo_second", queued_behind: "todo_first" };
  const todo = (id: string, title: string, extra: Partial<Todo> = {}): Todo =>
    ({ id, title, notes: "", created_at: "2026-12-22T00:00:00Z", updated_at: "2026-12-22T00:00:00Z", spaces: [], agents: [], ...extra }) as Todo;

  it("shows a calm queued status until the to-do has its Agent, then the delivery, or why it could not go", () => {
    Object.assign(getState(), { todos: [todo("todo_first", "First part"), todo("todo_second", "Second part")] });
    const card = send({ text: "Queued for peer on box", work_receipt: receipt }).querySelector('[data-a2a-card="dispatch"]')!;
    const status = () => card.querySelector("[data-a2a-status]")!;
    expect(status().getAttribute("data-a2a-status")).toBe("queued");
    expect(status().textContent).toBe("排队中");
    expect(card.querySelector("[data-a2a-queued]")?.textContent).toBe("「First part」结束后自动开始。");
    expect(card.querySelector(".text-red")).toBeNull();

    act(() => putTodo(todo("todo_second", "Second part", { agents: [{ machine_id: "box", session_id: "peer" }] as Todo["agents"] })));
    expect(status()).toBeNull(); // it has gone on to its Agent
    expect(card.querySelector("[data-a2a-queued]")).toBeNull();

    act(() => putTodo(todo("todo_second", "Second part", { done_at: "2026-12-22T01:00:00Z", start_error: "排队的任务没能交给 Agent：已停止" })));
    expect(status().getAttribute("data-a2a-status")).toBe("failed");
    expect(card.textContent).toContain("排队的任务没能交给 Agent：已停止");
  });

  it.each([
    [{ v: 1, tool: "agent_send", reason: "这台电脑上的 Agent 上下文快满了" }, "Refused.", "没发出去：这台电脑上的 Agent 上下文快满了"],
    [{ v: 1, tool: "agent_send", error_code: "agent_busy", reason: "s already works on to-do x" }, "Refused.", "这个 Agent 还在做另一项任务"],
    [undefined, "Error: peer already works on supervised task todo_x. Use todo_update; nothing was sent", "这个 Agent 还在做另一项任务"],
    [undefined, "this Agent is view-only: read only", "这个 Agent 只能查看"],
    [undefined, "its context is nearly full; nothing was started", "没发出去：its context is nearly full"],
  ] as const)("says why a send was refused (%j, %s)", (work_receipt, text, words) => {
    expect(send({ text, is_error: true, ...(work_receipt ? { work_receipt } : {}) }).textContent).toContain(words);
  });

  it("says why a plan was refused when no code words it", () => {
    const [seg] = segments([
      { id: "plan", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "plan", tool_name: "mcp__persona__task_plan",
        tool_input: { tasks: [{ title: "Task", prompt: "Review" }] } },
      { id: "result", seq: 2, role: "user", kind: "tool_result", tool_use_id: "plan", is_error: true,
        text: "Task plan rejected. Nothing was written.\n- task 1: the trust for /code is not granted; ask the owner" },
    ]);
    act(() => root.render(<ChatContext.Provider value={baseCtx("assistant")}>
      <SegmentView seg={seg} live={false} mid="box" sid="caller-session" expandFold={async () => true} />
    </ChatContext.Provider>));
    expect(openWork().querySelector('[data-work-tool="task_plan"]')!.textContent).toContain("任务没派出去：task 1: the trust for /code is not granted");
  });
});
