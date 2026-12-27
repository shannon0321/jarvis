// @vitest-environment jsdom
// The band under a task's name that says what it waits for (WaitChain.tsx), drawn from a chain made by hand: a row for each,
// which leads to it, with no arrow that says so. The data is made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../../i18n";
import { column } from "../../lib/entry";
import { useLit } from "../../lib/lit";
import { stateName } from "../../lib/state-labels";
import { getState, reset } from "../../lib/store";
import { lasted } from "../../lib/waits";
import type { Session } from "../../lib/types";
import type { WaitChain as Chain, WaitUpstream } from "../../lib/wait-chain";
import { WaitChain } from "./WaitChain";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const now = Date.parse("2026-12-01T12:00:00.000Z"), ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();
const session = (sid: string, title: string): Session => ({ machine_id: "mac", session_id: sid, title, cwd: "/code/relay", status: "working", state: "working", updated_at: ago(1) }) as Session;
const task = (id: string, patch: Partial<Extract<WaitUpstream, { kind: "task" }>> = {}): WaitUpstream => ({ kind: "task", key: `task:${id}`, todoId: id, title: `Task ${id}`, state: "waits", broken: false, ...patch });
const agent = (sid: string, patch: Partial<Extract<WaitUpstream, { kind: "agent" }>> = {}): WaitUpstream => ({ kind: "agent", key: `agent:mac/${sid}`, title: `Agent ${sid}`, state: "live", agent: { mid: "mac", sid }, ...patch });

let host: HTMLDivElement, root: Root, lit: string[] = [];
function Lit() {
  lit = [...useLit()?.ids ?? []];
  return null;
}
const draw = (chain: Chain) => act(async () => root.render(<><Lit /><WaitChain chain={chain} now={now} /></>));
const rows = () => [...host.querySelectorAll<HTMLElement>("[data-blocker]")];
const row = (key: string) => host.querySelector<HTMLElement>(`[data-blocker="${key}"]`)!;
const part = (el: HTMLElement, name: "title" | "context" | "end") => el.querySelector(`[data-blocker-${name}]`)?.textContent;
const marks = () => rows().map((el) => el.querySelector<HTMLElement>("[data-mark]")!.dataset.mark);
const icons = () => [...host.querySelectorAll("[data-icon]")].map((el) => el.getAttribute("data-icon"));
const click = (el: HTMLElement) => act(async () => el.click());
const point = (el: HTMLElement, type: "pointerover" | "pointerout", pointerType: string) => act(async () => {
  const event = new MouseEvent(type, { bubbles: true });
  Object.defineProperty(event, "pointerType", { value: pointerType });
  el.dispatchEvent(event);
});

beforeEach(() => {
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  Object.assign(getState(), { sessions: { mac: [session("seam", "Build the seam"), session("rollout", "Collaboration 2 · Roll it out")] }, todos: [] });
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  reset();
});

