// The personal Agents, a page at a time: what narrows them and their numbers are the server's, only the rows read so far live here. In
// the sidebar's own section, and on the page of all of them.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { t } from "../../i18n";
import { personalOrder, personalSessions, type AgentSession } from "../../lib/agents";
import { api, errorText } from "../../lib/api";
import { filterQuery, SessionList, validCounts, type ListCounts, type ListFilters } from "../../lib/session-list";
import { onShownHint } from "../../lib/shown-hints";
import { STATE_LABEL } from "../../lib/state-labels";
import { cx, Menu, useMenu } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { SESSION_LIST_METRICS as METRICS } from "../../ui/list-metrics";
import { ListError } from "../../ui/ListError";
import { SearchField } from "../../ui/SearchField";
import { StatusMark } from "../../ui/StatusMark";
import { ShowMoreRow } from "../SidebarSection";

const PATH = "/agents/sessions", EVENT = "agents", STATES = ["unread", "idle"] as const;
/** So many are found by looking: what narrows the list stands over a longer one only. */
const FEW = 12;
const identity = (s: AgentSession) => s.id;

function scrollParent(el: HTMLElement | null): HTMLElement | null {
  for (let p = el?.parentElement; p; p = p.parentElement) if (/auto|scroll/.test(getComputedStyle(p).overflowY)) return p;
  return null;
}

/** What is typed, once typing pauses. */
function useTyped(text: string): string {
  const [typed, setTyped] = useState("");
  useEffect(() => {
    const timer = setTimeout(() => setTyped(text.trim()), METRICS.searchDelay);
    return () => clearTimeout(timer);
  }, [text]);
  return typed;
}

/** How many there are in `scope`, read again after a hint; hints that come faster than `countsRefresh` share one read. The last
 *  answer stands until the next. Null while nothing narrows them: the root's own numbers are read with its rows. */
function useCounts(scope: ListFilters): { counts?: ListCounts; error?: string } | null {
  const path = Object.keys(scope).length ? `${PATH}?${filterQuery(scope)}` : "";
  const [read, setRead] = useState<{ counts?: ListCounts; error?: string }>({});
  useEffect(() => {
    if (!path) return;
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined, at = 0;
    const load = () => {
      timer = undefined;
      at = Date.now();
      void api<unknown>(path, { signal: abort.signal }).then((value) => {
        if (!validCounts(value)) throw new Error(t("paged-agents.invalid_page"));
        if (!abort.signal.aborted) setRead({ counts: value });
      }).catch((e) => { if (!abort.signal.aborted) setRead((was) => ({ ...was, error: errorText(e) })); });
    };
    load();
    const off = onShownHint(EVENT, () => { timer ??= setTimeout(load, Math.max(0, at + METRICS.countsRefresh - Date.now())); });
    return () => { abort.abort(); clearTimeout(timer); off(); };
  }, [path]);
  return path ? read : null;
}

