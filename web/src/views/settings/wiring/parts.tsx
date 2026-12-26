// The pieces every section of Settings › Wiring is made of: a read with its retry, a row that opens in place, the pager
// and the filter chips.
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type TransitionEvent } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import type { WiringList } from "../../../lib/types";
import { Button, Collapse, cx, Loading } from "../../../ui/atoms";
import { Chevron } from "../../../ui/icons/IconTurn";
import { Group, Row } from "../SettingsParts";

/** Per-page SWR cache owned by WiringPage; cleared on refresh/mutations and dropped when the page unmounts. */
export const WiringCache = createContext<Map<string, unknown> | null>(null);

/** Clears the page's SWR cache after a mutation so other tabs, roles and re-opened rows never read stale data. */
export function useClearCache() {
  const cache = useContext(WiringCache);
  return useCallback(() => { cache?.clear(); }, [cache]);
}

/** Max time a newly opened row or fold waits at 0fr for its first read before opening with a loader. */
const OPEN_HOLD_MS = 120;
/** Delay before an empty wait shows a spinner so fast reads (<=160ms) never flash one. */
const LOADER_DELAY_MS = 160;
/** Delay before a stale role or filter list gently dims while a slow read is still in flight. */
export const STALE_DIM_MS = 150;

/** Coordination between an enclosing height-held panel or Opening and the reads inside it. */
export type WaitCtx = {
  register: () => () => void;
  /** True only when an enclosing Opening hit the 120ms cap and opened before its async body arrived. */
  openedBeforeReady: boolean;
};
export const WaitContext = createContext<WaitCtx | null>(null);

function useWaiting() {
  const count = useRef(0);
  const [pending, setPending] = useState(false);
  const register = useCallback(() => {
    count.current++;
    setPending(true);
    return () => { if (--count.current === 0) setPending(false); };
  }, []);
  return { count, pending, register };
}

/** Holds the outgoing panel height across a cold switch so the page never collapses to a loader and jumps back. */
export function useHeld() {
  const box = useRef<HTMLDivElement>(null);
  const waiting = useWaiting();
  const [floor, setFloor] = useState(0);
  useLayoutEffect(() => {
    if (floor && waiting.count.current === 0) setFloor(0);
  }, [floor, waiting.pending]);
  const hold = useCallback(() => setFloor(box.current?.offsetHeight ?? 0), []);
  const wait = useMemo<WaitCtx>(() => ({ register: waiting.register, openedBeforeReady: false }), [waiting.register]);
  return { box, style: floor ? { minHeight: floor } : undefined, hold, wait };
}

/** Returns true only after `on` has remained true for `ms`, resetting immediately when `on` clears. */
export function useDelayed(on: boolean, ms: number) {
  const [shown, setShown] = useState(false);
  if (!on && shown) setShown(false);
  useEffect(() => {
    if (!on) return;
    const id = setTimeout(() => setShown(true), ms);
    return () => clearTimeout(id);
  }, [on, ms]);
  return on && shown;
}

/** Reads with `read` when `key` or `refresh` changes or on reload(); seeds synchronously from the page's SWR cache when
 *  available, keeps prior data visible during uncached switches, and revalidates in the background. */
