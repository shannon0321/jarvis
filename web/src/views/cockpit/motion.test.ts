/// <reference types="node" />
// The springs are written twice, as CSS tokens for what CSS moves and as curves for what script moves: here they are one.
import { readFileSync } from "node:fs";
import { afterEach, expect, it, vi } from "vitest";
import { spring, springDone, springSpeed, Way } from "./motion";

const css = readFileSync(new URL("../../styles.css", import.meta.url), "utf8");
/** The points of a `linear()`, each as [how far in time, how far on the way], both 0 to 1. */
function points(easing: string): [number, number][] {
  const stops = /linear\((.*)\)/.exec(easing)![1].split(",").map((stop) => stop.trim().split(" "));
  return stops.map(([value, at], i) => [at ? parseFloat(at) / 100 : i / (stops.length - 1), Number(value)]);
}
const at = (curve: [number, number][], time: number) => {
  const next = Math.max(1, curve.findIndex(([when]) => when >= time)), [[t0, v0], [t1, v1]] = [curve[next - 1], curve[next]];
  return v0 + (v1 - v0) * (time - t0) / (t1 - t0);
};

afterEach(() => vi.unstubAllGlobals());

it.each([["press", 900, 54], ["settle", 300, 34.7], ["land", 260, 25.8]] as const)("--spring-%s is the spring script uses", (name, stiffness, damping) => {
  vi.stubGlobal("CSS", { supports: () => true });
  const ms = Number(new RegExp(`--dur-${name}: (\\d+)ms`).exec(css)![1]);
  const token = points(new RegExp(`--spring-${name}: (linear\\([^;]+\\));`).exec(css)![1]);
  const script = spring(stiffness, damping, ms);
  expect(script.duration).toBe(ms);
  const drawn = points(script.easing);
  for (let i = 0; i <= 40; i++) expect(at(token, i / 40), `${i / 40}`).toBeCloseTo(at(drawn, i / 40), 1.6);
});

it("comes to rest exactly where it is going", () => {
  vi.stubGlobal("CSS", { supports: () => true });
  const curve = points(spring(300, 34.7, 440).easing);
  expect(curve.at(-1)![1]).toBe(1);
  expect(1 - curve.at(-2)![1]).toBeLessThan(.002);
});

it("matches the locked DEPTH curve checkpoints (G5) and preserves initial velocity on interruption (G6)", () => {
  const expected: [number, number][] = [[0.032, 0.11], [0.064, 0.31], [0.100, 0.52], [0.140, 0.70], [0.180, 0.82], [0.220, 0.90], [0.300, 0.97], [0.440, 1.0]];
  for (const [t, pct] of expected) expect(Math.abs(springDone(t, 0) - pct)).toBeLessThan(0.03);
  expect(springDone(0, 0)).toBe(0);
  expect(springDone(0.44, 0)).toBe(1);
  expect(springSpeed(0.44, 0)).toBe(0);
  // Interrupted midway: reversing direction preserves incoming velocity at t = 0 rather than snapping it to zero.
  const first = new Way(0, 200, 0);
  const midPos = first.at(0.12);
  const midVel = first.v(0.12);
  expect(midVel).toBeGreaterThan(200);
  const reversed = new Way(midPos, 0, midVel);
  expect(reversed.at(0)).toBeCloseTo(midPos, 4);
  expect(Math.abs(reversed.v(0) - midVel) / midVel).toBeLessThan(0.01);
  expect(reversed.at(0.44)).toBeCloseTo(0, 4);
});
