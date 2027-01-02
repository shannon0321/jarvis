// Subscription rate-limit windows (#2432): GET /api/v1/usage/windows lists the accounts the
// machines' agents are signed in to with how much of each window (5h, 7d …) is used. Pure helpers here (sample
// age, what the sidebar shows); usage-groups.ts is the popover's part, and the bars are views/UsageBars.tsx.
import { useSyncExternalStore } from "react";
import { formatRelative, t as tr } from "../i18n";
import { api, ApiError } from "./api";
import { onAppSocket } from "./store-socket";

export interface UsageWindow {
  label: string;
  window_minutes: number;
  used_percent: number;
  resets_at?: string;
  /** An allowance a provider keeps for one model next to the plan's own (#2595); absent for the plan's window. */
  model?: string;
  /** Optional grouping heading from a usage or quota extension. */
  group?: string;
  /** Optional human title for a window (for example a gateway budget period label). */
  title?: string;
  /** Optional short remark under the window (for example "$49.60 / $80.00"). */
  note?: string;
  /** Where scheduling stops using this window's account, 0-100; it can differ per account and per window. Absent
   *  when the hub (older, or no such rule) does not say: nothing is drawn then (#13173). */
  protect_percent?: number;
}
/** A prepaid balance (#11825): the provider's own decimal amount and currency, never turned into a percentage. */
export interface UsageBalance {
  amount: string;
  currency: string;
}
export interface UsageAccount {
  id: string;
  provider: string;
  name: string;
  plan?: string;
  /** Optional status line under the account heading from a usage or quota extension. */
  headline?: string;
  /** Optional explanation when an extension or gateway quota account has no numeric windows to draw. */
  notice?: string;
  windows: UsageWindow[];
  /** A remaining amount, for a provider with no rate-limit window. Such an account may have no windows; a genuine zero
   *  is `amount: "0.00"`, not a missing balance. */
  balance?: UsageBalance;
  /** True when the server classified this row as a prepaid-balance account (including on a failed first read). */
  balance_account?: boolean;
  sampled_at: string;
  stale?: boolean;
  /** When it turns stale if nothing newer comes (#1905): kept numbers are judged again against it (`liveAccounts`). */
  stale_at?: string;
  /** Where the numbers came from (#2595): an agent's files on one of the computers, and/or account-pool gateways by name. */
  local?: boolean;
  sources?: string[];
  /** The computers (by name) that read it (#1907); an older hub only says `local`. */
  machines?: string[];
  /** The launchers whose agents reported it on those computers: a wrapper around an agent, signed in to an account
   *  of its own, reads as itself. Absent from older hubs, gateway rows and anonymous files. */
  launchers?: string[];
  /** Why a gateway's numbers are old: "error" (it could not read this account just now) or, when its own last read
   *  failed, "rejected" (the key was turned away), "unreachable" or "failed". */
  problem?: string;
}

/** Samples older than this are dropped (a source that went quiet for days says nothing about now). */
const SAMPLE_MAX_AGE_MS = 3 * 24 * 3600_000;
/** From this used percentage a bar turns to the caution colour. */
const WARN_PERCENT = 80;
/** From this used percentage a bar and percentage turn to the critical colour. */
const CRITICAL_PERCENT = 90;
const POLL_MS = 60_000;
/** Bounded fast retry delays when a cold-start/reconnecting hub answers empty or transiently fails. */
const WARM_RETRY_MS = [5_000, 15_000] as const;

/** The window's length in minutes from its label ("5h", "7d", "45m"); the given minutes when the label is not one. */
export function windowMinutes(w: Pick<UsageWindow, "label" | "window_minutes">): number {
  const m = /^(\d+(?:\.\d+)?)\s*([mhdw])$/i.exec(w.label.trim());
  if (m) return Math.round(Number(m[1]) * { m: 1, h: 60, d: 1440, w: 10080 }[m[2].toLowerCase() as "m" | "h" | "d" | "w"]);
  return w.window_minutes > 0 ? w.window_minutes : 0;
}

