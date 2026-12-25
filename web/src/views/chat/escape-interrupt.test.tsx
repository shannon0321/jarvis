// @vitest-environment jsdom
// Esc interrupts a running turn from the page and from the message box, and from nowhere else: not when it ends an input
// method's word, not from another field, not when it closes something that stands over the page, and not while something is
// written in the box, where Send has taken Stop's place.
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } } as unknown as typeof IntersectionObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
vi.mock("../../lib/store", async (load) => ({ ...(await load<typeof import("../../lib/store")>()), listenSession: () => () => {} }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));
import { DECISION_CUSTOM_ACTION } from "../../lib/decision-drafts";
import { applyCompleteSessions, reset } from "../../lib/store";
import type { ExternalDecision, Session } from "../../lib/types";
import { SearchField } from "../../ui/SearchField";
import { DecisionQuestionView } from "../assistant/DecisionCards";
import { MissionProvider } from "../cockpit/mission-context";
import { FloatingRail } from "../cockpit/RailHost";
import { WriteIn } from "./CardAnswerFields";
import { ChatView } from "./ChatView";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const working = { machine_id: "mac", session_id: "s1", title: "Checks", cwd: "/code", agent: "codex", status: "working", state: "working", pane_id: "%1", capabilities: { interrupt: true, send: true, terminal: true } } as Session;
const decision = { id: "d1", source: "persona.internal", state: "pending", state_hash: "h", card: { title: "Which?", actions: [{ id: "a", label: "A" }] } } as unknown as ExternalDecision;
let host: HTMLDivElement;
let root: Root;
let stops: string[];
const settle = async () => { for (let i = 0; i < 8; i++) await act(async () => { await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r, 0)); }); };
const show = async (over?: ReactElement) => {
  act(() => applyCompleteSessions([working]));
  act(() => root.render(<MissionProvider><ChatView mid="mac" sid="s1" /><div data-page />{over}</MissionProvider>));
  await settle();
};
const esc = async (at: string, init: KeyboardEventInit = {}) => {
  await act(async () => void document.querySelector(at)!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true, ...init })));
  await settle();
  return stops.length;
};

beforeEach(() => {
  localStorage.clear();
  stops = [];
  vi.stubGlobal("fetch", async (url: string) => {
    if (/interrupt/.test(url)) stops.push(url);
    return Response.json(url.includes("/items") ? { items: [], to_seq: 0 } : { settled: true });
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => { act(() => root.unmount()); host.remove(); reset(); vi.unstubAllGlobals(); });

it.each([["the page", "[data-page]"], ["the message box", "textarea[data-composer-input]"]])("interrupts from %s", async (_, at) => {
  await show();
  expect(await esc(at)).toBe(1);
});

it.each([["the page", "[data-page]"], ["the message box", "textarea[data-composer-input]"]])("stops nothing from %s while a draft is in the box, and stops again once it is cleared", async (_, at) => {
  await show();
  const box = () => document.querySelector<HTMLTextAreaElement>("textarea[data-composer-input]")!;
  const write = async (text: string) => {
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), text);
      box().dispatchEvent(new Event("input", { bubbles: true }));
    });
    await settle();
  };
  const stop = () => document.querySelector('[data-testid="composer-stop"]');
  expect(stop()).not.toBeNull();
  await write("half a sentence");
  expect(stop()).toBeNull();
  expect(await esc(at)).toBe(0);
  expect(await esc(at)).toBe(0);
  expect(box().value).toBe("half a sentence");
  await write("");
  expect(stop()).not.toBeNull();
  expect(await esc(at)).toBe(1);
});

it("the Stop button stops as before", async () => {
  await show();
  await act(async () => document.querySelector<HTMLButtonElement>('[data-testid="composer-stop"]')!.click());
  await settle();
  expect(stops).toHaveLength(1);
});

const FIELDS: [string, ReactElement, string][] = [
  ["a search", <SearchField value="ni hao" onChange={() => {}} placeholder="x" label="probe" />, 'input[aria-label="probe"]'],
  ["a question's answer", <WriteIn value="" onChange={() => {}} onEnter={() => {}} placeholder="w" label="probe" />, 'input[aria-label="probe"]'],
  ["a decision's note", <DecisionQuestionView d={decision} draft={{ selection: DECISION_CUSTOM_ACTION, customText: "" }} busy={false} onEdit={() => {}} onSubmit={() => {}} onDismiss={() => {}} />, '[data-testid="decision-custom-input"]'],
];
it.each(FIELDS)("never from %s, composing or not", async (_, field, at) => {
  await show(field);
  for (const init of [{ isComposing: true }, { keyCode: 229 }, {}]) expect(await esc(at, init)).toBe(0);
});

it("never by ending a word in the message box", async () => {
  await show();
  expect(await esc("textarea[data-composer-input]", { isComposing: true })).toBe(0);
});

it("never by closing the rail that floats over the page", async () => {
  await show(<FloatingRail column={{ over: 1 }} bar={null} />);
  expect(await esc("body")).toBe(0);
});
