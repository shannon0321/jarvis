// @vitest-environment jsdom
// The assistant's look stands as Main does: out of reach before everything, then what waits for the owner, then its own work. It thinks
// until the turn's first tool and works from there to the turn's end, whatever a row or an exchange says or leaves out in between.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MissionContext, EMPTY_MISSION, missionStore, type MissionView } from "./mission-store";
import { useMainPose, useShownTurn } from "./main-pose";
import { resetRoster, setRoster } from "./managers";
import { flushRows } from "./rows/store";
import { connect, flushPushes, getState, reset } from "./store";
import { set } from "./store-state";
import type { AssistantInfo, Item, Session } from "./types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const session = (patch: Partial<Session> = {}) => ({ session_id: "main", machine_id: "box", title: "Persona", cwd: "/a", assistant: true, status: "idle", state: "idle", updated_at: "2026-12-25T10:00:00Z", ...patch }) as Session;
const assistant = (patch: Partial<Session> = {}): AssistantInfo => ({ machine_id: "box", main: "main", conversations: [session({ session_id: "other", state: "working", facets: { turn_phase: "executing" } }), session(patch)] });
/** Main in a turn: how far it is, and when its latest call began. */
const turn = (phase?: string, called?: number): Partial<Session> => ({ status: "working", state: "working", ...(phase ? { facets: { turn_phase: phase } } : {}), ...(called === undefined ? {} : { activity: "reading files", activity_at: `2026-12-25T10:00:0${called}Z` }) });

class Socket {
  static OPEN = 1;
  static last: Socket;
  readyState = 1;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  constructor(public url: string) { Socket.last = this; }
  send() {}
  close() { this.readyState = 3; }
}

