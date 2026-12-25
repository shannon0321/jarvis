import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { buildTaskIndex } from "../../lib/tasks";
import { segments } from "../../lib/turn-segments";
import type { Item } from "../../lib/types";
import { ChatContext } from "./chat-context";
import { SegmentView } from "./SegmentView";
import { CompactDivider, NoticeRow } from "./Steps";

describe("CompactDivider", () => {
  it("is one separator with what is known, the folded notices on hover", () => {
    const item: Item = { id: "n1", seq: 1, role: "system", kind: "notice", text: "上下文已压缩", compact: { trigger: "manual", pre_tokens: 181_000, notes: ["压缩上下文", "上下文已压缩"] } };
    const html = renderToStaticMarkup(<CompactDivider item={item} />);
    expect(html).toContain('role="separator"');
    expect(html).toContain(">以上内容已压缩 · 手动 · 压缩前 18.1 万 token<");
    expect(html).toContain('title="压缩上下文\n上下文已压缩"');
  });
});

describe("unified background command presentation", () => {
  it("suppresses empty lifecycle notices and folds same-exchange background command completions into the command row", () => {
    const items: Item[] = [
      { id: "u1#0", seq: 1, role: "user", kind: "text", text: "运行门禁" },
      { id: "c1#0", seq: 2, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: "call-1", tool_input: { command: "npm test", description: "运行全量测试", run_in_background: true }, facets: { tool: { kind: "execute", name: "Bash", task_id: "task-1" } } },
      { id: "r1#0", seq: 3, role: "user", kind: "tool_result", tool_use_id: "call-1", text: "Tool is running as a background task with task id: task-1", outcome: { status: "background" }, facets: { task: { id: "task-1", kind: "shell", status: "running" } } },
      { id: "a1#0", seq: 4, role: "assistant", kind: "text", text: "测试已在后台启动，完成后汇报。" },
      { id: "n-empty#0", seq: 5, role: "system", kind: "notice", text: "", facets: { task: { id: "task-1", kind: "shell", status: "completed", exit_code: 0 } } },
      { id: "n-done#0", seq: 6, role: "system", kind: "notice", text: "后台任务有更新", task: { kind: "shell", status: "completed", task_id: "task-1", tool_use_id: "call-1", exit_code: 0, detail: "PASS all tests" }, facets: { parent_id: "call-1", task: { id: "task-1", kind: "shell", status: "completed", exit_code: 0 } } },
    ];
    const segs = segments(items);
    expect(segs).toHaveLength(1);
    const html = renderToStaticMarkup(
      <ChatContext.Provider value={{ tasks: buildTaskIndex(items), subagents: [], scope: "t:" }}>
        <SegmentView seg={segs[0]} live={false} mid="m" sid="s" expandFold={async () => {}} />
      </ChatContext.Provider>,
    );
    expect(html.match(/data-work-group=/g)).toHaveLength(1);
    expect(html).not.toContain("后台任务有更新");
    expect(html).not.toContain("后台 ·");
    expect(html).not.toContain(">已完成<");
    expect(html.indexOf("运行了命令")).toBeLessThan(html.indexOf("测试已在后台启动"));
  });

  it("shows native shell lifecycle rows with their own status and output", () => {
    for (const [status, label] of [["running", "后台 · 运行中"], ["waiting", "等待中"], ["completed", "已完成"], ["failed", "退出码 7"]] as const) {
      const item: Item = {
        id: status, seq: 1, role: "system", kind: "notice", text: "Check the result",
        facets: {
          notice: { code: "task_update", severity: "info" },
          native: { agent: "claude", type: "task_notification" },
          task: { id: "task-1", kind: "shell", status, title: "Check the result", output_file: "output.log",
            ...(status === "failed" ? { exit_code: 7 } : {}) },
        },
      };
      const html = renderToStaticMarkup(<NoticeRow item={item} mid="m" sid="s" />);
      expect(html).toContain(label);
      expect(html).toContain("Check the result");
    }
  });

  it("never renders an empty bell icon for a textless or generic wake/non-wake task update notice", () => {
    const empty: Item = { id: "n0", seq: 1, role: "system", kind: "notice", text: "" };
    const genericWake: Item = { id: "n1", seq: 2, role: "system", kind: "notice", text: "后台任务有更新", wake: true };
    const genericPlain: Item = { id: "n2", seq: 3, role: "system", kind: "notice", text: "后台任务有更新" };
    const genericPlainEn: Item = { id: "n3", seq: 4, role: "system", kind: "notice", text: "A background task has an update" };
    expect(renderToStaticMarkup(<NoticeRow item={empty} mid="m" sid="s" />)).toBe("");
    expect(renderToStaticMarkup(<NoticeRow item={genericWake} mid="m" sid="s" />)).toBe("");
    expect(renderToStaticMarkup(<NoticeRow item={genericPlain} mid="m" sid="s" />)).toBe("");
    expect(renderToStaticMarkup(<NoticeRow item={genericPlainEn} mid="m" sid="s" />)).toBe("");
  });

  it("humanizes retry attempt 503 and direct_owner_input_required notices into plain copy", () => {
    const retryNotice: Item = {
      id: "r503",
      seq: 1,
      role: "system",
      kind: "notice",
      text: "API error (attempt 2): upstream capacity exhausted HTTP 503",
    };
    const retryHtml = renderToStaticMarkup(<NoticeRow item={retryNotice} mid="m" sid="s" />);
    expect(retryHtml).toContain("模型暂时没容量，正在自动重试（第 2 次）");
    expect(retryHtml).not.toContain(">API error (attempt 2)");

    const ownerNotice: Item = {
      id: "owner-only",
      seq: 2,
      role: "system",
      kind: "notice",
      text: "direct_owner_input_required: must be confirmed by owner",
    };
    const ownerHtml = renderToStaticMarkup(<NoticeRow item={ownerNotice} mid="m" sid="s" />);
    expect(ownerHtml).toContain("这一步必须你本人确认，Persona 不能代点");
  });

  it("folds consecutive usage-limit warnings between tool calls while preserving post-recovery warnings and hard rejections", () => {
    const rateLimitNative = { agent: "claude", type: "rate_limit_event" } as const;
    const items: Item[] = [
      { id: "u1#0", seq: 1, role: "user", kind: "text", text: "运行检查" },
      { id: "c1#0", seq: 2, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: "call-1", tool_input: { command: "pwd" }, facets: { tool: { kind: "execute", name: "Bash" } } },
      { id: "w1#0", seq: 3, role: "system", kind: "notice", text: "接近模型用量上限（当前仍可继续）", facets: { native: rateLimitNative, notice: { code: "usage_limit", severity: "warning", args: { status: "allowed_warning" } } } },
      { id: "r1#0", seq: 4, role: "user", kind: "tool_result", tool_use_id: "call-1", text: "/workspace" },
      { id: "c2#0", seq: 5, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: "call-2", tool_input: { command: "ls" }, facets: { tool: { kind: "execute", name: "Bash" } } },
      { id: "w2#0", seq: 6, role: "system", kind: "notice", text: "接近模型用量上限（当前仍可继续）", facets: { native: rateLimitNative, notice: { code: "usage_limit", severity: "warning", args: { status: "allowed_warning" } } } },
      { id: "m-dup#0", seq: 7, role: "system", kind: "notice", text: "", facets: { native: { agent: "claude", type: "rate_limit_event", name: "allowed_warning" } } },
      { id: "w3#0", seq: 8, role: "system", kind: "notice", text: "接近模型用量上限（当前仍可继续）", facets: { native: rateLimitNative, notice: { code: "usage_limit_warning", severity: "warning", args: { status: "allowed_warning" } } } },
      { id: "r2#0", seq: 9, role: "user", kind: "tool_result", tool_use_id: "call-2", text: "README.md" },
      { id: "ok#0", seq: 10, role: "system", kind: "notice", text: "", facets: { native: { agent: "claude", type: "rate_limit_event", name: "allowed" } } },
      { id: "w4#0", seq: 11, role: "system", kind: "notice", text: "接近模型用量上限（当前仍可继续）", facets: { native: rateLimitNative, notice: { code: "usage_limit_warning", severity: "warning", args: { status: "allowed_warning" } } } },
      { id: "lim#0", seq: 12, role: "system", kind: "notice", text: "已达到模型用量上限", facets: { native: rateLimitNative, notice: { code: "usage_limit", severity: "warning", args: { status: "rejected" } } } },
    ];
    const segs = segments(items);
    expect(segs).toHaveLength(1);
    const notices = segs[0].steps.filter((step) => step.kind === "notice").map((step) => step.item.id);
    expect(notices).toEqual(["w1#0", "w4#0", "lim#0"]);
  });
});
