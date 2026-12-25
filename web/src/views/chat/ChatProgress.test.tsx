// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { backgroundTurn } from "../../lib/background-work";
import { closePanel, getPanel } from "../../lib/panel";
import { reset, upsertSession } from "../../lib/store";
import type { Session, Workflow } from "../../lib/types";
import { BackgroundProgress, CompactionProgress } from "./ChatProgress";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const now = Date.parse("2026-09-01T10:02:05Z"), ago = (s: number) => new Date(now - s * 1000).toISOString();
let host: HTMLDivElement, root: Root;
beforeEach(() => { vi.useFakeTimers({ now }); host = document.body.appendChild(document.createElement("div")); root = createRoot(host); });
afterEach(() => { act(() => root.unmount()); host.remove(); closePanel(); vi.useRealTimers(); reset(); });

/** The line over a session whose turn is over: its kind, its words, its time, and whether it opens anything. */
const line = (more: Partial<Session>) => {
  const session = { machine_id: "m", session_id: "s", title: "s", cwd: "/w", state: "working", status: "working", ...more } as Session;
  const work = backgroundTurn(session, session.subagents, { streaming: false, outgoing: false, awaiting: false });
  act(() => { upsertSession(session); root.render(work && <BackgroundProgress mid="m" sid="s" session={session} work={work} />); });
  const el = host.querySelector<HTMLElement>("[data-background-work]");
  return el && [el.dataset.backgroundWork, el.querySelector("[data-turn-phase-label]")!.textContent, el.querySelector("[data-work-elapsed]")?.textContent, Boolean(el.querySelector("button"))];
};

it("says in the live line's shape what goes on once the turn is over, with that work's own time", () => {
  const run = { task_id: "w", name: "verify", running: true, phase: "Verify", agents_done: 4, agents_started: 5, started_at: ago(115) } as Workflow;
  const shell = (description: string, started_at = ago(65)) => ({ id: description, kind: "shell", description, started_at });
  expect(line({ background_working: true, workflows: [run, { ...run, task_id: "w2" }] })).toEqual(["workflow", "后台 workflow · Verify · 4/5+ · 还有 1 个", "1m 55s", true]);
  expect(line({ background_working: true, workflows: [{ ...run, agents_done: 0, agents_started: 0 }] })?.[1]).toBe("后台 workflow · Verify"); // it only begins
  expect(line({ background_working: true, background: [shell("make release"), shell("make sign")] })).toEqual(["command", "后台任务 · make release · 还有 1 个", "1m 5s", true]);
  // without a start of its own there is no time, least of all the turn's
  expect(line({ background_working: true, background: [shell("make release", "0001-01-01T00:00:00Z")] })).toEqual(["command", "后台任务 · make release", undefined, true]);
  expect(line({ background_working: true, subagents: [{ id: "a", session_id: "s@a", running: true, background: true, description: "Run the regressions", steps: 23 }], background: [{ id: "a", kind: "agent", started_at: ago(9) }] }))
    .toEqual(["subtasks", "1 个子 Agent · Run the regressions · 23 步", undefined, true]);
  // a turn of its own says it itself
  expect(line({ workflows: [run] })).toBeNull();
});

it("stands still while it only waits, and says on what", () => {
  const wait = { background_waiting: true, state_since: ago(90) };
  // a description that says it is a wait is said as it is; the wait says for how long itself, by the minute, and nothing ticks
  expect(line({ ...wait, background: [{ id: "b", kind: "shell", description: "等 PR #7 的检查跑完", started_at: ago(200) }] })).toEqual(["waiting", "等 PR #7 的检查跑完 · 1 分钟", undefined, true]);
  // the clock of every wait, and nothing turns
  expect(host.querySelector("[data-spinner]")).toBeNull();
  expect(line({ ...wait, background: [] })).toEqual(["waiting", "等后台命令 · 1 分钟", undefined, false]);
});

it("opens the Background tasks panel, which lists it: a command there, a workflow at its run", () => {
  const press = () => act(() => host.querySelector<HTMLButtonElement>("[data-background-work] button")!.click());
  line({ background_working: true, background: [{ id: "b", kind: "shell", description: "make release", started_at: ago(5) }] });
  press();
  expect(getPanel()).toEqual({ kind: "background", mid: "m", sid: "s" });
  line({ background_working: true, workflows: [{ task_id: "w", name: "verify", running: true, started_at: ago(5) } as Workflow] });
  press();
  expect(getPanel()).toEqual({ kind: "background", mid: "m", sid: "s", run: "w" });
});

it("says that the context is being compacted, with its time", () => {
  act(() => root.render(<CompactionProgress startedAt="2026-09-01T10:01:00Z" />));
  expect(host.querySelector("[data-compaction-progress]")!.textContent).toBe("正在压缩上下文…1m 5s");
});
