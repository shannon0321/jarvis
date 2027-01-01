// "Search in chat" (the chat's ⋯ menu, Android ChatSearchScreen, parity N26): searches what is loaded of the chat (words,
// quoted contexts, thoughts, tool names, tool input and output, system events; the work the hub folded too, fetched while
// the panel is open), the hits by category with the match marked; picking one (a press, or ↑/↓ and Enter in the field)
// closes the panel and goes to it (ChatView).
// "Load earlier and keep searching" pages back through the history, up to 20 pages a go.
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { hanLang } from "../../lib/fonts";
import type { ChatSearchHit, ChatSearchResults, SearchCategory } from "../../lib/chat-search";
import { groupHits, searchChat, snippetParts } from "../../lib/chat-search-match";
import type { Item } from "../../lib/types";
import { t } from "../../i18n";
import { Button, cx, Dialog, IconButton, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Empty } from "../assistant/parts";
import { composing } from "../../lib/send-history";
import type { FoldSearch } from "./useFoldSearch";

/** The wait after the last key before searching (Android's 200 ms). */
const SETTLE_MS = 200;

const CATEGORY: Record<SearchCategory, string> = {
  text: "chat-chatsearch.category_text",
  quoted: "chat-chatsearch.category_quoted",
  thinking: "chat-chatsearch.category_thinking",
  tool_name: "chat-chatsearch.category_tool_name",
  tool_input: "chat-chatsearch.category_tool_input",
  tool_output: "chat-chatsearch.category_tool_output",
  event: "chat-chatsearch.category_event",
};

const NO_RESULTS: ChatSearchResults = { hits: [], truncated: false };

/** How a run of "Load earlier" ended: null reached the start; a string says why it stopped. */
export type LoadOutcome = string | null;

