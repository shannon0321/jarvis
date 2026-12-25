// The Inbox (/inbox): the messages external channels sent the owner (POST /api/v1/inbox/messages), newest first, in
// four tabs with their counts: open (to deal with), handled, archived and all. Each item says whom it addresses (the
// owner, the owner's assistant identity, both, or a copy), how it was handled and by whom (the owner, the secretary in
// the main conversation, an external Agent), and the delegated task or to-do it led to. An item opens in place with its
// whole text and is marked handled, archived or open again. No channel is named here; nothing is sorted by a model. A
// lazy page with its own text namespace.
import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { handledByKind, inboxState, INBOX_FILTERS, listInbox, markInboxItem, openInboxItem, type InboxFilter } from "../../lib/inbox-view";
import { getA2ATask } from "../../lib/peer-a2a";
import { ago } from "../../lib/format";
import { href, onLinkClick } from "../../lib/router";
import type { A2ATaskDetail, InboxViewItem, InboxViewPage, InboxViewState } from "../../lib/types";
import { Button, cx, IconButton, Loading, toast } from "../../ui/atoms";
import { PageHead } from "../../ui/PageHead";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { A2AStateBadge } from "../../ui/A2ABadges";

const REFRESH_MS = 15_000;

const STATE_TONE: Record<InboxViewState, string> = {
  open: "bg-field text-attention",
  handled: "bg-green-tint text-green",
  archived: "bg-field text-ink-3",
};

export function InboxPage() {
  const [filter, setFilter] = useState<InboxFilter>("open");
  const [source, setSource] = useState("");
  const [items, setItems] = useState<InboxViewItem[] | null>(null);
  const [counts, setCounts] = useState<InboxViewPage["counts"]>(undefined);
  const [next, setNext] = useState("");
  const [sources, setSources] = useState<string[]>([]);
  const [error, setError] = useState("");
  const asked = useRef(0);
  // past the first page the list is not read again by itself: that would take away what More brought
  const paged = useRef(false);

  const load = useCallback(async () => {
    const n = ++asked.current;
    paged.current = false;
    try {
      const page = await listInbox(filter, source || undefined);
      if (n !== asked.current) return;
      setItems(page.items);
      setCounts(page.counts);
      setNext(page.next_before ?? "");
      setSources((known) => [...new Set([...known, ...page.items.map((i) => i.source)])].sort());
      setError("");
    } catch (e) {
      if (n === asked.current) setError(errorText(e));
    }
  }, [filter, source]);

  useEffect(() => {
    void load();
    const onFocus = () => { if (!paged.current) void load(); };
    const timer = window.setInterval(() => { if (document.visibilityState === "visible") onFocus(); }, REFRESH_MS);
    window.addEventListener("focus", onFocus);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", onFocus);
    };
  }, [load]);

  const more = async () => {
    const n = ++asked.current;
    paged.current = true;
    try {
      const page = await listInbox(filter, source || undefined, next);
      if (n !== asked.current) return;
      setItems((list) => [...(list ?? []), ...page.items]);
      setNext(page.next_before ?? "");
    } catch (e) {
      toast(errorText(e), "error");
    }
  };

  return (
    <div className="flex h-full flex-col">
      <PageHead>
        <span className="flex size-7 shrink-0 items-center justify-center rounded-control bg-field text-ink-2 max-sm:hidden">
          <Icon name="inbox" size={14} />
        </span>
        <h1 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{t("inbox.title")}</h1>
        <IconButton icon="retry" label={t("inbox.refresh")} onClick={() => void load()} />
      </PageHead>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex max-w-[880px] flex-col gap-3 px-4 py-4 sm:px-8">
          <div className="flex flex-wrap items-center gap-1.5" role="tablist" aria-label={t("inbox.filter_label")}>
            {INBOX_FILTERS.map((f) => (
              <button key={f} type="button" role="tab" aria-selected={filter === f} onClick={() => setFilter(f)} data-inbox-tab={f}
                className={cx("touch-hit inline-flex h-8 items-center gap-1.5 rounded-chip px-3 text-label", filter === f ? "bg-hover font-semibold text-ink" : "text-ink-2 hover:bg-hover")}>
                {t(`inbox.filter_${f}`)}
                {counts?.[f] !== undefined && (
                  <span className={cx("min-w-5 rounded-full px-1.5 text-center text-meta tabular-nums",
                    f === "open" && counts[f] ? "bg-field text-attention" : "text-ink-3")}>{counts[f]}</span>
                )}
              </button>
            ))}
            {sources.length > 1 && (
              <select aria-label={t("inbox.source_label")} value={source} onChange={(e) => setSource(e.target.value)}
                className="ml-auto h-8 rounded-control border border-line bg-surface px-2 text-label text-ink">
                <option value="">{t("inbox.source_all")}</option>
                {sources.map((s) => <option key={s} value={s}>{s}</option>)}
              </select>
            )}
          </div>
          {error && (
            <ErrorNotice message={t("inbox.load_failed")} details={error}
              actions={<Button tone="secondary" onClick={() => void load()}>{t("inbox.try_again")}</Button>} />
          )}
          {items === null && !error && <Loading />}
          {items?.length === 0 && (
            <div className="flex flex-col items-center gap-2 py-16 text-center" role="status">
              <Icon name="inbox" size={20} />
              <p className="text-card-title text-ink">{t(filter === "open" && !source ? "inbox.empty_open" : "inbox.empty_filtered")}</p>
              <p className="max-w-[440px] text-meta text-ink-3">{t("inbox.empty_detail")}</p>
            </div>
          )}
          {items && items.length > 0 && (
            <ul className="flex flex-col gap-2" aria-label={t("inbox.list_label")}>
              {items.map((item) => <InboxRow key={item.id} item={item} mixed={filter === "all"} onChanged={() => void load()} />)}
            </ul>
          )}
          {next && <Button tone="quiet" className="self-center" onClick={() => void more()}>{t("inbox.more")}</Button>}
        </div>
      </div>
    </div>
  );
}

