// What the usage popover works out from the accounts (usage-windows.ts reads them): the pace of a window, its countdown,
// the accounts by provider and by device, and the timeline of resets. Pure, and loaded with the popover.
import { formatDate, t as tr } from "../i18n";
import { fullest, topAccounts, usageProvider, windowMinutes, type UsageAccount, type UsageWindow } from "./usage-windows";

/** The pace is not judged in the first part of a window: a few minutes in, any use is "ahead". */
const PACE_QUIET_FRACTION = 0.05;
/** How far (percentage points) the actual use may be from the expected before it is over / under. */
const PACE_TOLERANCE = 5;

export type PaceState = "over" | "under" | "on";
export interface Pace {
  /** Where use would be if it were spread evenly over the window, 0-100. */
  expected: number;
  state: PaceState;
}

/** How use compares with an even spread: expected% = elapsed / length; over when use is more than 5 points above it,
 *  under when more than 5 below. null with no reset time or length, and in the first 5% of the window. */
export function pace(w: UsageWindow, now = Date.now()): Pace | null {
  const total = windowMinutes(w) * 60_000;
  const resets = w.resets_at ? Date.parse(w.resets_at) : NaN;
  if (!(total > 0) || !Number.isFinite(resets)) return null;
  const elapsed = total - (resets - now);
  if (elapsed < 0 || elapsed > total) return null;
  if (elapsed / total < PACE_QUIET_FRACTION) return null;
  const expected = (elapsed / total) * 100;
  const diff = w.used_percent - expected;
  return { expected, state: diff > PACE_TOLERANCE ? "over" : diff < -PACE_TOLERANCE ? "under" : "on" };
}

/** The pace of one of an account's windows, as the popover shows it. An out-of-date reading says nothing about how
 *  fast it is being used now, so a stale account has none (#12411): its numbers and reset stay, faded and dated. */
export function accountPace(a: Pick<UsageAccount, "stale">, w: UsageWindow, now = Date.now()): Pace | null {
  return a.stale ? null : pace(w, now);
}

type Countdown = { kind: "due" | "clock" | "span"; text: string };

/** When a window starts over: the span ("45m", "2d 3h", "5d" with no hours left over; each language's own units, "2 天 3 小时"),
 *  the local clock time when that is today, or "due". null without a time. */
function countdownOf(resetsAt: string | undefined, now: number): Countdown | null {
  const at = resetsAt ? Date.parse(resetsAt) : NaN;
  if (!Number.isFinite(at)) return null;
  const ms = at - now;
  if (ms <= 0) return { kind: "due", text: tr("usage.due") };
  const mins = Math.ceil(ms / 60_000);
  if (mins < 60) return { kind: "span", text: tr("usage.minutes", { m: mins }) };
  if (new Date(at).toDateString() === new Date(now).toDateString()) return { kind: "clock", text: formatDate(at, { timeStyle: "short" }) };
  const hours = Math.floor(mins / 60);
  const d = Math.floor(hours / 24);
  const h = hours % 24;
  return { kind: "span", text: d === 0 ? tr("usage.hours", { h: hours }) : h === 0 ? tr("usage.days", { d }) : tr("usage.days_hours", { d, h }) };
}

/** When a window starts over, as it reads in the popover: "45m" within the hour, the clock time when it is today,
 *  otherwise "2d 3h" (days and hours, "5d" without a zero hour). "" without a time; "Resets soon" when it is due. */
export function countdown(resetsAt: string | undefined, now = Date.now()): string {
  return countdownOf(resetsAt, now)?.text ?? "";
}

/** The countdown as a phrase: "Resets in 55m", "Resets in 2d 3h", but a clock time reads "Resets at 1:05 PM". */
export function resetLabel(resetsAt: string | undefined, now = Date.now()): string {
  const c = countdownOf(resetsAt, now);
  if (!c) return "";
  if (c.kind === "due") return c.text;
  return c.kind === "clock" ? tr("usage.reset_at", { time: c.text }) : tr("usage.reset_in", { countdown: c.text });
}

/** The plan to write beside the name, unless the name already says it ("Codex Pro" and plan "pro"). */
export function planNote(a: UsageAccount): string {
  const plan = (a.plan ?? "").trim();
  return plan && !a.name.toLowerCase().includes(plan.toLowerCase()) ? plan : "";
}

export const windowKey = (w: UsageWindow) => `${w.group ?? ""}:${w.label}:${w.window_minutes}:${w.model ?? ""}:${w.title ?? ""}`;

/** The longest stretch the reset timeline shows: windows resetting later are drawn to its end. */
const TIMELINE_CAP_MS = 7 * 24 * 3600_000;

