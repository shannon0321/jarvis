import { describe, expect, it } from "vitest";
import { buildMachineTree, launcherOf, mostUrgent, paneOrder, paneRoute, resolveTab, tabOfSessionLink, tabPagePane } from "./session-tree";
import type { AgentState, Machine, Session } from "./types";

const mac: Machine = { id: "mac", name: "Mac", online: true };
const box: Machine = { id: "box", name: "Box", online: true };
const away: Machine = { id: "away", name: "Away", online: false };

let n = 0;
function pane(o: Partial<Session> & { space?: string; slot?: number; p?: number; st?: AgentState }): Session {
  const { space, slot, p, st = "idle", ...rest } = o;
  const sidx = space ? Number(space.replace(/\D/g, "")) || 1 : undefined;
  return {
    machine_id: "mac",
    session_id: `s${++n}`,
    title: `pane ${n}`,
    cwd: "/code",
    status: "idle",
    state: st,
    ...(space ? { space_kind: "herdr", space_id: space, space_name: `ws-${space}`, space_index: sidx } : {}),
    ...(space && slot !== undefined ? { slot_id: `${space}:t${slot}`, slot_index: slot, slot_name: String(slot), tab_id: `${space}:t${slot}` } : {}),
    ...(space && p !== undefined ? { pane_id: `${space}:p${p}` } : {}),
    ...rest,
  };
}

