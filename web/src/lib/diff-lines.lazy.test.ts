// A work group's edit rows (views/chat/ActionRow.tsx, a first-screen file) need only the line diff for their +N -N.
// Importing it from lib/compare.ts put the Git panel's document readers (Word, PowerPoint, Excel, PDF) and their
// lib-compare strings on every first screen (the module boundary is a rule of scripts/dependency-graph.mjs).
import { describe, expect, it } from "vitest";
import startup from "../i18n/startup-namespaces.json";
import { diffLines as fromCompare } from "./compare";
import { diffLines } from "./diff-lines";

describe("the line diff's loading boundary", () => {
  it("keeps lib/compare.ts's strings off the first screen", () => {
    expect(startup).not.toContain("lib-compare");
  });

  it("is the same diff the Compare view uses", () => {
    expect(fromCompare).toBe(diffLines);
    expect(diffLines(["a", "b"], ["a", "c"])).toEqual([
      { kind: "same", text: "a" },
      { kind: "del", text: "b" },
      { kind: "add", text: "c" },
    ]);
  });
});
