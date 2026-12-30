// @vitest-environment jsdom
// The sidebar's People and Connect, over the rows the hub pushes and the room routes: what each row says and where it leads,
// and the way from a colleague's invitation or one of the owner's to a chat.
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { chooseManager, resetManagerChoice } from "../../lib/manager-choice";
import { connect, reset } from "../../lib/store";
import type { ExternalDecision, RoomRow } from "../../lib/types";
import { Toasts } from "../../ui/atoms";
import { MissionProvider } from "../cockpit/mission-context";
import { markSeen } from "../../lib/rooms";
import { PeopleList } from "./PeopleList";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ME = "side_a", BOB = "side_b", CAROL = "side_c";
const me = { side: ME, name: "Alice", assistant: "Friday", hue: "orange" };
const bob = { side: BOB, name: "Bob", assistant: "Kira", hue: "teal", look: "persona-glasses" };
const carol = { side: CAROL, name: "Carol", assistant: "Otto", hue: "purple" };
const room = (id: string, patch: Partial<RoomRow>): RoomRow => ({ id, state: "open", me: ME, people: [me, bob], rev: 1, at: "2030-01-01T00:00:00Z", unread: 0, ...patch });

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  onclose?: (event: { code: number }) => void;
  constructor(public url: string) { Socket.last = this; }
  send() {}
  close() { this.readyState = 3; }
  push(value: unknown) { this.onmessage?.({ data: JSON.stringify(value) }); }
}

let rows: RoomRow[], digest: number, decisions: Partial<ExternalDecision>[], chosen: boolean;
let calls: { method: string; path: string; body?: Record<string, unknown> }[];
let answer: (path: string, body?: Record<string, unknown>) => Response;
let root: Root, host: HTMLDivElement;

const settle = (ms = 0) => act(async () => {
  await vi.advanceTimersByTimeAsync(ms + 400);
  await vi.dynamicImportSettled();
  await vi.advanceTimersByTimeAsync(50);
});
/** The hub's push of the rooms as they are now. */
const push = async (next: RoomRow[]) => {
  const gone = rows.filter((one) => !next.some((two) => two.id === one.id)).map((one) => one.id);
  rows = next;
  await act(async () => Socket.last.push({ type: "rows", kind: "room", scope: "assistant", base: `d${digest}`, digest: `d${++digest}`, rows: next.map((row) => ({ id: row.id, row })), gone }));
  await settle();
};

const press = async (element: Element | null | undefined) => {
  expect(element).toBeTruthy();
  await act(async () => (element as HTMLElement).click());
  await settle();
};
const button = (label: string) => [...document.querySelectorAll("button")].find((one) => one.textContent === label || one.getAttribute("aria-label") === label);
const chatRows = () => [...host.querySelectorAll<HTMLElement>("[data-chat-row]")];
const dialog = () => document.querySelector<HTMLElement>("[data-connect]");
const posted = (path: string) => calls.filter((call) => call.method === "POST" && call.path === path);

beforeEach(async () => {
  vi.useFakeTimers({ now: Date.parse("2030-01-01T00:00:00Z") });
  localStorage.clear();
  history.replaceState(null, "", "/");
  calls = [];
  decisions = [];
  chosen = true;
  digest = 1;
  rows = [];
  answer = () => Response.json({});
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const path = new URL(url, "http://hub").pathname.replace("/api/v1", "");
    if (path === "/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "room", scope: "assistant", digest: `d${digest}`, rows: rows.map((row) => ({ id: row.id, row })) }] });
    if (path === "/decisions") return Response.json({ decisions });
    if (path === "/assistant") return Response.json({ machine_id: "box", conversations: [], owner: { name: "Alice", hue: "orange", chosen } });
    const body = typeof init.body === "string" ? JSON.parse(init.body) as Record<string, unknown> : undefined;
    calls.push({ method: init.method ?? "GET", path, body });
    return answer(path, body);
  }));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  chooseManager(null);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  document.body.innerHTML = "";
  reset();
  resetManagerChoice();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

async function open(initial: RoomRow[]) {
  rows = initial;
  connect();
  Socket.last.onopen?.();
  Socket.last.push({ type: "hello", features: ["rows_v1"], event_stream: "s", event_seq: 1, resumed: false,
    rows: { sets: [{ kind: "room", scope: "assistant", digest: `d${digest}` }], legacy: ["session", "todo", "decision", "pairing"] } });
  const go = () => (e: React.MouseEvent) => e.preventDefault();
  // what waits for the owner is the mission's to count, which says it once its lists were read or it waited for them
  await act(async () => root.render(createElement(MissionProvider, null,
    createElement(PeopleList, { activeKey: "c:room_2", go }), createElement(Toasts))));
  await settle(2000);
}