describe("buildMachineTree", () => {
  it("orders machines as given, spaces by index, tabs by slot index, panes by pane number then id", () => {
    const list = [
      pane({ space: "w2", slot: 1, p: 1 }),
      pane({ space: "w1", slot: 2, p: 10, session_id: "b" }),
      pane({ space: "w1", slot: 2, p: 2, session_id: "z" }),
      pane({ space: "w1", slot: 2, p: 2, session_id: "a" }),
      pane({ space: "w1", slot: 1, p: 1 }),
      pane({ machine_id: "box", space: "w1", slot: 1, p: 1 }),
    ];
    const tree = buildMachineTree([box, mac], list);
    expect(tree.map((m) => m.machine.id)).toEqual(["box", "mac"]);
    const m = tree[1]!;
    expect(m.spaces.map((s) => s.name)).toEqual(["ws-w1", "ws-w2"]);
    expect(m.spaces[0]!.tabs.map((t) => t.slotId)).toEqual(["w1:t1", "w1:t2"]);
    expect(m.spaces[0]!.tabs[1]!.sessions.map((s) => s.session_id)).toEqual(["a", "z", "b"]);
  });

  it("orders spaces by herdr's index before their names", () => {
    const tree = buildMachineTree([mac], [pane({ space: "w3", slot: 1, space_name: "alpha", space_index: 2 }), pane({ space: "w4", slot: 1, space_name: "zeta", space_index: 1 })]);
    expect(tree[0]!.spaces.map((s) => s.name)).toEqual(["zeta", "alpha"]);
  });

  it("orders spaces of equal index by name", () => {
    const tree = buildMachineTree([mac], [pane({ space: "w3", slot: 1, space_name: "zeta", space_index: 1 }), pane({ space: "w4", slot: 1, space_name: "alpha", space_index: 1 })]);
    expect(tree[0]!.spaces.map((s) => s.name)).toEqual(["alpha", "zeta"]);
  });

  it("lists a host without tabs right under its space, and sessions without a space beside them", () => {
    const tabless = pane({ space_kind: "tmux", space_id: "dir:/code", space_name: "code", pane_id: "tmux:%1" });
    const loose = pane({});
    const tree = buildMachineTree([mac], [tabless, loose]);
    const sp = tree[0]!.spaces[0]!;
    expect(sp.tabs).toEqual([]);
    expect(sp.loose).toEqual([tabless]);
    expect(tree[0]!.other).toEqual([loose]);
  });

  it("keeps two hosts' spaces with the same id apart", () => {
    const tree = buildMachineTree([mac], [pane({ space: "w1", slot: 1 }), pane({ space: "w1", slot: 1, space_kind: "tmux" })]);
    expect(tree[0]!.spaces).toHaveLength(2);
  });

  it("opens a tab on its most urgent pane: needs you > working > unread > seen", () => {
    const list = [pane({ space: "w1", slot: 1, p: 1, st: "unread" }), pane({ space: "w1", slot: 1, p: 2, st: "working" })];
    expect(buildMachineTree([mac], list)[0]!.spaces[0]!.tabs[0]!.lead).toBe(list[1]);
    expect(mostUrgent([])).toBeUndefined();
  });

  it("nests a child space under its parent (#2073)", () => {
    const child = (space: string, idx: number, parent?: string) => pane({ space, slot: 1, space_index: idx, ...(parent ? { parent_space_id: parent } : {}) });
    const list = [child("main", 1), child("a", 2, "main"), child("b", 3, "main"), child("b1", 4, "b"), child("c", 5, "main"), child("other", 6)];
    const m = buildMachineTree([mac], list)[0]!;
    expect(m.spaces.map((s) => s.name)).toEqual(["ws-main", "ws-other"]);
    const main = m.spaces[0]!;
    expect(main.children.map((s) => s.name)).toEqual(["ws-a", "ws-b", "ws-c"]);
    expect(main.children[1]!.children.map((s) => s.name)).toEqual(["ws-b1"]);
    expect(m.spaces[1]!.children).toEqual([]);
  });

  it("keeps a child at the top when its parent has no live agent, is another host's, or the parents loop", () => {
    const list = [
      pane({ space: "w1", slot: 1, parent_space_id: "gone" }),
      pane({ space: "w2", slot: 1, parent_space_id: "w3" }),
      pane({ space: "w3", slot: 1, parent_space_id: "w2" }),
      pane({ space: "w4", slot: 1, space_kind: "tmux", parent_space_id: "w5" }),
      pane({ space: "w5", slot: 1 }),
      pane({ space: "w6", slot: 1, parent_space_id: "w6" }),
    ];
    const m = buildMachineTree([mac], list)[0]!;
    expect(m.spaces.map((s) => s.name)).toEqual(["ws-w1", "ws-w2", "ws-w3", "ws-w4", "ws-w5", "ws-w6"]);
    expect(m.spaces.every((s) => s.children.length === 0)).toBe(true);
  });

  it("leaves out assistant and offline sessions, and lists an offline machine empty", () => {
    const list = [pane({ space: "w1", slot: 1, assistant: true }), pane({ space: "w1", slot: 1, st: "offline" }), pane({ machine_id: "away", space: "w1", slot: 1, st: "working" })];
    const tree = buildMachineTree([mac, away], list);
    expect(tree).toEqual([{ machine: mac, spaces: [], other: [] }, { machine: away, spaces: [], other: [] }]);
  });
});

describe("resolveTab and paneRoute", () => {
  const a = pane({ space: "w1", slot: 1, p: 1, st: "idle" });
  const b = pane({ space: "w1", slot: 1, p: 2, st: "needs_you" });
  const c = pane({ space: "w2", slot: 1, p: 1 });
  const all = [a, b, c];

  it("opens the asked pane, else the tab's most urgent one", () => {
    expect(resolveTab(all, { mid: "mac", space: "w1", slot: "w1:t1", sid: a.session_id })).toBe(a);
    expect(resolveTab(all, { mid: "mac", space: "w1", slot: "w1:t1" })).toBe(b);
  });

  it("falls back to the session when the tab's ids changed, and to nothing", () => {
    expect(resolveTab(all, { mid: "mac", space: "w9", slot: "w9:t1", sid: c.session_id })).toBe(c);
    expect(resolveTab(all, { mid: "mac", space: "w9", slot: "w9:t1", sid: "nope" })).toBeUndefined();
    expect(resolveTab(all, { mid: "box", space: "w1", slot: "w1:t1" })).toBeUndefined();
  });

  it("links a pane with a tab to the tab, the rest to the session", () => {
    expect(paneRoute(a)).toEqual({ name: "tab", mid: "mac", space: "w1", slot: "w1:t1", sid: a.session_id });
    const s = pane({});
    expect(paneRoute(s)).toEqual({ name: "session", mid: "mac", sid: s.session_id });
  });
});

