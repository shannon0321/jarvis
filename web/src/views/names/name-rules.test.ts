import { describe, expect, it } from "vitest";
import { PERSONA_SERVERS } from "../../lib/compatibility";
import { nameProblem } from "./name-rules";

describe("a name", () => {
  it("is nobody's when it is one of the app's, in any letters", () => {
    for (const name of PERSONA_SERVERS) {
      expect(nameProblem(name, ""), name).toBe("reserved");
      expect(nameProblem(` ${name.toUpperCase()} `, ""), name).toBe("reserved");
    }
    expect(nameProblem("Personal", "")).toBeNull();
  });

  it("has one to forty characters, counted as people do", () => {
    expect(nameProblem("  ", "")).toBe("empty");
    expect(nameProblem("王".repeat(40), "")).toBeNull();
    expect(nameProblem("王".repeat(41), "")).toBe("long");
    // forty emoji are forty characters, not eighty
    expect(nameProblem("🙂".repeat(40), "")).toBeNull();
  });

  it("has nothing in it that cannot be seen", () => {
    for (const hidden of ["\n", "\t", "\u007f", "\u009f", "\u061c", "\u200e", "\u200f", "\u202a", "\u202e", "\u2066", "\u2069"]) {
      expect(nameProblem(`Al${hidden}ice`, ""), `U+${hidden.codePointAt(0)!.toString(16)}`).toBe("characters");
    }
  });

  it("is not the other one's, whatever the case", () => {
    expect(nameProblem("Friday", "friday ")).toBe("same");
    expect(nameProblem("Friday", "Alice")).toBeNull();
  });
});
