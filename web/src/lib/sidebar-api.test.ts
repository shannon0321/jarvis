import { describe, expect, it } from "vitest";
import { onFoldAll, setAllFolded, stepIndex } from "./sidebar-api";

describe("folding every group", () => {
  it("tells every listener, until it is taken back", () => {
    const seen: boolean[] = [];
    const off = onFoldAll((f) => seen.push(f));
    setAllFolded(true);
    setAllFolded(false);
    off();
    setAllFolded(true);
    expect(seen).toEqual([true, false]);
  });
});

describe("walking the rows", () => {
  it("steps to the next and previous, wrapping round", () => {
    expect(stepIndex(5, 1, 1)).toBe(2);
    expect(stepIndex(5, 1, -1)).toBe(0);
    expect(stepIndex(5, 4, 1)).toBe(0);
    expect(stepIndex(5, 0, -1)).toBe(4);
  });
  it("starts at the first going down and the last going up when no row is open", () => {
    expect(stepIndex(5, -1, 1)).toBe(0);
    expect(stepIndex(5, -1, -1)).toBe(4);
  });
  it("has no row to step to in an empty list", () => {
    expect(stepIndex(0, -1, 1)).toBe(-1);
  });
});
