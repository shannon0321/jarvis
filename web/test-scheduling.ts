import { availableParallelism, loadavg, totalmem } from "node:os";
import type { Plugin } from "vite";

// Every isolated file loads the shared catalog and its own module graph. Spawning one
// process per host CPU makes small runners spend their CPU on initialization and
// scheduling instead of the suite (vitest run --maxWorkers=8 measured in #12458).
// On a laptop-class machine (at most 12 CPUs and 16 GB) memory runs out first: three workers, as
// scripts/test/machine_limits.py gives the test tiers there.
// On a shared high-core host, many concurrent agents running bare `vitest run` can saturate the
// machine; once 1-minute load reaches half the CPUs, scale bare runs down from 8 to 2-4.
const SMALL_MEMORY = 16.5 * 1024 ** 3;

function parseEnvWorkers(raw: string | undefined): number | string | undefined {
  const value = raw?.trim();
  if (!value) return undefined;
  if (/^\d+%$/.test(value)) return Number.parseInt(value, 10) > 0 ? value : undefined;
  const n = Number(value);
  return Number.isInteger(n) && n > 0 ? n : undefined;
}

export function testWorkers(
  parallelism = availableParallelism(),
  configured?: number | string,
  memory = Infinity,
  load1m = 0,
  envWorkers?: string,
): number | string {
  if (configured !== undefined) return configured;
  const fromEnv = parseEnvWorkers(envWorkers);
  if (fromEnv !== undefined) return fromEnv;
  const limit = parallelism <= 12 && memory <= SMALL_MEMORY
    ? 3
    : load1m >= parallelism * 0.8
      ? 2
      : load1m >= parallelism * 0.5
        ? 4
        : 8;
  return Math.min(limit, Math.max(parallelism - 1, 1));
}

export const testWorkerLimit = (
  parallelism?: number,
  memory = totalmem(),
  load1m?: number,
  envWorkers?: string,
): Plugin => ({
  name: "persona-test-worker-limit",
  config(config) {
    if (config.test?.maxWorkers === undefined) {
      const load = load1m ?? loadavg()[0];
      const env = envWorkers ?? process.env.VITEST_MAX_WORKERS;
      return { test: { maxWorkers: testWorkers(parallelism, undefined, memory, load, env) } };
    }
  },
});
