// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { FileContent } from "../../lib/file-reader";
import { ReviewPanel } from "./ReviewPanel";
import { type GitReview, type GitReviewFile, pendingReview, setPendingReview } from "../../lib/session-review";
import { t } from "../../i18n";
import { PageBar } from "../../ui/PageHead";
import { isolateBlock } from "../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  (globalThis as { CSS?: unknown }).CSS ??= { escape: (s: string) => s.replace(/["\\]/g, "\\$&") };
});
const fixture = vi.hoisted(() => {
  const pageBytes = 2 * 1024 * 1024;
  const lineBytes = 128;
  const pageLines = pageBytes / lineBytes;
  const firstChange = pageLines + 2;
  const secondChange = pageLines + 6;
  const totalLines = pageLines + 10;
  const sourceLine = (n: number, kind: "ctx" | "old" | "new" = "ctx") => `line-${String(n).padStart(6, "0")}-${kind}`.padEnd(lineBytes - 1, "x") + "\n";
  const lines = Array.from({ length: totalLines }, (_, i) => sourceLine(i + 1, i + 1 === firstChange || i + 1 === secondChange ? "new" : "ctx"));
  return {
    mode: "large" as "large" | "small",
    deferred: false,
    requests: [] as { url: string; resolve: (file: FileContent) => void }[],
    offsets: [] as number[],
    pageBytes,
    pageLines,
    firstChange,
    secondChange,
    totalLines,
    lines,
    pages: [lines.slice(0, pageLines).join(""), lines.slice(pageLines).join("")],
    sourceLine,
  };
});
const loads = vi.hoisted(() => ({
  files: [] as { base: string; paths: string[]; resolve: (review: GitReview) => void }[],
  summaries: [] as { resolve: (review: GitReview) => void }[],
  directFiles: false,
}));
vi.mock("../../lib/use-fs-live", () => ({ useFsLive: () => {} }));
vi.mock("../../lib/session-review", async (importOriginal) => swapped.mock("../../lib/session-review", await importOriginal<object>(), ["loadReview","loadReviewFile"]));
vi.mock("../../lib/api", async (importOriginal) => swapped.mock("../../lib/api", await importOriginal<object>(), ["api"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The file behind a modified diff can be larger than one /file preview. Context past that page keeps its real line
// numbers: reading the whole file follows the byte offsets the server returns, rather than treating the prefix as all.
describe("context pages", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/session-review", await (async (importOriginal) => {
      const real = await importOriginal<typeof import("../../lib/session-review")>();
      return {
        ...real,
        loadReview: () => Promise.resolve({
          root: "/w",
          scope: "uncommitted",
          base: { hash: "a1b2c3d4", short: "a1b2c3d" },
          files: [{
            path: "src/a.txt",
            status: "modified",
            added: fixture.mode === "large" ? 2 : 1,
            deleted: fixture.mode === "large" ? 2 : 1,
            hunks: fixture.mode === "large"
              ? [fixture.firstChange, fixture.secondChange].map((n) => ({ old_start: n, new_start: n, lines: [`-${fixture.sourceLine(n, "old").trimEnd()}`, `+${fixture.sourceLine(n, "new").trimEnd()}`] }))
              : [{ old_start: 2, new_start: 2, lines: ["-two old", "+two new"] }],
          }],
        }),
      };
    })(<T,>() => vi.importActual<T>("../../lib/session-review")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (importOriginal) => {
      const real = await importOriginal<typeof import("../../lib/api")>();
      return {
        ...real,
        api: async (url: string) => {
          const parsed = new URL(url, "http://x");
          const offset = Number(parsed.searchParams.get("offset") ?? 0);
          fixture.offsets.push(offset);
          if (fixture.deferred) return new Promise<FileContent>((resolve) => fixture.requests.push({ url, resolve }));
          const text = fixture.mode === "small" ? "one\ntwo new\nthree\nfour\n" : offset === 0 ? fixture.pages[0] : offset === fixture.pageBytes ? fixture.pages[1] : null;
          if (text === null) throw new Error(`unexpected offset ${offset}`);
          return {
            path: "/w/src/a.txt",
            name: "a.txt",
            size: fixture.mode === "large" ? fixture.totalLines * 128 : text.length,
            mime: "text/plain",
            text,
            truncated: fixture.mode === "large" && offset === 0,
            ...(fixture.mode === "large" && offset === 0 ? { next: fixture.pageBytes } : { next: 0 }),
            ...(parsed.searchParams.get("stream") === "1" ? { revision: "r1" } : {}),
            is_dir: false,
            offset,
          };
        },
      };
    })(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    fixture.mode = "large";
    fixture.deferred = false;
    fixture.requests = [];
    fixture.offsets = [];
    localStorage.clear();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  const draw = () => act(async () => {
    root.render(<ReviewPanel mid="m" sid="s" cwd="/w" />);
    for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0));
  });

  const expand = (button: HTMLButtonElement) => act(async () => {
    button.click();
    for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0));
  });

  const showAll = () => [...host.querySelectorAll<HTMLButtonElement>('button[aria-label="展开全部"]')];

  const visibleNewLines = () => [...host.querySelectorAll<HTMLElement>('[data-ln="new"]')].map((el) => Number(el.dataset.n));

  const answer = (index: number, revision = "r1", text?: string) => act(async () => {
    const request = fixture.requests[index];
    const url = new URL(request.url, "http://x");
    const offset = Number(url.searchParams.get("offset") ?? 0);
    request.resolve({
      path: "/w/src/a.txt",
      name: "a.txt",
      size: fixture.totalLines * 128,
      mime: "text/plain",
      text: text ?? (offset === 0 ? fixture.pages[0] : fixture.pages[1]),
      truncated: offset === 0,
      next: offset === 0 ? fixture.pageBytes : 0,
      ...(url.searchParams.get("stream") === "1" ? { revision } : {}),
      is_dir: false,
      offset,
    });
    for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0));
  });

  describe("review context across file preview pages", () => {
    it("reads every byte offset before rendering later gaps and the trailing context", async () => {
      expect(fixture.pages[0]).toHaveLength(fixture.pageBytes); // ASCII fixture: string length is also its byte length
      expect(fixture.pages[1].length).toBeGreaterThan(0);
      await draw();
      const gaps = showAll();
      expect(gaps).toHaveLength(3);

      await expand(gaps[2]);
      await expand(gaps[1]);

      expect({
        offsets: fixture.offsets,
        visible: visibleNewLines(),
        between: host.textContent?.includes(fixture.lines[fixture.firstChange + 1].trimEnd()),
        trailing: host.textContent?.includes(fixture.lines.at(-1)!.trimEnd()),
      }).toEqual({
        offsets: [0, fixture.pageBytes],
        visible: Array.from({ length: fixture.totalLines - fixture.firstChange + 1 }, (_, i) => fixture.firstChange + i),
        between: true,
        trailing: true,
      });
    });

    it("keeps a complete small file to one read and caches it for another gap", async () => {
      fixture.mode = "small";
      await draw();
      const gaps = showAll();
      expect(gaps).toHaveLength(2);

      await expand(gaps[1]);
      await expand(gaps[0]);

      expect(fixture.offsets).toEqual([0]);
      expect(visibleNewLines()).toEqual([1, 2, 3, 4]);
      expect(host.textContent).toContain("one");
      expect(host.textContent).toContain("four");
    });

    it("requests revisions and rejects a delayed later page from another revision", async () => {
      fixture.deferred = true;
      await draw();
      await expand(showAll()[2]);
      expect(fixture.requests).toHaveLength(1);

      await answer(0, "old");
      expect(fixture.requests).toHaveLength(2);
      await answer(1, "new");

      expect({
        streamed: fixture.requests.every((r) => new URL(r.url, "http://x").searchParams.get("stream") === "1"),
        mixedTailShown: host.textContent?.includes(fixture.lines.at(-1)!.trimEnd()),
      }).toEqual({ streamed: true, mixedTailShown: false });
    });

    it("does not let a final page from before reload populate the new review", async () => {
      fixture.deferred = true;
      await draw();
      await expand(showAll()[2]);
      await answer(0, "old");
      expect(fixture.requests).toHaveLength(2);

      await act(async () => {
        host.querySelector<HTMLButtonElement>('button[aria-label="刷新"]')!.click();
        for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0));
      });
      const staleTail = fixture.pages[1].replace(fixture.lines.at(-1)!, "stale-old-review\n");
      await answer(1, "old", staleTail);

      await expand(showAll()[2]);
      expect(fixture.requests).toHaveLength(3);
      await answer(2, "fresh");
      await answer(3, "fresh");

      expect(fixture.offsets).toEqual([0, fixture.pageBytes, 0, fixture.pageBytes]);
      expect(host.textContent).toContain(fixture.lines.at(-1)!.trimEnd());
      expect(host.textContent).not.toContain("stale-old-review");
    });

    it("shares one whole-file read between gaps opened concurrently", async () => {
      fixture.deferred = true;
      await draw();
      const gaps = showAll();
      await act(async () => {
        gaps[2].click();
        gaps[1].click();
        for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0));
      });

      expect(fixture.offsets).toEqual([0]);
      await answer(0);
      expect(fixture.offsets).toEqual([0, fixture.pageBytes]);
      await answer(1);

      expect(fixture.requests).toHaveLength(2);
      expect(host.textContent).toContain(fixture.lines[fixture.firstChange + 1].trimEnd());
      expect(host.textContent).toContain(fixture.lines.at(-1)!.trimEnd());
    });
  });
});

