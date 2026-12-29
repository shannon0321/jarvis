// @vitest-environment jsdom
// The line for a running subagent at the end of a chat leads to the call that launched it, wherever that stands among the
// steps loaded: in a closed group, in a background round folded as a whole, with the code of its card still on its way. "Not
// loaded" is said only of a call that is not there, and then nothing opens and the chat stays at its end.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { formatPersonaEnvelope } from "../../lib/injected-envelope";
import type { Item, Session, Subagent } from "../../lib/types";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
  (g.CSS as { escape?: (s: string) => string } | undefined) ?? (g.CSS = {});
  (g.CSS as { escape?: (s: string) => string }).escape ??= (s: string) => s.replace(/["\\]/g, "\\$&");
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
const transcript = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: true, preview: "", previewInput: undefined as string | undefined, loadingEarlier: false, firstRead: true, authoritative: true,
  earlierPage: undefined as symbol | undefined,
  loadEarlier: vi.fn<() => Promise<symbol | undefined>>(async () => undefined), expandFold: vi.fn(async (_: Item) => {}), reload: () => {}, setFollowing: vi.fn((_: boolean) => {}) }));
vi.mock("./useTranscript", () => ({ useTranscript: () => transcript }));
vi.mock("../../lib/panel", async (original) => ({ ...await original<typeof import("../../lib/panel")>(), usePanel: () => null }));
const code = vi.hoisted(() => { let arrive = () => {}; return { late: new Promise<void>((r) => { arrive = r; }), arrive: () => arrive() }; });
vi.mock("./SubagentCard", async () => { await code.late; return vi.importActual("./SubagentCard"); });
await vi.importActual("./SubagentCard");
// how long it looks is a matter of real time, which a busy machine has less of
vi.mock("./chat-line-element", async (original) => ({ ...await original<typeof import("./chat-line-element")>(), GIVE_UP_MS: 60_000 }));

const { ChatView } = await import("./ChatView");
const { getState, reset, upsertSession } = await import("../../lib/store");
const { getToasts, removeToast, subscribeToasts } = await import("../../lib/toast");
const { jumpToSupervisionMessage } = await import("../../lib/handoff");
const { backgroundChat } = await import("../../lib/background-panel");
const { loadPages } = await import("../../lib/lazy-page");
const { forgetExpanded } = await import("./expanded");
await loadPages();

let n = 0;
const item = (role: Item["role"], kind: Item["kind"], extra: Partial<Item> = {}): Item =>
  ({ id: `i${++n}#0`, seq: n, role, kind, ts: new Date(Date.parse("2026-12-25T06:50:00Z") + n * 1000).toISOString(), ...extra });
const says = (text: string) => item("assistant", "text", { text });
const asks = (text: string) => item("user", "text", { text });
const launches = (call: string) => [item("assistant", "tool_use", { tool_name: "Agent", tool_use_id: call, tool_input: { description: "Clean up old Agents" } }),
  item("user", "tool_result", { tool_use_id: call, text: 'Created the following subagent:\n{\n  "conversationId":  "helper"\n}', facets: { subagent: { id: "helper", relation: "spawn" } } })];
/** What each folded run of work stands for. */
const work = new Map<string, Item[]>();
const folded = () => {
  const steps = ["status", "logs"].flatMap((command) => [item("assistant", "tool_use", { tool_name: "Bash", tool_use_id: `c${n + 1}`, tool_input: { command } }),
    item("user", "tool_result", { tool_use_id: `c${n}`, text: "ok" })]);
  const fold = { ...steps[0], id: `fold:${steps[0].id}`, kind: "fold", tool_use_id: undefined, fold: { items: 4, tools: 2, thoughts: 0, through_seq: n } } as Item;
  work.set(fold.id, steps);
  return fold;
};
const running = (call: string): Subagent => ({ id: "helper", session_id: "s@helper", running: true, tool_use_id: call, steps: 3 } as Subagent);

