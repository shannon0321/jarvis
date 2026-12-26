import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { t } from "../../i18n";
import { useLightLayer } from "../../lib/back-close";
import { cx } from "./cx";
import { EASE } from "./easing";
import { IconButton } from "./IconButton";
import { CARD_OUT, EXIT_MS, useExit } from "./overlay-exit";
import { SHEET_QUERY, useEscapeClose, useMedia, useModalFocus } from "../overlay";
import { useOpenTurn } from "../page-turn";
import { BackButton, PageBar, PHONE_PAGE, usePhonePage } from "../PageHead";

const SHEET_OUT: Keyframe[] = [{ transform: "none" }, { transform: "translateY(100%)" }];

const REVEAL_MARGIN = 8;

/** Scrolls `scroller` so the field focused in it is in sight: its top when it is taller than the room. */
function revealFocused(scroller: HTMLElement | null) {
  const field = document.activeElement;
  if (!scroller || !(field instanceof HTMLElement) || !field.matches("input, textarea, [contenteditable]") || !scroller.contains(field)) return;
  const box = scroller.getBoundingClientRect();
  const r = field.getBoundingClientRect();
  if (r.top < box.top + REVEAL_MARGIN || r.height > box.height - 2 * REVEAL_MARGIN) scroller.scrollTop += r.top - box.top - REVEAL_MARGIN;
  else if (r.bottom > box.bottom - REVEAL_MARGIN) scroller.scrollTop += r.bottom - box.bottom + REVEAL_MARGIN;
}

/** A sheet's body, once the keyboard has made the sheet shorter (--kb-h), scrolls its focused field back into sight.
 *  By hand, inside the sheet: a document-level scrollIntoView could pan iOS's visual viewport away from --kb-top.
 *  A frame later, so the keyboard's variables are written and the sheet laid out at its new height. */
function useSheetReveal(body: React.RefObject<HTMLDivElement | null>, on: boolean) {
  useEffect(() => {
    if (!on) return;
    const vv = window.visualViewport;
    let frame = 0;
    const later = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => revealFocused(body.current));
    };
    // the visual viewport on iOS; the window on Android, where the keyboard resizes the page itself
    vv?.addEventListener("resize", later);
    window.addEventListener("resize", later);
    return () => {
      cancelAnimationFrame(frame);
      vv?.removeEventListener("resize", later);
      window.removeEventListener("resize", later);
    };
  }, [body, on]);
}

/** From this width on a dialog holds a list, a form or steps: on a phone it is a page of its own. */
const PAGE_WIDTH = 480;

/** A modal. Wide: a card in the middle of the page. Phone width (max-sm): a sheet up from the bottom of what the
 *  keyboard leaves visible (--kb-top / --kb-h), at most 90% of it, its body scrolling between the title and the footer;
 *  one made wide has all of the screen. Either way Back closes it, the focus moves in, Tab stays in, and goes back where it was when it closes
 *  (unless the close moved it elsewhere). */
