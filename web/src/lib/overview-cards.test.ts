// The extensions' cards as the user arranged them (#9745, lib/overview-cards.ts): the hub's cards in the user's order,
// the ones the arrangement does not name after it, entries for cards that are not there passed over.
import { describe, expect, it } from "vitest";
import { arrangeOverview, halvesPaired, readOverview } from "./overview-cards";

const card = (extension: string, id: string) => ({ extension, id, title: id });
// the hub's order: by extension, then the manifest's
const HUB = [card("example-gateway", "today"), card("example-quota", "left"), card("example-today", "needs"), card("example-today", "agenda")];
const keys = (list: { key: string }[]) => list.map((c) => c.key);
describe("arrangeOverview", () => {
  it("without an arrangement: the hub's cards in its order, shown, half a row", () => {
    const out = arrangeOverview(HUB, []);
    expect(keys(out)).toEqual(["example-gateway/today", "example-quota/left", "example-today/needs", "example-today/agenda"]);
    expect(out.every((c) => !c.hidden && c.span === "half")).toBe(true);
    expect(out[0].card).toBe(HUB[0]);
  });

  it("the named cards in their place, hidden and wide as chosen; the others after them in the hub's order", () => {
    const out = arrangeOverview(HUB, [
      { extension: "example-today", id: "agenda", span: "full" },
      { extension: "example-quota", id: "left", hidden: true },
    ]);
    expect(keys(out)).toEqual(["example-today/agenda", "example-quota/left", "example-gateway/today", "example-today/needs"]);
    expect(out.map((c) => [c.hidden, c.span])).toEqual([[false, "full"], [true, "half"], [false, "half"], [false, "half"]]);
  });

  it("passes over a card that is not there now, and a card named twice", () => {
    const out = arrangeOverview(HUB, [
      { extension: "example-removed", id: "card", span: "full" },
      { extension: "example-today", id: "needs", hidden: true },
      { extension: "example-today", id: "needs", span: "full" },
    ]);
    expect(keys(out)).toEqual(["example-today/needs", "example-gateway/today", "example-quota/left", "example-today/agenda"]);
    expect(out[0]).toMatchObject({ hidden: true, span: "half" });
  });
});

describe("readOverview", () => {
  it("keeps the entries that name a card; anything else is none", () => {
    expect(readOverview(null)).toEqual([]);
    expect(readOverview({ extension: "a", id: "b" })).toEqual([]);
    expect(readOverview([{ extension: "example-quota", id: "left", hidden: true, span: "full" }, { extension: "example-gateway" }, "example-today/needs", null, 1])).toEqual([
      { extension: "example-quota", id: "left", hidden: true, span: "full" },
    ]);
  });

  it("an entry of another shape draws as the default", () => {
    const out = arrangeOverview(HUB, readOverview([{ extension: "example-gateway", id: "today", hidden: "yes", span: "wide" }]));
    expect(out[0]).toMatchObject({ key: "example-gateway/today", hidden: false, span: "half" });
  });
});

describe("a stored arrangement that names sections", () => {
  it("passes the sections over and honours the cards' order, hidden mark and span", () => {
    const out = arrangeOverview(HUB, readOverview([
      { section: "in_progress" },
      { extension: "example-today", id: "agenda", span: "full" },
      { section: "working", hidden: true },
      { extension: "example-quota", id: "left", hidden: true },
    ]));
    expect(keys(out)).toEqual(["example-today/agenda", "example-quota/left", "example-gateway/today", "example-today/needs"]);
    expect(out.slice(0, 2).map((c) => [c.hidden, c.span])).toEqual([[false, "full"], [true, "half"]]);
  });
});

describe("halvesPaired", () => {
  it("pairs half-row cards only when two or more of them are drawn (a lone one: web audit item 76)", () => {
    const half = { hidden: false, span: "half" as const };
    expect(halvesPaired([half, half])).toBe(true);
    expect(halvesPaired([half, { hidden: true, span: "half" }])).toBe(false);
    expect(halvesPaired([{ hidden: false, span: "full" }, half])).toBe(false);
    expect(halvesPaired([{ hidden: false, span: "full" }, half, half])).toBe(true);
  });
});
