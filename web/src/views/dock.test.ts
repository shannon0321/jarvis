import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, it } from "vitest";

it("looks for the title row under its header: a bare `:has()` has the whole page restyled at every fold", () => {
  const rules = readFileSync(join(__dirname, "dock.css"), "utf8").split("\n").filter((line) => line.includes("data-chat-title-row"));
  expect(rules).toHaveLength(3);
  // a `:has()` with no tag, class or attribute of its own leaves the browser nothing to go by but everything
  expect(rules.filter((line) => !line.includes("main header:has(> [data-chat-title-row])"))).toEqual([]);
});
