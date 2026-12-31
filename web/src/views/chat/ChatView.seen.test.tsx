// @vitest-environment jsdom
// An agent's chat offers to acknowledge a result while its transcript is visible.
import { act, StrictMode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import sessions from "../../../../spec/fixtures/wire/sessions.json";
import type { ReadPosition } from "../../lib/seen-outbox";
import type { Item, Session } from "../../lib/types";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  HTMLElement.prototype.scrollTo = () => {};
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});

const captured = vi.hoisted(() => ({
  session: { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "done", state: "unread" } as Session,
  send: undefined as undefined | ((out: { text: string; images: [] }) => Promise<boolean>),
  views: [] as string[],
  released: [] as string[],
  receipt: vi.fn(),
}));

vi.mock("./Composer", async (importOriginal) => ({ ...await importOriginal<typeof import("./Composer")>(), Composer: ({ onSend }: { onSend: NonNullable<typeof captured.send> }) => { captured.send = onSend; return null; } }));
const transcript = vi.hoisted(() => ({ items: [] as Item[], history: "history-a", readCompletion: undefined as string | undefined, firstRead: true, authoritative: true, loading: false, error: "", hasMore: false, preview: null }));
vi.mock("./useTranscript", () => ({ useTranscript: () => transcript }));
vi.mock("../../lib/store", async (importOriginal) => {
  const store = await importOriginal<typeof import("../../lib/store")>();
  return {
    ...store,
    getSession: () => captured.session,
    markResultSeen: (row: Session, position?: ReadPosition) => captured.receipt(row.completed_at, position),
    useStore: <T,>(select: (s: ReturnType<typeof store.getState>) => T) => select({
      ...store.getState(), sessions: { hub: [captured.session] },
      assistant: captured.session.assistant ? { main: "c1", conversations: [captured.session] } as ReturnType<typeof store.getState>["assistant"] : null,
    }),
  };
});
vi.mock("./result-seen", () => ({
  viewSession: (mid: string, sid: string, reads: (row: Session) => boolean, position?: ReadPosition) => {
    captured.views.push(`${mid}/${sid}`);
    if (reads(captured.session)) captured.receipt(captured.session.completed_at, position);
    return () => captured.released.push(`${mid}/${sid}`);
  },
}));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("../../lib/router", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../lib/router")>(),
  useRoute: () => ({ name: "session", mid: "hub", id: "c1" }),
}));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));
vi.mock("../assistant/AssistantChat", () => ({
  AssistantFace: () => null,
  CompactionStrip: () => null,
  useMainActions: () => ({ items: [], info: () => "", dialogs: null }),
}));
vi.mock("../assistant/Tasks", () => ({
  DayLine: () => null,
  FeedLineView: () => null,
  RouteChip: () => null,
  AssistantActionBar: () => null,
  TaskDock: () => null,
  TaskQuestions: () => null,
}));

const { ChatView } = await import("./ChatView");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
const main = () => root.render(<ChatView mid="hub" sid="c1" />);
const [completedRow] = sessions.find((s) => s.name === "sessions_completed_unread")!.input.sessions as Session[];
const completedMain = { ...completedRow, machine_id: "hub", session_id: "c1", assistant: true };
const visibleScroller = () => vi.spyOn(HTMLElement.prototype, "getClientRects").mockImplementation(function (this: HTMLElement) {
  return this.hasAttribute("data-chat-scroll") ? Object.assign([new DOMRect(0, 0, 360, 400)], { item: () => null }) : Object.assign([], { item: () => null });
});
beforeEach(() => {
  captured.session = { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "done", state: "unread" };
  transcript.readCompletion = undefined;
  transcript.items = [{ id: "reply", seq: 1, role: "assistant", kind: "text", text: "Finished." }];
  captured.send = undefined;
  captured.views = [];
  captured.released = [];
  captured.receipt.mockClear();
  localStorage.clear();
  vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response("{}", { status: 200 }))));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("an agent's chat on screen", () => {
  it("is viewed while it is shown, and let go when another one opens", () => {
    act(() => root.render(<ChatView mid="hub" sid="c1" inPage />));
    expect(captured.views).toEqual(["hub/c1"]);
    act(() => root.render(<ChatView mid="hub" sid="c2" inPage />));
    expect(captured.released).toEqual(["hub/c1"]);
    expect(captured.views).toEqual(["hub/c1", "hub/c2"]);
  });

  it("offers the transcript again when the foreground stops", () => {
    act(() => root.render(<ChatView mid="hub" sid="c1" inPage />));
    captured.session = { ...captured.session, state: "working", status: "working" };
    act(() => root.render(<ChatView mid="hub" sid="c1" inPage />));
    captured.session = { ...captured.session, state: "unread", status: "done" };
    act(() => root.render(<ChatView mid="hub" sid="c1" inPage />));
    expect(captured.released).toEqual(["hub/c1"]);
    expect(captured.views).toEqual(["hub/c1", "hub/c1"]);
  });
});

