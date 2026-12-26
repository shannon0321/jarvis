// @vitest-environment jsdom
// The tray over Main's message box, beside the real rail and over the real store and queue: nothing while nothing waits, one
// question sent by its choice, several as a deck of one card that slides on and sent together, and the keyboard left to who is typing.
// The hub is faked; the data made up.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia = ((query: string) => ({ matches: query.includes("fine"), media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { t } from "../../i18n";
import { stateName } from "../../lib/state-labels";
import { A2A_PAIRING_CHANGED } from "../../lib/a2a-pairing";
import { foldTray, setOpenNeed } from "../../lib/cockpit";
import { clearEchoes } from "../../lib/decision-echo";
import { resetDecisionDrafts } from "../../lib/decision-drafts";
import { DECISIONS_CHANGED, resetCachedDecisions } from "../../lib/decisions";
import { FOCUS_DECISION_EVENT, type FocusDecisionDetail } from "../../lib/entity-reference-live";
import { storedDraft } from "../../lib/drafts";
import { column } from "../../lib/entry";
import { turnColumn } from "../../lib/panel";
import { resetPathPresence } from "../../lib/path-presence";
import { clearInteractionDrafts } from "../../lib/interaction-drafts";
import { getContexts, removeContext } from "../../lib/links";
import { chooseManager, MANAGER_HEADER, resetManagerChoice } from "../../lib/manager-choice";
import { outboxKey } from "../../lib/outbox";
import { SEAL_MS } from "../../lib/seal";
import { applyCompleteSessions, getState, refresh, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { A2APairingRequest, ExternalDecision, Interaction, Session } from "../../lib/types";
import { Toasts } from "../../ui/atoms";
import { ChatDockCards, DecisionTail } from "../chat/ChatDock";
import { SEEN_MS } from "../chat/receipt-arrival";
import { DecisionFocus } from "./DecisionFocus";
import { batchHandable } from "./DecisionDock";
import { MissionProvider } from "./mission-context";
import { MissionRail } from "./MissionRail";
import { RailContext } from "./rail-context";
import { aboutTask } from "./to-main";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-11-10T08:00:00Z";
const revision = "2026-11-10T08:00:01.123456Z";
const question = (id: string, card: Partial<ExternalDecision["card"]> = {}, patch: Partial<ExternalDecision> = {}): ExternalDecision => ({
  id, source: "persona.internal", dedupe_key: `main/${id}`, state_hash: "v1", state: "pending", resume_policy: "wake_main", created_at: at, updated_at: at, ...patch,
  card: { title: `Pick a day for ${id}`, summary: "Two sites are waiting", actions: [{ id: "o1", label: "Today", on_pick: "answer" }, { id: "o2", label: "Tomorrow", on_pick: "answer" }], ...card },
});
const personal: Todo = {
  id: "errand", title: "Pick up the parcel", manager: "example", created_at: at, updated_at: revision, remind_at: at, agents: [],
  view: { phase: "todo", section: "todo", reason: "rest", rank: 0, next_actor: "owner", action_policy_version: 1,
    attention: { reason: "unassigned", state: "actionable", revision, primary_action_id: "complete" },
    actions: [{ id: "complete", kind: "complete_plain_todo", requires_confirm: true }] },
};
const work = (id: string, title: string, patch: Partial<Todo> = {}): Todo => ({ id, title, origin: "main", created_at: at, updated_at: at, agents: [{ machine_id: "mac", session_id: "s1", linked_at: at }],
  view: { phase: "working", section: "working", reason: "agent_running", rank: 0, since: at, next_actor: "system", action_policy_version: 1 }, ...patch } as Todo);
/** An Agent's question that nobody answered in time: it waits on a to-do of its own. */
const ranOut = (id: string, question: string, { final = false, options = ["Canary", "Everywhere"] } = {}, round = at): Todo => ({
  id: `todo_ask_${id}`, title: question, created_at: at, updated_at: at, agents: [],
  ask: { outcome: "decide", verdict: question, question, asked_at: round, questions: [{ question, options: options.map((label) => ({ label })) }], ...final && { default: "never" } },
  view: { section: "needs_you", phase: "needs_you", reason: "owner_decides", rank: 0, since: at, next_actor: "owner", action_policy_version: 1,
    attention: { reason: "expired_question", state: "actionable", revision, primary_action_id: "answer" }, asks: [{ id: "a1", home: "todo", round, kind: "question" }],
    actions: [{ id: "answer", ask_id: "a1", kind: "answer_question", round, form_ref: "ask.questions", requires_confirm: final }] },
} as unknown as Todo);
const agent: Session = { machine_id: "mac", session_id: "s1", title: "Worker", cwd: "/w", status: "working", state: "working", updated_at: at };
const asked = (id: string, patch: Partial<Interaction> = {}) => ({ id, machine_id: "mac", session_id: "s1", kind: "question", created_at: at,
  questions: [{ question: "Which port?", options: [{ label: "8080 (Recommended)" }, { label: "9090" }] }], ...patch }) as Interaction;

let host: HTMLDivElement;
let root: Root;
let todos: Todo[];
let decisions: ExternalDecision[];
let pairings: A2APairingRequest[];
let writes: { method: string; path: string; manager: string | null; body: any }[]; // eslint-disable-line @typescript-eslint/no-explicit-any
/** Why the hub refuses an answer, by the id of its question. */
let refused: Record<string, string>;
let answer: ((path: string) => Response | Promise<Response> | undefined) | undefined;
let readDecisions: () => Response | Promise<Response>;
let clock = 0;

const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setImmediate(r)); }); };
/** The questions stand long enough that no digit is taken for one meant for something else. */
const wait = (ms = 1000) => { clock += ms; };
/** The chat is opened anew with each. */
let opening = 0;
const draw = async (keyboard = false) => {
  await act(async () => root.render(<><MissionProvider>
    <div data-chat-scroll><div data-tail><div data-line="1" /><DecisionTail tail={1} /></div></div>
    <div key={opening} data-chat-dock>
      <div data-over-box><ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={{ compactDock: false, short: false, keyboard, cardField: false, dismissKeyboard: () => {} }} /></div>
      <textarea data-composer-input />
    </div>
    <MissionRail /><DecisionFocus />
  </MissionProvider><Toasts /></>));
  await settle();
};
const show = async (interactions: Interaction[] = []) => {
  await refresh();
  act(() => { Object.assign(getState(), { interactions, conn: "online" }); applyCompleteSessions([agent]); });
  await draw();
  wait();
};
const changed = async () => { await act(async () => { window.dispatchEvent(new Event(DECISIONS_CHANGED)); }); await settle(); };

const dock = () => host.querySelector<HTMLElement>("[data-decision-dock]");
const mode = () => dock()?.dataset.decisionDock;
const rail = () => host.querySelector<HTMLElement>("[data-mission-rail]")!;
const composer = () => host.querySelector<HTMLTextAreaElement>("[data-composer-input]")!;
const segments = () => [...dock()!.querySelectorAll<HTMLButtonElement>("[data-seg]")];
const states = () => segments().map((seg) => `${seg.getAttribute("aria-current") ? "*" : ""}${seg.dataset.seg}`);
const count = () => dock()!.querySelector("[data-tray-count]")!.textContent;
/** Where the open question stands in the run, on the button that opens all of them. */
const queue = () => dock()!.querySelector<HTMLButtonElement>("[data-tray-queue]")!;
const card = () => dock()!.querySelector<HTMLElement>("[data-open-need]");
const shown = () => card()?.querySelector("[data-card-frame-title]")?.textContent;
const choice = (label: string, within: Element = card()!) => [...within.querySelectorAll<HTMLButtonElement>("[data-card-frame] button[aria-pressed]")].find((b) => b.textContent!.includes(label))!;
const byId = (id: string) => dock()!.querySelector<HTMLButtonElement>(`[data-testid="${id}"]`);
const send = () => byId("tray-send")!;
/** The buttons of the open card itself, by their words. */
const buttons = () => [...card()!.querySelectorAll<HTMLButtonElement>("[data-card-frame-actions] button")].flatMap((b) => b.textContent || []);
const ownWords = () => byId("decision-custom-input") as unknown as HTMLTextAreaElement;
const click = async (el: Element | null | undefined) => { await act(async () => { (el as HTMLElement).focus(); (el as HTMLElement).click(); }); await settle(); };
/** A choice is seen on its card for a moment before the next question comes. */
const choose = async (label: string) => { await click(choice(label)); await goOn(); };
const goOn = async () => { await act(async () => { vi.advanceTimersByTime(120); }); await settle(); };
const press = async (key: string, on: Element = document.activeElement ?? document.body, init: KeyboardEventInit = {}) => {
  await act(async () => {
    const free = on.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init }));
    if (free && key === "Enter" && on instanceof HTMLButtonElement) on.click();
  });
  await settle();
};
const type = async (field: HTMLTextAreaElement | HTMLInputElement, value: string) => act(async () => {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(field), "value")!.set!.call(field, value);
  field.dispatchEvent(new Event("input", { bubbles: true }));
});
const sealSeen = async () => { await act(async () => { vi.advanceTimersByTime(SEAL_MS); }); await settle(); };
/** The answers as Main shows them at once: what was asked and what was chosen, of each. */
const echo = () => [...host.querySelectorAll("[data-tail] [data-decision-receipt]")].flatMap((card) => {
  const lines = card.querySelectorAll("[data-decision-lines] li");
  return [...lines.length ? lines : card.querySelectorAll("[data-decision]")].map((line) => line.textContent);
});
const sent = () => writes.map(({ path, body }) => [path.replace("/api/v1", ""), body]);
const items = () => writes.find(({ path }) => path.endsWith("/batch-resolve"))?.body.items;

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
  const now = performance.now.bind(performance);
  clock = 0;
  vi.spyOn(performance, "now").mockImplementation(() => now() + clock);
  vi.spyOn(Element.prototype, "getClientRects").mockReturnValue([new DOMRect(0, 0, 10, 10)] as unknown as DOMRectList);
  localStorage.clear();
  sessionStorage.clear();
  resetCachedDecisions();
  todos = [];
  decisions = [];
  pairings = [];
  writes = [];
  refused = {};
  answer = undefined;
  readDecisions = () => Response.json({ decisions });
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    const path = new URL(url, location.href).pathname;
    if (init?.method && init.method !== "GET") {
      const body = init.body && JSON.parse(String(init.body));
      writes.push({ method: init.method, path, manager: new Headers(init.headers).get(MANAGER_HEADER), body });
      const special = answer?.(path);
      if (special) return special;
      const take = (id: string) => {
        if (refused[id]) return refused[id];
        decisions = decisions.filter((d) => d.id !== id);
      };
      if (path.endsWith("/batch-resolve")) return Response.json({ results: body.items.map(({ id }: { id: string }) => { const code = take(id); return { id, ok: !code, code }; }) });
      const code = path.endsWith("/resolve") ? take(path.split("/").at(-2)!) : undefined;
      return code ? Response.json({ error: code, code }, { status: 409 }) : Response.json({});
    }
    if (path.endsWith("/todos")) return Response.json({ todos });
    if (path.endsWith("/todos/errand")) return Response.json({ todo: todos[0] });
    if (path.endsWith("/assistant")) return Response.json({ machine_id: "mac", main: "main", conversations: [] });
    if (path.endsWith("/decisions")) return readDecisions();
    if (path.endsWith("/a2a/pairing-requests")) return Response.json({ requests: pairings });
    return Response.json({});
  });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  act(() => { foldTray(false); setOpenNeed(undefined); clearEchoes(); });
  reset();
  resetDecisionDrafts();
  clearInteractionDrafts();
  resetManagerChoice();
  vi.runOnlyPendingTimers();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("nothing waits", () => {
  it("takes no room at all, and comes and goes with the questions", async () => {
    await show();
    const over = () => host.querySelector("[data-over-box]")!;
    expect(over().childNodes).toHaveLength(0);
    decisions = [question("one")];
    await changed();
    expect(mode()).toBe("one");
    decisions = [];
    await changed();
    expect(over().childNodes).toHaveLength(0);
  });
});

