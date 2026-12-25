import { describe, expect, it } from "vitest";
import type { Interaction } from "./types";
import { holdsTheTurn } from "./turn-asks";

const ix = (id: string, more: Partial<Interaction> = {}) => ({ id, machine_id: "hub", session_id: "c1", kind: "permission", ...more }) as Interaction;
const holds = (more?: Partial<Interaction>) => holdsTheTurn(ix("card", more), "hub", "c1");

describe("holdsTheTurn", () => {
  it("is the conversation's own card and its subagent's, not a folded worker's, a side session's or another chat's", () => {
    expect(holds()).toBe(true);
    expect(holds({ agent_id: "a1", agent_type: "Explore" })).toBe(true);
    expect(holds({ session_id: "w1", folded_under: "c1", folded_as: "worker" })).toBe(false);
    expect(holds({ session_id: "s1", folded_side: "c1", folded_as: "side" })).toBe(false);
    expect(holds({ session_id: "c2" })).toBe(false);
    expect(holds({ machine_id: "mac" })).toBe(false);
  });

  it("does not let a card folded under another session count as its own, even on the same id", () => {
    expect(holds({ folded_under: "lead" })).toBe(false);
    expect(holds({ folded_side: "lead" })).toBe(false);
  });
});
