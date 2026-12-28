import { describe, expect, it } from "vitest";
import { COALESCE_MS, COLD_MS, READ_TRIES, RowTables, type RawRow, type SetName } from "./tables";
import type { HelloRows, RowsFrame, RowsPage, WireRow } from "./wire";

/** Timers on a clock the test moves. */
function fakeClock() {
  let now = 0;
  let timers: { at: number; run: () => void }[] = [];
  return {
    now: () => now,
    after(ms: number, run: () => void) {
      const timer = { at: now + ms, run };
      timers.push(timer);
      return () => { timers = timers.filter((x) => x !== timer); };
    },
    async advance(ms: number) {
      const end = now + ms;
      for (;;) {
        for (let i = 0; i < 6; i++) await Promise.resolve();
        const next = timers.filter((x) => x.at <= end).sort((a, b) => a.at - b.at)[0];
        if (!next) break;
        now = next.at;
        timers = timers.filter((x) => x !== next);
        next.run();
      }
      now = end;
    },
  };
}

const digestOf = (rows: ReadonlyMap<string, RawRow>) => `d:${JSON.stringify([...rows].sort(([a], [b]) => (a < b ? -1 : 1)))}`;
const wire = (rows: ReadonlyMap<string, RawRow>): WireRow[] => [...rows].map(([id, row]) => ({ id, row }));

/** The hub's side: the sets it holds, each row's place in the stream, and the frames it sends. */
class TruthHub {
  sets = new Map<string, Map<string, RawRow>>();
  private seqs = new Map<string, Map<string, number>>();
  seq = 0;
  private floor = 0;
  ready = new Set<string>();
  sent: { seq: number; frame: RowsFrame }[] = [];
  name = (key: string): SetName => ({ kind: key.split("/")[0]!, scope: key.split("/")[1]! });
  change(key: string, id: string, row: RawRow | undefined) {
    const rows = this.sets.get(key) ?? new Map<string, RawRow>();
    this.sets.set(key, rows);
    const base = digestOf(rows);
    if (row) rows.set(id, row);
    else if (!rows.delete(id)) return;
    if (!this.ready.has(key)) return;
    this.seq++;
    this.place(key).set(id, this.seq);
    this.sent.push({ seq: this.seq, frame: { is: "change", ...this.name(key), base, digest: digestOf(rows), rows: row ? [{ id, row }] : [], gone: row ? [] : [id] } });
  }
  private place(key: string) {
    let at = this.seqs.get(key);
    if (!at) this.seqs.set(key, at = new Map());
    return at;
  }
  /** The owner reported the whole set. */
  report(key: string) {
    if (!this.sets.has(key)) this.sets.set(key, new Map());
    if (this.ready.has(key)) return;
    this.ready.add(key);
    this.seq++;
    this.place(key).set("\u0000", this.seq); // nothing before this place can be replayed
    this.sent.push({ seq: this.seq, frame: { is: "ready", ...this.name(key), digest: digestOf(this.sets.get(key)!) } });
  }
  restart() {
    this.ready.clear();
    this.seqs.clear();
    this.floor = this.seq;
    this.sent = [];
  }
  hello(after: number): { rows: HelloRows; replays: RowsFrame[] } {
    this.sent = [];
    const replays: RowsFrame[] = [];
    const sets = [...this.ready].map((key) => {
      const rows = this.sets.get(key)!, at = this.place(key);
      const changed = [...at].filter(([id, seq]) => id !== "\u0000" && seq > after).map(([id]) => id);
      const replay = after >= this.floor && after >= (at.get("\u0000") ?? 0) && changed.length > 0;
      if (replay) replays.push({ is: "replay", ...this.name(key), digest: digestOf(rows), rows: changed.flatMap((id) => { const row = rows.get(id); return row ? [{ id, row }] : []; }), gone: changed.filter((id) => !rows.has(id)) });
      return { ...this.name(key), digest: digestOf(rows), ...(replay ? { replay } : {}) };
    });
    return { rows: { sets, legacy: [] }, replays };
  }
  page(names: readonly SetName[]): RowsPage {
    return {
      event_stream: "s", event_seq: this.seq,
      sets: names.flatMap(({ kind, scope }) => {
        const key = `${kind}/${scope}`, rows = this.sets.get(key);
        return rows && this.ready.has(key) ? [{ kind, scope, digest: digestOf(rows), rows: structuredClone(wire(rows)) }] : [];
      }),
    };
  }
}

