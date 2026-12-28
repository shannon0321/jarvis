import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, type RefObject } from "react";
import { t } from "../../i18n";
import { chatRowLocator, loadEarlierForSearch, untilStill } from "../../lib/chat-search";
import { navRailTicks, type NavRailSource, type NavRailTick, type RolloverBoundary } from "../../lib/nav-rail";
import { segmentKey, type HandoffRow } from "../../lib/rollover";
import type { Item } from "../../lib/types";
import { indexedNavTicks, USER_INPUT_PAGE_SIZE, userInputRevision, windowUserInputs, type UserInputPosition } from "../../lib/user-input-index";
import { toast } from "../../ui/atoms";
import { mountedChatRow } from "./chat-line-element";
import type { SeekInput } from "./transcript-range";
import { useUserInputs } from "./useUserInputs";

const NO_TICKS: NavRailTick[] = [];

type NavigationRow = Parameters<typeof chatRowLocator>[0][number] | HandoffRow;

function isHandoffRow(row: NavigationRow): row is HandoffRow {
  return "kind" in row && row.kind === "handoff";
}

function rolloverBoundaries(rows: readonly NavigationRow[]): RolloverBoundary[] {
  const out: RolloverBoundary[] = [];
  for (const row of rows) {
    if (isHandoffRow(row)) {
      out.push({ id: row.id, segment: row.snapshot?.to_segment || segmentKey(row.item.id), seq: row.item.seq });
    }
  }
  return out;
}

interface Options {
  mid: string;
  sid: string;
  scope: string;
  history?: string;
  rolloverID?: string;
  revealedSeq?: number;
  enabled: boolean;
  loading: boolean;
  loadingEarlier: boolean;
  error: string;
  items: Item[];
  liveItems: Item[];
  latestItems?: Item[];
  hasMore: boolean;
  hasLater?: boolean;
  loadLater?: () => Promise<symbol | undefined>;
  projectedPage?: symbol;
  rows: readonly NavigationRow[];
  scroller: RefObject<HTMLDivElement | null>;
  load: (waitForRetry: boolean) => Promise<symbol | undefined>;
  seekInput?: SeekInput;
  reload: () => void;
  mount: (id: string) => boolean;
  begin: () => void;
  land: (row: HTMLElement) => void;
  frame: () => Promise<void>;
  giveUpMs: number;
}