/** How long ago a sample was taken ("12 seconds ago"); coarser past a minute. "" for a time that is not one. */
export function sampleAge(iso: string, now = Date.now()): string {
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return "";
  const s = Math.max(0, Math.round((now - t) / 1000));
  const ago = (n: number, unit: Intl.RelativeTimeFormatUnit) => formatRelative(-n, unit, { numeric: "always" });
  if (s < 60) return ago(s, "second");
  if (s < 3600) return ago(Math.floor(s / 60), "minute");
  if (s < 86400) return ago(Math.floor(s / 3600), "hour");
  return ago(Math.floor(s / 86400), "day");
}

/** Whether an account carries an extension/gateway headline or notice that remains meaningful without numeric windows. */
export function hasUsageNotice(a: Pick<UsageAccount, "headline" | "notice">): boolean {
  return Boolean(a.notice?.trim() || a.headline?.trim());
}

/** The accounts worth showing: samples within three days, windows that have not reset, accounts that still have one
 *  (or a prepaid balance, or an explicit extension/gateway notice or failure state); each stale once its `stale_at` has
 *  passed, however long ago the hub said it (#1905: the last answer is kept while refreshes fail, and its own stale mark
 *  was the hub's at that moment). */
export function liveAccounts(accounts: UsageAccount[], now = Date.now()): UsageAccount[] {
  const out: UsageAccount[] = [];
  for (const a of accounts) {
    const sampled = Date.parse(a.sampled_at);
    if (Number.isFinite(sampled) && now - sampled > SAMPLE_MAX_AGE_MS) continue;
    const windows = a.windows.filter((w) => !w.resets_at || Date.parse(w.resets_at) > now);
    const staleAt = a.stale_at ? Date.parse(a.stale_at) : NaN;
    const stale = Boolean(a.stale) || (Number.isFinite(staleAt) && now >= staleAt);
    if (windows.length || isBalanceAccount(a) || hasUsageNotice(a) || Boolean(a.problem)) out.push({ ...a, windows, ...(stale ? { stale } : {}) });
  }
  return out;
}

/** A prepaid-balance account (#11825): carries a balance or server-declared `balance_account` flag, or (for older
 *  hubs) a legacy balance-only row without windows. An account that reports windows stays an ordinary bar account. */
export function isBalanceAccount(a: UsageAccount): boolean {
  if (a.balance_account && a.windows.length === 0 && !hasUsageNotice(a)) return true;
  return a.balance !== undefined || (a.provider === "deepseek" && a.windows.length === 0);
}

/** The account's fullest window (plan windows first, falling back to per-model windows when no plan window exists;
 *  ties break by soonest reset). Shared by `fullest` and compact popover summaries so displayed percentage and reset
 *  countdown always describe the same window. */
export function fullestWindow(a: UsageAccount): UsageWindow | undefined {
  const plan = a.windows.filter((w) => !w.model);
  const pool = plan.length ? plan : a.windows;
  let best: UsageWindow | undefined;
  for (const w of pool) {
    if (!best) {
      best = w;
      continue;
    }
    if (w.used_percent > best.used_percent) {
      best = w;
    } else if (w.used_percent === best.used_percent) {
      const wt = w.resets_at ? Date.parse(w.resets_at) : Infinity;
      const bt = best.resets_at ? Date.parse(best.resets_at) : Infinity;
      if (wt < bt) best = w;
    }
  }
  return best;
}

/** The used percentage of an account's fullest window. A per-model allowance does not count while the plan's own windows
 *  are there: one model running out is not the account running out. */
export function fullest(a: UsageAccount): number {
  return fullestWindow(a)?.used_percent ?? 0;
}

/** Where an account was seen, for people: the computers that read it by name (an older hub only says "a computer"),
 *  then the launchers that reported it (a wrapper such as an alias around claude, not the agent's own launcher,
 *  which says nothing the provider's name does not), then the gateways'. Never "this computer": the numbers were read
 *  on a node, not on the device in hand (#1907). */
export function sourceNames(a: UsageAccount): string[] {
  const machines = a.machines?.length ? a.machines : a.local ? [tr("usage.source_local")] : [];
  const launchers = (a.launchers ?? []).filter((l) => l.trim() && l.toLowerCase() !== a.provider.toLowerCase());
  return [...machines, ...launchers, ...(a.sources ?? [])];
}