export function useRead<T>(key: string, read: (signal: AbortSignal) => Promise<T>, refresh = 0) {
  const cache = useContext(WiringCache);
  const versions = useRef(0);
  const [got, setGot] = useState<{ key: string; data: T; version: number } | null>(() => {
    const hit = cache?.get(key) as T | undefined;
    return hit !== undefined ? { key, data: hit, version: ++versions.current } : null;
  });
  const [error, setError] = useState("");
  const [localTurn, setLocalTurn] = useState(0);
  const [prevKey, setPrevKey] = useState(key);
  if (prevKey !== key) {
    setPrevKey(key);
    const hit = cache?.get(key) as T | undefined;
    if (hit !== undefined) {
      setGot({ key, data: hit, version: ++versions.current });
      setError("");
    }
  }
  const reading = useRef(read);
  reading.current = read;
  const wait = useContext(WaitContext);
  const nothing = got === null && !error;
  useLayoutEffect(() => (nothing ? wait?.register() : undefined), [nothing, wait]);
  useEffect(() => {
    const controller = new AbortController();
    reading.current(controller.signal).then(
      (data) => {
        if (controller.signal.aborted) return;
        cache?.set(key, data);
        setGot({ key, data, version: ++versions.current });
        setError("");
      },
      (e: unknown) => { if (!controller.signal.aborted) setError(errorText(e)); },
    );
    return () => controller.abort();
  }, [key, refresh, localTurn, cache]);
  const reload = useCallback(() => {
    cache?.clear();
    setLocalTurn((n) => n + 1);
  }, [cache]);
  return {
    data: got?.data ?? null,
    version: got?.version ?? 0,
    stale: got !== null && got.key !== key,
    error,
    reload,
  };
}

/** What stands in a section's place before it is read, and when it could not be. Errors show immediately; the loading
 *  spinner waits 160ms so normal reads never flash it. */
export function Unread({ error, onRetry, reserve = false, delay = LOADER_DELAY_MS }: { error: string; onRetry: () => void; reserve?: boolean; delay?: number }) {
  const showLoader = useDelayed(!error, delay);
  if (!error) return showLoader ? <Loading /> : reserve ? <div style={{ minHeight: 20 }} /> : null;
  return (
    <Group anchor="wiring-failed">
      <Row label={<span className="font-normal text-ink-2">{t("wiring.load_failed")}</span>} hint={error} wrapHint>
        <Button size="sm" icon="retry" onClick={onRetry}>{t("wiring.reload")}</Button>
      </Row>
    </Group>
  );
}

/** Async content inside an OpenRow or Folded: renders directly on fast/cached opens (single outer glide, no double
 *  easing), and glides in via an inner Collapse only when the outer fold opened at the 120ms cap before data arrived. */
export function LateBody({ ready, error, onRetry, unreadClassName, children }: {
  ready: boolean; error: string; onRetry: () => void; unreadClassName?: string; children: ReactNode;
}) {
  const openedBeforeReady = useContext(WaitContext)?.openedBeforeReady === true;
  if (!openedBeforeReady) {
    if (!ready) {
      return unreadClassName
        ? <div className={unreadClassName}><Unread error={error} onRetry={onRetry} reserve /></div>
        : <Unread error={error} onRetry={onRetry} reserve />;
    }
    return <>{children}</>;
  }
  return (
    <div>
      <Collapse open={!ready} lazy>
        <div className={unreadClassName}><Unread error={error} onRetry={onRetry} reserve delay={LOADER_DELAY_MS - OPEN_HOLD_MS} /></div>
      </Collapse>
      <Collapse open={ready} lazy>
        {ready && children}
      </Collapse>
    </div>
  );
}

/** Words in a row joined by dots; a short one is never broken across lines. Nothing when there are none. */
export function dotted(items: (string | 0 | false | undefined)[]): ReactNode {
  const shown = items.filter((item): item is string => Boolean(item));
  if (shown.length === 0) return undefined;
  return shown.map((item, i) => (
    <span key={i}>{i > 0 && "\u00a0· "}<span className={item.length <= 24 ? "whitespace-nowrap" : undefined}>{item}</span></span>
  ));
}

/** The list stands on a fold's card, so it draws none of its own. */
const InFold = createContext(false);

/** A list's card. */
export function Rows({ children, label }: { children: ReactNode; label: string }) {
  const inFold = useContext(InFold);
  return <ul aria-label={label} className={cx("divide-y divide-line", !inFold && "overflow-hidden rounded-card bg-surface shadow-card")}>{children}</ul>;
}

/** One row: its words in a button that opens what is under it, and a control of its own at its end. A row without one
 *  in a list that has them (`inset`) keeps its chevron in line with theirs. */
