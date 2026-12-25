// @vitest-environment jsdom
// The butler at the head of the column works from the first tool of Main's turn on, and Main's open chat is what has a call at once: it
// tells him of its own exchange, of no other Agent's, and not of the last one while the next message is on its way.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Item, Session } from "../../lib/types";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});
const transcript = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, preview: null, authoritative: true, foregroundEnded: false, reload: () => undefined }));
vi.mock("./useTranscript", () => ({ useTranscript: () => ({ ...transcript }) }));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("../../lib/router", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/router")>(), useRoute: () => ({ name: "persona" }) }));

const { ChatView } = await import("./ChatView");
const { useMainPose } = await import("../../lib/main-pose");
const { getState, reset, setOutbox, upsertSession } = await import("../../lib/store");
const { outboxKey } = await import("../../lib/outbox");
const { loadPages } = await import("../../lib/lazy-page");
await loadPages();
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const item = (id: string, seq: number, kind: Item["kind"], patch: Partial<Item> = {}) => ({ id, seq, kind, role: "assistant", ts: new Date().toISOString(), ...patch }) as Item;
const ask = item("ask", 1, "text", { role: "user", text: "Look at the tasks" });
const call = item("call", 2, "tool_use", { tool_use_id: "t1", tool_name: "mcp__persona__todo_list", tool_input: {} });
/** A turn whose row says nothing of a tool: every call of it falls between two rows. */
const row = (sid: string, state = "working") => ({ machine_id: "box", session_id: sid, title: sid, cwd: "/a", agent: "agy", assistant: sid === "main", status: state, state, updated_at: ask.ts, facets: { turn_phase: "thinking" } }) as Session;

let host: HTMLDivElement;
let root: Root;
const Pose = () => <i data-pose={useMainPose()} />;
const pose = () => host.querySelector("[data-pose]")!.getAttribute("data-pose");
const show = async (items: Item[], sid = "main") => {
  transcript.items = items;
  await act(async () => { root.render(<><Pose /><ChatView mid="box" sid={sid} /></>); await vi.dynamicImportSettled(); });
};

beforeEach(() => {
  localStorage.clear();
  Object.assign(transcript, { items: [], authoritative: true, foregroundEnded: false });
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  Object.assign(getState(), { loaded: true, todosLoaded: true, conn: "online", machines: [{ id: "box", name: "box", online: true }], assistant: { machine_id: "box", main: "main", conversations: [row("main")] } });
  act(() => { upsertSession(row("main")); upsertSession(row("worker")); });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  vi.unstubAllGlobals();
});

it("a call in Main's own chat, and in no other", async () => {
  await show([ask, call], "worker");
  expect(pose()).toBe("thinking");
  await show([ask]);
  expect(pose()).toBe("thinking");
  await show([ask, call]);
  expect(pose()).toBe("working");
});

it.each([
  ["while the next message is on its way", () => setOutbox(outboxKey("box", "main"), [{ id: "next", text: "And now?", images: [], at: Date.now(), state: "sending" }])],
  ["once its turn is known to be over", () => { transcript.foregroundEnded = true; }],
  ["on a page kept from before", () => { transcript.authoritative = false; }],
] as const)("not the last turn's call, %s", async (_, so) => {
  await act(async () => so());
  await show([ask, call]);
  expect(pose()).toBe("thinking");
});
