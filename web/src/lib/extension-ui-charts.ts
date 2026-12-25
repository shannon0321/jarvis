import { colorOf, hue, areaBands } from "./extension-ui-v6";
import { toneOf } from "./extension-ui-appearance";
import type { ChartPoint, ChartSeries, UIItem, UITone } from "./extension-ui-model";

/** A number written short: 950, 1.2K, 3.4M, 2B; small ones with at most two decimals. */
export function compactNumber(v: number): string {
  if (!Number.isFinite(v)) return "—";
  const a = Math.abs(v);
  const sign = v < 0 ? "-" : "";
  const short = (x: number) => {
    const d = x >= 100 ? 0 : x >= 10 ? 1 : 2;
    return String(Number(x.toFixed(d)));
  };
  // a value that rounds up into the next unit is written in it (999,950 → 1M, not 1000K)
  for (const [n, u] of [[1e12, "T"], [1e9, "B"], [1e6, "M"], [1e3, "K"]] as const) {
    if (a >= n * 0.9995) return sign + short(a / n) + u;
  }
  return sign + short(a);
}

/** A point's value as the chart writes it: the extension's display, else a short number with the unit. */
export const pointText = (p: ChartPoint, unit?: string) => p.display || `${compactNumber(p.value)}${unit ? ` ${unit}` : ""}`;

/** A linear scale from a domain to a range. */
export const linear = (d0: number, d1: number, r0: number, r1: number) => (v: number) => (d1 === d0 ? (r0 + r1) / 2 : r0 + ((v - d0) / (d1 - d0)) * (r1 - r0));

/**
 * Round ticks around the values, zero always in (bars grow from it): the axis's bottom, top and its ticks. `zero`
 * false (UI version 6: a candlestick's prices): only around the values.
 */
export function niceTicks(min: number, max: number, count = 4, zero = true): { lo: number; hi: number; ticks: number[] } {
  let lo = zero ? Math.min(0, min) : min;
  let hi = zero ? Math.max(0, max) : max;
  if (!Number.isFinite(lo) || !Number.isFinite(hi)) return { lo: 0, hi: 1, ticks: [0, 1] };
  if (hi === lo) hi = lo + 1;
  const raw = (hi - lo) / Math.max(1, count);
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = ([1, 2, 2.5, 5, 10].find((m) => m * mag >= raw - 1e-12) ?? 10) * mag;
  lo = Math.floor(lo / step + 1e-9) * step;
  hi = Math.ceil(hi / step - 1e-9) * step;
  const ticks: number[] = [];
  for (let v = lo; v <= hi + step / 2; v += step) ticks.push(Number(v.toPrecision(12)));
  return { lo, hi, ticks };
}

/** Each label's span of the bar (or point) at a label; stacked: positives on positives, negatives under negatives. */
export interface BarSpan {
  series: number;
  from: number;
  to: number;
  /** The outermost of its stack (or any grouped bar): its free end is rounded. */
  end: boolean;
}

export function barSpans(series: ChartSeries[], stacked: boolean): BarSpan[][] {
  const n = series[0]?.points.length ?? 0;
  const out: BarSpan[][] = [];
  for (let i = 0; i < n; i++) {
    const col: BarSpan[] = [];
    let up = 0;
    let down = 0;
    series.forEach((s, k) => {
      const v = s.points[i]?.value ?? 0;
      if (!stacked) col.push({ series: k, from: 0, to: v, end: true });
      else if (v >= 0) col.push({ series: k, from: up, to: (up += v), end: false });
      else col.push({ series: k, from: down, to: (down += v), end: false });
    });
    if (stacked) {
      // the last non-empty span on each side carries the rounded end
      const top = col.filter((b) => b.to > b.from).pop();
      const bottom = col.filter((b) => b.to < b.from).pop();
      if (top) top.end = true;
      if (bottom) bottom.end = true;
    }
    out.push(col);
  }
  return out;
}

/** The lowest and highest a chart reaches (stacked: the sums). */
export function chartExtent(series: ChartSeries[], kind: string, stacked: boolean): [number, number] {
  const vals =
    kind === "bar" && stacked
      ? barSpans(series, true).flatMap((c) => c.map((b) => b.to))
      : kind === "area" && stacked
        ? areaBands(series, true).flatMap((s) => s.map((b) => b.to))
        : series.flatMap((s) => s.points.map((p) => p.value));
  return vals.length ? [Math.min(...vals), Math.max(...vals)] : [0, 1];
}

