import { createContext, useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { t } from "../i18n";
import { copyText, cx } from "./atoms";
import { Chevron, CopyMark } from "./icons/IconTurn";

/** The reply around these blocks is still being written: its quotes do not fold yet (they would fold and open as the
 *  words came). Markdown provides it. */
export const ReplyStreaming = createContext(false);

/** A code block's title bar, as Telegram draws it (#2984): the fence's language on the left (none when it names
 *  none), Copy on the right, which takes the whole block. Copy is 24 px drawn, 44 px to the finger (`touch-hit`). */
export function CodeBar({ lang, onCopy }: { lang: string; onCopy: () => void }) {
  return (
    <div className="flex h-8 items-center gap-2 border-b border-line/60 bg-transparent pr-1.5 pl-3 text-label text-ink-3" data-code-bar>
      {lang && <span className="min-w-0 truncate font-mono text-submeta font-medium">{lang}</span>}
      <button
        type="button"
        aria-label={t("ui-markdown.copy_code")}
        onClick={onCopy}
        className="ml-auto flex h-6 touch-hit items-center gap-1 rounded-chip px-1.5 whitespace-nowrap transition-[background-color,color,transform] duration-150 hover:bg-hover-2 hover:text-ink focus-visible:text-ink active:scale-[0.97]"
      >
        <CopyMark size={13} />
        {t("ui-markdown.copy")}
      </button>
    </div>
  );
}

/** Inline code: a click copies it (#2984), as Telegram does. Not inside a link (a path that opens is a link, and the
 *  link goes first), and not at the end of a drag that selected words; Enter or Space with it focused copies too. */
export function copyInlineCode(e: React.MouseEvent<HTMLElement> | React.KeyboardEvent<HTMLElement>) {
  const el = e.currentTarget;
  if (el.closest("a")) return;
  if ("key" in e && e.key !== "Enter" && e.key !== " ") return;
  if (!("key" in e) && window.getSelection()?.toString()) return;
  e.preventDefault();
  void copyText(el.textContent ?? "");
}

/** About four lines of a quote show while it is folded. */
const FOLD_PX = 104;

/** A quote in a reply (styles.css `.prose-j blockquote`): the bar down its left says it is one, no box and no mark. A long one is
 *  folded to about four lines, fading out; a click on it opens it, its chevron folds it again. */
export function ReplyQuote({ children }: { children?: ReactNode }) {
  const streaming = useContext(ReplyStreaming);
  const body = useRef<HTMLDivElement>(null);
  const [long, setLong] = useState(false);
  const [open, setOpen] = useState(false);
  useLayoutEffect(() => {
    const el = body.current;
    if (el) setLong(el.scrollHeight > FOLD_PX + 24);
  }, [children]);
  const folds = long && !streaming;
  const folded = folds && !open;
  return (
    <blockquote className="relative" data-reply-quote>
      <div
        ref={body}
        onClick={folded ? () => setOpen(true) : undefined}
        className={cx(
          folds && "pr-7",
          folded && "cursor-pointer overflow-hidden [mask-image:linear-gradient(to_bottom,black_65%,transparent)]",
        )}
        style={folded ? { maxHeight: FOLD_PX } : undefined}
      >
        {children}
      </div>
      {folds && (
        <button
          type="button"
          aria-expanded={open}
          aria-label={open ? t("ui-markdown.quote_less") : t("ui-markdown.quote_more")}
          onClick={() => setOpen((o) => !o)}
          className="absolute right-0 bottom-0.5 flex size-6 touch-hit items-center justify-center rounded-chip text-ink-3 transition-colors duration-150 hover:bg-hover hover:text-ink"
          data-quote-fold
        >
          <Chevron open={open} from="down" size={14} />
        </button>
      )}
    </blockquote>
  );
}

type HNode = { type: string; tagName?: string; value?: string; properties?: Record<string, unknown>; children?: HNode[] };

/** A rehype plugin, last: inline code inside a link (a path that opens, a written link) is marked `data-linked`, so
 *  it stays the link's and is not a copy button of its own inside it (Markdown's `code`). Inline code in a table cell
 *  of at most 24 characters is marked `data-chip`: styles.css keeps it whole on one line (#9146). A side of inline code
 *  whose words beside it end or start with a CJK letter is marked in `data-gap` (`s` before it, `e` after it), and
 *  styles.css leaves a little room there (#9477): with no background, code written straight against Chinese words ran into them. Not beside
 *  a space or CJK punctuation, which have room of their own. Only plain words count (the first screen's bytes): code
 *  after bold words or alone in a link gets none. */
export function rehypeLinkedCode() {
  return (tree: HNode) => mark(tree, false, false);
}

/** Words that end, or start, with a CJK letter (one range here for the first screen's bytes). CJK punctuation
 *  (U+3000–303F, the full-width forms) is outside it. Read from an element or nothing, `undefined` is no letter. */
const CJK_END = /[\u3400-\u9fff]$/, CJK_START = /^[\u3400-\u9fff]/;

function mark(node: HNode, inLink: boolean, inCell: boolean) {
  const kids = node.children ?? [];
  kids.forEach((c, i) => {
    if (c.type !== "element") return;
    if (c.tagName === "code" || c.tagName === "entity-ref") {
      const gap = (CJK_END.test(kids[i - 1]?.value!) ? "s" : "") + (CJK_START.test(kids[i + 1]?.value!) ? "e" : "");
      if (c.tagName === "code") {
        c.properties = { ...c.properties, ...(inLink && { dataLinked: true }), ...(inCell && c.children?.length === 1 && c.children[0].value!.length <= 24 && { dataChip: true }), ...(gap && { dataGap: gap }) };
      } else if (gap) {
        c.properties = { ...c.properties, dataGap: gap };
      }
    }
    mark(c, inLink || c.tagName === "a" || c.tagName === "entity-ref", inCell || c.tagName === "td");
  });
}
