// @vitest-environment jsdom
// Verifies P1-5: single source of truth selector for "Needs you" ("要你处理") across
// browser tab title, the mission rail (its heading and its rows) and its folded strip.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { initI18n } from "../i18n";
import { setToken } from "./api";
import { AttentionSignals } from "./attention-signals";
import { DECISIONS_CHANGED, resetCachedDecisions } from "./decisions";
import { resetInteractiveTerminals } from "./interactive-terminals";
import { computeNeedsYou } from "./needs-you";
import { ownerInteractions, type OwnerCardContext } from "./owner-actions";
import { getState, reset } from "./store";
import { set } from "./store-state";
import type { Todo } from "./todos";
import type { A2APairingRequest, ExternalDecision, Interaction, Session } from "./types";
import { MissionProvider } from "../views/cockpit/mission-context";
import "../views/cockpit/DecisionDock"; // it comes late, and reading its modules is not on a test's time
import { ChatDockCards } from "../views/chat/ChatDock";
import { SidebarButton } from "../views/ShellSwitch";
import { PersonaRow } from "../views/SidebarRows";
import { SidebarRail } from "../views/SidebarRail";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const AT = "2026-12-17T08:00:00Z";
const MAIN = "main-chat";
const MID = "box-a";

const makeDecision = (id: string, todo_id?: string): ExternalDecision => ({
  id,
  dedupe_key: `main/${id}`,
  source: "persona.internal",
  state: "pending",
  state_hash: "h1",
  resume_policy: "wake_main",
  todo_id,
  created_at: AT,
  updated_at: AT,
  card: {
    title: `Decision ${id}`,
    actions: [{ id: "ok", label: "Confirm", on_pick: "answer" }],
  },
});

const makePairing = (peer: string): A2APairingRequest => ({
  peer_id: peer,
  name: `Peer ${peer}`,
  state: "pending_approval",
  requested_at: AT,
  expires_at: "2099-12-18T08:00:00Z",
});

describe("ownerInteractions, the one rule for what waits for you", () => {
  const now = Date.parse("2026-12-17T08:30:00Z");
  const session = (o: Partial<Session>): Session => ({ machine_id: MID, session_id: "s", title: "", cwd: "", status: "blocked", state: "needs_you", updated_at: AT, ...o });
  const card = (o: Partial<Interaction>): Interaction => ({ id: "card", machine_id: MID, session_id: "s", kind: "permission", tool_name: "Bash", created_at: AT, ...o });
  const waits = (ix: Partial<Interaction>, row: Partial<Session> = {}, more: Partial<OwnerCardContext> = {}) =>
    ownerInteractions([card(ix)], { todos: [], lookup: () => session(row), now, ...more }).length === 1;

  it("takes an Agent's request and a script's, which has no session", () => {
    expect(waits({})).toBe(true);
    expect(ownerInteractions([card({ session_id: "", tool_name: "personad_ask" })], { todos: [], lookup: () => undefined, now })).toHaveLength(1);
  });

  it.each<[string, Partial<Interaction>, Partial<Session>?, Partial<OwnerCardContext>?]>([
    ["a question a supervisor still holds", { kind: "question", questions: [{ question: "Which?" }], supervisor_pending: true }],
    ["an expired request", { expires_at: "2026-12-17T08:10:00Z" }],
    ["a plan, which is only read here", { kind: "plan" }],
    ["a card of a hidden folder's Agent", {}, { hidden_by_directory: true }],
    ["a question of a quiet task", { kind: "question", questions: [{ question: "Which?" }] }, { quiet: true }],
    ["a held level while pushes are graded", { push_level: "P1" }, {}, { pushGrading: true }],
    ["the instance just answered", {}, {}, { answered: { card: { ix: card({}), resolution: { allow: true } } } }],
  ])("leaves out %s", (_, ix, row, more) => {
    expect(waits(ix, row, more)).toBe(false);
  });

  it("takes a dialog asked again under the id of the one just answered", () => {
    expect(waits({ created_at: "2026-12-17T08:20:00Z" }, {}, { answered: { card: { ix: card({}), resolution: { allow: true } } } })).toBe(true);
  });
});