it("removes the sending bubble when its transcript echo arrives under StrictMode", async () => {
  const text = "Example message for StrictMode";
  const render = () => root.render(<StrictMode><ChatView mid="hub" sid="c1" inPage /></StrictMode>);
  await act(async () => render());
  await act(async () => { expect(await captured.send!({ text, images: [] })).toBe(true); });
  expect(host.querySelectorAll("[data-user-bubble]:not([data-items])")).toHaveLength(1);
  expect(host.querySelector("[data-user-bubble]")?.textContent).toContain(text);

  transcript.items = [{ id: "echo-1", seq: 1, role: "user", kind: "text", text, ts: new Date().toISOString() } as Item];
  await act(async () => render());
  expect(host.querySelectorAll("[data-user-bubble]:not([data-items])")).toHaveLength(0);
  expect(host.querySelectorAll("[data-user-bubble]")).toHaveLength(1);
  expect(host.querySelector('[data-user-bubble][data-items="echo-1"]')?.textContent).toContain(text);
});

it.each(["visible", "hidden", "resumed"])("classifies replies delivered while %s at the bottom", async (delivery) => {
  const page = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  visibleScroller();
  captured.session = { ...completedMain, state: "working", status: "working", completed_at: undefined };
  transcript.items = [{ id: "question", seq: 8, role: "user", kind: "text", text: "Question" }];
  await act(async () => main());
  const showPage = (state: DocumentVisibilityState) => act(async () => {
    page.mockReturnValue(state);
    document.dispatchEvent(new Event("visibilitychange"));
  });
  if (delivery !== "visible") await showPage("hidden");
  if (delivery === "resumed") await showPage("visible");
  transcript.items = [...transcript.items, { id: "first", seq: 9, role: "assistant", kind: "text", text: "Reply" }];
  await act(async () => main());
  if (delivery === "hidden") await showPage("visible");
  captured.session = completedMain;
  transcript.readCompletion = completedMain.completed_at;
  await act(async () => main());
  expect(Boolean(host.querySelector("[data-unread-divider]"))).toBe(delivery !== "visible");
  expect(captured.receipt.mock.calls).toEqual(delivery === "visible" ? [[completedMain.completed_at, { seq: 9, history: "history-a" }]] : []);
});

