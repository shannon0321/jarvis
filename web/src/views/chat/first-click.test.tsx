// @vitest-environment jsdom
// One click opens a stretch of work and the next one closes it, whatever became of the stretch before: just loaded with
// its steps folded away, run to its end on this screen and folded since, or under a supervisor's report.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { chatLines } from "../../lib/chat-lines";
import { emptyTaskIndex } from "../../lib/tasks";
import type { Item } from "../../lib/types";
import { ChatContext } from "./chat-context";
import { forgetExpanded } from "./expanded";
import { ChatLineView } from "./Lines";

const at = (seq: number) => new Date(Date.parse("2026-11-04T10:00:00Z") + seq * 1000).toISOString();
const item = (seq: number, kind: Item["kind"], more: Partial<Item> = {}): Item => ({ id: `i${seq}#0`, seq, role: "assistant", kind, ts: at(seq), ...more });
const owner: Item = item(1, "text", { role: "user", text: "Check the example." });
const report: Item = item(1, "text", {
  role: "user", text: "Supervisor report", source: { kind: "supervision", title: "Example task" },
  injected: { kind: "system", state: "supervise", level: "triage", line: "Supervisor report", title: "Example task" },
});
// the turn opens on a thought without words, which is no step: the fold stands on it, the steps start after it
const steps = [
  item(2, "thinking", { id: "i2#0", text: "" }),
  item(3, "tool_use", { id: "i3#1", tool_name: "Bash", tool_use_id: "c3", tool_input: { command: "echo example-3" } }),
  item(4, "tool_result", { role: "user", tool_use_id: "c3", text: "ok" }),
];
const answer = item(6, "text", { text: "All checked." });
const fold = item(2, "fold", { fold: { tools: 1, thoughts: 0, replies: 0, through_seq: 4, until: at(4) } as unknown as Item["fold"] });

let host: HTMLDivElement, root: Root;
beforeEach(() => { forgetExpanded(); host = document.createElement("div"); document.body.append(host); root = createRoot(host); });
afterEach(() => { act(() => root.unmount()); host.remove(); forgetExpanded(); });

describe.each([["the owner's message", owner], ["a supervisor's report", report]])("under %s", (_, input) => {
  let items: Item[], live: boolean;
  const draw = () => act(() => root.render(<ChatContext.Provider value={{ scope: "first-click:", tasks: emptyTaskIndex(), subagents: [], lineStyle: "assistant" }}>
    {chatLines(items, { live, role: "main" }).map((line) => <ChatLineView key={line.id} line={line} isMain mid="machine" sid="session" expandFold={load} />)}
  </ChatContext.Provider>));
  // the folded steps come in as the hub sends them: in the fold's place
  const load = async (folded: Item) => { items = items.flatMap((it) => it.id === folded.id ? steps : [it]); draw(); return true; };
  const row = () => host.querySelector<HTMLButtonElement>("[data-work-group] button[aria-expanded]")!;
  const click = () => act(async () => { row().click(); await vi.dynamicImportSettled(); });
  const open = () => row().getAttribute("aria-expanded");
  const once = async () => {
    expect(host.querySelectorAll("[data-work-group]")).toHaveLength(1);
    expect(open()).toBe("false");
    await click();
    expect(open()).toBe("true");
    expect(host.querySelector("[data-work-detail]")?.textContent).toContain("echo example-3");
    await click();
    expect(open()).toBe("false");
    await click();
    expect(open()).toBe("true");
  };

  it("opens a turn loaded with its steps folded", async () => {
    [items, live] = [[input, fold, answer], false];
    draw();
    await act(async () => { await vi.dynamicImportSettled(); });
    await once();
  });

  it("opens a turn that ran to its end here, before and after its steps are folded", async () => {
    [items, live] = [[input, ...steps], true];
    draw();
    await act(async () => { await vi.dynamicImportSettled(); });
    await once();
    [items, live] = [[input, ...steps, answer], false];
    draw(); // the end of the run closes it, but not what somebody said, which may be being read
    if (input === report) { expect(open()).toBe("true"); await click(); }
    await once();
    await click();
    [items, live] = [[input, ...steps, answer], true]; // the same turn seen running again, then loaded anew
    draw();
    live = false;
    draw();
    items = [input, fold, answer];
    draw();
    await once();
  });
});