export function OpenRow({ id, open, onToggle, lead, title, chips, sub, trailing, inset, muted, children }: {
  id: string; open: boolean; onToggle: () => void; lead?: ReactNode; title: ReactNode; chips?: ReactNode; sub?: ReactNode;
  trailing?: ReactNode; inset?: boolean; muted?: boolean; children: ReactNode;
}) {
  return (
    <li data-wiring-row={id}>
      <div className="flex min-w-0 items-center">
        <button type="button" aria-expanded={open} onClick={onToggle}
          className="flex min-h-11 min-w-0 flex-1 items-center gap-2.5 px-4 py-2 text-left transition-colors duration-(--dur-touch) hover:bg-hover active:bg-hover-2 focus-ring-inset">
          {lead !== undefined && <span className="flex w-3 shrink-0 justify-center">{lead}</span>}
          <span className="min-w-0 flex-1">
            <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
              <span className={cx("min-w-0 max-w-full truncate text-meta font-medium", muted ? "text-ink-3" : "text-ink")}>{title}</span>
              {chips}
            </span>
            {sub && <span className="mt-0.5 line-clamp-2 text-label text-ink-3">{sub}</span>}
          </span>
          <Chevron open={open} from="down" size={12} className="shrink-0 text-ink-3" />
          {!trailing && inset && <span aria-hidden="true" className="w-11 shrink-0" />}
        </button>
        {trailing && <span className="flex shrink-0 items-center pr-4">{trailing}</span>}
      </div>
      <Opening open={open}>
        <div className="flex flex-col gap-3 border-t border-line px-4 py-3 text-label text-ink-2">{children}</div>
      </Opening>
    </li>
  );
}

/** What opens brings its content with it (DESIGN_SYSTEM 2.7): mounts immediately at 0fr on press, waits up to 120ms
 *  for fast/cached reads so the outer Collapse glides once at full height, and opens at 120ms on slow reads so inner
 *  LateBody can smoothly glide late lists in. */
function Opening({ open, children }: { open: boolean; children: ReactNode }) {
  const { count, pending, register } = useWaiting();
  const [wasOpen, setWasOpen] = useState(open);
  const [closing, setClosing] = useState(false);
  const [gate, setGate] = useState<"idle" | "holding" | "ready" | "late">(open ? "ready" : "idle");

  if (wasOpen !== open) {
    setWasOpen(open);
    if (open) {
      setClosing(false);
      setGate(closing ? "ready" : "holding");
    } else {
      setClosing(gate !== "idle");
      if (gate === "holding") setGate("idle");
    }
  }

  useEffect(() => {
    if (!closing) return;
    const id = setTimeout(() => {
      setClosing(false);
      setGate("idle");
    }, 450);
    return () => clearTimeout(id);
  }, [closing]);

  useEffect(() => {
    if (!open || gate !== "holding") return;
    if (count.current === 0) {
      const frame = requestAnimationFrame(() => setGate("ready"));
      return () => cancelAnimationFrame(frame);
    }
    const late = setTimeout(() => setGate("late"), OPEN_HOLD_MS);
    return () => clearTimeout(late);
  }, [open, gate, pending]);

  const mounted = open || closing;
  const outerOpen = open && (gate === "ready" || gate === "late");
  const openedBeforeReady = gate === "late";
  const wait = useMemo<WaitCtx>(() => ({ register, openedBeforeReady }), [register, openedBeforeReady]);

  const onEnd = (e: TransitionEvent<HTMLDivElement>) => {
    if (!open && closing && e.propertyName === "grid-template-rows" && (e.target as HTMLElement).parentElement === e.currentTarget) {
      setClosing(false);
      setGate("idle");
    }
  };

  return (
    <div onTransitionEnd={onEnd}>
      <Collapse open={outerOpen}>
        {mounted && <WaitContext.Provider value={wait}>{children}</WaitContext.Provider>}
      </Collapse>
    </div>
  );
}