/** The accounts the sidebar draws bars for: the fullest accounts that carry percentage windows, stale ones last.
 *  Balance and notice-only accounts have no percentage bar, so they never take one of these places. */
export function topAccounts(accounts: UsageAccount[], n = 2): UsageAccount[] {
  return accounts
    .filter((a) => !isBalanceAccount(a) && a.windows.length > 0)
    .sort((a, b) => Number(!!a.stale) - Number(!!b.stale) || fullest(b) - fullest(a))
    .slice(0, n);
}

/** Browser-local storage key for user-pinned sidebar usage account IDs (#12418, display-only). */
export const PINNED_USAGE_ACCOUNTS_KEY = "persona.usage.pinnedAccounts";

const emptyPinned: readonly string[] = [];
let pinnedRaw: string | null | undefined;
let pinnedCache: readonly string[] = emptyPinned;
const pinnedListeners = new Set<() => void>();
let stopPinnedSync: (() => void) | undefined;

function normalizePinnedIds(ids: readonly unknown[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const v of ids) {
    if (typeof v !== "string") continue;
    const id = v.trim();
    if (id && !seen.has(id)) {
      seen.add(id);
      out.push(id);
    }
  }
  return out;
}

/** Parse a stored pinned-account ID list, returning [] on missing or malformed values. */
export function parsePinnedUsageAccounts(raw: string | null): string[] {
  if (!raw) return [];
  try {
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? normalizePinnedIds(parsed) : [];
  } catch {
    return [];
  }
}

function readPinnedRaw(): string | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage.getItem(PINNED_USAGE_ACCOUNTS_KEY);
  } catch {
    return null;
  }
}

function getPinnedSnapshot(): readonly string[] {
  const raw = readPinnedRaw();
  if (raw === pinnedRaw) return pinnedCache;
  pinnedRaw = raw;
  const parsed = parsePinnedUsageAccounts(raw);
  pinnedCache = parsed.length ? parsed : emptyPinned;
  return pinnedCache;
}

function notifyPinned(): void {
  for (const l of pinnedListeners) l();
}

/** Persist the user's chosen sidebar usage account IDs in this browser (display-only). */
function setPinnedUsageAccounts(ids: readonly string[]): readonly string[] {
  const next = normalizePinnedIds(ids);
  const raw = next.length ? JSON.stringify(next) : null;
  let persisted = false;
  try {
    if (typeof localStorage !== "undefined") {
      if (raw) localStorage.setItem(PINNED_USAGE_ACCOUNTS_KEY, raw);
      else localStorage.removeItem(PINNED_USAGE_ACCOUNTS_KEY);
      persisted = true;
    }
  } catch {
    // storage unavailable: keep in-memory state for this tab
  }
  pinnedRaw = persisted ? raw : readPinnedRaw();
  pinnedCache = next.length ? next : emptyPinned;
  notifyPinned();
  return pinnedCache;
}

export function togglePinnedUsageAccount(id: string): readonly string[] {
  const cur = getPinnedSnapshot();
  return setPinnedUsageAccounts(cur.includes(id) ? cur.filter((x) => x !== id) : [...cur, id]);
}

export function resetPinnedUsageAccounts(): readonly string[] {
  return setPinnedUsageAccounts([]);
}

function subscribePinned(listener: () => void) {
  pinnedListeners.add(listener);
  if (!stopPinnedSync && typeof addEventListener === "function") {
    const onStorage = (e: StorageEvent) => {
      if (e.key === null || e.key === PINNED_USAGE_ACCOUNTS_KEY) notifyPinned();
    };
    addEventListener("storage", onStorage);
    stopPinnedSync = () => removeEventListener("storage", onStorage);
  }
  return () => {
    pinnedListeners.delete(listener);
    if (pinnedListeners.size === 0) {
      stopPinnedSync?.();
      stopPinnedSync = undefined;
    }
  };
}

/** Browser-local pinned account IDs for the collapsed sidebar usage strip. */
export function usePinnedUsageAccounts(): readonly string[] {
  return useSyncExternalStore(subscribePinned, getPinnedSnapshot, getPinnedSnapshot);
}

