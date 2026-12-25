// @vitest-environment jsdom
// A bare <br>, <br/>, <br /> or <BR> in Markdown (a table cell's line break, mostly) is a real line break everywhere
// Markdown is drawn, and in a card's table cells; code keeps it as written, and any other HTML, a <br> with an
// attribute included, stays text (no raw HTML is ever rendered).
import type { ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia ??= () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

import { readView, type UIView } from "../lib/extension-ui";
import { INERT, ViewMarkdown, ViewSections } from "../views/extensions/ViewBody";
import { Markdown } from "./Markdown";
import { tableHtml, tableToTsv } from "./tableCopy";

const RENDERERS: Record<string, (md: string) => ReactElement> = {
  "Markdown (chat, agents, to-dos, cards)": (md) => <Markdown text={md} />,
  "Markdown with line breaks": (md) => <Markdown text={md} lineBreaks />,
  "Markdown while streaming": (md) => <Markdown text={md} streaming />,
  "ViewMarkdown (persona-view markdown)": (md) => <ViewMarkdown text={md} />,
};
const RAW_HTML_SHOWN = Object.entries(RENDERERS).filter(([name]) => name.startsWith("Markdown"));

const body = (element: ReactElement) => new DOMParser().parseFromString(`<body>${renderToStaticMarkup(element)}</body>`, "text/html").body;
const brs = (el: Element | null | undefined) => el?.querySelectorAll("br").length ?? -1;
const showsBrTag = (el: Element) => /<\s*br/i.test(el.textContent ?? "");

// the owner's screenshot: Chinese, bold and inline code in GFM cells, every spelling of the tag
const TABLE = [
  "| 层级 | 要求 |",
  "| --- | --- |",
  "| **L1: 推理服务与集群系统层** <br> (Serving / Cluster Infra) | **必须掌握：**<br>- 能看懂 `model.py` 并手算显存 <br/>- 吃透 Continuous Batching<br />- 精通科学压测与线上排障<BR>完 |",
  "",
  // while a reply streams, a table's last row is held until something follows it (it may still be growing)
  "以上。",
].join("\n");

describe.each(Object.entries(RENDERERS))("%s", (_, draw) => {
  it("draws every <br>, <br/>, <br /> and <BR> in a table cell as a line break, bold and code kept", () => {
    const page = body(draw(TABLE));
    const cells = page.querySelectorAll("td");
    expect(cells).toHaveLength(2);
    expect(brs(cells[0])).toBe(1);
    expect(brs(cells[1])).toBe(4);
    expect(cells[0].querySelector("strong")?.textContent).toBe("L1: 推理服务与集群系统层");
    expect(cells[1].querySelector("strong")?.textContent).toBe("必须掌握：");
    expect(cells[1].querySelector("code")?.textContent).toBe("model.py");
    expect(cells[1].textContent).toContain("精通科学压测与线上排障");
    expect(showsBrTag(page)).toBe(false);
  });

  it("breaks paragraphs, list items and headings, and keeps a line of nothing but <br> as an empty line", () => {
    const page = body(draw("第一行<br>第二行<br/>第三行\n\n- 列表项一<br />续行\n- 列表项二<BR>续行\n\n<br>\n\n## 标题<br>副标题"));
    const paragraphs = [...page.querySelectorAll("p")];
    expect(brs(paragraphs.find((p) => p.textContent?.startsWith("第一行")))).toBe(2);
    expect([...page.querySelectorAll("li")].map(brs)).toEqual([1, 1]);
    expect(brs(page.querySelector("h2, h4"))).toBe(1);
    expect(paragraphs.some((p) => p.textContent?.trim() === "" && brs(p) === 1)).toBe(true);
    expect(showsBrTag(page)).toBe(false);
  });

  it("leaves a <br> in inline code and in a fenced block as written text", () => {
    const page = body(draw("行内 `<br>` 与 `a <BR/> b` 不变\n\n```html\n<p>a<br>b</p>\n<br />\n```"));
    expect(brs(page)).toBe(0);
    const codes = [...page.querySelectorAll("p code")].map((c) => c.textContent);
    expect(codes).toEqual(["<br>", "a <BR/> b"]);
    expect(page.querySelector("pre")?.textContent).toContain("<p>a<br>b</p>\n<br />");
  });

  it("never renders other tags or a <br> with an attribute", () => {
    const page = body(draw([
      "<script>alert(1)</script>",
      "",
      '段落 <img src=x onerror=alert(1)> 与 <br onclick="alert(1)"> 与 <div>块</div> 与 <BR style="color:red">',
      "",
      "| a | b |",
      "| --- | --- |",
      '| <br onclick="alert(1)">x | <img src=x onerror=alert(1)> |',
    ].join("\n")));
    expect(page.querySelector("script, img, iframe, [onclick], [onerror]")).toBeNull();
    expect(brs(page)).toBe(0);
    expect([...page.querySelectorAll("div")].some((d) => d.textContent === "块")).toBe(false);
  });
});

describe.each(RAW_HTML_SHOWN)("%s shows other HTML as its text", (_, draw) => {
  it("escapes script, img onerror, div and a <br> with an attribute", () => {
    const page = body(draw('<script>alert(1)</script>\n\n段落 <img src=x onerror=alert(1)> 与 <br onclick="alert(1)">x 与 <div>块</div>'));
    const text = page.textContent ?? "";
    expect(text).toContain("<script>alert(1)</script>");
    expect(text).toContain("<img src=x onerror=alert(1)>");
    expect(text).toContain('<br onclick="alert(1)">x');
    expect(text).toContain("<div>块</div>");
    expect(page.querySelector("script, img, [onclick], [onerror]")).toBeNull();
  });
});

describe("a <br> at the end of a written line", () => {
  it.each([
    ["as written", <Markdown text={"上一行<br>\n下一行"} />],
    ["in a reply read line by line", <Markdown text={"上一行<br>\n下一行"} lineBreaks />],
  ])("is that line's one break, %s", (_, element) => {
    const p = body(element).querySelector("p");
    expect(brs(p)).toBe(1);
    expect(p?.textContent?.replace(/\s/g, "")).toBe("上一行下一行");
  });
});

describe("the table's Copy", () => {
  it("copies a cell's <br> as a line inside one quoted cell, and keeps it in the HTML", () => {
    const table = body(<Markdown text={TABLE} />).querySelector("table")!;
    expect(tableToTsv(table)).toBe(
      "层级\t要求\n" +
        '"L1: 推理服务与集群系统层\n(Serving / Cluster Infra)"\t' +
        '"必须掌握：\n- 能看懂 model.py 并手算显存\n- 吃透 Continuous Batching\n- 精通科学压测与线上排障\n完"',
    );
    const html = tableHtml(table);
    expect(html.match(/<br>/g)).toHaveLength(5);
    expect(html).not.toContain("&lt;br");
  });
});

describe("Mermaid", () => {
  it("gets its source as written: Mermaid draws a label's <br> itself", () => {
    const page = body(<Markdown text={"```mermaid\ngraph TD\n  A[L1<br>Serving] --> B[L2<br/>Model]\n```"} />);
    const block = page.querySelector("[data-mermaid]");
    expect(block?.querySelector("code")?.textContent).toContain("A[L1<br>Serving] --> B[L2<br/>Model]");
    expect(brs(block)).toBe(0);
  });
});

describe("persona-view table", () => {
  const draw = (items: unknown[]) => {
    const view: UIView = readView({ sections: [{ items }] });
    return body(<ViewSections view={view} {...INERT} />);
  };

  it("breaks a cell or a column title at a bare <br> and shows anything else as its text", () => {
    const page = draw([{
      type: "table",
      columns: [{ title: "层级<br>Layer" }, { title: "要求" }],
      rows: [
        ["L1 <br> (Serving)", "看懂 model.py<br/>压测<br />排障<BR>完"],
        ['<br onclick="alert(1)">x', "<script>alert(1)</script><img src=x onerror=alert(1)>"],
      ],
    }]);
    expect(brs(page.querySelector("th"))).toBe(1);
    const cells = page.querySelectorAll("td");
    expect([...cells].map(brs)).toEqual([1, 3, 0, 0]);
    expect(cells[1].textContent).toBe("看懂 model.py压测排障完");
    expect(cells[2].textContent).toBe('<br onclick="alert(1)">x');
    expect(cells[3].textContent).toBe("<script>alert(1)</script><img src=x onerror=alert(1)>");
    expect(page.querySelector("script, img, [onclick], [onerror]")).toBeNull();
  });
});
