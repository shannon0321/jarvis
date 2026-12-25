// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { Item } from "../../lib/types";
import type { ToolStep } from "../../lib/work-groups";
import { getPanel } from "../../lib/panel";
import { ActionRow, editDiffs } from "./ActionRow";
import { forgetExpanded } from "./expanded";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const T0 = Date.parse("2026-11-04T10:00:00Z");
const at = (s: number) => new Date(T0 + s * 1000).toISOString();
const call = (id: string, startS: number): Item => ({ id: `${id}#0`, seq: 1, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: `c-${id}`, tool_input: { command: "npm test", description: "跑单测" }, ts: at(startS) });
const result = (id: string, endS: number): Item => ({ id: `${id}-r#0`, seq: 2, role: "user", kind: "tool_result", tool_use_id: `c-${id}`, text: "ok", ts: at(endS) });
const step = (id: string, startS: number, endS?: number): ToolStep => {
  const u = call(id, startS);
  const r = endS === undefined ? undefined : result(id, endS);
  return { kind: "tool", id: u.id, use: u, ...(r ? { result: r } : {}), images: [] };
};

let host: HTMLDivElement;
let root: Root;
let narrow = false;
const mql = { get matches() { return narrow; }, addEventListener() {}, removeEventListener() {} };

beforeEach(() => {
  forgetExpanded();
  narrow = false;
  (globalThis as { matchMedia?: (q: string) => unknown }).matchMedia = (q: string) => (q === "(max-width: 1023px)" ? mql : { matches: false, addEventListener() {}, removeEventListener() {} });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  history.pushState(null, "", "/");
  delete (globalThis as { matchMedia?: unknown }).matchMedia;
});

const render = (s: ToolStep, running = false) => act(() => root.render(<ActionRow step={s} running={running} mid="m" sid="s" />));
const row = () => host.querySelector<HTMLButtonElement>("[data-action-row] > button")!;
const suffix = () => host.querySelector("[data-tool-duration]");

describe("ActionRow per-call duration (#8163)", () => {
  it("keeps a reported exit code of zero off the row, where its card says it, and shows a subsecond duration on a narrow row", () => {
    narrow = true;
    const reported = step("t0", 0, 5);
    reported.result = { ...result("t0", 5), outcome: { status: "ok", exit_code: 0, duration_ms: 125 } };
    render(reported);
    expect(row().querySelector("[data-tool-exit-code]")).toBeNull();
    expect(host.querySelector("[data-tool-outcome='ok']")).not.toBeNull();
    expect(document.getElementById(row().getAttribute("aria-describedby")!)?.getAttribute("aria-label")).toBe("完成");
    expect(suffix()?.textContent).toBe("125 ms");
    act(() => row().click());
    expect(host.querySelector("[data-card-status] [data-tool-exit-code='0']")?.textContent).toContain("0");
  });

  it("shows a failed command's exit code on the row and in its card", () => {
    const failed = step("t9", 0, 5);
    failed.result = { ...result("t9", 5), is_error: true, outcome: { status: "failed", exit_code: 2, duration_ms: 900 } };
    render(failed);
    expect(row().querySelector("[data-tool-exit-code='2']")?.textContent).toContain("2");
    // a screen reader hears how it ended after the row's words: the button's description is its status mark
    const described = document.getElementById(row().getAttribute("aria-describedby")!);
    expect(described?.getAttribute("aria-label")).toBe("出错 · 退出码 2");
    act(() => row().click());
    expect(host.querySelector("[data-card-status] [data-tool-exit-code='2']")).not.toBeNull();
    expect(host.querySelector("[data-card-status]")?.className).toContain("text-red");
  });

  it.each([
    ["denied", true, undefined, "已拒绝", false],
    ["interrupted", true, 130, "已中断", false],
    ["timed_out", true, undefined, "已超时", true],
    ["failed", true, 2, "退出码 2", true],
    ["failed", true, undefined, undefined, true],
  ] as const)("says how a %s call ended beside its mark, red only for an error", (status, is_error, exit_code, words, red) => {
    const ended = step("t8", 0, 5);
    ended.result = { ...result("t8", 5), is_error, outcome: { status, exit_code, duration_ms: 12_000 } };
    render(ended);
    const mark = row().querySelector("[data-tool-outcome]")!;
    // the mark, its word and the time, in this order: the times of all rows end in one column
    expect([...mark.parentElement!.children].map((el) => el.textContent)).toEqual(["", ...(words ? [words, "· 12s"] : ["12s"])]);
    expect(mark.parentElement!.firstElementChild).toBe(mark);
    expect(mark.classList.contains("text-red")).toBe(red);
    act(() => row().click());
    expect(host.querySelector("[data-card-status]")!.classList.contains("text-red")).toBe(red);
    expect(host.querySelector("pre.text-red") !== null).toBe(red);
    // on a compact layout the word has the room, and the time is in the title
    act(() => root.render(null));
    narrow = true;
    render(ended);
    expect(suffix()?.textContent).toBe(words ? undefined : "12s");
    expect(row().title).toBe("跑单测 · 12s");
  });

  it("takes no room at the end of a row that has nothing to say there", () => {
    render(step("t4", 0, 1));
    expect(row().lastElementChild!.className).toBe("sr-only");
    expect(row().lastElementChild!.querySelector("[role='img']")?.getAttribute("aria-label")).toBe("完成");
  });

  it("adds the duration to the title only while the suffix is left out on compact layouts", () => {
    render(step("t1", 0, 30));
    expect(suffix()?.textContent).toBe("30s");
    expect(suffix()?.className).toContain("tabular-nums");
    // the parameter's title stays as it was; the duration is not duplicated into it on wide layouts
    expect(row().title).toBe("跑单测");

    narrow = true;
    render(step("t1", 0, 30));
    expect(row().title).toBe("跑单测 · 30s");
    expect(suffix()).toBeNull();
  });

  it("a sub-second or unfinished call shows no suffix and no duration in the title", () => {
    render(step("t2", 0, 0.4));
    expect(suffix()).toBeNull();
    expect(row().title).toBe("跑单测");

    render(step("t3", 0), true);
    expect(suffix()).toBeNull();
    expect(row().title).toBe("跑单测");
  });
});

