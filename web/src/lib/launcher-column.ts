// The on-demand launcher column reuses the existing setup and family projection (#10249).
import { configSpeed, panelSections, sameSetup, type SectionsInput, type PanelSection, type PanelRow } from "./model-panel";

/** Launcher-first projection. Preserve row setup and family rules without promoting models out of their launcher. */
export function launcherSections(
  input: Omit<SectionsInput, "view">,
): PanelSection[] {
  return input.providers.map((provider) => {
    const section = panelSections({
      ...input,
      view: { kind: "provider", provider: provider.id },
      query: "",
    }).find((s) => s.kind === "provider");
    return (
      section ?? {
        key: `provider:${provider.id}`,
        kind: "provider",
        provider,
        rows: [],
      }
    );
  });
}

/** At most three distinct saved setups, favorites first, then recent. The original rows retain their setup controls. */
export function quickPicks(input: Omit<SectionsInput, "view">): PanelRow[] {
  const saved = ["favorites", "recent"].flatMap((kind) =>
    panelSections({
      ...input,
      query: "",
      view: { kind: kind as "favorites" | "recent" },
    }).flatMap((s) => s.rows),
  );
  const nativeDefault = (row: PanelRow) => row.model.providerDefault || row.model.id === "default";
  const resolved = (row: PanelRow) => (row.model.resolved || row.model.id).toLowerCase();
  const rows: PanelRow[] = [];
  for (const row of saved) {
    const index = rows.findIndex((before) => sameSetup(before.setup, row.setup) ||
      (before.provider.id === row.provider.id && resolved(before) === resolved(row) &&
        (configSpeed(before.setup) ?? "standard") === (configSpeed(row.setup) ?? "standard") &&
        (nativeDefault(before) || nativeDefault(row))));
    if (index < 0) rows.push(row);
    else if (rows[index].kind === row.kind && nativeDefault(rows[index]) && !nativeDefault(row)) rows[index] = row;
  }
  return rows.slice(0, 3);
}

/** Search is one flat model list in provider order, with no family headings or recommended duplicates. */
export function launcherSearch(input: Omit<SectionsInput, "view">): PanelRow[] {
  return panelSections({
    ...input,
    promote: false,
    view: { kind: "all" },
    favorites: [],
  }).flatMap((s) => s.rows);
}
