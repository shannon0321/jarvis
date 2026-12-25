// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.mock("../../lib/use-fs-live", () => ({ useFsLive: () => {} }));
import type { GitStatus } from "../../lib/git-files";
import { getQuotes, setQuotes } from "../../lib/drafts";
import { getState } from "../../lib/store";
import { t } from "../../i18n";
import { GitPanel } from "./GitPanel";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The Git panel's writes (#6121): each click sends what it names, the ones that leave the computer ask first, a
// refusal says what happened and lists its files.
type Pending = { path: string; body: unknown; answer: (value: unknown, status?: number) => void };
let pending: Pending[];
let host: HTMLDivElement;
let root: Root;
const features = getState().features;
const setFeatures = (list: string[]) => Object.assign(getState() as unknown as Record<string, unknown>, { features: list });

const status = (over: Partial<GitStatus> = {}): GitStatus => ({
  is_repo: true,
  root: "/projects/demo",
  branch: "fix/login",
  upstream: "origin/fix/login",
  ahead: 0,
  behind: 0,
  head: { hash: "a1", short: "a1", subject: "Start", author: "Author" },
  commits: [{ hash: "a1", short: "a1", subject: "Start", author: "Author" }],
  files: [
    { path: "src/login.ts", index: ".", worktree: "M", added: 3, deleted: 1 },
    { path: "src/new.ts", index: "?", worktree: "?", added: 0, deleted: 0 },
  ],
  ...over,
});
const button = (name: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === name || b.getAttribute("aria-label") === name);
const last = () => pending.at(-1)!;

function mount(writes: boolean) {
  setFeatures(writes ? [...features, "git_write"] : features.filter((f) => f !== "git_write"));
  act(() => root.render(<GitPanel mid="computer" sid="session" cwd="/projects/demo" />));
}

beforeEach(() => {
  pending = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(
      (input: RequestInfo | URL, init?: RequestInit) =>
        new Promise<Response>((resolve) =>
          pending.push({
            path: String(input),
            body: init?.body ? JSON.parse(String(init.body)) : undefined,
            answer: (value, code = 200) => resolve(new Response(JSON.stringify(value), { status: code, headers: { "Content-Type": "application/json" } })),
          }),
        ),
    ),
  );
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  setFeatures(features);
  vi.unstubAllGlobals();
});

