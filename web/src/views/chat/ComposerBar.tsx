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
import { NARROW, useMedia } from "../../lib/viewport";
import { cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { ComposerQuota } from "../UsageBars";

/** Each value owns a full touch target. On narrow screens the quota moves here with the sidebar out of view. */
export function ComposerBar({ place, children }: { place?: ReactNode; children?: ReactNode }) {
  const row = useRef<HTMLDivElement>(null);
  const narrow = useMedia(NARROW);
  useTight(row);
  return (
    <div ref={row} data-composer-bar className="relative mt-1 flex min-w-0 items-center gap-x-3 pl-3 text-label text-ink-3 [--pad:.5em] @max-[520px]/composer:-mx-2 @max-[520px]/composer:gap-x-0 @max-[520px]/composer:pl-0 @max-[520px]/composer:[--pad:.25em] @max-[520px]/composer:data-tight:text-submeta @max-[320px]/composer:[--pad:.15em]">
      {narrow && <ComposerQuota />}
      {place}
      <div data-composer-setup className="flex min-h-11 max-w-[calc(100%-15rem)] min-w-0 items-center first:ml-auto first:max-w-full @max-[520px]/composer:max-w-none">{children}</div>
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

const VALUE = "flex h-11 min-w-11 items-center justify-center gap-1 rounded-chip px-(--pad) leading-7 whitespace-nowrap";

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
      className={cx(shape, tone ?? "text-ink-2 hover:text-ink aria-expanded:text-ink", "motion-safe:transition-colors duration-(--dur-touch) hover:bg-hover focus-visible:rounded-chip! disabled:pointer-events-none disabled:opacity-50 aria-expanded:bg-hover-2")}
    >
      {children}
      {arrow && <Icon name="chevron" size={10} className="shrink-0 text-ink-3 @max-[520px]/composer:hidden" />}
    </button>
  );
}

/** Place names shrink inside their own buttons, keeping the icons and the full accessible names. */
function PlacePart({ mark, word, title, onOpen, className, part }: {
  mark: IconName;
  word: string;
  title?: string;
  onOpen?: (e: MouseEvent<HTMLButtonElement>) => void;
  className?: string;
  part: "computer" | "directory" | "branch";
}) {
  const shape = cx("flex h-11 min-w-11 items-center gap-1 rounded-chip px-(--pad) whitespace-nowrap", className);
  const words = <><Icon name={mark} size={14} className="shrink-0" /><span className="truncate">{word}</span></>;
  return onOpen
    ? <button data-place-part={part} type="button" className={cx(shape, "hover:bg-hover hover:text-ink")} title={title} onMouseDown={(e) => e.preventDefault()} onClick={onOpen}>{words}</button>
    : <span data-place-part={part} className={shape} title={title}>{words}</span>;
}

export function BarPlace({ computer, computerMark = "machine", directory, branch, title, onOpen, onComputer }: {
  computer: string;
  computerMark?: IconName;
  directory?: string;
  branch?: string;
  title?: string;
  onOpen?: () => void;
  onComputer?: (e: MouseEvent<HTMLButtonElement>) => void;
}) {
  if (!computer && !directory) return null;
  return (
    <div data-composer-place className={cx("flex grow basis-0 items-center", computer && directory ? "min-w-28 @max-[520px]/composer:min-w-25" : "min-w-11")}>
      {computer && <PlacePart part="computer" mark={computerMark} word={computer} title={computer} onOpen={onComputer} />}
      {directory && <PlacePart part="directory" mark="folder" word={directory} title={title} onOpen={onOpen} className={YIELDS} />}
      {branch && <PlacePart part="branch" mark="branch" word={branch} className="max-w-40 min-w-0 shrink-[1000000] @max-[520px]/composer:hidden" />}
    </div>
  );
}