export function useChatNavigation(o: Options) {
  const { mid, sid, scope, history, enabled, loading, items, liveItems, rows } = o;
  const latest = o.latestItems ?? items;
  const seq = o.revealedSeq;
  const revision = useMemo(() => enabled ? userInputRevision(latest) : undefined, [enabled, latest]);
  const complete = useUserInputs(mid, sid, history, o.rolloverID ? `${o.rolloverID}/${revision ?? ""}` : revision, enabled && !loading, o.reload);
  const liveFrom = liveItems === items ? 0 : liveItems[0]?.seq ?? Infinity;
  const index = useMemo(() => {
    if (!complete) return null;
    if (complete.logical_segments || !liveFrom) return windowUserInputs(complete, seq);
    const inputs = complete.inputs.filter((input) => input.seq >= liveFrom);
    return windowUserInputs({ ...complete, inputs, total: inputs.length }, seq);
  }, [complete, liveFrom, seq]);
  const locator = useMemo(() => chatRowLocator(rows), [rows]);
  const ticks = useMemo(() => {
    if (!enabled) return NO_TICKS;
    const boundaries = rolloverBoundaries(rows);
    if (index) return indexedNavTicks(index, locator, liveItems, boundaries);
    const rowByLine = new Map(locator.rows.map((row) => [row.line.id, row.id]));
    const loaded = navRailTicks(locator.rows.map((row) => row.line), boundaries, !o.hasMore).map((tick) => {
      const id = rowByLine.get(tick.id);
      return !id || id === tick.id ? tick : { ...tick, id, lineId: id };
    });
    return seq === undefined ? loaded.slice(-USER_INPUT_PAGE_SIZE) : loaded;
  }, [enabled, index, locator, liveItems, seq, o.hasMore, rows]);

  const current = useRef({ options: o, locator });
  const running = useRef<AbortController | null>(null);
  const projected = useRef(new Set<() => void>());
  const navigation = useRef<AbortController>(null!);
  // The transcript releases its in-flight page in an effect. Observe the new rows after that release and after
  // the scroll anchor's layout effect, so the next read uses the new cursor and the restored scroll position.
  useEffect(() => {
    current.current = { options: o, locator };
    for (const check of projected.current) check();
  });
  useLayoutEffect(() => {
    const controller = new AbortController();
    navigation.current = controller;
    return () => controller.abort();
  }, [scope]);
  useLayoutEffect(() => () => running.current?.abort(), [scope, enabled]);

  const waitForProjection = useCallback((page: symbol, signal: AbortSignal, reached: () => boolean) =>
    new Promise<void>((resolve) => {
      const check = () => {
        if (!signal.aborted && current.current.options.projectedPage !== page && !reached()) return;
        projected.current.delete(check);
        signal.removeEventListener("abort", check);
        resolve();
      };
      projected.current.add(check);
      signal.addEventListener("abort", check, { once: true });
      check();
    }), []);

  const readPage = useCallback(async (waitForRetry: boolean, signal: AbortSignal) => {
    const before = current.current.options;
    const first = before.items[0]?.seq ?? Infinity;
    const page = await before.load(waitForRetry);
    if (!page || signal.aborted) return page;
    await waitForProjection(page, signal, () => {
      const { items, projectedPage } = current.current.options;
      return projectedPage !== before.projectedPage && (items[0]?.seq ?? Infinity) < first;
    });
    return page;
  }, [waitForProjection]);

  const searchEarlier = useCallback((onPage: (n: number) => void, stopped: () => boolean) => {
    const { signal } = navigation.current;
    return loadEarlierForSearch({
      onPage, stopped: () => signal.aborted || stopped(), get: () => current.current.options,
      load: async () => {
        const page = await readPage(false, signal);
        // A failed or empty read has no receipt. The transcript still publishes its error or end-of-history state.
        if (!page && !signal.aborted) {
          await current.current.options.frame();
          await current.current.options.frame();
        }
      },
    });
  }, [readPage]);

  /** Opens the window around a place that is not loaded, and waits for its rows. Undefined where the hub cannot. */
  const openAround = useCallback((target: UserInputPosition, history: string | undefined, signal: AbortSignal, drawn: () => boolean) => {
    const { seekInput, liveItems, hasMore, hasLater } = current.current.options;
    const above = hasMore && target.seq < (liveItems[0]?.seq ?? Infinity);
    const below = hasLater && target.seq > (liveItems.at(-1)?.seq ?? Infinity);
    if (!seekInput || !history || !above && !below) return;
    return seekInput({ ...target, history }, signal).then(async (receipt) => {
      if (typeof receipt === "symbol") await waitForProjection(receipt, signal, drawn);
      return signal.aborted ? "cancelled" : receipt;
    });
  }, [waitForProjection]);

  /** Opens the chat around one message, however far up it is. False: it is read back to page by page. */
  const openMessage = useCallback(async ({ id, seq }: Item) => {
    const { history, begin } = current.current.options;
    const opening = openAround({ id, seq }, history, navigation.current.signal, () => Boolean(
      id ? current.current.locator.item(current.current.options.items, id)
        : current.current.options.items.some((item) => item.seq === seq || Boolean(item.fold && item.seq <= seq && seq <= item.fold.through_seq)),
    ));
    if (!opening) return false;
    begin();
    return typeof await opening === "symbol";
  }, [openAround]);

  const select = useCallback(async (id: string) => {
    running.current?.abort();
    const { signal } = running.current = new AbortController();
    const target = index?.inputs.find((input) => `seg:${input.id}` === id);
    current.current.options.begin();
    const rowId = () => target ? current.current.locator.input(target.id)?.id : id;

    if (target && !rowId()) {
      const opening = openAround(target, index?.history, signal, () => Boolean(rowId()));
      const receipt = opening ? await opening : "fallback";
      if (receipt === "cancelled") return;
      if (receipt === "failed") {
        toast(t("chat-navrail.target_failed"), "error");
        return;
      }
      if (receipt === "fallback") {
        while (!signal.aborted && !rowId()) {
          const before = current.current.options;
          const last = before.liveItems.at(-1)?.seq ?? 0;
          if (target.seq > last && before.hasLater && before.loadLater) {
            const page = await before.loadLater();
            if (!page || signal.aborted) break;
            await waitForProjection(page, signal, () => (current.current.options.liveItems.at(-1)?.seq ?? 0) > last);
            if ((current.current.options.liveItems.at(-1)?.seq ?? 0) <= last) break;
          } else {
            const first = before.liveItems[0]?.seq ?? Infinity;
            if (!before.hasMore || target.seq >= first) break;
            const page = await readPage(true, signal);
            if (!page || (current.current.options.liveItems[0]?.seq ?? Infinity) >= first) break;
          }
        }
      }
    }
    if (signal.aborted) return;
    const { scroller, mount, frame, giveUpMs, land } = current.current.options;
    const locate = () => {
      const id = rowId();
      return id && scroller.current ? mountedChatRow(scroller.current, id) : null;
    };
    const mounted = locate();
    if (mounted) { land(mounted); return; }
    const owner = rowId();
    if (owner && mount(owner)) {
      await untilStill({
        frame, now: () => performance.now(), cancelled: () => signal.aborted, giveUpMs,
        locate: () => {
          const row = locate();
          return row ? { y: row.getBoundingClientRect().top, value: row } : null;
        },
      });
      if (signal.aborted) return;
      const row = locate();
      if (row) { land(row); return; }
    }
    toast(t("chat-navrail.target_failed"), "error");
  }, [index, openAround, readPage, waitForProjection]);
  const source = useMemo<NavRailSource>(() => ({ ticks, total: index?.total, select }), [ticks, index?.total, select]);
  const locateItem = useCallback((items: Item[], id: string) => current.current.locator.item(items, id), []);
  return { source, locateItem, openMessage, searchEarlier };
}