describe("GitPanel writes", () => {
  it("stages a file, then commits what is staged", async () => {
    mount(true);
    await act(async () => last().answer(status()));
    const commit = button(t("session-gitwrite.commit"))!;
    expect(commit.disabled).toBe(true);
    act(() => button(t("session-gitwrite.stage_file", { name: "src/login.ts" }))!.click());
    expect(last().path).toContain("/machines/computer/git/stage");
    expect(last().body).toEqual({ cwd: "/projects/demo", paths: ["src/login.ts"], unstage: false });
    const staged = status({ files: [{ path: "src/login.ts", index: "M", worktree: ".", added: 3, deleted: 1 }, status().files[1]!] });
    await act(async () => last().answer({ status: staged }));
    expect(document.querySelector("[role=checkbox]")!.getAttribute("aria-checked")).toBe("true");
    const box = document.querySelector("textarea")!;
    act(() => {
      const set = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;
      set.call(box, "Handle the empty password");
      box.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(button(t("session-gitwrite.commit"))!.disabled).toBe(false);
    act(() => button(t("session-gitwrite.commit"))!.click());
    expect(last().path).toContain("/git/commit");
    expect(last().body).toEqual({ cwd: "/projects/demo", message: "Handle the empty password" });
    const after = status({ ahead: 1, files: [status().files[1]!], head: { hash: "b2", short: "b2", subject: "Handle the empty password", author: "Author" } });
    await act(async () => last().answer({ status: after, commit: after.head }));
    expect(box.value).toBe("");
    expect(button(t("session-gitwrite.push"))).toBeDefined();
  });

  it("asks before pushing, and a new branch's push sets its upstream", async () => {
    mount(true);
    await act(async () => last().answer(status({ upstream: undefined })));
    const asked = pending.length;
    act(() => button(t("session-gitwrite.push"))!.click());
    expect(pending.length).toBe(asked);
    expect(document.body.textContent).toContain(t("session-gitwrite.push_new", { branch: "fix/login" }));
    const confirm = [...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent?.trim() === t("session-gitwrite.push")) as HTMLButtonElement;
    act(() => confirm.click());
    expect(last().path).toContain("/git/push");
    expect(last().body).toEqual({ cwd: "/projects/demo", set_upstream: true });
  });

  it("pulls the upstream changes and shows the returned status", async () => {
    mount(false);
    await act(async () => last().answer(status({ ahead: 1, behind: 2 })));
    expect(button(t("session-gitwrite.push"))).toBeDefined();
    act(() => button(t("session-gitwrite.pull"))!.click());
    expect(last().path).toContain("/machines/computer/git/pull");
    expect(last().body).toEqual({ cwd: "/projects/demo" });
    expect(button(t("session-gitwrite.pulling"))).toBeDefined();
    await act(async () => last().answer({ status: status({ ahead: 1, behind: 0, head: { hash: "b2", short: "b2", subject: "Theirs", author: "Author" } }), updated: true }));
    expect(button(t("session-gitwrite.pull"))).toBeDefined();
    expect(document.querySelector(`[title="${t("session-gitpanel.behind", { count: 2 })}"]`)).toBeNull();
  });

  it("offers Pull beside Push when the branch is both ahead and behind, and none without an upstream", async () => {
    mount(true);
    await act(async () => last().answer(status({ ahead: 1, behind: 2 })));
    expect(button(t("session-gitwrite.pull"))).toBeDefined();
    expect(button(t("session-gitwrite.push"))).toBeDefined();
    act(() => root.unmount());
    root = createRoot(host);
    mount(true);
    await act(async () => last().answer(status({ upstream: undefined })));
    expect(button(t("session-gitwrite.pull"))).toBeUndefined();
  });

  it("a refused pull says why in the refusal dialog", async () => {
    mount(true);
    await act(async () => last().answer(status({ behind: 2 })));
    act(() => button(t("session-gitwrite.pull"))!.click());
    await act(async () => last().answer({ error: "git pull: Not possible to fast-forward, aborting.", code: "git_failed" }, 409));
    expect(document.querySelector("[role=dialog]")!.textContent).toContain("Not possible to fast-forward");
  });

  it("a branch whose upstream was deleted is not up to date, has nothing to pull, and its push asks to publish it again", async () => {
    mount(true);
    await act(async () => last().answer(status({ gone: true })));
    expect(document.body.textContent).toContain(t("session-gitpanel.upstream_gone"));
    expect(document.body.textContent).not.toContain(t("session-gitpanel.in_sync"));
    expect(button(t("session-gitwrite.pull"))).toBeUndefined();
    act(() => button(t("session-gitwrite.push"))!.click());
    expect(document.body.textContent).toContain(t("session-gitwrite.push_gone", { branch: "fix/login", upstream: "origin/fix/login" }));
    const confirm = [...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent?.trim() === t("session-gitwrite.push")) as HTMLButtonElement;
    act(() => confirm.click());
    expect(last().path).toContain("/git/push");
    expect(last().body).toEqual({ cwd: "/projects/demo", set_upstream: false });
  });

  describe("with an Agent at work in the folder", () => {
    const { sessions } = getState();
    const works = (cwd: string, state = "working") => Object.assign(getState(), { sessions: { computer: [{ machine_id: "computer", session_id: "w", title: "Export Agent", cwd, status: state, state }] } });
    afterEach(() => { Object.assign(getState(), { sessions }); });
    const writes = () => pending.filter((p) => p.body && !p.path.includes("/git/stash")).length + pending.filter((p) => (p.body as { op?: string })?.op === "push").length;
    const press = (name: string) => act(async () => [...document.querySelectorAll<HTMLButtonElement>("[role=dialog] button")].find((b) => b.textContent?.trim() === name)!.click());
    const branches = { branches: [{ name: "fix/login", current: true }, { name: "main", subject: "Start", date: "2026-11-07T00:00:00Z" }] };

    it.each([["/projects/demo", "working", true], ["/projects/demo/web", "working", true], ["/projects/demo-2", "working", false], ["/projects/demo", "idle", false]])("a branch, with one in %s that is %s: asks %s", async (cwd, state, asks) => {
      works(cwd, state);
      mount(true);
      await act(async () => last().answer(status({ files: [] })));
      act(() => [...document.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.title === t("session-gitwrite.branch_hint"))!.click());
      await act(async () => pending.findLast((p) => p.path.includes("/git/branches"))!.answer(branches));
      act(() => [...document.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.startsWith("main"))!.click());
      expect(writes()).toBe(asks ? 0 : 1);
      if (!asks) return;
      expect(document.querySelector("[role=dialog]")!.textContent).toContain(t("session-gitwrite.agent_at_work", { agent: "Export Agent" }));
      await press(t("session-gitwrite.switch"));
      expect(writes()).toBe(1);
      expect(last().body).toEqual({ cwd: "/projects/demo", branch: "main", create: false });
    });

    it("putting the changes away and pulling ask first; the commit does not", async () => {
      works("/projects/demo");
      mount(true);
      await act(async () => last().answer(status({ behind: 1 })));
      act(() => button(t("session-gitwrite.pull"))!.click());
      expect(document.querySelector("[role=dialog]")!.textContent).toContain(t("session-gitwrite.pull_title", { branch: "fix/login" }));
      await press(t("common.cancel"));
      act(() => button(t("session-gitwrite.stashes"))!.click());
      await act(async () => last().answer({ stashes: [] }));
      act(() => button(t("session-gitwrite.stash_push"))!.click());
      expect(writes()).toBe(0);
      expect(document.querySelector("[role=dialog]")!.textContent).toContain(t("session-gitwrite.agent_at_work", { agent: "Export Agent" }));
      await press(t("session-gitwrite.stash_push"));
      expect(last().body).toMatchObject({ op: "push" });
    });
  });

  it("keeps the commit's message while the panel shows something else, until it is committed", async () => {
    const field = () => document.querySelector<HTMLTextAreaElement>(`textarea[aria-label="${t("session-gitwrite.message_label")}"]`)!;
    const staged = status({ files: [{ path: "src/login.ts", index: "M", worktree: ".", added: 3, deleted: 1 }] });
    mount(true);
    await act(async () => last().answer(staged));
    // at the panel's foot, outside what scrolls
    expect(field().closest(".overflow-y-auto")).toBeNull();
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(field(), "Handle the empty password");
      field().dispatchEvent(new Event("input", { bubbles: true }));
    });
    act(() => root.render(null));
    mount(true);
    await act(async () => pending.findLast((p) => p.path.includes("/git/status?"))!.answer(staged));
    expect(field().value).toBe("Handle the empty password");
    act(() => button(t("session-gitwrite.commit"))!.click());
    await act(async () => last().answer({ status: staged, commit: { hash: "b2", short: "b2" } }));
    act(() => root.render(null));
    mount(true);
    await act(async () => pending.findLast((p) => p.path.includes("/git/status?"))!.answer(staged));
    expect(field().value).toBe("");
  });

  it("offers no push on a branch level with its upstream", async () => {
    mount(true);
    await act(async () => last().answer(status()));
    expect(document.body.textContent).toContain(t("session-gitpanel.in_sync"));
    expect(button(t("session-gitwrite.push"))).toBeUndefined();
  });

  it("says a refusal with git's words and the files it lists", async () => {
    mount(true);
    await act(async () => last().answer(status()));
    act(() => button(t("session-gitwrite.stage_file", { name: "src/new.ts" }))!.click());
    await act(async () => last().answer({ error: "git add: fatal: Unable to create index.lock", code: "git_conflict", files: ["src/new.ts"] }, 409));
    const dialog = document.querySelector("[role=dialog]")!;
    expect(dialog.textContent).toContain(t("session-gitwrite.refused_git_conflict"));
    expect(dialog.textContent).toContain("src/new.ts");
    expect(dialog.textContent).toContain("index.lock");
  });

  it("reads the status again after a refusal, which may have changed the tree (#1885)", async () => {
    mount(true);
    await act(async () => last().answer(status()));
    const reads = () => pending.filter((p) => p.path.includes("/git/status?")).length;
    const before = reads();
    act(() => button(t("session-gitwrite.stage_file", { name: "src/new.ts" }))!.click());
    await act(async () => last().answer({ error: "git stash: CONFLICT (content): Merge conflict in src/login.ts", code: "git_stash_conflicted", files: ["src/login.ts"] }, 409));
    expect(reads()).toBe(before + 1);
    const dialog = document.querySelector("[role=dialog]")!;
    expect(dialog.textContent).toContain(t("session-gitwrite.refused_git_stash_conflicted"));
    expect(dialog.textContent).toContain("src/login.ts");
  });

  it("hands a review thread to the agent and asks before merging", async () => {
    setQuotes("computer/session", []);
    mount(true);
    await act(async () => last().answer(status()));
    const read = pending.find((p) => p.path.includes("/git/pr?"))!;
    const pr = {
      number: 12,
      url: "https://github.com/example/repo/pull/12",
      title: "Handle the empty password",
      state: "OPEN",
      base: "main",
      head: "fix/login",
      merge_state: "CLEAN",
      checks: [{ name: "test", state: "pass" }],
      threads: [{ path: "src/login.ts", line: 42, comments: [{ author: "reviewer", body: "Check for an empty string.", at: "2026-11-07T00:00:00Z" }] }],
    };
    await act(async () => read.answer({ branch: "fix/login", pr }));
    act(() => [...document.querySelectorAll("button")].find((b) => b.textContent?.includes("#12"))!.click());
    act(() => button(t("session-gitpr.hand"))!.click());
    const list = getQuotes("computer/session").list;
    expect(list).toHaveLength(1);
    expect(list[0]!.text).toBe("@reviewer: Check for an empty string.");
    expect(list[0]!.comment?.body).toContain("src/login.ts:42");
    const asked = pending.length;
    act(() => button(t("session-gitpr.merge"))!.click());
    expect(pending.length).toBe(asked);
    expect(document.querySelector("[role=dialog]")!.textContent).toContain(t("session-gitpr.keeps_branch", { branch: "fix/login" }));
    const confirm = [...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent?.trim() === t("session-gitpr.merge")) as HTMLButtonElement;
    act(() => confirm.click());
    expect(last().path).toContain("/git/pr/merge");
    expect(last().body).toEqual({ cwd: "/projects/demo", number: 12, method: "squash" });
    setQuotes("computer/session", []);
  });
});
