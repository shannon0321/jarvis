// @vitest-environment jsdom
// The "Loading earlier messages" row is drawn over the chat's top padding, out of the flow: an older page starting or
// landing moves nothing on screen.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Item, Session } from "../../lib/types";

// a phone (under 640 px, touch) or a desktop (a mouse), as the test says
const media = vi.hoisted(() => {
  const state = { phone: false };
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = (query: string) => ({
    media: query,
    get matches() { return state.phone ? /max-width: (767|1023)px|hover: none|pointer: coarse/.test(query) : /pointer: *fine|hover: *hover/.test(query); },
    addEventListener() {},
    removeEventListener() {},
  });
  g.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  g.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } };
  return state;
});

const transcript = vi.hoisted(() => ({ items: [] as Item[], loading: false, error: "", hasMore: false, preview: null, loadingEarlier: false }));
vi.mock("./useTranscript", () => ({ useTranscript: () => transcript }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));

const { ChatView } = await import("./ChatView");
const { reset, upsertSession } = await import("../../lib/store");
const { t } = await import("../../i18n");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const agent = { machine_id: "mac", session_id: "s1", title: "Checks", cwd: "/code", status: "idle", state: "idle" } as Session;
const reply = { id: "i1", seq: 1, role: "assistant", kind: "text", text: "Done.", ts: "2026-11-06T00:00:00Z" } as Item;

let host: HTMLDivElement;
let root: Root;
const flush = async () => {
  for (let i = 0; i < 6; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
};

beforeEach(() => {
  localStorage.clear();
  Object.assign(transcript, { items: [reply], hasMore: false, loadingEarlier: false });
  vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } })));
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

it("draws Loading earlier messages out of the flow, over the chat's top padding", async () => {
  media.phone = true;
  upsertSession(agent);
  Object.assign(transcript, { hasMore: true, loadingEarlier: true });
  act(() => root.render(<ChatView mid="mac" sid="s1" inPage />));
  await flush();
  const status = [...host.querySelectorAll('[data-chat-scroll] [role="status"]')].find((s) => s.textContent?.includes(t("chat-chatview.loading_earlier")))!;
  expect(status).toBeDefined();
  const row = status.parentElement!;
  expect(row.hasAttribute("data-loading-earlier")).toBe(true);
  expect(row.className.split(" ")).toEqual(expect.arrayContaining(["absolute", "pointer-events-none", "top-1"]));
  // nothing positioned between it and the scroller, its containing block, which scrolls it with the chat
  expect(row.parentElement!.hasAttribute("data-chat-content")).toBe(true);
  expect(row.parentElement!.className.split(" ")).not.toContain("relative");
  expect(row.parentElement!.parentElement!.matches("[data-chat-scroll].relative")).toBe(true);
});
