import { describe, expect, it } from "vitest";
import { initI18n } from "../i18n";
import { formatLatencyMs, summarizeStepTelemetry } from "./session-insights";
import type { Item } from "./types";

const item = (partial: Partial<Item> & Pick<Item, "id" | "seq">): Item => ({
  role: "assistant",
  kind: "text",
  ...partial,
});

describe("formatLatencyMs & summarizeStepTelemetry", () => {
  it("formats sub-second latencies in ms and >= 1s in seconds", async () => {
    await initI18n("en");
    expect(formatLatencyMs(0)).toBe("0 ms");
    expect(formatLatencyMs(342)).toBe("342 ms");
    expect(formatLatencyMs(999)).toBe("999 ms");
    expect(formatLatencyMs(1000)).toBe("1 s");
    expect(formatLatencyMs(1450)).toBe("1.45 s");
    expect(formatLatencyMs(12_340)).toBe("12.3 s");
  });

  it("aggregates per-step tokens, duration, and TTFT and returns null when empty", () => {
    expect(summarizeStepTelemetry([], null)).toBeNull();
    expect(summarizeStepTelemetry([item({ id: "t1", seq: 1 })], 0)).toBeNull();

    const summary = summarizeStepTelemetry(
      [
        item({ id: "t1", seq: 1, ttft_ms: 210, usage: [{ model: "claude-opus-4-5", in: 800, out: 200, cache_read: 5000 }] }),
        item({ id: "r1", seq: 2, usage: [{ id: "sub-1", model: "claude-sonnet-4-5", in: 400, out: 100 }] }),
      ],
      1850,
    )!;
    expect(summary.tokens).toEqual({
      input: 1200,
      output: 300,
      cacheRead: 5000,
      cacheWrite: 0,
      total: 6500,
      hasCache: true,
    });
    expect(summary.durationMs).toBe(1850);
    expect(summary.ttftMs).toBe(210);
  });
});
