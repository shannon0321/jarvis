// session-review.ts numbers a turn's hunks; the code viewer (code-view.ts: trees, highlighting, split rows) is a page
// of its own. Importing hunkRows from code-view.ts put that whole module wherever session-review.ts loaded (the module
// boundary is a rule of scripts/dependency-graph.mjs).
import { describe, expect, it } from "vitest";
import { hunkRows as fromCodeView } from "./code-view";
import { hunkRows } from "./hunk-rows";

describe("hunk rows", () => {
  it("is the same function code-view.ts exports to the viewer", () => {
    expect(fromCodeView).toBe(hunkRows);
    expect(hunkRows({ old_start: 3, new_start: 7, lines: [" a", "-b", "+c", "\\ No newline at end of file"] })).toEqual([
      { kind: "context", old: 3, new: 7, text: "a", oldAt: 0, newAt: 0 },
      { kind: "del", old: 4, text: "b", oldAt: 1 },
      { kind: "add", new: 8, text: "c", newAt: 1 },
      { kind: "note", text: "No newline at end of file" },
    ]);
  });
});
