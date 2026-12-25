import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { t } from "../../i18n";
import { onJumpToComment, rangeFor } from "../../lib/comment-marks";
import type { TextAnchor } from "../../lib/comments";
import { editNote } from "../../lib/drafts";
import { cx } from "../../ui/atoms";
import { scrollBehavior } from "../../ui/stream/motion";
import { NumberDot } from "./CommentCard";

interface Box {
  id: string;
  n: number;
  rects: { x: number; y: number; w: number; h: number }[];
}

const DOT = 16;
const FLASH_MS = 1400;

/** Measure and track transcript ranges only while a draft has anchored comments. */
export default function CommentHighlights({ scroller, jump, draftKey, marks }: {
  scroller: RefObject<HTMLDivElement | null>;
  jump?: (words: Range, topOffset: number) => void;
  draftKey: string;
  marks: { id: string; n: number; anchor: TextAnchor }[];
}) {
  const [boxes, setBoxes] = useState<Box[]>([]);
  const boxesNow = useRef(boxes);
  boxesNow.current = boxes;
  const [flash, setFlash] = useState<string | null>(null);

  const measure = useCallback(() => {
    const el = scroller.current;
    if (!el) return;
    const base = el.getBoundingClientRect();
    const out: Box[] = [];
    for (const m of marks) {
      const range = rangeFor(el, m.anchor);
      if (!range) continue;
      const rects = [...range.getClientRects()]
        .filter((r) => r.width > 0 && r.height > 0)
        .map((r) => ({ x: Math.round(r.left - base.left + el.scrollLeft), y: Math.round(r.top - base.top + el.scrollTop), w: Math.round(r.width), h: Math.round(r.height) }));
      if (rects.length) out.push({ id: m.id, n: m.n, rects });
    }
    setBoxes((prev) => (JSON.stringify(prev) === JSON.stringify(out) ? prev : out));
  }, [marks, scroller]);

  useLayoutEffect(() => {
    measure();
    const el = scroller.current;
    const content = el?.firstElementChild;
    if (!el || !content) return;
    let frame = 0;
    const soon = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(measure);
    };
    const mutations = new MutationObserver(soon);
    mutations.observe(content, { childList: true, subtree: true, characterData: true });
    const sizes = new ResizeObserver(soon);
    sizes.observe(content);
    sizes.observe(el);
    return () => {
      cancelAnimationFrame(frame);
      mutations.disconnect();
      sizes.disconnect();
    };
  }, [marks, measure, scroller]);

  // the card's click: scroll to the words and pulse them
  const marksNow = useRef(marks);
  marksNow.current = marks;
  useEffect(
    () =>
      onJumpToComment((id) => {
        const box = boxesNow.current.find((b) => b.id === id);
        const el = scroller.current;
        if (!box || !el) return false;
        const anchor = marksNow.current.find((m) => m.id === id)?.anchor;
        const words = jump && anchor ? rangeFor(el, anchor) : null;
        if (words && jump) jump(words, -el.clientHeight / 3);
        else el.scrollTo({ top: Math.max(0, box.rects[0].y - el.clientHeight / 3), behavior: scrollBehavior() });
        setFlash(id);
        window.setTimeout(() => setFlash((f) => (f === id ? null : f)), FLASH_MS);
        return true;
      }),
    [scroller, jump],
  );

  if (!boxes.length) return null;
  return (
    <div className="pointer-events-none absolute top-0 left-0 h-0 w-full" data-comment-marks>
      {boxes.map((b) => {
        const last = b.rects[b.rects.length - 1];
        return (
          <div key={b.id} data-comment-mark={b.n}>
            {b.rects.map((r, i) => (
              <span
                key={i}
                className={cx("absolute rounded-[3px] bg-accent/20 transition-shadow duration-300", flash === b.id && "shadow-[0_0_0_2px_var(--accent)]")}
                style={{ left: r.x - 1, top: r.y, width: r.w + 2, height: r.h }}
              />
            ))}
            <button
              type="button"
              tabIndex={-1}
              aria-label={t("chat-comments.comment_n", { n: b.n })}
              onClick={() => draftKey && editNote(draftKey, b.id)}
              className="pointer-events-auto absolute flex cursor-pointer items-center justify-center rounded-full"
              // like a footnote mark: after the words, a little above their line
              style={{ left: last.x + last.w - 2, top: last.y - DOT / 2, width: DOT, height: DOT }}
            >
              <NumberDot n={b.n} />
            </button>
          </div>
        );
      })}
    </div>
  );
}
