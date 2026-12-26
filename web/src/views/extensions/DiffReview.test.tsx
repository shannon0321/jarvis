// @vitest-environment jsdom
import { act, act as flush } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { loadPages } from "../../lib/lazy-page";
import { SHOWCASE } from "../../showcase/snapshots";
import { readView, type UIAction, type UIActionResult, type UIItem, type UIView } from "../../lib/extension-ui";
import { t } from "../../i18n";
import { INERT, ViewSections } from "./ViewBody";
import { ReviewBar, ReviewKeys, ReviewProvider, ReviewToolbar } from "./DiffReview";
import { isolateBlock } from "../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const basicsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const media = vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  const pointer = { coarse: false, narrow: false };
  g.IS_REACT_ACT_ENVIRONMENT = true;
  basicsStubs.matchMedia = (q: string) => ({
    get matches() { return q.includes("min-width") && !pointer.narrow || q === "(pointer: coarse)" && pointer.coarse; },
    addEventListener() {},
    removeEventListener() {},
  });
  return pointer;
});
const scrollStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const mediaScroll = vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  const state = { reduce: false };
  scrollStubs.matchMedia = (q: string) => ({ matches: q.includes("reduce") && state.reduce, media: q, addEventListener() {}, removeEventListener() {} });
  return state;
});

