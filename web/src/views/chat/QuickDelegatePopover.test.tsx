// @vitest-environment jsdom
// "Hand to Main chat…" on an Agent's reply (W3): offered only on a reply of a chat that is not Main while there is a Main;
// the reply goes to Main as a forward with the words under it, the page staying where it is; once something is typed
// only Send or ✕ closes it.
import { act } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

const screen = vi.hoisted(() => ({ phone: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    get matches() { return query === "(any-pointer: fine)" || (query === "(max-width: 767px)" && screen.phone); },
    media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});
const queued = vi.hoisted(() => vi.fn());
const said = vi.hoisted(() => vi.fn());
const whole = vi.hoisted(() => vi.fn());
vi.mock("../../lib/outbox", async (original) => ({ ...(await original<typeof import("../../lib/outbox")>()), queueToSession: queued }));
vi.mock("../../lib/toast", async (original) => ({ ...(await original<typeof import("../../lib/toast")>()), toast: said }));
vi.mock("../../lib/api", async (original) => ({ ...(await original<typeof import("../../lib/api")>()), fullItem: whole }));

import { t } from "../../i18n";
import { getState, reset } from "../../lib/store";
import type { ChatActions } from "./chat-actions";
import { openQuickDelegate } from "./QuickDelegatePopover";
import { handOverActions } from "./ReplyBar";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const chat: ChatActions = { draftKey: "m1/s1", title: "Fix login", canCompose: true, speaker: "Agent", forward: () => {}, images: () => [] };
const AT = { left: 40, right: 64, top: 200, bottom: 224 };
const reply = { chatKey: "m1/s1", chatTitle: "Fix login", itemId: "r1#0", text: "**Done.** The build passes.", ts: "2026-11-12T09:00:00Z" };

beforeAll(async () => { await import("./QuickDelegatePopover"); });

beforeEach(() => {
  screen.phone = false;
  reset();
  Object.assign(getState(), {
    assistant: { machine_id: "m2", main: "p1", conversations: [] },
    machines: [{ id: "m1", name: "Mac Studio", online: true }],
    sessions: { m1: [{ machine_id: "m1", session_id: "s1", title: "Fix login", agent: "claude", cwd: "/work/app", status: "idle", state: "idle" }] },
    todos: [{ id: "t1", title: "Fix the login", agents: [{ machine_id: "m1", session_id: "s1" }], created_at: "", updated_at: "" }],
  });
  queued.mockReset().mockReturnValue({ id: "o1", sent: Promise.resolve(true) });
  said.mockClear();
  whole.mockReset().mockResolvedValue({ id: "r1#0", kind: "text", role: "assistant", text: "**Done.** The build passes, and here is all of it." });
});

afterEach(async () => {
  vi.useFakeTimers();
  // whatever a test left open is closed by its ✕, and its root unmounts after the sheet's exit
  for (const x of document.querySelectorAll<HTMLElement>(`[role="dialog"] button[aria-label="${t("ui-atoms.close")}"]`)) act(() => x.click());
  act(() => void vi.advanceTimersByTime(1000));
  vi.useRealTimers();
  document.body.innerHTML = "";
  reset();
});

const card = () => document.querySelector<HTMLElement>('[role="dialog"]');
const field = () => card()!.querySelector("textarea")!;
const open = async () => { await act(async () => openQuickDelegate(reply, AT)); };
const type = (value: string) => act(() => {
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(field(), value);
  field().dispatchEvent(new Event("input", { bubbles: true }));
});
const key = (target: EventTarget, name: string) => act(async () => { target.dispatchEvent(new KeyboardEvent("keydown", { key: name, bubbles: true, cancelable: true })); });
const press = (target: Element) => act(() => void target.dispatchEvent(new MouseEvent("pointerdown", { bubbles: true })));

describe("where it is offered", () => {
  it("is on a reply Forward can take, in a chat that is not Main, while there is a Main", () => {
    const rows = (actions: ChatActions | null, itemId: string | undefined = "r1#0") => handOverActions(actions, itemId, "hi", undefined, () => AT).map((a) => a.label);
    expect(rows(chat)).toEqual([t("palette.hand_to_main")]);
    expect(rows({ ...chat, assistant: true })).toEqual([]); // Main's own reply
    expect(rows({ ...chat, forward: undefined })).toEqual([]); // an earlier stretch, read only, under another chat's key
    expect(rows(chat, "")).toEqual([]); // still streaming: no item yet
    expect(rows(null)).toEqual([]);
    Object.assign(getState(), { assistant: { machine_id: "m2", main: "", conversations: [] } });
    expect(rows(chat)).toEqual([]);
  });
});

describe("handing a reply over", () => {
  it("shows the reply's first line, takes a few words, and sends them to Main with the whole reply and its task, staying put", async () => {
    const at = location.href;
    await open();
    expect(card()!.getAttribute("aria-label")).toBe(t("cockpit.recover_hand"));
    expect(card()!.querySelector("p")!.textContent).toBe("Done. The build passes.");
    expect(document.activeElement).toBe(field());
    type("ship it");
    await key(field(), "Enter");
    expect(card()).toBeNull();
    expect(whole).toHaveBeenCalledExactlyOnceWith("m1", "s1", "r1#0");
    expect(queued).toHaveBeenCalledOnce();
    const [mid, sid, { text }] = queued.mock.calls[0];
    expect([mid, sid]).toEqual(["m2", "p1"]);
    expect(text).toMatch(/^<persona-context kind="forward" [^>]*url="persona:\/\/session\/m1\/s1\?at=r1%230"/);
    expect(text).toContain('author="Claude" chat="Fix login"');
    expect(text).toContain('machine="Mac Studio"');
    expect(text).toContain('todo_id="t1"');
    expect(text).toContain("here is all of it.\n</persona-context>\n\nship it");
    expect(said).toHaveBeenCalledExactlyOnceWith(t("cockpit.sent_to_main"), "ok", expect.objectContaining({ label: t("cockpit.see_in_main") }));
    expect(location.href).toBe(at);
  });

  it("sends with nothing typed, saying to look at the reply; a closed task is left out; the shown words go when the whole cannot be read", async () => {
    Object.assign(getState(), { todos: [{ ...getState().todos[0], done_at: "2026-11-12T08:00:00Z" }] });
    whole.mockRejectedValue(new Error("offline"));
    await open();
    await act(async () => [...card()!.querySelectorAll("button")].find((b) => b.textContent === t("chat-composer.send"))!.click());
    const { text } = queued.mock.calls[0][2];
    expect(text).not.toContain("todo_id");
    expect(text).toContain(`**Done.** The build passes.\n</persona-context>\n\n${t("lib-links.see_forward")}`);
  });

  it("says so when the hub did not take it", async () => {
    queued.mockReturnValue({ id: "o1", sent: Promise.resolve(false) });
    await open();
    await key(field(), "Enter");
    expect(said).toHaveBeenCalledExactlyOnceWith(t("inbox.delivery_failed"), "error", expect.objectContaining({ label: t("cockpit.see_in_main") }));
  });

  it("closes by Esc or a press outside only while nothing is typed", async () => {
    await open();
    press(document.body);
    expect(card()).toBeNull();
    await open();
    await key(document.body, "Escape");
    expect(card()).toBeNull();
    await open();
    type("wait");
    press(document.body);
    await key(field(), "Escape");
    expect(card()).not.toBeNull();
    act(() => card()!.querySelector<HTMLButtonElement>(`button[aria-label="${t("ui-atoms.close")}"]`)!.click());
    expect(card()).toBeNull();
    expect(queued).not.toHaveBeenCalled();
  });

  it("is a sheet on a phone, whose keyboard waits for a tap", async () => {
    screen.phone = true;
    await open();
    expect(card()!.querySelector("h2")!.textContent).toBe(t("cockpit.recover_hand"));
    expect(card()!.querySelector("textarea")).not.toBeNull();
    await act(async () => [...card()!.querySelectorAll("button")].find((b) => b.textContent === t("chat-composer.send"))!.click());
    expect(queued).toHaveBeenCalledOnce();
  });
});
