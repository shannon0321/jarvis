// @vitest-environment jsdom
// The way to an agent's terminal from its chat (#7343), a row of the title's menu that switches its page in place. While the
// conversation is shown, the title carries the attention dot when the terminal waits on a dialog: herdr calls the agent blocked.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } } as unknown as typeof IntersectionObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
vi.mock("../../lib/store", async (load) => ({
  ...(await load<typeof import("../../lib/store")>()),
  listenSession: () => () => {},
}));
vi.mock("../../lib/panel", async (load) => ({ ...(await load<typeof import("../../lib/panel")>()), usePanel: () => null }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));

import { noteArchivedList } from "../../lib/agent-archives";
import { SESSIONS_LOOKUP_FEATURE } from "../../lib/runtime-list";
import { applyCompleteSessions, reset, setOutbox } from "../../lib/store";
import type { Session } from "../../lib/types";
import { t } from "../../i18n";
import { ChatView } from "./ChatView";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const row = (x: Partial<Session> = {}): Session => ({ machine_id: "mac", session_id: "s1", title: "Checks", cwd: "/code", agent: "codex", status: "idle", state: "idle", ...x }) as Session;
const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  localStorage.clear();
  vi.stubGlobal("fetch", vi.fn((url: string) => Promise.resolve(new Response(JSON.stringify(String(url).includes("/items") ? { items: [], to_seq: 0 } : {}), { status: 200, headers: { "Content-Type": "application/json" } }))));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  noteArchivedList([]);
  vi.unstubAllGlobals();
});

async function open(view: React.ReactElement, session = row()) {
  act(() => applyCompleteSessions([session]));
  act(() => root.render(view));
  for (let i = 0; i < 6; i++) await settle();
}
const title = () => host.querySelector<HTMLElement>("[data-chat-title]")!;
const dot = () => title().querySelector("[data-title-waits]");
/** Whether the menu leads to the terminal. */
async function offered(): Promise<boolean> {
  act(() => title().click());
  await settle();
  const rows = [...document.querySelectorAll<HTMLElement>('[role="menu"] [role="menuitem"]')].map((x) => x.textContent ?? "");
  act(() => title().click());
  return rows.some((x) => x.startsWith(t("chat-title.terminal")));
}

it("on the agent's page the title's menu leads there, with no dot while nothing waits", async () => {
  await open(<ChatView mid="mac" sid="s1" inPage />);
  expect(dot()).toBeNull();
  expect(await offered()).toBe(true);
});

it("an agent herdr calls blocked marks the title", async () => {
  await open(<ChatView mid="mac" sid="s1" inPage />, row({ status: "blocked", state: "needs_you" }));
  expect(dot()).not.toBeNull();
});

it("a historical dialog refusal does not keep the title marked", async () => {
  await open(<ChatView mid="mac" sid="s1" inPage />);
  expect(dot()).toBeNull();
  act(() => setOutbox("mac/s1", [{ id: "m1", text: "go on", images: [], at: Date.now(), state: "failed", error: "x", code: "dialog_open" }]));
  await settle();
  expect(dot()).toBeNull();
});

it("an offline agent, or a chat that cannot show a terminal, offers none", async () => {
  await open(<ChatView mid="mac" sid="s1" inPage />, row({ status: "offline", state: "offline", capabilities: { read: true, terminal: false } as Session["capabilities"] }));
  expect(await offered()).toBe(false);
});

it("asks for no launchers and no models to show a chat that is not available", async () => {
  const sid = "codex-cache";
  const lookup = vi.fn((input: string) => {
    const path = String(input);
    const body = path.includes("/sessions?") ? { sessions: [], remove: [], has_more: false, revision: "1", total: 0 }
      : path.includes("/items") ? { items: [{ id: "reply", seq: 1, role: "assistant", kind: "text", text: "Cached reply", model: "model-from-transcript" }], to_seq: 1 } : {};
    return Promise.resolve(new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }));
  });
  vi.stubGlobal("fetch", lookup);
  const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
  act(() => applyCompleteSessions([row()], [], { conn: "online", features: [SESSIONS_LOOKUP_FEATURE] }));
  await act(async () => root.render(<ChatView mid="mac" sid={sid} inPage />));
  visibility.mockRestore();
  await vi.waitFor(() => expect(host.textContent).toContain("Cached reply"));
  expect(host.textContent).toContain(t("runtime-session.missing"));
  expect(lookup.mock.calls.map(([path]) => String(path)).filter((path) => path.includes("/launchers"))).toEqual([]);
});

it("has the archived title rather than the route's fallback", async () => {
  const sid = "codex-archived";
  act(() => noteArchivedList([row({ session_id: sid, archived: true, status: "offline", state: "offline",
    agent: "agy", title: "Archived review", model: "recorded-model" })]));
  act(() => root.render(<ChatView mid="mac" sid={sid} inPage />));
  await settle();
  expect(title().textContent).toBe("Archived review");
});
