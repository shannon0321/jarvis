import { describe, expect, it, vi } from "vitest";
import { mergeTodoRows, readTodoRows, todoDetail } from "./todo-rows";
import { api } from "./api";

vi.mock("./api", () => ({ api: vi.fn(), enc: encodeURIComponent }));
vi.mock("./manager-choice", () => ({ MANAGER_HEADER: "X-Persona-Manager" }));

const a = { manager: "a", id: "1", title: "first", created_at: "", updated_at: "" };
const b = { ...a, manager: "b" };
const shard = (manager: string, revision: string, order: string[], base?: string) => ({ manager, revision, order, base });
const initial = { todos: [a, b], rows_v1: [shard("a", "a1", ["1"]), shard("b", "b1", ["1"])] };

describe("manager list revisions", () => {
  it("preserves order and unchanged rows and removes deleted keys and missing managers", () => {
    const before = mergeTodoRows(initial)!;
    const next = mergeTodoRows({ todos: [{ ...b, id: "2" }], rows_v1: [
      shard("a", "a2", [], "a1"), shard("b", "b2", ["2", "1"], "b1"),
    ] }, before)!;
    expect(next.todos.map((r) => r.id)).toEqual(["2", "1"]);
    expect(next.todos[1]).toBe(before.todos[1]);
    expect(mergeTodoRows({ todos: [], rows_v1: [shard("a", "a3", [], "a2")] }, next)?.todos).toEqual([]);
    expect(mergeTodoRows({ todos: [], rows_v1: [shard("b", "b3", ["2"])] }, next)).toBeUndefined();
  });

  it("advances cursors even for empty shards without redrawing unchanged rows", async () => {
    const before = mergeTodoRows(initial)!;
    const next = mergeTodoRows({ todos: [], rows_v1: [
      shard("a", "a1", ["1"], "a1"), shard("b", "b1", ["1"], "b1"), shard("c", "c1", []),
    ] }, before)!;
    expect(next.todos).toBe(before.todos);
    vi.mocked(api).mockResolvedValueOnce({ todos: [a] });
    expect((await readTodoRows(next)).todos).toEqual([a]);
    expect(api).toHaveBeenCalledExactlyOnceWith("/todos?rows=1&since=a1&since=b1&since=c1");
    vi.mocked(api).mockClear();
  });

  it("resyncs a missed base with a fresh lightweight snapshot and reads detail on its manager", async () => {
    vi.mocked(api).mockResolvedValueOnce({ todos: [], rows_v1: [shard("a", "a5", ["1"], "a4")] })
      .mockResolvedValueOnce({ todos: [a], rows_v1: [shard("a", "a5", ["1"])] }).mockResolvedValueOnce({ todo: { ...a, notes: "full" } });
    expect((await readTodoRows(initial)).todos).toEqual([{ ...a, light: true }]);
    expect(api).toHaveBeenNthCalledWith(2, "/todos?rows=1");
    expect((await todoDetail(a)).notes).toBe("full");
    expect(api).toHaveBeenLastCalledWith("/todos/1", { headers: { "X-Persona-Manager": "a" } });
  });
});