// A big-file request belongs to the review object that started it, even when the old review's Load diff button is
// clicked while its replacement summary is pending. A late file must not become the new review's diff or comment source.
describe("stale load", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (importOriginal) => {
      const real = await importOriginal<typeof import("../../lib/api")>();
      return {
        ...real,
        api: async (route: string) => {
          const url = new URL(route, "http://review.test");
          if (!url.pathname.endsWith("/git/review")) throw new Error(`unexpected request: ${route}`);
          const scope = url.searchParams.get("scope");
          if (url.searchParams.has("path")) {
            expect(scope).toBe("commit");
            return new Promise<GitReview>((resolve) => {
              loads.files.push({ base: url.searchParams.get("base")!, paths: url.searchParams.getAll("path"), resolve });
            });
          }
          if (scope === "uncommitted") return summary("uncommitted", head, oldRevision);
          if (scope === "branch") return new Promise<GitReview>((resolve) => loads.summaries.push({ resolve }));
          throw new Error(`unexpected scope: ${scope}`);
        },
      };
    })(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  beforeAll(async () => {
    swapped.current.set("../../lib/session-review", await (async (importOriginal) => {
      const real = await importOriginal<typeof import("../../lib/session-review")>();
      return {
        ...real,
        loadReview: (mid: string, cwd: string, target: import("../../lib/session-review").ReviewTarget, signal?: AbortSignal): Promise<GitReview> => {
          if (!loads.directFiles || target.scope !== "branch") return real.loadReview(mid, cwd, target, signal);
          return new Promise((resolve) => loads.summaries.push({ resolve }));
        },
        loadReviewFile: (mid: string, cwd: string, owner: GitReview, f: GitReviewFile): Promise<GitReviewFile | null> => {
          if (!loads.directFiles) return real.loadReviewFile(mid, cwd, owner, f);
          // Control the promise returned to ReviewPanel, after the real helper's response mapping. This makes the two
          // component continuations, rather than the API's inner continuations, run back-to-back in one task.
          return new Promise((resolve) => {
            loads.files.push({
              base: owner.base.hash!,
              paths: [f.path],
              resolve: (review) => resolve(review.files.find((x) => x.path === f.path) ?? null),
            });
          });
        },
      };
    })(<T,>() => vi.importActual<T>("../../lib/session-review")));
  });

  const head = "1111111111111111111111111111111111111111";

  const mergeBase = "2222222222222222222222222222222222222222";

  const oldRevision = "3333333333333333333333333333333333333333";

  const branchRevision = "4444444444444444444444444444444444444444";

  const path = "src/a.txt";

  const bigFile = (revision: string): GitReviewFile => ({ path, status: "modified", added: 1, deleted: 0, big: true, revision });

  const summary = (scope: GitReview["scope"], hash: string, revision: string): GitReview => ({
    root: "/w",
    scope,
    base: { hash, short: hash.slice(0, 7), ...(scope === "branch" ? { ref: "main" } : {}) },
    files: [bigFile(revision)],
  });

  const fileResponse = (base: string, revision: string, text: string): GitReview => ({
    root: "/w",
    scope: "commit",
    base: { hash: base, short: base.slice(0, 7) },
    files: [{ ...bigFile(revision), big: false, hunks: [{ old_start: 1, new_start: 1, lines: [`+${text}`] }] }],
  });

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(async () => {
    loads.files = [];
    loads.summaries = [];
    loads.directFiles = false;
    localStorage.clear();
    setPendingReview("m/s", { comments: [] });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () => root.render(<ReviewPanel mid="m" sid="s" cwd="/w" />));
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  const outsideAct = async (run: () => Promise<void>) => {
    const globals = globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean };
    const previous = globals.IS_REACT_ACT_ENVIRONMENT;
    globals.IS_REACT_ACT_ENVIRONMENT = false;
    try {
      await run();
    } finally {
      globals.IS_REACT_ACT_ENVIRONMENT = previous;
    }
  };

  const button = (label: string) => [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === label);

  const loadDiff = () => button(t("extensions-codeviews.load_diff"));

  const click = async (label: string) => {
    expect(button(label), `missing button ${label}`).toBeTruthy();
    await act(async () => button(label)!.click());
  };

  const type = async (el: HTMLTextAreaElement, value: string) => {
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    });
  };

  it.each(["before", "during"])("rejects a file requested %s the switch to the branch review", async (when) => {
    expect(loadDiff()).toBeTruthy();
    if (when === "during") await click(t("review.branch"));
    await click(t("extensions-codeviews.load_diff"));
    expect(loads.files).toHaveLength(1);
    expect(loads.files[0]).toMatchObject({ base: head, paths: [path] });
    if (when === "before") await click(t("review.branch"));
    expect(loads.summaries).toHaveLength(1);

    await act(async () => loads.summaries[0].resolve(summary("branch", mergeBase, branchRevision)));
    expect(host.textContent).toContain(t("review.against_branch", { ref: "main", sha: mergeBase.slice(0, 7) }));
    expect(loadDiff()).toBeTruthy();

    await act(async () => loads.files[0].resolve(fileResponse(head, oldRevision, "OLD-TRANSITION-HUNK")));
    expect(host.textContent).not.toContain("OLD-TRANSITION-HUNK");
    expect(loadDiff()).toBeTruthy();

    await checkBranchComment();
  });

  async function checkBranchComment() {
    await act(async () => loadDiff()!.click());
    expect(loads.files).toHaveLength(2);
    expect(loads.files[1]).toMatchObject({ base: mergeBase, paths: [path] });
    await act(async () => loads.files[1].resolve(fileResponse(mergeBase, branchRevision, "FRESH-BRANCH-HUNK")));
    expect(loadDiff()).toBeUndefined();
    expect(host.textContent).toContain("FRESH-BRANCH-HUNK");
    expect(host.textContent).not.toContain("OLD-TRANSITION-HUNK");

    const line = host.querySelector<HTMLButtonElement>(`[data-diff-path="${path}"] [data-ln="new"][data-n="1"]`);
    expect(line).toBeTruthy();
    await act(async () => line!.click());
    const box = host.querySelector<HTMLTextAreaElement>(`[data-diff-path="${path}"] textarea`);
    expect(box).toBeTruthy();
    await type(box!, "Current branch comment");
    await click(t("extensions-review.start_review"));

    expect(pendingReview("m/s").comments).toHaveLength(1);
    expect(pendingReview("m/s").comments[0]).toMatchObject({
      path,
      code: ["+FRESH-BRANCH-HUNK"],
      diff: { kind: "review", scope: "branch", base: mergeBase.slice(0, 7) },
    });
    expect(pendingReview("m/s").comments[0].code).not.toContain("+OLD-TRANSITION-HUNK");
  }

  it("rejects an old review load resolved in the same task as its replacement summary", async () => {
    loads.directFiles = true;
    await click(t("review.branch"));
    await act(async () => loadDiff()!.click());
    expect(loads.files).toHaveLength(1);

    // Resolve both component-facing promises in one task, outside act's render batching. The summary callback clears
    // loaded, then the old file continuation runs before React's queued render can update the owner ref.
    await outsideAct(async () => {
      const committed = new Promise<void>((resolve) => {
        const observer = new MutationObserver(() => {
          observer.disconnect();
          resolve();
        });
        observer.observe(host, { childList: true, characterData: true, subtree: true });
      });
      loads.summaries[0].resolve(summary("branch", mergeBase, branchRevision));
      loads.files[0].resolve(fileResponse(head, oldRevision, "OLD-TRANSITION-HUNK"));
      await committed;
    });
    expect(host.textContent).toContain(t("review.against_branch", { ref: "main", sha: mergeBase.slice(0, 7) }));
    expect(host.textContent).not.toContain("OLD-TRANSITION-HUNK");
    expect(loadDiff()).toBeTruthy();

    await checkBranchComment();
  });

  it("clears an old review file that completes before its replacement summary", async () => {
    await click(t("review.branch"));
    await act(async () => loadDiff()!.click());
    expect(loads.files).toHaveLength(1);

    await act(async () => loads.files[0].resolve(fileResponse(head, oldRevision, "OLD-EARLY-HUNK")));
    expect(host.textContent).toContain("OLD-EARLY-HUNK");

    await act(async () => loads.summaries[0].resolve(summary("branch", mergeBase, branchRevision)));
    expect(host.textContent).not.toContain("OLD-EARLY-HUNK");
    expect(loadDiff()).toBeTruthy();
  });
});