describe("the sidebar's People", () => {
  it("hides a read dot before the server push and shows the next message", async () => {
    const first = room("room_first", { unread: 1 });
    await open([first]);
    const dot = () => chatRows()[0].querySelector('[data-state="unread"]');
    expect(dot()?.matches('span[data-shape="dot"]:empty')).toBe(true);
    await act(async () => markSeen(first, 4));
    expect(dot()).toBeNull();
    await push([{ ...first, unread: 0 }]);
    expect(dot()).toBeNull();
    await push([{ ...first, rev: 2 }]);
    expect(dot()).toBeTruthy();
  });

  it("says how to begin while nobody is there, and not once somebody is", async () => {
    await open([]);
    const hint = () => host.querySelector("[data-people] p")?.textContent;
    expect([hint(), chatRows()]).toEqual([t("rooms.nobody_yet"), []]);
    await push([room("room_1", {})]);
    expect([hint(), chatRows().length]).toEqual([undefined, 1]);
  });

  it("lists what waits for the owner first, says how each chat stands and leads to it", async () => {
    decisions = [{ id: "d1", source: "persona.internal", state: "pending", state_hash: "v1", room_id: "room_3", created_at: "", updated_at: "", card: { title: "?", actions: [{ id: "ok", label: "OK", on_pick: "answer" }] } }];
    await open([
      room("room_1", { at: "2030-01-05T00:00:00Z", unread: 2 }),
      room("room_2", { at: "2030-01-04T00:00:00Z", unread: 1, muted: true }),
      room("room_3", { at: "2030-01-03T00:00:00Z", away_since: "2030-01-01T00:00:00Z" }),
      room("room_4", { at: "2030-01-02T00:00:00Z", state: "comparing", people: [me, carol], agreed: [CAROL] }),
      room("room_5", { at: "2030-01-01T00:00:00Z", state: "invited", people: [me] }),
    ]);
    expect(chatRows().map((row) => row.dataset.chatRow)).toEqual(["room_3", "room_4", "room_1", "room_2", "room_5"]);
    const [asks, wants, unread, muted, invited] = chatRows();
    const names = (row: HTMLElement) => [...row.querySelectorAll("[data-pair] > span.truncate, [data-pair] > span.text-ink-3")].map((part) => part.textContent).join(" ");
    expect([asks.getAttribute("href"), names(asks), asks.textContent]).toEqual(["/chat/room_3", "Bob 和 Kira", expect.stringContaining("1 件等你处理")]);
    expect([wants.tagName, wants.title]).toEqual(["BUTTON", "Carol 想和你连接"]);
    expect([unread.querySelector("[aria-label]")?.getAttribute("aria-label"), muted.querySelector("[aria-label]")]).toEqual([t("lib-state-labels.unread"), null]);
    expect([muted.getAttribute("aria-current"), invited.textContent]).toEqual(["page", "邀请" + "等对方"]);
  });

  it("is folded to its name and what waits, the chat on screen still in sight", async () => {
    await open([room("room_1", {}), room("room_2", {}), room("room_4", { state: "comparing", people: [me, carol], agreed: [CAROL] })]);
    await press(host.querySelector("button[aria-expanded]"));
    expect(chatRows().filter((row) => !row.closest("[inert]")).map((row) => row.dataset.chatRow)).toContain("room_2");
    expect(host.querySelector("button[aria-expanded]")!.textContent).toContain("1");
  });
});

