// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ExtensionUI } from "./ExtensionView";
import { t } from "../../i18n";
import { ApiError } from "../../lib/api";
import { isolateBlock } from "../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
type Asked = { kind: "draw" | "act"; action?: string; values?: Record<string, string>; manager?: string; answer: (r: unknown) => void };
const hub = vi.hoisted(() => ({ asked: [] as Asked[], listeners: new Map<string, Set<(m: Record<string, unknown>) => void>>(), toasts: [] as [string, string][] }));
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.IS_REACT_ACT_ENVIRONMENT = true;
  g.matchMedia = (q: string) => ({ matches: q.includes("min-width"), addEventListener() {}, removeEventListener() {} });
});
type AskedRace = { kind: "draw" | "press"; ui: string; action?: string; state?: string; values?: Record<string, string>; answer: (view: unknown) => void };
const hubRace = vi.hoisted(() => ({ asked: [] as AskedRace[], listeners: new Map<string, Set<(m: Record<string, unknown>) => void>>() }));
type AskedReply = { kind: "draw" | "act"; action?: string; values?: Record<string, string>; answer: (r: unknown) => void };
const hubReply = vi.hoisted(() => ({ asked: [] as AskedReply[], toasts: [] as [string, string][] }));
vi.mock("../../lib/extension-ui", async (importOriginal) => swapped.mock("../../lib/extension-ui", await importOriginal<object>(), ["renderUI","actUI"]));
vi.mock("../../lib/store", async (importOriginal) => swapped.mock("../../lib/store", await importOriginal<object>(), ["onHubEvent"]));
vi.mock("../../ui/atoms", async (importOriginal) => swapped.mock("../../ui/atoms", await importOriginal<object>(), ["toast"]));

