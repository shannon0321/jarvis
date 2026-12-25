// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { GitCommit } from "../../lib/files";
import type { GitStatus } from "../../lib/git-files";
import { t } from "../../i18n";

const live = vi.hoisted(() => ({ changed: () => {} }));
vi.mock("../../lib/use-fs-live", () => ({ useFsLive: (_mid: string, _cwd: string, _paths: string[], _git: boolean, changed: (value: { git: boolean }) => void) => { live.changed = () => changed({ git: true }); } }));
vi.mock("../../ui/atoms", async (original) => ({ ...(await original<typeof import("../../ui/atoms")>()), toast: vi.fn() }));

import { toast } from "../../ui/atoms";
import { GitPanel } from "./GitPanel";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Each fetch waits until the test answers it: `answer` with a 200 body, `fail` with an error status, or the abort.
type Pending = { path: string; signal?: AbortSignal | null; answer: (value: unknown) => void; fail: (status: number, error: string) => void };
let pending: Pending[];
let host: HTMLDivElement;
let root: Root;
const commit = (name: string): GitCommit => ({ hash: name, short: name, subject: name, author: "Author" });
const status = (name: string, length = 30): GitStatus => ({ is_repo: true, branch: "main", head: commit(name), files: [], commits: Array.from({ length }, (_, index) => commit(`${name}-${index}`)) });
const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === text || b.getAttribute("aria-label") === text || b.title === text);

beforeEach(() => {
  pending = [];
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.mocked(toast).mockClear();
  vi.stubGlobal(
    "fetch",
    vi.fn(
      (input: RequestInfo | URL, init?: RequestInit) =>
        new Promise<Response>((resolve, reject) => {
          init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")), { once: true });
          pending.push({
            path: String(input),
            signal: init?.signal,
            answer: (value) => resolve(new Response(JSON.stringify(value))),
            fail: (code, error) => resolve(new Response(JSON.stringify({ error }), { status: code })),
          });
        }),
    ),
  );
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root.render(<GitPanel mid="computer" sid="session" cwd="/projects/demo" />));
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

const moreButton = () => button(t("session-gitpanel.load_older_commits"));

describe("GitPanel summary", () => {
  it.each([["origin/main", false], ["origin/release", true]])("names the branch once, with its upstream %s only when that has another name", async (upstream, named) => {
    await act(async () => pending[0]!.answer({ ...status("head"), upstream, root: "/projects/demo" }));
    expect(host.textContent?.split("main")).toHaveLength(2);
    expect(host.textContent?.includes(upstream)).toBe(named);
    expect(host.textContent).not.toContain("/projects/demo");
    expect(host.textContent).toContain(t("session-gitpanel.in_sync"));
  });
});

describe("GitPanel older history", () => {
  it("drops a pending page after HEAD changes and allows another load", async () => {
    await act(async () => pending[0]!.answer(status("old-head")));
    act(() => moreButton()!.click());
    const oldPage = pending.at(-1)!;
    expect(oldPage.path).toContain("/log?");
    expect(oldPage.path).toContain("skip=30");
    act(() => live.changed());
    expect(pending.at(-1)!.path).toContain("/status?");
    await act(async () => pending.at(-1)!.answer(status("new-head")));
    await act(async () => oldPage.answer({ commits: [commit("stale-commit")], has_more: false }));
    expect(host.textContent).toContain("new-head-0");
    expect(host.textContent).not.toContain("stale-commit");
    expect(moreButton()).toBeDefined();
    expect(moreButton()!.disabled).toBe(false);
    act(() => moreButton()!.click());
    await act(async () => pending.at(-1)!.answer({ commits: [commit("current-older-commit")], has_more: false }));
    expect(host.textContent).toContain("current-older-commit");
    expect(moreButton()).toBeUndefined();
  });

  it("keeps a pending page when a silent status refresh has the same HEAD", async () => {
    await act(async () => pending[0]!.answer(status("same-head")));
    act(() => moreButton()!.click());
    const page = pending.at(-1)!;
    act(() => live.changed());
    await act(async () => pending.at(-1)!.answer(status("same-head")));
    await act(async () => page.answer({ commits: [commit("valid-older-commit")], has_more: false }));
    expect(host.textContent).toContain("valid-older-commit");
    expect(moreButton()).toBeUndefined();
  });
});

describe("GitPanel commit file contents", () => {
  it.each([
    // The parser covers each Git escape. Exercise plain, unquoted Unicode and C-quoted paths through the panel.
    ["plain.ts", "b/plain.ts"],
    ["my docs/你好 b.ts", "b/my docs/你好 b.ts"],
    ['say"hello\\a\tb.ts', String.raw`"b/say\"hello\\a\tb.ts"`],
  ])("opens and copies the full diff for %j", async (path, target) => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const original = Object.getOwnPropertyDescriptor(navigator, "clipboard");
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    try {
      await act(async () => pending[0]!.answer(status("head", 1)));
      act(() => [...host.querySelectorAll("button")].find((button) => button.textContent?.includes("head-0"))!.click());
      expect(pending.at(-1)!.path).toContain("/show?");
      const diff = `diff --git a/old.ts ${target}\n--- a/old.ts\n+++ ${target}\n@@ -1 +1 @@\n-before\n+after_unique_line\n`;
      const other = "diff --git a/other.ts b/other.ts\n--- a/other.ts\n+++ b/other.ts\n@@ -1 +1 @@\n-before\n+unrelated_line\n";
      const files = ["other.ts", path].map((path) => ({ path, index: "M", worktree: ".", added: 1, deleted: 1 }));
      await act(async () => pending.at(-1)!.answer({ commit: commit("head-0"), files, diff: other + diff, truncated: false }));
      act(() => [...host.querySelectorAll("button")].find((button) => button.textContent?.includes(path.split("/").at(-1)!))!.click());
      await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("session-gitpanel.copy_diff")}"]`)!.click());
      expect.soft(host.textContent).toContain("after_unique_line");
      expect.soft(host.textContent).not.toContain("unrelated_line");
      expect.soft(writeText).toHaveBeenCalledExactlyOnceWith(diff);
    } finally {
      if (original) Object.defineProperty(navigator, "clipboard", original);
      else Reflect.deleteProperty(navigator, "clipboard");
    }
  });
});

