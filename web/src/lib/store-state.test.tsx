// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { MissionRow } from "./mission";
import { EMPTY_MISSION, MissionContext, missionStore, useMissionPart, type MissionView } from "./mission-store";
import { shallowEqual, usePicked } from "./store-state";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function nullProto<T extends Record<string, unknown>>(entries: T): T {
  return Object.assign(Object.create(null), entries) as T;
}

class Box {
  value: number;
  constructor(value: number) {
    this.value = value;
  }
}

describe("shallowEqual", () => {
  it("compares Maps by reference only, never aliasing distinct instances via empty Object.keys", () => {
    const empty = new Map<string, number>();
    const populated = new Map([["a", 1]]);
    expect(shallowEqual(empty, empty)).toBe(true);
    expect(shallowEqual(populated, populated)).toBe(true);
    expect(shallowEqual(new Map(), new Map())).toBe(false);
    expect(shallowEqual(new Map(), new Map([["a", 1]]))).toBe(false);
    expect(shallowEqual(new Map([["a", 1]]), new Map([["a", 1]]))).toBe(false);
    expect(shallowEqual(new Map([["a", 1]]), new Map([["b", 2]]))).toBe(false);
    expect(shallowEqual(new Map(), {})).toBe(false);
    expect(shallowEqual({}, new Map())).toBe(false);
  });

  it("compares Sets by reference only", () => {
    const empty = new Set<string>();
    const populated = new Set(["a"]);
    expect(shallowEqual(empty, empty)).toBe(true);
    expect(shallowEqual(populated, populated)).toBe(true);
    expect(shallowEqual(new Set(), new Set())).toBe(false);
    expect(shallowEqual(new Set(), new Set(["a"]))).toBe(false);
    expect(shallowEqual(new Set(["a"]), new Set(["a"]))).toBe(false);
    expect(shallowEqual(new Set(["a"]), new Set(["b"]))).toBe(false);
    expect(shallowEqual(new Set(), {})).toBe(false);
    expect(shallowEqual({}, new Set())).toBe(false);
  });

  it("compares Date, RegExp and class instances by reference only", () => {
    const d = new Date(1_700_000_000_000);
    const r = /abc/gi;
    const box = new Box(1);
    expect(shallowEqual(d, d)).toBe(true);
    expect(shallowEqual(new Date(1_700_000_000_000), new Date(1_700_000_000_000))).toBe(false);
    expect(shallowEqual(new Date(1), new Date(2))).toBe(false);
    expect(shallowEqual(r, r)).toBe(true);
    expect(shallowEqual(/abc/gi, /abc/gi)).toBe(false);
    expect(shallowEqual(/abc/, /def/)).toBe(false);
    expect(shallowEqual(box, box)).toBe(true);
    expect(shallowEqual(new Box(1), new Box(1))).toBe(false);
  });

  it("shallow-compares plain objects and distinguishes missing keys from undefined values", () => {
    const nested = { id: 1 };
    expect(shallowEqual({}, {})).toBe(true);
    expect(shallowEqual({ a: 1, b: nested, c: Number.NaN }, { a: 1, b: nested, c: Number.NaN })).toBe(true);
    expect(shallowEqual({ a: 1, b: { id: 1 } }, { a: 1, b: { id: 1 } })).toBe(false);
    expect(shallowEqual({ a: 1 }, { a: 1, b: 2 })).toBe(false);
    expect(shallowEqual({ a: undefined }, { b: undefined })).toBe(false);
  });

  it("shallow-compares null-prototype objects without aliasing Object.prototype objects", () => {
    const ref = { id: 1 };
    expect(shallowEqual(nullProto({ a: 1, b: ref }), nullProto({ a: 1, b: ref }))).toBe(true);
    expect(shallowEqual(nullProto({ a: 1 }), nullProto({ a: 2 }))).toBe(false);
    expect(shallowEqual(nullProto({ a: undefined }), nullProto({ b: undefined }))).toBe(false);
    expect(shallowEqual(nullProto({ a: 1 }), { a: 1 })).toBe(false);
    expect(shallowEqual({ a: 1 }, nullProto({ a: 1 }))).toBe(false);
  });

  it("shallow-compares arrays and preserves primitive Object.is semantics", () => {
    const item = { id: "x" };
    expect(shallowEqual([1, item, Number.NaN], [1, item, Number.NaN])).toBe(true);
    expect(shallowEqual([1, 2], [1, 3])).toBe(false);
    expect(shallowEqual([1, 2], [1])).toBe(false);
    expect(shallowEqual([1], { 0: 1 })).toBe(false);
    expect(shallowEqual({ 0: 1 }, [1])).toBe(false);
    expect(shallowEqual(Number.NaN, Number.NaN)).toBe(true);
    expect(shallowEqual(0, -0)).toBe(false);
    expect(shallowEqual(null, {})).toBe(false);
    expect(shallowEqual(undefined, {})).toBe(false);
  });
});