it("asks everything over the message box and nothing in the right sidebar, where the tasks say that they wait", async () => {
  todos = [work("held", "Ship it"), personal, work("broken", "Archive the logs", { start_error: "No such folder", agents: [],
    view: { phase: "needs_you", section: "needs_you", reason: "failed_start", rank: 0, since: at, next_actor: "owner", action_policy_version: 1, asks: [{ id: "a", kind: "retry" }] } } as unknown as Partial<Todo>)];
  decisions = [question("one", {}, { todo_id: "held" }), question("two")];
  pairings = [{ peer_id: "p", name: "Partner", state: "pending_approval", requested_at: at, expires_at: "2099-01-01T00:00:00Z" } as A2APairingRequest];
  await show();
  expect(segments()).toHaveLength(5);
  expect(rail().querySelector("[data-need], [data-card-frame], [data-decision], [data-open-need], [data-later], [data-rail-zone=needs]")).toBeNull();
  for (const words of ["Pick a day for two", "Partner"]) expect(rail().textContent).not.toContain(words);
  const line = (id: string) => rail().querySelector(`[data-rail-zone=active] [data-rail-task="${id}"]`)!;
  // by their marks, and under them by what is asked, which leads to the tray; work that did not start says that
  const says = (id: string) => [line(id).querySelector("[data-mark]")!.getAttribute("data-mark"), line(id).querySelector(".ck-end")!.textContent, line(id).parentElement!.querySelector(".ck-holder")?.textContent];
  expect(["held", "broken"].map(says)).toEqual([["needs", "", t("todos.verdict_line", { word: t("todos.verdict_asks_owner"), says: "Pick a day for one" })], ["failed", "", stateName("failed")]]);
  // a reminder that is due stands where it stood
  expect(rail().querySelector('[data-rail-zone=reminders] [data-rail-task="errand"] [data-mark]')!.getAttribute("data-mark")).toBe("needs");
});

describe("one question", () => {
  it("is sent by the click on its answer and is in Main at once, no more in the tray; its task moves on once the hub has it", async () => {
    todos = [work("held", "Ship it")];
    decisions = [question("one", { recommend: "o1" }, { todo_id: "held" })];
    await show();
    expect(mode()).toBe("one");
    expect(dock()!.querySelector("[data-tray-foot], [data-seg], [data-tray-count]")).toBeNull();
    expect(choice("Today").dataset.recommended).toBe("true");
    const waits = () => rail().querySelector('[data-rail-task="held"] [data-mark]')!.getAttribute("data-mark");
    let finish!: (response: Response) => void;
    answer = () => new Promise((resolve) => { finish = resolve; });
    await click(choice("Tomorrow"));
    expect(sent()).toEqual([["/decisions/one/resolve", { action_id: "o2", expected_state_hash: "v1" }]]);
    // the question is never in both places
    const state = () => host.querySelector('[data-tail] [role=status] [aria-hidden="false"]')?.textContent;
    expect([echo(), state(), dock()]).toEqual([["Pick a day for oneTomorrow"], t("decisions.echo_sending"), null]);
    // the news that the question is gone can outrun the reply to the answer itself
    decisions = [];
    await changed();
    expect([dock(), state(), waits()]).toEqual([null, t("decisions.echo_sending"), "needs"]);
    await act(async () => finish(Response.json({})));
    await act(async () => { vi.advanceTimersByTime(SEEN_MS); });
    expect(state()).toBe(t("decisions.echo_sent"));
    expect(document.querySelector("[data-toast-tone]")).toBeNull();
    expect([dock(), waits()]).toEqual([null, "live"]);
  });

  it("takes a digit wherever nothing is typed, and none that was meant for what stood there before", async () => {
    decisions = [question("one")];
    await show();
    composer().focus();
    await press("2", composer());
    expect(writes).toEqual([]);
    act(() => composer().blur());
    decisions = [question("two")];
    await changed();
    await press("2", document.body);
    expect(writes).toEqual([]);
    wait();
    for (const init of [{ metaKey: true }, { ctrlKey: true }, { isComposing: true }, { repeat: true }]) await press("2", document.body, init);
    expect(writes).toEqual([]);
    await press("2", document.body);
    expect(sent()).toEqual([["/decisions/two/resolve", { action_id: "o2", expected_state_hash: "v1" }]]);
  });

  it("asks once more before what is dangerous or wants a confirmation", async () => {
    decisions = [question("one", { risk_level: "high", recommend: "o1" })];
    await show();
    await press("1", document.body);
    expect(writes).toEqual([]);
    await click(byId("decision-submit"));
    expect(writes).toHaveLength(1);
  });

  it("names its task, which the badge opens, and an Agent's own question goes out by its click too", async () => {
    todos = [work("held", "Ship it")];
    decisions = [question("one", {}, { todo_id: "held" })];
    await show();
    await click(dock()!.querySelector('[data-need-source="held"]'));
    expect(column().task).toMatchObject({ id: "held" });
    decisions = [];
    act(() => { Object.assign(getState(), { interactions: [asked("q1")] }); applyCompleteSessions([{ ...agent }]); });
    await changed();
    await click(choice("9090"));
    expect(sent()).toMatchObject([["/interactions/q1/resolve", { answers: { "Which port?": "9090" } }]]);
    expect([echo(), dock()]).toEqual([["Which port?9090"], null]);
  });

  it("goes the same way with an answer in the owner's own words, and has the button that sends it once they are there", async () => {
    await show([asked("q1")]);
    const field = card()!.querySelector<HTMLInputElement>("[data-own-answer]")!, row = () => card()!.querySelector("[data-card-frame-actions]");
    expect(row()).toBeNull();
    await type(field, "7070");
    expect(buttons()).toEqual([t("chat-interactions.send_answer")]);
    await type(field, " ");
    expect(row()).toBeNull();
    await type(field, "7070");
    await click(row()!.querySelector("button"));
    expect(sent()).toMatchObject([["/interactions/q1/resolve", { answers: { "Which port?": "7070" } }]]);
    expect([echo(), dock()]).toEqual([["Which port?7070"], null]);
  });

  it("asks an Agent's several questions one after another, with a button only for ticks and own words: a choice goes on by itself", async () => {
    const [port, parts] = [{ question: "Which port?", options: [{ label: "8080" }, { label: "9090" }] }, { question: "Which parts?", multi_select: true, options: [{ label: "Pages" }, { label: "Retries" }] }];
    await show([asked("q1", { questions: [port, parts, { ...port, question: "And then?" }] })]);
    const on = async () => { await act(async () => { vi.advanceTimersByTime(380); }); await settle(); };
    await click(choice("9090"));
    expect([shown(), buttons()]).toEqual(["Which port?", []]);
    await on();
    expect([shown(), buttons()]).toEqual(["Which parts?", []]);
    await click(choice("Pages"));
    expect(buttons()).toEqual([t("chat-interactions.next_question")]);
    await click([...card()!.querySelectorAll("button")].find((b) => b.textContent === t("chat-interactions.next_question")));
    expect([shown(), buttons()]).toEqual(["And then?", []]);
    // the last of them does not send the others along unasked
    await click(choice("8080"));
    expect([buttons(), writes]).toEqual([[t("chat-interactions.send_answer")], []]);
  });

  it("has no button for a terminal's question either before one of its answers is chosen", async () => {
    await show([asked("screen", { kind: "screen", questions: undefined, dialog: { question: "Go on?", rev: "r1", options: [{ key: "1", label: "Yes" }, { key: "2", label: "No" }] } } as Partial<Interaction>)]);
    expect([shown(), buttons()]).toEqual(["Go on?", []]);
    await click(choice("Yes"));
    expect(buttons()).toEqual([t("chat-interactions.send_answer")]);
  });

  it("folds to one line on Esc or its button, gives the message box the keyboard, and keeps the words half written", async () => {
    decisions = [question("one")];
    await show();
    await click(byId("decision-custom-option"));
    expect(byId("decision-submit")).toBeNull();
    await type(ownWords(), "After lunch");
    await press("Escape");
    expect(mode()).toBe("folded");
    expect(dock()!.textContent).toBe(t("decisions.waiting", { count: 1 }));
    expect(document.activeElement).toBe(composer());
    // folded, it takes no key
    act(() => composer().blur());
    await press("1", document.body);
    expect(writes).toEqual([]);
    await click(dock());
    expect(ownWords().value).toBe("After lunch");
    await click(byId("decision-submit"));
    expect(sent()).toEqual([["/decisions/one/resolve", { action_id: "__custom__", custom_text: "After lunch", expected_state_hash: "v1" }]]);
    await sealSeen();
    // the next question is not folded for this one
    decisions = [question("two")];
    await changed();
    await click(dock()!.querySelector(`[aria-label="${t("decisions.fold")}"]`));
    expect(mode()).toBe("folded");
    decisions = [];
    await changed();
    decisions = [question("three")];
    await changed();
    expect(mode()).toBe("one");
  });

  it("is one line while a phone's keyboard is up", async () => {
    decisions = [question("one")];
    await show();
    await draw(true);
    expect(mode()).toBe("folded");
    await draw(false);
    expect(mode()).toBe("one");
  });

  it("comes back to the tray with its choice and the reason where the hub refuses the answer, and goes again", async () => {
    decisions = [question("one")];
    let finish!: (response: Response) => void;
    answer = () => new Promise((resolve) => { finish = resolve; });
    await show();
    await click(choice("Tomorrow"));
    expect([dock(), echo()]).toEqual([null, ["Pick a day for oneTomorrow"]]);
    await act(async () => finish(Response.json({ error: "changed", code: "decision_state_changed" }, { status: 409 })));
    await settle();
    expect(dock()!.querySelector("[data-decision-item-error]")!.textContent).toBe(t("decisions.changed"));
    expect([choice("Tomorrow").getAttribute("aria-pressed"), echo()]).toEqual(["true", []]);
    answer = undefined;
    await click(byId("decision-submit"));
    expect([dock(), echo(), sent().length]).toEqual([null, ["Pick a day for oneTomorrow"], 2]);
  });

  // One more Enter, or one held down, is the likeliest key after an answer: whatever comes next must not take it as its own.
  const stuck = (reason: "interrupted" | "failed_start") => work("stuck", "Archive the logs", { start_error: reason === "failed_start" ? "No such folder" : undefined,
    view: { phase: "needs_you", section: "needs_you", reason, rank: 0, since: at, next_actor: "owner", action_policy_version: 1, asks: [{ id: "a", kind: "retry" }] } } as unknown as Partial<Todo>);
  it.each<[string, () => void]>([
    ["another decision", () => { decisions = [question("next")]; }],
    ["work that was interrupted", () => { todos = [stuck("interrupted")]; }],
    ["work that did not start", () => { todos = [stuck("failed_start")]; }],
    ["an assistant that asks to be paired", () => { pairings = [{ peer_id: "p", name: "Partner", state: "pending_approval", requested_at: at, expires_at: "2099-01-01T00:00:00Z" } as A2APairingRequest]; }],
    ["an Agent that asks for permission", () => { act(() => { Object.assign(getState(), { interactions: [asked("allow", { kind: "permission", questions: undefined, tool_name: "Bash", tool_input: { command: "make" } } as Partial<Interaction>)] }); applyCompleteSessions([{ ...agent }]); }); }],
  ])("answered by key, gives the keyboard to the next one, where one more Enter does nothing: %s", async (_, next) => {
    decisions = [question("one")];
    await show();
    act(() => choice("Today").focus());
    answer = () => { decisions = []; next(); return Response.json({}); };
    await press("Enter");
    await press("Enter");
    await press("Enter", document.activeElement!, { repeat: true });
    expect(writes).toHaveLength(1);
    if (todos.length) await act(() => refresh());
    await act(async () => { window.dispatchEvent(new Event(A2A_PAIRING_CHANGED)); });
    await sealSeen();
    expect(card()!.querySelector("[data-card-frame]")).not.toBeNull();
    expect(shown()).not.toContain("for one");
    const sofar = writes.length;
    await press("Enter");
    await press("Enter", document.activeElement!, { repeat: true });
    expect(writes).toHaveLength(sofar);
  });
});

