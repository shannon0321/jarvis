// @vitest-environment jsdom
// An agent that writes hardly any words makes one turn of a thousand rows, which the chat draws as one collapsed line: the
// whole view is about one screen, so its top (older pages load) is its end too (following resumes). Scrolling up there
// asked for the same older page again and again and never kept it. The real chat and transcript, against a hub that is
// slow to read such a conversation.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ItemsEvent, listenSession } from "../../lib/store";
import type { Item, Session } from "../../lib/types";

type SessionListener = Parameters<typeof listenSession>[2];

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = (q: string) => ({ matches: q.includes("pointer: fine"), addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
});
vi.mock("./Composer", async (importOriginal) => ({ ...await importOriginal<typeof import("./Composer")>(), Composer: () => null }));
vi.mock("./NavRail", async (importOriginal) => ({ ...await importOriginal<typeof import("./NavRail")>(), NavRail: () => null }));
vi.mock("../../lib/panel", async (importOriginal) => ({ ...await importOriginal<typeof import("../../lib/panel")>(), usePanel: () => null }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));
const live = vi.hoisted(() => ({ listeners: new Set<Partial<SessionListener>>() }));
vi.mock("../../lib/store", async (importOriginal) => {
  const store = await importOriginal<typeof import("../../lib/store")>();
  return { ...store, listenSession: (...args: Parameters<typeof store.listenSession>) => {
    live.listeners.add(args[2]);
    const off = store.listenSession(...args);
    return () => { live.listeners.delete(args[2]); off(); };
  } };
});

import { applyCompleteSessions, reset } from "../../lib/store";
const { ChatView } = await import("./ChatView");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const LIMIT = 512;
const row = { machine_id: "box", session_id: "s1", title: "s1", cwd: "/code", status: "working", state: "working" } as Session;
let lines: Item[] = [];
const at = (n: number) => new Date(Date.UTC(2026, 11, 22, 8) + n * 1000).toISOString();
/** One question and one very long turn: thinking, a call and its result, over and over, and hardly any words. */
function longTurn(rounds: number): Item[] {
  const out: Item[] = [{ id: "1", seq: 1, ts: at(1), role: "user", kind: "text", text: "The question" }];
  for (let i = 0; i < rounds; i++) {
    const n = out.length + 1;
    out.push(
      { id: `${n}`, seq: n, ts: at(n), role: "assistant", kind: "thinking", text: `Thought ${i}` },
      { id: `${n + 1}`, seq: n + 1, ts: at(n + 1), role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: `c${i}`, tool_input: { command: `step ${i}` } },
      { id: `${n + 2}`, seq: n + 2, ts: at(n + 2), role: "user", kind: "tool_result", tool_use_id: `c${i}`, text: `out ${i}` },
    );
  }
  out.push({ id: `${out.length + 1}`, seq: out.length + 1, ts: at(out.length + 1), role: "assistant", kind: "text", text: "The latest words" });
  return out;
}
/** As the node folds a page: a tool whose pair is across the page boundary stays raw. */
function folded(page: Item[]): Item[] {
  const uses = new Set(page.filter((i) => i.kind === "tool_use").map((i) => i.tool_use_id));
  const results = new Set(page.filter((i) => i.kind === "tool_result").map((i) => i.tool_use_id));
  const foldable = (i: Item) => i.kind === "thinking" || (uses.has(i.tool_use_id) && results.has(i.tool_use_id));
  const out: Item[] = [];
  for (let i = 0; i < page.length;) {
    let j = i;
    while (j < page.length && foldable(page[j])) j++;
    if (j - i > 2) {
      const last = page[j - 1];
      out.push({ id: `fold:${page[i].id}`, seq: page[i].seq, ts: page[i].ts, role: "assistant", kind: "fold",
        fold: { items: j - i, tools: Math.floor((j - i) / 3), thoughts: Math.floor((j - i) / 3), through_seq: last.seq, through_id: last.id, until: last.ts } } as Item);
      i = j;
    } else out.push(page[i++]);
  }
  return out;
}

const log: string[] = [];
/** What an older page takes to read. */
const SLOW = 1500;
function serve(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), "https://example.org");
  if (!url.pathname.endsWith("/items") || url.searchParams.has("user_inputs")) return Promise.resolve(new Response("{}", { status: 200 }));
  const q = url.searchParams;
  const before = Number(q.get("before_seq") ?? 0);
  const name = before ? `before ${before}` : q.has("through_seq") ? `range ${q.get("from_seq")}-${q.get("through_seq")}` : q.has("after_seq") ? `after ${q.get("after_seq")}` : "newest";
  log.push(name);
  let body: unknown;
  if (q.has("through_seq")) {
    const rows = lines.filter((l) => l.seq >= Number(q.get("from_seq")) && l.seq <= Number(q.get("through_seq")));
    body = { items: rows, more: false, folded_range: true, history: "h", from_seq: Number(q.get("from_seq")), to_seq: rows.at(-1)?.seq };
  } else if (q.has("after_seq")) {
    body = { items: lines.filter((l) => l.seq > Number(q.get("after_seq"))), history: "h", from_seq: Number(q.get("after_seq")), to_seq: lines.length, has_more: false };
  } else {
    const end = before ? before - 1 : lines.length;
    const start = Math.max(0, end - LIMIT);
    body = { items: folded(lines.slice(start, end)), history: "h", has_more: start > 0, from_seq: start, to_seq: end };
  }
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => resolve(new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } })), before ? SLOW : 5);
    init?.signal?.addEventListener("abort", () => { clearTimeout(timer); log.push(`abort ${name}`); reject(new DOMException("aborted", "AbortError")); });
  });
}

