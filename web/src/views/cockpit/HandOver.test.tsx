// @vitest-environment jsdom
// A task that did not start, or stopped, given to Main with one press in the tray over Main's message box, over the real store, queue
// and outbox. The hub is faked, but what it lists is what the manager worked out for the very message the page sends
// (spec/fixtures/cockpit/handed_over.json, recorded by server/internal/assistant/handed_to_main_test.go).
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia = ((query: string) => ({ matches: query.includes("fine"), media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import story from "../../../../spec/fixtures/cockpit/handed_over.json";
import { t } from "../../i18n";
import { foldTray, setOpenNeed } from "../../lib/cockpit";
import { clearEchoes } from "../../lib/decision-echo";
import { resetCachedDecisions } from "../../lib/decisions";
import { clearInteractionDrafts } from "../../lib/interaction-drafts";
import { useNeedsYou } from "../../lib/needs-you";
import { outboxKey } from "../../lib/outbox";
import { runShortcut } from "../../lib/shortcuts";
import { applyCompleteSessions, getState, refresh, refreshTodos, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { Interaction, Session } from "../../lib/types";
import { Toasts } from "../../ui/atoms";
import { ChatDockCards } from "../chat/ChatDock";
import { MissionProvider } from "./mission-context";
import { MissionRail } from "./MissionRail";
import { NeedShortcut } from "./RailHost";
import { revealNeed } from "./reveal-need";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Kind = keyof typeof story;
/** The task's row as the manager lists it at that point of the story. */
const row = (kind: Kind, step: "asks" | "with_main" | "asks_anew") => story[kind][step] as unknown as Todo;
const KINDS = Object.keys(story) as Kind[];

let host: HTMLDivElement;
let root: Root;
let todos: Todo[];
/** What the owner's messages to Main said, as the hub got them, each with its id. */
let got: { id: string; text: string }[];
let hub: () => Response | Promise<Response>;
/** What the manager lists once it has accepted a message to Main; it tells the page, as it does of every change. */
let withMain: Todo[] | undefined;

const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setImmediate(r)); }); };
const frames = async () => { await act(async () => { for (let i = 0; i < 12; i++) await new Promise((r) => requestAnimationFrame(r)); }); await settle(); };
function Page() {
  return <MissionProvider>
    <div data-stage><div data-chat-dock>
      <ChatDockCards mid="mac" sid="main" isMain cards={{ pending: [], dockAnswered: [] }} focus={{ compactDock: false, short: false, keyboard: false, cardField: false, dismissKeyboard: () => {} }} />
      <textarea data-composer-input />
    </div></div>
    <MissionRail /><Badge /><NeedShortcut /><Toasts />
  </MissionProvider>;
}
/** The number on Main's row, and in the tab's title. */
const Badge = () => <output data-badge>{useNeedsYou().count}</output>;
const lists = async (...list: Todo[]) => { todos = list; await act(async () => refreshTodos()); await settle(); };
/** What the page says of the task: whether the tray asks it, the number on Main's row, and the task's own row, its mark and its words. */
const shown = () => {
  const task = document.querySelector("[data-rail-task]")!;
  return { asks: Boolean(tray()), badge: Number(document.querySelector("[data-badge]")!.textContent), mark: task.querySelector<HTMLElement>("[data-mark]")!.dataset.mark, words: task.parentElement!.querySelector(".ck-words")?.textContent };
};
const show = async (...list: Todo[]) => {
  todos = list;
  await refresh();
  act(() => { Object.assign(getState(), { conn: "online" }); });
  await act(async () => root.render(<Page />));
  await settle();
};
/** The page is opened anew: it knows what the hub and this browser's storage have, and nothing else. */
const reload = async () => {
  await act(async () => root.unmount());
  act(() => clearEchoes());
  reset();
  root = createRoot(host);
  await show(...todos);
};
const later = async (ms: number) => { await act(async () => void vi.advanceTimersByTime(ms)); await settle(); };
const tray = () => document.querySelector("[data-decision-dock]");
const hand = () => [...document.querySelectorAll<HTMLButtonElement>("[data-testid=recovery-hand]")].at(-1)!;
const press = async (times = 1) => { await act(async () => { const button = hand(); for (let i = 0; i < times; i++) button.click(); }); await settle(); };
/** The tag has another name on its way to the hub. */
const said = () => got.map(({ text }) => text.replace(/(<\/?)\w+(-context)/g, "$1persona$2"));
const kept = () => (getState().outbox[outboxKey("mac", "main")] ?? []).map(({ state, text }) => [state, text]);

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  history.replaceState(null, "", "/");
  vi.spyOn(Element.prototype, "getClientRects").mockReturnValue([new DOMRect(0, 0, 10, 10)] as unknown as DOMRectList);
  localStorage.clear();
  sessionStorage.clear();
  resetCachedDecisions();
  got = [];
  hub = () => Response.json({});
  withMain = undefined;
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    const path = new URL(url, location.href).pathname;
    if (path.endsWith("/sessions/mac/main/messages")) {
      const { client_msg_id: id, text } = JSON.parse(String(init!.body));
      got.push({ id, text });
      const reply = await hub();
      if (withMain && reply.ok) {
        todos = withMain;
        void refreshTodos();
      }
      return reply;
    }
    if (path.endsWith("/todos")) return Response.json({ todos });
    if (path.endsWith("/assistant")) return Response.json({ machine_id: "mac", main: "main", conversations: [] });
    return Response.json(path.endsWith("/decisions") ? { decisions: [] } : {});
  });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  act(() => { foldTray(false); setOpenNeed(undefined); clearEchoes(); });
  reset();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it.each(KINDS)("goes to Main with one press in the tray, names the task, and opens nothing: %s", async (kind) => {
  await show(row(kind, "asks"));
  expect(hand().textContent).toBe(t("cockpit.recover_hand"));
  expect(hand().textContent).not.toMatch(/…|\.\.\./); // it does what it says, and asks nothing first
  await press();
  // to the letter what the manager was given as the rows were recorded
  expect(said()).toEqual([story[kind].message]);
  await frames();
  expect(document.querySelector("[role=dialog]")).toBeNull();
  expect(tray()).toBeNull(); // it is answered: nothing waits for the owner there
});

