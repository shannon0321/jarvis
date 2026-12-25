import { describe, expect, it } from "vitest";
import { transcriptCoverage } from "./transcript-coverage";

describe("transcript coverage", () => {
  it("joins out-of-order spans only when the missing interval lands", () => {
    const coverage = transcriptCoverage();
    coverage.snapshot(100);
    coverage.observe(123, 130, false);
    coverage.observe(110, 125, false);
    expect(coverage.cursor()).toBe(100);
    expect(coverage.incomplete()).toBe(true);
    coverage.observe(100, 110, false);
    expect(coverage.cursor()).toBe(130);
    expect(coverage.incomplete()).toBe(false);
  });

  it("keeps a continuation open across a zero-width bridge and closes it on a terminal read", () => {
    const coverage = transcriptCoverage();
    coverage.observe(0, 100, true);
    coverage.observe(100, 100, false);
    expect(coverage.incomplete()).toBe(true);
    coverage.observe(100, 100, false, true);
    expect(coverage.incomplete()).toBe(false);
  });
});