describe("connecting", () => {
  const comparing = (agreed: string[]) => room("room_4", { state: "comparing", people: [me, carol], agreed, words: ["maple", "otter", "lantern", "pepper"] });

  it("shows both pairs and the four words, waits for the other side, and opens the chat once both said the same", async () => {
    await open([comparing([CAROL])]);
    await press(chatRows()[0]);
    expect([...dialog()!.querySelectorAll("[data-words] span")].map((word) => word.textContent)).toEqual(["maple", "otter", "lantern", "pepper"]);
    expect(document.body.textContent).toContain("Carol 想和你连接");
    await press(button(t("rooms.same")));
    expect(posted("/rooms/room_4/agree")).toHaveLength(1);
    await push([comparing([CAROL, ME])]);
    expect(document.body.textContent).toContain("等 Carol 确认词一致。");
    expect(button(t("rooms.same"))).toBeUndefined();
    await push([room("room_4", { people: [me, carol] })]);
    expect(location.pathname).toBe("/chat/room_4");
    expect(dialog()?.closest("[data-state=open]") ?? null).toBeNull();
  });

  it("leaves when the words differ", async () => {
    await open([comparing([CAROL])]);
    await press(chatRows()[0]);
    await press(button(t("rooms.differ")));
    expect(posted("/rooms/room_4/leave")).toHaveLength(1);
  });

  it("takes a colleague's invitation, saying in the server's words why one cannot be used", async () => {
    await open([]);
    await press(button(t("rooms.connect")));
    const paste = document.querySelector<HTMLTextAreaElement>("#rooms-paste")!;
    const write = async (text: string) => act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(paste, text);
      paste.dispatchEvent(new Event("input", { bubbles: true }));
    });
    answer = () => Response.json({ error: "This invitation has already been used.", code: "room_taken" }, { status: 409 });
    await write("persona-connect:abc");
    await press(button(t("rooms.paste_go")));
    expect(document.querySelector("[data-testid=rooms-error]")!.textContent).toBe("This invitation has already been used.");
    answer = () => Response.json({ error: "Your colleague cannot be reached right now.", code: "room_unreachable" }, { status: 502 });
    await press(button(t("rooms.paste_go")));
    expect(document.querySelector("[data-testid=rooms-error]")!.textContent).toBe(t("rooms.their_unreachable"));
    answer = () => Response.json({ id: "room_4" });
    await press(button(t("rooms.paste_go")));
    expect(posted("/rooms/join").at(-1)!.body).toEqual({ invitation: "persona-connect:abc" });
    await push([comparing([])]);
    expect(dialog()!.dataset.connect).toBe("comparing");
    expect(document.body.textContent).toContain("和 Carol 连接");
  });

  it("copies the full invitation without displaying it or the redundant hint", async () => {
    const invitation = "Paste this whole message into your Persona:\n\npersona-connect:eyJ2IjoxfQ";
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", { onLine: true, clipboard: { writeText } });
    await open([]);
    await press(button(t("rooms.connect")));
    expect(dialog()!.textContent).not.toContain("用任意聊天工具发给同事。");
    expect(dialog()!.querySelector("label")!.textContent).toBe(t("rooms.paste_label"));
    let reachable = false;
    answer = (path, body) => path === "/auth/tokens" ? Response.json({ id: "dev_1", token: "secret", role: "scoped", scopes: body!.scopes })
      : path === "/endpoints" ? Response.json({ endpoints: [] })
      : reachable ? Response.json({ invitation })
      : Response.json({ error: "Nobody else can reach the address in this invitation.", code: "room_address" }, { status: 400 });
    await press(button(t("rooms.make")));
    expect(document.querySelector("[data-testid=rooms-error]")!.textContent).toBe(t("rooms.own_unreachable"));
    reachable = true;
    calls = [];
    await press(button(t("rooms.make")));
    const made = posted("/rooms")[0].body!.id as string;
    await push([room(made, { state: "invited", people: [me] })]);
    expect(dialog()!.textContent).not.toContain("persona-connect:");
    expect(dialog()!.textContent).not.toContain("Paste this whole message");
    expect(dialog()!.querySelector("[role=status]")!.textContent).toBe(t("rooms.waiting_paste"));
    const copy = button(t("rooms.copy"))!;
    await press(copy);
    expect(writeText.mock.calls).toEqual([[invitation]]);
    expect(copy.querySelector('[data-turn="copy-check"][data-on]')).not.toBeNull();
    expect(document.querySelector("[aria-live] .sr-only")!.textContent).toBe(t("ui-atoms.copied"));
    expect(document.querySelector("[data-toast-tone]")).toBeNull();
    await settle(3000);
    await press(document.querySelector("[role=dialog] button[aria-label]"));
    await press(chatRows()[0]);
    await press(button(t("rooms.copy")));
    expect(writeText.mock.calls).toEqual([[invitation], [invitation]]);
    await settle(3000);
    await push([]);
    expect(document.body.textContent).toContain(t("rooms.over"));
  });

  it("starts with the names while one of them is missing", async () => {
    chosen = false;
    await open([]);
    await press(button(t("rooms.connect")));
    expect(dialog()!.textContent).toContain(t("rooms.names_first"));
    await press(button(t("rooms.go_names")));
    expect(location.pathname + location.search).toBe("/settings?tab=names");
  });
});
