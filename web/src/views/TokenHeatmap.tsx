// The usage popover's token heatmap: every computer's tokens a day over the last year (GET /api/v1/usage/days, summed by the
// manager in the owner's zone), a week a column with Monday on top as GitHub draws commits, in four orange steps ranked
// as the token calendar ranks them (lib/usage-history.ts) and the neutral step for a day without tokens. Hovering,
// focusing or tapping a day shows its date, its total and its four kinds; the arrow keys move between days. It comes
// with the popover's chunk: the first screen does not wait for it.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { formatDate, formatNumber, t } from "../i18n";
import { tRich } from "../i18n/rich";
import { ApiError } from "../lib/api";
import { calendarLayout, dayTotal, fetchUsageDays, hasDailyUsage, lastDays, weeksThatFit, type UsageDay, type UsageDays } from "../lib/usage-history";
import { ListError } from "../ui/ListError";
import { createTooltipController, TooltipRoot, UiTooltipContent } from "../ui/UiTooltip";

/** A year of weeks; the grid draws the newest that fit. */
const READ_DAYS = 53 * 7;
const CELL = 12;
const GAP = 3;
const RADIUS = 2.5;
/** Each step's fill (styles.css): 0 a day without tokens, 1 to 4 more and more of them. */
const HEAT = ["var(--heat-0)", "var(--heat-1)", "var(--heat-2)", "var(--heat-3)", "var(--heat-4)"];

const short = (n: number) => formatNumber(n, { notation: "compact", maximumSignificantDigits: 3 });
const utc = (date: string) => new Date(`${date}T00:00:00Z`);
// the hub's days are calendar days of the owner's zone: read as they are, whatever the browser's zone
const dayName = (date: string) => formatDate(utc(date), { year: "numeric", month: "short", day: "numeric", weekday: "short", timeZone: "UTC" });

/** What a day says: its date, its total and its four kinds (a day the hub did not list has none). */
function dayDetail(date: string, day: UsageDay | undefined) {
  const d = day ?? { date };
  return {
    day: dayName(date),
    tokens: short(dayTotal(d)),
    kinds: t("tokencalendar.kinds", { input: short(d.in ?? 0), output: short(d.out ?? 0), write: short(d.cache_write ?? 0), read: short(d.cache_read ?? 0) }),
  };
}

type Read = { usage: UsageDays } | { error: unknown } | null;

/** The year's days, read on mount, again when the tab comes back to the front, and on Retry. A failed read keeps the
 *  days already shown. */
function useYear(): [Read, () => void] {
  const [read, setRead] = useState<Read>(null);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let live = true;
    const load = () =>
      fetchUsageDays(READ_DAYS).then(
        (usage) => live && setRead({ usage }),
        (error: unknown) => live && setRead((was) => (was && "usage" in was ? was : { error })),
      );
    void load();
    const onVisible = () => document.visibilityState === "visible" && void load();
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      live = false;
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [attempt]);
  const retry = useCallback(() => {
    setRead(null);
    setAttempt((n) => n + 1);
  }, []);
  return [read, retry];
}

export function TokenHeatmap() {
  const [read, retry] = useYear();
  // a hub from before the route: no section
  if (read && "error" in read && read.error instanceof ApiError && (read.error.status === 404 || read.error.status === 405)) return null;
  const usage = read && "usage" in read ? read.usage : null;
  return (
    <section data-token-heatmap className="border-t border-line/60 px-4 py-3">
      <div className="mb-2.5 flex flex-wrap items-baseline gap-x-2">
        <h2 className="text-meta font-medium text-ink">{t("tokencalendar.title")}</h2>
        {usage && (
          <span className="text-label text-ink-3 tabular-nums">
            {tRich("tokencalendar.line", {
              today: <b className="font-medium text-ink-2">{short(lastDays(usage.days, 1))}</b>,
              month: <b className="font-medium text-ink-2">{short(lastDays(usage.days, 30))}</b>,
            })}
          </span>
        )}
      </div>
      <div>
        {usage ? <HeatGrid usage={usage} /> : read ? <ListError text={t("tokencalendar.read_failed")} onRetry={retry} /> : <p role="status" className="text-label text-ink-3">{t("common.loading")}</p>}
      </div>
    </section>
  );
}