let host: HTMLDivElement, root: Root, frames = 0;
/** All that was said in a toast, also those that are gone. */
let said: string[] = [], unsubscribe = () => {};
const lit = vi.fn();
/** Waits for what must come, in short steps: what React has to draw waits for the end of an act. */
const until = async (there: () => unknown, ms = 10_000) => {
  for (const end = performance.now() + ms; !there() && performance.now() < end;) await act(async () => { await new Promise((r) => setTimeout(r, 5)); });
};
/** For what must not come. */
const wait = (ms: number) => until(() => false, ms);
const line = () => host.querySelector<HTMLButtonElement>("[data-work-pending] button");
const row = (call: string) => host.querySelector<HTMLElement>(`[data-tool-use="${call}"]`);
const openGroups = () => host.querySelectorAll('[data-work-group] > button[aria-expanded="true"]').length;

async function chat(role: "main" | "agent", call: string, items: Item[]) {
  transcript.items = items;
  Object.assign(getState(), { loaded: true, assistant: { machine_id: "m", main: role === "main" ? "s" : "other", conversations: [] } });
  upsertSession({ machine_id: "m", session_id: "s", title: "s", cwd: "/w", agent: "agy", assistant: role === "main", status: "working", state: "working",
    capabilities: { read: true, send: true, interrupt: true }, subagents: [running(call)] } as Session);
  const draw = () => root.render(<ChatView mid="m" sid="s" />);
  transcript.expandFold.mockImplementation(async (fold) => {
    transcript.items = transcript.items.flatMap((i) => i.id === fold.id ? work.get(i.id)! : i);
    draw();
  });
  act(draw);
  await until(line);
  expect(line()?.textContent).toContain("1 个子 Agent");
  expect(openGroups()).toBe(0);
  transcript.setFollowing.mockClear();
}

beforeEach(() => {
  n = 0;
  Object.assign(transcript, { authoritative: true, hasMore: true, loadingEarlier: false, earlierPage: undefined, preview: "", previewInput: undefined });
  transcript.loadEarlier.mockReset();
  said = [];
  const heard = new Set<number>();
  unsubscribe = subscribeToasts(() => { for (const { id, text } of getToasts()) if (!heard.has(id)) { heard.add(id); said.push(text); } });
  localStorage.clear();
  forgetExpanded();
  // a frame each millisecond, and counted: how many go by says nothing of how long the code takes
  frames = 0;
  vi.stubGlobal("requestAnimationFrame", (f: FrameRequestCallback) => setTimeout(() => { frames++; f(performance.now()); }, 1));
  vi.stubGlobal("cancelAnimationFrame", clearTimeout);
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ items: [] }), { status: 200, headers: { "Content-Type": "application/json" } })));
  HTMLElement.prototype.animate = function (this: HTMLElement) { lit(this); } as unknown as typeof HTMLElement.prototype.animate;
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  unsubscribe();
  for (const { id } of getToasts()) removeToast(id);
  reset();
  vi.clearAllMocks();
  vi.unstubAllGlobals();
  Reflect.deleteProperty(HTMLElement.prototype, "animate");
});

it("keeps the panel a chat is drawn in: a command left behind is a control only on the chat's own page", async () => {
  transcript.items = [asks("Build it."), says("It builds.")];
  Object.assign(getState(), { loaded: true });
  upsertSession({ machine_id: "m", session_id: "s", title: "s", cwd: "/w", agent: "claude", status: "idle", state: "working", background_working: true,
    background: [{ id: "b", kind: "shell", description: "npm run build", started_at: "2026-12-25T06:50:00Z" }] } as Session);
  const control = () => host.querySelector("[data-background-work] button");
  act(() => root.render(<ChatView mid="m" sid="s" />));
  await until(control);
  expect(control()?.textContent).toContain("npm run build");
  act(() => root.render(<ChatView mid="m" sid="s" embedded />));
  await until(() => !control());
  expect(host.querySelector("[data-background-work]")?.textContent).toContain("npm run build");
  expect(control()).toBeNull();
});

