import { describe, expect, it } from "vitest";
import { modelShort, sessionContextCompacting } from "./context-usage";

describe("sessionContextCompacting", () => {
  it("reads compaction state from facets first, falling back to session.compaction", () => {
    expect(sessionContextCompacting({})).toBe(false);
    expect(sessionContextCompacting({ compaction: { state: "running", started_at: "" } })).toBe(true);
    expect(sessionContextCompacting({ facets: { context: { used: 100, source: "reported", compacting: true } } })).toBe(true);
    expect(sessionContextCompacting({ facets: { context: { used: 100, source: "reported", compacting: false } }, compaction: { state: "running", started_at: "" } })).toBe(false);
  });
});

describe("modelShort", () => {
  it("shortens Claude ids and keeps the rest", () => {
    expect(modelShort("claude-opus-5-5")).toBe("opus 5.5");
    expect(modelShort("claude-sonnet-4-5-20250929")).toBe("sonnet 4.5");
    expect(modelShort("claude-opus-5-5[1m]")).toBe("opus 5.5 1M");
    expect(modelShort("opus")).toBe("opus");
    expect(modelShort("gpt-5.5")).toBe("gpt-5.5");
    expect(modelShort(undefined)).toBe("");
  });
  it("keeps a gateway's routing prefix intact", () => {
    expect(modelShort("passthrough/route-gemini-4-carbon/gemini-4-carbon")).toBe("passthrough/route-gemini-4-carbon/gemini-4-carbon");
    expect(modelShort("route/kimi-k3.1-pro")).toBe("route/kimi-k3.1-pro");
    expect(modelShort("passthrough/claude-opus-5-5")).toBe("passthrough/claude-opus-5-5");
    expect(modelShort("passthrough/claude-opus-5-5[1m]")).toBe("passthrough/claude-opus-5-5[1m]");
  });
});