function page(kinds = ["todo"], read?: (names: readonly SetName[], signal: AbortSignal) => Promise<RowsPage>) {
  const clock = fakeClock();
  const seen = { reads: [] as (readonly SetName[])[], changed: [] as { set: SetName; ids: readonly string[] }[], cold: [] as string[], modes: 0, visible: true };
  const tables = new RowTables(kinds, {
    read: (names, signal) => { seen.reads.push(names); return read ? read(names, signal) : new Promise(() => {}); },
    after: clock.after, visible: () => seen.visible,
    changed: ({ kind, scope }, ids) => seen.changed.push({ set: { kind, scope }, ids }),
    mode: () => { seen.modes++; }, cold: (kind) => seen.cold.push(kind),
  }, clock.now);
  return { tables, clock, seen };
}
const rowsOf = (tables: RowTables, kind: string, scope: string) => Object.fromEntries(tables.of(kind).find((set) => set.scope === scope)?.rows ?? []);

/** A small fixed generator: the same story for a seed on every run. */
function random(seed: number) {
  let state = seed;
  return (n: number) => { state = (state * 48271) % 2147483647; return state % n; };
}

describe("the pushed rows against the hub's own", () => {
  it.each([3, 17, 91, 404, 2718, 31337])("ends with the hub's rows whatever was lost, repeated or answered late (seed %i)", async (seed) => {
    const pick = random(seed);
    const hub = new TruthHub();
    const keys = ["todo/a", "todo/b", "decision/a"];
    let cursor = 0;
    let connected = false;
    let reads = 0;
    const { tables, clock } = page(["todo", "decision"], async (names) => {
      reads++;
      const stale = pick(3) === 0 ? hub.page(names) : undefined; // worked out before what changes meanwhile
      await new Promise<void>((done) => clock.after(pick(400), done));
      if (pick(6) === 0) throw new Error("the read broke");
      return stale ?? hub.page(names);
    });
    const deliver = () => {
      const frames = hub.sent;
      hub.sent = [];
      if (!connected) return;
      for (const { seq, frame } of frames) {
        cursor = Math.max(cursor, seq);
        tables.frame(frame);
        if (pick(9) === 0) tables.frame(frame);
      }
    };
    /** A frame of a set is lost, and the next one of the same set is not. */
    const lose = (key: string, step: number) => {
      if (!connected || !hub.ready.has(key)) return;
      deliver();
      hub.change(key, "lost", { n: step });
      hub.sent = [];
      hub.change(key, "after", { n: step });
      deliver();
    };
    const same = () => { for (const key of keys) expect(rowsOf(tables, ...(key.split("/") as [string, string])), key).toEqual(Object.fromEntries(hub.sets.get(key)!)); };
    const connect = () => {
      const { rows, replays } = hub.hello(cursor);
      connected = true;
      cursor = Math.max(cursor, hub.seq);
      tables.hello(rows);
      // the socket can go between the hello and the replay
      if (pick(5) === 0) { connected = false; return; }
      replays.forEach((frame) => tables.frame(frame));
    };
    for (const key of keys) hub.report(key);
    connect();
    for (let step = 0; step < 220; step++) {
      const key = keys[pick(keys.length)]!;
      switch (pick(12)) {
        case 0: deliver(); connected = false; break;
        case 1: if (pick(3) === 0) { deliver(); connected = false; hub.restart(); } break;
        case 2: hub.report(key); break;
        case 3: if (!connected) connect(); break;
        case 4: if (connected) tables.unreadable(...(key.split("/") as [string, string])); break;
        case 5: tables.hello(undefined); connected = false; break; // an older hub for a while
        case 6: await clock.advance(pick(900)); break;
        case 7: lose(key, step); break;
        default: hub.change(key, `r${pick(7)}`, pick(4) ? { id: "r", n: step } : undefined);
      }
      if (pick(3) === 0) deliver();
      if (pick(4) === 0) await clock.advance(pick(200));
    }
    while (!connected) connect();
    for (const key of keys) hub.report(key);
    deliver();
    // without another hello: one more loss, while a read may be out, and a quiet minute or two
    for (const key of keys) lose(key, 999);
    await clock.advance(200);
    for (const key of keys) lose(key, 1_000);
    await clock.advance(120_000);
    same();
    hub.change(keys[0]!, "r0", { n: 1_001 });
    hub.sent = []; // it goes with the connection
    const { rows, replays } = hub.hello(cursor);
    tables.hello(rows);
    replays.forEach((frame) => tables.frame(frame));
    await clock.advance(120_000);
    same();
    const settled = reads;
    expect(settled).toBeGreaterThan(3);
    await clock.advance(600_000);
    expect(reads).toBe(settled); // in step: nothing asks again
  });
});

