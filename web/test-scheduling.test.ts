import { afterEach, expect, it, vi } from "vitest";
import { testWorkerLimit, testWorkers } from "./test-scheduling";

afterEach(() => vi.unstubAllEnvs());

it("bounds file workers without leaving a small machine serial", () => {
  expect(testWorkers(1)).toBe(1);
  expect(testWorkers(2)).toBe(1);
  expect(testWorkers(4)).toBe(3);
  expect(testWorkers(9)).toBe(8);
  expect(testWorkers(64)).toBe(8);
  expect(testWorkers(128)).toBe(8);
});

it("keeps an explicit caller or project worker limit", () => {
  expect(testWorkers(64, 2)).toBe(2);
  expect(testWorkers(64, "50%")).toBe("50%");
  expect(testWorkers(64, 2, Infinity, 60, "6")).toBe(2);
  expect(testWorkerLimit().config?.call({}, { test: { maxWorkers: 2 } }, {} as never)).toBeUndefined();
  expect(testWorkerLimit().config?.call({}, { test: { maxWorkers: "50%" } }, {} as never)).toBeUndefined();
});

it("sets a default through Vite's config hook without replacing other test options", () => {
  expect(testWorkerLimit(64, Infinity, 0, "").config?.call({}, { test: { isolate: true } }, {} as never)).toEqual({ test: { maxWorkers: 8 } });
});

it("gives a laptop-class machine three workers, and larger ones the usual limit", () => {
  const GB = 1024 ** 3;
  expect(testWorkers(10, undefined, 16 * GB)).toBe(3);
  expect(testWorkers(12, undefined, 8 * GB)).toBe(3);
  expect(testWorkers(2, undefined, 8 * GB)).toBe(1);
  expect(testWorkers(10, undefined, 32 * GB)).toBe(8);
  expect(testWorkers(64, undefined, 16 * GB)).toBe(8);
  expect(testWorkers(10, 6, 16 * GB)).toBe(6);
  expect(testWorkerLimit(10, 16 * GB, 0, "").config?.call({}, {}, {} as never)).toEqual({ test: { maxWorkers: 3 } });
});

it("scales down workers on loaded high-core hosts and honors VITEST_MAX_WORKERS", () => {
  const GB = 1024 ** 3;
  expect(testWorkers(64, undefined, 128 * GB, 31.9)).toBe(8);
  expect(testWorkers(64, undefined, 128 * GB, 32)).toBe(4);
  expect(testWorkers(64, undefined, 128 * GB, 51.1)).toBe(4);
  expect(testWorkers(64, undefined, 128 * GB, 51.2)).toBe(2);
  expect(testWorkers(64, undefined, 128 * GB, 90)).toBe(2);
  // Laptop cap stays at 3 even under load.
  expect(testWorkers(10, undefined, 16 * GB, 10)).toBe(3);

  // Environment override beats load scaling; invalid values fall back to automatic sizing.
  expect(testWorkers(64, undefined, 128 * GB, 80, "3")).toBe(3);
  expect(testWorkers(64, undefined, 128 * GB, 80, "25%")).toBe("25%");
  expect(testWorkers(64, undefined, 128 * GB, 80, "0")).toBe(2);
  expect(testWorkers(64, undefined, 128 * GB, 80, "abc")).toBe(2);

  vi.stubEnv("VITEST_MAX_WORKERS", "3");
  expect(testWorkerLimit(64, 128 * GB, 80).config?.call({}, {}, {} as never)).toEqual({ test: { maxWorkers: 3 } });
  vi.stubEnv("VITEST_MAX_WORKERS", "");
  expect(testWorkerLimit(64, 128 * GB, 40).config?.call({}, {}, {} as never)).toEqual({ test: { maxWorkers: 4 } });
  expect(testWorkerLimit(64, 128 * GB, 60).config?.call({}, {}, {} as never)).toEqual({ test: { maxWorkers: 2 } });
});