describe("GitPanel failures with a status on screen", () => {
  it("reports a failed older-commits page", async () => {
    await act(async () => pending[0]!.answer(status("head")));
    act(() => moreButton()!.click());
    const page = pending.at(-1)!;
    expect(page.path).toContain("/log?");
    await act(async () => page.fail(500, "log broke"));
    expect(toast).toHaveBeenCalledWith(expect.stringMatching(/（log broke）$/), "error");
    expect(host.textContent).toContain("head-0");
    expect(moreButton()!.disabled).toBe(false);
  });

  it("keeps the status through failures and reports only the manual reload", async () => {
    await act(async () => pending[0]!.answer(status("head", 1)));
    act(() => live.changed());
    await act(async () => pending.at(-1)!.fail(500, "status broke"));
    expect(toast).not.toHaveBeenCalled();
    expect(host.textContent).toContain("head-0");
    act(() => button(t("session-gitpanel.reload"))!.click());
    const read = pending.at(-1)!;
    expect(read.path).toContain("/status?");
    await act(async () => read.fail(500, "status broke"));
    expect(toast).toHaveBeenCalledOnce();
    expect(toast).toHaveBeenCalledWith(expect.stringMatching(/（status broke）$/), "error");
    expect(host.textContent).toContain("head-0");
  });

  it("reports nothing for a reload aborted by a newer read", async () => {
    await act(async () => pending[0]!.answer(status("head")));
    act(() => button(t("session-gitpanel.reload"))!.click());
    const first = pending.at(-1)!;
    await act(async () => live.changed());
    expect(first.signal?.aborted).toBe(true);
    await act(async () => pending.at(-1)!.answer(status("head")));
    expect(toast).not.toHaveBeenCalled();
  });
});
