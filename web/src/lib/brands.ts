// Known brand marks that exist as files (ui/BrandMark.tsx); sources without one draw a generic icon.

export type BrandId = "github" | "telegram" | "lark";

const BRANDS = new Map<string, BrandId>([
  ["github", "github"],
  ["lark", "lark"],
  ["larkcli", "lark"],
  ["telegram", "telegram"],
]);

/** Which brand mark a connector or messaging source has of its own; undefined draws the generic icon. */
export function connectorBrand(id: string): BrandId | undefined {
  return BRANDS.get(id);
}
