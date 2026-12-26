// The Inbox (/inbox): the messages external channels sent the owner (POST /api/v1/inbox/messages), newest first, in
// four tabs with their counts: open (to deal with), handled, archived and all. Each row says who sent it, whom it
// addresses, what it says and what became of it (InboxRow); its ⋯ menu sends it to the main conversation, files it or
// opens the original. Four or more open rows can be picked and marked together. The head links to the rules over them in
// Settings. No channel is named here; nothing is sorted by a model. A lazy page with its own text namespace.
import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { BASE } from "../../lib/base";
import { INBOX_FILTERS, inboxState, listInbox, markInboxItem, openInboxItem, type InboxFilter } from "../../lib/inbox-view";
import { navigate } from "../../lib/router";
import { settingsHref } from "../../lib/settings-href";
import { useStore } from "../../lib/store";
import type { InboxDeliverySummary, InboxViewItem, InboxViewPage, InboxViewState } from "../../lib/types";
import { Button, cx, IconButton, Loading, toast } from "../../ui/atoms";
import { useEscapeClose } from "../../ui/overlay";
import { PageHead } from "../../ui/PageHead";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { arrowKeys } from "../../ui/radio-keys";
import { Empty } from "../assistant/parts";
import type { WIRING_FEATURE } from "../settings/nav";
import { isSending } from "./delivery";
import { InboxRow } from "./InboxRow";

const REFRESH_MS = 15_000;
/** How often the list is read again while a delivery is under way. */
const SENDING_MS = 2_000;
/** From this many open rows on, they can be picked and marked together. */
const PICK_FROM = 4;
/** Settings › Capabilities › Channels & inbox: the rules over what comes in, on a hub that serves that page. The
 *  feature's name is checked against its owner by type alone: importing the value would split the category list into a
 *  chunk of its own, which the first screen then has to name. */
const RULES = `${settingsHref("wiring", null, false)}&section=inbox`;
const RULES_FEATURE: typeof WIRING_FEATURE = "settings_wiring_v1";

/** What was read, and for which tab and source: one tab never shows another's messages. */
interface Listing {
  scope: string;
  source: string;
  items: InboxViewItem[];
  next: string;
  counts: InboxViewPage["counts"];
}

/** `items` with the row the hub answered in its place: gone from a tab it is no longer of, back in the hub's order
 *  (newest first, then by id) when it returns. */
function placed(items: InboxViewItem[], next: InboxViewItem, filter: InboxFilter): InboxViewItem[] {
  const at = items.findIndex((item) => item.id === next.id);
  if (filter !== "all" && inboxState(next) !== filter) return at < 0 ? items : items.filter((item) => item.id !== next.id);
  if (at >= 0) return items.map((item) => item.id === next.id ? next : item);
  const time = Date.parse(next.updated_at);
  const before = items.findIndex((item) => Date.parse(item.updated_at) < time || Date.parse(item.updated_at) === time && item.id > next.id);
  return before < 0 ? [...items, next] : [...items.slice(0, before), next, ...items.slice(before)];
}