describe("useMissionPart(m => m.tasks) and usePicked", () => {
  let host: HTMLDivElement;
  let root: Root;

  const row = (id: string, title: string): MissionRow => ({
    id,
    title,
    label: "",
    line: "",
    movedAt: 0,
    machines: [],
  });

  const viewOf = (tasks: ReadonlyMap<string, MissionRow>, patch: Partial<MissionView> = {}): MissionView => ({
    ...EMPTY_MISSION,
    tasks,
    fresh: [],
    online: false,
    known: true,
    reading: false,
    hold: () => {},
    ...patch,
  });

  beforeEach(() => {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  it("re-renders useMissionPart(m => m.tasks) whenever tasks Map is replaced and stays stable on same ref", () => {
    const initial = new Map<string, MissionRow>();
    const store = missionStore(viewOf(initial));
    let renders = 0;
    let seen: string[] = [];

    function Probe() {
      const tasks = useMissionPart((m) => m.tasks);
      renders++;
      seen = [...tasks.values()].map((entry) => `${entry.id}:${entry.title}`);
      return null;
    }

    act(() => {
      root.render(
        <MissionContext.Provider value={store}>
          <Probe />
        </MissionContext.Provider>,
      );
    });
    expect(renders).toBe(1);
    expect(seen).toEqual([]);

    const first = new Map([["t1", row("t1", "Alpha")]]);
    act(() => store.publish(viewOf(first)));
    expect(renders).toBe(2);
    expect(seen).toEqual(["t1:Alpha"]);

    // Unrelated mission field change with identical Map reference must not re-render.
    act(() => store.publish(viewOf(first, { online: true })));
    expect(renders).toBe(2);
    expect(seen).toEqual(["t1:Alpha"]);

    // Subsequent Map replacement updates consumers (including SpacePage / RelatedTodoCards / useTodosByIds).
    const second = new Map([
      ["t1", row("t1", "Alpha v2")],
      ["t2", row("t2", "Beta")],
    ]);
    act(() => store.publish(viewOf(second, { online: true })));
    expect(renders).toBe(3);
    expect(seen).toEqual(["t1:Alpha v2", "t2:Beta"]);

    // Clearing back to a new empty Map must also update.
    act(() => store.publish(viewOf(new Map(), { online: true })));
    expect(renders).toBe(4);
    expect(seen).toEqual([]);
  });

  it("keeps plain-object and array selector stability while updating on Set replacement", () => {
    const listeners = new Set<() => void>();
    let current = { count: 1, tags: new Set(["a"]), noise: 0 };
    const subscribe = (listener: () => void) => {
      listeners.add(listener);
      return () => void listeners.delete(listener);
    };
    const emit = (next: typeof current) => {
      current = next;
      for (const listener of listeners) listener();
    };

    let renders = 0;
    let lastTags: string[] = [];
    function Probe() {
      const pair = usePicked(subscribe, () => ({ count: current.count }));
      const tuple = usePicked(subscribe, () => [pair.count]);
      const tags = usePicked(subscribe, () => current.tags);
      renders++;
      lastTags = [`${tuple[0]}`, ...tags];
      return null;
    }

    act(() => root.render(<Probe />));
    expect(renders).toBe(1);
    expect(lastTags).toEqual(["1", "a"]);

    // Same count and same Set ref: freshly built plain object + array stay shallow-equal.
    act(() => emit({ ...current, noise: 1 }));
    expect(renders).toBe(1);

    // Replacing Set reference must trigger re-render.
    act(() => emit({ ...current, tags: new Set(["a", "b"]) }));
    expect(renders).toBe(2);
    expect(lastTags).toEqual(["1", "a", "b"]);
  });
});