it.each(KINDS)("is Main's everywhere while the manager says so, and the owner's again as it says that: %s", async (kind) => {
  const asks = row(kind, "asks"), mains = { asks: false, badge: 0, mark: "handed", words: t("cockpit.with_main") };
  await show(asks);
  const owners = shown();
  expect(owners).toMatchObject({ asks: true, badge: 1 });
  withMain = [row(kind, "with_main")];
  await press();
  expect(shown()).toEqual(mains);
  // Main's turn is over and nothing changed: the very same question, on the page that gave it away too
  await lists(asks);
  await later(5000);
  expect(shown()).toEqual(owners);
  await press();
  expect(got).toHaveLength(2);
  expect(shown()).toEqual(mains);
  await reload();
  expect(shown()).toEqual(mains);
  // it failed again while Main was at it
  await lists(row(kind, "asks_anew"));
  expect(shown()).toEqual(owners);
  await press();
  expect(got).toHaveLength(3);
});

it("leaves the tray as it is pressed and goes once, pressed twice while the hub is slow", async () => {
  let arrive!: (reply: Response) => void;
  hub = () => new Promise((done) => { arrive = done; });
  await show(row("failed_start", "asks"));
  await press(2);
  expect(tray()).toBeNull();
  arrive(Response.json({}));
  await settle();
  expect([tray(), got.length]).toEqual([null, 1]);
});

it("is back in the tray as it was when it is refused, which its message in Main says, and goes again as that message", async () => {
  hub = () => Response.json({ error: "The computer is away", delivered: "none" }, { status: 400 });
  await show(row("failed_start", "asks"));
  const before = tray()!.textContent;
  await press();
  expect(tray()!.textContent).toBe(before);
  const { message } = story.failed_start;
  expect(kept()).toEqual([["failed", expect.any(String)]]);
  expect(hand().disabled).toBe(false);
  hub = () => Response.json({});
  await press();
  expect(said()).toEqual([message, message]);
  expect(kept()).toEqual([["sent", expect.any(String)]]); // no second one beside it
  expect(tray()).toBeNull();
});

