import { expect, it } from "vitest";
import { diffLines } from "./diff-lines";

it("reads a new or an emptied file off without comparing: nothing is copied for a side that is not there", () => {
  const lines = Array.from({ length: 50_000 }, (_, i) => `line ${i}`);
  const slice = Int32Array.prototype.slice;
  let copies = 0;
  Int32Array.prototype.slice = function (...range) { copies++; return slice.apply(this, range); };
  try {
    expect(diffLines([], lines)).toEqual(lines.map((text) => ({ kind: "add", text })));
    expect(diffLines(lines, [])).toEqual(lines.map((text) => ({ kind: "del", text })));
  } finally {
    Int32Array.prototype.slice = slice;
  }
  expect(copies).toBe(0);
});
