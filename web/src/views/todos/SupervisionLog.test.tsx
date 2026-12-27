// @vitest-environment jsdom
// The record of a task's supervision: a line for what was concluded, one quiet line for looks that came to nothing new, and behind a line
// what it rests on. And what a finished task leaves to see: how it went out, and the files its checks name.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
  // the pictures the checks name stand in a strip that watches its width
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
});
import { t } from "../../i18n";
import { setWhole } from "../../lib/cockpit";
import { clock } from "../../lib/format";
import { getState, reset } from "../../lib/store";
import type { TodoVerdict } from "../../lib/todo-view-wire";
import type { Todo } from "../../lib/todos";
import { TaskDetails, unfoldDetails } from "../../test-support/task-details";
import { SupervisionLog } from "./SupervisionLog";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// one base for every time of a run: the page shows clock times, and a minute that turns between two reads of the clock would
// make the expected line one minute off
const NOW = Date.now();
const at = (minutes: number) => new Date(NOW - minutes * 60_000).toISOString();
const verdict = (kind: string, minutes: number, patch: Partial<TodoVerdict> = {}) => ({ at: at(minutes), kind, by: { kind: "persona" }, ...patch }) as TodoVerdict;
const todo = (patch: Partial<Todo> = {}) => ({ id: "t", title: "Export the bills", created_at: at(500), updated_at: at(1), agents: [{ machine_id: "box", session_id: "work", linked_at: at(500) }], ...patch }) as Todo;

let host: HTMLDivElement, root: Root;
const settle = async () => { for (let i = 0; i < 4; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
const show = async (log: TodoVerdict[], patch?: Partial<Todo>) => { await act(async () => root.render(<SupervisionLog todo={todo(patch)} log={{ log }} named={(to) => to && `Agent ${to.session_id}`} />)); };
const lines = () => [...host.querySelectorAll<HTMLElement>("[data-log-line]")];
const button = (line: HTMLElement) => line.querySelector("button")!;
const press = (el: HTMLElement) => act(async () => el.click());

beforeEach(() => {
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  setWhole("t log", false);
  reset();
  history.replaceState(null, "", "/");
  vi.unstubAllGlobals();
});

it("has a line for each conclusion and one for looks in a row, and opens to when each look was and what called for it", async () => {
  await show([verdict("heartbeat", 5, { says: "The pictures are half done", signals: ["check_due"] }), verdict("heartbeat", 40, { signals: ["worker_fault", "worker_offline"] }), verdict("verified", 90, { final: true })]);
  expect(lines().map((line) => line.dataset.logLine)).toEqual(["heartbeat", "verified"]);
  expect(button(lines()[0]).textContent).toContain(t("todos.verdict_looks", { count: 2 }));
  await press(button(lines()[0]));
  expect([...lines()[0].querySelectorAll("li")].map((li) => li.textContent)).toEqual([
    `${clock(at(5))}${t("todos.run_signal_scheduled")} · The pictures are half done`, `${clock(at(40))}${t("todos.fault_offline")}`]);
  // nothing stands behind a plain acceptance
  expect(button(lines()[1])).toHaveProperty("disabled", true);
});

it("shows all that is missing behind a line that sends back, with what was found on each criterion, and leads to a message it handed on", async () => {
  const back = verdict("rework", 30, { round: 2, says: "No picture at 390", points: ["No picture at 390", "No dark one"] }), told = verdict("steer", 60, { to: { machine_id: "box", session_id: "helper" } });
  await show([back, told], { supervision: { supervisor: "main", reviews: [{ at: back.at, verdict: "rework", checks: [{ criterion: "It has every zone", met: true, evidence: "Seen in the CSV" }, { criterion: "Both themes", met: false, evidence: "Light only" }] }] } });
  for (const line of lines()) await press(button(line));
  const [first, second] = lines();
  for (const words of ["No picture at 390", "No dark one", "It has every zone", "Seen in the CSV", "Light only"]) expect(first.textContent).toContain(words);
  expect(second.textContent).toContain("→ Agent helper");
  await press([...second.querySelectorAll("button")].find((b) => b.textContent === t("todos.log_message"))!);
  expect(location.pathname).toBe("/s/box/helper");
});

it("shows each answer with its action and time, and keeps replies without an excerpt readable", async () => {
  const to = { machine_id: "box", session_id: "work" };
  const reply = (minutes: number, says?: string) => verdict("steer", minutes, { to, signals: ["worker_input"], says });
  await show([reply(1, "Keep the time zone"), reply(2, "Send CSV"), reply(3), verdict("steer", 4, { to, says: "Check the totals" })]);
  expect(lines()).toHaveLength(4);
  for (const [index, answer] of ["Keep the time zone", "Send CSV", ""].entries()) {
    const text = button(lines()[index]).textContent;
    expect(text).toContain(t("todos.verdict_answered"));
    expect(text).toContain(answer);
    expect(text).toContain(clock(at(index + 1)));
    expect(text).toContain("→ Agent work");
  }
  expect(button(lines()[3]).textContent).toContain("Check the totals");
  expect(button(lines()[3]).textContent).not.toContain(t("todos.verdict_answered"));
});

it("keeps the older lines behind one, unless a single one is left", async () => {
  const many = (count: number) => Array.from({ length: count }, (_, i) => verdict("rework", i * 10 + 1, { round: count - i, says: `Gap ${i}` }));
  await show(many(7));
  expect(lines()).toHaveLength(7);
  await show(many(9));
  expect(lines()).toHaveLength(6);
  await press([...host.querySelectorAll("button")].find((b) => b.textContent === t("todos.log_earlier", { count: 3 }))!);
  expect(lines()).toHaveLength(9);
});

it("of finished work the page has in sight that it is live and the files its checks name that are there, and none of it while it goes on", async () => {
  const files = ["/out/light.png", "/out/gone.png"];
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.includes("/stat?") ? { stats: [{ path: files[0], kind: "file", size: 2048 }] }
    : url.endsWith("/repositories") ? { schema_version: 1, manager: "assistant", todo_id: "t", revision: 1, repositories: [] } : {})));
  const proof = { supervisor: "main", done_when: ["Both themes"], criteria: [{ criterion: "Both themes", state: "met", evidence: `Seen in ${files.join(" and ")}`, by: "supervisor:main", at: at(3) }] } as Todo["supervision"];
  const page = async (patch: Partial<Todo>) => {
    Object.assign(getState(), { todos: [todo({ supervision: proof, delivery: { state: "live" }, ...patch })], todosLoaded: true, machines: [{ id: "box", name: "Build box", online: true }], sessions: {}, interactions: [], conn: "online" });
    await act(async () => root.render(<TaskDetails selectedId="t" />));
    await settle();
  };
  await page({});
  expect(host.querySelector("[data-testid=todo-live]")).toBeNull();
  await unfoldDetails();
  expect(host.textContent).not.toContain("light.png");
  await page({ done_at: at(1) });
  expect(host.querySelector("[data-testid=todo-live]")!.textContent).toBe(t("cockpit.shipped"));
  await act(async () => { await vi.waitFor(() => expect(host.textContent).toContain("light.png")); });
  expect(host.textContent).not.toContain("gone.png");
});
