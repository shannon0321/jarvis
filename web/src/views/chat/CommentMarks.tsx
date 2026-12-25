// Comments in the transcript (#2437, Moshi's "Comment"): selecting words shows a small "Comment" pill under the
// selection (the C key does the same), which puts the words above the input as a comment card to write the note in;
// while the comment waits there, its words stay lit in the transcript with the card's number beside them. The marks
// are drawn in the scroller's own content, so they scroll with it; they are measured again when the transcript
// re-renders or resizes (streaming, a fold opening), and go with the card when it is removed or sent.
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { createPortal } from "react-dom";
import { anchorOf } from "../../lib/comment-marks";
import { textQuote, type TextAnchor } from "../../lib/comments";
import { addQuote, useQuotes } from "../../lib/drafts";
import { focusKind } from "../../lib/shortcuts";
import { EASE } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { useChatActions } from "./chat-actions";
import { t } from "../../i18n";
import { composing } from "../../lib/send-history";

const CommentHighlights = lazy(() => import("./CommentHighlights"));

/** `jump`: brings words into view `topOffset` px from the top and keeps them there while the exchanges around them are
 *  drawn (ChatView landRow); without it, the scroller's own smooth scroll. */
export function CommentMarks({ scroller, jump }: { scroller: RefObject<HTMLDivElement | null>; jump?: (words: Range, topOffset: number) => void }) {
  const chat = useChatActions();
  const key = chat?.draftKey ?? "";
  const can = Boolean(chat?.canCompose);
  const { list } = useQuotes(key);

  // ── the pill ──
  const [pill, setPill] = useState<{ x: number; y: number } | null>(null);
  const picked = useRef<{ text: string; anchor: TextAnchor | null } | null>(null);
  const dragging = useRef(false);

  const read = useCallback(() => {
    const el = scroller.current;
    const sel = document.getSelection();
    const hide = () => {
      picked.current = null;
      setPill((p) => (p ? null : p));
    };
    if (!can || !el || !sel || sel.isCollapsed || sel.rangeCount === 0 || dragging.current) return hide();
    const range = sel.getRangeAt(0);
    const text = sel.toString().trim();
    if (!text || !el.contains(range.commonAncestorContainer)) return hide();
    const rects = range.getClientRects();
    const last = rects.length ? rects[rects.length - 1] : range.getBoundingClientRect();
    const bounds = el.getBoundingClientRect();
    // the end of the words is out of sight: nothing to hang the pill under
    if (last.bottom < bounds.top || last.bottom > bounds.bottom - 4) return hide();
    picked.current = { text, anchor: anchorOf(range) };
    const x = Math.min(Math.max(last.right - 36, 8), window.innerWidth - 112);
    const y = last.bottom + 6;
    setPill((p) => (p && p.x === x && p.y === y ? p : { x, y }));
  }, [can, scroller]);

  useEffect(() => {
    let frame = 0;
    const soon = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(read);
    };
    const down = (e: PointerEvent) => {
      if (e.target instanceof Node && scroller.current?.contains(e.target)) {
        dragging.current = true;
        picked.current = null;
        setPill(null);
      }
    };
    const up = () => {
      if (!dragging.current) return;
      dragging.current = false;
      soon();
    };
    const el = scroller.current;
    document.addEventListener("selectionchange", soon);
    document.addEventListener("pointerdown", down, true);
    document.addEventListener("pointerup", up, true);
    document.addEventListener("pointercancel", up, true);
    el?.addEventListener("scroll", soon, { passive: true });
    window.addEventListener("resize", soon);
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("selectionchange", soon);
      document.removeEventListener("pointerdown", down, true);
      document.removeEventListener("pointerup", up, true);
      document.removeEventListener("pointercancel", up, true);
      el?.removeEventListener("scroll", soon);
      window.removeEventListener("resize", soon);
    };
  }, [read, scroller]);

  const add = useCallback(() => {
    const cur = picked.current;
    if (!cur || !key) return;
    addQuote(key, textQuote(cur.text, cur.anchor ?? undefined), true);
    document.getSelection()?.removeAllRanges();
    picked.current = null;
    setPill(null);
  }, [key]);

  // C, with words picked and the keyboard not in a field
  useEffect(() => {
    if (!pill) return;
    const press = (e: KeyboardEvent) => {
      if (e.key.toLowerCase() !== "c" || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey || e.repeat || composing(e)) return;
      if (focusKind(e.target) !== "page") return;
      e.preventDefault();
      add();
    };
    window.addEventListener("keydown", press);
    return () => window.removeEventListener("keydown", press);
  }, [pill, add]);

  // ── the lit words ──
  const marks = useMemo(() => {
    let n = 0;
    const out: { id: string; n: number; anchor: TextAnchor }[] = [];
    for (const q of list) {
      if (!q.comment) continue;
      n++;
      if (q.comment.anchor && q.id) out.push({ id: q.id, n, anchor: q.comment.anchor });
    }
    return out;
  }, [list]);
  return (
    <>
      {marks.length > 0 && (
        <Suspense fallback={null}>
          <CommentHighlights scroller={scroller} jump={jump} draftKey={key} marks={marks} />
        </Suspense>
      )}
      {pill &&
        createPortal(
          <button
            type="button"
            data-comment-pill
            aria-label={t("chat-comments.pill_label")}
            onPointerDown={(e) => e.preventDefault()}
            onMouseDown={(e) => e.preventDefault()}
            onClick={add}
            className="fixed z-40 flex h-8 items-center gap-1.5 rounded-full bg-tooltip-bg pr-2 pl-3 text-[12.5px] font-medium whitespace-nowrap text-tooltip-fg shadow-overlay"
            style={{ left: pill.x, top: pill.y, animation: `pop-in 140ms ${EASE} both` }}
          >
            <Icon name="chat" size={13} />
            {t("chat-comments.pill")}
            <kbd className="rounded-[4px] border border-tooltip-border px-1 font-sans text-[10.5px] leading-[16px] text-tooltip-muted">C</kbd>
          </button>,
          document.body,
        )}
    </>
  );
}