describe("the rules of a set", () => {
  const row = (n: number): RawRow => ({ n });
  const hello = (digest: string, more: Partial<HelloRows["sets"][number]> = {}): HelloRows => ({ sets: [{ kind: "todo", scope: "a", digest, ...more }], legacy: [] });
  const change = (base: string, digest: string, rows: WireRow[], gone: string[] = []): RowsFrame => ({ is: "change", kind: "todo", scope: "a", base, digest, rows, gone });
  const answer = (digest: string, rows: WireRow[]): RowsPage => ({ event_stream: "s", event_seq: 1, sets: [{ kind: "todo", scope: "a", digest, rows }] });

  it("applies the changes that came during a read from the one made on its answer", async () => {
    let give: (page: RowsPage) => void = () => {};
    const { tables, clock, seen } = page(["todo"], () => new Promise((done) => { give = done; }));
    tables.hello(hello("d3"));
    await clock.advance(0);
    tables.frame(change("d3", "d4", [{ id: "x", row: row(4) }]));
    tables.frame(change("d4", "d5", [{ id: "y", row: row(5) }], ["x"]));
    expect(tables.loaded("todo")).toBe(false);
    give(answer("d4", [{ id: "x", row: row(4) }, { id: "z", row: row(0) }]));
    await clock.advance(10_000);
    expect(rowsOf(tables, "todo", "a")).toEqual({ y: { n: 5 }, z: { n: 0 } });
    expect(seen.reads).toHaveLength(1);
  });

  it("keeps the rows of a set the hello does not name, and reads it only when it is ready with other content", async () => {
    const { tables, clock, seen } = page(["todo"], async () => answer("d1", [{ id: "x", row: row(1) }]));
    tables.hello(hello("d1"));
    await clock.advance(0);
    tables.hello({ sets: [], legacy: [] });
    await clock.advance(COLD_MS * 2);
    expect(rowsOf(tables, "todo", "a")).toEqual({ x: { n: 1 } });
    tables.frame({ is: "ready", kind: "todo", scope: "a", digest: "d1" });
    await clock.advance(1_000);
    expect(seen.reads).toHaveLength(1);
    expect(seen.cold).toEqual([]);
  });

  it.each([
    ["the last one it was promised never came", (tables: RowTables) => tables.hello(hello("d2", { replay: true }))],
    ["a frame of the set could not be read", (tables: RowTables) => tables.unreadable("todo", "a")],
  ])("takes no replay for the whole of what it missed when %s", async (_, before) => {
    let digest = "d1";
    const { tables, clock, seen } = page(["todo"], async () => answer(digest, [{ id: "x", row: row(1) }, ...(digest === "d3" ? [{ id: "missed", row: row(2) }, { id: "y", row: row(3) }] : [])]));
    tables.hello(hello("d1"));
    await clock.advance(0);
    before(tables);
    digest = "d3";
    tables.hello(hello("d3", { replay: true }));
    tables.frame({ is: "replay", kind: "todo", scope: "a", digest: "d3", rows: [{ id: "y", row: row(3) }], gone: [] });
    await clock.advance(1_000);
    expect(Object.keys(rowsOf(tables, "todo", "a"))).toEqual(["x", "missed", "y"]);
    expect(seen.reads).toHaveLength(2);
  });

  it("reads several sets with one request, waits while the page is hidden, and keeps unchanged rows as they are", async () => {
    let digest = "1";
    const { tables, clock, seen } = page(["todo"], async (names) => ({ event_stream: "s", event_seq: 1,
      sets: names.map(({ kind, scope }) => ({ kind, scope, digest, rows: [{ id: "same", row: { a: [1] } }, { id: "own", row: { digest } }] })) }));
    tables.hello({ sets: ["a", "b"].map((scope) => ({ kind: "todo", scope, digest })), legacy: [] });
    await clock.advance(0);
    expect(seen.reads.map((names) => names.length)).toEqual([2]);
    const same = tables.row("todo", "a", "same");
    digest = "2";
    seen.visible = false;
    for (const scope of ["a", "b"]) tables.frame({ is: "ready", kind: "todo", scope, digest });
    await clock.advance(5_000);
    expect(seen.reads).toHaveLength(1);
    expect(tables.waiting).toBe(true);
    seen.visible = true;
    tables.resume();
    await clock.advance(0);
    expect(seen.reads).toHaveLength(2);
    expect(tables.row("todo", "a", "same")).toBe(same);
    expect(seen.changed.at(-1)!.ids).toEqual(["own"]);
  });

  it("backs off while the read fails, stops, and starts again with news", async () => {
    let up = false;
    const { tables, clock, seen } = page(["todo"], async () => { if (!up) throw new Error("down"); return answer("d2", []); });
    tables.hello(hello("d1"));
    await clock.advance(10 * 60_000);
    expect(seen.reads).toHaveLength(READ_TRIES);
    expect(seen.cold).toEqual(["todo"]);
    expect(tables.isCold("todo")).toBe(true);
    up = true;
    tables.frame({ is: "ready", kind: "todo", scope: "a", digest: "d2" });
    await clock.advance(COALESCE_MS);
    expect(tables.loaded("todo")).toBe(true);
    expect(tables.isCold("todo")).toBe(false);
  });

  it("asks for no list the old way while an answer is on its way, however long it takes", async () => {
    let give: (page: RowsPage) => void = () => {};
    const { tables, clock, seen } = page(["todo"], () => new Promise((done) => { give = done; }));
    tables.hello(hello("d1"));
    await clock.advance(COLD_MS * 10);
    expect(seen.cold).toEqual([]);
    give(answer("d1", [{ id: "x", row: row(1) }]));
    await clock.advance(COLD_MS * 10);
    expect(rowsOf(tables, "todo", "a")).toEqual({ x: { n: 1 } });
    expect(seen.cold).toEqual([]);
    expect(seen.reads).toHaveLength(1);
  });

  it("waits out a slow answer without a kind, and the read of a set named meanwhile, before it asks for that kind's list", async () => {
    const gives: ((page: RowsPage) => void)[] = [];
    const { tables, clock, seen } = page(["session", "todo", "decision"], () => new Promise((done) => { gives.push(done); }));
    tables.hello({ sets: [{ kind: "session", scope: "m", digest: "s1" }], legacy: [] });
    await clock.advance(COLD_MS * 2);
    tables.frame({ is: "ready", kind: "todo", scope: "a", digest: "d1" }); // its owner is back: a read of it follows this one
    gives[0]!({ event_stream: "s", event_seq: 1, sets: [{ kind: "session", scope: "m", digest: "s1", rows: [] }] });
    await clock.advance(COLD_MS * 2);
    expect(seen.reads.map((names) => names.map(({ kind }) => kind))).toEqual([["session"], ["todo"]]);
    expect(seen.cold).toEqual([]);
    gives[1]!(answer("d1", []));
    await clock.advance(COLD_MS - 1);
    expect(seen.cold).toEqual([]);
    await clock.advance(1);
    expect(seen.cold).toEqual(["decision"]);
  });

  it("does not postpone the cold fallback when a retry hangs after a failed first read", async () => {
    let attempt = 0;
    const { tables, clock, seen } = page(["todo"], () => {
      attempt++;
      if (attempt === 1) return Promise.reject(new Error("down"));
      return new Promise(() => {}); // stalled retry
    });
    tables.hello(hello("d1"));
    await clock.advance(0); // attempt 1 fails, coldTimer armed for COLD_MS (3s), retry scheduled at 1s
    await clock.advance(1_000); // attempt 2 starts and hangs
    expect(seen.reads).toHaveLength(2);
    expect(seen.cold).toEqual([]);
    await clock.advance(COLD_MS - 1_000); // t = 3s since failure: cold fallback must fire
    expect(seen.cold).toEqual(["todo"]);
  });

  it("takes a list the old way for the kinds the hub names, and drops a set whose owner is gone", async () => {
    const { tables, clock, seen } = page(["todo"], async () => answer("d1", [{ id: "x", row: row(1) }]));
    expect(tables.on("todo")).toBe(false);
    tables.hello(hello("d1"));
    await clock.advance(0);
    expect(tables.on("todo")).toBe(true);
    tables.frame({ is: "legacy", kinds: ["todo"] });
    expect(tables.on("todo")).toBe(false);
    tables.frame({ is: "legacy", kinds: [] });
    expect(tables.on("todo")).toBe(true);
    tables.frame({ is: "off", kind: "todo", scope: "a" });
    expect(tables.loaded("todo")).toBe(false);
    expect(seen.changed.at(-1)).toEqual({ set: { kind: "todo", scope: "a" }, ids: ["x"] });
    tables.hello(undefined);
    expect(tables.on("todo")).toBe(false);
  });

  it("drops an answer of the connection or login before", async () => {
    let give: (page: RowsPage) => void = () => {};
    const { tables, clock } = page(["todo"], () => new Promise((done) => { give = done; }));
    tables.hello(hello("d1"));
    await clock.advance(0);
    tables.reset();
    give(answer("d1", [{ id: "x", row: row(1) }]));
    await clock.advance(1_000);
    expect(tables.of("todo")).toEqual([]);
  });

  it("cancels the answer on its way when the connection comes back, before it asks again", async () => {
    const asked: AbortSignal[] = [];
    const { tables, clock } = page(["todo"], (_, signal) => new Promise((done, fail) => {
      asked.push(signal);
      signal.addEventListener("abort", () => fail(signal.reason));
      if (asked.length === 2) done(answer("d2", [{ id: "x", row: row(2) }]));
    }));
    tables.hello(hello("d1"));
    await clock.advance(COLD_MS);
    expect(asked.map((signal) => signal.aborted)).toEqual([false]);
    tables.hello(hello("d2"));
    expect(asked.map((signal) => signal.aborted)).toEqual([true]);
    await clock.advance(10 * COLD_MS);
    expect(asked.map((signal) => signal.aborted)).toEqual([true, false]);
    expect(rowsOf(tables, "todo", "a")).toEqual({ x: { n: 2 } });
  });
});