describe("a quiet task's agent", () => {
  const quiet: Session = { machine_id: MID, session_id: "w-quiet", title: "Quiet worker", cwd: "/repo", status: "blocked", state: "needs_you", updated_at: AT, quiet: true };
  const actionsFor = (ix: Partial<Interaction>) => computeNeedsYou({ todos: [], sessions: [quiet], decisionsNeeds: [], pairingRequests: [],
    interactions: [{ id: "ix-quiet", machine_id: MID, session_id: quiet.session_id, created_at: AT, ...ix } as Interaction], now: Date.parse("2026-12-17T08:30:00Z") }).actions.map((action) => action.id);

  it("needs you for an approval or a terminal dialog, which only you are told of", () => {
    expect(actionsFor({ kind: "permission", tool_name: "Bash", tool_input: { command: "make test" } })).toEqual(["ix-quiet"]);
    expect(actionsFor({ kind: "screen", screen: "Continue?" })).toEqual(["ix-quiet"]);
  });

  it("does not for a question, which the main conversation is told of", () => {
    expect(actionsFor({ kind: "question", questions: [{ question: "Which branch?" }] })).toEqual([]);
  });
});

describe("computeNeedsYou pure selector (zero duplicate counting)", () => {
  it("counts what the assistant's conversation of a shared chat asks, though no list shows that conversation", () => {
    const chat: Session = { machine_id: MID, session_id: "chat", title: "", cwd: "", status: "working", state: "needs_you", assistant: true, origin: "room", updated_at: AT };
    const asks: Interaction = { id: "rm", machine_id: MID, session_id: "chat", kind: "permission", tool_name: "Bash", tool_input: { command: "rm -rf old" }, created_at: AT };
    const result = computeNeedsYou({ todos: [], sessions: [chat], interactions: [asks], decisionsNeeds: [], pairingRequests: [], now: Date.parse(AT) });
    expect(result.actions.map((action) => [action.kind, action.id])).toEqual([["interaction", "rm"]]);
    expect(result.count).toBe(1);
  });

  it("deduplicates tasks, asking agents, decision-linked parked tasks, standalone asks, and pairings into one count", () => {
    const taskWithAgent: Todo = {
      id: "t-ask",
      title: "Asking task",
      origin: MAIN,
      created_at: AT,
      updated_at: AT,
      agents: [{ machine_id: MID, session_id: "w-ask", linked_at: AT }],
    };
    const parkedWithDecision: Todo = {
      id: "t-dec",
      title: "Decision parked task",
      origin: MAIN,
      created_at: AT,
      updated_at: AT,
      supervision: { supervisor: MAIN, state: "parked", parked: { reason: "Waiting", until: AT, waiting_on: "external_event", count: 1 } },
      view: { phase: "waiting", section: "waiting", reason: "parked", rank: 0, next_actor: "owner" },
    };
    const sessions: Session[] = [
      { machine_id: MID, session_id: "w-ask", title: "Task worker", cwd: "/repo", status: "blocked", state: "needs_you", updated_at: AT, todo: { id: "t-ask", title: "Asking task" } },
      { machine_id: MID, session_id: "manual-ask", title: "Manual agent", cwd: "/repo", status: "blocked", state: "needs_you", updated_at: AT },
    ];
    const interactions: Interaction[] = [
      { id: "ix-task", machine_id: MID, session_id: "w-ask", kind: "question", created_at: AT, questions: [{ question: "Which branch?" }] },
      { id: "ix-main", machine_id: MID, session_id: "folded-w", folded_under: MAIN, folded_as: "worker", kind: "question", created_at: AT, questions: [{ question: "Confirm?" }] },
    ];
    const result = computeNeedsYou({
      todos: [taskWithAgent, parkedWithDecision],
      sessions,
      interactions,
      decisionsNeeds: [makeDecision("d1", "t-dec"), makeDecision("d2")],
      pairingRequests: [makePairing("peer-1")],
      now: Date.parse("2026-12-17T09:00:00Z"),
    });
    // 1 task (t-ask, folded with w-ask & ix-task) + 1 manual agent (manual-ask) + 1 standalone main ask (ix-main)
    // + 2 decisions (d1 supersedes parked t-dec, plus d2) + 1 pairing request = 6.
    expect(result.count).toBe(5);
  });

  it("asks nothing for a resumed worker when permission withdrawal arrives before the projections", () => {
    const todo: Todo = {
      id: "resumed", title: "Inspect logs", origin: MAIN, created_at: AT, updated_at: AT,
      agents: [{ machine_id: MID, session_id: "worker", linked_at: AT }],
      view: { phase: "needs_you", section: "needs_you", reason: "agent_asks", rank: 0, next_actor: "owner" },
    };
    const permission: Interaction = { id: "bash-perm", machine_id: MID, session_id: "worker",
      kind: "permission", tool_name: "Bash", created_at: AT };
    const worker: Session = { machine_id: MID, session_id: "worker", title: "Worker", cwd: "/repo",
      status: "working", state: "needs_you", pending_interactions: 1, updated_at: AT,
      work: { phase: "blocked", on: "user", interaction_id: permission.id } };
    const compute = (interactions: Interaction[], decisionsNeeds: ExternalDecision[] = [], session = worker) => computeNeedsYou({
      todos: [todo], sessions: [session], interactions,
      decisionsNeeds, pairingRequests: [], now: Date.parse(AT),
    });
    const pending = compute([permission]);
    expect(pending.entries.needsYou[0]?.asks).toEqual([permission]);
    expect(pending.count).toBe(1);
    const resumed = compute([]);
    expect({
      needsYou: resumed.entries.needsYou.length,
      asks: resumed.entries.needsYou.flatMap((item) => item.asks).length,
      count: resumed.count,
    }).toEqual({ needsYou: 0, asks: 0, count: 0 });
    const next = { ...permission, id: "next-permission" };
    expect(compute([next]).entries.needsYou[0]?.asks).toEqual([next]);
    expect(compute([], [makeDecision("confirm", todo.id)]).count).toBe(1);
    expect(compute([], [], { ...worker, status: "blocked" }).entries.needsYou).toEqual([]);
  });

  it("does not count a paged agent state without an actionable request", () => {
    const sessions: Session[] = [
      { machine_id: MID, session_id: "a1", title: "A1", cwd: "/repo", status: "blocked", state: "needs_you", updated_at: AT },
    ];
    const result = computeNeedsYou({
      todos: [],
      sessions,
      interactions: [],
      decisionsNeeds: [],
      pairingRequests: [],
      now: Date.parse("2026-12-17T09:00:00Z"),
    });
    expect(result.count).toBe(0);
  });
});

