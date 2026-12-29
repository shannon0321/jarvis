// One message of the Inbox (InboxPage): who sent it and when, its title and what it says, which opens in place, and one
// line of what became of it. Everything a row can do is in its ⋯ menu; the menu takes the time's place while the pointer
// or the keyboard is at the row, and a finger always sees it. While rows are picked a tick box stands before it, and with
// the keyboard at a row, `e` marks it handled.
import { useState } from "react";
import { formatRelative, t } from "../../i18n";
import { errorText } from "../../lib/api";
import { ago, clock } from "../../lib/format";
import { deliverInboxItem, handledByKind, inboxState, markInboxItem, openInboxItem, retryInboxRun } from "../../lib/inbox-view";
import { openLink } from "../../lib/links";
import { getA2ATask } from "../../lib/peer-a2a";
import { href, onLinkClick } from "../../lib/router";
import type { A2ATaskDetail, InboxDeliverySummary, InboxViewItem, InboxViewState } from "../../lib/types";
import { cx, Menu, Spinner, toast, useMenu } from "../../ui/atoms";
import { A2AStateBadge } from "../../ui/A2ABadges";
import { Icon, type IconName } from "../../ui/icons";
import { grouped } from "../../ui/menu-model";
import { useClamped } from "../../ui/use-clamped";
import { canSendToMain, outcomeOf, previewRest, refTarget, retryRunOf, toMain, type Outcome } from "./delivery";

const STATE_TONE: Record<InboxViewState, string> = { open: "text-attention", handled: "text-green", archived: "text-ink-3" };

/** Whom a message addresses, as its badge says it: "@me", "@assistant", both, or a copy. Nothing to press, so grey. */
function AddressBadge({ to }: { to?: string }) {
  if (to !== "owner" && to !== "assistant" && to !== "both" && to !== "cc") return null;
  return (
    <span className={cx("inline-flex h-5 shrink-0 items-center rounded-chip bg-field px-2 font-medium leading-tight",
      to === "cc" ? "text-ink-3" : to === "assistant" ? "text-ink-2" : "text-ink")} data-addressed-to={to} title={t("inbox.addressed_hint")}>
      {t(`inbox.addressed_${to}`)}
    </span>
  );
}

/** Who dealt with an item, in words. */
function handledByText(by?: string): string {
  const kind = handledByKind(by);
  if (kind === "peer") return t("inbox.by_peer", { peer: by!.slice("peer:".length) });
  if (kind === "other") return t("inbox.by_other", { name: by! });
  return kind ? t(`inbox.by_${kind}`) : "";
}

/** When something due later goes: in a few minutes, else at its time. */
function when(at: string): string {
  const minutes = Math.max(1, Math.ceil((Date.parse(at) - Date.now()) / 60_000));
  return minutes < 60 ? formatRelative(minutes, "minute") : clock(at);
}

/** The words and the mark of an item's outcome line. */
function outcomeLine(item: InboxViewItem, state: InboxViewState, outcome: Outcome): { icon: IconName | "spinner"; tone: string; text: string } {
  const d = outcome.kind === "links" ? undefined : outcome.delivery;
  const join = (...parts: (string | undefined)[]) => parts.filter(Boolean).join(" · ");
  switch (outcome.kind) {
    case "failed":
      return { icon: "alertCircle", tone: "text-red", text: join(t(toMain(d!) ? "inbox.delivery_failed" : "inbox.delivery_failed_other"), d!.outcome) };
    case "uncertain":
      return { icon: "warning", tone: "text-attention", text: t("inbox.delivery_uncertain") };
    case "running":
      return { icon: "spinner", tone: "", text: t(toMain(d!) ? "inbox.delivery_sending" : "inbox.delivery_working") };
    case "waiting":
      return { icon: "clock", tone: "text-ink-3", text: t(d!.error ? "inbox.delivery_retrying" : "inbox.delivery_scheduled", { when: when(d!.not_before) }) };
    case "triage": {
      const who = state === "handled" ? t("inbox.handled_by", { who: handledByText(item.handled_by) || t("inbox.by_owner") }) : t("inbox.archived_note");
      return { icon: state === "handled" ? "check" : "archive", tone: state === "handled" ? "text-green" : "text-ink-3", text: join(who, item.triage_note) };
    }
    case "delivered":
      return { icon: "check", tone: "text-green", text: toMain(d!) ? t("inbox.delivery_sent") : d!.outcome || t("inbox.delivery_done") };
    case "filed":
      return { icon: "archive", tone: "text-ink-3", text: join(t("inbox.delivery_filed"), d!.outcome) };
    case "links":
      return { icon: "link", tone: "text-ink-3", text: "" };
  }
}

