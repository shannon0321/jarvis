// The Inbox (/inbox): the messages external channels sent the owner (POST /api/v1/inbox/messages), newest first, in
// four tabs with their counts: open (to deal with), handled, archived and all. Each row says who sent it, whom it
// addresses, what it says and what became of it (InboxRow); its ⋯ menu sends it to the main conversation, files it or
// opens the original. No channel is named here; nothing is sorted by a model. A lazy page with its own text namespace.
import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { INBOX_FILTERS, inboxState, listInbox, openInboxItem, type InboxFilter } from "../../lib/inbox-view";
import type { InboxDeliverySummary, InboxViewItem, InboxViewPage } from "../../lib/types";
import { Button, cx, IconButton, Loading, toast } from "../../ui/atoms";
import { PageHead } from "../../ui/PageHead";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { arrowKeys } from "../../ui/radio-keys";
import { Empty } from "../assistant/parts";
import { isSending } from "./delivery";
import { InboxRow } from "./InboxRow";

const REFRESH_MS = 15_000;
/** How often the list is read again while a delivery is under way. */
const SENDING_MS = 2_000;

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
  const scope = `${filter}\0${source}`;
  const view = listing?.scope === scope ? listing : null;
  const counts = listing?.source === source ? listing.counts : undefined;
  const error = failed?.scope === scope ? failed.text : "";
  // the rows with a delivery under way, as their ids
  const sending = view?.items.filter((item) => item.deliveries?.some((d) => isSending(d))).map((item) => item.id).join("\n") ?? "";
  const asked = useRef(0);
  // past the first page the list is not read again by itself: that would take away what More brought (the rows with a
  // delivery under way are still read one by one)
  const paged = useRef(false);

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
    if (!paged.current && document.visibilityState === "visible") void load();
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
      if (!paged.current) return refresh();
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
  // A row the owner dealt with. On the first page the list is read again. Past it that would take away what More
  // brought, so this row alone changes and a first page is read for the tabs' counts.
  const changed = (next: InboxViewItem) => {
    if (!paged.current) return void latest.current();
    setListing((l) => l && l.scope === scope ? { ...l, items: placed(l.items, next, filter) } : l);
    const n = ++counted.current;
    void listInbox(filter, source || undefined).then((page) => {
      if (n === counted.current) setListing((l) => l && l.scope === scope ? { ...l, counts: page.counts } : l);
    }, () => {});
  };

  // shows a delivery the hub answered with at once, then reads the list again (unless More brought rows it would drop)
  const delivered = (delivery: InboxDeliverySummary) => {
    setListing((l) => l && {
      ...l,
      items: l.items.map((item) => item.id !== delivery.item_id ? item : {
        ...item, deliveries: [delivery, ...(item.deliveries ?? []).filter((d) => d.rule_id !== delivery.rule_id || d.version !== delivery.version)],
      }),
    });
    if (!paged.current) void latest.current();
  };

  return (
    <div className="flex h-full flex-col">
      <PageHead>
        <h1 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{t("inbox.title")}</h1>
        <IconButton icon="retry" label={t("inbox.refresh")} onClick={() => void load()} />
      </PageHead>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex max-w-[880px] flex-col gap-3 px-4 py-4 sm:px-8">
          <div className="flex flex-wrap items-center gap-1.5">
            <div className="flex flex-wrap items-center gap-1.5" role="tablist" aria-label={t("inbox.filter_label")}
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
            {sources.length > 1 && (
              <select aria-label={t("inbox.source_label")} value={source} onChange={(e) => setSource(e.target.value)}
                className="ml-auto h-8 rounded-control border border-line bg-surface px-2 text-label text-ink pointer-coarse:min-h-11">
                <option value="">{t("inbox.source_all")}</option>
                {sources.map((s) => <option key={s} value={s}>{s}</option>)}
              </select>
            )}
          </div>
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
            <ul className="flex flex-col gap-2" aria-label={t("inbox.list_label")}>
              {view.items.map((item) => <InboxRow key={item.id} item={item} mixed={filter === "all"} onChanged={changed} onDelivery={delivered} />)}
            </ul>
          )}
          {view?.next && <Button tone="quiet" className="self-center" busy={paging} onClick={() => void more()}>{t("inbox.more")}</Button>}
        </div>
      </div>
    </div>
  );
}