/** The switched-off rows of a list, folded away under it; `children` is drawn once it is opened. */
export function Folded({ count, children }: { count: number; children: ReactNode }) {
  const [shown, setShown] = useState(false);
  if (count === 0) return null;
  return (
    <div data-wiring-folded="" className="mt-3 overflow-hidden rounded-card bg-surface shadow-card">
      <button type="button" aria-expanded={shown} onClick={() => setShown((s) => !s)}
        className="flex min-h-10 w-full items-center gap-2.5 px-4 py-2 text-left text-meta text-ink-3 transition-colors duration-(--dur-touch) hover:bg-hover active:bg-hover-2 focus-ring-inset pointer-coarse:min-h-11">
        <span className="flex-1">{t("wiring.inactive", { count })}</span>
        <Chevron open={shown} from="down" size={12} className="shrink-0" />
      </button>
      <Opening open={shown}>
        <div className="border-t border-line"><InFold.Provider value>{children}</InFold.Provider></div>
      </Opening>
    </div>
  );
}

/** A word on a flat ground; `tone` colours only the word. */
export function Chip({ children, tone }: { children: ReactNode; tone?: "attention" | "red" }) {
  return (
    <span className={cx("inline-flex h-5.5 shrink-0 items-center rounded-chip bg-field px-2 text-label",
      tone === "attention" ? "text-attention" : tone === "red" ? "text-red" : "text-ink-3")}>
      {children}
    </span>
  );
}

/** A fact of an opened row: its name, then it. */
export function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 gap-3">
      <dt className="w-20 shrink-0 text-ink-3">{name}</dt>
      <dd className="min-w-0 flex-1 break-words text-ink">{children}</dd>
    </div>
  );
}

/** The pages of a list longer than one: nothing for a shorter one. `folded`: the pages of its switched-off rows. */
export function Pager({ list, folded, onPage }: { list: Pick<WiringList, "page" | "total_pages" | "counts">; folded?: boolean; onPage: (page: number) => void }) {
  if (list.total_pages <= 1) return null;
  return (
    <div data-wiring-pages className={folded ? "flex items-center gap-2 border-t border-line px-4 py-2" : "mt-2 flex items-center gap-2"}>
      <span className="min-w-0 flex-1 text-label text-ink-3 tabular-nums">
        {t("wiring.page_status", { page: list.page, pages: list.total_pages, count: folded ? list.counts.inactive : list.counts.total - list.counts.inactive })}
      </span>
      <Button size="sm" disabled={list.page === 1} onClick={() => onPage(list.page - 1)}>{t("wiring.previous")}</Button>
      <Button size="sm" disabled={list.page === list.total_pages} onClick={() => onPage(list.page + 1)}>{t("wiring.next")}</Button>
    </div>
  );
}

/** Inline transition for filter chips so bg-accent-tint and shadow-btn animate together with zero new CSS rules. */
export const CHIP_STYLE = {
  transitionProperty: "color, background-color, box-shadow",
  transitionTimingFunction: "var(--ease-out-strong)",
} as const;

/** A filter's chip, and the look of any button that stands in a row of them. */
export const chipClass = (on: boolean) => cx(
  "touch-hit inline-flex h-7 shrink-0 items-center gap-1.5 rounded-control px-2.5 text-meta whitespace-nowrap duration-(--dur-state) motion-reduce:transition-none pointer-coarse:h-9",
  on ? "bg-accent-tint text-ink shadow-btn" : "text-ink-2 hover:bg-hover hover:text-ink active:bg-hover-2",
);

/** Choices, on as many rows as they need: none is cut off at the edge of a phone. */
export function Chips<K extends string>({ label, items, value, onPick, trailing }: {
  label: string; items: { key: K; label: string; count?: number }[]; value: K; onPick: (key: K) => void; trailing?: ReactNode;
}) {
  return (
    <div role="group" aria-label={label} className="flex max-w-full min-w-0 flex-wrap items-center gap-x-1 gap-y-1.5">
      {items.map((item) => (
        <button key={item.key} type="button" aria-pressed={value === item.key} onClick={() => onPick(item.key)} className={chipClass(value === item.key)} style={CHIP_STYLE}>
          {item.label}
          {item.count !== undefined && <span className="text-label text-ink-3 tabular-nums">{item.count}</span>}
        </button>
      ))}
      {trailing}
    </div>
  );
}
