// The sidebar's bottom (#2432): compact quota meters; a click opens
// a popover with every window of every account, its reset countdown, when it was sampled and whether use is ahead of or
// behind an even pace. Hidden when there are no readings or unconnected providers.
import { type ComponentType, useEffect, useId, useRef, useState } from "react";
import { t as tr } from "../i18n";
import { fullest, isBalanceAccount, isCritical, isWarn, liveAccounts, selectSidebarUsageAccounts, sourceNames, usageProvider, usePinnedUsageAccounts, useUsageWindows, type UnconnectedProvider, type UsageAccount } from "../lib/usage-windows";
import { AgentMark } from "../ui/AgentMark";
import { cx } from "../ui/atoms";
import { Chevron } from "../ui/icons/IconTurn";
import { lazyOverlay } from "../ui/LazyOverlay";
import { useEscapeClose } from "../ui/overlay";

const UsagePopover = lazyOverlay<{ id: string; accounts: UsageAccount[]; unconnected?: readonly UnconnectedProvider[]; now?: number; onClose: () => void }>(() => import("./UsagePopover").then((m) => m.UsagePopover));
let LoadedUnconnected: ComponentType<{ accounts: UsageAccount[]; onChange: (next: readonly UnconnectedProvider[]) => void }> | undefined;

const percent = (p: number) => Math.min(100, Math.max(0, p));
const shown = (p: number) => `${Math.round(p)}%`;
/** Plenty left, getting low, nearly out. */
const fill = (p: number) => (isCritical(p) ? "bg-red" : isWarn(p) ? "bg-amber" : "bg-green");
const valueTone = (p: number) => (isCritical(p) ? "text-red" : isWarn(p) ? "text-attention" : "text-green");
const VALUE = "shrink-0 text-submeta font-medium tabular-nums";
const ITEM = "inline-flex shrink-0 flex-col gap-1 px-1";
const WORDS = "inline-flex min-w-0 items-center gap-1.5";
/** A meter and the gap over it, under the words: what has none stands as high as what has one, so all the words are on one line. */
const NO_METER = "pb-[7px]";

/** A bar: the track, the used part (caution colour from 80%, critical from 90%) and, with `expected`, a hairline tick where an even pace would be. */
export function Meter({ used, expected, protect, label, tall, line }: { used: number; expected?: number; protect?: number; label: string; tall?: boolean; /** The line under an item of the strip. */ line?: boolean }) {
  const hasProtect = typeof protect === "number" && Number.isFinite(protect) && protect >= 0 && protect <= 100;
  return (
    <span
      role="progressbar"
      aria-label={hasProtect ? `${label}, ${tr("usage.protect_label", { percent: Math.round(protect) })}` : label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(percent(used))}
      className={cx("relative block w-full rounded-full", line ? "h-[3px] bg-line-strong" : tall ? "h-1.5 bg-line-strong/65" : "h-1 bg-line-strong/65", hasProtect && "mt-3.5")}
    >
      <span className={cx("block h-full rounded-full motion-safe:transition-[width] motion-safe:duration-300", fill(used))} style={{ width: `${percent(used)}%` }} />
      {hasProtect && (
        <>
          <span
            aria-hidden
            data-protect-zone
            className="absolute inset-y-0 right-0 rounded-r-full"
            style={{ left: `${percent(protect)}%`, backgroundImage: "repeating-linear-gradient(135deg, transparent 0 2px, color-mix(in srgb, var(--orange) 45%, transparent) 2px 3px)" }}
          />
          <span aria-hidden data-protect-line className="absolute -top-1 -bottom-1 w-0.5 -translate-x-1/2 rounded-full bg-orange" style={{ left: `${percent(protect)}%` }} />
          <span aria-hidden data-protect-flag className="absolute -top-4 -translate-x-1/2 whitespace-nowrap rounded-sm bg-surface px-0.5 text-submeta font-medium leading-none text-orange" style={{ left: `${Math.min(percent(protect), 92)}%` }}>
            {tr("usage.protect_flag", { percent: Math.round(protect) })}
          </span>
        </>
      )}
      {expected !== undefined && <span aria-hidden data-pace-tick className="absolute -top-0.5 -bottom-0.5 w-px -translate-x-1/2 rounded-full bg-ink/60" style={{ left: `${percent(expected)}%` }} />}
    </span>
  );
}