/** The live accounts of the collapsed sidebar strip, in the order it shows them. Pinned accounts, when any is live: windows
 *  before balances and notice-only accounts, each in pinned order. Otherwise each provider's fullest account (fresh before
 *  stale), then balances, then notice-only accounts, then the remaining accounts, so a wide sidebar fills up. */
export function selectSidebarUsageAccounts(live: UsageAccount[], pinnedIds: readonly string[]): UsageAccount[] {
  const byId = new Map(live.map((a) => [a.id, a]));
  const pinned = pinnedIds.flatMap((id) => byId.get(id) ?? []);
  if (pinned.length > 0) {
    const withWindows = pinned.filter((a) => !isBalanceAccount(a) && a.windows.length > 0);
    const balances = pinned.filter(isBalanceAccount);
    const notices = pinned.filter((a) => !isBalanceAccount(a) && a.windows.length === 0);
    return [...withWindows, ...balances, ...notices];
  }
  const seen = new Set<string>();
  const primary: UsageAccount[] = [];
  const secondary: UsageAccount[] = [];
  for (const account of topAccounts(live, live.length)) {
    const provider = usageProvider(account.provider);
    (seen.has(provider) ? secondary : primary).push(account);
    seen.add(provider);
  }
  const balances = live.filter(isBalanceAccount);
  const notices = live.filter((a) => !isBalanceAccount(a) && a.windows.length === 0);
  return [...primary, ...balances, ...notices, ...secondary];
}

/** Nodes and external sources can use either spelling for the same usage provider. Account IDs remain separate. */
export const usageProvider = (p: string) => p === "antigravity" ? "agy" : p;
const PROVIDER_TITLES: Record<string, string> = {
  claude: "Claude",
  codex: "Codex",
  xai: "xAI",
  deepseek: "DeepSeek",
  kimi: "Kimi",
  moonshot: "Moonshot",
  agy: "Antigravity",
  glm: "GLM",
  minimax: "MiniMax",
  bailian: "Model Studio",
  openai: "OpenAI",
  anthropic: "Anthropic",
};
/** Whether `p` is a built-in provider with its own canonical brand title. */
export const isKnownUsageProvider = (p: string) => Object.prototype.hasOwnProperty.call(PROVIDER_TITLES, usageProvider(p));
/** A provider's name for a card title: its own spelling when known, else readable title-cased words. */
export function providerTitle(p: string): string {
  const norm = usageProvider(p);
  if (PROVIDER_TITLES[norm]) return PROVIDER_TITLES[norm];
  const words = p.trim().split(/[-_]+/).filter(Boolean);
  if (!words.length) return p;
  return words.map((w) => w.charAt(0).toUpperCase() + w.slice(1)).join(" ");
}

/** Agent mark id for an unconnected launcher: keep the underlying CLI's mark for wrapper aliases (e.g. `sonnetcc`,
 *  `claude-work`), and draw the provider's own monogram only when the launcher explicitly names a distinct known
 *  third-party provider brand (e.g. MiniMax, DeepSeek, Kimi running through another CLI). */
export function unconnectedMarkAgent(p: Pick<UnconnectedProvider, "id" | "title" | "agent">): string {
  const agent = usageProvider(p.agent.toLowerCase());
  const candidates = [p.id.trim().toLowerCase(), p.id.trim().toLowerCase().split(/[-_]+/)[0] ?? "", p.title.trim().toLowerCase()];
  for (const c of candidates) {
    if (c && isKnownUsageProvider(c) && usageProvider(c) !== agent) return c;
  }
  return p.agent;
}

export const isWarn = (percent: number) => percent >= WARN_PERCENT;
export const isCritical = (percent: number) => percent >= CRITICAL_PERCENT;

export interface UnconnectedProvider {
  id: string;
  title: string;
  agent: string;
}

const emptyAccounts: UsageAccount[] = [];
const noProviders: readonly string[] = [];
let usageAccounts = emptyAccounts;
/** Providers the owner hid from the bars (`usage.hidden_providers`, #13179), as the hub last said; none from an old hub. */
let usageHidden = noProviders;
let usageReady = false;
let stopPolling: (() => void) | undefined;
let refreshPolling: (() => Promise<boolean>) | undefined;
const listeners = new Set<() => void>();

