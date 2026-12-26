// A removed line has a colour of its own under it, in light and dark, as an added one has: not the page's.
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { DiffLines } from "./DiffLines";
import { GutterNumber } from "./LineComment";

// the number stands flush with the edge that scrolls it and under the next row's sticky gutter
it("rings a line number inward, above the rows around it", () => {
  const pick = { range: null, sweeping: null, down: () => {}, enter: () => {}, clear: () => {} };
  expect(renderToStaticMarkup(<GutterNumber n={3} pick={pick} enabled />)).toContain("focus-ring-inset focus-visible:z-10");
});

it("draws removed lines on the red wash and added ones on the green", () => {
  const html = renderToStaticMarkup(<DiffLines diff={"@@ -1 +1 @@\n-before\n+after\n"} />);
  const row = (text: string) => html.slice(0, html.indexOf(`>${text}<`)).split("group/row").at(-1)!.split('"')[0];
  expect(row("before")).toContain("bg-danger-wash");
  expect(row("after")).toContain("bg-green-tint");
});