let host: HTMLDivElement;
let root: Root;
let size = { scrollHeight: 0, clientHeight: 800 };
let top = 0;
const tick = async (ms: number) => { await act(async () => { await vi.advanceTimersByTimeAsync(ms); }); };
beforeEach(() => {
  vi.useFakeTimers();
  localStorage.clear();
  log.length = 0;
  vi.stubGlobal("fetch", vi.fn(serve));
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(() => size.scrollHeight);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(() => size.clientHeight);
  top = 0;
  vi.spyOn(HTMLElement.prototype, "scrollTop", "get").mockImplementation(() => top);
  vi.spyOn(HTMLElement.prototype, "scrollTop", "set").mockImplementation((v: number) => { top = Math.max(0, Math.min(v, size.scrollHeight - size.clientHeight)); });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  vi.restoreAllMocks();
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
const scroller = () => host.querySelector<HTMLElement>("[data-chat-scroll]")!;
const wheel = (deltaY: number) => act(() => {
  scroller().dispatchEvent(new WheelEvent("wheel", { deltaY, bubbles: true }));
  const was = top;
  scroller().scrollTop = top + deltaY;
  if (top !== was) scroller().dispatchEvent(new Event("scroll"));
});

const text = () => host.querySelector("[data-chat-content]")?.textContent ?? "";
const older = () => log.filter((entry) => entry.includes("before"));

async function open(rounds: number, scrollHeight: number) {
  lines = longTurn(rounds);
  size = { scrollHeight, clientHeight: 800 };
  act(() => applyCompleteSessions([row]));
  act(() => root.render(<ChatView mid="box" sid="s1" inPage />));
  for (let i = 0; i < 5; i++) await tick(50);
  act(() => scroller().dispatchEvent(new Event("scroll"))); // as a browser says once the chat settled at its end
  expect(text()).toContain("The latest words");
  expect(text()).not.toContain("The question"); // the newest page starts inside the turn
  expect(older()).toEqual([]);
}

describe("older pages of one very long turn", () => {
  it("reaches the earlier message after one upward scroll across pages of the same folded work", async () => {
    await open(1000, 6_000);
    expect(host.querySelectorAll("[data-group-id]")).toHaveLength(1);
    wheel(-5_200);
    await tick(SLOW);
    expect(text()).not.toContain("The question");
    expect(host.querySelector("[data-loading-earlier]")).not.toBeNull();
    await tick(4 * SLOW);
    expect(older()).toEqual(["before 2491", "before 1979", "before 1467", "before 955", "before 443"]);
    expect(text()).toContain("The question");
    expect(host.querySelectorAll("[data-group-id]")).toHaveLength(1);
    expect(host.querySelector("[data-loading-earlier]")).toBeNull();
  });

  it.each([["fits the view", 700], ["is just taller than the view", 860]])("load once each and stay when the chat %s", async (_, height) => {
    await open(500, height);
    // The reader keeps scrolling up, with the small moves back that a wheel or a trackpad makes.
    for (let i = 0; i < 12; i++) {
      wheel(-40);
      await tick(200);
      wheel(3);
      await tick(300);
    }
    await tick(2 * SLOW);
    expect(older()).toEqual(["before 991", "before 479"]);
    expect(text()).toContain("The question");
    expect(host.querySelector("[data-loading-earlier]")).toBeNull();

    // Back at the end, with the turn still going: its start stays, and moving up again loads nothing.
    wheel(100);
    await tick(50);
    const next = lines.length + 1;
    const said: Item = { id: `${next}`, seq: next, ts: at(next), role: "assistant", kind: "text", text: "Newer words" };
    lines = [...lines, said];
    act(() => { for (const listener of live.listeners) listener.items?.({ items: [said], history: "h", from_seq: next - 1, to_seq: next } as ItemsEvent); });
    await tick(50);
    wheel(-40);
    await tick(2 * SLOW);
    expect(text()).toContain("Newer words");
    expect(text()).toContain("The question");
    expect(older()).toHaveLength(2);
  });

  it("still gives up an older page when the reader goes back to the end of a tall chat", async () => {
    await open(500, 6_000);
    wheel(-5_000);
    await tick(200);
    expect(older()).toEqual(["before 991"]);
    wheel(5_200);
    await tick(2 * SLOW);
    expect(older()).toEqual(["before 991", "abort before 991"]);
    expect(host.querySelector("[data-loading-earlier]")).toBeNull();
  });
});