describe("one count of what needs you (tab title, the tray and its line, Main's row)", () => {
  let host: HTMLDivElement;
  let root: Root;
  let decisions: ExternalDecision[];
  let pairings: A2APairingRequest[];

  const flush = async () => {
    await act(async () => { await vi.dynamicImportSettled(); });
    for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); });
  };

  beforeEach(() => {
    localStorage.clear();
    reset();
    resetCachedDecisions();
    resetInteractiveTerminals();
    document.title = "";
    decisions = [makeDecision("d-1"), makeDecision("d-2")];
    pairings = [makePairing("p-1")];
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      const path = new URL(url, "http://hub.example.com").pathname;
      if (path === "/api/v1/decisions") return Promise.resolve(Response.json({ decisions }));
      if (path === "/api/v1/a2a/pairing-requests") return Promise.resolve(Response.json({ requests: pairings }));
      return Promise.resolve(Response.json({}));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    act(() => root.unmount());
    host.remove();
    reset();
    resetCachedDecisions();
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    await initI18n("zh-Hans");
  });

  it.each([
    { lang: "zh-Hans", wantLabel: "待你决策" },
    { lang: "en", wantLabel: "Your call" },
  ] as const)("keeps the counts 100% identical in $lang across live updates", async ({ lang, wantLabel }) => {
    await initI18n(lang);
    const workerAsk: Interaction = {
      id: "ix-main-1",
      machine_id: MID,
      session_id: "folded-w",
      folded_under: MAIN,
      folded_as: "worker",
      kind: "question",
      created_at: AT,
      questions: [{ question: "Confirm release?" }],
    };
    Object.assign(getState() as unknown as Record<string, unknown>, {
      loaded: true,
      todosLoaded: true,
      todosSupported: true,
      assistant: { machine_id: MID, main: MAIN, conversations: [] },
      machines: [{ id: MID, name: "Box A", online: true }],
      todos: [],
      sessions: { [MID]: [] },
      interactions: [workerAsk],
    });

    function Harness() {
      return (
        <>
          <MissionProvider>
            <AttentionSignals label="Persona" />
            <ChatDockCards mid={MID} sid={MAIN} isMain cards={{ pending: [], dockAnswered: [] }} focus={{ compactDock: false, short: false, keyboard: false, cardField: false, dismissKeyboard: () => {} }} />
            <SidebarButton />
            <div data-column><PersonaRow active={false} seen={false} go={() => () => {}} main={{ machine_id: MID, session_id: MAIN, title: "Main", cwd: "", status: "idle", state: "idle", pending_interactions: 1 } as Session} /></div>
            <div data-folded><SidebarRail route={{ name: "inbox" }} onSearch={() => {}} onNewAgent={() => {}} /></div>
          </MissionProvider>
        </>
      );
    }

    act(() => root.render(<Harness />));
    await flush();

    const surfaces = () => ({
      title: document.title,
      tray: host.querySelector("[data-decision-dock]")?.getAttribute("aria-label"),
      pieces: host.querySelectorAll("[data-decision-dock] [data-seg]").length,
      sidebar: host.querySelector("[data-sidebar-waiting]")?.textContent,
      // Main's row, and its icon in the folded column, while something else has the middle: never Main's own cards alone
      column: host.querySelector("[data-column] [data-main-needs]")?.getAttribute("data-main-needs"),
      folded: host.querySelector("[data-folded] [data-main-needs]")?.getAttribute("data-main-needs"),
    });

    // 2 decisions + 1 pairing + 1 standalone worker ask = 4 wherever the owner is told how much waits.
    expect(surfaces()).toEqual({ title: "(4) Persona", tray: `${wantLabel} · 4`, pieces: 4, sidebar: "4", column: "4", folded: "4" });

    // Resolve one decision -> every surface drops from 4 to 3 together.
    decisions = [makeDecision("d-2")];
    act(() => { window.dispatchEvent(new Event(DECISIONS_CHANGED)); });
    await flush();
    expect(surfaces()).toEqual({ title: "(3) Persona", tray: `${wantLabel} · 3`, pieces: 3, sidebar: "3", column: "3", folded: "3" });
  });

  it("says no number while a list is still being read, then the whole of it at once", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    setToken("another-login"); // it has read nothing yet
    const lists: Record<string, unknown> = {
      "/decisions": { decisions },
      "/a2a/pairing-requests": { requests: pairings },
      "/interactive-terminals": { terminals: [{ id: "tty-1", machine_id: MID, session_id: "w-tty", waiting: true, started_at: AT }] },
    };
    const answer: Record<string, () => void> = {};
    vi.stubGlobal("fetch", vi.fn((url: string) => {
      const path = new URL(url, "http://hub.example.com").pathname.replace("/api/v1", "");
      if (!(path in lists)) return Promise.resolve(Response.json({}));
      return new Promise<Response>((done) => { answer[path] = () => done(Response.json(lists[path])); });
    }));
    const setBadge = vi.fn();
    vi.stubGlobal("personaDesktop", { setBadge });
    const titled = vi.spyOn(Document.prototype, "title", "set");
    const ask: Interaction = { id: "ix-1", machine_id: MID, session_id: "w", kind: "question", created_at: AT, questions: [{ question: "Confirm release?" }] };
    set({ loaded: true, todosLoaded: false, assistant: { machine_id: MID, main: MAIN, conversations: [] }, interactions: [ask] });
    act(() => root.render(<MissionProvider><AttentionSignals label="Persona" /></MissionProvider>));
    await flush();
    act(() => set({ todosLoaded: true, todosSupported: true }));
    for (const path of Object.keys(lists)) {
      await act(async () => answer[path]!());
      await flush();
    }
    // the question, two decisions, a pairing and a terminal
    expect(titled.mock.calls.map(([title]) => title)).toEqual(["Persona", "(5) Persona"]);
    expect(setBadge.mock.calls.map(([count]) => count)).toEqual([0, 5]);
  });
});

it("counts an unanswered room line once and clears it on the owner's tap", () => {
  const base = { todos: [], sessions: [], interactions: [], decisionsNeeds: [], pairingRequests: [] };
  const question = { line: "line_a", at: AT, text: "Ready?" };
  const room = { id: "room_a", state: "open" as const, me: "mine", people: [], rev: 1, at: AT, unread: 0 };
  const pending = computeNeedsYou({ ...base, rooms: [{ ...room, prompts: [question] }] });
  expect(pending.count).toBe(1);
  expect(pending.actions).toEqual([{ kind: "room_question", room: room.id, prompt: question, id: question.line, revision: AT }]);
  expect(computeNeedsYou({ ...base, rooms: [room] }).count).toBe(0);
});