describe("the line for a running subagent", () => {
  it("opens its card in Main's chat after a handover, however late the card's code comes", async () => {
    const call = "segment:rov_2:call_225@62b0_0";
    await chat("main", call, [asks("Status?"), folded(), says("All is well."), asks("Clean up."), ...launches(call), says("A helper is on it."), asks("And the review?"), says("It is done.")]);
    const clicked = frames;
    act(() => line()!.click());
    await until(() => frames > clicked + 100 || said.length);
    expect(said).toEqual([]);
    code.arrive();
    await until(() => lit.mock.calls.length || said.length);
    expect(row(call)?.querySelector("[data-subagent-details]")).not.toBeNull();
    expect(row(call)?.textContent).not.toContain("conversationId");
    expect(row(call)?.textContent).toContain("3 次工具调用"); // as the conversation's row counts them
    expect(lit).toHaveBeenCalledWith(row(call));
    expect(openGroups()).toBe(1);
    expect(transcript.expandFold).not.toHaveBeenCalled();
    expect(said).toEqual([]);
  });

  it.each([false, true])("opens the original call in a background round with a folded child row present: %s", async (withChild) => {
    // i18n-ignore: these exact markers are the supervision wire contract, not UI copy.
    const wake = '📋 督办：你派出去的任务有 1 个要你处理\n<persona-supervision level="triage" />\n这是 Persona 的督办消息\nExample';
    const initial = [asks("Start."), says("Started."), asks(wake)];
    const launch = launches("call-1");
    if (withChild) launch[1].facets!.subagent!.session_id = "kid";
    await chat("agent", "call-1", [...initial, ...launch, says("Looked."), asks("And now?"), says("Going on.")]);
    const round = () => host.querySelector("[data-supervision] > button");
    expect(round()?.getAttribute("aria-expanded")).toBe("false");
    if (withChild) {
      act(() => upsertSession({ machine_id: "m", session_id: "kid", folded_under: "s", agent: "agy", title: "Review",
        cwd: "/w", status: "idle", state: "idle" }));
      act(() => backgroundChat("m", "s")!.jumpToCall!("child:kid"));
    } else act(() => line()!.click());
    await until(() => lit.mock.calls.length || said.length);
    expect(round()?.getAttribute("aria-expanded")).toBe("true");
    expect(lit).toHaveBeenCalledWith(row("call-1"));
    expect(said).toEqual([]);
  });

  it("fetches the folded work that holds a command, and unfolds that alone", async () => {
    await chat("agent", "call-1", [asks("Status?"), folded(), says("All is well."), asks("The logs?"), folded(), says("Clean."), asks("And now?"), says("Going on.")]);
    const [older] = [...work.values()].slice(-2);
    const call = older![0]!.tool_use_id!;
    act(() => backgroundChat("m", "s")!.jumpToCall!(call)); // "Jump to the step that started it", "Show in chat"
    await until(() => lit.mock.calls.length || said.length);
    expect(transcript.expandFold).toHaveBeenCalledTimes(2); // the newest first
    expect(openGroups()).toBe(1);
    expect(row(call)?.closest("[data-work-group]")).not.toBeNull();
    expect(lit).toHaveBeenCalledWith(row(call));
    expect(said).toEqual([]);
  });

  it("says that a call further up is not loaded, and leaves the chat as it is", async () => {
    await chat("main", "segment:rov_2:call_9@00_0", [asks("Status?"), folded(), says("All is well."), asks("The logs?"), folded(), says("Clean."), asks("And the review?"), says("It is done.")]);
    act(() => line()!.click());
    await until(() => said.length);
    await wait(50);
    expect(said).toEqual(["这一步不在已载入的记录里，往上翻一翻再试"]);
    expect(transcript.expandFold).toHaveBeenCalledTimes(2); // a background command could be in one of them
    expect(openGroups()).toBe(0);
    expect(transcript.setFollowing).not.toHaveBeenCalledWith(false);
  });
});