// UI version 6's controls on an extension's page: a change shows at once, one request per
// control is on its way at a time (a change meanwhile goes after it, the latest only), the extension's answer says
// what the control is now, a failure puts back the value it last drew, and a redraw meanwhile keeps the user's value.
// The hub is faked: every draw and action waits until the test answers it.
describe("controls", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/extension-ui", await (async (original) => {
      const real = await original<typeof import("../../lib/extension-ui")>();
      return {
        ...real,
        renderUI: () => new Promise((resolve) => hub.asked.push({ kind: "draw", answer: (v) => resolve(real.readView(v)) })),
        actUI: (_e: string, _u: string, action: string, opts: { values?: Record<string, string>; manager?: string } = {}) =>
          new Promise((resolve, reject) =>
            hub.asked.push({
              kind: "act",
              action,
              values: opts.values,
              manager: opts.manager,
              answer: (r) => {
                if (r instanceof Error) return reject(r);
                const o = (r ?? {}) as { view?: unknown; items?: unknown[] };
                resolve({ ...o, view: o.view ? real.readView(o.view) : undefined, items: o.items ? real.readView({ sections: [{ items: o.items }] }).sections[0].items : undefined });
              },
            }),
          ),
      };
    })(<T,>() => vi.importActual<T>("../../lib/extension-ui")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (original) => ({
      ...(await original<typeof import("../../lib/store")>()),
      onHubEvent: (type: string, l: (m: Record<string, unknown>) => void) => {
        if (!hub.listeners.has(type)) hub.listeners.set(type, new Set());
        hub.listeners.get(type)!.add(l);
        return () => void hub.listeners.get(type)?.delete(l);
      },
    }))(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  beforeAll(async () => {
    swapped.current.set("../../ui/atoms", await (async (original) => ({ ...(await original<typeof import("../../ui/atoms")>()), toast: (text: string, kind: string) => hub.toasts.push([kind, text]) }))(<T,>() => vi.importActual<T>("../../ui/atoms")));
  });

  const lamp = (on: boolean, confirm?: string) => ({
    type: "row",
    key: "lamp",
    title: "主灯",
    control: { kind: "switch", name: "lamp", on, action: { id: "toggle", values: { entity: "light.main" }, ...(confirm ? { confirm } : {}) } },
  });

  const page = (on: boolean, confirm?: string) => ({ sections: [{ items: [lamp(on, confirm)] }] });

  let host: HTMLDivElement;

  let root: Root;

  const answer = async (a: Asked | undefined, r: unknown) => {
    expect(a).toBeTruthy();
    await act(async () => a!.answer(r));
  };

  const sw = () => host.querySelector<HTMLButtonElement>('[role="switch"]')!;

  const flip = async () => {
    await act(async () => sw().click());
  };

  const acts = () => hub.asked.filter((a) => a.kind === "act");

  beforeEach(() => {
    hub.asked.length = 0;
    hub.toasts.length = 0;
    hub.listeners.clear();
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    document.body.innerHTML = "";
  });

  const open = async (view: unknown, manager?: string) => {
    await act(async () => root.render(<ExtensionUI extension="demo" ui="home" history={false} manager={manager} />));
    await answer(hub.asked.find((a) => a.kind === "draw"), view);
  };

  describe("UI 6：行内控件", () => {
    it("shows the change at once and sends the new value with the action's own", async () => {
      await open(page(false));
      expect(sw().getAttribute("aria-checked")).toBe("false");
      await flip();
      expect(sw().getAttribute("aria-checked")).toBe("true");
      expect(acts()).toHaveLength(1);
      expect(acts()[0].manager).toBeUndefined();
      expect(acts()[0]).toMatchObject({ action: "toggle", values: { entity: "light.main", lamp: "true" } });
      // the extension answers with the row as it is now: that is shown
      await answer(acts()[0], { items: [lamp(true)] });
      expect(sw().getAttribute("aria-checked")).toBe("true");
    });

    it("routes the action to the page's manager and rolls back with an error on failure", async () => {
      await open(page(false), "m-3");
      await flip();
      expect(acts()[0]).toMatchObject({ action: "toggle", manager: "m-3" });
      expect(sw().getAttribute("aria-checked")).toBe("true");
      await answer(acts()[0], new Error("没有响应"));
      expect(sw().getAttribute("aria-checked")).toBe("false");
      expect(hub.toasts.some(([kind]) => kind === "error")).toBe(true);
    });

    it("has one request on its way per control: a change meanwhile goes after it, the latest only", async () => {
      await open(page(false));
      await flip(); // on
      await flip(); // off
      await flip(); // on again
      expect(acts()).toHaveLength(1);
      expect(sw().getAttribute("aria-checked")).toBe("true");
      await answer(acts()[0], {});
      // the first answered (empty: the page is drawn again) and the latest change goes now
      expect(acts()).toHaveLength(2);
      expect(acts()[1].values).toMatchObject({ lamp: "true" });
      expect(sw().getAttribute("aria-checked")).toBe("true");
    });

    it("keeps the user's value through a redraw that comes meanwhile", async () => {
      await open(page(false));
      await flip();
      await act(async () => hub.listeners.get("extension_ui")?.forEach((l) => l({ type: "extension_ui", extension: "demo", invalidate: true })));
      const redraw = hub.asked.filter((a) => a.kind === "draw")[1];
      await answer(redraw, page(false)); // drawn before the extension saw the change
      expect(sw().getAttribute("aria-checked")).toBe("true");
      await answer(acts()[0], { items: [lamp(true)] });
      expect(sw().getAttribute("aria-checked")).toBe("true");
    });

    it("an empty answer draws the page again, and the user's value shows until it does", async () => {
      await open(page(false));
      await flip();
      await answer(acts()[0], {});
      expect(sw().getAttribute("aria-checked")).toBe("true");
      const redraw = hub.asked.filter((a) => a.kind === "draw")[1];
      await answer(redraw, page(true));
      expect(sw().getAttribute("aria-checked")).toBe("true");
    });

    it("asks first when the action says so; cancelled, nothing is sent or changed", async () => {
      await open(page(false, "打开主灯？"));
      await flip();
      expect(acts()).toHaveLength(0);
      expect(document.body.textContent).toContain("打开主灯？");
      const cancel = [...document.querySelectorAll("button")].find((b) => b.textContent === "取消");
      await act(async () => cancel!.click());
      expect(acts()).toHaveLength(0);
      expect(sw().getAttribute("aria-checked")).toBe("false");
    });
  });
});