function HeatGrid({ usage }: { usage: UsageDays }) {
  const [width, setWidth] = useState(0);
  const [active, setActive] = useState<string | null>(null);
  const grid = useRef<HTMLDivElement>(null);
  // the squares' room, measured where they are drawn: a narrower page shows fewer weeks
  const measure = useCallback((el: HTMLDivElement | null) => {
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => setWidth(e.contentRect.width));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const weeks = weeksThatFit(width, CELL, GAP);
  const layout = useMemo(() => calendarLayout(usage.days, weeks), [usage, weeks]);
  const byDate = useMemo(() => new Map(usage.days.map((d) => [d.date, d])), [usage]);
  const shown = useMemo(() => layout.columns.flat().flatMap((c) => (c.date ? [c.date] : [])), [layout]);
  const weekdays = useMemo(() => [0, 2, 4].map((r) => ({ r, name: formatDate(Date.UTC(2024, 0, 1 + r), { weekday: "narrow", timeZone: "UTC" }) })), []);
  const [tip] = useState(() => createTooltipController<string>());
  // one tooltip for every square, over the day shown
  useEffect(() => {
    const cell = active && grid.current?.querySelector<HTMLElement>(`[data-day="${active}"]`);
    if (cell) void tip.open({ payload: active, anchor: cell });
    else tip.close();
  }, [active, tip, layout]);
  // a tap shows a day until a tap elsewhere (a finger leaves no pointer over the square)
  useEffect(() => {
    if (!active) return;
    const away = (e: PointerEvent) => e.target instanceof Node && !grid.current?.contains(e.target) && setActive(null);
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, [active]);
  const step = CELL + GAP;
  const dayAt = (target: EventTarget) => (target instanceof Element ? target.closest<HTMLElement>("[data-day]")?.dataset.day ?? null : null);
  const move = (by: number) => {
    const at = active ? shown.indexOf(active) : shown.length;
    setActive(shown[Math.min(shown.length - 1, Math.max(0, at + by))] ?? null);
  };
  const said = active ? dayDetail(active, byDate.get(active)) : null;

  return (
    <div className="text-left">
      <div className="flex gap-1 text-submeta text-ink-3">
        <div aria-hidden style={{ display: "grid", gridTemplateRows: `${CELL + 13}px repeat(7, ${CELL}px)`, rowGap: GAP }}>
          <span />
          {Array.from({ length: 7 }, (_, r) => (
            <span key={r} style={{ lineHeight: `${CELL}px` }}>{weekdays.find((w) => w.r === r)?.name ?? ""}</span>
          ))}
        </div>
        <div ref={measure} className="min-w-0 flex-1">
          <div aria-hidden style={{ position: "relative", height: CELL + 13 }}>
            {layout.months.map((m) => (
              <span key={m.column} style={{ position: "absolute", left: m.column * step, whiteSpace: "nowrap" }}>
                {formatDate(utc(m.first), { month: "short", timeZone: "UTC" })}
              </span>
            ))}
          </div>
          <div
            ref={grid}
            role="group"
            tabIndex={0}
            aria-label={t("tokencalendar.grid")}
            data-heat-grid
            className="focus-ring w-max rounded-chip"
            onPointerOver={(e) => {
              const day = dayAt(e.target);
              if (day) setActive(day);
            }}
            onPointerLeave={(e) => e.pointerType !== "touch" && setActive(null)}
            // from the keyboard, today first; a square just pointed at stays
            onFocus={(e) => e.target === e.currentTarget && setActive((day) => day ?? shown[shown.length - 1] ?? null)}
            onBlur={() => setActive(null)}
            onKeyDown={(e) => {
              const by = { ArrowUp: -1, ArrowDown: 1, ArrowLeft: -7, ArrowRight: 7 }[e.key];
              if (by) {
                e.preventDefault();
                move(by);
              } else if (e.key === "Escape") setActive(null);
            }}
            style={{ display: "grid", gridAutoFlow: "column", gridTemplateRows: `repeat(7, ${CELL}px)`, gridAutoColumns: `${CELL}px`, gap: GAP }}
          >
            {layout.columns.map((column, c) =>
              column.map((cell, r) =>
                cell.date === null ? (
                  <span key={`${c}-${r}`} />
                ) : (
                  <span
                    key={cell.date}
                    data-day={cell.date}
                    data-level={cell.level}
                    style={{
                      background: HEAT[cell.level] ?? HEAT[0],
                      borderRadius: RADIUS,
                      boxShadow: cell.date === active
                        ? "0 0 0 1px var(--surface), 0 0 0 2.5px var(--ink)"
                        : layout.today && layout.today[0] === c && layout.today[1] === r ? "inset 0 0 0 1.5px var(--ink-3)" : undefined,
                    }}
                  />
                ),
              ),
            )}
          </div>
        </div>
      </div>
      <div className="mt-2.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-label text-ink-3">
        {!hasDailyUsage(usage) && <span data-heat-none className="mr-auto">{t("tokencalendar.none")}</span>}
        <span aria-hidden className="ml-auto flex items-center gap-1" data-heat-legend>
          {t("tokencalendar.less")}
          {HEAT.map((fill) => <span key={fill} style={{ width: CELL, height: CELL, borderRadius: RADIUS, background: fill }} />)}
          {t("tokencalendar.more")}
        </span>
      </div>
      {/* the day shown, for a screen reader: the tooltip draws the same words */}
      <span className="sr-only" aria-live="polite" data-heat-said>
        {said ? `${t("tokencalendar.read_day", { day: said.day, tokens: said.tokens })} ${said.kinds}` : ""}
      </span>
      <TooltipRoot controller={tip} delay={0}>
        <UiTooltipContent side="top" sideOffset={6}>
          {(state) => {
            if (typeof state.payload !== "string") return null;
            const d = dayDetail(state.payload, byDate.get(state.payload));
            return (
              <span className="block tabular-nums">
                <span className="block">{tRich("tokencalendar.day_line", { day: d.day, tokens: <b className="font-semibold">{d.tokens}</b> })}</span>
                <span className="block font-normal opacity-80">{d.kinds}</span>
              </span>
            );
          }}
        </UiTooltipContent>
      </TooltipRoot>
    </div>
  );
}