// UI version 5's code review drawn from the component showcase page code-review-v5: words that changed, a range of lines picked
// for a comment, drafts and suggestions, hidden lines asked for as lines, viewed marks, generated files folded, the
// pending review's bar — and what each sends.
describe("basics", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = basicsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  type Sent = [string, Record<string, string> | undefined];

  let host: HTMLDivElement | null = null;

  let root: Root | null = null;

  beforeEach(() => {
    localStorage.clear();
    media.coarse = false;
    media.narrow = false;
  });

  afterEach(() => {
    // Unmounted inside act, so React has no work left for after the environment is torn down.
    flush(() => root?.unmount());
    root = null;
    host?.remove();
    host = null;
  });

  function mount(
    sent: Sent[],
    answer: (a: UIAction, v?: Record<string, string>) => UIActionResult | null | Promise<UIActionResult | null> = () => ({}),
    view: UIView = SHOWCASE["code-review-v5"],
  ) {
    host = document.createElement("div");
    document.body.append(host);
    const r = createRoot(host);
    root = r;
    const act = (a: UIAction, v?: Record<string, string>) => void sent.push([a.id, { ...v, ...a.values }]);
    const fetch = async (a: UIAction, v?: Record<string, string>) => {
      sent.push([a.id, v]);
      return answer(a, v);
    };
    flush(() =>
      r.render(
        <ReviewProvider view={view} page="p" fetch={fetch}>
          <ReviewKeys onHelp={() => {}} />
          <ReviewToolbar view={view} onHelp={() => {}} />
          <ViewSections view={view} {...INERT} onAct={act} />
          <ReviewBar view={view} act={act} busy="" />
        </ReviewProvider>,
      ),
    );
    return host;
  }

  const click = (el: Element | null | undefined) => {
    if (!el) throw new Error("not found");
    flush(() => (el as HTMLElement).click());
  };

  const mouse = (el: Element | null | undefined, kind: "mousedown" | "mouseup") => {
    if (!el) throw new Error("not found");
    flush(() => el.dispatchEvent(new MouseEvent(kind, { bubbles: true, button: 0 })));
  };

  const button = (root: Element, text: RegExp) => [...root.querySelectorAll("button")].find((b) => text.test(b.textContent ?? ""));

  const diff = (root: Element, path: string) => root.querySelector(`[data-diff-path="${path}"]`)!;

  const num = (root: Element, path: string, side: string, n: number) => diff(root, path).querySelector(`[data-ln="${side}"][data-n="${n}"]`);

  const pressKey = (key: string, target: EventTarget = document) =>
    flush(() => target.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true })));

  const review = (...items: UIItem[]): UIView => ({ sections: [{ items }] });

  const type = (el: HTMLTextAreaElement, text: string) =>
    flush(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, text);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });

  // the code views and the extension page are their own chunks (lib/lazy-page.ts, #1794): in before anything is drawn
  beforeAll(() => loadPages(), 60_000);

  describe("code review (UI version 5)", () => {
    it("comments on a range dragged over, as a draft once a review is under way", () => {
      const sent: Sent[] = [];
      const root = mount(sent);
      mouse(num(root, "src/upload/client.go", "new", 23), "mousedown");
      flush(() => num(root, "src/upload/client.go", "new", 23)!.dispatchEvent(new MouseEvent("mouseout", { bubbles: true, relatedTarget: num(root, "src/upload/client.go", "new", 25) })));
      flush(() => document.dispatchEvent(new MouseEvent("mouseup")));
      type(diff(root, "src/upload/client.go").querySelector("textarea")!, "why three?");
      // two drafts already: adding to the review comes first
      click(button(diff(root, "src/upload/client.go"), /^(加入评审|Add to review)$/));
      expect(sent.at(-1)).toEqual(["draft_comment", { path: "src/upload/client.go", side: "new", line: "25", start_line: "23", body: "why three?" }]);
    });

    it("highlights the changed words and starts a suggestion with the selected line", () => {
      const root = mount([]);
      const marked = [...diff(root, "src/upload/client.go").querySelectorAll(".bg-diff-add-word, .bg-diff-del-word")].map((e) => e.textContent);
      expect(marked.join("")).toContain("fmt.Errorf");
      expect(marked).not.toContain("return");
      click(num(root, "src/upload/client.go", "new", 21));
      click(button(diff(root, "src/upload/client.go"), /^(建议修改|Suggest a change)$/));
      expect(diff(root, "src/upload/client.go").querySelector("textarea")!.value).toBe("```suggestion\n\tif err != nil {\n```\n");
    });

    it("asks for hidden lines as lines and shows them without a new page", async () => {
      const sent: Sent[] = [];
      const lines = Array.from({ length: 80 }, (_, i) => `line ${i + 1}`);
      const root = mount(sent, (a, v) => (a.id === "context" ? { lines: { path: v!.path, side: "new", start: 1, lines, total: 80 } } : {}));
      const d = diff(root, "src/upload/client.go");
      const bar = d.querySelector('[aria-label="展开全部"], [aria-label="Show all"]');
      await flush(async () => (bar as HTMLElement).click());
      expect(sent.at(-1)).toEqual(["context", { path: "src/upload/client.go", side: "new", from: "1", to: "19" }]);
      expect(d.textContent).toContain("line 19");
      expect(d.textContent).not.toContain("line 20 "); // a hunk's own line
    });

    function mountViewedFile() {
      const sent: Sent[] = [];
      const answers: ((r: UIActionResult | null) => void)[] = [];
      const root = mount(sent, (a) => (a.id === "mark_viewed" ? new Promise<UIActionResult | null>((done) => answers.push(done)) : {}));
      const d = diff(root, "src/upload/client.go");
      const toggle = () => click(d.querySelector('[role="checkbox"]'));
      const mark = () => d.querySelector('[role="checkbox"]')!.getAttribute("aria-checked");
      return { root, d, toggle, mark, answers, sent };
    }

    it("folds a viewed file, rolls back a rejected change and keeps an accepted retry", async () => {
      const { root, d, toggle, mark, answers, sent } = mountViewedFile();
      expect(d.querySelector('[role="checkbox"] > span')!.classList.contains("border-line-strong")).toBe(true);
      toggle();
      expect(sent).toEqual([["mark_viewed", { path: "src/upload/client.go", viewed: "true" }]]);
      expect(mark()).toBe("true");
      await flush(async () => answers[0](null));
      expect(mark()).toBe("false");
      expect(root.textContent).toContain("已查看 1 / 5");

      toggle();
      await flush(async () => answers[1]({}));
      expect(sent.at(-1)).toEqual(["mark_viewed", { path: "src/upload/client.go", viewed: "true" }]);
      expect(mark()).toBe("true");
      const viewedMark = d.querySelector('[role="checkbox"] > span')!;
      expect(viewedMark.classList.contains("bg-green-tint")).toBe(true);
      expect(viewedMark.classList.contains("text-green")).toBe(true);
      const treeMark = root.querySelector('[role="tree"] button[title="src/upload/client.go"] > span[aria-label]')!;
      expect(treeMark.classList.contains("bg-green-tint")).toBe(true);
      expect(treeMark.classList.contains("text-green")).toBe(true);
      expect(d.querySelector(".code-hl")).toBeNull();
      expect(root.textContent).toContain("已查看 2 / 5");
    });

    it("takes a viewed mark back only when the latest change of it is rejected", async () => {
      const { toggle, mark, answers } = mountViewedFile();
      for (let i = 0; i < 3; i++) toggle(); // viewed, not viewed, viewed again
      expect(answers).toHaveLength(3);
      await flush(async () => answers[1]({}));
      await flush(async () => answers[0](null)); // an older change rejected: the newer one stands
      expect(mark()).toBe("true");
      await flush(async () => answers[2](null)); // the latest rejected: back to the mark before it
      expect(mark()).toBe("false");
    });

    it("folds generated files and does not load them until asked", () => {
      const sent: Sent[] = [];
      const root = mount(sent);
      const d = diff(root, "go.sum");
      expect(d.textContent).toContain("生成的文件");
      expect(sent.some(([id, v]) => id === "load_diff" && v?.path === "go.sum")).toBe(false);
    });

    it("resolves a thread and shows the draft suggestion when reopening a viewed file", () => {
      const sent: Sent[] = [];
      const root = mount(sent);
      click(button(diff(root, "src/upload/client.go"), /^(解决|Resolve)$/));
      expect(sent.at(-1)).toEqual(["resolve", { thread: "t3", resolved: "true" }]);
      const retry = diff(root, "src/upload/retry.go");
      click(retry.querySelector("button[aria-expanded]"));
      expect(retry.textContent).toContain("建议的修改");
      expect(retry.textContent).toContain("and returns f's last error");
      expect(retry.querySelector("[data-thread=t2]")!.textContent).toContain("草稿");
      expect(retry.querySelector("[data-thread=t2]")!.hasAttribute("data-unresolved")).toBe(false);
    });

    it("sends the pending review with its summary", () => {
      const sent: Sent[] = [];
      const root = mount(sent);
      expect(root.textContent).toContain("评审草稿 · 2 条");
      click(button(root, /^(完成评审|Finish review)$/));
      type([...root.querySelectorAll("textarea")].at(-1)!, "LGTM");
      click(button(root, /^批准$/));
      expect(sent.at(-1)).toEqual(["submit_review", { body: "LGTM", event: "approve" }]);
    });

    it("folds a 401-line diff until opened and keeps the last line selectable", () => {
      const sent: Sent[] = [];
      const path = "large.txt";
      const lines = Array.from({ length: 401 }, (_, i) => `+Added line ${i + 1}`);
      const root = mount(sent, undefined, review({
        type: "diff", path, status: "added", additions: lines.length,
        hunks: [{ old_start: 0, new_start: 1, lines }], comment: { id: "add_comment" },
      }));
      const file = diff(root, path);
      const toggle = file.querySelector("button[aria-expanded]")!;
      expect(toggle.getAttribute("aria-expanded")).toBe("false");
      expect(file.querySelectorAll("[data-ln]")).toHaveLength(0);
      pressKey("x");
      expect(toggle.getAttribute("aria-expanded")).toBe("true");
      expect(file.querySelectorAll('[data-ln="new"]')).toHaveLength(401);
      click(num(root, path, "new", 401));
      type(file.querySelector("textarea")!, "Last line");
      click(button(file, new RegExp(`^${t("extensions-codeviews.comment")}$`)));
      expect(sent).toEqual([["add_comment", { path, side: "new", line: "401", body: "Last line" }]]);
      pressKey("x");
      expect(toggle.getAttribute("aria-expanded")).toBe("false");
      expect(file.querySelectorAll("[data-ln]")).toHaveLength(0);
    });

    it("moves a context thread to its revealed line and leaves an outdated thread elsewhere", async () => {
      const path = "context.txt";
      const sent: Sent[] = [];
      const root = mount(sent, () => ({ lines: { path, side: "new", start: 1, lines: ["Context one", "Context two"], total: 4 } }), review({
        type: "diff", path, status: "modified", context: { id: "context" }, comment: { id: "add_comment" },
        hunks: [{ old_start: 4, new_start: 3, lines: ["-before", "+after"] }],
        threads: [
          { id: "current", side: "old", line: 3, comments: [{ author: "Reviewer", body: "Current thread" }] },
          { id: "outdated", side: "new", line: 2, outdated: true, comments: [{ author: "Reviewer", body: "Outdated thread" }] },
        ],
      }));
      const file = diff(root, path);
      const current = () => file.querySelector('[data-thread="current"]');
      const outdated = () => file.querySelector('[data-thread="outdated"]');
      expect(current()?.parentElement).toBe(outdated()?.parentElement);
      await flush(async () => file.querySelector<HTMLButtonElement>(`[aria-label="${t("extensions-review.expand_all")}"]`)!.click());
      expect(sent).toEqual([["context", { path, side: "new", from: "1", to: "2" }]]);
      expect(num(root, path, "new", 2)?.parentElement?.nextElementSibling?.contains(current())).toBe(true);
      expect(num(root, path, "new", 2)?.parentElement?.nextElementSibling?.contains(outdated())).toBe(false);
      expect(outdated()?.parentElement?.textContent).toContain(t("extensions-codeviews.elsewhere"));
    });

    it("switches layout by keyboard, composes on the old side, and leaves keys alone while typing", () => {
      const sent: Sent[] = [];
      const path = "keyboard.txt";
      const root = mount(sent, undefined, review({
        type: "diff", path, comment: { id: "add_comment" },
        hunks: [{ old_start: 1, new_start: 1, lines: ["-old", "+new", " same"] }],
      }));
      const file = diff(root, path);
      expect(file.querySelector('[role="radio"][aria-checked="true"]')?.textContent).toBe(t("extensions-codeviews.unified"));
      pressKey("s");
      expect(file.querySelector('[role="radio"][aria-checked="true"]')?.textContent).toBe(t("extensions-codeviews.split"));
      expect(num(root, path, "old", 1)?.closest("[data-change]")?.contains(num(root, path, "new", 1))).toBe(true);
      expect(num(root, path, "old", 2)).toBeNull();
      pressKey("c");
      const input = file.querySelector("textarea")!;
      expect(document.activeElement).toBe(input);
      pressKey("x", input);
      expect(input.isConnected).toBe(true);
      type(input, "Old side");
      click(button(file, new RegExp(`^${t("extensions-codeviews.comment")}$`)));
      expect(sent).toEqual([["add_comment", { path, side: "old", line: "1", body: "Old side" }]]);
    });

    it.each(["shift-click", "touch tap"])("extends a selection backwards with a %s", (gesture) => {
      media.coarse = gesture === "touch tap";
      const sent: Sent[] = [];
      const path = "selection.txt";
      const root = mount(sent, undefined, review({
        type: "diff", path, comment: { id: "add_comment" },
        hunks: [{ old_start: 1, new_start: 1, lines: ["+first", "+second", "+third"] }],
      }));
      const file = diff(root, path);
      click(num(root, path, "new", 3));
      flush(() => num(root, path, "new", 1)!.dispatchEvent(new MouseEvent("click", { bubbles: true, shiftKey: !media.coarse })));
      type(file.querySelector("textarea")!, "Full range");
      click(button(file, new RegExp(`^${t("extensions-codeviews.comment")}$`)));
      expect(sent).toEqual([["add_comment", { path, side: "new", line: "3", start_line: "1", body: "Full range" }]]);
    });

    it("sends the legacy expand action for the leading and trailing gaps", () => {
      const sent: Sent[] = [];
      const path = "legacy.txt";
      const root = mount(sent, undefined, review({
        type: "diff", path, expand: { id: "expand" },
        hunks: [{ old_start: 30, new_start: 30, lines: [" unchanged"] }],
      }));
      const file = diff(root, path);
      click(file.querySelector(`[aria-label="${t("extensions-codeviews.expand_up")}"]`));
      click(file.querySelector(`[aria-label="${t("extensions-codeviews.expand_down")}"]`));
      expect(sent).toEqual([
        ["expand", { path, hunk: "0", direction: "up" }],
        ["expand", { path, hunk: "0", direction: "down" }],
      ]);
    });

    it("hides a whitespace-only diff and restores the same line on the next toggle", () => {
      const path = "whitespace.txt";
      const root = mount([], undefined, review({
        type: "diff", path, comment: { id: "add_comment" },
        hunks: [{ old_start: 7, new_start: 7, lines: ["-  padded", "+    padded"] }],
      }));
      const file = diff(root, path);
      click(button(root, /忽略空白|Ignore whitespace/));
      expect(localStorage.getItem("persona.diff.whitespace")).toBe("1");
      expect(file.textContent).toContain(t("extensions-review.whitespace_only"));
      expect(num(root, path, "new", 7)).toBeNull();
      pressKey("w");
      expect(num(root, path, "new", 7)).toBeTruthy();
      expect(file.textContent).not.toContain(t("extensions-review.whitespace_only"));
      pressKey("w");
      expect(num(root, path, "new", 7)).toBeNull();
      expect(file.textContent).toContain(t("extensions-review.whitespace_only"));
    });

    // A phone's finger gets 44 px on every control of a diff, and the keyboard's ring is drawn inside the
    // line numbers, which stand flush with the edge that scrolls them.
    it("gives a diff's small controls a touch target and rings its line numbers inward", () => {
      const root = mount([]);
      const d = diff(root, "src/upload/client.go");
      for (const control of [d.querySelector("[aria-expanded]")!, d.querySelector('[role="checkbox"]')!, root.querySelector('[role="switch"]')!, button(root, /未解决|unresolved/)!])
        expect(control.classList).toContain("touch-hit");
      // the header is as high as that area, or the card clips it and it spills onto the lines below
      expect(d.querySelector("[aria-expanded]")!.parentElement!.classList).toContain("pointer-coarse:h-11");
      const line = num(root, "src/upload/client.go", "new", 23)!;
      expect(line.classList).toContain("focus-ring-inset");
      expect(line.classList).toContain("focus-visible:z-10");
      // the gap's buttons stand 4 px apart: on touch each is a box of its own, not a square over the next one
      const gap = d.querySelector(`[aria-label="${t("extensions-review.expand_all")}"]`)!;
      expect(gap.classList).toContain("pointer-coarse:size-11");
      expect(gap.classList).toContain("pointer-coarse:focus-ring-inset");
      expect(gap.closest(".h-8")!.classList).toContain("pointer-coarse:h-11");
    });

    it("draws the review bar flat and opaque, its file arrows reachable by touch", () => {
      media.narrow = true;
      const root = mount([]);
      const prev = root.querySelector(`[aria-label="${t("extensions-review.prev_file")}"]`)!;
      const next = root.querySelector(`[aria-label="${t("extensions-review.next_file")}"]`)!;
      expect(prev.classList).toContain("touch-hit");
      expect(next.classList).toContain("touch-hit");
      const card = prev.closest(".rounded-card")!;
      expect(card.classList).toContain("bg-surface");
      expect(card.classList).toContain("shadow-overlay");
      expect(card.className).not.toMatch(/backdrop-blur|shadow-raised|bg-surface\//);
    });

    it("makes a folded diff's button 44 px high on touch", () => {
      const root = mount([], undefined, review({ type: "diff", path: "go.sum", generated: true, hunks: [{ old_start: 1, new_start: 1, lines: ["+a"] }] }));
      const show = button(diff(root, "go.sum"), new RegExp(t("extensions-review.show_diff")))!;
      expect(show.classList).toContain("pointer-coarse:min-h-11");
    });

    it("gives the old expand buttons a box of their own on touch", () => {
      const root = mount([], undefined, review({
        type: "diff", path: "legacy.txt", expand: { id: "expand" },
        hunks: [{ old_start: 30, new_start: 30, lines: [" unchanged"] }],
      }));
      const up = diff(root, "legacy.txt").querySelector(`[aria-label="${t("extensions-codeviews.expand_up")}"]`)!;
      expect(up.classList).toContain("pointer-coarse:size-11");
      expect(up.classList).toContain("pointer-coarse:focus-ring-inset");
      expect(up.closest(".h-8")!.classList).toContain("pointer-coarse:h-11");
    });
  });
});

