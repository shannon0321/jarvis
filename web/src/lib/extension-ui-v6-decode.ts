// Decode version 6 fields at the extension view boundary.
import { array, finite, readBadge, text } from "./extension-ui-fields";
import { isObject, readAction } from "./extension-ui-read";
import type { UIImageSource, UIRowAction, UIRowControl, UISpark, UITile } from "./extension-ui-v6";

/** A control the web can draw (a known kind, a name and an action); undefined otherwise. */
export function readControl(raw: unknown): UIRowControl | undefined {
  if (!isObject(raw) || typeof raw.name !== "string" || !raw.name) return undefined;
  if (raw.kind !== "switch" && raw.kind !== "slider" && raw.kind !== "stepper") return undefined;
  const action = readAction(raw.action);
  if (!action) return undefined;
  const c: UIRowControl = { kind: raw.kind, name: raw.name, action };
  if (typeof raw.on === "boolean") c.on = raw.on;
  for (const k of ["value", "min", "max", "step"] as const) {
    const value = finite(raw[k]);
    if (value !== undefined) c[k] = value;
  }
  if (typeof raw.unit === "string" && raw.unit) c.unit = raw.unit;
  if (typeof raw.display === "string" && raw.display) c.display = raw.display;
  if (raw.disabled === true) c.disabled = true;
  if (c.kind === "slider" && !(typeof c.min === "number" && typeof c.max === "number" && c.min < c.max)) return undefined;
  return c;
}

/** A row's (or a tile's) extra actions: those with a title and an action, four at most. */
export function readRowActions(raw: unknown): UIRowAction[] | undefined {
  if (!array(raw)) return undefined;
  const out = raw.flatMap((a) => {
    if (!isObject(a) || typeof a.title !== "string" || !a.title) return [];
    const action = readAction(a.action);
    if (!action) return [];
    return [{ title: a.title, action, ...(typeof a.icon === "string" ? { icon: a.icon } : {}), ...(a.role === "destructive" ? { role: "destructive" } : {}), ...(a.swipe === true ? { swipe: true } : {}) }];
  });
  // a destructive one last, as every app orders them
  out.sort((a, b) => Number(a.role === "destructive") - Number(b.role === "destructive"));
  return out.length ? out.slice(0, 4) : undefined;
}

/** A spark with at least two finite values; undefined otherwise. */
export function readSpark(raw: unknown): UISpark | undefined {
  if (!isObject(raw) || !array(raw.values)) return undefined;
  const values = raw.values.filter((v): v is number => typeof v === "number" && Number.isFinite(v)).slice(0, 60);
  if (values.length < 2) return undefined;
  return { values, ...(typeof raw.color === "string" ? { color: raw.color } : {}), ...(typeof raw.tone === "string" ? { tone: raw.tone } : {}), ...(raw.fill === true ? { fill: true } : {}) };
}

export function readImageSource(raw: unknown): UIImageSource | undefined {
  if (!isObject(raw)) return undefined;
  const out: UIImageSource = {};
  for (const field of ["url", "ref", "path"] as const) {
    const value = text(raw[field]);
    if (value !== undefined) out[field] = value;
  }
  for (const field of ["width", "height"] as const) {
    const value = finite(raw[field]);
    if (value !== undefined) out[field] = value;
  }
  return out;
}

function readTile(raw: unknown): UITile | undefined {
  if (!isObject(raw) || typeof raw.title !== "string" || !raw.title) return undefined;
  const tile: UITile = { title: raw.title };
  for (const field of ["key", "subtitle", "value", "icon", "color"] as const) {
    const value = text(raw[field]);
    if (value !== undefined) tile[field] = value;
  }
  if (typeof raw.active === "boolean") tile.active = raw.active;
  const image = readImageSource(raw.image);
  if (image) tile.image = image;
  const badge = readBadge(raw.badge);
  if (badge && isObject(raw.badge)) tile.badge = { ...badge, ...(typeof raw.badge.color === "string" ? { color: raw.badge.color } : {}) };
  const action = readAction(raw.action);
  if (action) tile.action = action;
  const control = readControl(raw.control);
  if (control?.kind === "switch") tile.control = control;
  const actions = readRowActions(raw.actions);
  if (actions) tile.actions = actions;
  const spark = readSpark(raw.spark);
  if (spark) tile.spark = spark;
  // UI version 9 adds a gauge. The drawing clamps ratio and chooses the unit and color.
  if (isObject(raw.gauge)) {
    const ratio = finite(raw.gauge.ratio);
    if (ratio !== undefined) {
      tile.gauge = {
        ratio,
        ...("unit" in raw.gauge ? { unit: raw.gauge.unit } : {}),
        ...(typeof raw.gauge.color === "string" ? { color: raw.gauge.color } : {}),
      };
    }
  }
  return tile;
}

export function readTiles(raw: unknown, limit: number): UITile[] | undefined {
  if (!array(raw)) return undefined;
  const tiles: UITile[] = [];
  for (const entry of raw) {
    const tile = readTile(entry);
    if (tile) tiles.push(tile);
    if (tiles.length === limit) break;
  }
  return tiles;
}