export function ChatSearch({
  open,
  query,
  onQuery,
  items,
  folds,
  rounds,
  hasMore,
  loadScope,
  onLoadEarlier,
  onPick,
  onClose,
}: {
  open: boolean;
  query: string;
  onQuery: (q: string) => void;
  items: Item[];
  folds?: FoldSearch;
  /** Exchanges loaded so far. */
  rounds: number;
  hasMore: boolean;
  loadScope?: string;
  /** Pages back (up to 20) until the start, an error or `stop()`; `onPage` counts the pages in. */
  onLoadEarlier: (onPage: (n: number) => void, stopped: () => boolean) => Promise<LoadOutcome>;
  onPick: (hit: ChatSearchHit) => void;
  onClose: () => void;
}) {
  const [applied, setApplied] = useState(query);
  useEffect(() => {
    const id = window.setTimeout(() => setApplied(query), SETTLE_MS);
    return () => clearTimeout(id);
  }, [query]);
  const searching = applied !== query;
  // only while the panel shows: the query stays after a pick, and the chat keeps changing under it
  const results = useMemo(() => (open ? searchChat(items, applied) : NO_RESULTS), [open, items, applied]);
  // the hits as they are listed, by category. Each is known by its item, category and which of them it is there, so
  // that more of the chat arriving keeps the chosen one
  const groups = useMemo(() => {
    const seen = new Map<string, number>();
    let index = 0;
    return groupHits(results.hits).map(([category, hits]) => ({
      category,
      rows: hits.map((hit) => {
        const base = `${category}/${hit.itemId}`, nth = seen.get(base) ?? 0;
        seen.set(base, nth + 1);
        return { key: `${base}/${nth}`, hit, index: index++ };
      }),
    }));
  }, [results.hits]);
  const listed = useMemo(() => groups.flatMap((g) => g.rows), [groups]);
  // the hit Enter goes to: the first, until the arrows or the pointer choose another; new words start at the first
  const [chosen, setChosen] = useState({ query: "", key: "" });
  const active = listed.find((row) => chosen.query === applied && row.key === chosen.key) ?? listed[0];
  const choose = (key: string) => setChosen({ query: applied, key });
  const listId = useId();
  const optionId = (index: number) => `${listId}-${index}`;
  const field = useRef<HTMLInputElement>(null);

  const [loading, setLoading] = useState(false);
  const [pages, setPages] = useState(0);
  const [notice, setNotice] = useState<string | null>(null);
  const earlierRun = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    setLoading(false);
    setNotice(null);
    return () => {
      earlierRun.current?.abort();
      earlierRun.current = null;
    };
  }, [open, loadScope]);
  const loadEarlier = async () => {
    if (earlierRun.current) return;
    const run = new AbortController();
    earlierRun.current = run;
    setLoading(true);
    setPages(0);
    setNotice(null);
    try {
      const outcome = await onLoadEarlier((count) => {
        if (!run.signal.aborted) setPages(count);
      }, () => run.signal.aborted);
      if (!run.signal.aborted) setNotice(outcome);
    } catch {
      if (!run.signal.aborted) setNotice(t("chat-chatview.search_load_failed"));
    } finally {
      if (earlierRun.current === run) {
        earlierRun.current = null;
        setLoading(false);
      }
    }
  };

  const count = `${results.hits.length}${results.truncated ? "+" : ""}`;
  const footer = (
    <div className="flex w-full min-w-0 flex-wrap items-center justify-between gap-2">
      <span role="status" className="min-w-0 text-[12px] text-ink-3">
        {loading ? t("chat-chatsearch.loading_pages", { count: pages }) : notice ?? t(hasMore ? "chat-chatsearch.earlier_available" : "chat-chatsearch.at_start")}
      </span>
      {loading ? (
        <Button tone="quiet" onClick={() => {
          earlierRun.current?.abort();
          earlierRun.current = null;
          setNotice(t("chat-chatview.search_stopped"));
          setLoading(false);
        }}>
          {t("chat-chatsearch.stop_loading")}
        </Button>
      ) : (
        hasMore && (
          <Button onClick={() => void loadEarlier()}>
            {t("chat-chatsearch.load_earlier")}
          </Button>
        )
      )}
    </div>
  );

  return (
    <Dialog open={open} onClose={onClose} title={t("chat-chatsearch.title")} width={640} footer={footer}>
      <div className="flex flex-col gap-2" data-chat-search>
        <div className={cx("flex min-w-0 items-center gap-2 rounded-control bg-field", query ? "pr-2" : "pr-3")}>
          <label className="flex min-w-0 flex-1 items-center gap-2 py-2 pl-3">
            <Icon name="search" size={14} className="shrink-0 text-ink-3" />
            <input
              ref={field}
              autoFocus
              role="combobox"
              aria-autocomplete="list"
              aria-expanded={listed.length > 0}
              aria-controls={listed.length > 0 ? listId : undefined}
              aria-activedescendant={active ? optionId(active.index) : undefined}
              value={query}
              lang={hanLang(query)}
              onChange={(e) => onQuery(e.target.value)}
              onKeyDown={(e) => {
                if (composing(e.nativeEvent)) return;
                if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                  e.preventDefault();
                  if (!active) return;
                  const next = listed[(active.index + (e.key === "ArrowDown" ? 1 : listed.length - 1)) % listed.length];
                  choose(next.key);
                  document.getElementById(optionId(next.index))?.scrollIntoView?.({ block: "nearest" });
                } else if (e.key === "Enter" && active && !searching) {
                  e.preventDefault();
                  onPick(active.hit);
                }
              }}
              placeholder={t("chat-chatsearch.placeholder")}
              aria-label={t("chat-chatsearch.placeholder")}
              className="min-w-0 flex-1 bg-transparent text-[13px] text-ink outline-none placeholder:text-ink-3"
            />
          </label>
          {searching && <Spinner size={12} />}
          {query && <IconButton icon="x" iconSize={12} size={22} label={t("ui-searchfield.clear")} onClick={() => { onQuery(""); field.current?.focus(); }} />}
        </div>
        <div className="flex flex-col gap-0.5 px-1 text-[12px] text-ink-3">
          <span>{t("chat-chatsearch.summary", { hits: count, rounds })}</span>
          {results.truncated && <span>{t("chat-chatsearch.truncated")}</span>}
          {folds && (folds.loading || folds.remaining || folds.stale || folds.items.length > 0) && (
            <div className="flex flex-wrap items-center gap-2">
              <span role="status">
                {folds.loading ? t("chat-chatsearch.searching_folds") : folds.stale ? t("chat-chatsearch.folds_changed") : t("chat-chatsearch.folds_loaded", { count: folds.items.length })}
                {!folds.loading && folds.remaining && <> {t(folds.failed ? "chat-chatsearch.folds_partial" : "chat-chatsearch.folds_remaining")}</>}
              </span>
              {folds.loading ? (
                <Button tone="quiet" onClick={folds.stopSearch}>{t("chat-chatsearch.stop_folds")}</Button>
              ) : folds.remaining && (
                <Button tone="quiet" onClick={folds.continueSearch}>{t("chat-chatsearch.continue_folds")}</Button>
              )}
            </div>
          )}
        </div>
        <div className="-mx-1 max-h-[52vh] overflow-y-auto px-1 max-sm:max-h-none">
          {!searching && results.hits.length === 0 ? (
            <Empty icon="search" title={applied.trim() ? t("chat-chatsearch.no_hits") : t("chat-chatsearch.enter_keyword")}>
              {t("chat-chatsearch.scope")}
            </Empty>
          ) : listed.length > 0 && (
            <div id={listId} role="listbox" aria-label={t("chat-chatsearch.title")}>
              {groups.map(({ category, rows }) => (
                <div key={category} role="group" aria-labelledby={`${listId}-${category}`} className="flex flex-col gap-1 pb-3">
                  <h3 id={`${listId}-${category}`} role="presentation" className="px-1 pt-1 text-[11.5px] font-semibold text-ink-3">{t(CATEGORY[category])}</h3>
                  {rows.map(({ key, hit, index }) => (
                    <button
                      key={key}
                      id={optionId(index)}
                      type="button"
                      role="option"
                      aria-selected={key === active?.key}
                      onMouseMove={() => key !== active?.key && choose(key)}
                      onClick={() => onPick(hit)}
                      className={cx("flex w-full min-w-0 scroll-mt-7 items-start gap-2 rounded-control px-2 py-2 text-left transition-colors", key === active?.key && "bg-hover")}
                      data-search-result={category}
                    >
                      <Icon name="search" size={13} className="mt-[3px] shrink-0 text-ink-3" />
                      <span lang={hanLang(hit.snippet)} className="line-clamp-3 min-w-0 text-[13px] leading-relaxed text-ink [overflow-wrap:anywhere]">
                        {snippetParts(hit).map(([text, match], k) => (match ? <mark key={k} className="rounded-[3px] bg-accent-tint text-ink">{text}</mark> : <span key={k}>{text}</span>))}
                      </span>
                    </button>
                  ))}
                </div>
              ))}
            </div>
          )}
          <p className="px-1 py-2 text-[11.5px] leading-relaxed text-ink-3">{t("chat-chatsearch.footnote")}</p>
        </div>
      </div>
    </Dialog>
  );
}