describe("a question that ran out", () => {
  const late = () => card()!.textContent!.includes(t("chat-interactions.late"));
  const accepted = (id: string, answers: Record<string, string>) => [`/todos/todo_ask_${id}/accept`, { asked_at: at, answers }];

  it("is a question like any other: numbered, sent by a click or its digit, and in Main at once. It says that nobody waits any more", async () => {
    todos = [ranOut("a", "Which way?")];
    await show();
    expect([shown(), late(), [...card()!.querySelectorAll("[data-choice-mark]")].map((mark) => mark.textContent), buttons()]).toEqual(["Which way?", true, ["1", "2", "3"], []]);
    // its to-do is named by the question, which stands right under it
    expect(dock()!.querySelector("[data-need-source]")).toBeNull();
    todos = [];
    await press("2", document.body);
    expect(sent()).toEqual([accepted("a", { "Which way?": "Everywhere" })]);
    expect([echo(), dock()]).toEqual([["Which way?Everywhere"], null]);
  });

  it("takes one more press where the answer cannot be undone", async () => {
    todos = [ranOut("a", "Which way?", { final: true })];
    await show();
    expect(card()!.textContent).toContain(t("chat-interactions.late_final"));
    await click(choice("Canary"));
    expect([writes, buttons()]).toEqual([[], [t("decisions.send_confirm")]]);
    todos = [];
    await click(card()!.querySelector("[data-card-frame-actions] button"));
    expect(sent()).toEqual([accepted("a", { "Which way?": "Canary" })]);
    expect(dock()).toBeNull();
  });

  it("is sent with the others from the foot", async () => {
    todos = [ranOut("a", "Which way?")];
    decisions = [question("one")];
    await show();
    for (const seg of [0, 1]) { await click(segments()[seg]); await choose(shown() === "Which way?" ? "Canary" : "Today"); }
    expect(send().textContent).toBe(t("decisions.send_all", { count: 2 }));
    todos = [];
    await click(send());
    expect(sent().map(([path]) => path).sort()).toEqual(["/decisions/batch-resolve", "/todos/todo_ask_a/accept"]);
    expect(echo().sort()).toEqual(["Pick a day for oneToday", "Which way?Canary"]);
  });

  it("comes back with its choice and the reason where the answer does not get through, and goes again", async () => {
    todos = [ranOut("a", "Which way?")];
    answer = (path) => path.endsWith("/accept") ? Response.json({ error: "unavailable" }, { status: 503 }) : undefined;
    await show();
    await click(choice("Canary"));
    const note = () => card()!.querySelector<HTMLElement>("[data-answer-failed]")!;
    expect([choice("Canary").getAttribute("aria-pressed"), note().textContent, echo()])
      .toEqual(["true", t("chat-interactions.not_delivered") + t("ui-errornotice.details") + t("app.retry"), []]);
    await click(note().querySelector("button[aria-expanded]"));
    expect(note().querySelector("[data-error-details]")!.textContent).toBe(t("lib-api.hub_unavailable"));
    answer = undefined;
    todos = [];
    await click(byId("answer-retry"));
    expect(sent()).toHaveLength(2);
    expect(dock()).toBeNull();
  });

  it("leaves where somebody else has answered it meanwhile", async () => {
    todos = [ranOut("a", "Which way?")];
    await show();
    answer = (path) => path.endsWith("/accept") ? Response.json({ error: "handled" }, { status: 409 }) : undefined;
    const open = todos[0];
    vi.stubGlobal("fetch", ((real) => async (url: string, init?: RequestInit) => new URL(url, location.href).pathname.endsWith("/todos/todo_ask_a")
      ? Response.json({ todo: { ...open, done_at: at, answer_status: "recorded", ask: undefined, view: undefined } }) : real(url, init))(fetch));
    await click(choice("Canary"));
    await settle();
    expect([dock(), echo(), document.querySelector("[data-toast-tone]")?.textContent]).toEqual([null, [], expect.stringContaining(t("chat-interactions.already_answered"))]);
  });
});

describe("several, one at a time", () => {
  const three = () => { decisions = [question("one", { recommend: "o1" }), question("two", { recommend: "o1" }), question("three", { recommend: "o1" })]; };

  it("shows one card, chooses without sending, goes on to the next with no answer, and sends all of them in one request", async () => {
    three();
    await show();
    expect(mode()).toBe("deck");
    expect(dock()!.querySelectorAll("[data-decision]")).toHaveLength(1);
    expect(states()).toEqual(["*waits", "waits", "waits"]);
    await click(choice("Tomorrow"));
    // seen on its card first
    expect([shown(), choice("Tomorrow").getAttribute("aria-pressed"), ...states()]).toEqual(["Pick a day for one", "true", "*chosen", "waits", "waits"]);
    await goOn();
    expect([shown(), ...states()]).toEqual(["Pick a day for two", "chosen", "*waits", "waits"]);
    expect(send().textContent).toBe(t("decisions.send_chosen", { count: 1 }));
    // the primary press once it sends everything, and not before
    expect(send().className).not.toContain("bg-ink");
    // two digits in one go are for two questions
    await press("1", document.body);
    await press("2", document.body);
    expect(writes).toEqual([]);
    expect(states()).toEqual(["chosen", "chosen", "*chosen"]);
    expect([send().textContent, count()]).toEqual([t("decisions.send_all", { count: 3 }), t("decisions.chosen_of", { chosen: 3, total: 3 })]);
    expect(send().className).toContain("bg-ink");
    // the button that sends has the keyboard: one Enter confirms, one held down since the last choice does not
    expect(document.activeElement).toBe(send());
    await press("Enter", send(), { repeat: true });
    expect(writes).toEqual([]);
    await press("Enter");
    await sealSeen();
    expect(sent()).toEqual([["/decisions/batch-resolve", { items: [
      { id: "one", action_id: "o2", expected_state_hash: "v1" }, { id: "two", action_id: "o1", expected_state_hash: "v1" }, { id: "three", action_id: "o2", expected_state_hash: "v1" }] }]]);
    expect(dock()).toBeNull();
  });

  it("goes back to any of them by its piece of the line or the arrows, and takes one choice back or all", async () => {
    three();
    await show();
    await choose("Tomorrow");
    await click(segments()[0]);
    expect(choice("Tomorrow").getAttribute("aria-pressed")).toBe("true");
    await choose("Tomorrow");
    expect(states()).toEqual(["*waits", "waits", "waits"]);
    await press("ArrowRight", document.body);
    expect(shown()).toBe("Pick a day for two");
    await press("ArrowLeft", document.body);
    await press("ArrowLeft", document.body);
    expect(shown()).toBe("Pick a day for three");
    // changed later, it goes on to what still has no answer
    await choose("Today");
    expect(shown()).toBe("Pick a day for one");
    composer().focus();
    await press("ArrowRight", composer());
    expect(shown()).toBe("Pick a day for one");
    // where one stands is in the line itself, and in words for who cannot see it
    expect([count(), dock()!.querySelector("[data-tray-count]")!.className]).toEqual([t("decisions.chosen_of", { chosen: 1, total: 3 }), "sr-only"]);
    await click(byId("tray-clear"));
    expect([states(), queue().textContent, dock()!.querySelector("[data-tray-count]")]).toEqual([["*waits", "waits", "waits"], "1/3", null]);
    expect(writes).toEqual([]);
  });

  it("has a foot from the first choice to the last one taken back, and never a button that cannot be used", async () => {
    three();
    await show();
    const foot = () => dock()!.querySelector("[data-tray-foot]"), dead = () => [...dock()!.querySelectorAll<HTMLButtonElement>("button")].filter((b) => b.disabled);
    expect([foot(), dead()]).toEqual([null, []]);
    await choose("Today");
    expect([...foot()!.querySelectorAll("button")].map((b) => b.textContent)).toEqual([t("decisions.clear"), t("decisions.send_chosen", { count: 1 })]);
    await click(segments()[0]);
    await choose("Today");
    expect([foot(), dead()]).toEqual([null, []]);
  });

  /** A finger that goes down on the open card, moves by `x` and `y` and lets go. */
  const drag = async (x: number, y = 0, { ms = 400, pointerType = "touch" } = {}) => {
    const on = choice("Today"), start = performance.now();
    const at = (type: string, cx: number, cy: number, after: number) => {
      const e = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: cx, clientY: cy });
      Object.defineProperties(e, { pointerType: { value: pointerType }, pointerId: { value: 1 }, isPrimary: { value: true }, timeStamp: { value: start + after } });
      return on.dispatchEvent(e);
    };
    await act(async () => { at("pointerdown", 200, 200, 0); at("pointermove", 200 + x / 2, 200 + y / 2, ms / 2); at("pointermove", 200 + x, 200 + y, ms); });
    const aside = card()!.style.transform;
    await act(async () => { at("pointerup", 200 + x, 200 + y, ms + 10); at("click", 200 + x, 200 + y, ms + 12); });
    await settle();
    return aside;
  };

  it("follows a finger to the next question and back, and presses nothing as it is let go", async () => {
    three();
    await show();
    // the first ten pixels tell a swipe from a press
    expect([await drag(-120), shown()]).toEqual(["translateX(-110px)", "Pick a day for two"]);
    await drag(120);
    expect(shown()).toBe("Pick a day for one");
    // a short one that is fast goes too, a short slow one is back in its place
    await drag(-30, 0, { ms: 20 });
    expect(shown()).toBe("Pick a day for two");
    await drag(-30);
    expect([shown(), card()!.style.transform, states()]).toEqual(["Pick a day for two", "", ["waits", "*waits", "waits"]]);
    // up and down is the card's own way to scroll, and a mouse has the segments
    expect([await drag(-120, 160), shown()]).toEqual(["", "Pick a day for two"]);
    expect([await drag(-120, 0, { pointerType: "mouse" }), shown()]).toEqual(["", "Pick a day for two"]);
    expect(writes).toEqual([]);
  });

  it("is one card in one line of controls: no list, no mode to switch, nothing that answers for the owner", async () => {
    decisions = [question("one", { recommend: "o1" }), question("two", { recommend: "o1", risk_level: "high" }), question("three")];
    await show();
    expect(dock()!.querySelectorAll("[data-card-frame]")).toHaveLength(1);
    expect(dock()!.querySelector("ul, [role=list], input[type=checkbox], select, [role=radiogroup], [role=tablist]")).toBeNull();
    expect([...dock()!.querySelectorAll("header button")].map((b) => b.getAttribute("aria-label"))).toEqual([
      ...[1, 2, 3].map((n) => t("decisions.seg_waits", { n, title: `Pick a day for ${["one", "two", "three"][n - 1]}` })), t("decisions.queue", { n: 1, total: 3 }), t("decisions.fold")]);
    // what is recommended, or risky, is said in words and is never chosen by itself
    expect(states()).toEqual(["*waits", "waits", "waits"]);
    await click(segments()[1]);
    expect([choice("Today").dataset.recommended, choice("Today").getAttribute("aria-pressed")]).toEqual(["true", "false"]);
    expect(card()!.textContent).toContain(t("decisions.risk_high"));
  });

  it("sends the answered ones whenever asked, and the rest go on waiting", async () => {
    three();
    await show();
    await click(segments()[1]);
    await click(choice("Today"));
    await click(send());
    await sealSeen();
    expect(items().map(({ id }: { id: string }) => id)).toEqual(["two"]);
    expect(states()).toHaveLength(2);
    expect(decisions.map(({ id }) => id)).toEqual(["one", "three"]);
  });

  it("does not run on while an answer is written, and takes it with ⌘↩", async () => {
    three();
    await show();
    await click(byId("decision-custom-option"));
    const field = ownWords();
    await type(field, "Next week");
    expect([shown(), states()[0]]).toEqual(["Pick a day for one", "*chosen"]);
    await press("1", field);
    expect(field.value).toBe("Next week");
    await press("Enter", field, { metaKey: true });
    await goOn();
    expect(shown()).toBe("Pick a day for two");
    await click(send());
    expect(items()).toEqual([{ id: "one", action_id: "__custom__", custom_text: "Next week", expected_state_hash: "v1" }]);
  });

  it("leaves an approval to its own buttons, and is not through while one waits", async () => {
    decisions = [question("one")];
    await show([asked("allow", { kind: "permission", questions: undefined, tool_name: "Bash", tool_input: { command: "make" } } as Partial<Interaction>)]);
    expect(segments()).toHaveLength(2);
    await click(segments().find((seg) => seg.title.startsWith("Pick a day")));
    await choose("Today");
    // it is not one of those the foot sends
    expect(send().textContent).toBe(t("decisions.send_chosen", { count: 1 }));
    // and the approval's own button stays the one primary press
    expect(send().className).not.toContain("bg-ink");
    await click(segments().find((seg) => !seg.title.startsWith("Pick a day")));
    await click([...card()!.querySelectorAll("button")].find((b) => b.textContent === t("chat-interactions.allow")));
    expect(sent()).toMatchObject([["/interactions/allow/resolve", { allow: true }]]);
  });

  it("numbers the answers to an Agent's question like Main's own, and the owner's own words after them", async () => {
    decisions = [question("one")];
    await show([asked("q1")]);
    if (shown() !== "Which port?") await press("ArrowRight", document.body);
    const marks = () => [...card()!.querySelectorAll("[data-choice-mark]")].map((mark) => mark.textContent);
    expect(marks()).toEqual(["1", "2", "3"]);
    wait();
    await press("3", document.body);
    const own = card()!.querySelector<HTMLInputElement>("[data-own-answer]")!;
    expect(document.activeElement).toBe(own);
    await type(own, "7070");
    // chosen: its digit is a tick now
    expect([marks(), send().textContent]).toEqual([["1", "2", ""], t("decisions.send_chosen", { count: 1 })]);
  });

  it("sends an Agent's question beside the decisions", async () => {
    decisions = [question("one")];
    await show([asked("q1")]);
    for (const seg of [0, 1]) { await click(segments()[seg]); await choose(shown() === "Which port?" ? "9090" : "Today"); }
    await click(send());
    expect(sent().map(([path]) => path).sort()).toEqual(["/decisions/batch-resolve", "/interactions/q1/resolve"]);
  });
});