it("preserves Main's unread boundary on automatic bottom placement and dismisses it explicitly", async () => {
  vi.useFakeTimers();
  visibleScroller();
  const originalAnimation = Object.getOwnPropertyDescriptor(Element.prototype, "animate");
  let finishExit!: () => void;
  const finished = new Promise<void>((resolve) => { finishExit = resolve; });
  const animate = vi.fn(() => ({ finished, cancel: vi.fn() }));
  Object.defineProperty(Element.prototype, "animate", { configurable: true, value: animate });
  const rect = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return new DOMRect(0, this.hasAttribute("data-unread-divider") ? -100 : 0, 360, this.hasAttribute("data-chat-scroll") ? 400 : 20);
  });
  try {
    const completed = completedMain;
    captured.session = completed;
    transcript.readCompletion = completed.completed_at;
    transcript.items = [
      { id: "old", seq: 7, role: "assistant", kind: "text", text: "Read" },
      { id: "mine", seq: 8, role: "user", kind: "text", text: "Question" },
      { id: "first", seq: 9, role: "assistant", kind: "text", text: "First reply" },
      { id: "next", seq: 10, role: "user", kind: "text", text: "Next" },
      { id: "second", seq: 11, role: "assistant", kind: "text", text: "Second reply", ts: "2026-01-02T03:04:04Z" },
    ];
    await act(async () => root.render(<ChatView mid="hub" sid="c1" />));
    await act(async () => { await vi.dynamicImportSettled(); await vi.advanceTimersByTimeAsync(300); });
    await act(async () => { host.querySelector("[data-chat-scroll]")!.dispatchEvent(new Event("scroll")); });
    expect(captured.views).toEqual([]);
    const divider = host.querySelector("[data-unread-divider]")!;
    expect(divider.closest("[data-segment]")?.textContent).toContain("Question");
    expect(host.querySelector("[data-unread-jump]")?.textContent).toContain("2");
    captured.session = { ...completed, status: "working", state: "working" };
    transcript.items = [...transcript.items, { id: "live", seq: 12, role: "assistant", kind: "text", text: "More", ts: "2026-01-02T03:04:06Z" }];
    await act(async () => root.render(<ChatView mid="hub" sid="c1" />));
    expect(host.querySelector("[data-unread-divider]")).toBe(divider);
    expect(host.querySelector("[data-unread-jump]")?.textContent).toContain("3");
    expect(captured.views).toEqual([]);

    await act(async () => host.querySelector<HTMLButtonElement>("[data-unread-dismiss]")!.click());
    expect(captured.receipt.mock.calls).toEqual([[completed.completed_at, { seq: 11, history: "history-a" }]]);
    expect(host.querySelector("[data-unread-divider]")).toBeNull();
    expect(host.querySelector("[inert] [data-unread-dismiss]")).toBeTruthy();
    expect(animate).toHaveBeenCalledWith(expect.any(Array), expect.objectContaining({ duration: 180 }));
    transcript.items = [...transcript.items, { id: "more", seq: 13, role: "assistant", kind: "text", text: "Still writing", ts: "2026-01-02T03:04:07Z" }];
    await act(async () => main());
    await act(async () => { finishExit(); await finished; });
    expect(host.querySelector("[data-unread-jump]")).toBeNull();
    expect(host.querySelector("[data-unread-divider]")).toBeNull();

    captured.session = { ...completed, completed_at: "2026-01-02T03:04:08Z" };
    transcript.readCompletion = captured.session.completed_at;
    await act(async () => main());
    expect(host.querySelector("[data-unread-divider]")).toBeNull();
    expect(captured.receipt.mock.lastCall).toEqual([captured.session.completed_at, { seq: 13, history: "history-a" }]);
  } finally {
    transcript.readCompletion = undefined;
    vi.useRealTimers();
    rect.mockRestore();
    if (originalAnimation) Object.defineProperty(Element.prototype, "animate", originalAnimation);
    else delete (Element.prototype as { animate?: unknown }).animate;
  }
});

it("shows the unread pill without painting over the conversation", async () => {
  vi.useFakeTimers();
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return new DOMRect(0, this.hasAttribute("data-unread-divider") ? -100 : 0, 360, this.hasAttribute("data-chat-scroll") ? 400 : 20);
  });
  try {
    captured.session = completedMain;
    transcript.readCompletion = completedMain.completed_at;
    transcript.items = [
      { id: "question", seq: 8, role: "user", kind: "text", text: "Question" },
      { id: "first", seq: 9, role: "assistant", kind: "text", text: "Unread reply" },
    ];
    await act(async () => main());
    await act(async () => { await vi.dynamicImportSettled(); await vi.advanceTimersByTimeAsync(300); });
    const pill = host.querySelector("[data-unread-jump]")!;
    expect(pill.parentElement?.parentElement?.className).not.toMatch(/bg-|from-|via-/);
  } finally {
    vi.useRealTimers();
  }
});