export function PersonalAgentList({ renderRow }: { renderRow: (row: AgentSession) => ReactNode }) {
  const [query, setQuery] = useState(""), [source, setSource] = useState(""), [state, setState] = useState<typeof STATES[number] | "">(""), [account, setAccount] = useState("");
  const q = useTyped(query), provider = useTyped(source);
  const scope = useMemo((): ListFilters => ({ ...(q && { q }), ...(provider && { provider }), ...(account && { group: account }) }), [q, provider, account]);
  const filters = useMemo((): ListFilters => ({ ...scope, ...(state && { state }) }), [scope, state]), filtered = Object.keys(filters).length > 0;
  const [narrowed] = useState(() => new SessionList<AgentSession>(PATH, identity, personalOrder, undefined, undefined, { pageCounts: () => true }));
  const list = filtered ? narrowed : personalSessions;
  const page = useSyncExternalStore(list.subscribe, list.getSnapshot, list.getSnapshot);
  const all = useSyncExternalStore(personalSessions.subscribe, personalSessions.getSnapshot, personalSessions.getSnapshot);
  useEffect(() => { if (!personalSessions.getSnapshot().loaded) void personalSessions.load().catch(() => {}); }, []);
  useEffect(() => {
    if (!filtered) return;
    void narrowed.setFilters(filters).catch(() => {});
    return onShownHint(EVENT, () => narrowed.invalidate());
  }, [narrowed, filters, filtered]);
  useEffect(() => () => narrowed.reset(), [narrowed]);
  // without the state: every state's number stays to be gone to
  const scoped = useCounts(scope), kept = useRef<ListCounts | null>(null);
  const counts = scoped ? scoped.counts ?? kept.current : all.counts ?? kept.current;
  useEffect(() => { kept.current = counts; }, [counts]);
  const accounts = Object.keys(all.counts?.group ?? {}).filter(Boolean).sort((a, b) => a.localeCompare(b));

  const box = useRef<HTMLDivElement>(null), [margin, setMargin] = useState(0);
  const scroller = useCallback(() => scrollParent(box.current), []);
  const rows = page.rows;
  const virtual = useVirtualizer({ count: rows.length, getScrollElement: scroller, estimateSize: () => METRICS.estimate, getItemKey: (i) => identity(rows[i]!), overscan: METRICS.overscan, scrollMargin: margin });
  useLayoutEffect(() => {
    const el = box.current, parent = scroller();
    if (!el || !parent) return;
    const measure = () => setMargin(el.getBoundingClientRect().top - parent.getBoundingClientRect().top + parent.scrollTop);
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(parent);
    if (el.parentElement) ro.observe(el.parentElement);
    return () => ro.disconnect();
  }, [scroller, page.loaded]);
  const height = virtual.getTotalSize();
  // scrolled down to the last of them, the next ones come by themselves
  const drawn = virtual.getVirtualItems(), atEnd = (virtual.scrollOffset ?? 0) > 0 && drawn.at(-1)?.index === rows.length - 1;
  const more = page.hasMore && !page.loadingMore && !page.error;
  useEffect(() => { if (atEnd && more) void list.more().catch(() => {}); }, [list, atEnd, more]);
  // what went wrong is said until the retry has its answer
  const [retried, setRetried] = useState<string | null>(null), error = retried ?? page.error;
  const retry = () => { setRetried(page.error); void list.retry().catch(() => {}).finally(() => setRetried(null)); };
  return (
    <div data-paged-sessions="personal" data-loaded-sessions={rows.length} data-has-more={page.hasMore}>
      {(all.total > FEW || filtered || query || source) && <div className="space-y-2 px-1 pt-2 pb-2">
        <SearchField value={query} onChange={setQuery} placeholder={t("paged-agents.search")} />
        <div role="radiogroup" aria-label={t("sidebar.quick_filters")} className="flex flex-wrap gap-0.5">
          {(["", ...STATES.filter((s) => (counts?.state[s] ?? 0) > 0 || state === s)] as const).map((s) => {
            const on = state === s, n = s && counts ? counts.state[s] ?? 0 : undefined, name = s ? STATE_LABEL[s] : t("paged-agents.all");
            return (
              <button key={s} type="button" role="radio" aria-checked={on} aria-label={n === undefined ? name : `${name} ${n}`} onClick={() => setState(s)}
                className={cx("touch-hit flex h-6 items-center gap-1 rounded-full px-2 text-label whitespace-nowrap transition-[background-color,color,box-shadow] duration-(--dur-touch)", on ? "bg-surface font-medium text-ink shadow-btn" : "text-ink-2 hover:bg-hover hover:text-ink")}>
                {s && <StatusMark state={s} size="sm" />}{name}{n !== undefined && <span className="text-ink-3 tabular-nums">{n}</span>}
              </button>
            );
          })}
        </div>
        <div className="flex flex-wrap gap-1">
          {(accounts.length > 1 || account) && <AccountPick value={account} accounts={accounts} onChoose={setAccount} />}
          <SearchField value={source} onChange={setSource} placeholder={t("paged-agents.provider")} tone="inset" icon={false} className="min-w-0 flex-1" />
        </div>
        <p className="truncate text-label text-ink-3" data-session-total>{t("paged-agents.count", { count: page.total })}</p>
      </div>}
      {scoped?.error && !page.error && <p role="alert" className="px-2 text-label text-red">{scoped.error}</p>}
      <div ref={box} data-virtual-sessions className="relative" style={{ height }}>
        {drawn.map((item) => (
          <div key={item.key} ref={virtual.measureElement} data-index={item.index} data-session-row="" className="absolute top-0 left-0 w-full" style={{ transform: `translateY(${item.start - margin}px)` }}>{renderRow(rows[item.index]!)}</div>
        ))}
      </div>
      {/* a background refresh moves nothing: only a first read or a page someone asked for says Loading (#9215) */}
      {page.loading && (!page.loaded || page.loadingMore) && <p role="status" className="px-2 py-2 text-label text-ink-3">{t("sidebar.loading")}</p>}
      {error && <ListError text={error} onRetry={retry} retrying={retried !== null} />}
      {page.loaded && !page.loading && !page.error && !rows.length && <p className="px-2 py-2 text-label text-ink-3">{t("sidebar.no_match")}</p>}
      {more && <ShowMoreRow label={t("paged-agents.more")} onClick={() => void list.more().catch(() => {})} />}
    </div>
  );
}

function AccountPick({ value, accounts, onChoose }: { value: string; accounts: readonly string[]; onChoose: (account: string) => void }) {
  const menu = useMenu();
  return <>
    <button type="button" aria-label={t("paged-agents.account")} aria-haspopup="menu" aria-expanded={Boolean(menu.anchor)} onClick={menu.open}
      className="touch-hit flex h-6 min-w-0 items-center gap-1 rounded-full bg-inset px-2 text-label text-ink-2 shadow-hairline hover:bg-hover">
      <span className="min-w-0 truncate">{value || t("paged-agents.all_accounts")}</span><Icon name="chevron" size={11} className="shrink-0 text-ink-3" />
    </button>
    {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} items={["", ...accounts].map((a, i) => ({ key: a, label: a || t("paged-agents.all_accounts"), radio: true, checked: a === value, divider: i === 1, onSelect: () => onChoose(a) }))} />}
  </>;
}
