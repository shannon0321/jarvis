// A removed line has a colour of its own under it, in light and dark, as an added one has: not the page's.
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { DiffLines } from "./DiffLines";

it("draws removed lines on the red wash and added ones on the green", () => {
  const html = renderToStaticMarkup(<DiffLines diff={"@@ -1 +1 @@\n-before\n+after\n"} />);
  const row = (text: string) => html.slice(0, html.indexOf(`>${text}<`)).split("group/row").at(-1)!.split('"')[0];
  expect(row("before")).toContain("bg-danger-wash");
  expect(row("after")).toContain("bg-green-tint");
});