/** What went wrong in the node's or the manager's own words, shown only on an opened row. */
function detailOf(outcome: Outcome | null): string {
  const d = outcome && outcome.kind !== "links" ? outcome.delivery : undefined;
  return d && d.state !== "delivered" && d.error && d.error !== d.outcome ? d.error : "";
}

const LINK = "touch-hit inline-flex shrink-0 items-center gap-0.5 rounded-chip text-accent-ink";

export function InboxRow({ item, mixed, picked, onPick, onChanged, onDelivery }: {
  item: InboxViewItem;
  /** Among items of every state, so it says its own. */
  mixed: boolean;
  /** Ticked, while rows are picked (`onPick` given). */
  picked?: boolean;
  onPick?: (id: string) => void;
  /** The row as the hub answered the change to it. */
  onChanged: (item: InboxViewItem) => void;
  /** A delivery the hub answered with, before the list is read again. */
  onDelivery: (delivery: InboxDeliverySummary) => void;
}) {
  const [full, setFull] = useState<string | null>(null);
  const [opening, setOpening] = useState(false);
  const [busy, setBusy] = useState(false);
  const [task, setTask] = useState<A2ATaskDetail | null>(null);
  const menu = useMenu();
  const state = inboxState(item);
  const rest = previewRest(item.title, item.preview);
  const outcome = outcomeOf(item, state);
  const line = outcome && outcomeLine(item, state, outcome);
  const open = full !== null;
  const detail = detailOf(outcome);
  const title = useClamped<HTMLSpanElement>(open, "y", item.title);
  const preview = useClamped<HTMLParagraphElement>(open, "y", rest);
  const note = useClamped<HTMLParagraphElement>(open, "y", line?.text);
  const expandable = open || item.more || title.cut || preview.cut || note.cut || Boolean(detail);

  const toggle = async () => {
    if (open) {
      setFull(null);
      return;
    }
    if (opening) return;
    setOpening(true);
    try {
      setFull((await openInboxItem(item.id)).content);
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setOpening(false);
    }
  };
  // a press on the words opens them, unless it ends a selection of them
  const press = (e: React.MouseEvent) => {
    const selection = window.getSelection();
    if (selection && !selection.isCollapsed && e.currentTarget.contains(selection.anchorNode)) return;
    void toggle();
  };
  const act = async (run: () => Promise<void>) => {
    setBusy(true);
    try {
      await run();
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy(false);
    }
  };
  const mark = (next: InboxViewState, after?: () => void) => act(async () => {
    const marked = await markInboxItem(item.id, next);
    const undo = next === "open" ? undefined
      : { label: t("inbox.undo"), run: () => void markInboxItem(item.id, state).then(onChanged, (e) => toast(errorText(e), "error")) };
    toast(t(`inbox.marked_${next}`), "ok", undo);
    onChanged(marked);
    after?.();
  });
  // as in a mail list: `e` marks the row the keyboard is at handled, and the keyboard goes on to the next one
  const key = (e: React.KeyboardEvent<HTMLLIElement>) => {
    if (e.key.toLowerCase() !== "e" || e.defaultPrevented || e.nativeEvent.isComposing || e.shiftKey || e.metaKey || e.ctrlKey || e.altKey || e.repeat) return;
    // the open menu has its own letters; a tick box is the bar's to mark, and a field would keep what is typed in it
    if (menu.anchor || (e.target as Element).matches("input, textarea") || state !== "open" || busy) return;
    e.preventDefault();
    const near = e.currentTarget.nextElementSibling ?? e.currentTarget.previousElementSibling;
    // under All the row stays where it is; after the last one the keyboard is on the tab
    void mark("handled", mixed ? undefined : () => (near?.querySelector<HTMLElement>("[data-row-menu]")
      ?? document.querySelector<HTMLElement>('[data-inbox-tab][aria-selected="true"]'))?.focus());
  };
  const send = () => act(async () => {
    onDelivery(await deliverInboxItem(item.id));
    toast(t("inbox.sending_to_main"), "info");
  });
  const retry = (runId: string) => act(async () => {
    (await retryInboxRun(runId)).runs.forEach(onDelivery);
    toast(t("inbox.retrying"), "info");
  });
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

  const retryRun = retryRunOf(item);
  const actions = () => grouped(
    [canSendToMain(item) && { key: "send", label: t("inbox.send_to_main"), icon: "main" as const, disabled: busy, onSelect: () => void send() },
      retryRun !== undefined && { key: "retry", label: t("inbox.try_again"), icon: "retry" as const, disabled: busy, onSelect: () => void retry(retryRun) }],
    [state === "open" && { key: "handled", label: t("inbox.mark_handled"), icon: "check" as const, accel: "e", disabled: busy, onSelect: () => void mark("handled") },
      state === "open" && { key: "archive", label: t("inbox.archive"), icon: "archive" as const, disabled: busy, onSelect: () => void mark("archived") },
      state !== "open" && { key: "reopen", label: t("inbox.reopen"), icon: "undo" as const, disabled: busy, onSelect: () => void mark("open") }],
    [Boolean(item.deep_link) && { key: "open", label: t("inbox.open_link"), icon: "external" as const, onSelect: () => openLink(item.deep_link!, item.title) }],
  );

  const chat = item.conversation && item.conversation !== item.sender ? t("inbox.in_conversation", { name: item.conversation }) : "";
  const where = [item.source, chat, item.sender].filter(Boolean).join(" · ");
  const external = item.trust_level === "external_untrusted";
  const todo = item.linked_todo_id || item.todo_id;
  const target = outcome && outcome.kind !== "links" ? refTarget(outcome.delivery?.ref) : null;
  const titleText = <span ref={title.ref} className={cx("text-card-title font-semibold [overflow-wrap:anywhere]", state === "archived" ? "text-ink-2" : "text-ink", open ? "block" : "line-clamp-2")}>{item.title}</span>;
  return (
    <li onKeyDown={key} className={cx("group/row flex gap-2 rounded-card px-3 py-2.5 shadow-card pointer-coarse:py-3 max-sm:py-3", picked ? "bg-accent-tint" : "bg-surface")}
      data-inbox-id={item.id} data-inbox-state={state}>
      {onPick && (
        <label className="touch-hit flex w-7 shrink-0 cursor-pointer items-start justify-center pt-0.5">
          <input type="checkbox" checked={picked ?? false} onChange={() => onPick(item.id)} aria-label={t("inbox.select_item", { title: item.title })} className="size-4 accent-ink" />
        </label>
      )}
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <div className="flex h-5 min-w-0 items-center gap-1.5 text-label" data-inbox-meta="">
          {mixed && (
            <span className={cx("inline-flex shrink-0 items-center gap-1 font-medium leading-none", STATE_TONE[state])} data-state={state}>
              <span className="size-1.5 rounded-full bg-current" aria-hidden="true" />
              {t(`inbox.state_${state}`)}
            </span>
          )}
          <AddressBadge to={item.addressed_to} />
          <span className="min-w-0 flex-1 truncate text-ink-3">
            {external && <span className="text-ink-2" title={t("inbox.untrusted_hint")}>{t("inbox.untrusted")} · </span>}
            {where}
          </span>
          <span className="relative flex min-w-7 shrink-0 items-center justify-end gap-1">
            <time dateTime={item.updated_at} className={cx("whitespace-nowrap tabular-nums text-ink-3 group-hover/row:invisible group-has-[:focus-visible]/row:invisible pointer-coarse:visible! max-sm:visible!", menu.anchor && "invisible")}>
              {ago(item.updated_at, Date.now(), "narrow")}
            </time>
            <button type="button" aria-label={t("inbox.row_actions", { title: item.title })} aria-haspopup="menu" aria-expanded={menu.anchor !== null} onClick={menu.open}
              // a finger gets the same 28 px box, 8 px clear of the card's edges; touch-hit is what it presses (44 px)
              className={cx("touch-hit absolute top-1/2 right-0 flex size-7 -translate-y-1/2 items-center justify-center rounded-control text-ink-3 transition-[opacity,background-color,color] hover:bg-hover hover:text-ink",
                "opacity-0 group-hover/row:opacity-100 group-has-[:focus-visible]/row:opacity-100",
                "pointer-coarse:relative pointer-coarse:-my-1 pointer-coarse:-mr-1 pointer-coarse:translate-y-0 pointer-coarse:opacity-100",
                "max-sm:relative max-sm:-my-1 max-sm:-mr-1 max-sm:translate-y-0 max-sm:opacity-100",
                menu.anchor && "bg-hover text-ink opacity-100")}
              data-row-menu="">
              <Icon name="more" size={16} />
            </button>
          </span>
        </div>
        {menu.anchor && <Menu anchor={menu.anchor} align="right" items={actions()} onClose={menu.close} />}
        <div className={cx("min-w-0", expandable && "cursor-pointer")} onClick={expandable ? press : undefined} data-inbox-body="">
          {expandable
            ? <button type="button" aria-expanded={open} aria-busy={opening || undefined} className="block w-full min-w-0 rounded-chip text-left">{titleText}</button>
            : <p className="min-w-0">{titleText}</p>}
          {(open || rest) && (
            <p ref={preview.ref} className={cx("mt-0.5 whitespace-pre-wrap break-words text-meta leading-relaxed", state === "archived" ? "text-ink-3" : "text-ink-2", !open && "line-clamp-2")}>
              {full ?? rest}
            </p>
          )}
          {opening && <Spinner size={11} className="mt-1" />}
        </div>
        {outcome && line && (
          <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 rounded-control bg-inset px-2.5 py-1 text-label text-ink-2" data-inbox-strip={outcome.kind}>
            {/* the words keep 14rem before the actions take a line of their own (a phone) */}
            <span className={cx("flex min-w-0 items-center gap-1.5", line.text && "flex-[1_1_14rem]")}>
              <span className={cx("flex shrink-0 items-center", line.tone)} aria-hidden="true">
                {line.icon === "spinner" ? <Spinner size={11} /> : <Icon name={line.icon} size={12} />}
              </span>
              {line.text && (
                <p ref={note.ref} className={cx("min-w-0 [overflow-wrap:anywhere]", !open && "line-clamp-1 max-sm:line-clamp-2")} title={line.text}
                  data-triage-note={outcome.kind === "triage" ? "" : undefined}>
                  {line.text}
                </p>
              )}
            </span>
            <span className={cx("flex shrink-0 items-center gap-1.5 empty:hidden pointer-coarse:gap-3", line.text && "ml-auto")}>
              {(outcome.kind === "failed" || outcome.kind === "uncertain") && retryRun !== undefined && (
                <button type="button" disabled={busy} onClick={() => void retry(retryRun)} className="touch-hit shrink-0 rounded-chip font-medium text-ink hover:underline disabled:opacity-40">
                  {t("inbox.try_again")}
                </button>
              )}
              {target && "route" in target && (
                <a href={href(target.route)} onClick={(e) => onLinkClick(e, target.route)} className={LINK} data-delivery-ref="">
                  {t("inbox.view")}<Icon name="chevronRight" size={12} />
                </a>
              )}
              {target && "url" in target && (
                <a href={target.url} target="_blank" rel="noopener noreferrer" className={LINK} data-delivery-ref="">
                  {t("inbox.view")}<Icon name="chevronRight" size={12} />
                </a>
              )}
              {todo && (
                <a href={href({ name: "todos", id: todo })} onClick={(e) => onLinkClick(e, { name: "todos", id: todo })} className={LINK} data-linked-todo={todo}>
                  {t("inbox.linked_todo")}
                </a>
              )}
              {item.linked_a2a_task_id && (
                <button type="button" onClick={() => void toggleTask()} aria-expanded={task !== null} className={LINK} data-linked-task={item.linked_a2a_task_id}>
                  {t("inbox.linked_task")}
                </button>
              )}
            </span>
            {open && detail && <p className="basis-full text-ink-3 [overflow-wrap:anywhere]" data-error-detail="">{t("inbox.error_detail", { error: detail })}</p>}
          </div>
        )}
        {task && (
          <div className="flex flex-col gap-1 rounded-control border border-line px-2.5 py-2 text-label" data-task-detail={task.task_id}>
            <div className="flex flex-wrap items-center gap-1.5">
              <A2AStateBadge state={task.state} />
              <span className="text-ink-2">{t("inbox.task_peer", { peer: task.peer_id })}</span>
              <a href={href({ name: "todos", view: "external", task: task.task_id })} onClick={(e) => onLinkClick(e, { name: "todos", view: "external", task: task.task_id })}
                className="touch-hit ml-auto text-accent-ink">{t("inbox.task_open")}</a>
            </div>
            {(task.summary || task.error) && <p className="break-words text-ink-2">{task.summary || task.error}</p>}
          </div>
        )}
      </div>
    </li>
  );
}