/** Whom an item addresses, as its badge says it: "@me", "@assistant", both, or a copy. */
function AddressBadge({ to }: { to?: string }) {
  if (to !== "owner" && to !== "assistant" && to !== "both" && to !== "cc") return null;
  return (
    <span className={cx("inline-flex h-5 shrink-0 items-center rounded-full px-2 text-meta font-medium",
      to === "cc" ? "bg-field text-ink-3" : to === "assistant" ? "bg-ai-tint text-ai" : "bg-accent-tint text-accent-ink")}
    data-addressed-to={to} title={t("inbox.addressed_hint")}>
      {t(`inbox.addressed_${to}`)}
    </span>
  );
}

/** Who handled an item, in words. */
function handledByText(by?: string): string {
  const kind = handledByKind(by);
  if (kind === "peer") return t("inbox.by_peer", { peer: by!.slice("peer:".length) });
  if (kind === "other") return t("inbox.by_other", { name: by! });
  return kind ? t(`inbox.by_${kind}`) : "";
}

/** `mixed`: among items of every state, so it says its own. */
function InboxRow({ item, mixed, onChanged }: { item: InboxViewItem; mixed: boolean; onChanged: () => void }) {
  const [full, setFull] = useState<string | null>(null);
  const [busy, setBusy] = useState("");
  const [task, setTask] = useState<A2ATaskDetail | null>(null);
  const state = inboxState(item);

  const toggleFull = async () => {
    if (full !== null) {
      setFull(null);
      return;
    }
    try {
      setFull((await openInboxItem(item.id)).content);
    } catch (e) {
      toast(errorText(e), "error");
    }
  };
  const mark = async (next: InboxViewState) => {
    setBusy(next);
    try {
      await markInboxItem(item.id, next);
      toast(t(`inbox.marked_${next}`), "ok");
      onChanged();
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy("");
    }
  };
  const toggleTask = async () => {
    if (task) {
      setTask(null);
      return;
    }
    try {
      setTask(await getA2ATask(item.linked_a2a_task_id!));
    } catch (e) {
      toast(errorText(e), "error");
    }
  };
  const chat = item.conversation && item.conversation !== item.sender ? t("inbox.in_conversation", { name: item.conversation }) : "";
  const where = [item.source, chat, item.sender].filter(Boolean).join(" · ");
  const by = handledByText(item.handled_by);
  const todo = item.linked_todo_id || item.todo_id;
  const showTriage = state !== "open" && (item.triage_note || by);
  return (
    <li className={cx("flex flex-col gap-2 rounded-card border border-line bg-surface p-3", state === "archived" && "opacity-80")}
      data-inbox-id={item.id} data-inbox-state={state}>
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        {mixed && <span className={cx("inline-flex h-5 shrink-0 items-center rounded-full px-2 text-meta font-medium", STATE_TONE[state])} data-state={state}>
          {t(`inbox.state_${state}`)}
        </span>}
        <AddressBadge to={item.addressed_to} />
        {item.trust_level === "external_untrusted" && (
          <span className="inline-flex h-5 items-center rounded-full bg-field px-2 text-meta font-medium text-ink-2" title={t("inbox.untrusted_hint")}>
            {t("inbox.untrusted")}
          </span>
        )}
        <span className="min-w-0 truncate text-meta text-ink-2">{where}</span>
        <span className="ml-auto shrink-0 text-meta text-ink-3">{ago(item.updated_at)}</span>
      </div>
      <p className="text-label font-semibold text-ink [overflow-wrap:anywhere]">{item.title}</p>
      <p className={cx("whitespace-pre-wrap break-words text-label text-ink", full === null && "line-clamp-3")}>{full ?? item.preview}</p>
      {showTriage && (
        <div className="flex items-start gap-2 rounded-control bg-inset px-2.5 py-1.5 text-meta" data-triage-note="">
          <span className="mt-0.5 shrink-0 text-green"><Icon name="check" size={12} /></span>
          <p className="min-w-0 break-words text-ink-2">
            <span className="font-medium text-ink">{state === "handled" ? t("inbox.handled_by", { who: by || t("inbox.by_owner") }) : t("inbox.archived_note")}</span>
            {item.triage_note ? <span> · {item.triage_note}</span> : null}
          </p>
        </div>
      )}
      {(item.linked_a2a_task_id || todo) && (
        <div className="flex flex-wrap items-center gap-1.5">
          {item.linked_a2a_task_id && (
            <button type="button" onClick={() => void toggleTask()} aria-expanded={task !== null}
              className="inline-flex h-6 items-center gap-1 rounded-chip bg-field px-2 text-meta text-ink-2 hover:bg-hover" data-linked-task={item.linked_a2a_task_id}>
              <Icon name="send" size={11} />
              {t("inbox.linked_task")}
            </button>
          )}
          {todo && (
            <a href={href({ name: "todos", id: todo })} onClick={(e) => onLinkClick(e, { name: "todos", id: todo })}
              className="inline-flex h-6 items-center gap-1 rounded-chip bg-field px-2 text-meta text-ink-2 hover:bg-hover" data-linked-todo={todo}>
              <Icon name="check" size={11} />
              {t("inbox.linked_todo")}
            </a>
          )}
        </div>
      )}
      {task && (
        <div className="flex flex-col gap-1 rounded-control border border-line px-2.5 py-2 text-meta" data-task-detail={task.task_id}>
          <div className="flex flex-wrap items-center gap-1.5">
            <A2AStateBadge state={task.state} />
            <span className="text-ink-2">{t("inbox.task_peer", { peer: task.peer_id })}</span>
            <a href={href({ name: "todos", view: "external", task: task.task_id })} onClick={(e) => onLinkClick(e, { name: "todos", view: "external", task: task.task_id })}
              className="ml-auto text-ink-3 hover:text-ink">{t("inbox.task_open")}</a>
          </div>
          {(task.summary || task.error) && <p className="break-words text-ink-2">{task.summary || task.error}</p>}
        </div>
      )}
      <div className="flex flex-wrap items-center justify-end gap-2">
        <button type="button" onClick={() => void toggleFull()} className="mr-auto text-meta text-ink-3 hover:text-ink">
          {t(full === null ? "inbox.show_more" : "inbox.show_less")}
        </button>
        {item.deep_link && <Button size="sm" tone="quiet" icon="external" href={item.deep_link}>{t("inbox.open_link")}</Button>}
        {state === "open" ? (
          <>
            <Button size="sm" tone="quiet" busy={busy === "archived"} disabled={busy !== ""} onClick={() => void mark("archived")}>{t("inbox.archive")}</Button>
            <Button size="sm" tone="secondary" busy={busy === "handled"} disabled={busy !== ""} onClick={() => void mark("handled")}>{t("inbox.mark_handled")}</Button>
          </>
        ) : (
          <Button size="sm" tone="secondary" busy={busy === "open"} disabled={busy !== ""} onClick={() => void mark("open")}>{t("inbox.reopen")}</Button>
        )}
      </div>
    </li>
  );
}