describe("the band of what a task waits for", () => {
  it("is not there for a task that waits for nothing", async () => {
    await draw({ waitingOn: [] });
    expect(host.innerHTML).toBe("");
  });

  it("says how many it waits for and for how long, and marks the clock red once one broke", async () => {
    await draw({ waitingOn: [task("a"), task("b")], since: ago(12) });
    const head = host.querySelector("[data-wait-chain] > p")!;
    expect([head.textContent, icons()]).toEqual([`${t("cockpit.waiting_on")} · 2${lasted(ago(12), now)}`, ["clock", "clock", "clock"]]);
    await draw({ waitingOn: [task("x", { state: "failed", broken: true, ending: "Cancelled" }), task("a")] });
    expect(host.querySelector("[data-wait-chain] > p [data-icon]")!.getAttribute("data-icon")).toBe("alertCircle");
    await draw({ waitingOn: [task("a")] });
    expect(head.textContent).toBe(t("cockpit.waiting_on"));
  });

  it("is a row each, with its mark, its whole name, what there is to know of it and a word where the mark does not say enough", async () => {
    await draw({ waitingOn: [
      task("gone", { state: "failed", broken: true, ending: t("lib-todos.review_cancelled"), parent: "Inbox rework" }),
      task("asks", { state: "needs", title: "① Review the approval card" }),
      agent("seam", { title: "said before", session: session("seam", "Build the seam") }),
      agent("rollout", { state: "waits", on: { id: "audit", title: "The audit" }, session: session("rollout", "Collaboration 2 · Roll it out") }),
      task("over", { state: "done", parent: "Another goal" }),
      task("build", { state: "live", worker: { mid: "mac", sid: "seam", title: "Build the seam" } }),
      task("main", { byMain: true, state: "handed" }),
      agent("named", { title: "Release bot", agent: undefined, state: "unknown" }),
    ] });
    expect(marks()).toEqual(["failed", "needs", "live", "waits", "done", "live", "handed", "unknown"]);
    expect(rows().map((el) => [part(el, "title"), part(el, "end")])).toEqual([
      ["Task gone", t("lib-todos.review_cancelled")],
      ["① Review the approval card", stateName("needs_you")],
      ["Build the seam", stateName("working")],
      ["Roll it out", undefined],
      ["Task over", t("cockpit.finished")],
      ["Task build", stateName("working")],
      ["Task main", stateName("working")],
      ["Release bot", undefined],
    ]);
    const context = (key: string) => part(row(key), "context");
    expect([context("task:gone"), context("agent:mac/seam"), context("agent:mac/rollout"), context("task:over"), context("task:build"), context("task:main"), context("agent:mac/named")]).toEqual([
      t("cockpit.wait_ended"), "relay", t("cockpit.wait_in", { title: "The audit" }), t("cockpit.wait_in", { title: "Another goal" }), "Build the seam", t("cockpit.with_main"), undefined]);
    // one that ended is struck through; only what is at work turns
    expect([row("task:gone").querySelector("[data-blocker-title]")!.className.includes("line-through"), host.querySelectorAll("[data-spinner]").length]).toEqual([true, 2]);
    // the word of work under way is the one a narrow band gives up (unified-tree.css), so the mark says it instead
    expect(rows().filter((el) => el.querySelector(".ut-wait-low")).map((el) => el.dataset.blocker)).toEqual(["agent:mac/seam", "task:build", "task:main"]);
    expect([row("task:build").querySelector("[role=img]")!.getAttribute("aria-label"), row("task:asks").querySelector("[role=img]"), row("task:gone").querySelector("[role=img]")])
      .toEqual([stateName("working"), null, null]);
    // nothing beside a row says once more that it opens
    expect(icons()).not.toContain("chevronRight");
    expect(host.querySelector(".i-chevron")).toBeNull();
  });

  it("leads to the task or the Agent, never anywhere without an address, and lights the task under a mouse", async () => {
    await draw({ waitingOn: [task("a", { title: "Ship it" }), agent("seam", { on: { id: "audit", title: "The audit" } }), agent("named", { agent: undefined })] });
    expect(rows().map((el) => [el.tagName, el.hasAttribute("data-rail-stop")])).toEqual([["BUTTON", true], ["BUTTON", true], ["DIV", false]]);
    await point(row("task:a"), "pointerover", "mouse");
    expect(lit).toEqual(["a"]);
    await point(row("task:a"), "pointerout", "mouse");
    await point(row("agent:mac/seam"), "pointerover", "mouse");
    expect(lit).toEqual(["audit"]);
    await point(row("agent:mac/seam"), "pointerout", "mouse");
    await point(row("task:a"), "pointerover", "touch");
    expect(lit).toEqual([]);
    await click(row("task:a"));
    expect(column().task).toEqual({ id: "a", title: "Ship it" });
    await click(row("agent:mac/seam"));
    expect(location.pathname).toBe("/s/mac/seam");
    const path = location.pathname;
    await click(row("agent:mac/named"));
    expect(location.pathname).toBe(path);
  });
});
