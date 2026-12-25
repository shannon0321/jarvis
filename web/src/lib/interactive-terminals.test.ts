// @vitest-environment jsdom
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const hub = vi.hoisted(() => ({ listeners: new Map<string, Set<(msg: Record<string, unknown>) => void>>() }));
vi.mock("./store", () => ({
  onHubEvent: (type: string, l: (msg: Record<string, unknown>) => void) => {
    if (!hub.listeners.has(type)) hub.listeners.set(type, new Set());
    hub.listeners.get(type)!.add(l);
    return () => hub.listeners.get(type)?.delete(l);
  },
}));
const answers = vi.hoisted(() => ({ next: [] as (() => Promise<unknown>)[] }));
vi.mock("./api", async (load) => ({
  ...(await load<typeof import("./api")>()),
  api: vi.fn(() => (answers.next.shift() ?? (() => Promise.resolve({ terminals: [] })))()),
}));

import { api, setToken } from "./api";
import { chooseManager, settleRosterDefault } from "./manager-choice";
import { INTERACTIVE_TERMINALS_EVENT, resetInteractiveTerminals, terminalsFrom, useInteractiveTerminals, waitingAgent, type InteractiveTerminalWait } from "./interactive-terminals";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const wire = (patch: Record<string, unknown> = {}) => ({
  id: "run-1", machine_id: "laptop", machine_name: "Example laptop", session_id: "worker", session_title: "Release worker",
  todo_id: "td-1", todo_title: "Ship the release", title: "Sign in to the VPN", hint: "one-time code", waiting: true,
  started_at: "2026-01-02T03:04:05Z", terminal_url: "/s/laptop/worker?view=term", ...patch,
});
const emit = (type: string, msg: Record<string, unknown>) => act(() => hub.listeners.get(type)?.forEach((l) => l({ type, ...msg })));
const flush = async () => {
  for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve(); });
};

let host: HTMLDivElement;
let root: Root;
let seen: InteractiveTerminalWait[] = [];
function Probe() {
  seen = useInteractiveTerminals();
  return null;
}

beforeEach(() => {
  chooseManager(null);
  resetInteractiveTerminals();
  hub.listeners.clear();
  answers.next = [];
  vi.mocked(api).mockClear();
  seen = [];
  host = document.createElement("div");
  root = createRoot(host);
});
afterEach(() => act(() => root.unmount()));

describe("terminalsFrom", () => {
  it("keeps well-formed entries once and gives one without a link the session's terminal view", () => {
    const list = terminalsFrom([wire(), wire(), null, "x", { id: "no-machine", session_id: "s" },
      wire({ id: "run-2", machine_id: "studio mac", session_id: "s 2", terminal_url: undefined, waiting: "yes", title: 7 })]);
    expect(list.map((x) => x.id)).toEqual(["run-1", "run-2"]);
    expect(list[1]).toMatchObject({ terminal_url: "/s/studio%20mac/s%202?view=term", waiting: false, title: undefined });
    expect(terminalsFrom({ terminals: [] })).toEqual([]);
  });

  it("names who waits by the Agent, else its to-do, else in plain words", () => {
    const [x] = terminalsFrom([wire()]);
    expect(waitingAgent(x!)).toBe("Release worker");
    expect(waitingAgent({ ...x!, session_title: undefined })).toBe("Ship the release");
    expect(waitingAgent({ ...x!, session_title: undefined, todo_title: undefined })).toBe("子 Agent");
  });
});

