import { availableParallelism, totalmem } from "node:os";
import type { Plugin } from "vite";

// Every isolated file loads the shared catalog and its own module graph. Spawning one
// process per host CPU makes small runners spend their CPU on initialization and
// scheduling instead of the suite (vitest run --maxWorkers=8 measured in #12458).
// On a laptop-class machine (at most 12 CPUs and 16 GB) memory runs out first: three workers, as
// scripts/test/machine_limits.py gives the test tiers there.
const SMALL_MEMORY = 16.5 * 1024 ** 3;

export function testWorkers(parallelism = availableParallelism(), configured?: number | string, memory = Infinity): number | string {
  if (configured !== undefined) return configured;
  const limit = parallelism <= 12 && memory <= SMALL_MEMORY ? 3 : 8;
  return Math.min(limit, Math.max(parallelism - 1, 1));
}

export const testWorkerLimit = (parallelism?: number, memory = totalmem()): Plugin => ({
  name: "persona-test-worker-limit",
  config(config) {
    if (config.test?.maxWorkers === undefined) return { test: { maxWorkers: testWorkers(parallelism, undefined, memory) } };
  },
});