// An extension view's answers come back in any order: a redraw (extension_ui {invalidate}, refresh_after) that left
// before a press, a page pushed or a search typed again is older than what they answered, and does not put its view
// back over theirs. The hub is faked: every draw and press waits until the test answers it.
describe("race", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/extension-ui", await (async (original) => {
      const real = await original<typeof import("../../lib/extension-ui")>();
      return {
        ...real,
        renderUI: (_ext: string, ui: string, _ctx: unknown, state?: string) =>
          new Promise((resolve, reject) => hubRace.asked.push({
            kind: "draw", ui, state,
            answer: (v) => v instanceof Error ? reject(v) : resolve(real.readView(v)),
          })),
        actUI: (_ext: string, ui: string, action: string, opts: { state?: string; values?: Record<string, string> } = {}) =>
          new Promise((resolve, reject) => hubRace.asked.push({
            kind: "press", ui, action, state: opts.state, values: opts.values,
            answer: (v) => (v instanceof Error ? reject(v) : resolve({ view: real.readView(v) })),
          })),
      };
    })(<T,>() => vi.importActual<T>("../../lib/extension-ui")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (original) => ({
      ...(await original<typeof import("../../lib/store")>()),
      onHubEvent: (type: string, l: (m: Record<string, unknown>) => void) => {
        if (!hubRace.listeners.has(type)) hubRace.listeners.set(type, new Set());
        hubRace.listeners.get(type)!.add(l);
        return () => void hubRace.listeners.get(type)?.delete(l);
      },
    }))(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  beforeAll(async () => {
    swapped.current.set("../../ui/atoms", await (async (original) => ({ ...(await original<typeof import("../../ui/atoms")>()), toast: vi.fn() }))(<T,>() => vi.importActual<T>("../../ui/atoms")));
  });

  /** A page saying `word`, with a row that pushes page b, a button `go`, and a search box. */
  const page = (word: string, state = word) => ({
    state,
    search: { action: { id: "search" }, value: "" },
    sections: [{
      items: [
        { type: "text", text: `正文 ${word}` },
        { type: "row", title: "打开 b", action: { id: "open", push: { state: "b" } } },
        { type: "button", title: "执行", action: { id: "go" } },
      ],
    }],
  });

  const SEARCH_DEBOUNCE_MS = 300;

  let host: HTMLDivElement;

  let root: Root;

  const draw = (ui: string) => act(async () => root.render(<ExtensionUI extension="demo" ui={ui} title="Demo" history={false} />));

  const unsupported = () => new ApiError(404, "unsupported", { code: "unsupported" });

  const nothingHere = () => [...host.querySelectorAll("p")].some((p) => p.textContent === t("settings-extensionview.nothing_here"));

  const answer = async (a: AskedRace | undefined, view: unknown) => {
    expect(a).toBeTruthy();
    await act(async () => a!.answer(view));
  };

  /** The texts of the view on screen (the body lines). */
  const shown = () => {
    const out: string[] = [];
    const walk = document.createTreeWalker(host, NodeFilter.SHOW_TEXT);
    for (let n = walk.nextNode(); n; n = walk.nextNode()) if (/^正文 /.test(n.textContent ?? "")) out.push(n.textContent!);
    return out;
  };

  const invalidate = async () => {
    await act(async () => hubRace.listeners.get("extension_ui")?.forEach((l) => l({ type: "extension_ui", extension: "demo", invalidate: true })));
  };

  /** Types `v` into the search box and lets its debounce (ExtensionView: asked 300 ms after the last key) run out. */
  const type = async (v: string) => {
    const box = host.querySelector("input")!;
    await act(async () => {
      const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      set.call(box, v);
      box.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => { await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS); });
  };

  const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.includes(text));

  beforeEach(() => {
    hubRace.asked = [];
    hubRace.listeners.clear();
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "visible" });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    Reflect.deleteProperty(document, "visibilityState");
    vi.useRealTimers();
  });

  describe("ExtensionUI answers out of order", () => {
    beforeEach(async () => {
      await draw("main");
      await answer(hubRace.asked.shift(), page("a"));
      expect(shown()).toEqual(["正文 a"]);
    });

    it("a redraw that left before a press does not put the old view back over the press's", async () => {
      await invalidate();
      const redraw = hubRace.asked.shift();
      expect(redraw?.kind).toBe("draw");
      await act(async () => button("执行")!.click());
      const press = hubRace.asked.shift();
      expect(press?.action).toBe("go");
      await answer(press, page("pressed", "a2"));
      expect(shown()).toEqual(["正文 pressed"]);
      await answer(redraw, page("a")); // the redraw's answer comes last
      expect(shown()).toEqual(["正文 pressed"]);
      // what is sent next is the newest view's state
      await act(async () => button("执行")!.click());
      expect(hubRace.asked.shift()?.state).toBe("a2");
    });

    it("a redraw of the page below does not draw it over a page pushed meanwhile", async () => {
      await invalidate();
      const redraw = hubRace.asked.shift();
      expect(redraw?.state).toBe("a");
      await act(async () => button("打开 b")!.click());
      const drawB = hubRace.asked.shift();
      expect(drawB?.state).toBe("b");
      await answer(drawB, page("b"));
      expect(shown()).toEqual(["正文 b"]);
      await answer(redraw, page("a"));
      expect(shown()).toEqual(["正文 b"]);
    });

    it("keeps the latest search results through stale success and unsupported responses", async () => {
      vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
      await type("x");
      const first = hubRace.asked.shift();
      expect(first?.values?.q).toBe("x");
      await type("xy");
      const second = hubRace.asked.shift();
      expect(second?.values?.q).toBe("xy");
      await type("xyz");
      const last = hubRace.asked.shift();
      expect(last?.values?.q).toBe("xyz");

      await answer(last, { ...page("xyz"), search: { action: { id: "search" }, value: "xyz" } });
      expect(shown()).toEqual(["正文 xyz"]);
      await answer(second, { ...page("xy"), search: { action: { id: "search" }, value: "xy" } });
      expect(shown()).toEqual(["正文 xyz"]);
      await answer(first, unsupported());
      expect(shown()).toEqual(["正文 xyz"]);
      expect(nothingHere()).toBe(false);
    });
  });

  describe("ExtensionUI unsupported answer", () => {
    it("keeps Back on an unsupported pushed page and redraws the page below", async () => {
      await draw("main");
      await answer(hubRace.asked.shift(), page("a"));
      expect(shown()).toEqual(["正文 a"]);
      await act(async () => button("打开 b")!.click());
      const pushed = hubRace.asked.shift();
      expect(pushed).toMatchObject({ kind: "draw", state: "b" });
      await answer(pushed, unsupported());
      expect(nothingHere()).toBe(true);
      const back = button("Demo");
      expect(back).toBeTruthy();
      await act(async () => back!.click());
      const below = hubRace.asked.shift();
      expect(below).toMatchObject({ kind: "draw", ui: "main" });
      await answer(below, page("a"));
      expect(nothingHere()).toBe(false);
      expect(shown()).toEqual(["正文 a"]);
    });

    it("clears the unsupported message when another root page opens in place", async () => {
      await draw("main");
      await answer(hubRace.asked.shift(), unsupported());
      expect(nothingHere()).toBe(true);
      expect(button("Demo")).toBeUndefined();
      await draw("other");
      const other = hubRace.asked.shift();
      expect(other).toMatchObject({ kind: "draw", ui: "other" });
      await answer(other, page("c"));
      expect(nothingHere()).toBe(false);
      expect(shown()).toEqual(["正文 c"]);
    });
  });
});

