// The People page's rows: how a chat stands, which filters hold it, what a search finds and which day it is listed under.
import { describe, expect, it } from "vitest";
import type { MissionRow } from "../../lib/mission";
import type { Todo } from "../../lib/todos";
import type { RoomPerson, RoomRow } from "../../lib/types";
import { chatRows, inFilter, matches, sectionsOf, whenOf, FILTERS, type Known } from "./standing";

const NOW = new Date(2030, 0, 10, 15, 0).getTime();
const at = (days: number, hour = 12) => new Date(2030, 0, 10 - days, hour, 0).toISOString();
const me: RoomPerson = { side: "side_a", name: "Alice", assistant: "Friday", hue: "blue", team: "Order storage" };
const person = (side: string, name: string, assistant: string, team = ""): RoomPerson => ({ side, name, assistant, hue: "teal", ...(team && { team }) });
const bob = person("side_b", "Bob", "Kira", "Billing"), carol = person("side_c", "Carol", "Otto"), wang = person("side_w", "王小明", "小满", "数据平台");
const two = (id: string, them: RoomPerson, patch: Partial<RoomRow> = {}): RoomRow =>
  ({ id, state: "open", me: me.side, host: me.side, people: [me, them], rev: 1, at: at(0), unread: 0, ...patch }) as RoomRow;
const group = (id: string, name: string, others: RoomPerson[], patch: Partial<RoomRow> = {}): RoomRow =>
  ({ id, name, state: "open", me: me.side, host: me.side, people: [me, ...others], rev: 1, at: at(0), unread: 0, ...patch }) as RoomRow;
const task = (room: string, title: string, patch: Partial<Todo> = {}) =>
  ({ id: title, title, todo: { id: title, title, room_id: room, ...patch } as Todo }) as MissionRow;
const byPerson = (name: string) => ({ kind: "person" as const, name });
const byAssistant = (name: string) => ({ kind: "session" as const, name });

const standing = (room: RoomRow, known: Partial<Known> = {}) => chatRows([room], { needs: [], open: [], done: [], ...known })[0]!;
const kind = (room: RoomRow, known: Partial<Known> = {}) => standing(room, known).standing;

describe("how a chat stands", () => {
  const room = two("room_b", bob);

  it("says the question for the owner before anything else, the first of the needs", () => {
    const known = { needs: [{ chat: "room_b", ask: "Can we start at 22:00?" }, { chat: "room_b", ask: "rm -rf ~/old" }, { chat: "room_x", ask: "not this" }], open: [task("room_b", "Ship it")] };
    expect(kind(room, known)).toEqual({ kind: "question", text: "Can we start at 22:00?" });
    expect(standing(room, known).needs).toBe(2);
  });

  it("says that a colleague wants to connect, and waits for them until they have agreed", () => {
    const comparing = two("room_c", carol, { state: "comparing", agreed: [] });
    expect(kind(comparing)).toEqual({ kind: "connect", person: "Carol" });
    expect(standing(comparing).needs).toBe(1);
    expect(kind({ ...comparing, agreed: [me.side] })).toEqual({ kind: "invited" });
    expect(kind(two("room_i", bob, { state: "invited", people: [me] }))).toEqual({ kind: "invited" });
  });

  it("says whom the owner waits for and for what, before their own open task there", () => {
    const open = [task("room_b", "Retake the screenshots"), task("room_b", "Release notes", { responsible: byAssistant("Kira") })];
    expect(kind(room, { open })).toEqual({ kind: "waiting", who: "Kira", what: "Release notes" });
    expect(kind(room, { open: [task("room_b", "Review", { responsible: byPerson("Bob") })] })).toEqual({ kind: "waiting", who: "Bob", what: "Review" });
    // an Agent of our own that carries their assistant's name is not their side
    expect(kind(room, { open: [task("room_b", "Ours", { responsible: { ...byAssistant("Kira"), machine_id: "m", session_id: "s" } })] }))
      .toEqual({ kind: "doing", title: "Ours" });
  });

  it("finds the member of a group whose side holds a task, and nobody who left", () => {
    const rollout = group("room_g", "Rollout", [bob, { ...carol, left: true }]);
    expect(kind(rollout, { open: [task("room_g", "Pause the job", { responsible: byAssistant("Kira") })] })).toEqual({ kind: "waiting", who: "Kira", what: "Pause the job" });
    expect(kind(rollout, { open: [task("room_g", "Move back", { responsible: byAssistant("Otto") })] })).toEqual({ kind: "doing", title: "Move back" });
  });

  it("then says the last thing done there today, not one called off, then only since when it is quiet", () => {
    const done = [task("room_b", "Dropped", { done_at: at(0, 14), cancelled_at: at(0, 14) }), task("room_b", "Billing checked", { done_at: at(0, 13) }),
      task("room_b", "Older", { done_at: at(0, 9) })];
    expect(kind(room, { done })).toEqual({ kind: "done", title: "Billing checked" });
    expect(kind(room, { done: done.slice(0, 1) })).toEqual({ kind: "quiet" });
    expect(kind(room, { open: [task("room_z", "Another chat's")] })).toEqual({ kind: "quiet" });
  });

  it("says a chat ended, whatever its tasks do", () => {
    expect(kind({ ...room, state: "closed" }, { open: [task("room_b", "Still open")] })).toEqual({ kind: "closed" });
  });
});