it("is not asked for again, and the next question that comes takes no keyboard for it", async () => {
  await show(row("failed_start", "asks"));
  await press();
  // "Review" on the page of the task's Agent, and the key that goes to the next question
  await act(async () => revealNeed(`task_action:todo_1@${todos[0].view!.since}`));
  let found = true;
  await act(async () => { found = runShortcut("next-need"); });
  expect(found).toBe(false);
  expect(tray()).toBeNull();
  const box = document.querySelector<HTMLTextAreaElement>("[data-composer-input]")!;
  act(() => box.focus());
  await lists(...todos, { ...row("failed_start", "asks_anew"), id: "other" });
  expect(tray()).not.toBeNull();
  expect(document.activeElement).toBe(box);
  await act(async () => { found = runShortcut("next-need"); });
  await settle();
  expect(found).toBe(true);
  expect(tray()!.contains(document.activeElement)).toBe(true);
});

/** Three questions of one Agent, the oldest first in the tray. */
const three = ["a", "b", "c"].map((id, i) => ({ id: `q-${id}`, kind: "question", machine_id: "mac", session_id: "s1", created_at: `2026-11-10T08:0${i}:00Z`,
  questions: [{ question: `Which port for ${id}?`, options: [{ label: "8080" }, { label: "9090" }] }] }) as Interaction);
const worker: Session = { machine_id: "mac", session_id: "s1", title: "Worker", cwd: "/w", status: "needs_you", state: "needs_you", updated_at: "2026-11-10T08:00:00Z" };
const asked = () => tray()!.querySelector("[data-open-need] [data-card-frame-title]")?.textContent?.match(/Which port for (\w)/)?.[1];
const click = async (el: HTMLElement) => { await act(async () => { el.focus(); el.click(); }); await settle(); };
/** Opens the `n`th question of the run by its piece of the line in the head. */
const piece = (n: number) => click(tray()!.querySelectorAll<HTMLButtonElement>("[data-seg]")[n]);
/** Chooses an answer on the open card, which then goes on to the next question with none. */
const choose = async () => {
  await click([...tray()!.querySelectorAll<HTMLButtonElement>("[data-open-need] [data-card-frame] button[aria-pressed]")].find((b) => b.textContent!.includes("8080"))!);
  await later(120);
};
const next = async () => { await act(async () => void runShortcut("next-need")); await settle(); };
const deck = async () => {
  clearInteractionDrafts();
  await show();
  await act(async () => { Object.assign(getState(), { interactions: three }); applyCompleteSessions([worker]); });
  await settle();
};

it("goes on from the open question to the next with no answer chosen, over those that have one", async () => {
  await deck();
  expect(asked()).toBe("a");
  await piece(1);
  await choose();
  expect(asked()).toBe("c");
  await piece(0);
  await next();
  expect(asked()).toBe("c");
  await next(); // round again, past b
  expect(asked()).toBe("a");
  expect(tray()!.contains(document.activeElement)).toBe(true);
});

it("goes past the open question from outside once that has its answer, and round as before once all have one", async () => {
  await deck();
  await piece(1);
  await choose(); // c is open now, b has its answer
  await piece(1);
  const box = document.querySelector<HTMLTextAreaElement>("[data-composer-input]")!;
  act(() => box.focus());
  await next();
  expect(asked()).toBe("c"); // not b again
  act(() => box.focus());
  await next();
  expect(asked()).toBe("c"); // an open question with no answer is come back to as before
  await choose(); // then a, the one with none
  expect(asked()).toBe("a");
  await choose();
  expect(document.activeElement).toBe(tray()!.querySelector("[data-testid=tray-send]"));
  await next();
  expect(asked()).toBe("b"); // every one has its answer: round as before
});