// What is typed into an extension page's code view boxes (a discussion's reply, a diff thread's reply, a comment on lines,
// the pending review's summary) stays until the extension has taken it: a send that fails or a confirmation cancelled
// leaves the box open with the text, one that succeeds closes it. The hub is faked: every draw and action waits until
// the test answers it.
describe("reply", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/extension-ui", await (async (original) => {
      const real = await original<typeof import("../../lib/extension-ui")>();
      return {
        ...real,
        renderUI: () => new Promise((resolve) => hubReply.asked.push({ kind: "draw", answer: (v) => resolve(real.readView(v)) })),
        actUI: (_e: string, _u: string, action: string, opts: { values?: Record<string, string> } = {}) =>
          new Promise((resolve, reject) =>
            hubReply.asked.push({ kind: "act", action, values: opts.values, answer: (r) => (r instanceof Error ? reject(r) : resolve(r ?? {})) }),
          ),
      };
    })(<T,>() => vi.importActual<T>("../../lib/extension-ui")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/store", await (async (original) => ({ ...(await original<typeof import("../../lib/store")>()), onHubEvent: () => () => {} }))(<T,>() => vi.importActual<T>("../../lib/store")));
  });

  beforeAll(async () => {
    swapped.current.set("../../ui/atoms", await (async (original) => ({ ...(await original<typeof import("../../ui/atoms")>()), toast: (text: string, kind: string) => hubReply.toasts.push([kind, text]) }))(<T,>() => vi.importActual<T>("../../ui/atoms")));
  });

  const discussion = (confirm?: string) => ({ type: "comment_thread", title: "Discussion", comments: [{ author: "Ann", body: "Ship it?" }], reply: { id: "reply", ...(confirm ? { confirm } : {}) } });

  const diff = {
    type: "diff",
    path: "src/a.go",
    hunks: [{ header: "@@ -1,2 +1,2 @@", old_start: 1, new_start: 1, lines: [" package a", "-var x = 1", "+var x = 2"] }],
    threads: [{ id: "t1", side: "new", line: 2, comments: [{ author: "Ann", body: "Why 2?" }], reply: { id: "reply_line" } }],
    comment: { id: "inline_comment" },
  };

  const review = { count: 1, name: "body", buttons: [{ title: "Approve", action: { id: "submit_review" } }] };

  let host: HTMLDivElement;

  let root: Root;

  const answer = async (a: AskedReply | undefined, r: unknown) => {
    expect(a).toBeTruthy();
    await act(async () => a!.answer(r));
  };

  const acts = () => hubReply.asked.filter((a) => a.kind === "act");

  const open = async (view: unknown) => {
    await act(async () => root.render(<ExtensionUI extension="demo" ui="home" history={false} />));
    await answer(hubReply.asked.find((a) => a.kind === "draw"), view);
    await act(async () => vi.dynamicImportSettled());
  };

  const click = async (el: Element | null | undefined) => {
    if (!el) throw new Error("not found");
    await act(async () => (el as HTMLElement).click());
  };

  const button = (within: ParentNode, text: string) => [...within.querySelectorAll("button")].filter((b) => b.textContent?.trim() === text).at(-1);

  const type = async (el: HTMLTextAreaElement | null | undefined, text: string) => {
    if (!el) throw new Error("no box");
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, text);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  };

  const boxes = (within: ParentNode = host) => [...within.querySelectorAll("textarea")].map((b) => b.value);

  beforeEach(() => {
    hubReply.asked.length = 0;
    hubReply.toasts.length = 0;
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    document.body.innerHTML = "";
  });

  describe("a code view's box keeps what was typed until the extension takes it", () => {
    it("a discussion's reply that fails stays open with its text; sent again and taken, it closes", async () => {
      await open({ sections: [{ items: [discussion()] }] });
      await click(button(host, t("extensions-codeviews.reply")));
      await type(host.querySelector("textarea"), "Looks good");
      await click(button(host, t("extensions-codeviews.comment")));
      expect(acts()).toHaveLength(1);
      expect(acts()[0]).toMatchObject({ action: "reply", values: { body: "Looks good" } });
      await answer(acts()[0], new Error("rate limited"));
      expect(hubReply.toasts.some(([kind]) => kind === "error")).toBe(true);
      expect(boxes()).toEqual(["Looks good"]);

      await click(button(host, t("extensions-codeviews.comment")));
      expect(acts()).toHaveLength(2);
      await answer(acts()[1], {});
      expect(boxes()).toEqual([]);
    });

    it("a discussion's reply whose confirmation is cancelled stays open with its text", async () => {
      await open({ sections: [{ items: [discussion("Post this reply?")] }] });
      await click(button(host, t("extensions-codeviews.reply")));
      await type(host.querySelector("textarea"), "Looks good");
      await click(button(host, t("extensions-codeviews.comment")));
      await click(button(document.body, t("common.cancel")));
      expect(acts()).toHaveLength(0);
      expect(boxes()).toEqual(["Looks good"]);
    });

    it("a diff thread's reply that fails stays open with its text", async () => {
      await open({ sections: [{ items: [diff] }] });
      const thread = host.querySelector("[data-thread=t1]")!;
      await click(button(thread, t("extensions-codeviews.reply")));
      await type(thread.querySelector("textarea"), "Because of the limit");
      await click(button(thread, t("extensions-codeviews.comment")));
      expect(acts()[0]).toMatchObject({ action: "reply_line", values: { thread: "t1", body: "Because of the limit" } });
      await answer(acts()[0], new Error("rate limited"));
      expect(boxes(host.querySelector("[data-thread=t1]")!)).toEqual(["Because of the limit"]);
    });

    it("a comment on lines that fails stays open with its text", async () => {
      await open({ sections: [{ items: [diff] }] });
      await click(host.querySelector('[data-diff-path="src/a.go"] [data-ln="new"][data-n="2"]'));
      const d = host.querySelector('[data-diff-path="src/a.go"]')!;
      const box = [...d.querySelectorAll("textarea")].find((b) => !b.closest("[data-thread]"));
      await type(box, "Name it");
      await click(button(d, t("extensions-codeviews.comment")));
      expect(acts()[0]).toMatchObject({ action: "inline_comment", values: { path: "src/a.go", line: "2", body: "Name it" } });
      await answer(acts()[0], new Error("rate limited"));
      expect(boxes(host.querySelector('[data-diff-path="src/a.go"]')!)).toContain("Name it");
    });

    it("the review's summary that fails to send stays open with its text", async () => {
      await open({ review, sections: [{ items: [diff] }] });
      await click(button(host, t("extensions-review.finish")));
      await type([...host.querySelectorAll("textarea")].at(-1), "LGTM");
      await click(button(host, "Approve"));
      expect(acts()[0]).toMatchObject({ action: "submit_review", values: { body: "LGTM" } });
      await answer(acts()[0], new Error("rate limited"));
      expect(boxes()).toContain("LGTM");
    });
  });
});
