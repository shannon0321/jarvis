import { describe, expect, it } from "vitest";
import { collapseMounted, followsAgain, isScrollbarPress, jumpLabel, leavesOnKey, leavesOnScrollbarDrag, leavesOnTouch, leavesOnWheel } from "./disclosure";

describe("collapseMounted", () => {
  it("keeps a lazy collapse's content while it closes, drops it once closed", () => {
    expect(collapseMounted(true, false, false)).toBe(false);
    expect(collapseMounted(true, true, false)).toBe(true);
    expect(collapseMounted(true, false, true)).toBe(true);
    expect(collapseMounted(false, false, false)).toBe(true);
  });
});

// cindy's autoFollowIntent.test.ts, the cases that apply to a scroll view of our own
describe("following the end", () => {
  const view = { scrollHeight: 3000, clientHeight: 800 };
  const fits = { scrollHeight: 800, clientHeight: 800 };

  it("picks up only on downward movement near the end, even after passive layout shrinkage", () => {
    expect(followsAgain({ gap: 0, delta: 0 })).toBe(false);
    expect(followsAgain({ gap: 8, delta: -20 })).toBe(false);
    expect(followsAgain({ gap: 1, delta: 1 })).toBe(true);
    expect(followsAgain({ gap: 9, delta: -20 })).toBe(false);
    expect(followsAgain({ gap: 99, delta: 5 })).toBe(true);
    expect(followsAgain({ gap: 99, delta: 0 })).toBe(false);
    expect(followsAgain({ gap: 100, delta: 50 })).toBe(false);
  });

  it("the wheel going up leaves it; going down or sideways does not", () => {
    expect(leavesOnWheel({ deltaX: 0, deltaY: -1, ...view })).toBe(true);
    expect(leavesOnWheel({ deltaX: 0, deltaY: 40, ...view })).toBe(false);
    expect(leavesOnWheel({ deltaX: -30, deltaY: -10, ...view })).toBe(false);
    expect(leavesOnWheel({ deltaX: 0, deltaY: -40, ...fits })).toBe(false);
  });

  it("a finger pulling down more than 8 px leaves it", () => {
    expect(leavesOnTouch({ startY: 100, y: 108, ...view })).toBe(false);
    expect(leavesOnTouch({ startY: 100, y: 109, ...view })).toBe(true);
    expect(leavesOnTouch({ startY: 100, y: 60, ...view })).toBe(false);
  });

  it("PageUp, ↑ and Home leave it; other keys do not", () => {
    for (const key of ["PageUp", "ArrowUp", "Home"]) expect(leavesOnKey({ key, ...view })).toBe(true);
    for (const key of ["PageDown", "ArrowDown", "End", " ", "a"]) expect(leavesOnKey({ key, ...view })).toBe(false);
    expect(leavesOnKey({ key: "PageUp", ...fits })).toBe(false);
  });

  it("dragging the scroll bar up leaves it", () => {
    expect(isScrollbarPress({ targetIsView: true })).toBe(true);
    expect(isScrollbarPress({ targetIsView: false })).toBe(false);
    expect(leavesOnScrollbarDrag({ dragging: true, delta: -3 })).toBe(true);
    expect(leavesOnScrollbarDrag({ dragging: true, delta: -2 })).toBe(false);
    expect(leavesOnScrollbarDrag({ dragging: false, delta: -300 })).toBe(false);
  });

  it("the pill says 有新消息 when something came in, else 跳到底部", () => {
    expect(jumpLabel(true)).toBe("有新消息");
    expect(jumpLabel(false)).toBe("跳到底部");
  });
});