// Opened from Git on a phone, the way back names Git and not the review itself; a review cut short says so in
// a notice; the floating review bar leaves the last lines and a focused line clear of it.
describe("the header, the notice and the room under the review bar", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/session-review", await (async (importOriginal) => {
      const real = await importOriginal<typeof import("../../lib/session-review")>();
      return {
        ...real,
        loadReview: (): Promise<GitReview> => Promise.resolve({
          root: "/w",
          scope: "uncommitted",
          base: { hash: "a1b2c3d4", short: "a1b2c3d" },
          truncated: true,
          files: [{ path: "src/a.ts", status: "modified", added: 1, deleted: 1, hunks: [{ old_start: 1, new_start: 1, lines: ["-a", "+b"] }] }],
        }),
      };
    })(<T,>() => vi.importActual<T>("../../lib/session-review")));
  });

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    localStorage.clear();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  const draw = (node: React.ReactNode) => act(async () => {
    root.render(node);
    for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0));
  });

  it("names Git on the way back there, not the review's own page name", async () => {
    const bar = { name: t("sidepanel.review"), under: "x", phone: {} };
    await draw(<PageBar.Provider value={bar}><ReviewPanel mid="m" sid="s" cwd="/w" onBack={() => {}} /></PageBar.Provider>);
    const back = host.querySelector("[data-page-back]")!;
    expect(back.textContent).toBe("Git");
    expect(back.getAttribute("aria-label")).toBe(t("cockpit.back_to_task", { title: "Git" }));
  });

  it("says it was cut short in a compact attention notice", async () => {
    await draw(<ReviewPanel mid="m" sid="s" cwd="/w" />);
    const notice = host.querySelector("[data-notice]")!;
    expect(notice.getAttribute("data-notice-tone")).toBe("attention");
    expect(notice.textContent).toContain(t("review.truncated", { count: 1 }));
    expect(notice.className).not.toMatch(/bg-orange-tint/);
  });

  it("gives the scope tabs a touch target", async () => {
    await draw(<ReviewPanel mid="m" sid="s" cwd="/w" />);
    const bar = host.querySelector('[role="tablist"]')!.parentElement!;
    expect(bar.classList).toContain("[&_[role=tab]]:touch-hit");
    expect(bar.classList).toContain("pointer-coarse:[&_[role=tab]]:min-w-11");
  });

  it("keeps the foot clear under the floating review bar", async () => {
    await draw(<ReviewPanel mid="m" sid="s" cwd="/w" />);
    const files = host.querySelector("[data-review-files]")!;
    expect(files.classList).toContain("pb-20");
    expect(files.parentElement!.classList).toContain("scroll-pb-20");
  });
});
