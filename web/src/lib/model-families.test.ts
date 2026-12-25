import { describe, expect, it } from "vitest";
import { compareVersions, familyBlocks, type FamilyOptions } from "./model-families";
import type { PanelModel, PanelProvider, PanelRow } from "./model-panel";

const provider: PanelProvider = { id: "custom", name: "Custom", engine: "test", models: [] };
const row = (model: PanelModel, p = provider): PanelRow => ({
  key: model.id, kind: "model", provider: p, model, setup: { provider: p.id, model: model.id }, current: false, customized: false,
});
const options: FamilyOptions = { fold: true, keep: (r) => r.current, open: new Set(), scope: "scope" };

describe("catalog presentation", () => {
  it("orders declared series versions and retains the active older version", () => {
    const version = (id: string, major: number) => row({ id, name: id, efforts: [], series: { key: "series", label: "Example", version: [major] } });
    const rows = [version("v1", 1), { ...version("v2", 2), current: true }, version("v3", 3)];
    const [family] = familyBlocks(rows, options)!;
    expect(family.family?.label).toBe("Example");
    expect(family.rows.map((r) => r.key)).toEqual(["v3", "v2"]);
    expect(family.rows[0].latest).toBe(true);
    expect(family.older).toBe(1);
    expect(compareVersions([5], [5, 0])).toBe(0);
  });

  it("keeps catalog order and expands secondary rows without testing the engine", () => {
    const p = { ...provider, catalogOrder: true };
    const rows = ["beta", "alpha", "optional"].map((id) => row({ id, name: id, efforts: [], secondary: id === "optional" }, p));
    const [closed] = familyBlocks(rows, options)!;
    expect(closed.rows.map((r) => r.key)).toEqual(["beta", "alpha"]);
    expect(closed.older).toBe(1);
    const [open] = familyBlocks(rows, { ...options, open: new Set([closed.key]) })!;
    expect(open.rows.map((r) => r.key)).toEqual(["beta", "alpha", "optional"]);
  });

  it("does not infer series from an identifier", () => {
    expect(familyBlocks(["example-1", "example-2"].map((id) => row({ id, name: id, efforts: [] })), options)).toBeUndefined();
  });
});
