import { useContext, useEffect, useId, useRef, type RefObject } from "react";
import { t } from "../../i18n";
import { mergeRefs } from "../../lib/tap-guard";
import { Button, cx, EASE } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { StatusMark } from "../../ui/StatusMark";
import { CardFrame } from "../../ui/CardFrame";
import { useCardCut } from "./card-cut";
import { CardPresentation, CutReport, DockedCard, QueueSlot, StackCount, TrayCard } from "./interaction-card-context";
import type { CardKeys } from "./use-card-keys";

/**
 * A card waiting on you, built on the unified CardFrame (rounded-card bg-surface shadow-card).
 * `shrink-0` keeps the dock from squeezing tall cards below their sticky action bar; `overflow-clip`
 * clips rounded corners without creating a scroll container that would break sticky footers.
 * `waits`: the kicker says no more than that the card waits, which the tray says for all of its cards.
 * `note`: what one of the buttons means. In the tray only the body scrolls: title and buttons are always there (cockpit.css), and with
 * them the note, the way back to the computer and why an answer did not get through.
 */
export function InteractionCardFrame({ title, titleContent, kicker, waits, note, onDismiss, dismissLabel = t("chat-interactions.hand_back"), busy, children, footer, cardKeys, tapGuard }: { title: string; titleContent?: React.ReactNode; kicker: string; waits?: boolean; note?: string; onDismiss?: () => void; dismissLabel?: string; busy?: boolean; children: React.ReactNode; footer: React.ReactNode; cardKeys?: CardKeys; tapGuard?: { ref: RefObject<HTMLDivElement | null> } }) {
  const { asked, sending, from, about, failure } = useContext(CardPresentation);
  const dock = useContext(DockedCard);
  const docked = dock !== "none", inTray = useContext(TrayCard) !== null;
  const capped = dock === "capped";
  const end = useRef<HTMLDivElement>(null);
  const head = useRef<HTMLDivElement>(null);
  const row = useRef<HTMLDivElement>(null);
  const { cut, titleShown } = useCardCut(end, head, row);
  const stack = useContext(StackCount);
  const report = useContext(CutReport);
  const cutKey = useId();
  useEffect(() => {
    if (!report) return;
    report(cutKey, cut);
    return () => report(cutKey, false);
  }, [report, cutKey, cut]);
  const answers = about && about !== title ? `${title} · ${about}` : title;
  const says = !inTray && cut && Boolean(footer) && (answers !== title || !titleShown);
  const reveal = (e: React.MouseEvent<HTMLButtonElement>) => {
    const card = e.currentTarget.closest<HTMLElement>("[data-pending-card]");
    card?.scrollIntoView({ block: "nearest" });
    card?.focus({ preventScroll: true });
  };
  const queue = useContext(QueueSlot);
  const rootKeys = cardKeys?.root;
  const bindRoot = (el: HTMLElement | null) => {
    const div = el instanceof HTMLDivElement ? el : null;
    if (tapGuard) mergeRefs(tapGuard.ref, rootKeys?.ref)(div);
    else if (rootKeys?.ref) rootKeys.ref.current = div;
  };
  const refused = failure && <Notice tone="danger" compact role="alert" data-answer-failed className={inTray ? "min-w-0 basis-full" : "mt-2"} message={failure.error} details={failure.details}
    actions={failure.again && !failure.changed() && <Button size="sm" testId="answer-retry" onClick={failure.again}>{t("app.retry")}</Button>} />;
  const handBack = onDismiss && (
    <button
      type="button"
      aria-label={dismissLabel}
      onClick={onDismiss}
      disabled={busy}
      data-card-answer
      className={cx("touch-hit rounded-chip px-1.5 py-0.5 text-label font-medium whitespace-nowrap text-ink-3 transition-colors enabled:hover:bg-hover enabled:hover:text-ink disabled:opacity-40", inTray ? "-mr-1.5 ml-auto sm:order-2" : "-ml-1.5")}
    >
      {dismissLabel}
    </button>
  );
  const meaning = note && <p data-card-note className={cx("text-label leading-relaxed text-ink-3", inTray ? "min-w-0 basis-full sm:order-1 sm:flex-1 sm:basis-40" : "mt-2")}>{note}</p>;
  return (
    <CardFrame
      kind="ask"
      rootRef={bindRoot}
      tabIndex={rootKeys?.tabIndex ?? -1}
      ariaLabel={title}
      onKeyDown={rootKeys?.onKeyDown}
      onFocus={rootKeys ? (e) => rootKeys.onFocus(e as React.FocusEvent<HTMLDivElement>) : undefined}
      onBlur={rootKeys ? (e) => rootKeys.onBlur(e as React.FocusEvent<HTMLDivElement>) : undefined}
      data={{ "data-pending-card": "", ...(rootKeys ? { "data-card-keys": true } : {}) }}
      className={cx("shrink-0 overflow-clip focus-ring", capped && "flex max-h-[min(52dvh,420px)] flex-col")}
      // the tray brings its cards in by itself
      style={inTray ? undefined : { animation: `fade-up 260ms ${EASE} both` }}
      scrollBody={capped}
      bodyClassName="pt-2.5 pb-2"
      identityClassName={cx("gap-2.5", docked && "pe-12")}
      identity={!(waits && inTray && !asked) &&
        <div className="mb-0.5 flex flex-wrap items-center gap-1.5 text-submeta font-medium text-attention">
          <StatusMark state="needs_you" size="sm" label={false} />
          {kicker}
          {asked && (
            <span data-testid="voice-asking" className="ml-0.5 inline-flex min-w-0 items-center gap-1 rounded-full bg-inset px-1.5 py-px text-submeta font-medium whitespace-nowrap text-ink-2 shadow-hairline">
              <Icon name="voice" size={10} className="shrink-0 text-ai" />
              <span className="truncate">{t("voice.asking_mark")}</span>
            </span>
          )}
        </div>
      }
      title={titleContent ?? title}
      titleRef={head}
      identityTrailing={(stack > 1 || queue) ? (
        <>
          {stack > 1 && (
            <span data-chat-cards-count className="flex shrink-0 items-center gap-1 text-label whitespace-nowrap text-ink-2">
              {t("chat-interactions.pending", { count: stack })}
              <Icon name="arrowDown" size={12} className="text-ink-3" />
            </span>
          )}
          {queue && (
            <button
              type="button"
              data-chat-cards-position
              onClick={queue.onToggle}
              aria-expanded={queue.open}
              aria-label={queue.open ? t("chat-interactions.first_only") : t("chat-interactions.queue_position_label", { position: queue.position, total: queue.total })}
              title={queue.open ? undefined : t("chat-interactions.queue_show_all")}
              className="touch-hit shrink-0 rounded-full bg-inset px-2 py-0.5 text-submeta font-medium whitespace-nowrap text-ink-2 tabular-nums shadow-hairline transition-colors hover:text-ink"
            >
              {queue.open ? t("chat-interactions.first_only") : t("chat-interactions.queue_position", { position: queue.position, total: queue.total })}
            </button>
          )}
        </>
      ) : undefined}
      endRef={end}
      actionsBar
      actionsRef={row}
      actionsData={{ "data-card-actions": "", "data-cut": cut ? "" : undefined }}
      actionsClassName={cx("sticky -bottom-1", capped && "shrink-0", (sending || says) && "flex-wrap", says && "[&>:last-child]:order-2")}
      actions={(footer || sending || inTray && (refused || handBack)) ? (
        <>
          {says && (
            <button type="button" data-card-answers onClick={reveal} title={answers} aria-label={`${t("chat-interactions.show_card")}: ${answers}`} className="touch-hit order-1 flex min-w-0 flex-1 basis-40 items-center gap-1.5 text-left text-label text-ink-2 transition-colors hover:text-ink max-sm:order-first max-sm:basis-full">
              <Icon name="unfold" size={12} className="shrink-0 text-ink-3" />
              <span className="min-w-0 truncate">{answers}</span>
            </button>
          )}
          {sending && <p data-card-pending role="status" className="basis-full whitespace-pre-wrap break-words text-label text-ink-2 [overflow-wrap:anywhere]">{sending}</p>}
          {inTray && refused}
          {inTray && meaning}
          {footer}
          {inTray && handBack}
        </>
      ) : undefined}
    >
      <div className="mt-1.5">
        {from && <p data-permission-from title={from} className="mb-1.5 text-balance whitespace-pre-wrap break-words text-label leading-snug text-ink-3 [overflow-wrap:anywhere]">{from}</p>}
        {children}
      </div>
      {!inTray && meaning}
      {!inTray && refused}
      {!inTray && handBack && <div className="mt-1.5 flex">{handBack}</div>}
    </CardFrame>
  );
}
