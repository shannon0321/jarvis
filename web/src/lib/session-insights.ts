// Step-level token, duration, and latency helpers for transcript steps.
import { t } from "../i18n";
import { bareModel } from "./model-change";
import type { Item, TokenUsage } from "./types";

interface StepTokenUsage {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  total: number;
  hasCache: boolean;
}

export interface StepTelemetrySummary {
  tokens: StepTokenUsage | null;
  durationMs: number | null;
  ttftMs: number | null;
}

const positive = (v: unknown): number => (typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0);

/**
 * Aggregates cumulative token and cache usage across items.
 * Deduplicates subagent reports (entries with a non-empty `id`) by `(id, model, fast)` using the max per field,
 * matching `lib/turn-cost.ts`, and returns null when no token usage exists.
 */
function aggregateStepTokens(items: readonly Item[]): StepTokenUsage | null {
  if (!items.length) return null;

  const reports = new Map<string, { input: number; output: number; cacheRead: number; cacheWrite: number }>();
  let input = 0;
  let output = 0;
  let cacheRead = 0;
  let cacheWrite = 0;

  const ingest = (u: TokenUsage, fallbackModel: string) => {
    const inp = positive(u.in);
    const out = positive(u.out);
    const read = positive(u.cache_read);
    const write = positive(u.cache_write);
    if (inp + out + read + write === 0) return;

    if (u.id) {
      const model = u.model ? bareModel(u.model) : "";
      const fast = Boolean(u.fast);
      const reportKey = `${u.id}\n${model}\n${fast ? 1 : 0}`;
      const prev = reports.get(reportKey);
      if (prev) {
        prev.input = Math.max(prev.input, inp);
        prev.output = Math.max(prev.output, out);
        prev.cacheRead = Math.max(prev.cacheRead, read);
        prev.cacheWrite = Math.max(prev.cacheWrite, write);
      } else {
        reports.set(reportKey, { input: inp, output: out, cacheRead: read, cacheWrite: write });
      }
      return;
    }

    void fallbackModel;
    input += inp;
    output += out;
    cacheRead += read;
    cacheWrite += write;
  };

  for (const item of items) {
    const fallbackModel = item.model ? bareModel(item.model) : "";
    if (item.usage?.length) {
      for (const u of item.usage) ingest(u, fallbackModel);
    }
    if (item.fold?.usage?.length) {
      for (const u of item.fold.usage) ingest(u, fallbackModel);
    }
  }

  for (const r of reports.values()) {
    input += r.input;
    output += r.output;
    cacheRead += r.cacheRead;
    cacheWrite += r.cacheWrite;
  }

  const total = input + output + cacheRead + cacheWrite;
  if (total <= 0) return null;

  return {
    input,
    output,
    cacheRead,
    cacheWrite,
    total,
    hasCache: cacheRead > 0 || cacheWrite > 0,
  };
}

/** Formats a non-negative latency in ms: "<1000 ms" as "{ms} ms", >= 1000 ms as seconds ("1.45 s", "12.3 s"). */
export function formatLatencyMs(ms: number): string {
  const clamped = Math.max(0, Number.isFinite(ms) ? ms : 0);
  const roundedMs = Math.round(clamped);
  if (roundedMs < 1000) return t("chat-sessioninsights.ttft_ms", { ms: roundedMs });
  const sec = clamped / 1000;
  const formatted = sec < 10 ? sec.toFixed(2).replace(/\.?0+$/, "") : sec.toFixed(1).replace(/\.0$/, "");
  return t("chat-sessioninsights.ttft_s", { s: formatted });
}

/** Summarizes L3 per-step token consumption, elapsed duration, and TTFT from step items. */
export function summarizeStepTelemetry(
  items: readonly (Item | undefined)[],
  durationMs?: number | null,
): StepTelemetrySummary | null {
  const present = items.filter((it): it is Item => Boolean(it));
  const tokens = present.length ? aggregateStepTokens(present) : null;
  const validDuration = typeof durationMs === "number" && Number.isFinite(durationMs) && durationMs > 0 ? durationMs : null;
  let ttftMs: number | null = null;
  for (const it of present) {
    if (typeof it.ttft_ms === "number" && Number.isFinite(it.ttft_ms) && it.ttft_ms >= 0) {
      ttftMs = it.ttft_ms;
      break;
    }
  }
  if (tokens === null && validDuration === null && ttftMs === null) return null;
  return { tokens, durationMs: validDuration, ttftMs };
}