/** The windows of one account, in the order a card lists them: ungrouped plan/budget windows come first (5h, 7d, others,
 *  per-model), followed by named extension/gateway pool groups in their first-seen group order, sorted within each group. */
export function sortedWindows(a: Pick<UsageAccount, "windows">): UsageWindow[] {
  const groupOrder = new Map<string, number>([["", -1]]);
  for (const w of a.windows) {
    const g = w.group ?? "";
    if (!groupOrder.has(g)) groupOrder.set(g, groupOrder.size);
  }
  const rank = (w: UsageWindow) => {
    const m = windowMinutes(w);
    return (w.model ? 2e6 : 0) + (m === 300 ? 0 : m === 10080 ? 1 : m > 0 ? 2 + m : 1e6);
  };
  return [...a.windows].sort((x, y) => {
    const gx = groupOrder.get(x.group ?? "") ?? -1;
    const gy = groupOrder.get(y.group ?? "") ?? -1;
    if (gx !== gy) return gx - gy;
    return rank(x) - rank(y);
  });
}

/** When an account's plan 7d window resets, in ms; Infinity without one (or without a reset time): those sort last. */
function weeklyResetMs(a: Pick<UsageAccount, "windows">): number {
  const w = a.windows.find((x) => !x.model && windowMinutes(x) === 10080 && x.resets_at);
  const at = w?.resets_at ? Date.parse(w.resets_at) : NaN;
  return Number.isFinite(at) ? at : Infinity;
}

