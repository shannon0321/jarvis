import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { focusTaken } from "../../lib/dock-focus";
import { hasFinePointer, useMedia } from "../../lib/viewport";
import { cx } from "../../ui/atoms";
import { COMPACT_COMPOSER, COMPOSER_LINES, lineCount, offersExpand } from "./composer-grow";
import { INPUT_MAX } from "./dock";

export function useComposerField(input: RefObject<HTMLTextAreaElement | null>, {
  draft, draftKey, disabled, autoFocus, editingPrompt, composing,
}: {
  draft: string;
  draftKey: string;
  disabled?: boolean;
  autoFocus?: boolean;
  editingPrompt: boolean;
  composing: boolean;
}) {
  // Cache only the measured height cap and overflow, shared by both widths; phones also offer Expand.
  const compact = useMedia(COMPACT_COMPOSER);
  const [grow, setGrow] = useState({ cap: 0, over: false });
  const [expanded, setExpanded] = useState(false);
  // the caret to put back in the box when the full editor closes
  const collapsedSel = useRef<[number, number] | null>(null);
  useEffect(() => {
    // not on a touch screen alone: there the focus brings the keyboard up over the conversation just opened. Nor when
    // the person already went to another field or a dialog by then.
    if (editingPrompt || !autoFocus || !hasFinePointer()) return;
    const timer = setTimeout(() => {
      const el = input.current;
      if (el && !focusTaken(document.activeElement, el)) el.focus({ preventScroll: true });
    }, 0);
    return () => clearTimeout(timer);
  }, [draftKey, autoFocus, editingPrompt]);
  // the words the box was last measured with: while it only grows past the cap, it is not measured again
  const sizedFor = useRef({ draft: "", compact });
  useLayoutEffect(() => {
    const el = input.current;
    if (!el) return;
    const was = sizedFor.current;
    const breaks = (text: string) => text.split("\n").length;
    const grows = was.compact === compact && draft.length >= was.draft.length && breaks(draft) >= breaks(was.draft);
    // Mid-composition, or past the six-line cap and only growing, the box is not collapsed to measure: its scrollHeight
    // already covers the words, and a collapse would throw its scroll to the top and make the IME's candidates flicker.
    // It shrinks when the composition ends (this runs again then).
    if (composing || (grow.over && grows)) {
      const h = el.scrollHeight;
      if (h > el.clientHeight) el.style.height = `${h}px`;
      return;
    }
    // Measuring collapses the box to 0 for one layout: its parent holds its height meanwhile. Otherwise the chat above
    // grows by the box's height for that layout, the browser clamps the chat's scroll offset to the taller view, and
    // with the box back the chat sits that much above its newest line (#5375). Under the cap the chat's own
    // ResizeObserver brought the end back; at the cap the chat's height no longer changes, so every key left it there.
    const holder = el.parentElement;
    const held = holder?.style.minHeight ?? "";
    if (holder) holder.style.minHeight = `${holder.getBoundingClientRect().height}px`;
    sizedFor.current = { draft, compact };
    // the collapse resets the box's own scroll: put it back, or a long draft jumps to its first line on every key
    const top = el.scrollTop;
    el.style.height = "0px";
    const h = el.scrollHeight;
    // Both widths use the measured six-line cap before paint; CSS leaves room for Send in very short viewports.
    // Longer drafts scroll inside the same native textarea.
    el.style.height = `${Math.max(h, 24)}px`;
    el.scrollTop = top;
    if (holder) holder.style.minHeight = held;
    const css = getComputedStyle(el);
    const line = parseFloat(css.lineHeight) || 24;
    const pad = (parseFloat(css.paddingTop) || 0) + (parseFloat(css.paddingBottom) || 0);
    const cap = COMPOSER_LINES * line + pad;
    const over = offersExpand(lineCount(h - pad, line), COMPOSER_LINES);
    setGrow((g) => (g.cap === cap && g.over === over ? g : { cap, over }));
  }, [draft, compact, grow.over, composing]);
  const showExpand = compact && grow.over && !disabled;
  const fieldMetrics = cx("composer-text px-1 py-px", showExpand && "pr-8");
  useEffect(() => {
    if (!compact || disabled) setExpanded(false);
  }, [compact, disabled]);
  // Back from the full editor: the caret where it was there, in the box.
  useEffect(() => {
    if (expanded || !collapsedSel.current) return;
    const el = input.current;
    const [a, b] = collapsedSel.current;
    collapsedSel.current = null;
    if (!el) return;
    el.focus({ preventScroll: true });
    el.setSelectionRange(a, b);
  }, [expanded]);


  return {
    expanded, showExpand, fieldMetrics,
    maxHeight: grow.cap ? `min(${grow.cap}px, ${INPUT_MAX})` : INPUT_MAX,
    expand: () => setExpanded(true),
    collapse: (selection: [number, number]) => {
      collapsedSel.current = selection;
      setExpanded(false);
    },
  };
}
