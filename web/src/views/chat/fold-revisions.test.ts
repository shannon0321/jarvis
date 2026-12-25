import { beforeEach, describe, expect, it, vi } from "vitest";
import { readItemsPage } from "../../lib/item-upserts";
import type { Item } from "../../lib/types";
import { FoldRevisions } from "./fold-revisions";

vi.mock("../../lib/item-upserts", () => ({ readItemsPage: vi.fn() }));
const page = vi.mocked(readItemsPage);
const fold: Item = { id: "fold:start#0", seq: 1, role: "assistant", kind: "fold",
  fold: { items: 25, tools: 12, thoughts: 0, through_seq: 25, through_id: "end#0",
    activity: { read_files: 4, edited_files: 1 } } };
const revision: Item = { id: "end#0", seq: 25, kind: "tool_result", role: "user", is_error: true };

beforeEach(() => { page.mockReset(); });

describe("folded range revisions", () => {
  it("follows advancing continuation pages until the entire range is covered", async () => {
    const repairs = new FoldRevisions("/sessions/m/s");
    const rows: Item[] = [];
    page.mockImplementation(async (path) => {
      const query = new URLSearchParams(path.split("?")[1]);
      const seq = Number(query.get("from_seq"));
      expect(query.get("from_id")).toBe(seq === 1 ? "start#0" : null);
      expect(query.get("through_id")).toBe("end#0");
      const row: Item = { ...revision, id: `item-${seq}#0`, seq };
      rows.push(row);
      return { items: [row], history: "history", folded_range: true, more: seq < 25, to_seq: seq };
    });
    const projected = await new Promise<Item[]>((resolve) => {
      repairs.refresh(fold, [revision], "history", "history:1", (_fold, rows) => resolve(rows));
    });
    expect(page).toHaveBeenCalledTimes(25);
    expect(projected).toEqual(rows);
  });

  it("lets the same cursor retry after an uncertified range and deduplicates it once accepted", async () => {
    const repairs = new FoldRevisions("/sessions/m/s");
    const apply = vi.fn();
    page.mockResolvedValueOnce({ items: [revision] }).mockResolvedValue({ items: [revision], folded_range: true });
    await repairs.refresh(fold, [revision], "history", "history:1", apply);
    expect(apply).not.toHaveBeenCalled();
    await repairs.refresh(fold, [revision], "history", "history:1", apply);
    expect(apply).toHaveBeenCalledWith(fold, [revision]);
    await repairs.refresh(fold, [revision], "history", "history:1", apply);
    expect(page).toHaveBeenCalledTimes(2);
  });
});

it("projects a newer revision queued while the older projection fails", async () => {
  const repairs = new FoldRevisions("/sessions/m/s");
  let fail!: (error: Error) => void;
  page.mockImplementationOnce(() => new Promise((_resolve, reject) => { fail = reject; }));
  const corrected = { ...revision, is_error: false };
  page.mockResolvedValueOnce({ items: [corrected], folded_range: true, history: "h", to_seq: 25 });
  const applied = new Promise<Item[]>((resolve) => {
    const apply = (_fold: Item, rows: Item[]) => resolve(rows);
    repairs.refresh(fold, [revision], "h", "cursor:1", apply);
    repairs.refresh(fold, [corrected], "h", "cursor:2", apply);
  });
  fail(new Error("offline"));
  await expect(applied).resolves.toEqual([corrected]);
  expect(page).toHaveBeenCalledTimes(2);
});