describe("one card slides to the next", () => {
  let moves: { el: HTMLElement; frames: Keyframe[]; ms: unknown; done: () => void }[];
  beforeEach(() => {
    moves = [];
    Element.prototype.animate = function (this: HTMLElement, frames, options) {
      let done!: () => void;
      const finished = new Promise<void>((resolve) => { done = resolve; });
      moves.push({ el: this, frames: frames as Keyframe[], ms: (options as KeyframeAnimationOptions).duration, done });
      return { finished } as unknown as Animation;
    };
    decisions = [question("one"), question("two"), question("three")];
  });
  afterEach(() => { delete (Element.prototype as Partial<Element>).animate; });
  const leaving = () => dock()!.querySelector<HTMLElement>(".ck-gone");
  /** Which way the two cards went: from where the new one came, and to where the old one goes. */
  const way = () => ({ came: moves.find(({ el }) => el === card())?.frames[0].transform, went: moves.find(({ el }) => el === leaving())?.frames.at(-1)!.transform });

  it("on by itself once a choice was seen, the old one out to the left as the new one comes from the right, and back the other way round", async () => {
    await show();
    // the first one is simply there
    expect(moves).toEqual([]);
    await click(choice("Tomorrow"));
    expect([moves, shown()]).toEqual([[], "Pick a day for one"]);
    await goOn();
    expect([shown(), way()]).toEqual(["Pick a day for two", { came: "translateX(24px)", went: "translateX(-24px)" }]);
    expect(new Set(moves.map(({ ms }) => ms))).toEqual(new Set([220]));
    // the cards move by transform and opacity alone; the deck takes the height of the new one meanwhile
    const cards = moves.filter(({ el }) => !el.matches(".ck-deck"));
    expect(new Set(cards.flatMap(({ frames }) => frames.flatMap((frame) => Object.keys(frame))))).toEqual(new Set(["opacity", "transform"]));
    // the one that leaves is a picture: not pressed, not read, not found, and gone at the end
    const old = leaving()!;
    expect([old.inert, old.getAttribute("aria-hidden"), old.textContent!.includes("for one"), dock()!.querySelectorAll("[data-open-need]").length]).toEqual([true, "true", true, 1]);
    await act(async () => moves.find(({ el }) => el === old)!.done());
    expect(leaving()).toBeNull();
    for (const [step, came] of [[() => press("ArrowLeft", document.body), "translateX(-24px)"], [() => click(segments()[2]), "translateX(24px)"], [() => click(segments()[0]), "translateX(-24px)"]] as const) {
      await act(async () => moves.forEach(({ done }) => done()));
      moves = [];
      await step();
      expect(way().came).toBe(came);
    }
  });

  it("answers the card that shows, whatever is still on its way out", async () => {
    await show();
    await press("1", document.body);
    await press("2", document.body);
    await goOn();
    expect(shown()).toBe("Pick a day for three");
    await press("1", document.body);
    await click(send());
    expect(items().map(({ action_id }: { action_id: string }) => action_id)).toEqual(["o1", "o2", "o1"]);
  });

  it("does not slide out of the fold, nor where motion is reduced", async () => {
    await show();
    await press("Escape", document.body);
    await click(dock());
    expect([leaving(), moves]).toEqual([null, []]);
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: /fine|reduced-motion/.test(query), media: query, addEventListener() {}, removeEventListener() {} }));
    await press("ArrowRight", document.body);
    expect([shown(), leaving(), moves]).toEqual(["Pick a day for two", null, []]);
  });
});

describe("under words that are being read", () => {
  let moves: { el: HTMLElement; frames: Keyframe[]; done: () => void }[], watched: { el: Element; told: () => void; by: object }[];
  beforeEach(() => {
    moves = [];
    watched = [];
    Element.prototype.animate = function (this: HTMLElement, frames) {
      let done!: () => void;
      const finished = new Promise<void>((resolve) => { done = resolve; });
      moves.push({ el: this, frames: frames as Keyframe[], done });
      return { finished, cancel() {} } as unknown as Animation;
    };
    vi.stubGlobal("ResizeObserver", class {
      told: () => void;
      constructor(told: () => void) { this.told = told; }
      observe(el: Element) { watched.push({ el, told: this.told, by: this }); }
      unobserve() {}
      disconnect() { watched = watched.filter(({ by }) => by !== this); }
    });
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(100);
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) { return new DOMRect(0, 0, 700, this.matches(".ck-tray") ? this.localName === "button" ? 36 : 240 + 44 * this.querySelectorAll(".ck-write").length + 40 * this.querySelectorAll("[data-card-frame-actions]").length + 52 * this.querySelectorAll("[data-proof-waits], [data-proof] [data-turn-images]").length : 0); });
  });
  afterEach(() => { delete (Element.prototype as Partial<Element>).animate; });
  /** The heights the tray goes through. */
  const heights = () => moves.filter(({ el }) => el.matches("[data-decision-dock]")).map(({ frames }) => frames.map(({ height }) => height));
  const landed = async () => { for (let i = 0; i < 3; i++) await act(async () => { moves.forEach(({ done }) => done()); vi.advanceTimersByTime(500); resized(dock()); }); };
  const resized = (el: Element | null) => watched.filter((one) => one.el === el).forEach(({ told }) => told());
  const frame = () => act(async () => { await new Promise((r) => requestAnimationFrame(r)); });

  it("what waited as the chat was opened stands, what comes later comes from nothing, and it folds to its one line", async () => {
    decisions = [question("one")];
    await show();
    expect(heights()).toEqual([["0px", "240px"]]);
    await landed();
    moves = [];
    // back from another page the question is there with the chat
    opening++;
    await draw();
    expect([shown(), heights()]).toEqual(["Pick a day for one", []]);
    await press("Escape", document.body);
    expect(heights()).toEqual([["240px", "36px"]]);
    await landed();
    await click(dock());
    expect(heights().at(-1)).toEqual(["36px", "240px"]);
    decisions = [];
    await changed();
    await frame();
    await landed();
    moves = [];
    decisions = [question("two")];
    await changed();
    expect(heights()).toEqual([["0px", "240px"]]);
  });

  it("keeps the title and the buttons of a card taller than the tray where they are, each on the card's own ground, with a line where something is behind it", async () => {
    const style = document.head.appendChild(document.createElement("style"));
    onTestFinished(() => style.remove());
    style.textContent = readFileSync(join(__dirname, "cockpit.css"), "utf8");
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) { return this.matches("[data-card-frame-head]") ? 28 : this.matches("[data-card-frame-actions]") ? 52 : 100; });
    decisions = [question("one", { risk_level: "high" })];
    await show([asked("allow", { kind: "permission", questions: undefined, tool_name: "Bash", tool_input: { command: "make\n".repeat(40) } } as Partial<Interaction>)]);
    for (const title of [t("chat-interactions.permission_title", { tool: "Bash" }), "Pick a day for one"]) {
      if (shown() !== title) await press("ArrowRight", document.body);
      if (title.startsWith("Pick")) { decisions = [question("one", { risk_level: "high" })]; act(() => { Object.assign(getState(), { interactions: [] }); applyCompleteSessions([{ ...agent }]); }); await changed(); await click(choice("Today")); }
      const [head, row] = ["head", "actions"].map((part) => card()!.querySelector<HTMLElement>(`[data-card-frame-${part}]`)!);
      for (const part of [head, row]) expect([title, getComputedStyle(part).position, getComputedStyle(part).background]).toEqual([title, "sticky", "var(--card)"]);
      expect([shown(), card()!.style.getPropertyValue("--head"), card()!.style.getPropertyValue("--row")]).toEqual([title, "28px", "52px"]);
      Object.defineProperties(card()!, { scrollHeight: { value: 900 }, clientHeight: { value: 342 } });
      const lines = [];
      for (const top of [0, 200, 558]) {
        card()!.scrollTop = top;
        card()!.dispatchEvent(new Event("scroll"));
        lines.push([card()!.hasAttribute("data-over"), card()!.hasAttribute("data-under")]);
      }
      expect(lines).toEqual([[false, true], [true, true], [true, false]]);
      // at its end there is nothing more, whatever a card on an Agent's page would measure of its own
      row.toggleAttribute("data-cut", true);
      expect(getComputedStyle(row).boxShadow).toBe("");
      card()!.toggleAttribute("data-under", true);
      expect(getComputedStyle(row).boxShadow).toBe("inset 0 1px 0 var(--line)");
    }
  });

  it("glides as the field for the owner's own words opens and as the button comes with the first of them, and is simply higher with a line more", async () => {
    decisions = [question("one")];
    await show();
    await landed();
    moves = [];
    await click(byId("decision-custom-option"));
    await landed();
    await type(ownWords(), "Next week");
    await landed();
    await type(ownWords(), "Next week, or the one after");
    await type(ownWords(), "");
    expect([byId("decision-submit"), heights()]).toEqual([null, [["240px", "284px"], ["284px", "324px"], ["324px", "284px"]]]);
  });

  it("glides when a light task card resolves its proof strip, both mid-growth and after settling, without jumping on tile swap", async () => {
    onTestFinished(() => resetPathPresence());
    const proofOf = (id: string, light = false) => work(id, `Task ${id}`, {
      light,
      agents: [{ machine_id: "mac", session_id: "s1", linked_at: at, cwd: "/w" }],
      supervision: { supervisor: "main", done_when: ["It ships"], ...(!light && { criteria: [{ criterion: "It ships", state: "met", by: "agent:mac/s1", evidence: "shots /w/home.png /w/dark.png" }] }) },
    });
    let resolveDetail!: (response: Response) => void;
    let resolveStat!: (response: Response) => void;
    const hub = globalThis.fetch;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      const u = new URL(url, location.href);
      if (/\/todos\/p_cold_\w+$/.test(u.pathname)) return new Promise<Response>((resolve) => { resolveDetail = resolve; });
      if (u.pathname.endsWith("/stat")) return new Promise<Response>((resolve) => { resolveStat = resolve; });
      return hub(url, init);
    });

    // 1. Settled tray: detail resolves later and mounts [data-proof-waits], then stat swaps it for [data-proof] [data-turn-images]
    todos = [proofOf("p_cold_settled", true)];
    decisions = [question("cold1", {}, { todo_id: "p_cold_settled" })];
    await show();
    expect(heights()).toEqual([["0px", "240px"]]);
    await landed();
    moves = [];
    await act(async () => { resolveDetail(Response.json({ todo: proofOf("p_cold_settled") })); });
    await settle();
    expect(card()!.querySelector("[data-proof-waits]")).not.toBeNull();
    resized(dock());
    expect(heights()).toEqual([["240px", "292px"]]);
    await landed();
    moves = [];
    await act(async () => { await vi.advanceTimersByTimeAsync(60); });
    await act(async () => { resolveStat(Response.json({ stats: ["/w/home.png", "/w/dark.png"].map((path) => ({ path, kind: "file", size: 9 })) })); });
    await settle();
    expect(card()!.querySelector("[data-proof] [data-turn-images]")).not.toBeNull();
    resized(dock());
    // waits -> tiles keeps the same shape and height: zero extra growth animation
    expect(heights()).toEqual([]);

    // 2. Mid-flight arrival with stat already cached: [data-proof] [data-turn-images] mounts directly during initial 0 -> 240px glide
    decisions = [];
    await changed();
    await frame();
    await landed();
    moves = [];
    let midHeight: number | undefined;
    const baseRect = vi.mocked(Element.prototype.getBoundingClientRect).getMockImplementation()!;
    vi.mocked(Element.prototype.getBoundingClientRect).mockImplementation(function (this: Element) {
      if (midHeight !== undefined && this.matches(".ck-tray")) return new DOMRect(0, 0, 700, midHeight);
      return baseRect.call(this);
    });
    todos = [proofOf("p_cold_mid", true)];
    decisions = [question("cold2", {}, { todo_id: "p_cold_mid" })];
    await act(() => refresh());
    await changed();
    expect(heights()).toEqual([["0px", "240px"]]);
    // frame painted mid-way through initial growth
    midHeight = 140;
    resized(dock());
    midHeight = undefined;
    // detail arrives while initial growth is still running; cached stat renders [data-proof] [data-turn-images] directly
    await act(async () => { resolveDetail(Response.json({ todo: proofOf("p_cold_mid") })); });
    await settle();
    expect(card()!.querySelector("[data-proof] [data-turn-images]")).not.toBeNull();
    resized(dock());
    expect(heights()).toEqual([["0px", "240px"], ["140px", "292px"]]);
  });

  it("keeps the words being written in sight as they grow, and as a phone's keyboard takes the room", async () => {
    decisions = [question("one")];
    await show();
    await click(byId("decision-custom-option"));
    ownWords().focus();
    Object.defineProperty(card(), "scrollHeight", { value: 400 });
    for (const el of [card(), card()!.querySelector("[data-card-frame]")]) {
      card()!.scrollTop = 0;
      resized(el);
      expect(card()!.scrollTop).toBe(400);
    }
    // an Agent's question has its line for them at the end too, and a form a field anywhere
    decisions = [];
    act(() => { Object.assign(getState(), { interactions: [asked("q1")] }); applyCompleteSessions([{ ...agent }]); });
    await changed();
    card()!.querySelector<HTMLInputElement>("[data-own-answer]")!.focus();
    Object.defineProperty(card(), "scrollHeight", { value: 400 });
    resized(card());
    expect(card()!.scrollTop).toBe(400);
    const field = card()!.querySelector("[data-card-frame]")!.appendChild(document.createElement("input")), brought = vi.fn();
    field.scrollIntoView = brought;
    field.focus();
    card()!.scrollTop = 0;
    resized(card());
    expect([card()!.scrollTop, brought.mock.calls]).toEqual([0, [[{ block: "nearest" }]]]);
    field.remove();
    // read, not written, it stays where the owner has scrolled it
    card()!.scrollTop = 0;
    resized(card());
    expect(card()!.scrollTop).toBe(0);
  });

  it("goes on to the next of an Agent's own questions as it does to the next one", async () => {
    await show([asked("q1", { questions: [{ question: "Which port?", options: [{ label: "8080" }] }, { question: "Which parts?", multi_select: true, options: [{ label: "Pages" }] }] })]);
    await landed();
    moves = [];
    // as high as it is wide open: only another question makes it glide
    vi.mocked(Element.prototype.getBoundingClientRect).mockImplementation(function (this: Element) { return new DOMRect(0, 0, 700, this.matches(".ck-tray") ? this.textContent!.includes("Which parts?") ? 300 : 280 : 0); });
    resized(dock());
    await click(choice("8080"));
    expect(heights()).toEqual([]);
    await act(async () => { vi.advanceTimersByTime(380); });
    await settle();
    expect([shown(), heights()]).toEqual(["Which parts?", [["280px", "300px"]]]);
  });

  it("one that comes while the answer before it is still on its way waits until that card has landed", async () => {
    decisions = [question("one")];
    await show();
    await click(choice("Tomorrow"));
    expect([dock(), document.querySelectorAll(".ck-fly").length]).toEqual([null, 1]);
    moves = moves.filter(({ el }) => el.matches(".ck-fly, [data-chat-dock]"));
    decisions = [question("two")];
    await changed();
    expect(dock()).toBeNull();
    await landed();
    await settle();
    expect([shown(), document.querySelector(".ck-fly"), heights()]).toEqual(["Pick a day for two", null, [["0px", "240px"]]]);
  });

  it("one that the list takes away lifts off where it shows, alone or beside others, and Main shows no receipt", async () => {
    const plates = () => [...document.querySelectorAll(".ck-fly")].map((plate) => [plate.textContent!.match(/Pick a day for (one|two|three)/)?.[0], moves.find(({ el }) => el === plate)?.frames.at(-1)]);
    const gone = { opacity: 0, transform: "translateY(-16px) scale(.96)" };
    decisions = [question("one"), question("two"), question("three")];
    await show();
    await landed();
    // one that does not show has nothing to lift
    decisions = [question("one"), question("three")];
    await changed();
    expect([shown(), plates()]).toEqual(["Pick a day for one", []]);
    decisions = [question("three")];
    await changed();
    expect([shown(), plates()]).toEqual(["Pick a day for three", [["Pick a day for one", gone]]]);
    await landed();
    moves = [];
    decisions = [];
    await changed();
    await frame();
    expect([dock(), plates(), echo()]).toEqual([null, [["Pick a day for three", gone]], []]);
  });

  it("one that comes while others wait joins them at once, whatever is on its way", async () => {
    decisions = [question("one"), question("two")];
    await show();
    await click(segments()[0]);
    await click(choice("Today"));
    await click(send());
    expect(shown()).toBe("Pick a day for two");
    decisions = [question("two"), question("three")];
    await changed();
    expect(segments()).toHaveLength(2);
  });
});