describe("how the look stands", () => {
  let host: HTMLDivElement;
  let root: Root;
  const Pose = () => <>{useMainPose()}</>;
  const mission = (needs: number): MissionView => ({ ...EMPTY_MISSION, needs: Array(needs).fill({}) as MissionView["needs"], fresh: [], online: true, known: true, reading: false, hold: () => undefined });
  const draw = (needs = 0) => act(() => root.render(<MissionContext.Provider key={needs} value={missionStore(mission(needs))}><Pose /></MissionContext.Provider>));
  const pose = ({ needs = 0, conn = "online", networkUp = true, info = assistant() }: { needs?: number; conn?: "online" | "connecting" | "offline"; networkUp?: boolean; info?: AssistantInfo | null } = {}) => {
    const s = getState();
    Object.assign(s, { conn, link: { ...s.link, networkUp }, assistant: info });
    act(() => root.render(null));
    draw(needs);
    return host.textContent;
  };
  beforeEach(() => {
    vi.useFakeTimers({ now: Date.parse("2026-12-25T10:00:00Z") });
    reset();
    resetRoster();
    host = document.createElement("div");
    root = createRoot(host);
  });
  afterEach(() => {
    act(() => root.unmount());
    reset();
    resetRoster();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it("shows Main's own work, and before it what waits for the owner", () => {
    expect(pose({ info: null })).toBe("idle");
    expect(pose()).toBe("idle"); // though another conversation runs a tool
    expect(pose({ info: assistant(turn("thinking")) })).toBe("thinking");
    expect(pose({ info: assistant(turn("executing")) })).toBe("working");
    expect(pose({ info: assistant(turn("executing")), needs: 1 })).toBe("needs_you");
  });

  it("sleeps while the hub or the assistant is out of reach, not while the page connects", () => {
    expect(pose({ conn: "connecting" })).toBe("idle");
    expect(pose({ conn: "offline", needs: 1 })).toBe("offline");
    expect(pose({ conn: "connecting", networkUp: false })).toBe("offline");
    act(() => setRoster({ default: "assistant", managers: [{ id: "assistant", name: "助手", online: false, default: true, builtin: true, host: "server" }] }));
    expect(pose({ info: assistant(turn("executing")) })).toBe("offline");
  });

  describe("as the hub tells Main's turn", () => {
    let digest = 0;
    const push = (frame: unknown) => act(async () => {
      Socket.last.onmessage?.({ data: JSON.stringify(frame) });
      flushPushes();
      flushRows();
      await vi.advanceTimersByTimeAsync(0);
    });
    /** The complete row, which the hub sends of a conversation the page follows. */
    const followed = (patch: Partial<Session>) => push({ type: "session", session: session(patch) });
    /** The list's row: what every other page of the app has of Main. */
    const listed = (patch: Partial<Session>) => push({
      type: "rows", kind: "session", scope: "box", base: `d${digest}`, digest: `d${++digest}`,
      rows: [{ id: "main", row: { s: { ...session(patch), waiting: false, pane_source: "unknown", background_tasks_count: 0, pending_interactions: 0 }, f: { state: patch.state ?? "idle", project: "/a", group: "", source: "", provider: "agy", pane_source: "unknown", assistant: true } } }],
    });
    const wait = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    const stands = () => host.textContent;

    beforeEach(async () => {
      digest = 0;
      localStorage.setItem("persona.token", "tok");
      vi.stubGlobal("WebSocket", Socket);
      vi.stubGlobal("fetch", vi.fn(async (path: string) => {
        const url = new URL(path, "http://hub");
        if (url.pathname === "/api/v1/assistant") return Response.json(assistant());
        if (url.pathname === "/api/v1/rows") return Response.json({ event_stream: "s", event_seq: 1, sets: [{ kind: "session", scope: "box", digest: "d0", rows: [] }] });
        return Response.json({});
      }));
      connect();
      Socket.last.onopen?.();
      await push({ type: "hello", features: ["sessions_list", "sessions_lookup", "rows_v1"], event_stream: "s", event_seq: 1, resumed: false, rows: { sets: [{ kind: "session", scope: "box", digest: "d0" }], legacy: [] } });
      await wait(500);
      draw();
      expect(stands()).toBe("idle");
    });
    afterEach(() => localStorage.clear());

    it.each([["its open conversation", followed], ["any other page", listed]] as const)("thinks up to the first tool and works to the end of the turn, on %s", async (_, row) => {
      const poses: (string | null)[] = [];
      const first = [turn("submitting"), turn("thinking"), turn("executing", 1), turn("thinking", 1), turn("executing", 2), turn("thinking"), turn("responding")];
      const next = [turn("submitting"), turn("thinking"), turn("executing", 3)]; // a message that waited: no rest between the two turns
      for (const patch of [...first, ...next, {}, turn("submitting"), turn("thinking")]) {
        await row(patch);
        poses.push(stands());
      }
      expect(poses).toEqual(["thinking", "thinking", ...Array(5).fill("working"), "thinking", "thinking", "working", "idle", "thinking", "thinking"]);
    });

    it("a call that was over before its row came counts for the rest of the turn", async () => {
      await listed(turn("thinking"));
      expect(stands()).toBe("thinking");
      await listed(turn("thinking", 1));
      expect(stands()).toBe("working");
      await listed(turn("responding")); // its words came: the row names no call any more
      expect(stands()).toBe("working");
    });

    it("goes by the latest call where the runtime tells no phase", async () => {
      await followed(turn());
      expect(stands()).toBe("thinking");
      await followed(turn(undefined, 1));
      expect(stands()).toBe("working");
      await followed({ ...turn(), activity: " " });
      expect(stands()).toBe("working");
    });

    it.each([
      ["its answer", {}, "idle"],
      ["a result nobody has read", { state: "unread" }, "idle"],
      ["Stop, or a failure, inside a call", { activity: "running tests", turn_error: "overloaded" }, "idle"],
      ["a question of its own", { status: "blocked", state: "needs_you" }, "idle"], // the pose is needs_you by the card, which is the mission's
      ["its computer going away", { status: "offline", state: "offline" }, "idle"],
    ] as const)("%s ends the work, and the next turn thinks first", async (_, end, stood) => {
      await followed(turn("executing", 1));
      expect(stands()).toBe("working");
      await followed(session(end as Partial<Session>));
      expect(stands()).toBe(stood);
      // the row of a turn that begins can still name the call the last one was stopped in
      await followed({ ...turn("submitting"), activity: "running tests" });
      expect(stands()).toBe("thinking");
      await followed(turn("thinking"));
      expect(stands()).toBe("thinking");
    });

    it("another Main begins with none of the last one's calls", async () => {
      await followed(turn("executing", 1));
      expect(stands()).toBe("working");
      act(() => set({ assistant: { machine_id: "box", main: "next", conversations: [session({ session_id: "next", ...turn("thinking") }), session(turn("executing", 1))] } }));
      expect(stands()).toBe("thinking");
    });

    it("the owner leaves Main's page inside a call: the list's rows go on from there", async () => {
      await followed({ ...turn("executing", 1), facets: { turn_phase: "executing", timers: [] } });
      expect(stands()).toBe("working");
      await listed(turn("thinking", 1));
      expect(stands()).toBe("working");
      expect(getState().assistant?.conversations.find((c) => c.session_id === "main")?.facets).toEqual({ turn_phase: "thinking", timers: [] });
    });

    it("a page opened, or one that draws nobody, has what the rows said before", async () => {
      act(() => root.render(null)); // a phone's column is folded away
      await listed(turn("executing", 1));
      await listed(turn("responding"));
      draw();
      expect(stands()).toBe("working");
    });

    describe("Main's open chat", () => {
      const item = (id: string, kind: Item["kind"], patch: Partial<Item> = {}) => ({ id, seq: 1, role: "assistant", kind, ts: "", ...patch }) as Item;
      const asks = (id: string) => item(id, "text", { role: "user", text: "Look" });
      const Shown = ({ items }: { items?: Item[] }) => { useShownTurn(items); return null; };
      const show = (items?: Item[]) => act(() => root.render(<MissionContext.Provider value={missionStore(mission(0))}><Pose /><Shown items={items} /></MissionContext.Provider>));
      /** The list hears nothing of any call: a node from before 12-25, on which every call falls between two rows. */
      beforeEach(() => followed(turn("thinking")));

      it("says a call at once, which no row ever told of", async () => {
        show([asks("a")]);
        expect(stands()).toBe("thinking");
        show([asks("a"), item("t", "thinking")]);
        expect(stands()).toBe("thinking");
        show([asks("a"), item("t", "thinking"), item("c", "tool_use")]);
        expect(stands()).toBe("working");
        await followed({ ...turn("thinking"), last_text: "it reasons over the result" });
        expect(stands()).toBe("working");
        show([asks("a"), item("c", "tool_use"), item("r", "tool_result"), item("w", "text", { text: "Green." })]);
        await followed(turn("responding"));
        expect(stands()).toBe("working");
        show(); // the answer is in, the row comes a moment later
        expect(stands()).toBe("working");
        await followed(session());
        expect(stands()).toBe("idle");
      });

      it("begins anew with the next message, also without a rest between two turns", async () => {
        const first = [asks("a"), item("c", "tool_use"), item("w", "text", { text: "Done." })];
        show(first);
        expect(stands()).toBe("working");
        show([...first, asks("b")]);
        expect(stands()).toBe("thinking");
        show([...first, asks("b"), item("d", "tool_use")]);
        expect(stands()).toBe("working");
      });

      it("knows a call of earlier in the turn: one folded away, and one from before the page", async () => {
        show([asks("a"), item("f", "fold", { fold: { items: 4, tools: 2, thoughts: 0, until: "", through_seq: 5, through_id: "x" } as Item["fold"] })]);
        expect(stands()).toBe("working");
        act(() => root.render(null));
        await followed(session());
        await followed(turn("executing"));
        show([asks("b"), item("t", "thinking")]); // opened while the call that runs is not in the transcript yet
        expect(stands()).toBe("working");
      });

      it("the owner goes on to another page: he works on there", async () => {
        show([asks("a"), item("c", "tool_use")]);
        act(() => root.render(<MissionContext.Provider value={missionStore(mission(0))}><Pose /></MissionContext.Provider>));
        await listed(turn("thinking"));
        expect(stands()).toBe("working");
      });
    });
  });
});