// A page of diffs scrolls from script: the keys n / p,
// j / k and ] / [ and the toolbar's open-threads button scroll smoothly, and go straight there when the system asks for
// less motion.
describe("scroll", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = scrollStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  // one file with an open thread, so the toolbar has its button
  const VIEW = readView({
    sections: [{ items: [{ type: "diff", path: "a.go", threads: [{ id: "t1", side: "new", line: 3, comments: [{ author: "sam", body: "why?" }] }] }] }],
  });

  let host: HTMLDivElement;

  let root: Root;

  let scrolled: [Element, unknown][] = [];

  const own = Object.getOwnPropertyDescriptor(Element.prototype, "scrollIntoView");

  beforeEach(() => {
    scrolled = [];
    Element.prototype.scrollIntoView = function (this: Element, o?: unknown) {
      scrolled.push([this, o]);
    };
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    act(() =>
      root.render(
        <ReviewProvider view={VIEW} page="p" fetch={async () => null}>
          <ReviewToolbar view={VIEW} onHelp={() => {}} />
          <ReviewKeys onHelp={() => {}} />
        </ReviewProvider>,
      ),
    );
  });

  afterEach(() => {
    act(() => root.unmount());
    document.body.innerHTML = "";
    mediaScroll.reduce = false;
    if (own) Object.defineProperty(Element.prototype, "scrollIntoView", own);
    else delete (Element.prototype as Partial<Element>).scrollIntoView;
  });

  /** An element of the page whose top is `top` px down the screen (jsdom lays nothing out). */
  function at(attr: string, top: number): Element {
    const el = document.createElement("div");
    el.setAttribute(attr, "x");
    el.getBoundingClientRect = () => new DOMRect(0, top, 0, 20);
    document.body.append(el);
    return el;
  }

  const press = (key: string) => act(() => void document.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true })));

  const openThreads = () => document.querySelector<HTMLButtonElement>(`button[title="${t("extensions-review.next_open")}"]`)!;

  it.each([
    ["n", "p", "data-diff-path", "start"],
    ["j", "k", "data-change", "center"],
    ["]", "[", "data-unresolved", "center"],
  ] as const)("%s and %s navigate the same targets and respect a change in motion preference", (next, previous, attr, block) => {
    const first = at(attr, 0);
    const second = at(attr, 400);
    press(next);
    expect(scrolled).toEqual([[second, { behavior: "smooth", block }]]);

    mediaScroll.reduce = true;
    press(previous);
    expect(scrolled).toEqual([
      [second, { behavior: "smooth", block }],
      [first, { behavior: "auto", block }],
    ]);
  });

  it("advances one open thread per click and wraps when none remain below the header", () => {
    const first = at("data-unresolved", 0);
    const next = at("data-unresolved", 400);
    act(() => openThreads().click());
    expect(scrolled).toEqual([[next, { behavior: "smooth", block: "center" }]]);

    // After scrolling, both threads are above the sticky header.
    next.getBoundingClientRect = () => new DOMRect(0, 40, 0, 20);
    mediaScroll.reduce = true;
    act(() => openThreads().click());
    expect(scrolled).toEqual([
      [next, { behavior: "smooth", block: "center" }],
      [first, { behavior: "auto", block: "center" }],
    ]);
  });
});