/** About how wide a label is drawn, in px: CJK one em, the rest about 0.6 em. */
export function labelWidth(text: string, px: number): number {
  let w = 0;
  for (const ch of text) w += /[\u2e80-\u9fff\uac00-\ud7af\uff00-\uffef]/.test(ch) ? px : px * 0.6;
  return w;
}

/**
 * The labels to write under a chart so none overlap: every k-th (the smallest k that fits), the last one too when it
 * fits (else it takes the place of the one before). `xs` are their centers; the first and last are drawn flush with the
 * edges of [0, width].
 */
export function thinLabels(labels: string[], xs: number[], width: number, px = 10.5, gap = 8): number[] {
  const n = labels.length;
  if (!n) return [];
  const span = (i: number): [number, number] => {
    const w = labelWidth(labels[i], px);
    const a = Math.min(Math.max(0, xs[i] - w / 2), Math.max(0, width - w));
    return [a, a + w];
  };
  const fits = (list: number[]) => list.every((i, j) => j === 0 || span(list[j - 1])[1] + gap <= span(i)[0]);
  for (let k = 1; k <= n; k++) {
    const list: number[] = [];
    for (let i = 0; i < n; i += k) list.push(i);
    if (!fits(list)) continue;
    if (list[list.length - 1] !== n - 1) {
      const withLast = [...list, n - 1];
      if (fits(withLast)) return withLast;
      const swapped = [...list.slice(0, -1), n - 1];
      if (fits(swapped)) return swapped;
    }
    return list;
  }
  return [n - 1];
}

/** A compact chart writes only the first and the last label, when both fit; else the last. */
export function edgeLabels(labels: string[], width: number, px = 10.5, gap = 8): number[] {
  const n = labels.length;
  if (n <= 1) return n ? [0] : [];
  return labelWidth(labels[0], px) + labelWidth(labels[n - 1], px) + gap <= width ? [0, n - 1] : [n - 1];
}

const TONE_COLOR: Record<UITone, string> = { neutral: "var(--ink-3)", positive: "var(--green)", caution: "var(--orange)", danger: "var(--red)" };

/**
 * The colors of a chart's series: a tone is its role color (an unknown one neutral); the rest take the web's series
 * colors in order (the first the main one), counted among the series without a tone.
 */
export function seriesColors(series: ChartSeries[]): string[] {
  let slot = 0;
  // UI version 6: a named color is the web's token of it (an unknown one takes the next of the palette)
  return series.map((s) => (colorOf(s.color) ? hue(s.color) : s.tone ? TONE_COLOR[toneOf(s.tone)] : `var(--series-${(slot++ % 4) + 1})`));
}

/**
 * The colors of a donut's or a pie's slices: the series' named color for the first, then the palette (the series colors
 * and then the named hues, so eight slices never repeat).
 */
export function sliceColors(n: number): string[] {
  const more = ["teal", "amber", "indigo", "orange"];
  return Array.from({ length: n }, (_, i) => (i < 4 ? `var(--series-${i + 1})` : `var(--hue-${more[(i - 4) % more.length]})`));
}

/** One segment of a single category's horizontal share bar: its series index, value and share of the total (0…1). */
export interface SharePart {
  series: number;
  value: number;
  ratio: number;
}

/**
 * Whether a stacked bar chart is one category's shares — every series holds exactly one point, all values finite and
 * non-negative and the total positive. A persona-card stacked_bar is always this shape (a single day's parts), so it
 * reads as a horizontal segmented bar rather than a lone column; a chart with two or more categories stays columns for
 * the comparison. The same rule on every app (docs/extensions/extensions.md "New items" chart; issue #5386).
 */
export function stackedShare(item: Pick<UIItem, "kind" | "stacked" | "series">): SharePart[] | null {
  const series = item.series ?? [];
  if (item.kind !== "bar" || !item.stacked || series.length === 0) return null;
  if (series.some((s) => s.points.length !== 1)) return null;
  const values = series.map((s) => s.points[0].value);
  if (values.some((v) => !Number.isFinite(v) || v < 0)) return null;
  const total = values.reduce((a, b) => a + b, 0);
  if (total <= 0) return null;
  const scale = Number.isFinite(total) ? 1 : Math.max(...values);
  const scaledTotal = values.reduce((a, b) => a + b / scale, 0);
  return values.map((value, i) => ({ series: i, value, ratio: value / scale / scaledTotal }));
}