describe("a part of them does not arrive", () => {
  it("the ones that did leave, the others stay with their choice and the reason", async () => {
    decisions = ["sent", "moved", "late", "rest"].map((id) => question(id, { recommend: "o1" }));
    refused = { moved: "decision_state_changed", late: "decision_not_pending" };
    await show();
    for (let i = 0; i < 4; i++) await press("1", document.body);
    const before = decisions.filter(({ id }) => id !== "late");
    answer = () => { decisions = before.map((d) => d.id === "moved" ? { ...d, state_hash: "v2" } : d); return undefined; };
    await click(send());
    await sealSeen();
    expect(items()).toHaveLength(4);
    expect(echo()).toEqual(["Pick a day for sentToday", "Pick a day for restToday"]);
    const told = async (words: string) => {
      await click(segments().find((seg) => seg.title.includes(words)));
      return card()!.querySelector("[data-decision-item-error]")?.textContent;
    };
    expect(segments().map((seg) => seg.title.replace("Pick a day for ", ""))).toEqual(["moved", "late"]);
    // the one that failed first is in front
    expect(shown()).toBe("Pick a day for moved");
    expect(await told("moved")).toBe(t("decisions.changed"));
    expect(choice("Today").getAttribute("aria-pressed")).toBe("true");
    // asked anew it is chosen anew: the old choice is shown and not sent by itself
    expect(send()).toBeNull();
    await click(choice("Today"));
    expect(await told("late")).toBe(t("decisions.not_pending"));
    expect(choice("Today").getAttribute("aria-pressed")).toBe("true");
    expect(choice("Today").disabled).toBe(true);
    expect(send().textContent).toBe(t("decisions.send_chosen", { count: 1 }));
    await click(card()!.querySelector("[data-testid=decision-dismiss]"));
    expect(mode()).toBe("one");
    expect(shown()).toBe("Pick a day for moved");
  });

  it("says only what stopped the last try", async () => {
    decisions = [question("one"), question("two")];
    await show();
    await press("1", document.body);
    await press("2", document.body);
    answer = () => Response.json({ error: "boom" }, { status: 500 });
    await click(send());
    await sealSeen();
    const note = () => card()!.querySelector<HTMLElement>("[data-decision-item-error]")!;
    expect(note().querySelector("button[aria-expanded]")).not.toBeNull();
    // refused for its own reason this time: what got in the way before is not said again
    answer = undefined;
    refused = { one: "decision_state_changed", two: "decision_state_changed" };
    await click(send());
    await sealSeen();
    expect([note().textContent, note().querySelector("button[aria-expanded]")]).toEqual([t("decisions.changed"), null]);
  });

  it("a request that does not get through wipes nothing: every choice waits for the next press", async () => {
    decisions = [question("one"), question("two")];
    await show();
    await press("1", document.body);
    await press("2", document.body);
    answer = () => Response.json({ error: "boom" }, { status: 500 });
    await click(send());
    await sealSeen();
    expect(states()).toEqual(["*chosen", "chosen"]);
    const note = () => card()!.querySelector<HTMLElement>("[data-decision-item-error]")!;
    expect(note().textContent).toBe(t("decisions.not_delivered") + t("ui-errornotice.details"));
    await click(note().querySelector("button[aria-expanded]"));
    expect(note().querySelector("[data-error-details]")!.textContent).toBe(t("lib-api.server_error"));
    answer = undefined;
    writes = [];
    await click(send());
    await sealSeen();
    expect(items()).toHaveLength(2);
    expect(dock()).toBeNull();
  });
});

describe("the keyboard", () => {
  it("stays in the message box while questions come, change and go", async () => {
    await show();
    const box = composer();
    act(() => box.focus());
    await type(box, "While we wait");
    act(() => box.setSelectionRange(3, 5));
    for (const next of [["one"], ["one", "two"], ["two"], ["two", "three", "four"], []]) {
      decisions = next.map((id) => question(id));
      await changed();
      expect(Boolean(dock())).toBe(next.length > 0);
      expect([document.activeElement, box.value, box.selectionStart, box.selectionEnd]).toEqual([box, "While we wait", 3, 5]);
    }
  });

  it("goes to a decision named elsewhere, out of the fold too, and leaves one that no longer waits to who asked", async () => {
    decisions = [question("one"), question("two")];
    await show();
    const name = async (id: string) => {
      const detail: FocusDecisionDetail = { id };
      await act(async () => { window.dispatchEvent(new CustomEvent(FOCUS_DECISION_EVENT, { detail })); });
      await settle();
      return detail.handled;
    };
    act(() => foldTray(true));
    await settle();
    expect(await name("two")).toBe(true);
    expect(shown()).toBe("Pick a day for two");
    expect(document.activeElement).toBe(card());
    expect(await name("odc_000000000000")).toBeUndefined();
    expect(await name("one")).toBe(true);
    expect([shown(), document.activeElement]).toEqual(["Pick a day for one", card()]);
  });
});