export function InboxPage() {
  const [filter, setFilter] = useState<InboxFilter>("open");
  const [source, setSource] = useState("");
  const [listing, setListing] = useState<Listing | null>(null);
  const [failed, setFailed] = useState<{ scope: string; text: string } | null>(null);
  const [sources, setSources] = useState<string[]>([]);
  const [paging, setPaging] = useState(false);
  // the ids of the ticked rows; null while none are being picked
  const [picked, setPicked] = useState<ReadonlySet<string> | null>(null);
  const [marking, setMarking] = useState(false);
  const opener = useRef<HTMLButtonElement>(null);
  const tabs = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const wired = useStore((s) => s.features.includes(RULES_FEATURE));
  const scope = `${filter}\0${source}`;
  const view = listing?.scope === scope ? listing : null;
  const rows = view?.items ?? [];
  const selecting = picked !== null && rows.length > 0;
  const chosen = selecting ? rows.filter((item) => picked.has(item.id)) : [];
  const every = chosen.length === rows.length;
  const canSelect = selecting || filter === "open" && rows.length >= PICK_FROM;
  // another tab or source has other rows, and an emptied list has none: nothing stays picked
  const none = view?.items.length === 0;
  useEffect(() => setPicked(null), [scope, none]);
  // Ending the picking takes the bar, the tick boxes and, under four rows, the button off the page, so the keyboard moves
  // off them first: to the button while `left` is four rows or more, else to the first of them, else to the tab.
  const onward = (left: InboxViewItem[]) => {
    const to = left.length >= PICK_FROM ? opener.current
      : list.current?.children[rows.indexOf(left[0])]?.querySelector<HTMLElement>("[data-row-menu]")
        ?? tabs.current?.querySelector<HTMLElement>('[aria-selected="true"]');
    to?.focus({ preventScroll: true });
  };
  const leave = () => {
    const at = document.activeElement;
    const row = at?.matches("[data-inbox-id] input") ? at.closest("[data-inbox-id]") : null;
    if (row) row.querySelector<HTMLElement>("[data-row-menu]")?.focus({ preventScroll: true });
    else if (at === opener.current || at?.closest("[data-inbox-bulk]")) onward(rows);
    setPicked(null);
  };
  useEscapeClose(selecting, leave);
  const counts = listing?.source === source ? listing.counts : undefined;
  const error = failed?.scope === scope ? failed.text : "";
  // the rows with a delivery under way, as their ids
  const sending = view?.items.filter((item) => item.deliveries?.some((d) => isSending(d))).map((item) => item.id).join("\n") ?? "";
  const asked = useRef(0);
  // past the first page the list is not read again by itself: that would take away what More brought (the rows with a
  // delivery under way are still read one by one). Nor while rows are picked: they would move under the hand
  const paged = useRef(false);
  const picking = useRef(false);
  picking.current = selecting;

  const load = useCallback(async () => {
    const n = ++asked.current;
    paged.current = false;
    setPaging(false);
    try {
      const page = await listInbox(filter, source || undefined);
      if (n !== asked.current) return;
      setListing({ scope, source, items: page.items, next: page.next_before ?? "", counts: page.counts });
      setSources((known) => [...new Set([...known, ...page.items.map((i) => i.source)])].sort());
      setFailed(null);
    } catch (e) {
      // a refresh of this tab that fails leaves its messages; another tab's are never shown under it
      if (n === asked.current) setFailed({ scope, text: errorText(e) });
    }
  }, [filter, source, scope]);
  const refresh = useCallback(() => {
    if (!paged.current && !picking.current && document.visibilityState === "visible") void load();
  }, [load]);

  useEffect(() => {
    void load();
    const timer = window.setInterval(refresh, REFRESH_MS);
    window.addEventListener("focus", refresh);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", refresh);
    };
  }, [load, refresh]);
  useEffect(() => {
    if (!sending) return;
    const timer = window.setInterval(() => {
      if (!paged.current && !picking.current) return refresh();
      if (document.visibilityState !== "visible") return;
      for (const id of sending.split("\n")) {
        void openInboxItem(id).then(({ deliveries }) => setListing((l) => l && { ...l, items: l.items.map((item) => item.id === id ? { ...item, deliveries } : item) }),
          () => {}); // the next look tries again
      }
    }, SENDING_MS);
    return () => window.clearInterval(timer);
  }, [sending, refresh]);

  const more = async () => {
    const n = ++asked.current;
    paged.current = true;
    setPaging(true);
    try {
      const page = await listInbox(filter, source || undefined, view!.next);
      if (n !== asked.current) return;
      setListing((l) => l && { ...l, items: [...l.items, ...page.items], next: page.next_before ?? "" });
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      if (n === asked.current) setPaging(false);
    }
  };

  // A row answers after a request: by then the tab may be another, and that one's list is the one to read.
  const latest = useRef(load);
  latest.current = load;
  const counted = useRef(0);
  // Rows the owner dealt with. On the first page the list is read again. Past it that would take away what More brought,
  // and while rows are picked it would move them under the hand, so these alone change and a first page is read for the
  // tabs' counts.
  const changed = (next: InboxViewItem[], inPlace = paged.current || picking.current) => {
    // what was dealt with is ticked no longer: Undo brings back the row, not the tick
    setPicked((was) => was && new Set([...was].filter((id) => !next.some((item) => item.id === id))));
    if (!inPlace) return void latest.current();
    setListing((l) => l && l.scope === scope ? { ...l, items: next.reduce((items, item) => placed(items, item, filter), l.items) } : l);
    const n = ++counted.current;
    void listInbox(filter, source || undefined).then((page) => {
      if (n === counted.current) setListing((l) => l && l.scope === scope ? { ...l, counts: page.counts } : l);
    }, () => {});
  };

  // Marks each item and answers with those the hub marked; what it refused is said in one line.
  const markAll = async (items: InboxViewItem[], state: InboxViewState) => {
    const results = await Promise.allSettled(items.map((item) => markInboxItem(item.id, state)));
    const done = results.flatMap((r) => r.status === "fulfilled" ? [r.value] : []);
    const refused = results.find((r) => r.status === "rejected");
    if (refused) toast(t("inbox.bulk_failed", { count: items.length - done.length, error: errorText(refused.reason) }), "error");
    return done;
  };
  // The ticked rows, or with none ticked all that are shown. When all go through the picking ends and the list is read
  // again (past the first page only if none of what More brought is left); else it goes on, and just those leave.
  const bulk = async (next: "handled" | "archived") => {
    const targets = chosen.length ? chosen : rows;
    setMarking(true);
    const done = await markAll(targets, next);
    setMarking(false);
    const all = done.length === targets.length;
    if (done.length) {
      changed(done, !all || paged.current && done.length < rows.length);
      toast(t(`inbox.bulk_${next}`, { count: done.length }), "ok", {
        label: t("inbox.undo"), run: () => void markAll(done, "open").then((back) => back.length && changed(back)),
      });
    }
    // the keyboard that pressed the bar is still on it, or was dropped while it was disabled
    const at = document.activeElement;
    if (at === document.body || at?.closest("[data-inbox-bulk]")) onward(all ? rows.filter((item) => !done.some((d) => d.id === item.id)) : rows);
    if (all) setPicked(null);
  };
  const tick = (id: string) => setPicked((was) => {
    const next = new Set(was);
    if (!next.delete(id)) next.add(id);
    return next;
  });

  // shows a delivery the hub answered with at once, then reads the list again (unless that would drop or move rows)
  const delivered = (delivery: InboxDeliverySummary) => {
    setListing((l) => l && {
      ...l,
      items: l.items.map((item) => item.id !== delivery.item_id ? item : {
        ...item, deliveries: [delivery, ...(item.deliveries ?? []).filter((d) => d.rule_id !== delivery.rule_id || d.version !== delivery.version)],
      }),
    });
    if (!paged.current && !picking.current) void latest.current();
  };

  return (
    <div className="flex h-full flex-col">
      <PageHead>
        <h1 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{t("inbox.title")}</h1>
        {wired && (
          <a href={BASE + RULES} className="touch-hit shrink-0 rounded-chip text-label text-accent-ink" data-inbox-rules=""
            onClick={(e) => {
              if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
              e.preventDefault();
              navigate(RULES);
            }}>
            {t("inbox.flow_rules")} ›
          </a>
        )}
        <IconButton icon="retry" label={t("inbox.refresh")} onClick={() => void load()} />
      </PageHead>
      {/* a row the keyboard goes to is scrolled in below the bar of the picked rows, not under it */}
      <div className="min-h-0 flex-1 overflow-y-auto" style={selecting ? { scrollPaddingTop: "3.5rem" } : undefined}>
        <div className="mx-auto flex max-w-[880px] flex-col gap-3 px-4 py-4 sm:px-8">
          <div className="flex flex-wrap items-center gap-1.5">
            <div ref={tabs} className="flex flex-wrap items-center gap-1.5" role="tablist" aria-label={t("inbox.filter_label")}
              onKeyDown={arrowKeys(INBOX_FILTERS.length, INBOX_FILTERS.indexOf(filter), "data-tab-index", (i) => setFilter(INBOX_FILTERS[i]))}>
              {INBOX_FILTERS.map((f, i) => {
                // only the open count is to act on, so only it wears a pill; its side of the tab is trimmed to even the two
                const badged = f === "open" && Boolean(counts?.[f]);
                return (
                  <button key={f} type="button" role="tab" aria-selected={filter === f} tabIndex={filter === f ? 0 : -1} onClick={() => setFilter(f)}
                    data-inbox-tab={f} data-tab-index={i}
                    className={cx("touch-hit inline-flex h-8 items-center gap-1.5 rounded-chip text-label transition-colors", badged ? "pl-3 pr-2 max-sm:pl-2 max-sm:pr-1.5" : "px-3 max-sm:px-2",
                      filter === f ? "bg-hover font-semibold text-ink" : "text-ink-2 hover:bg-hover")}>
                    <span className="leading-tight">{t(`inbox.filter_${f}`)}</span>
                    {counts?.[f] !== undefined && (
                      <span className={cx("leading-tight tabular-nums", badged ? "inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-chip bg-field px-1.5 text-attention" : "text-ink-3")}>{counts[f]}</span>
                    )}
                  </button>
                );
              })}
            </div>
            {(canSelect || sources.length > 1) && (
              <div className="ml-auto flex items-center gap-1.5">
                {canSelect && (
                  <Button ref={opener} size="sm" tone="quiet" expanded={selecting} onClick={() => selecting ? leave() : setPicked(new Set())}>
                    {t(selecting ? "inbox.select_done" : "inbox.select")}
                  </Button>
                )}
                {sources.length > 1 && (
                  <select aria-label={t("inbox.source_label")} value={source} onChange={(e) => setSource(e.target.value)}
                    className="h-8 rounded-control border border-line bg-surface px-2 text-label text-ink pointer-coarse:min-h-11">
                    <option value="">{t("inbox.source_all")}</option>
                    {sources.map((s) => <option key={s} value={s}>{s}</option>)}
                  </select>
                )}
              </div>
            )}
          </div>
          {selecting && (
            // the page's ground behind the bar: rows scrolled under it stay out of sight at its round corners
            <div className="sticky top-0 z-10 bg-page">
              <div role="group" aria-label={t("inbox.select")} data-inbox-bulk="" className="flex flex-wrap items-center gap-1.5 rounded-card bg-surface px-3 py-1.5 shadow-card">
                <label className="flex min-h-8 cursor-pointer items-center gap-2 text-label text-ink-2 pointer-coarse:min-h-11">
                  <span className="flex w-7 justify-center">
                    <input type="checkbox" className="size-4 accent-ink" checked={every} disabled={marking}
                      ref={(el) => {
                        if (el) el.indeterminate = chosen.length > 0 && !every;
                      }}
                      onChange={() => setPicked(new Set(every ? [] : rows.map((item) => item.id)))} />
                  </span>
                  {chosen.length ? t("inbox.selected_count", { count: chosen.length }) : t("inbox.select_all", { count: rows.length })}
                </label>
                <span className="ml-auto flex items-center gap-1.5">
                  <Button size="sm" disabled={marking} onClick={() => void bulk("handled")}>{t(chosen.length ? "inbox.mark_handled" : "inbox.handle_all")}</Button>
                  <Button size="sm" disabled={marking} onClick={() => void bulk("archived")}>{t(chosen.length ? "inbox.archive" : "inbox.archive_all")}</Button>
                </span>
              </div>
            </div>
          )}
          {error && (
            <ErrorNotice message={t("inbox.load_failed")} details={error}
              actions={<Button tone="secondary" onClick={() => void load()}>{t("inbox.try_again")}</Button>} />
          )}
          {!view && !error && <Loading />}
          {view && view.items.length === 0 && (
            <div role="status">
              <Empty icon="inbox" title={t(filter === "open" && !source ? "inbox.empty_open" : "inbox.empty_filtered")}>{t("inbox.empty_detail")}</Empty>
            </div>
          )}
          {view && view.items.length > 0 && (
            <ul ref={list} className="flex flex-col gap-2" aria-label={t("inbox.list_label")}>
              {view.items.map((item) => (
                <InboxRow key={item.id} item={item} mixed={filter === "all"} picked={picked?.has(item.id)} onPick={selecting ? tick : undefined}
                  onChanged={(next) => changed([next])} onDelivery={delivered} />
              ))}
            </ul>
          )}
          {view?.next && <Button tone="quiet" className="self-center" busy={paging} onClick={() => void more()}>{t("inbox.more")}</Button>}
        </div>
      </div>
    </div>
  );
}
