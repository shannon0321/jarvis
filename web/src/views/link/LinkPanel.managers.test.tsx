// @vitest-environment jsdom
// Several managers: a document or Moments post a chat's link opens in the panel
// is read as that chat's manager, and so is everything the panel loads for it and every link inside it; the default's
// names none.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { readView } from "../../lib/extension-ui";
import { ItemManager, LinkManager, resetManagerChoice, setRosterDefault } from "../../lib/manager-choice";
import { getPanel } from "../../lib/panel";
import { Markdown } from "../../ui/Markdown";
import { INERT, ViewMarkdown, ViewSections } from "../extensions/ViewBody";
import { LinkPanel } from "./LinkPanel";

const media = vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  const state = { reduce: false };
  g.matchMedia = (q: string) => ({ matches: q.includes("reduce") && state.reduce, media: q, addEventListener() {}, removeEventListener() {} });
  return state;
});

const POST = "https://example.feishu.cn/client/moments/detail?postId=12345";

let host: HTMLDivElement;
let root: Root;
const calls: { url: string; header: string | null }[] = [];
let scrolled: [Element, unknown][] = [];
const own = Object.getOwnPropertyDescriptor(Element.prototype, "scrollIntoView");

beforeEach(() => {
  calls.length = 0;
  resetManagerChoice();
  setRosterDefault("assistant");
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  scrolled = [];
  Element.prototype.scrollIntoView = function (this: Element, o?: unknown) {
    scrolled.push([this, o]);
  };
  localStorage.clear();
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({ url, header: new Headers(init?.headers).get("X-Persona-Manager") });
    let body: unknown = {};
    if (url.includes("/documents/read?")) body = { title: "Plan", markdown: "# Goals\n\nWhy.\n\n## Steps\n\nHow.\n\n![pic](</api/v1/lark/raw/documents/media/k1>)\n\n[next](https://example.feishu.cn/docx/Next1)" };
    else if (url.includes("/documents/comments")) body = { threads: [] };
    else if (url.includes("/moments/posts/12345/comments")) body = { comments: [] };
    else if (url.includes("/moments/posts/12345")) body = { id: "12345", userName: "Sample", content: "Post" };
    return { ok: true, status: 200, text: async () => JSON.stringify(body), headers: new Headers() };
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  history.pushState(null, "", "/");
  media.reduce = false;
  vi.unstubAllGlobals();
  if (own) Object.defineProperty(Element.prototype, "scrollIntoView", own);
  else delete (Element.prototype as Partial<Element>).scrollIntoView;
});

const click = (el: Element) => act(() => void el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, button: 0 })));
const linkTo = (href: string) => [...host.querySelectorAll("a")].find((a) => a.getAttribute("href") === href)!;

it("says in the page's words that a post did not load for want of a connection", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => { throw new TypeError("Failed to fetch"); }));
  await act(async () => root.render(<LinkPanel url={POST} />));
  await act(async () => { await Promise.resolve(); });
  expect(host.textContent).toContain(t("lib-api.cant_reach_hub"));
  expect(host.textContent).not.toContain("Failed to fetch");
});