describe("the queue", () => {
  it.each([[0, "Pick a day for one", "comes in as the page loads: it is the one that opens"], [1000, "Pick up the parcel", "comes in later: the one that stood open keeps its place"]])("a more pressing question after %i ms", async (ms, opened) => {
    todos = [personal];
    await show();
    act(() => { vi.advanceTimersByTime(ms); });
    decisions = [question("one")];
    await changed();
    expect(segments().map((seg) => seg.title)).toEqual(["Pick a day for one", "Pick up the parcel"]);
    expect(segments().find((seg) => seg.getAttribute("aria-current"))!.title).toBe(opened);
  });

  it("keeps a half-typed answer to a task's question when another one comes in, and when another is opened", async () => {
    const round = new Date(Date.now() - 600_000).toISOString();
    todos = [ranOut("rollout", "Which way?", {}, round)];
    await show();
    const field = () => card()!.querySelector<HTMLInputElement>("[data-own-answer]");
    act(() => field()!.focus());
    await type(field()!, "one site first");
    act(() => { vi.advanceTimersByTime(1000); });
    pairings = [{ peer_id: "p1", name: "Desk", state: "pending_approval", requested_at: at, expires_at: new Date(Date.now() + 600_000).toISOString() } as unknown as A2APairingRequest];
    await act(async () => { window.dispatchEvent(new Event(A2A_PAIRING_CHANGED)); });
    await settle();
    expect(segments()).toHaveLength(2);
    expect([field()?.value, document.activeElement]).toEqual(["one site first", field()]);
    await click(segments()[0]);
    expect(field()).toBeNull();
    await click(segments()[1]);
    expect(field()?.value).toBe("one site first");
  });

  it("does not let a late empty response hide a newer question", async () => {
    await show();
    let finish!: (response: Response) => void;
    readDecisions = () => new Promise((resolve) => { finish = resolve; });
    await changed();
    readDecisions = () => Response.json({ decisions: [question("new")] });
    await changed();
    expect(shown()).toBe("Pick a day for new");
    await act(async () => finish(Response.json({ decisions: [] })));
    expect(shown()).toBe("Pick a day for new");
  });

  it("recovers a missed decision when the page becomes visible without a focus event", async () => {
    await show();
    decisions = [question("visible")];
    await act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
    await settle();
    expect(shown()).toBe("Pick a day for visible");
  });

  it("drops the previous manager's cards while loading and answers several on the selected manager", async () => {
    decisions = [question("one")];
    await show();
    let finish!: (response: Response) => void;
    readDecisions = () => new Promise((resolve) => { finish = resolve; });
    await act(async () => chooseManager("alternate"));
    expect(dock()).toBeNull();
    decisions = [question("other"), question("more")];
    await act(async () => finish(Response.json({ decisions })));
    await settle();
    wait();
    await press("1", document.body);
    await press("1", document.body);
    await click(send());
    expect(writes).toMatchObject([{ path: "/api/v1/decisions/batch-resolve", manager: "alternate" }]);
  });

  it("keeps the last good question on a read error, and the rail offers to read again", async () => {
    decisions = [question("one")];
    await show();
    readDecisions = () => Response.json({ error: "Queue unavailable" }, { status: 409 });
    await changed();
    expect(shown()).toBe("Pick a day for one");
    const error = rail().querySelector("[data-error-notice]")!;
    expect(error.textContent).toContain("Queue unavailable");
    expect(rail().textContent).not.toContain(t("cockpit.nothing_running"));
    readDecisions = () => Response.json({ decisions: [question("new")] });
    await click([...error.querySelectorAll("button")].find((b) => b.textContent === t("app.retry")));
    expect(rail().querySelector("[data-error-notice]")).toBeNull();
    expect(shown()).toBe("Pick a day for new");
  });

  it("asks nothing until every list it is made of was read, or had its time", async () => {
    let finish!: (response: Response) => void;
    todos = [personal];
    readDecisions = () => new Promise((resolve) => { finish = resolve; });
    await show();
    expect(dock()).toBeNull();
    await act(async () => { finish(Response.json({ decisions: [question("one")] })); });
    await settle();
    expect(segments()).toHaveLength(2);
  });

  it("connects or turns away a paired assistant where its request stands", async () => {
    pairings = [{ peer_id: "build-bot", name: "Build Helper", state: "pending_approval", requested_at: at, expires_at: "2099-01-01T00:00:00Z" } as A2APairingRequest];
    answer = () => { pairings = []; return Response.json({ id: "build-bot" }); };
    await show();
    expect(card()!.textContent).toContain(t("cockpit.need_pairing", { name: "Build Helper" }));
    await click(byId("needs-a2a-pairing-approve-build-bot"));
    expect(sent().map(([path]) => path)).toEqual(["/a2a/pairing-requests/build-bot/approve"]);
    expect(dock()).toBeNull();
  });

  it("counts one question once however many tasks list its Agent, and leaves out what is read-only or supervised", async () => {
    todos = [work("release", "Ship the release"), work("notes", "Write the notes"),
      { ...personal, view: { ...personal.view!, actions: undefined, attention: { state: "unavailable", reason: "unassigned", reason_code: "read_only", revision } } },
      { ...personal, id: "managed", origin: "main", supervision: { supervisor: "main" }, agents: [{ machine_id: "example", session_id: "worker", linked_at: at }] }];
    await show([asked("q1")]);
    expect([mode(), shown()]).toEqual(["one", "Which port?"]);
  });
});

describe("a reminder that is due", () => {
  const errand = () => dock()?.querySelector<HTMLElement>('[data-owner-task-action="errand"]') ?? null;
  const button = (scope: Element, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent === text)!;
  const footer = () => document.querySelector("[data-dialog-footer]")!;

  it.each(["dismiss", "complete"] as const)("confirms %s, blocks another submit, and leaves the tray before the list returns", async (action) => {
    todos = [personal];
    await show();
    const dismiss = action === "dismiss", label = t(dismiss ? "assistant-tasks.personal_dismiss" : "assistant-tasks.personal_complete"), confirm = dismiss ? t("assistant-tasks.personal_delete") : label;
    await click(button(errand()!, label));
    expect(document.querySelector("[data-dialog-body]")?.textContent).toContain(personal.title);
    let finish!: (response: Response) => void;
    answer = () => new Promise((resolve) => { finish = resolve; });
    const submit = button(footer(), confirm);
    await click(submit);
    await click(submit);
    expect(writes).toHaveLength(1);
    const why = `Refused to ${action}`;
    await act(async () => finish(Response.json({ error: why }, { status: 409 })));
    await settle();
    expect(document.body.textContent).toContain(why);
    if (!document.querySelector("[data-dialog-footer]")) await click(button(errand()!, label));
    const done = { ...personal, view: undefined, done_at: revision };
    answer = () => Response.json(dismiss ? { ok: true } : { todo: done });
    todos = dismiss ? [] : [done];
    await click(button(footer(), confirm));
    expect(writes.at(-1)).toMatchObject({ method: dismiss ? "DELETE" : "PATCH", path: "/api/v1/todos/errand", manager: personal.manager });
    expect(dock()).toBeNull();
  });

  it("joins the tray at its time and leaves it once put later, in its place on the rail all the while", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });
    onTestFinished(() => { vi.useRealTimers(); });
    const now = new Date("2026-11-10T09:00:00Z");
    vi.setSystemTime(now);
    const soon = new Date(+now + 1_000).toISOString();
    todos = [{ ...personal, remind_at: soon }];
    await show();
    const mark = () => rail().querySelector('[data-rail-zone=reminders] [data-rail-task="errand"] [data-mark]')?.getAttribute("data-mark");
    expect([dock(), mark()]).toEqual([null, "reminder"]);
    await act(async () => vi.advanceTimersByTimeAsync(1_000));
    await settle();
    expect([errand() !== null, mark()]).toEqual([true, "needs"]);
    answer = () => { const { view: _view, ...stored } = todos[0]; return Response.json({ todo: { ...stored, remind_at: writes.at(-1)!.body.remind_at, updated_at: soon } }); };
    await click(button(dock()!, t("cockpit.reminder_defer")));
    await click(button(document.body, t("cockpit.reminder_tomorrow")));
    expect(writes.at(-1)!.body).toEqual({ remind_at: new Date(2026, 10, 11, 9).toISOString() });
    expect([dock(), mark()]).toEqual([null, "reminder"]);
  });
});

describe("the place in the run", () => {
  /** The rows of the list the place in the run opens. */
  const rows = () => [...document.querySelectorAll<HTMLElement>("[role=menuitemradio]")];

  it("opens all of them, what holds up the most first, and goes to the one picked", async () => {
    todos = [work("held", "Ship it", { view: { ...work("held", "").view!, unblocks: [{ id: "x", title: "Docs" }, { id: "y", title: "Site" }] } })];
    decisions = [question("one"), question("two", {}, { todo_id: "held" }), question("three")];
    await show();
    expect([shown(), queue().textContent, queue().getAttribute("aria-label")]).toEqual(["Pick a day for two", "1/3", t("decisions.queue", { n: 1, total: 3 })]);
    await click(queue());
    expect(rows().map((row) => [row.textContent, row.getAttribute("aria-checked")])).toEqual([
      [`Pick a day for twoShip it · ${t("decisions.queue_unblocks", { count: 2 })}`, "true"], ["Pick a day for one", "false"], ["Pick a day for three", "false"]]);
    await click(rows()[2]);
    expect([rows().length, shown(), queue().textContent]).toEqual([0, "Pick a day for three", "3/3"]);
    expect(document.activeElement).toBe(queue());
    // chosen on its card, it says so in the list
    await choose("Today");
    await click(queue());
    expect([rows()[2].textContent, rows().map((row) => Boolean(row.querySelector("[data-queue-chosen]")))]).toEqual([`Pick a day for three${t("decisions.queue_chosen")}`, [false, false, true]]);
    // Esc puts the list away and leaves the tray open
    await press("Escape");
    expect([rows().length, mode()]).toEqual([0, "deck"]);
  });

  it("has no button for a single question", async () => {
    decisions = [question("one")];
    await show();
    expect([mode(), dock()!.querySelector("[data-tray-queue], [data-tray-count], [data-seg]")]).toEqual(["one", null]);
  });
});

describe("a worker's question left to Main", () => {
  const box = "mac/main";
  afterEach(() => { for (const { id } of getContexts(box)) removeContext(box, id); });
  const toMain = () => byId("tray-to-main");

  it("goes into Main's box as words with its task, unsent, and the tray makes way", async () => {
    todos = [work("held", "Ship it")];
    decisions = [question("one", {}, { todo_id: "held" })];
    await show();
    expect(toMain()!.textContent).toBe(t("cockpit.hand_to_main"));
    await click(toMain());
    const words = t("cockpit.hand_to_main_words", { question: "Pick a day for one" });
    expect([mode(), storedDraft(box), sent()]).toEqual(["folded", words, []]);
    expect(getContexts(box).map(({ kind, title, text, attrs }) => ({ kind, title, text, attrs }))).toEqual([{ kind: "context", title: "Ship it", text: "", attrs: { todo_id: "held" } }]);
    // it still waits: opened again and pressed again, nothing is in the box twice
    await click(dock());
    await click(toMain());
    expect([storedDraft(box), getContexts(box).length, shown()]).toEqual([words, 1, undefined]);
  });

  it("says a permission by what its Agent says it is for, never by the command it would run", async () => {
    todos = [work("held", "Ship it")];
    await show([{ id: "p1", machine_id: "mac", session_id: "s1", kind: "permission", created_at: at, tool_name: "Bash",
      tool_input: { command: "rm -rf /tmp/build", description: "Clear the build folder" } } as Interaction]);
    await click(toMain());
    expect(storedDraft(box)).toBe(t("cockpit.hand_to_main_words", { question: "Clear the build folder" }));
  });

  it("is offered for a worker's question alone: not Main's own, nor a reminder of the owner's, nor work that stopped", async () => {
    todos = [work("held", "Ship it"), personal, work("broken", "Archive the logs", { start_error: "No such folder", agents: [],
      view: { phase: "needs_you", section: "needs_you", reason: "failed_start", rank: 0, since: at, next_actor: "owner", action_policy_version: 1, asks: [{ id: "a", kind: "retry" }] } } as unknown as Partial<Todo>)];
    decisions = [question("one", {}, { todo_id: "held" }), question("two")];
    await show();
    const offered: unknown[] = [];
    for (let i = 0; i < segments().length; i++) {
      await click(segments()[i]);
      if (toMain()) offered.push(shown());
    }
    expect([segments().length, offered]).toEqual([4, ["Pick a day for one"]]);
  });
});

