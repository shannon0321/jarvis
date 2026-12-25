// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { getState } from "../../lib/store";
import { ContextGroup, contextSummary } from "./ContextGroup";

const cs = [
  { kind: "instructions", title: "给 Agent 的说明", text: "## 怎么做" },
  { kind: "context", title: "前面的聊天", text: "10-31 09:00 张三：构建挂了" },
  { kind: "doc", title: "文档 · 手册", url: "https://example.com/d", text: "第一步" },
];

describe("ContextGroup", () => {
  it("summarizes one context by its title and several by their count", () => {
    expect(contextSummary(cs)).toBe("附带 3 项");
    expect(contextSummary([cs[1]])).toBe("前面的聊天");
    expect(contextSummary([{ kind: "edit", title: "段落", text: "x" }])).toBe("要改的内容 · 段落");
  });

  it("starts folded: one row, no titles or text", () => {
    const html = renderToStaticMarkup(<ContextGroup contexts={cs} />);
    expect(html).toContain("附带 3 项");
    expect(html).toContain('aria-expanded="false"');
    expect(html).not.toContain("前面的聊天");
    expect(html).not.toContain("构建挂了");
  });

  it("names an Agent as its row does and leads to it, beside what is folded", () => {
    const agent = { kind: "context", title: "名字很久以前", url: "persona://session/m1/s1", text: "会话「名字很久以前」（Claude）\n最近一条：不该露出来" };
    Object.assign(getState(), { sessionSummaries: [{ machine_id: "m1", session_id: "s1", title: "现在的名字", cwd: "/w", agent: "codex" }] });
    const html = renderToStaticMarkup(<ContextGroup contexts={[agent, cs[0]]} />);
    expect(html).toMatch(/<a href="\/s\/m1\/s1"[^>]*data-agent-ref="m1\/s1"/);
    expect(html).toContain('data-agent-mark="codex"');
    expect(html).toContain("现在的名字</span>");
    expect(html).toContain("给 Agent 的说明");
    expect(html).not.toContain("不该露出来");
    // one that no list has any more keeps the name it was sent with, and says of no maker that it was theirs
    Object.assign(getState(), { sessionSummaries: [] });
    const gone = renderToStaticMarkup(<ContextGroup contexts={[agent]} />);
    expect(gone).toContain("名字很久以前</span>");
    expect(gone).toContain('data-agent-mark="generic"');
    expect(gone).not.toContain("aria-expanded");
  });

  it("loads selected-skill details on disclosure and keeps the existing summary reversible", async () => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    const host = document.body.appendChild(document.createElement("div"));
    const root = createRoot(host);
    try {
      await act(async () => root.render(<ContextGroup contexts={[{ kind: "skill", title: "review", text: "project · .\nInspect boundaries", attrs: { ref: "opaque" } }]} />));
      expect(host.textContent).toContain("review");
      expect(host.textContent).not.toContain("Inspect boundaries");
      await act(async () => host.querySelector("button")!.click());
      await act(async () => vi.dynamicImportSettled());
      expect(host.textContent).toContain("Inspect boundaries");
      expect(host.querySelector("button")?.getAttribute("aria-expanded")).toBe("true");
      await act(async () => host.querySelector("button")!.click());
      expect(host.querySelector("button")?.getAttribute("aria-expanded")).toBe("false");
    } finally {
      await act(async () => root.unmount());
      host.remove();
    }
  });
});