describe("a link in a chat", () => {
  it("opens the document in the panel as the chat's manager, an inbox item's when no chat says, the default's naming none", async () => {
    const doc = "https://example.feishu.cn/docx/Chat1";
    const text = `[the plan](${doc})`;
    act(() => root.render(<LinkManager.Provider value="m-2"><Markdown text={text} /></LinkManager.Provider>));
    click(linkTo(doc));
    expect(getPanel()).toEqual({ kind: "link", url: doc, title: "the plan", manager: "m-2" });

    act(() => root.render(<ItemManager.Provider value="m-3"><Markdown text={text} /></ItemManager.Provider>));
    click(linkTo(doc));
    expect(getPanel()).toMatchObject({ kind: "link", url: doc, manager: "m-3" });

    act(() => root.render(<LinkManager.Provider value="assistant"><Markdown text={text} /></LinkManager.Provider>));
    click(linkTo(doc));
    expect(getPanel()).toMatchObject({ kind: "link", url: doc });
    expect((getPanel() as { manager?: string }).manager).toBeUndefined();
  });

  it("opens an extension view's link rows and Markdown links as the chat's or inbox item's manager", () => {
    const doc = "https://example.feishu.cn/docx/Card1";
    const view = readView({ sections: [{ items: [{ type: "link", url: doc, title: "Card link" }] }] });
    act(() => root.render(<LinkManager.Provider value="m-2"><ViewSections view={view} {...INERT} /><ViewMarkdown text={`[in text](${doc}#t)`} /></LinkManager.Provider>));
    click(linkTo(doc));
    expect(getPanel()).toEqual({ kind: "link", url: doc, title: "Card link", manager: "m-2" });
    click(linkTo(`${doc}#t`));
    expect(getPanel()).toMatchObject({ kind: "link", url: `${doc}#t`, manager: "m-2" });

    act(() => root.render(<ItemManager.Provider value="m-3"><ViewSections view={view} {...INERT} /></ItemManager.Provider>));
    click(linkTo(doc));
    expect(getPanel()).toMatchObject({ kind: "link", url: doc, manager: "m-3" });
  });
});

describe("the panel of another manager's link", () => {
  it("reads the document, its comments and its media as that manager, and opens links inside it as that manager", async () => {
    const doc = "https://example.feishu.cn/docx/Panel1";
    await act(async () => root.render(<LinkPanel url={doc} manager="m-2" />));
    const lark = calls.filter((c) => c.url.includes("/lark/"));
    expect(lark.map((c) => new URL(c.url, "http://hub").pathname)).toEqual(expect.arrayContaining(["/api/v1/lark/raw/documents/read", "/api/v1/lark/raw/documents/reader/info", "/api/v1/lark/raw/documents/ai-summary", "/api/v1/lark/raw/documents/comments"]));
    expect(lark.map((c) => c.header)).toEqual(lark.map(() => "m-2"));
    const img = host.querySelector("img")!;
    expect(new URL(img.getAttribute("src")!, "http://hub").searchParams.get("manager")).toBe("m-2");

    click(linkTo("https://example.feishu.cn/docx/Next1"));
    expect(getPanel()).toMatchObject({ kind: "link", url: "https://example.feishu.cn/docx/Next1", manager: "m-2" });
  });

  it("reads a Moments post and its comments as that manager", async () => {
    await act(async () => root.render(<LinkPanel url={POST} manager="m-2" />));
    const moments = calls.filter((c) => c.url.includes("/lark/moments/"));
    expect(moments.map((c) => new URL(c.url, "http://hub").pathname).sort()).toEqual(["/api/v1/lark/moments/posts/12345", "/api/v1/lark/moments/posts/12345/comments"]);
    expect(moments.map((c) => c.header)).toEqual(["m-2", "m-2"]);
  });

  it.each([
    [false, "smooth"],
    [true, "auto"],
  ] as const)("opens the default manager's document and follows its outline with reduced motion %s", async (reduce, behavior) => {
    media.reduce = reduce;
    const doc = "https://example.feishu.cn/docx/Default1";
    await act(async () => root.render(<LinkPanel url={doc} />));
    const lark = calls.filter((c) => c.url.includes("/lark/"));
    expect(lark.length).toBeGreaterThan(0);
    expect(lark.map((c) => c.header)).toEqual(lark.map(() => null));
    expect(new URL(host.querySelector("img")!.getAttribute("src")!, "http://hub").searchParams.get("manager")).toBeNull();

    const contents = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("link-linkpanel.outline")}"]`)!;
    act(() => contents.click());
    const steps = [...document.querySelectorAll<HTMLButtonElement>(`nav[aria-label="${t("link-linkpanel.outline")}"] button`)].find((b) => b.textContent === "Steps")!;
    scrolled = [];
    act(() => steps.click());
    expect(scrolled).toEqual([[host.querySelector("h2"), { block: "start", behavior }]]);
    expect(host.querySelector("h2")!.textContent).toBe("Steps");
  });
});