describe("Main task supervision links", () => {
  const todoId = "todo_shipment";
  const wake = (todos = [todoId], queued = false) => item("user", "text", {
    text: formatPersonaEnvelope({ v: 1, id: `wake-${n}`, channel: "supervision", kind: "supervise", todo_ids: todos },
      todos.map((todo, i) => `${i + 1}. Task “Review order ${i + 1}” (${todo}, signal=worker_stopped): the worker reported completion`).join("\n")),
    source: { kind: "supervision" },
    queued,
  });
  const draw = () => act(async () => root.render(<ChatView mid="m" sid="s" />));
  const hit = () => host.querySelector<HTMLElement>("[data-search-hit]");

  async function setup(items: Item[], live?: Item) {
    transcript.items = items;
    transcript.hasMore = false;
    transcript.preview = live ? "Review in progress." : "";
    transcript.previewInput = live?.id;
    const state = live ? "working" : "idle";
    Object.assign(getState(), { loaded: true, assistant: { machine_id: "m", main: "s", conversations: [] } });
    upsertSession({ machine_id: "m", session_id: "s", title: "Main", cwd: "/example", agent: "codex", assistant: true,
      status: state, state, capabilities: { read: true } } as Session);
    await draw();
    await until(() => host.querySelector("[data-chat-scroll]"));
  }

  function request() {
    const at = "2026-01-01T12:00:00Z";
    act(() => jumpToSupervisionMessage({ id: todoId, title: "Check the shipment", created_at: at, updated_at: at }));
  }

  async function expectReview(input: Item, working: boolean) {
    await until(hit);
    expect(hit()?.dataset.taskAnchor).toBe(todoId);
    expect(hit()?.closest<HTMLElement>("[data-supervision-report]")?.dataset.supervisionReport).toBe(input.id);
    expect(hit()?.closest<HTMLElement>("[data-work-group]")?.dataset.workGroup).toBe(working ? "live" : "done");
  }

  beforeEach(() => {
    const original = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = vi.fn();
    return () => {
      if (original) HTMLElement.prototype.scrollIntoView = original;
      else Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
    };
  });

  it.each(["live", "completed", "dispatch only"] as const)("lands on the correct Main row with %s supervision", async (state) => {
    const dispatch = [asks("Please ship it."), says(`Dispatched ${todoId}.`)];
    const earlier = wake(), latest = wake(["todo_unrelated", todoId]), other = wake(["todo_other"]);
    const completed = [earlier, latest, says("Checked."), other, says("Other task checked.")];
    const reviews = state === "live" ? [earlier, latest] : state === "completed" ? completed : [];
    await setup([...dispatch, ...reviews], state === "live" ? latest : undefined);
    request();
    if (state === "dispatch only") {
      await until(hit);
      expect(hit()?.dataset.items).toBe(dispatch[1].id);
    } else await expectReview(latest, state === "live");
    expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalled();
  });

  it("lands on a finished review while another task is live and a subsequent review is queued", async () => {
    const earlier = wake(), checked = says("Checked."), other = wake(["todo_other"]), pending = wake([todoId], true);
    await setup([earlier, checked, other, pending], other);
    request();
    await expectReview(earlier, false);
  });

  it("waits for a verified newest transcript before choosing between cached and new reviews", async () => {
    const cached = wake(), latest = wake();
    transcript.authoritative = false;
    await setup([cached]);
    request();
    expect(hit()).toBeNull();
    transcript.authoritative = true;
    transcript.items = [cached, latest];
    await draw();
    await expectReview(latest, false);
  });

  it("waits for the earlier page already loading before resolving the task", async () => {
    const earlier = wake(), reply = says("Checked."), tail = asks("What else can we ship?");
    transcript.loadingEarlier = true;
    await setup([tail]);
    transcript.hasMore = true;
    request();
    expect(hit()).toBeNull();
    transcript.items = [earlier, reply, tail];
    transcript.hasMore = false;
    transcript.loadingEarlier = false;
    await draw();
    await expectReview(earlier, false);
  });

  it("rechecks the latest review when the tail loses coverage during a backward read", async () => {
    const old = wake(), previous = says("First check done."), tail = asks("What else is ready?"), latest = wake(), reply = says("Second check done.");
    const page = Symbol("earlier");
    let finish: (value: symbol) => void = () => {};
    transcript.loadEarlier.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    await setup([tail]);
    transcript.hasMore = true;
    await draw();
    request();
    await until(() => transcript.loadEarlier.mock.calls.length);
    expect(transcript.loadEarlier).toHaveBeenCalledTimes(1);
    transcript.authoritative = false;
    transcript.earlierPage = page;
    transcript.items = [old, previous, tail];
    transcript.hasMore = false;
    await draw();
    await act(async () => finish(page));
    expect(hit()).toBeNull();
    transcript.authoritative = true;
    transcript.items = [old, previous, tail, latest, reply];
    await draw();
    await expectReview(latest, false);
  });

  it("ignores a retained preview input after its projected review finishes", async () => {
    const old = wake(), first = says("First review done."), latest = wake(), second = says("Second review done.");
    await setup([old, first, latest, second]);
    transcript.previewInput = old.id;
    await draw();
    request();
    await expectReview(latest, false);
  });
});
