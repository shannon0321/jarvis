// @vitest-environment jsdom
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PathText } from "../ui/PathLinks";
import { imageURL } from "./api";
import { fileDownloadURL } from "./file-download";
import { copyWithoutToken, dragWithoutToken, withAddress } from "./leaving-page";

const attr = (address: string) => address.replaceAll("&", "&amp;");
const file = () => attr(fileDownloadURL("m", "/w/a.log", "/w", { inline: true }));
const reply = () => `<p>see <a href="${file()}"><code>a.log</code></a> or <a href="/s/m/other">that Agent</a></p>`;

beforeEach(() => {
  localStorage.setItem("persona.token", "device-token");
  document.addEventListener("copy", copyWithoutToken);
});
afterEach(() => {
  document.removeEventListener("copy", copyWithoutToken);
  document.body.replaceChildren();
  localStorage.clear();
  vi.restoreAllMocks();
});

type Pick = (body: HTMLElement, range: Range) => void;
const all: Pick = (body, range) => range.selectNodeContents(body);

/** Copies what `pick` chooses in `html`: what the page wrote on the clipboard, undefined when it left the copy to the browser. */
function copied(html: string, pick: Pick = all, target?: string) {
  document.body.innerHTML = html;
  const range = document.createRange();
  pick(document.body, range);
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  selection.addRange(range);
  const written: Record<string, string> = {};
  const event = Object.assign(new Event("copy", { bubbles: true, cancelable: true }), {
    clipboardData: { setData: (type: string, text: string) => { written[type] = text; } },
  });
  (target ? document.querySelector(target)! : document.body).dispatchEvent(event);
  return event.defaultPrevented ? written : undefined;
}
const pasted = (written: Record<string, string> | undefined) => new DOMParser().parseFromString(written?.["text/html"] ?? "", "text/html").body;

describe("a copy that has this browser's token in it", () => {
  it("is a whole reply with a file link: the link still names the file, the others stand whole", () => {
    const written = copied(reply());
    expect(JSON.stringify(written)).not.toMatch(/device-token|token=/);
    expect(written?.["text/plain"]).toBe("see a.log or that Agent");
    const [log, agent] = pasted(written).querySelectorAll("a");
    expect(new URL(log.href).searchParams.get("path")).toBe("/w/a.log");
    expect(agent.href).toBe(`${location.origin}/s/m/other`);
  });

  it("is a few letters of one file link: a browser copies the link around them", () => {
    const written = copied(reply(), (body, range) => {
      const words = body.querySelector("code")!.firstChild!;
      range.setStart(words, 1);
      range.setEnd(words, 4);
    });
    expect(JSON.stringify(written)).not.toMatch(/device-token|token=/);
    expect(written?.["text/plain"]).toBe(".lo");
    expect(pasted(written).querySelector("a")?.textContent).toBe(".lo");
  });

  it("is a paragraph with a picture", () => {
    const written = copied(`<p>before <img alt="chart" src="${attr(imageURL("m", "s", "i"))}"> after</p>`);
    expect(JSON.stringify(written)).not.toMatch(/device-token|token=/);
    expect(pasted(written).querySelector("img")?.getAttribute("src")).toBe("/api/v1/sessions/m/s/items/i/image");
  });

  it("is some rows of a list or a table: they stay rows of one", () => {
    const rows: Pick = (body, range) => range.selectNodeContents(body.querySelector("ul, tbody")!);
    expect(pasted(copied(`<ul><li><a href="${file()}">a</a></li><li>b</li></ul>`, rows)).querySelectorAll("ul > li")).toHaveLength(2);
    expect(pasted(copied(`<table><tbody><tr><td><a href="${file()}">a</a></td></tr><tr><td>b</td></tr></tbody></table>`, rows)).querySelectorAll("table tr")).toHaveLength(2);
  });

  it("keeps the token another site has in its own address", () => {
    const written = copied(`<a href="${file()}">a</a> <a href="https://example.com/?token=theirs">b</a>`);
    expect(written?.["text/html"]).toContain("https://example.com/?token=theirs");
    expect(written?.["text/html"]).not.toContain("device-token");
  });
});

describe("what is dragged out of the page, or into the message box", () => {
  /** Drags `data`: the types the page wrote again. */
  const dragged = (data: Record<string, string>) => {
    const again: string[] = [];
    dragWithoutToken({ dataTransfer: { types: Object.keys(data), getData: (type: string) => data[type], setData: (type: string, text: string) => { again.push(type); data[type] = text; } } } as unknown as DragEvent);
    return again;
  };

  it("has no token in any form it is dragged as", () => {
    const address = `http://hub${fileDownloadURL("m", "/w/a.log")}`;
    const data = { "text/uri-list": address, "text/plain": address, "text/html": `<a href="${attr(address)}">a.log</a>`, "text/x-note": "kept" };
    expect(dragged(data)).toEqual(["text/uri-list", "text/plain", "text/html"]);
    expect(JSON.stringify(data)).not.toMatch(/device-token|token=/);
    expect(new URL(data["text/uri-list"]).searchParams.get("path")).toBe("/w/a.log");
  });

  it("is left alone without one", () => expect(dragged({ "text/uri-list": "https://example.com/?token=theirs", "text/plain": "words" })).toEqual([]));
});

it("asks for no picture again while it copies one", () => {
  const src = vi.spyOn(HTMLImageElement.prototype, "src", "set"), attribute = vi.spyOn(HTMLImageElement.prototype, "setAttribute");
  copied(`<img alt="chart" src="${attr(imageURL("m", "s", "i"))}">`);
  expect([src.mock.calls, attribute.mock.calls]).toEqual([[], []]);
});

describe("any other copy stays the browser's own", () => {
  it.each([
    ["plain words", "<p>nothing to hide</p>"],
    ["another site's link", `<p><a href="https://example.com/?token=theirs">site</a></p>`],
    ["a link inside the app", `<p><a href="/s/m/other">that Agent</a></p>`],
  ])("%s", (_, html) => expect(copied(html)).toBeUndefined());

  it("words of a reply beside the link", () => {
    expect(copied(reply(), (body, range) => range.selectNodeContents(body.querySelector("p")!.firstChild!))).toBeUndefined();
  });

  it("a field's own words, while a reply is still selected", () => {
    expect(copied(`${reply()}<textarea></textarea>`, all, "textarea")).toBeUndefined();
  });

  it("words with nothing linked", () => {
    expect(copied(renderToStaticMarkup(createElement(PathText, { text: "see /w/a.log" })))).toBeUndefined();
  });
});

it("writes this hub's address in front of the pages a copied reply links to by their path", () => {
  const at = "/s/box/agent-1?at=m%230";
  expect(withAddress(`Option B.\n\n[The design](${at}) [task](/todos/t1) [file](/srv/a.ts) [site](https://example.com/s/a/b?at=x) ${at}`)).toBe(
    `Option B.\n\n[The design](${location.origin}${at}) [task](${location.origin}/todos/t1) [file](/srv/a.ts) [site](https://example.com/s/a/b?at=x) ${at}`);
});
