import { describe, expect, it } from "vitest";
import { compose, paths, strip, wholePixels } from "./drawing";

describe("drawings in whole pixels", () => {
  it("lays parts over each other: a dot lets through, an underscore clears, what stands over the edge is cut off", () => {
    expect(compose(4, [0, 0, ["aaaa", "aaaa"]], [1, 1, ["b.b", ".c_"]], [3, 3, ["dd", "dd"]], [-1, 0, ["xe"]], [2, 0, ["_"]])).toEqual(["ea.a", "abab", "..c.", "...d"]);
  });

  it("draws every pixel of a colour once, in one path of runs", () => {
    const drawing = ["aab", ".ab", "b.."];
    expect(paths(drawing)).toEqual([["a", "M0 0h2v1H0zM1 1h1v1H1z"], ["b", "M2 0h1v1H2zM2 1h1v1H2zM0 2h1v1H0z"]]);
    expect(strip([["a", "b"], ["c", "d"]])).toEqual(["a.c", "b.d"]);
  });

  it("covers a whole number of the screen's pixels with each of the drawing's, whatever the screen", () => {
    // 32 px for 16: two at one to one, four on a dense screen; between two sizes the smaller, so nothing is cut off
    expect([1, 1.25, 1.5, 2, 3].map((ratio) => wholePixels(32, 16, ratio))).toEqual([2, 2, 3, 4, 6]);
    expect([24, 28, 48, 96].map((room) => wholePixels(room, 24, 2))).toEqual([2, 2, 4, 8]);
    expect(wholePixels(48, 24, 1.1)).toBe(2);
    // 1.1 and the like are no exact numbers: 24 of them for 2.2 pixels each must not fall to one
    expect(wholePixels(24, 24, 0.99999999)).toBe(1);
    expect(wholePixels(10, 24, 1)).toBe(1);
  });
});
