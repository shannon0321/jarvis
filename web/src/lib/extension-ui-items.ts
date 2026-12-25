// Snapshot component readers. The set contains only components this client renders.
import { array, finite, readAvatar, readBadge, readButton, readChoice, readList, text } from "./extension-ui-fields";
import { readGraph } from "./extension-ui-graph";
import type { ChartPoint, ChartSeries, UIItem, UIStat } from "./extension-ui-model";
import { isObject, readAction } from "./extension-ui-read";
import { readReviewItem } from "./extension-ui-review";
import { imageLoadable } from "./extension-ui-v6";
import { readControl, readImageSource, readRowActions, readSpark, readTiles } from "./extension-ui-v6-decode";

export const KNOWN_ITEMS: readonly string[] = [
  "text", "metric", "progress", "row", "button", "link", "field", "divider", "chart", "stat_grid", "segmented",
  "markdown", "table", "empty", "loading", // UI version 3
  "header", "breadcrumb", "file_tree", "code", "diff", "comment_thread", "composer", // UI version 4
  "image", "grid", "carousel", // UI version 6
  "graph", // UI version 10
];

function readPoint(raw: unknown): ChartPoint | undefined {
  if (!isObject(raw)) return undefined;
  const value = finite(raw.value);
  if (value === undefined) return undefined;
  const point: ChartPoint = { label: text(raw.label) ?? "", value };
  if (typeof raw.display === "string") point.display = raw.display;
  for (const field of ["open", "high", "low", "close", "volume"] as const) {
    const number = finite(raw[field]);
    if (number !== undefined) point[field] = number;
  }
  return point;
}

function readSeries(raw: unknown): ChartSeries | undefined {
  if (!isObject(raw)) return undefined;
  const points = readList(raw.points, readPoint);
  if (!points?.length) return undefined;
  const series: ChartSeries = { points };
  for (const field of ["name", "tone", "color"] as const) {
    const value = text(raw[field]);
    if (value !== undefined) series[field] = value;
  }
  return series;
}

function readStat(raw: unknown): UIStat | undefined {
  if (!isObject(raw)) return undefined;
  const stat: UIStat = { label: text(raw.label) ?? "", value: text(raw.value) ?? "" };
  if (typeof raw.detail === "string") stat.detail = raw.detail;
  if (typeof raw.tone === "string") stat.tone = raw.tone;
  if ("spark" in raw) stat.spark = readSpark(raw.spark);
  return stat;
}

function readColumn(raw: unknown) {
  if (!isObject(raw) || typeof raw.title !== "string") return undefined;
  return { title: raw.title, ...(typeof raw.align === "string" ? { align: raw.align } : {}) };
}

function readScalars(out: UIItem, raw: Record<string, unknown>) {
  for (const field of Object.keys(raw)) {
    const value = raw[field];
    switch (field) {
      case "text": case "style": case "label": case "value": case "detail": case "tone": case "title": case "subtitle":
      case "role": case "url": case "name": case "kind": case "placeholder": case "unit": case "key": case "icon":
      case "caption": case "selected": case "path": case "language": case "old_path": case "status": case "revision":
      case "alt": case "fit": case "aspect": case "width": case "icon_color": case "center": case "rising": case "earliest":
      case "latest":
        if (typeof value === "string") out[field] = value;
        break;
      case "ratio": case "start_line": case "additions": case "deletions": case "similarity": case "max_columns":
        if (typeof value === "number" && Number.isFinite(value)) out[field] = value;
        break;
      case "stacked": case "truncated": case "binary": case "collapsed": case "resolved": case "viewed": case "generated":
      case "suggestions": case "no_zoom":
        if (typeof value === "boolean") out[field] = value;
        break;
    }
  }
}

/** Unknown components are skipped while the surrounding view remains usable. */
export function readItem(raw: unknown, html = false): UIItem | undefined {
  if (!isObject(raw) || typeof raw.type !== "string") return undefined;
  if (!KNOWN_ITEMS.includes(raw.type) && !(html && raw.type === "html")) return undefined;
  const out: UIItem = { type: raw.type };
  readScalars(out, raw);
  if (out.type === "empty") {
    if (!out.title) return undefined;
    const button = readButton(raw.button ?? raw.action);
    if (button) out.button = { title: button.title, action: button.action };
    return out;
  }
  if ("action" in raw) out.action = readAction(raw.action);
  const badge = readBadge(raw.badge);
  if (badge) {
    const color = isObject(raw.badge) ? text(raw.badge.color) : undefined;
    out.badge = { ...badge, ...(color !== undefined ? { color } : {}) };
  }
  const avatar = readAvatar(raw.avatar);
  if (avatar) out.avatar = avatar;
  if (isObject(raw.thumbnail)) {
    const image = readImageSource(raw.thumbnail);
    out.thumbnail = { ...image, ...(typeof raw.thumbnail.aspect === "string" ? { aspect: raw.thumbnail.aspect } : {}) };
  }
  if (array(raw.choices)) out.choices = raw.choices.map(readChoice).filter((choice) => choice !== undefined);
  switch (out.type) {
    case "chart":
      out.series = readList(raw.series, readSeries);
      if (!out.series?.length) return undefined;
      break;
    case "stat_grid":
      out.stats = readList(raw.stats, readStat);
      if (!out.stats?.length) return undefined;
      break;
    case "segmented":
      if (!out.name || !isObject(raw.action) || !array(raw.choices) || !raw.choices.length) return undefined;
      break;
    case "table":
      out.columns = readList(raw.columns, readColumn);
      out.rows = readList(raw.rows, (row) => array(row) ? row : undefined);
      if (!out.columns?.length || !out.rows) return undefined;
      break;
    case "markdown":
      if (out.text === undefined) return undefined;
      break;
    case "image":
      out.src = readImageSource(raw.src);
      if (!out.alt || !imageLoadable(out.src)) return undefined;
      break;
    case "grid":
    case "carousel":
      out.tiles = readTiles(raw.tiles, out.type === "carousel" ? 20 : 60);
      if (!out.tiles?.length) return undefined;
      break;
    case "graph": {
      const graph = readGraph(raw);
      if (!graph) return undefined;
      delete out.selected;
      Object.assign(out, graph);
      break;
    }
    case "html":
      if (typeof raw.html === "string") out.html = raw.html;
      if (typeof raw.height === "number") out.height = raw.height;
      break;
  }
  if (!readReviewItem(out, raw)) return undefined;
  const control = readControl(raw.control);
  if (control) out.control = control;
  const actions = readRowActions(raw.actions);
  if (actions) out.actions = actions;
  const spark = readSpark(raw.spark);
  if (spark) out.spark = spark;
  return out;
}