/** The account nearest its limit, for the dock, which has room for one. */
export function useNearestLimit(): { name: string; agent: string; used: number; label: string } | undefined {
  return nearestLimit(liveAccounts(useUsageWindows()));
}

function nearestLimit(accounts: UsageAccount[]) {
  const [a] = accounts.filter((x) => !isBalanceAccount(x)).sort((x, y) => fullest(y) - fullest(x));
  return a && { name: a.name, agent: usageProvider(a.provider), used: fullest(a), label: tr("usage.used_label", { name: a.name, percent: shown(fullest(a)) }) };
}

const EMPTY_UNCONNECTED: readonly UnconnectedProvider[] = [];
const SSR_VISIBLE_ITEMS = 4;
/** An item, its logo and "100%", with the gap after it. */
const SLOT_PX = 67;
const PILL_GAP_PX = 6;
const OVERFLOW_BADGE_PX = 35;

/** The sidebar's strip. `accounts` as the hub gave them; `unconnected` lists active providers without usage data yet. */
export function ComposerQuota() {
  return <UsageBars accounts={useUsageWindows()} compact />;
}

export function UsageBars({ accounts, unconnected = EMPTY_UNCONNECTED, now, compact }: { compact?: boolean; accounts: UsageAccount[]; unconnected?: readonly UnconnectedProvider[]; now?: number }) {
  const [open, setOpen] = useState(false);
  const [rowWidth, setRowWidth] = useState(0);
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const rowRef = useRef<HTMLSpanElement>(null);
  const panelId = useId();
  const pinnedIds = usePinnedUsageAccounts();
  const live = liveAccounts(accounts, now);
  const candidates = selectSidebarUsageAccounts(live, pinnedIds);
  const hasContent = candidates.length > 0 || unconnected.length > 0;

  useEffect(() => {
    const el = rowRef.current;
    if (!el || !hasContent) return;
    setRowWidth(Math.round(el.getBoundingClientRect().width));
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([row]) => setRowWidth(Math.round(row.contentRect.width)));
    ro.observe(el);
    return () => ro.disconnect();
  }, [hasContent]);

  useEscapeClose(open, () => {
    setOpen(false);
    trigger.current?.focus();
  });
  useEffect(() => {
    if (!open) return;
    const down = (e: PointerEvent) => {
      if (!root.current?.contains(e.target as Node)) setOpen(false);
    };
    addEventListener("pointerdown", down, true);
    return () => {
      removeEventListener("pointerdown", down, true);
    };
  }, [open]);

  if (!hasContent) return null;

  if (compact) {
    const quota = nearestLimit(live);
    if (!quota) return null;
    return (
      <div ref={root} className="shrink-0">
        <button ref={trigger} type="button" data-composer-quota aria-haspopup="dialog" aria-expanded={open} aria-controls={open ? panelId : undefined}
          title={quota.label} aria-label={quota.label} onClick={() => setOpen(!open)} onMouseDown={(e) => e.preventDefault()}
          className="touch-hit flex h-7 pointer-coarse:min-w-11 flex-col items-center justify-center gap-0.5 rounded-chip px-(--pad,4px) leading-none tabular-nums motion-safe:transition-colors duration-(--dur-touch) hover:bg-hover focus-visible:z-10">
          <span className={cx("font-medium", valueTone(quota.used))}>{shown(quota.used)}</span>
          <span className="w-7"><Meter used={quota.used} label={quota.label} line /></span>
        </button>
        {open && <UsagePopover id={panelId} accounts={live} onClose={() => setOpen(false)} />}
      </div>
    );
  }

  const totalItems = candidates.length + unconnected.length;
  const capacity =
    rowWidth <= 0
      ? SSR_VISIBLE_ITEMS
      : Math.floor((rowWidth + PILL_GAP_PX) / SLOT_PX) >= totalItems
        ? totalItems
        : Math.max(1, Math.floor((rowWidth + PILL_GAP_PX - OVERFLOW_BADGE_PX) / SLOT_PX));
  const shownAccounts = candidates.slice(0, capacity);
  const shownUnconnected = unconnected.slice(0, Math.max(0, capacity - shownAccounts.length));
  const extra = totalItems - shownAccounts.length - shownUnconnected.length;

  return (
    <div ref={root} className="@container/usage relative shrink-0 border-t border-line/60 bg-canvas px-2 py-1.5" data-usage-bars>
      <button
        ref={trigger}
        type="button"
        onClick={() => setOpen((o) => !o)}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        title={tr("usage.title")}
        className={cx(
          "touch-hit flex min-h-9 w-full items-center gap-2 rounded-[9px] px-2 text-left transition-[background-color,box-shadow,transform] duration-200 ease-(--ease-out-strong) hover:bg-side-hover active:scale-[0.99]",
          open && "bg-side-hover",
        )}
      >
        <span className={cx(NO_METER, "shrink-0 text-submeta font-medium text-ink-3 @max-[17rem]/usage:sr-only")}>{tr("usage.short_title")}</span>
        <span ref={rowRef} className="flex min-w-0 flex-1 items-center gap-2.5 overflow-hidden py-1">
          {shownAccounts.map((a) => {
            if (isBalanceAccount(a)) return <BalanceSummary key={a.id} a={a} />;
            const used = fullest(a);
            const from = sourceNames(a);
            const label = tr("usage.used_label", { name: a.name, percent: shown(used) });
            const hint = [label, from.length ? tr("usage.sources_title", { sources: from.join(" · ") }) : "", a.stale ? tr("usage.stale_title") : ""].filter(Boolean).join(" · ");
            return (
              <span key={a.id} data-usage-summary={a.id} className={cx(ITEM, a.stale && "opacity-60")} title={hint}>
                <span className={WORDS}>
                  <AgentMark agent={usageProvider(a.provider)} label={a.name} decorative size={13} />
                  <span className="sr-only">{a.name}</span>
                  <span className={cx(VALUE, valueTone(used))}>{shown(used)}</span>
                </span>
                <Meter used={used} label={label} line />
              </span>
            );
          })}
          {shownUnconnected.map((p) => (
            <span key={p.id} data-usage-unconnected={p.id} className={cx(WORDS, NO_METER, "shrink-0 px-1 text-ink-3")} title={`${p.title} · ${tr("usage.not_connected")}`}>
              <AgentMark agent={p.agent} label={p.title} decorative size={13} />
              <span className="sr-only">{p.title} · {tr("usage.not_connected")}</span>
              <span aria-hidden className={VALUE}>—</span>
            </span>
          ))}
          {extra > 0 && (
            <span data-usage-overflow className={cx(NO_METER, "ml-auto shrink-0 text-submeta font-medium tabular-nums text-ink-3")}>
              <span className="sr-only">{tr("usage.more", { count: extra })}</span>
              <span aria-hidden>+{extra}</span>
            </span>
          )}
        </span>
        <Chevron open={!open} from="down" className="mb-[7px] ml-auto text-ink-3/80" />
      </button>
      {open && <UsagePopover id={panelId} accounts={live} unconnected={unconnected} now={now} onClose={() => setOpen(false)} />}
    </div>
  );
}

