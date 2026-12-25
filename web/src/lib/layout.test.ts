import { expect, it } from "vitest";
import { getLayout, toggleMaximized } from "./layout";

it("shows only the middle for this page alone, and the columns again", () => {
  expect(getLayout().maximized).toBe(false);
  toggleMaximized();
  expect(getLayout().maximized).toBe(true);
  toggleMaximized();
  expect(getLayout().maximized).toBe(false);
});