export function Dialog({
  open: asked,
  onClose,
  held = false,
  title,
  children,
  width = 440,
  footer,
  labelledBy,
  describedBy,
}: {
  open: boolean;
  onClose: () => void;
  /** Something typed here, or shown only once, would be lost: a press outside, Escape and Back leave it open.
   *  The close button and the footer's buttons still close it. */
  held?: boolean;
  title?: React.ReactNode;
  children: React.ReactNode;
  width?: number;
  footer?: React.ReactNode;
  /** With no `title`: the id of the heading the body draws itself (a confirmation laid out as one block). */
  labelledBy?: string;
  /** The id of the text that says what the dialog asks. */
  describedBy?: string;
}) {
  const panel = useRef<HTMLDivElement>(null);
  const titleId = useId();
  const sheet = useMedia(SHEET_QUERY);
  const under = usePhonePage(), page = sheet && under !== null && width >= PAGE_WIDTH;
  const open = useOpenTurn(page, asked);
  // a Back that found it held has taken its history entry: the next one gets an entry of its own
  const [entry, setEntry] = useState(0);
  useLightLayer(open, () => (held ? setEntry((n) => n + 1) : onClose()), true, entry);
  useEscapeClose(open, () => { if (!held) onClose(); });
  // The dialog itself takes the focus, so a phone's keyboard does not come up for its first field (one with autoFocus
  // took it already). On close it goes back to the opener, unless the close moved it outside on purpose.
  useModalFocus(panel, open);
  const body = useRef<HTMLDivElement>(null);
  useSheetReveal(body, open && sheet);
  const backdrop = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!open) return;
    if (body.current) body.current.scrollTop = 0;
    if (backdrop.current) backdrop.current.scrollTop = 0;
  }, [open]);
  // what it showed when last open: a caller may clear what the body reads once it is closed, while it still leaves
  const kept = useRef({ title, children, footer });
  if (open) kept.current = { title, children, footer };
  // one clock for the dim and what stands on it; the dim is the panel's parent, so only its ground fades
  const ms = sheet ? EXIT_MS.sheet : EXIT_MS.card;
  const exit = useExit(open, ms, () => [
    backdrop.current?.animate([{}, { backgroundColor: "transparent" }], { duration: ms, easing: EASE, fill: "forwards" }),
    panel.current?.animate(sheet ? SHEET_OUT : CARD_OUT, { duration: ms, easing: EASE, fill: "forwards" }),
  ]);
  if (page ? !open : !exit.mounted) return null;
  const shown = open ? { title, children, footer } : kept.current;
  const style: React.CSSProperties & { "--dialog-w": string } = { "--dialog-w": `${width}px` };
  return createPortal(
    <div
      ref={backdrop}
      data-closing={exit.leaving || undefined}
      inert={exit.leaving || undefined}
      className={page ? cx("z-40", PHONE_PAGE) : "fixed inset-0 z-40 flex items-start justify-center overflow-y-auto bg-[#141413]/30 px-4 pt-[12vh] pb-8 transition-[background-color] duration-(--dur-state) ease-out-strong starting:bg-transparent dark:bg-black/55 max-sm:top-(--kb-top) max-sm:bottom-auto max-sm:h-(--kb-h) max-sm:items-end max-sm:overflow-hidden max-sm:p-0 max-sm:duration-(--dur-layout)"}
      onMouseDown={(e) => {
        if (e.target !== e.currentTarget) return;
        // The default mousedown focus change would blur the opener just after closing restores focus.
        e.preventDefault();
        if (!held) onClose();
      }}
    >
      {/* A column either way, so a tall body scrolls between the title and the footer: the card stops short of the
          backdrop's bottom padding (12vh above it, pb-8 below), the sheet at 90% of what the keyboard leaves. */}
      <div
        ref={panel}
        role="dialog"
        aria-modal={open || undefined}
        aria-labelledby={shown.title ? titleId : labelledBy}
        aria-describedby={describedBy}
        tabIndex={-1}
        className={page ? "flex min-h-0 flex-1 flex-col outline-none" : "flex max-h-[calc(88vh-(--spacing(8)))] w-full max-w-(--dialog-w) animate-[slide-up_var(--dur-state)_var(--ease-out-strong)_both] flex-col overflow-hidden rounded-[16px] bg-surface shadow-overlay outline-none max-sm:max-h-[calc(var(--kb-h)*0.9)] max-sm:max-w-none max-sm:animate-none max-sm:rounded-b-none max-sm:transition-transform max-sm:duration-(--dur-layout) max-sm:ease-(--ease-out-strong) max-sm:starting:translate-y-full"}
        style={style}
      >
        {shown.title && (page ? (
          <header className="flex h-12 shrink-0 items-center gap-2 border-b border-line px-3">
            <BackButton to={under.name} onBack={onClose} />
            <h2 id={titleId} className="min-w-0 flex-auto truncate text-[14px] font-semibold text-ink">{shown.title}</h2>
          </header>
        ) : (
          <div className="flex shrink-0 items-center justify-between gap-3 px-5 pt-4 pb-1.5">
            <h2 id={titleId} className="min-w-0 font-serif text-[16px] leading-snug font-semibold tracking-[-0.012em] break-words text-ink">{shown.title}</h2>
            <IconButton icon="x" label={t("ui-atoms.close")} onClick={onClose} size={28} iconSize={14} />
          </div>
        ))}
        <div ref={body} data-dialog-body className={cx("min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 pt-2.5 pb-4 [overflow-anchor:none]", !shown.footer && "max-sm:pb-[calc(16px+env(safe-area-inset-bottom))]")}>
          {page ? <PageBar.Provider value={{ name: typeof shown.title === "string" ? shown.title : under.name, under: under.name, phone: {} }}>{shown.children}</PageBar.Provider> : shown.children}
        </div>
        {/* data-dialog-footer: what a toast on a phone keeps clear of (Toasts) */}
        {shown.footer && <div data-dialog-footer className="flex shrink-0 items-center justify-end gap-2 border-t border-line/60 bg-surface px-5 py-3 max-sm:pb-[calc(10px+env(safe-area-inset-bottom))]">{shown.footer}</div>}
      </div>
    </div>,
    document.body,
  );
}