/** A prepaid account's summary: the amount and currency, no bar. A genuine zero and an unreadable balance are both
 *  caution-coloured, but only the first shows an amount. */
function BalanceSummary({ a }: { a: UsageAccount }) {
  return (
    <span data-usage-summary={a.id} className={cx("max-w-full px-1", NO_METER, WORDS, a.stale && "opacity-60")} title={a.balance ? `${a.name} · ${a.balance.currency} ${a.balance.amount}` : a.name}>
      <AgentMark agent={usageProvider(a.provider)} label={a.name} decorative size={13} />
      <span className="sr-only">{a.name}</span>
      <span className={cx("truncate text-submeta font-medium tabular-nums", !a.balance || Number(a.balance.amount) === 0 ? "text-orange" : "text-ink")}>
        {a.balance ? `${a.balance.currency} ${a.balance.amount}`.trim() : "—"}
      </span>
    </span>
  );
}

/** The sidebar mounts. */
export function SidebarUsage() {
  return <SidebarUsageInner accounts={useUsageWindows()} />;
}

function SidebarUsageInner({ accounts }: { accounts: UsageAccount[] }) {
  const [, setLoaded] = useState(() => Boolean(LoadedUnconnected));
  const [unconnected, setUnconnected] = useState(EMPTY_UNCONNECTED);
  useEffect(() => {
    if (LoadedUnconnected) return;
    let active = true;
    void import("./UsageUnconnected").then((m) => {
      LoadedUnconnected = m.UsageUnconnected;
      if (active) setLoaded(true);
    });
    return () => { active = false; };
  }, []);
  return (
    <>
      {LoadedUnconnected && <LoadedUnconnected accounts={accounts} onChange={setUnconnected} />}
      <UsageBars accounts={accounts} unconnected={unconnected} />
    </>
  );
}