describe("a second opinion on the work, from the same control", () => {
  const box = "mac/main";
  afterEach(() => { for (const { id } of getContexts(box)) removeContext(box, id); });
  const toMain = () => byId("tray-to-main")!;
  const entries = () => [...document.querySelectorAll<HTMLButtonElement>("[role=menuitem]")];
  const pick = async (label: string) => { await click(toMain()); await click(entries().find((row) => row.textContent === label)); };
  /** A task with something to check, so that the control has two ways. */
  const checked = (patch: Partial<Todo> = {}) => work("held", "Ship it", { supervision: { supervisor: "main", done_when: ["It ships"] }, ...patch });
  const words = () => aboutTask(todos[0], t("cockpit.second_opinion_words"));
  const queued = () => (getState().outbox[outboxKey("mac", "main")] ?? []).map(({ state, text }) => [state, text]);
  const hubSays = (reply: () => Response | Promise<Response>) => { answer = (path) => path.endsWith("/messages") ? reply() : undefined; };
  const refusal = () => Response.json({ error: "The computer is away", delivered: "none" }, { status: 400 });

  it("is one control, not a button more: its first way puts the words in Main's box as before", async () => {
    todos = [checked()];
    decisions = [question("one", {}, { todo_id: "held" })];
    await show();
    expect([...dock()!.querySelectorAll("header button")].map((b) => b.getAttribute("data-testid") ?? b.getAttribute("aria-label") ?? b.textContent))
      .toEqual(["Ship it", "tray-to-main", t("decisions.fold")]);
    expect([toMain().textContent, toMain().getAttribute("aria-haspopup"), toMain().getAttribute("aria-expanded")]).toEqual([t("cockpit.hand_to_main"), "menu", "false"]);
    await click(toMain());
    expect([entries().map((row) => row.textContent), toMain().getAttribute("aria-expanded"), sent(), storedDraft(box)])
      .toEqual([[t("cockpit.draft_in_main"), t("cockpit.second_opinion")], "true", [], ""]);
    await click(entries()[0]);
    expect([entries(), mode(), storedDraft(box), sent()]).toEqual([[], "folded", t("cockpit.hand_to_main_words", { question: "Pick a day for one" }), []]);
  });

  it.each([
    ["a decision", () => { decisions = [question("one", {}, { todo_id: "held" })]; return []; }],
    ["a worker's permission", () => [{ id: "p1", machine_id: "mac", session_id: "s1", kind: "permission", created_at: at, tool_name: "Bash", tool_input: { command: "npm test" } } as Interaction]],
    // the question of a task that cannot be done as it is: its card's version is when it was asked, not when the task began to wait
    ["the task's own question", () => {
      const asked = ranOut("q", "Which way?", {}, revision);
      todos = [{ ...todos[0], view: asked.view, ask: { ...asked.ask!, outcome: "cannot" } }];
      return [];
    }],
  ])("sends the words at once and takes %s out of the tray", async (_kind, asks) => {
    todos = [checked()];
    await show(asks());
    expect(mode()).toBe("one");
    await pick(t("cockpit.second_opinion"));
    // to the letter what `aboutTask` says, and nothing left in the box for the owner to send
    expect([queued(), storedDraft(box), getContexts(box), dock()]).toEqual([[["sent", words()]], "", [], null]);
    expect(sent().map(([path, body]) => [path, body.text.replace(/(<\/?)\w+(-context)/g, "$1persona$2")])).toEqual([["/sessions/mac/main/messages", words()]]);
  });

  it("follows the card that shows: one name of whose it is and one control in the head, whichever it was before", async () => {
    todos = [checked(), work("plain", "Rename a file")];
    decisions = [question("one", {}, { todo_id: "held" }), question("two", {}, { todo_id: "plain" })];
    await show();
    const head = () => [...dock()!.querySelectorAll("header [data-need-source], header [data-testid=tray-to-main]")].map((b) => [b.textContent, b.getAttribute("aria-haspopup")]);
    const lead = t("cockpit.hand_to_main");
    expect(head()).toEqual([["Ship it", null], [lead, "menu"]]);
    await click(toMain());
    expect(entries()).toHaveLength(2);
    // to the next card, with the first one's list open: the list was that card's, and the head is the new one's
    await click(segments()[1]);
    expect([entries().length, head()]).toEqual([0, [["Rename a file", null], [lead, null]]]);
    await click(segments()[0]);
    expect(head()).toEqual([["Ship it", null], [lead, "menu"]]);
  });

  it("takes only the card it was asked on; the manager still asking it, it is back once the hub has had the words", async () => {
    todos = [checked()];
    decisions = [question("one", {}, { todo_id: "held" }), question("two")];
    await show();
    await pick(t("cockpit.second_opinion"));
    expect([mode(), shown()]).toEqual(["one", "Pick a day for two"]);
    await act(async () => { vi.advanceTimersByTime(5000); });
    await settle();
    expect([mode(), segments().map((seg) => seg.title)]).toEqual(["deck", ["Pick a day for one", "Pick a day for two"]]);
  });

  it("is back as it was where the words are refused, and goes again as that message", async () => {
    todos = [checked()];
    decisions = [question("one", {}, { todo_id: "held" })];
    await show();
    const before = dock()!.textContent;
    let arrive!: (reply: Response) => void;
    hubSays(() => new Promise((done) => { arrive = done; }));
    await pick(t("cockpit.second_opinion"));
    // gone before the hub has said anything
    expect(dock()).toBeNull();
    await act(async () => arrive(refusal()));
    await settle();
    expect([dock()!.textContent, queued()]).toEqual([before, [["failed", words()]]]);
    answer = undefined;
    await pick(t("cockpit.second_opinion"));
    expect([dock(), queued()]).toEqual([null, [["sent", words()]]]);
  });

  it("keeps the tray's digit keys to itself while its list is open", async () => {
    todos = [checked()];
    decisions = [question("one", {}, { todo_id: "held" })];
    await show();
    await click(toMain());
    wait();
    await press("1");
    expect([sent(), entries().length, shown()]).toEqual([[], 2, "Pick a day for one"]);
    await press("Escape");
    await press("1");
    expect([sent().map(([path]) => path), dock()]).toEqual([["/decisions/one/resolve"], null]);
  });

  it.each([
    ["nothing checked and nothing to show", {}, null],
    ["a pull request alone", { pr_url: "https://example.com/pull/3" }, "menu"],
  ])("offers it only where there is work to check: %s", async (_what, patch, haspopup) => {
    todos = [work("held", "Ship it", patch)];
    decisions = [question("one", {}, { todo_id: "held" })];
    await show();
    expect(toMain().getAttribute("aria-haspopup")).toBe(haspopup);
    if (haspopup) return;
    // the one press it was: the words go into Main's box, with no list on the way
    await click(toMain());
    expect([entries(), mode(), storedDraft(box)]).toEqual([[], "folded", t("cockpit.hand_to_main_words", { question: "Pick a day for one" })]);
  });
});

describe("a card about a task", () => {
  const SHOTS = ["/w/home.png", "/w/dark.png"];
  /** A task a supervisor checked, with pictures named where it was found done. */
  const proven = (id: string, patch: Partial<Todo> = {}) => work(id, `Task ${id}`, {
    agents: [{ machine_id: "mac", session_id: "s1", linked_at: at, cwd: "/w" }],
    supervision: { supervisor: "main", done_when: ["It ships"], criteria: [{ criterion: "It ships", state: "met", by: "agent:mac/s1", evidence: `截图 ${SHOTS.join(" ")}` }] }, ...patch });
  let reads: string[];
  beforeEach(() => {
    reads = [];
    const hub = globalThis.fetch;
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      const u = new URL(url, location.href), id = /\/todos\/(p\d+)$/.exec(u.pathname)?.[1];
      if (u.pathname.endsWith("/stat")) return Response.json({ stats: u.searchParams.get("paths")!.split("\n").map((path) => ({ path, kind: "file", size: 9 })) });
      if (!id) return hub(url, init);
      reads.push(id);
      return Response.json({ todo: proven(id) });
    });
  });
  afterEach(() => resetPathPresence());

  /** The paths a card names are asked about a moment after it shows. */
  const answered = async () => { for (let i = 0; i < 3; i++) { await act(async () => { await vi.advanceTimersByTimeAsync(60); }); await settle(); } };
  const tiles = () => [...card()!.querySelectorAll<HTMLButtonElement>("[data-turn-images] button")];
  const open = async (title: string) => {
    await click(segments().find((seg) => seg.title === title));
    await answered();
  };
  /** A finger that goes down on `on`, moves aside and lets go; how far the card went with it. */
  const swipe = async (on: Element, x = -160) => {
    const at = (type: string, cx: number, after: number) => {
      const e = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: cx, clientY: 200 });
      Object.defineProperties(e, { pointerType: { value: "touch" }, pointerId: { value: 1 }, isPrimary: { value: true }, timeStamp: { value: 1000 + after } });
      return on.dispatchEvent(e);
    };
    await act(async () => { at("pointerdown", 200, 0); at("pointermove", 200 + x / 2, 100); at("pointermove", 200 + x, 200); });
    const aside = card()!.style.transform;
    await act(async () => { at("pointerup", 200 + x, 210); });
    await settle();
    return aside;
  };

  it("says how its task stands over the question, with its pictures, and nothing for work that broke off", async () => {
    const broke = proven("p2", { view: { phase: "needs_you", section: "needs_you", reason: "failed_start", rank: 0, since: at, next_actor: "owner", action_policy_version: 1, asks: [{ id: "a", kind: "retry" }] } as unknown as Todo["view"] });
    todos = [proven("p1", { pr_url: "https://example.com/pull/3" }), broke];
    decisions = [question("ship", {}, { todo_id: "p1" })];
    await show();
    await open("Pick a day for ship");
    expect([card()!.querySelector("[data-proof-facts]")?.textContent?.includes("PR #3"), tiles().map((tile) => tile.getAttribute("aria-label"))]).toEqual([true, ["home.png", "dark.png"]]);
    // the strip stands over the card, which keeps its question
    expect(card()!.firstElementChild!.hasAttribute("data-proof")).toBe(true);
    await open(t("cockpit.need_not_started", { title: "Task p2" }));
    expect([card()!.getAttribute("data-need"), card()!.querySelector("[data-proof]")]).toEqual(["task_action", null]);
  });

  it("stays on its card when a finger goes aside on a tile, or in the viewer the tile opened", async () => {
    todos = [proven("p3")];
    decisions = [question("ship", {}, { todo_id: "p3" }), question("other")];
    await show();
    await open("Pick a day for ship");
    expect([await swipe(tiles()[0]), shown()]).toEqual(["", "Pick a day for ship"]);
    await click(tiles()[0]);
    const viewer = document.body.querySelector<HTMLElement>("[role=dialog][aria-modal=true] img")!;
    expect([await swipe(viewer), shown()]).toEqual(["", "Pick a day for ship"]);
    // the same way on the words of the card goes on to the next
    await press("Escape");
    expect([await swipe(choice("Today")), shown()]).toEqual(["translateX(-150px)", "Pick a day for other"]);
  });

  it("is left out while the column beside it shows that task's page", async () => {
    todos = [proven("p4")];
    decisions = [question("ship", {}, { todo_id: "p4" })];
    await refresh();
    act(() => { Object.assign(getState(), { conn: "online" }); applyCompleteSessions([agent]); });
    const beside = async (stands: boolean) => {
      await act(async () => root.render(<RailContext.Provider value={{ shown: true, stands, floating: false, toggle: () => {}, show: () => {}, openTerminal: () => {} }}><MissionProvider>
        <div data-chat-dock><ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={{ compactDock: false, short: false, keyboard: false, cardField: false, dismissKeyboard: () => {} }} /></div>
      </MissionProvider></RailContext.Provider>));
      await answered();
    };
    await beside(true);
    expect(card()!.querySelector("[data-proof]")).not.toBeNull();
    await act(async () => turnColumn({ id: "p4", title: "Task p4" }));
    expect(card()!.querySelector("[data-proof]")).toBeNull();
    // folded to its strip the column shows no page
    await beside(false);
    expect(card()!.querySelector("[data-proof]")).not.toBeNull();
  });

  it("reads the tasks of the asks behind the open one ahead, so that each comes whole", async () => {
    todos = [proven("p5", { light: true }), proven("p6", { light: true })];
    decisions = [question("ship", {}, { todo_id: "p5" }), question("next", {}, { todo_id: "p6" })];
    await show();
    await answered();
    expect([...reads].sort()).toEqual(["p5", "p6"]);
    await open(shown() === "Pick a day for ship" ? "Pick a day for next" : "Pick a day for ship");
    // there at once, with no second read
    expect([tiles().length, reads.length]).toEqual([2, 2]);
  });
});

