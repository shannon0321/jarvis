import { describe, expect, it } from "vitest";
import * as review from "./session-review";
import { REVIEW_FEATURE } from "./types";

describe("the git/review feature's name", () => {
  it("is the name session-review.ts gives the review pages", () => {
    expect(REVIEW_FEATURE).toBe("git_review");
    expect(review.REVIEW_FEATURE).toBe(REVIEW_FEATURE);
  });
});
