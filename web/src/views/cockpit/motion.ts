// The cockpit's motion. Two things travel on a spring: a list closing up or opening as it changes, and the right column as it
// comes, goes and turns. The rest is the tick of finished work and a count rolling. Everything reports something that
// happened; nothing here loops, and with reduced motion every state simply switches.
import { useLayoutEffect, useState } from "react";
import { exitsPlay } from "../../lib/busy-motion";
import { EASE } from "../../ui/atoms";

export interface Curve { easing: string; duration: number }

/** A damped spring as a CSS `linear()` curve and the time it takes to come to rest, or `within` ms; a plain curve where
 *  unsupported. */
export function spring(stiffness: number, damping: number, within?: number): Curve {
  const w = Math.sqrt(stiffness), z = damping / (2 * w), d = w * Math.sqrt(Math.max(1e-6, 1 - z * z));
  const at = (t: number) => z >= 1 ? 1 - Math.exp(-w * t) * (1 + w * t) : 1 - Math.exp(-z * w * t) * (Math.cos(d * t) + z * w / d * Math.sin(d * t));
  const rest = within ? within / 1000 : (z >= 1 ? 8.2 : 6.6 / z) / w;
  const points = Array.from({ length: 49 }, (_, i) => i === 48 ? "1" : (at(rest * i / 48) / at(rest)).toFixed(4));
  const easing = `linear(${points.join(",")})`;
  return typeof CSS !== "undefined" && CSS.supports?.("transition-timing-function", easing) ? { easing, duration: rest * 1000 } : { easing: EASE, duration: 420 };
}

/** Words on their way to the chat: about 530 ms with a hair of overshoot. */
export const GLIDE = spring(230, 25);
/** A list changing, the right column coming or turning, the sidebar folding: critically damped, no overshoot
 *  (styles.css `--spring-settle`). */
export const DEPTH = spring(300, 34.7, 440);
/** Something small that arrives: a hair of overshoot (`--spring-land`). */
export const LAND = spring(260, 25.8, 480);

/** Critically damped DEPTH spring (k=300, 440 ms) solved with an arbitrary starting velocity `s` of the way per second. */
export const SPRING_K = 300;
export const SPRING_W = Math.sqrt(SPRING_K);
export const SPRING_END = 0.44;
export const SPRING_STEP = 0.02;
export const SPRING_TIMES = Array.from({ length: Math.round(SPRING_END / SPRING_STEP) + 1 }, (_, i) => i * SPRING_STEP);

const springRaw = (t: number, s: number) => 1 - Math.exp(-SPRING_W * t) * (1 + (SPRING_W - s) * t);
/** Share of the way completed after `t` seconds, begun with relative speed `s` (1/s). */
export const springDone = (t: number, s = 0) => (t >= SPRING_END ? 1 : springRaw(t, s) / springRaw(SPRING_END, s));
/** Derivative of `springDone` (1/s) at `t` seconds. */
export const springSpeed = (t: number, s = 0) =>
  t >= SPRING_END ? 0 : (Math.exp(-SPRING_W * t) * (s + SPRING_W * (SPRING_W - s) * t)) / springRaw(SPRING_END, s);

/** One scalar on its way on the critically damped DEPTH spring, preserving its starting speed `v` (px/s). */
export class Way {
  readonly from: number;
  readonly to: number;
  readonly s: number;
  constructor(from: number, to: number, v = 0) {
    this.from = from;
    this.to = to;
    const d = to - from;
    this.s = Math.abs(d) < 1 ? 0 : Math.max(-2 * SPRING_W, Math.min(SPRING_W, v / d));
  }
  at(t: number): number { return this.from + (this.to - this.from) * springDone(t, this.s); }
  v(t: number): number { return (this.to - this.from) * springSpeed(t, this.s); }
}

export const TICK_MS = 220;
export const COLLAPSE_MS = 460;
export const ROLL_MS = 180;
/** Finished work in the unified tree: tick (120 + 220 ms) + 360 ms to read before descending. */
export const DONE_HOLD_MS = 700;
/** Latest a batched completion leaves after the first one finished. */
export const DONE_MAX_BATCH_MS = 1200;
/** Longest a hovered or focused finished row stays before descending. */
export const DONE_HOVER_MAX_MS = 2300;
/** When a shut branch head rolls its count and lights its ground once. */
export const HEAD_ANSWER_DELAY_MS = 220;
export const HEAD_LIT_MS = 360;

export function play(el: Element | null | undefined, frames: Keyframe[], options: KeyframeAnimationOptions): Animation | undefined {
  return el && exitsPlay() ? el.animate(frames, { easing: EASE, ...options }) : undefined;
}

/** What is about to leave the page and is put back for the eyes alone would load its pages, play its entrances and scroll to its top
 *  again: called once it is back, this has it stand as it does now. */
export function asItStands(el: HTMLElement) {
  const scrolled = [...el.querySelectorAll("*")].filter((part) => part.scrollTop || part.scrollLeft).map((part) => [part, { top: part.scrollTop, left: part.scrollLeft, behavior: "instant" }] as const);
  return () => {
    el.getAnimations({ subtree: true }).forEach((entrance) => { if (entrance.effect?.getComputedTiming().endTime !== Infinity) entrance.finish(); });
    scrolled.forEach(([part, to]) => part.scrollTo(to));
  };
}

/** Puts what is no longer there into `home` for its way out alone: nobody can press it or hear of it, and it is taken away at the
 *  end. `stands`: has it look as it did (asItStands). */
export function playOut(el: HTMLElement, home: Element, frames: Keyframe[], options: KeyframeAnimationOptions & { duration: number }, stands?: () => void) {
  if (!exitsPlay()) return;
  el.inert = true;
  el.setAttribute("aria-hidden", "true");
  el.querySelectorAll("iframe").forEach((frame) => frame.remove());
  home.append(el);
  stands?.();
  const gone = () => el.remove();
  // an animation of a page put in the background never finishes
  void Promise.race([play(el, frames, { ...options, fill: "forwards" })?.finished, new Promise((done) => setTimeout(done, options.duration + 400))]).then(gone, gone);
}

/** The value drawn a moment ago while `value` rolls over it, else undefined. */
export function useRoll(value: number, delay = 0): number | undefined {
  const [shown, setShown] = useState<{ value: number; from?: number }>({ value });
  if (shown.value !== value) setShown({ value, from: exitsPlay() ? shown.value : undefined });
  useLayoutEffect(() => {
    if (shown.from === undefined) return;
    const timer = setTimeout(() => setShown((s) => s.value === shown.value ? { value: s.value } : s), delay + ROLL_MS);
    return () => clearTimeout(timer);
  }, [shown, delay]);
  return shown.from;
}