describe("tabOfSessionLink: an old /s/ link of a pane in a tab is that tab's /t/", () => {
  const a = pane({ space: "w1", slot: 1, p: 1 });
  const loose = pane({});
  it("names the tab and the pane", () => {
    expect(tabOfSessionLink([a, loose], { mid: "mac", sid: a.session_id })).toEqual({ name: "tab", mid: "mac", space: "w1", slot: "w1:t1", sid: a.session_id });
  });
  it("leaves a session without a tab, an unknown one and another machine's", () => {
    expect(tabOfSessionLink([a, loose], { mid: "mac", sid: loose.session_id })).toBeUndefined();
    expect(tabOfSessionLink([a], { mid: "mac", sid: "nope" })).toBeUndefined();
    expect(tabOfSessionLink([a], { mid: "box", sid: a.session_id })).toBeUndefined();
  });
});

describe("tabPagePane", () => {
  const r = { mid: "mac", sid: "gone" };
  it("waits on the link's session only while the list is not in", () => {
    expect(tabPagePane(undefined, r, false)).toEqual({ mid: "mac", sid: "gone" });
  });
  it("shows nothing once the list is in and the tab and its session are gone (the page says the tab is gone)", () => {
    expect(tabPagePane(undefined, r, true)).toBeUndefined();
    expect(tabPagePane(undefined, { mid: "mac" }, false)).toBeUndefined();
  });
  it("opens the tab's pane when it is there", () => {
    expect(tabPagePane({ machine_id: "mac", session_id: "a1" } as never, r, true)).toEqual({ mid: "mac", sid: "a1" });
  });
});

// #2320: several agents in one herdr tab are one group, in the order their panes sit, the first pane's the "Lead".
describe("panes of one tab", () => {
  const at = (id: string, o: Partial<Session> & { st?: AgentState } = {}) => pane({ space: "w4R", slot: 1, ...o, pane_id: `w4R:${id}` });

  it("orders by pane_index, then by the order herdr opened the panes (base 36 ids), then session id", () => {
    const a = at("p2E", { pane_index: 1 });
    const b = at("pW", { pane_index: 0 });
    const c = at("p31", { pane_index: 2 });
    expect([a, c, b].sort(paneOrder)).toEqual([b, a, c]);
    // without pane_index: herdr's real ids are base 36 counters (pW < p13 < p2E < p3A)
    const ids = ["p3A", "p2E", "pW", "p13"].map((id) => at(id));
    expect(ids.sort(paneOrder).map((s) => s.pane_id)).toEqual(["w4R:pW", "w4R:p13", "w4R:p2E", "w4R:p3A"]);
    // a pane the layout places goes before one it does not
    const placed = at("p3A", { pane_index: 1 });
    const unplaced = at("p2");
    expect([unplaced, placed].sort(paneOrder)).toEqual([placed, unplaced]);
  });

  it("the 发起者 is the agent in pane 0, only when the tab has several", () => {
    const first = at("pW", { pane_index: 0 });
    const branch = at("p2E", { pane_index: 1 });
    expect(launcherOf([first, branch])).toBe(first);
    expect(launcherOf([first])).toBeUndefined();
    // the top left pane is a shell: the agents are peers
    expect(launcherOf([branch, at("p31", { pane_index: 2 })])).toBeUndefined();
    expect(launcherOf([at("pA"), at("pB")])).toBeUndefined();
  });

  it("orders another host's numbered panes by their number when there is no pane_index", () => {
    const t1 = { ...at("pX", {}), pane_id: "tmux:%1", session_id: "z" } as Session;
    const t2 = { ...at("pY", {}), pane_id: "tmux:%2", session_id: "a" } as Session;
    expect([t2, t1].sort(paneOrder).map((s) => s.pane_id)).toEqual(["tmux:%1", "tmux:%2"]);
  });
});