describe("useInteractiveTerminals", () => {
  it("lets the pending read land and keeps its list after a malformed replacement", async () => {
    let answer!: (value: unknown) => void;
    answers.next.push(() => new Promise((resolve) => { answer = resolve; }));
    act(() => root.render(createElement(Probe)));
    emit(INTERACTIVE_TERMINALS_EVENT, { terminals: {} });
    emit(INTERACTIVE_TERMINALS_EVENT, { terminals: [null] });
    answer({ terminals: [wire()] });
    await flush();
    expect(seen.map((x) => x.id)).toEqual(["run-1"]);
    emit(INTERACTIVE_TERMINALS_EVENT, { terminals: [wire({ id: "run-2" }), null] });
    emit(INTERACTIVE_TERMINALS_EVENT, { manager: 1, terminals: [] });
    expect(seen.map((x) => x.id)).toEqual(["run-1"]);
    emit(INTERACTIVE_TERMINALS_EVENT, { terminals: [] });
    expect(seen).toEqual([]);
  });

  it("reads the list, then the assistant's event replaces it and an ended command leaves it", async () => {
    answers.next.push(() => Promise.resolve({ terminals: [wire()] }));
    act(() => root.render(createElement(Probe)));
    await flush();
    expect(api).toHaveBeenCalledWith("/interactive-terminals", expect.objectContaining({ isAuthContextCurrent: expect.any(Function) }));
    expect(seen.map((x) => x.id)).toEqual(["run-1"]);

    emit(INTERACTIVE_TERMINALS_EVENT, { terminals: [wire(), wire({ id: "run-2", session_id: "other", waiting: false })] });
    expect(seen.map((x) => x.id)).toEqual(["run-1", "run-2"]);
    emit(INTERACTIVE_TERMINALS_EVENT, { terminals: [] });
    expect(seen).toEqual([]);
  });

  it("reads again after a reconnect, and an answer older than an event does not undo it", async () => {
    let answer!: (v: unknown) => void;
    answers.next.push(() => new Promise((r) => { answer = r; }));
    act(() => root.render(createElement(Probe)));
    emit(INTERACTIVE_TERMINALS_EVENT, { terminals: [] }); // the command ended while the first read was on its way
    answer({ terminals: [wire()] });
    await flush();
    expect(seen).toEqual([]);

    answers.next.push(() => Promise.resolve({ terminals: [wire({ id: "run-3" })] }));
    emit("hello", {});
    await flush();
    expect(api).toHaveBeenCalledTimes(2);
    expect(seen.map((x) => x.id)).toEqual(["run-3"]);
  });

  it("lists none on a hub from before the route", async () => {
    answers.next.push(() => Promise.reject(new Error("404")));
    act(() => root.render(createElement(Probe)));
    await flush();
    expect(seen).toEqual([]);
  });
});

describe("several assistants", () => {
  const headersOf = (call?: unknown[]) => (call?.[1] as { headers?: Record<string, string> } | undefined)?.headers;

  it("lists only the shown assistant's terminals, and on a switch drops the earlier list and reads its own with its header", async () => {
    settleRosterDefault();
    answers.next.push(() => Promise.resolve({ terminals: [wire()] }));
    act(() => root.render(createElement(Probe)));
    await flush();
    expect(seen.map((x) => x.id)).toEqual(["run-1"]);
    expect(headersOf(vi.mocked(api).mock.calls[0])).toBeUndefined(); // the default's: no header
    // another manager's event is its own assistant page's
    emit(INTERACTIVE_TERMINALS_EVENT, { manager: "team", terminals: [] });
    expect(seen.map((x) => x.id)).toEqual(["run-1"]);

    let answer!: (v: unknown) => void;
    answers.next.push(() => new Promise((r) => { answer = r; }));
    act(() => chooseManager("team"));
    expect(seen).toEqual([]);
    expect(headersOf(vi.mocked(api).mock.calls.at(-1))).toEqual({ "X-Persona-Manager": "team" });
    answer({ terminals: [wire({ id: "team-run" })] });
    await flush();
    expect(seen.map((x) => x.id)).toEqual(["team-run"]);
    emit(INTERACTIVE_TERMINALS_EVENT, { terminals: [wire({ id: "hub-assistant-run" })] }); // the hub's own assistant's
    expect(seen.map((x) => x.id)).toEqual(["team-run"]);
    emit(INTERACTIVE_TERMINALS_EVENT, { manager: "team", terminals: [wire({ id: "team-run", waiting: false })] });
    expect(seen).toMatchObject([{ id: "team-run", waiting: false }]);
  });

  it("drops an answer about the assistant the page has since left", async () => {
    settleRosterDefault();
    let late!: (v: unknown) => void;
    answers.next.push(() => new Promise((r) => { late = r; }));
    act(() => root.render(createElement(Probe)));
    answers.next.push(() => Promise.resolve({ terminals: [] }));
    act(() => chooseManager("team"));
    late({ terminals: [wire()] });
    await flush();
    expect(seen).toEqual([]);
  });

  it("reads the list again for a new sign-in, without showing the earlier one's meanwhile", async () => {
    settleRosterDefault();
    answers.next.push(() => Promise.resolve({ terminals: [wire()] }));
    act(() => root.render(createElement(Probe)));
    await flush();
    expect(seen).toHaveLength(1);
    let answer!: (v: unknown) => void;
    answers.next.push(() => new Promise((r) => { answer = r; }));
    act(() => setToken("another-example-token"));
    expect(seen).toEqual([]);
    answer({ terminals: [wire({ id: "run-9" })] });
    await flush();
    expect(seen.map((x) => x.id)).toEqual(["run-9"]);
  });
});
