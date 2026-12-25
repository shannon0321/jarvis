import { describe, expect, it } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import ReactMarkdown from "react-markdown";
import type { ReactElement } from "react";
import remarkMath from "remark-math";
import remarkGfm from "remark-gfm";
import remarkCjkFriendly from "remark-cjk-friendly";
import remarkCjkFriendlyParse from "remark-cjk-friendly/parseOnly";
import type { Pluggable, PluggableList } from "unified";
import remarkGfmParse from "./remark-gfm-parse";
import { Markdown } from "./Markdown";
import { ViewMarkdown } from "../views/extensions/ViewBody";
import { DocMarkdown } from "../views/link/DocContent";

// The parse-only plugins must render exactly what the full remark-gfm / remark-cjk-friendly did (#2687), with ~~…~~
// as the only strikethrough (singleTilde off).
const REMARK_GFM: Pluggable = [remarkGfm, { singleTilde: false }];
// A single document checks plugin interactions as well as each GFM construct.
const article = [
  "| 名称 | 数量 |\n| :-- | --: |\n| 苹果 | 3 |\n| `a|b` | 4 |",
  "这个 ~~删掉~~ 了，~单个~ 不算",
  "- [ ] 待办\n- [x] 完成\n  - [ ] 子项",
  "看 https://example.com/a?b=1 和 www.example.com，邮件 me@example.com",
  "正文[^1]，再一个[^note]。\n\n[^1]: 第一个脚注\n[^note]: 第二个 **脚注**",
  "这是**「强调」**的文字，*（斜体）*也是，__下划线__（括号）",
  "# 标题\n\n> 引用 ~~删~~ https://example.com\n\n| a |\n| - |\n| 是**「粗体」**吗 |\n\n$x^2$ 和 [链接](https://example.com)",
].join("\n\n");

function html(source: string, plugins: PluggableList): string {
  return renderToStaticMarkup(<ReactMarkdown remarkPlugins={plugins}>{source}</ReactMarkdown>);
}

const paragraph = "需要先对齐 12 月 3~10 日上游分支和线上 Prompt 新增的 3 处业务合同，再在测试真机灰度跑通 3~5 条验证。";

describe("remark-gfm-parse", () => {
  it("matches GFM for the article while leaving CJK emphasis to the CJK plugin", () => {
    const parsed = html(article, [remarkGfmParse]);
    expect(parsed).toBe(html(article, [REMARK_GFM]));
    expect(parsed).toContain("<table>");
    expect(parsed).toContain("<del>删掉</del>");
    expect(parsed).toContain("~单个~");
    expect(parsed).toContain('type="checkbox"');
    expect(parsed).toContain('href="https://example.com/a?b=1"');
    expect(parsed).toContain('data-footnotes="true"');
    expect(parsed).not.toContain("<strong>「强调」</strong>");
  });

  it("matches the full plugins when GFM, CJK emphasis and math are combined", () => {
    const parsed = html(article, [remarkGfmParse, remarkMath, remarkCjkFriendlyParse]);
    expect(parsed).toBe(html(article, [REMARK_GFM, remarkMath, remarkCjkFriendly]));
    expect(parsed).toContain("<strong>「强调」</strong>");
    expect(parsed).toContain("math-inline");
  });

  it("leaves a paragraph with two numeric ranges exactly as written", () => {
    expect(html(paragraph, [remarkGfmParse])).toBe("<p>" + paragraph + "</p>");
  });
});

const RENDERERS: Record<string, (md: string) => ReactElement> = {
  "remark-gfm-parse": (md) => <ReactMarkdown remarkPlugins={[remarkGfmParse]}>{md}</ReactMarkdown>,
  "Markdown (chat, agents, to-dos, cards)": (md) => <Markdown text={md} />,
  "Markdown with line breaks": (md) => <Markdown text={md} lineBreaks />,
  "Markdown while streaming": (md) => <Markdown text={md} streaming />,
  ViewMarkdown: (md) => <ViewMarkdown text={md} />,
  DocMarkdown: (md) => <DocMarkdown markdown={md} />,
};

// A single tilde in a range must never strike out the text leading to the next range.
const ranges = [
  paragraph,
  "~~旧方案~~ 新方案",
  "预计 10~20 分钟、节省 50~70%，误差控制在 10~20%，延迟降到 50~80ms",
  "- 第 1~2 周调研，第 3~4 周开发\n- 其余 5~8 人",
  "跑通 3~5 条，~~已废弃~~ 改为 10~20 条",
].join("\n\n");

it.each(Object.entries(RENDERERS))("%s strikes only the double tildes alongside numeric ranges", (_, draw) => {
  const rendered = renderToStaticMarkup(draw(ranges));
  expect(rendered.match(/<del[^>]*>.*?<\/del>/gs)).toEqual(["<del>旧方案</del>", "<del>已废弃</del>"]);
  const text = rendered.replace(/<[^>]+>/g, "");
  expect(text).toContain(paragraph);
  expect(text).toContain("10~20 分钟、节省 50~70%");
  expect(text).toContain("10~20%，延迟降到 50~80ms");
  expect(text).toContain("1~2 周调研，第 3~4 周开发");
  expect(text).toContain("5~8 人");
  expect(text).toContain("3~5 条，已废弃 改为 10~20 条");
});