describe("the filters", () => {
  const rows = chatRows([
    two("room_b", bob), two("room_c", carol, { state: "comparing", agreed: [me.side] }), two("room_w", wang),
    group("room_g", "Rollout", [bob, carol]), two("room_n", person("side_n", "Nina", "Echo")),
  ], { needs: [{ chat: "room_g", ask: "?" }], open: [task("room_w", "看日志", { responsible: byPerson("王小明") })], done: [] });
  const held = (filter: (typeof FILTERS)[number]) => rows.filter((row) => inFilter(row, filter)).map((row) => row.room.id);

  it("holds each chat where it belongs", () => {
    expect(held("all")).toHaveLength(5);
    expect(held("needs")).toEqual(["room_g"]);
    expect(held("waiting")).toEqual(["room_c", "room_w"]);
    expect(held("people")).toEqual(["room_b", "room_c", "room_w", "room_n"]);
    expect(held("groups")).toEqual(["room_g"]);
  });
});

describe("a search", () => {
  const rows = chatRows([two("room_b", bob), two("room_w", wang), group("room_g", "Incident 1204", [bob, wang]), group("room_h", "Gone", [{ ...wang, left: true }, carol])],
    { needs: [], open: [], done: [] });
  const found = (query: string) => rows.filter((row) => matches(row, query)).map((row) => row.room.id);

  it("finds by name, assistant, team or group, in any case and width, and in Chinese", () => {
    expect(found("bob")).toEqual(["room_b", "room_g"]);
    expect(found("KIRA")).toEqual(["room_b", "room_g"]);
    expect(found("billing")).toEqual(["room_b", "room_g"]);
    expect(found("ｂｉｌｌｉｎｇ")).toEqual(["room_b", "room_g"]);
    expect(found("incident")).toEqual(["room_g"]);
    expect(found("小明")).toEqual(["room_w", "room_g"]);
    expect(found("数据")).toEqual(["room_w", "room_g"]);
    expect(found("bob 小满")).toEqual(["room_g"]);
    expect(found("  ")).toHaveLength(4);
    // one who left a group is not found there, nor is the owner's own team everywhere
    expect(found("order storage")).toEqual([]);
  });
});

describe("the days", () => {
  it("lists what waits first, then today, this week and earlier", () => {
    const rows = chatRows([two("room_1", bob, { at: at(0, 14) }), two("room_2", carol, { at: at(1) }), two("room_3", wang, { at: at(6, 0) }),
      two("room_4", person("side_n", "Nina", "Echo"), { at: at(7, 23) }), two("room_5", person("side_m", "Mei", "Otto"), { at: at(9) })],
      { needs: [{ chat: "room_5", ask: "?" }], open: [], done: [] });
    expect(sectionsOf(rows, NOW).map((one) => [one.section, one.rows.map((row) => row.room.id)]))
      .toEqual([["needs", ["room_5"]], ["today", ["room_1"]], ["week", ["room_2", "room_3"]], ["earlier", ["room_4"]]]);
  });

  it("reads a time by the calendar", () => {
    expect([at(0, 0), at(1, 23), at(2), at(6, 0), at(7, 23)].map((one) => whenOf(one, NOW))).toEqual(["clock", "yesterday", "weekday", "weekday", "date"]);
  });
});