it("a file written new is created, with the lines it got alone; one written over is edited", () => {
  const write = (files?: { path: string; adds?: number; dels?: number; created?: boolean }[]): ToolStep => ({
    kind: "tool", id: "w1#0", images: [],
    use: { id: "w1#0", seq: 1, role: "assistant", kind: "tool_use", tool_name: "Write", tool_use_id: "call-w1", tool_input: { file_path: "/work/a.ts", content: "one\ntwo" } },
    result: { id: "r1#0", seq: 2, role: "user", kind: "tool_result", tool_use_id: "call-w1", text: "ok", outcome: { status: "ok", ...(files ? { files } : {}) } },
  });
  const reads = (s: ToolStep) => {
    act(() => root.render(<ActionRow step={s} mid="m" sid="s" inlineEdit />));
    return row().textContent;
  };
  expect(reads(write([{ path: "/work/a.ts", adds: 2, created: true }]))).toBe("创建 a.ts+2");
  expect(reads(write())).toBe("创建 a.ts+2");
  expect(reads(write([{ path: "/work/a.ts", adds: 2, dels: 7 }]))).toBe("编辑 a.ts+2-7");
  expect(reads(write([{ path: "/work/a.ts", dels: 3 }]))).toBe("编辑 a.ts-3");
  const refused = write();
  refused.result = { ...refused.result!, is_error: true, outcome: { status: "denied" } };
  expect(reads(refused)).toBe("创建 a.ts已拒绝"); // it changed no lines
});

it("an edit row opens its call in the changes side panel, not a modal", async () => {
  const use: Item = {
    id: "e1#0", seq: 1, role: "assistant", kind: "tool_use", tool_name: "Edit", tool_use_id: "call-e1",
    tool_input: { file_path: "/work/a.ts", old_string: "old", new_string: "new" },
  };
  const result: Item = { id: "r1#0", seq: 2, role: "user", kind: "tool_result", tool_use_id: "call-e1", text: "ok" };
  const step: ToolStep = { kind: "tool", id: use.id, use, result, images: [] };
  render(step);
  await act(async () => row().click());

  expect(getPanel()).toEqual({ kind: "changes", mid: "m", sid: "s", at: { path: "/work/a.ts", call: "call-e1" } });
  expect(document.querySelector('[role="dialog"]')).toBeNull();
});

it("skips malformed MultiEdit entries without inventing additions or deletions", () => {
  const use = {
    id: "bad-edit", kind: "tool_use", role: "assistant", seq: 1, tool_name: "MultiEdit",
    facets: { tool: { kind: "edit", name: "MultiEdit" } },
    tool_input: { edits: [null, { old_string: "missing a replacement" }, { old_string: "before", new_string: "after" }] },
  } as const;
  expect(editDiffs({ ...use })).toEqual([[{ kind: "del", text: "before" }, { kind: "add", text: "after" }]]);
  expect(editDiffs({ ...use, tool_input: { edits: [null] } })).toBeNull();
  expect(editDiffs({ ...use, tool_input: { edits: false } })).toBeNull();
});