/** A card's accounts: the soonest 7d reset first; accounts without one last, then by name. */
export function sortForCard(accounts: UsageAccount[]): UsageAccount[] {
  return [...accounts].sort((a, b) => {
    const x = weeklyResetMs(a);
    const y = weeklyResetMs(b);
    if (x !== y) return x < y ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
}

export interface ProviderGroup {
  provider: string;
  /** Sorted by `sortForCard`. */
  accounts: UsageAccount[];
  /** The newest `sampled_at` of the group, "" when none reads as a time. */
  sampledAt: string;
}

/** The accounts grouped by provider (account type), groups in the order the hub first listed them. */
export function groupByProvider(accounts: UsageAccount[]): ProviderGroup[] {
  const by = new Map<string, UsageAccount[]>();
  for (const a of accounts) {
    const provider = usageProvider(a.provider);
    by.set(provider, [...(by.get(provider) ?? []), a]);
  }
  return [...by].map(([provider, list]) => {
    const newest = list.reduce((m, a) => Math.max(m, Date.parse(a.sampled_at) || -Infinity), -Infinity);
    return { provider, accounts: sortForCard(list), sampledAt: Number.isFinite(newest) ? new Date(newest).toISOString() : "" };
  });
}

export interface UsageMachineHint {
  id: string;
  name?: string;
  hostname?: string;
  online?: boolean;
}

export type DeviceGroupKind = "machine" | "inferred" | "local" | "global";

export interface DeviceGroup {
  key: string;
  kind: DeviceGroupKind;
  /** Primary display title; empty for "global" so the lazy popover renders its localized label. */
  title: string;
  /** Secondary identifier when distinct from `title` (for example machine ID under a friendly name, or an inferred host tag). */
  subtitle?: string;
  online?: boolean;
  /** Lowercased device identifiers used to suppress redundant per-account source labels. */
  aliases: readonly string[];
  /** Provider blocks on this device, ordered by tightest live usage first. */
  providers: ProviderGroup[];
  accounts: UsageAccount[];
  sampledAt: string;
}

function extractSourceHostTags(sources: readonly string[] | undefined): string[] {
  if (!sources?.length) return [];
  const out: string[] = [];
  for (const src of sources) {
    for (const match of src.matchAll(/\(([^()]+)\)/g)) {
      const tag = match[1]?.trim();
      if (tag && !out.some((x) => x.toLowerCase() === tag.toLowerCase())) out.push(tag);
    }
  }
  return out;
}

function findKnownMachine(raw: string, machines: readonly UsageMachineHint[]): UsageMachineHint | undefined {
  const q = raw.trim().toLowerCase();
  if (!q) return undefined;
  return machines.find(
    (m) =>
      m.id.trim().toLowerCase() === q ||
      Boolean(m.name && m.name.trim().toLowerCase() === q) ||
      Boolean(m.hostname && m.hostname.trim().toLowerCase() === q),
  );
}

export function providerGroupOrder(group: ProviderGroup): number {
  const primary = topAccounts(group.accounts, 1)[0];
  if (primary) return fullest(primary) + (primary.stale ? 0 : 101);
  return group.accounts.some((a) => !a.stale) ? 0.5 : 0;
}

/** Group live accounts into a device-first hierarchy:
 *  1) Every reporting computer matched by id, name or hostname. A shared subscription keeps one account ID.
 *  2) Parenthesized host hints in `a.sources` (such as `"Claude (devbox)"` / `"agy (devbox)"`): merged into the exact
 *     explicit machine that shares the same `(tag)` when present, or into a matching known machine, else an inferred host bucket.
 *  3) `"local"` (`usage.source_local`) when `a.local` is true with no machine name, else `"global"` for cloud/gateway accounts. */
export function groupByDevice(accounts: UsageAccount[], machines: readonly UsageMachineHint[] = []): DeviceGroup[] {
  interface Bucket {
    normKey: string;
    key: string;
    kind: DeviceGroupKind;
    title: string;
    subtitle?: string;
    online?: boolean;
    aliases: Set<string>;
    list: UsageAccount[];
    order: number;
  }

  const buckets = new Map<string, Bucket>();
  const tagToNormKey = new Map<string, string>();
  let seq = 0;

  const ensureMachineBucket = (raw: string): Bucket => {
    const m = findKnownMachine(raw, machines);
    const key = m ? m.id.trim() : raw.trim();
    const normKey = `machine:${key.toLowerCase()}`;
    const existing = buckets.get(normKey);
    if (existing) {
      existing.aliases.add(raw.trim().toLowerCase());
      return existing;
    }
    const title = m?.name?.trim() || key;
    let subtitle: string | undefined;
    if (m) {
      if (m.id.trim().toLowerCase() !== title.toLowerCase()) subtitle = m.id.trim();
      else if (m.hostname && m.hostname.trim().toLowerCase() !== title.toLowerCase()) subtitle = m.hostname.trim();
    } else if (raw.trim().toLowerCase() !== title.toLowerCase()) {
      subtitle = raw.trim();
    }
    const aliases = new Set<string>([raw.trim().toLowerCase(), key.toLowerCase(), title.toLowerCase()]);
    if (m?.name?.trim()) aliases.add(m.name.trim().toLowerCase());
    if (m?.hostname?.trim()) aliases.add(m.hostname.trim().toLowerCase());
    if (subtitle) aliases.add(subtitle.toLowerCase());
    const created: Bucket = {
      normKey,
      key,
      kind: "machine",
      title,
      subtitle,
      online: m?.online,
      aliases,
      list: [],
      order: seq++,
    };
    buckets.set(normKey, created);
    return created;
  };

  // Only an unambiguous host can claim an inferred source. Aliases can name the same computer twice.
  const destinations = new Map<UsageAccount, Set<Bucket>>();
  for (const a of accounts) {
    const targets = new Set(a.machines?.map((name) => name.trim()).filter(Boolean).map(ensureMachineBucket));
    if (!targets.size) continue;
    destinations.set(a, targets);
    if (targets.size !== 1) continue;
    const [b] = targets;
    for (const tag of extractSourceHostTags(a.sources)) {
      const lower = tag.toLowerCase();
      if (!tagToNormKey.has(lower)) tagToNormKey.set(lower, b.normKey);
      b.aliases.add(lower);
      if (!b.subtitle && lower !== b.title.toLowerCase()) b.subtitle = tag;
    }
  }

  // Pass 2: assign every account to its resolved device bucket.
  for (const a of accounts) {
    const targets = destinations.get(a);
    if (targets) {
      for (const target of targets) target.list.push(a);
      continue;
    }
    const tags = extractSourceHostTags(a.sources);
    if (tags.length > 0) {
      const linkedKey = tags.map((t) => tagToNormKey.get(t.toLowerCase())).find(Boolean);
      if (linkedKey) {
        buckets.get(linkedKey)!.list.push(a);
        continue;
      }
      const matchedTag = tags.find((t) => findKnownMachine(t, machines));
      if (matchedTag) {
        const b = ensureMachineBucket(matchedTag);
        for (const tag of tags) {
          const lower = tag.toLowerCase();
          tagToNormKey.set(lower, b.normKey);
          b.aliases.add(lower);
        }
        b.list.push(a);
        continue;
      }
      const host = tags[0];
      const normKey = `inferred:${host.toLowerCase()}`;
      let b = buckets.get(normKey);
      if (!b) {
        b = {
          normKey,
          key: host,
          kind: "inferred",
          title: host,
          aliases: new Set([host.toLowerCase()]),
          list: [],
          order: seq++,
        };
        buckets.set(normKey, b);
      }
      for (const tag of tags) b.aliases.add(tag.toLowerCase());
      b.list.push(a);
      continue;
    }
    if (a.local) {
      let b = buckets.get("local");
      if (!b) {
        const localTitle = tr("usage.source_local");
        b = {
          normKey: "local",
          key: "local",
          kind: "local",
          title: localTitle,
          aliases: new Set([localTitle.toLowerCase()]),
          list: [],
          order: seq++,
        };
        buckets.set("local", b);
      }
      b.list.push(a);
      continue;
    }
    let b = buckets.get("global");
    if (!b) {
      b = {
        normKey: "global",
        key: "global",
        kind: "global",
        title: "",
        aliases: new Set(),
        list: [],
        order: seq++,
      };
      buckets.set("global", b);
    }
    b.list.push(a);
  }

  return [...buckets.values()]
    .map((b) => {
      const providers = groupByProvider(b.list).sort((x, y) => providerGroupOrder(y) - providerGroupOrder(x));
      const newest = b.list.reduce((m, a) => Math.max(m, Date.parse(a.sampled_at) || -Infinity), -Infinity);
      const topScore = providers.length ? providerGroupOrder(providers[0]) : -1;
      return {
        bucket: b,
        topScore,
        group: {
          key: b.key,
          kind: b.kind,
          title: b.title,
          ...(b.subtitle ? { subtitle: b.subtitle } : {}),
          ...(b.online !== undefined ? { online: b.online } : {}),
          aliases: [...b.aliases],
          providers,
          accounts: providers.flatMap((p) => p.accounts),
          sampledAt: Number.isFinite(newest) ? new Date(newest).toISOString() : "",
        } satisfies DeviceGroup,
      };
    })
    .sort((x, y) => {
      const xGlobal = x.group.kind === "global" ? 1 : 0;
      const yGlobal = y.group.kind === "global" ? 1 : 0;
      if (xGlobal !== yGlobal) return xGlobal - yGlobal;
      if (y.topScore !== x.topScore) return y.topScore - x.topScore;
      return x.bucket.order - y.bucket.order;
    })
    .map((x) => x.group);
}

const HOUR_MS = 3600_000;
/** The shared axis: now, then these hours from now. The first 24 hours take 45% of the width, 1 to 7 days the other 55%. */
export const TIMELINE_TICKS_HOURS = [6, 12, 24, 72, 120, 168] as const;
/** Where `ms` from now falls along the axis, 0-1 (clamped at 7 days). */
export function timelinePosition(ms: number): number {
  const h = Math.max(0, Math.min(ms, TIMELINE_CAP_MS)) / HOUR_MS;
  return h <= 24 ? (h / 24) * 0.45 : 0.45 + ((h - 24) / 144) * 0.55;
}

interface TimelineLane {
  key: string;
  label: string;
  /** A window longer than six hours (the weekly one): the blue capsule; a short one is the teal one. */
  long: boolean;
  /** Where the capsule ends along the axis, 0-1. */
  end: number;
  /** Time left, in ms (the end may be beyond the axis; `end` is then 1). */
  remainingMs: number;
  resetsAt: string;
}
export interface TimelineRow {
  account: UsageAccount;
  /** The plan windows with a reset time still ahead, 5h first. */
  lanes: TimelineLane[];
}

/** The rows of one provider card's reset timeline: one per account, in the order given (the card's quota order), each
 *  with a lane per plan window that has a reset time. Accounts with no lane have no row. Pure client computation. */
export function providerTimeline(accounts: UsageAccount[], now = Date.now()): TimelineRow[] {
  const rows: TimelineRow[] = [];
  for (const account of accounts) {
    const lanes: TimelineLane[] = [];
    for (const w of sortedWindows(account)) {
      const at = w.resets_at ? Date.parse(w.resets_at) : NaN;
      if (w.model || !Number.isFinite(at) || at <= now) continue;
      lanes.push({ key: windowKey(w), label: w.label, long: windowMinutes(w) > 360, end: timelinePosition(at - now), remainingMs: at - now, resetsAt: w.resets_at as string });
    }
    if (lanes.length) rows.push({ account, lanes });
  }
  return rows;
}

/** Time left as a short label: "45m", "1.5h", "2d 3h" (each language's units). */
export function remainingText(ms: number): string {
  const mins = Math.ceil(ms / 60_000);
  if (mins < 60) return tr("usage.minutes", { m: Math.max(1, mins) });
  const hours = ms / HOUR_MS;
  if (hours < 24) return tr("usage.hours", { h: Math.round(hours * 10) / 10 });
  const d = Math.floor(hours / 24);
  const h = Math.round(hours - d * 24);
  return h === 0 ? tr("usage.days", { d }) : tr("usage.days_hours", { d, h });
}
