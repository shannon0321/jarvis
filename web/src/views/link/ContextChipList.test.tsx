import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { newContext } from "../../lib/links";
import { getState } from "../../lib/store";
import { ContextChipList } from "./ContextChipList";

const text = (html: string) => html.replace(/<[^>]*>/g, ""), tip = (html: string) => /title="([^"]*)"/.exec(html)?.[1];

it("draws an Agent as its row in small: its logo and its name, and nothing it said", () => {
  Object.assign(getState(), { sessionSummaries: [{ machine_id: "m1", session_id: "s1", title: "Release worker", cwd: "/w", agent: "codex" }] });
  const html = renderToStaticMarkup(<ContextChipList refs={[newContext("context", "Release worker", "persona://session/m1/s1", "会话「Release worker」（Codex）\n最近一条：正在跑测试")]} onRemove={() => {}} />);
  expect(text(html)).toBe("Release worker");
  expect(tip(html)).toBe("Release worker");
  expect(html).toContain('data-context-agent="m1/s1"');
  expect(html).toContain('data-agent-mark="codex"');
  expect(html).not.toContain('data-icon="quote"');
});

it("draws a passage as a quote, in words that are ink", () => {
  const html = renderToStaticMarkup(<ContextChipList refs={[newContext("context", "手册", "https://example.com/d", "第一步\n第二步")]} onRemove={() => {}} />);
  expect(text(html)).toBe("「第一步 第二步」");
  expect(tip(html)).toBe("引用 · 手册\n第一步\n第二步");
  expect(html).toContain('data-icon="quote"');
  expect(html).not.toContain("text-accent-ink");
});