function publishUsage(accounts: UsageAccount[], ready = usageReady, hidden = usageHidden) {
  usageAccounts = accounts;
  usageHidden = hidden;
  usageReady = ready;
  for (const listener of listeners) listener();
}

function pollUsage() {
  let dead = false;
  // The tab coming back to the front can overlap the poll. Only the newest reply counts.
  let seq = 0;
  let manual: Promise<boolean> | undefined;
  let warmRetryIndex = 0;
  let warmTimer: ReturnType<typeof setTimeout> | undefined;
  const clearWarmRetry = () => {
    if (warmTimer !== undefined) {
      clearTimeout(warmTimer);
      warmTimer = undefined;
    }
  };
  const scheduleWarmRetry = () => {
    if (dead || warmRetryIndex >= WARM_RETRY_MS.length) return;
    clearWarmRetry();
    const delay = WARM_RETRY_MS[warmRetryIndex++];
    warmTimer = setTimeout(() => {
      warmTimer = undefined;
      if (!dead && document.visibilityState === "visible" && !manual) void load();
    }, delay);
  };
  const load = async (force = false) => {
    const mine = ++seq;
    const current = () => !dead && mine === seq;
    clearWarmRetry();
    try {
      const r = await api<{ accounts?: UsageAccount[]; hidden_providers?: string[] }>(force ? "/usage/windows?refresh=1" : "/usage/windows");
      if (!current()) return false;
      const next = r.accounts ?? emptyAccounts;
      publishUsage(next, true, r.hidden_providers?.length ? r.hidden_providers.map((p) => p.toLowerCase()) : noProviders);
      if (next.length > 0) {
        warmRetryIndex = 0;
      } else {
        scheduleWarmRetry();
      }
      return true;
    } catch (e: unknown) {
      if (current()) {
        const missing = e instanceof ApiError && e.status === 404;
        publishUsage(missing ? emptyAccounts : usageAccounts.slice(), missing ? false : usageReady, missing ? noProviders : usageHidden);
        if (!missing && usageAccounts.length === 0) scheduleWarmRetry();
      }
      return false;
    }
  };
  const background = () => {
    if (document.visibilityState === "visible" && !manual) void load();
  };
  refreshPolling = () => {
    warmRetryIndex = 0;
    manual ??= load(true).finally(() => { manual = undefined; });
    return manual;
  };
  background();
  const timer = setInterval(background, POLL_MS);
  document.addEventListener("visibilitychange", background);
  const offSocket = onAppSocket((connected) => {
    if (!connected) return;
    warmRetryIndex = 0;
    background();
  });
  return () => {
    dead = true;
    clearWarmRetry();
    refreshPolling = undefined;
    clearInterval(timer);
    document.removeEventListener("visibilitychange", background);
    offSocket();
  };
}

function subscribeUsage(listener: () => void) {
  listeners.add(listener);
  stopPolling ??= pollUsage();
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) {
      stopPolling?.();
      stopPolling = undefined;
      usageAccounts = emptyAccounts;
      usageHidden = noProviders;
      usageReady = false;
    }
  };
}

/** The sidebar and Agent status lines share one poll, including while switching chats. */
export function useUsageWindows(): UsageAccount[] {
  return useSyncExternalStore(subscribeUsage, () => usageAccounts, () => emptyAccounts);
}

/** Re-read the hub's latest quota snapshots using the same store and ordering as the background poll. */
export function refreshUsageWindows(): Promise<boolean> {
  return refreshPolling?.() ?? Promise.resolve(false);
}

/** The providers the owner hid from the usage bars (lowercase), so nothing else in the strip lists them either (#13179). */
export function useHiddenUsageProviders(): readonly string[] {
  return useSyncExternalStore(subscribeUsage, () => usageHidden, () => noProviders);
}

/** True once GET /api/v1/usage/windows has completed a supported (non-404) response. */
export function useUsageWindowsReady(): boolean {
  return useSyncExternalStore(subscribeUsage, () => usageReady, () => false);
}