describe("batch handing plain questions to Main from QueuePeek (W3-1 security redlines)", () => {
  const box = "mac/main";
  afterEach(() => { for (const { id } of getContexts(box)) removeContext(box, id); });
  const batchItem = () => [...document.querySelectorAll<HTMLButtonElement>("[role=menuitem]")].find((el) => el.textContent?.includes(t("decisions.hand_many_to_main", { count: 0 }).replace("0", "").trim().slice(0, 4)));

  it("strictly excludes permissions, secret cards, ask_owner gates, S5.1 taint cards, terminals, pairings, recovery and high-risk decisions in batchHandable", () => {
    const workerTodo = work("w1", "Worker slice");
    const needOf = (action: Parameters<typeof batchHandable>[0]["action"], todo: Todo | null = workerTodo) =>
      ({ key: "k", ask: "Question?", from: todo?.title ?? "", at: 0, todo: todo ?? undefined, action }) as Parameters<typeof batchHandable>[0];
    const ixAction = (ix: Partial<Interaction>) => ({
      kind: "interaction" as const, id: "ix", revision: "1",
      interaction: { id: "ix", machine_id: "mac", session_id: "s1", kind: "question", created_at: at, questions: [{ question: "Port?" }], ...ix } as Interaction,
    });

    // Allowed: plain ordinary worker question (interaction, normal decision, non-confirm expired task question)
    expect(batchHandable(needOf(ixAction({})))?.todo.id).toBe("w1");
    expect(batchHandable(needOf({ kind: "decision", id: "d1", revision: "v1", decision: question("d1", {}, { todo_id: "w1" }) }))?.todo.id).toBe("w1");
    const expiredPlain = ranOut("plain", "Which branch?");
    expect(batchHandable(needOf({ kind: "task_action", id: "answer", revision: at, todo: expiredPlain, action: { kind: "question", id: "answer", revision: at } }, expiredPlain))?.todo.id).toBe(expiredPlain.id);

    // FORBIDDEN — Veto redlines:
    // 1. Any permission approval card (Bash, MCP tool, etc.)
    expect(batchHandable(needOf(ixAction({ kind: "permission", tool_name: "Bash", tool_input: { command: "rm -rf /tmp/x" } })))).toBeUndefined();
    // 2. Secret handoff card & launcher approval with secret fields & question carrying secret/fields
    expect(batchHandable(needOf(ixAction({ kind: "permission", tool_name: "secret_handoff" })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "permission", tool_name: "launcher_approval", fields: [{ key: "api_key", label: "API key", secret: true }] })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "question", secret: true })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "question", fields: [{ key: "tok", label: "Token", secret: true }] })))).toBeUndefined();
    // 3. ask_owner hook cards (both permission AND question) & ask_supervisor hook gates
    expect(batchHandable(needOf(ixAction({ kind: "permission", hook_route: "ask_owner" })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "question", hook_route: "ask_owner" })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "question", hook_route: "ask_supervisor" })))).toBeUndefined();
    // 4. S5.1 causal taint fence cards (private: true + ask_owner, or private: true alone)
    expect(batchHandable(needOf(ixAction({ kind: "permission", private: true, hook_route: "ask_owner" })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "question", private: true })))).toBeUndefined();
    // 5. Screen prompts, elicitation forms, connection approvals, interactive terminals, irreversible interactions
    expect(batchHandable(needOf(ixAction({ kind: "screen", dialog: { question: "Continue?", rev: "r1", options: [{ key: "1", label: "Yes" }] } })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "elicitation", elicitation: { mode: "form", message: "Enter token" } })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "question", interactive_terminal_id: "term-1" })))).toBeUndefined();
    expect(batchHandable(needOf(ixAction({ kind: "question", reversible: false })))).toBeUndefined();
    // 6. High-risk, danger, confirm-gated, strict-category, or Main-owned (no todo) decisions
    expect(batchHandable(needOf({ kind: "decision", id: "d2", revision: "v1", decision: question("d2", { risk_level: "high" }, { todo_id: "w1" }) }))).toBeUndefined();
    expect(batchHandable(needOf({ kind: "decision", id: "d3", revision: "v1", decision: question("d3", { category: "permission" }, { todo_id: "w1" }) }))).toBeUndefined();
    expect(batchHandable(needOf({ kind: "decision", id: "d4", revision: "v1", decision: question("d4", { category: "secret_gate" }, { todo_id: "w1" }) }))).toBeUndefined();
    expect(batchHandable(needOf({ kind: "decision", id: "d5", revision: "v1", decision: question("d5", { actions: [{ id: "o1", label: "Delete", on_pick: "answer", style: "danger" }] }, { todo_id: "w1" }) }))).toBeUndefined();
    expect(batchHandable(needOf({ kind: "decision", id: "d6", revision: "v1", decision: question("d6", { actions: [{ id: "o1", label: "Run", on_pick: "answer", confirm: true }] }, { todo_id: "w1" }) }))).toBeUndefined();
    expect(batchHandable(needOf({ kind: "decision", id: "d7", revision: "v1", decision: question("d7") }, null))).toBeUndefined();
    // 7. Irreversible expired task asks, personal reminders, recovery, pairings, terminal waits
    const expiredFinal = ranOut("final", "Delete prod?", { final: true });
    expect(batchHandable(needOf({ kind: "task_action", id: "answer", revision: at, todo: expiredFinal, action: { kind: "question", id: "answer", revision: at } }, expiredFinal))).toBeUndefined();
    expect(batchHandable(needOf({ kind: "task_action", id: "complete", revision, todo: personal, action: { kind: "personal", id: "complete", revision } }, personal))).toBeUndefined();
    expect(batchHandable(needOf({ kind: "task_action", id: "failed_start", revision: at, todo: workerTodo, action: { kind: "recovery", id: "failed_start", revision: at } }, workerTodo))).toBeUndefined();
    expect(batchHandable(needOf({ kind: "pairing", id: "p1", revision: at, pairing: { peer_id: "p1", name: "Peer", state: "pending_approval", requested_at: at, expires_at: "2099-01-01T00:00:00Z" } as A2APairingRequest }, null))).toBeUndefined();
  });

  it("hides batch hand-off when fewer than 3 ordinary questions exist even if many permission/secret/ask_owner/taint cards wait", async () => {
    todos = [work("w1", "Slice 1"), work("w2", "Slice 2"), work("w3", "Slice 3"), work("w4", "Slice 4")];
    decisions = [question("q1", {}, { todo_id: "w1" }), question("q2", {}, { todo_id: "w2" }), question("hi", { risk_level: "high" }, { todo_id: "w3" })];
    await show([
      asked("perm1", { kind: "permission", session_id: "s1", questions: undefined, tool_name: "Bash", tool_input: { command: "rm -rf /tmp/a" } }),
      asked("taint1", { kind: "permission", session_id: "s1", questions: undefined, tool_name: "persona_settings", private: true, hook_route: "ask_owner", summary: "Tainted settings write" }),
      asked("secret1", { kind: "permission", session_id: "s1", questions: undefined, tool_name: "launcher_approval", fields: [{ key: "api_key", label: "Key", secret: true }] }),
      asked("owner1", { kind: "question", session_id: "s1", hook_route: "ask_owner", questions: [{ question: "Owner-only question?", options: [{ label: "Yes" }] }] }),
    ]);
    expect(queue().textContent).toBe("1/7");
    await click(queue());
    expect(batchItem()).toBeUndefined();
  });

  it("batches ONLY the unchosen plain worker questions into one unsent Main draft and never touches permission, secret, ask_owner, or S5.1 taint cards", async () => {
    todos = [work("w1", "Slice 1"), work("w2", "Slice 2"), work("w3", "Slice 3"), work("w4", "Slice 4")];
    decisions = [
      question("q1", {}, { todo_id: "w1" }),
      question("q2", {}, { todo_id: "w2" }),
      question("q3", {}, { todo_id: "w3" }),
      question("q4", { risk_level: "high" }, { todo_id: "w4" }),
      question("main-only"),
    ];
    await show([
      asked("perm1", { kind: "permission", session_id: "s1", questions: undefined, tool_name: "Bash", tool_input: { command: "deploy.sh" }, summary: "Allow deploy.sh" }),
      asked("secret1", { kind: "permission", session_id: "s1", questions: undefined, tool_name: "secret_handoff", summary: "Store API secret" }),
      asked("taint1", { kind: "permission", session_id: "s1", questions: undefined, tool_name: "persona_settings", private: true, hook_route: "ask_owner", summary: "S5.1 tainted write" }),
      asked("owner-q", { kind: "question", session_id: "s1", hook_route: "ask_owner", questions: [{ question: "Confirm owner rule?", options: [{ label: "Yes" }] }] }),
    ]);

    expect(queue().textContent).toBe("1/9");
    await click(queue());
    const action = [...document.querySelectorAll<HTMLButtonElement>("[role=menuitem]")].find((el) => el.textContent === t("decisions.hand_many_to_main", { count: 3 }));
    expect(action).toBeDefined();

    await click(action);
    const draft = storedDraft(box);
    // Unsent draft in Main composer + tray folded; zero API writes fired automatically.
    expect([mode(), sent()]).toEqual(["folded", []]);
    expect(draft).toContain("Slice 1: Pick a day for q1");
    expect(draft).toContain("Slice 2: Pick a day for q2");
    expect(draft).toContain("Slice 3: Pick a day for q3");
    // Hard Veto redline: NONE of the sensitive or Main-only cards appear in the draft or attached contexts!
    for (const forbidden of ["q4", "main-only", "deploy.sh", "API secret", "S5.1", "Confirm owner rule"]) {
      expect(draft).not.toContain(forbidden);
    }
    expect(getContexts(box).map((c) => c.attrs?.todo_id).sort()).toEqual(["w1", "w2", "w3"]);
  });

  it("includes plain worker interaction questions and skips questions whose answer is already chosen", async () => {
    const s = (id: string): Session => ({ machine_id: "mac", session_id: id, title: `Worker ${id}`, cwd: "/w", status: "needs_you", state: "needs_you", updated_at: at });
    todos = [
      work("w1", "Slice 1", { agents: [{ machine_id: "mac", session_id: "s1", linked_at: at }] }),
      work("w2", "Slice 2", { agents: [{ machine_id: "mac", session_id: "s2", linked_at: at }] }),
      work("w3", "Slice 3", { agents: [{ machine_id: "mac", session_id: "s3", linked_at: at }] }),
      work("w4", "Slice 4", { agents: [{ machine_id: "mac", session_id: "s4", linked_at: at }] }),
    ];
    await refresh();
    act(() => {
      Object.assign(getState(), {
        interactions: [
          asked("ix1", { session_id: "s1", questions: [{ question: "Port for s1?", options: [{ label: "8080" }, { label: "9090" }] }] }),
          asked("ix2", { session_id: "s2", questions: [{ question: "Port for s2?", options: [{ label: "8080" }, { label: "9090" }] }] }),
          asked("ix3", { session_id: "s3", questions: [{ question: "Port for s3?", options: [{ label: "8080" }, { label: "9090" }] }] }),
          asked("ix4", { session_id: "s4", questions: [{ question: "Port for s4?", options: [{ label: "8080" }, { label: "9090" }] }] }),
        ],
        conn: "online",
      });
      applyCompleteSessions([s("s1"), s("s2"), s("s3"), s("s4")]);
    });
    await draw();
    wait();
    // Choose an answer on the first question: only the remaining 3 unchosen questions are offered for batch hand-off.
    await choose("8080");
    await click(queue());
    const action = [...document.querySelectorAll<HTMLButtonElement>("[role=menuitem]")].find((el) => el.textContent === t("decisions.hand_many_to_main", { count: 3 }));
    expect(action).toBeDefined();
    await click(action);
    const draft = storedDraft(box);
    expect(draft).not.toContain("Port for s1?");
    expect(draft).toContain("Slice 2: Port for s2?");
    expect(draft).toContain("Slice 3: Port for s3?");
    expect(draft).toContain("Slice 4: Port for s4?");
    expect(getContexts(box).map((c) => c.attrs?.todo_id).sort()).toEqual(["w2", "w3", "w4"]);
  });
});
