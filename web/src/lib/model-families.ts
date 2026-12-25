import type { PanelModel, PanelRow } from "./model-panel";

export type ModelFamily = NonNullable<PanelModel["series"]>;

/** Newer first: [5, 5] before [5] before [4, 8]; a missing minor counts as 0. */
export function compareVersions(a: number[], b: number[]): number {
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    const d = (b[i] ?? 0) - (a[i] ?? 0);
    if (d) return d;
  }
  return 0;
}

/** One stretch of a section's list: a family (a header, its rows, a fold) or rows outside any family (no header). */
export interface PanelBlock {
  /** Unique in the section; a family's is what `open` holds (with the section's key). */
  key: string;
  family?: Pick<ModelFamily, "key" | "label">;
  /** The rows drawn, newest first; a folded family's are its newest version and those the user is using. */
  rows: PanelRow[];
  /** How many older rows the fold holds (folded) or would hold (unfolded); 0: no fold. */
  older: number;
  /** The family is unfolded. */
  open?: boolean;
}

export interface FamilyOptions {
  /** Not searching: older versions fold. A search shows every row that answers it, families kept together. */
  fold: boolean;
  /** Rows that never fold: the one that runs now, a favorite's or a recent setup's model, one customized. */
  keep: (row: PanelRow) => boolean;
  /** Families the user unfolded, by block key. */
  open: ReadonlySet<string>;
  /** A prefix for the block keys (the section's key). */
  scope: string;
  /** A provider's whole list, when `rows` may be a part of it (a search): which version is a family's newest is read
   *  from it, so a search for "opus 4" does not call Opus 4.8 the latest. */
  listed?: (provider: string) => readonly PanelModel[] | null | undefined;
}

/** A provider's own "no model given" entry (Claude Code's `default`, New Agent's Default): first, outside every family. */
const listDefault = (row: PanelRow) => row.model.providerDefault || row.model.id === "default";

/** The catalog can supply its own order, or explicit families and version numbers. */
export function familyBlocks(rows: PanelRow[], o: FamilyOptions): PanelBlock[] | undefined {
  if (rows.some((r) => r.model.secondary && !listDefault(r))) {
    const secondary = (r: PanelRow) => Boolean(r.model.secondary && !listDefault(r));
    const key = `${o.scope}\ncatalog-secondary`;
    const open = o.open.has(key);
    const hidden = rows.filter((r) => secondary(r) && !o.keep(r));
    const shown = !o.fold || open ? rows : rows.filter((r) => !secondary(r) || o.keep(r));
    return [{ key, rows: shown, older: o.fold ? hidden.length : 0, open }];
  }

  const lead: PanelRow[] = [];
  const rest: PanelRow[] = [];
  const typed: PanelRow[] = [];
  const families = new Map<string, { family: ModelFamily; first: number; rows: { row: PanelRow; family: ModelFamily; at: number }[] }>();
  for (const [at, row] of rows.entries()) {
    if (row.kind === "typed" || row.model.custom) {
      typed.push(row);
      continue;
    }
    if (listDefault(row)) {
      lead.push(row);
      continue;
    }
    const family = row.kind === "model" && !row.provider.catalogOrder ? row.model.series : undefined;
    if (!family) {
      rest.push(row);
      continue;
    }
    const key = `${row.provider.id}\n${family.key}`;
    const f = families.get(key) ?? { family, first: at, rows: [] };
    f.rows.push({ row, family, at });
    families.set(key, f);
  }
  if (![...families.values()].some((f) => f.rows.length > 1)) return undefined;

  const ordered = [...families.entries()].sort(([, a], [, b]) => {
    if (a.family.rank !== undefined && b.family.rank !== undefined && a.family.rank !== b.family.rank) return a.family.rank - b.family.rank;
    return a.first - b.first;
  });

  const blocks: PanelBlock[] = [];
  if (lead.length) blocks.push({ key: `${o.scope}\nlead`, rows: lead, older: 0 });
  for (const [key, f] of ordered) {
    const sorted = [...f.rows].sort((a, b) => compareVersions(a.family.version, b.family.version) || a.at - b.at);
    // the family's versions in the provider's whole list (the rows given, when it isn't known)
    const versions = (o.listed?.(sorted[0].row.provider.id) ?? []).map((m) => m.series).filter((x) => x?.key === f.family.key).map((x) => x!.version);
    for (const x of sorted) versions.push(x.family.version);
    versions.sort(compareVersions);
    const newest = versions[0];
    const anyOlder = versions.some((v) => compareVersions(v, newest) !== 0);
    const isNewest = (x: (typeof sorted)[number]) => compareVersions(x.family.version, newest) === 0;
    const older = sorted.filter((x) => !isNewest(x) && !o.keep(x.row)).length;
    const blockKey = `${o.scope}\n${key}`;
    const open = o.open.has(blockKey);
    const shown = !o.fold || open ? sorted : sorted.filter((x) => isNewest(x) || o.keep(x.row));
    const marked = shown.map((x) => (isNewest(x) && anyOlder ? { ...x.row, latest: true } : x.row));
    blocks.push({ key: blockKey, family: { key: f.family.key, label: f.family.label }, rows: marked, older: o.fold ? older : 0, ...(o.fold && open ? { open: true } : {}) });
  }
  if (rest.length || typed.length) blocks.push({ key: `${o.scope}\nrest`, rows: [...rest, ...typed], older: 0 });
  return blocks;
}
