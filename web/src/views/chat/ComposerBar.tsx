// The row under a message box, the same in the main conversation, in an Agent's, for a new Agent and for a first message. At its right
// how the words are taken: the model, how hard it thinks, what it may do without asking. At its left where they go. Flat words on the
// page: each value is a press of its own and opens its choice over the row.
//
// It stays in sight under every box. The owner asked for exactly this row on 2026-11-12 (#5324). On 2026-12-25 it had moved into the
// title's menu for some hours, and the owner asked twice for it back, by name: the model, the thinking effort, the computer and the
// directory. None of the four may be missing, on a phone neither.
//
// And it is one line. On the owner's phone it took two, and at 13:15 that day they asked for all of it in one line, the permission as an
// icon alone, and smaller type for the whole of it rather than a second line.
import { useLayoutEffect, useRef, type MouseEvent, type ReactNode, type Ref, type RefObject } from "react";
import { cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";

/** The row, 28 px high whatever it says, so that the box over it never moves with a word. The values stand whole, and the place takes what
 *  they leave: at least the 15 rem a computer and a directory need, which a very long model name gives up. A narrow box (a phone) has no
 *  arrows and no branch, and while its words do not fit (`useTight`) they are smaller and closer. Past that the directory ends in "…", then
 *  the computer, and last a very long model name. `--pad`: half the room between two parts.
 *  To a finger the last value's field reaches past it towards the edge of the screen. So for one the row's own box runs 16 px into the
 *  page's margin and pads that back, and no field is outside the row. In a narrow box it pads a pixel more: the smaller the type, the
 *  narrower that value and the further its field reaches, to 20.65 px. */
export function ComposerBar({ place, children }: { place?: ReactNode; children?: ReactNode }) {
  const row = useRef<HTMLDivElement>(null);
  useTight(row);
  return (
    <div ref={row} data-composer-bar className="mt-1.5 flex min-w-0 items-center gap-x-4.5 pr-1.5 pl-5 text-label text-ink-3 [--pad:.5em] pointer-coarse:-mr-4 pointer-coarse:pr-5.5 @max-[520px]/composer:gap-x-[calc(2*var(--pad))] @max-[520px]/composer:pr-1 @max-[520px]/composer:pl-3 @max-[520px]/composer:[--pad:.42em] @max-[520px]/composer:data-tight:text-[11px] @max-[520px]/composer:data-tight:[--pad:.35em] @max-[320px]/composer:data-tight:text-[10.5px] pointer-coarse:@max-[520px]/composer:pr-5.25">
      {place}
      <div data-composer-setup className="-ml-(--pad) flex min-h-7 max-w-[calc(100%-15rem)] min-w-0 items-center first:ml-auto first:max-w-full @max-[520px]/composer:max-w-none">{children}</div>
    </div>
  );
}

/** Marks a row that is narrower than its words, `data-tight`. They are measured at their full size, before the page is painted: as the row
 *  comes, and as its width or a word in it changes. */
function useTight(row: RefObject<HTMLDivElement | null>) {
  useLayoutEffect(() => {
    const el = row.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const width = () => el.getBoundingClientRect().width;
    const measure = () => {
      el.removeAttribute("data-tight");
      el.style.width = "max-content";
      const needs = width();
      el.style.width = "";
      el.toggleAttribute("data-tight", needs > width());
    };
    measure();
    const sized = new ResizeObserver(measure), said = new MutationObserver(measure);
    sized.observe(el);
    said.observe(el, { subtree: true, childList: true, characterData: true });
    return () => { sized.disconnect(); said.disconnect(); };
  }, [row]);
}

/** What gives way, alone as long as it can. The ratio is this large on purpose: 1000 still takes a few hundredths of a pixel from the
 *  word beside it, and that is enough for a browser to end that word in "…" too. */
export const YIELDS = "shrink-[1000000]";

const VALUE = "flex h-7 items-center gap-1 rounded-chip px-(--pad) leading-7 whitespace-nowrap";

/** One value of the row. `onOpen` opens its choice; without it there is nothing to choose, and the words are only there to be read. */
export function BarValue({ label, title, tone, shrinks = "shrink-0", arrow = true, open, onOpen, popup = "menu", disabled, buttonRef, children, ...data }: {
  /** What it is and what it is now, for a screen reader. */
  label: string;
  title?: string;
  /** Its ink, where that says something. */
  tone?: string;
  /** How it gives way where the row is too short for all of it; else it stands whole. */
  shrinks?: string;
  /** The arrow of a choice, where the row has room for it. */
  arrow?: boolean;
  open?: boolean;
  onOpen?: (e: MouseEvent<HTMLButtonElement>) => void;
  popup?: "menu" | "dialog";
  disabled?: boolean;
  buttonRef?: Ref<HTMLButtonElement>;
  children: ReactNode;
} & { [name: `data-${string}`]: string | undefined }) {
  const shape = cx(VALUE, shrinks);
  if (!onOpen) {
    return (
      <span {...data} title={title} className={cx(shape, tone ?? "text-ink-3")}>
        <span className="sr-only">{label}</span>
        <span aria-hidden className="contents">{children}</span>
      </span>
    );
  }
  return (
    <button
      {...data}
      ref={buttonRef}
      type="button"
      aria-haspopup={popup}
      aria-expanded={Boolean(open) && !disabled}
      aria-label={label}
      title={title}
      disabled={disabled}
      // the caret stays in the message box (Tab still reaches the value)
      onMouseDown={(e) => e.preventDefault()}
      onClick={onOpen}
      // to a finger the last one reaches out towards the edge of the screen, not over the one before it
      className={cx(shape, tone ?? "text-ink-2 hover:text-ink aria-expanded:text-ink", "touch-hit transition-colors duration-150 last:pointer-coarse:before:right-[min(0px,calc(100%-44px))] last:pointer-coarse:before:left-0 hover:bg-hover focus-visible:rounded-chip! disabled:pointer-events-none disabled:opacity-50 aria-expanded:bg-hover-2")}
    >
      {children}
      {arrow && <Icon name="chevron" size={10} className="shrink-0 text-ink-3 @max-[520px]/composer:hidden" />}
    </button>
  );
}

/** One part of it. A name that has to give way keeps its mark and `least` of its room, in digits: 7 are five letters and the "…". One that is
 *  hardly longer than that stands whole. */
function PlacePart({ mark, word, least = 7, className }: { mark: IconName; word: string; least?: number; className?: string }) {
  return (
    <span className={cx("grid items-center gap-x-1", className)} style={{ gridTemplateColumns: `auto ${word.length > 7 ? `minmax(${least}ch, max-content)` : "max-content"}` }}>
      <Icon name={mark} size={14} />
      <span className="truncate">{word}</span>
    </span>
  );
}

/** Where the words go, each part after its mark: on a computer, in a directory, and on a branch where that has room too. `computerMark`:
 *  what the computer is drawn as, as everywhere else (lib/computer-icon.ts). `onOpen`: a press shows the files there. */
export function BarPlace({ computer, computerMark = "machine", directory, branch, title, onOpen }: { computer: string; computerMark?: IconName; directory?: string; branch?: string; title?: string; onOpen?: () => void }) {
  if (!computer && !directory) return null;
  const words = (
    // one line high and wrapping: a branch that does not fit is on a second line, out of sight
    <span className="flex h-7 flex-wrap items-center gap-x-3 overflow-hidden leading-7">
      <span className="flex max-w-full items-center gap-x-[calc(2*var(--pad))]">
        {computer && <PlacePart mark={computerMark} word={computer} least={5} />}
        {directory && <PlacePart mark="folder" word={directory} className={YIELDS} />}
      </span>
      {branch && <PlacePart mark="branch" word={branch} className="max-w-40 @max-[520px]/composer:hidden" />}
    </span>
  );
  return (
    <div data-composer-place className="flex max-w-full min-w-min grow basis-0">
      {onOpen
        ? <button type="button" title={title} onMouseDown={(e) => e.preventDefault()} onClick={onOpen} className="touch-hit min-w-0 rounded-chip text-left transition-colors duration-150 hover:text-ink">{words}</button>
        : <span title={title} className="min-w-0">{words}</span>}
    </div>
  );
}
