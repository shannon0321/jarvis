// A line on a stretch's rail (views/chat/WorkGroup.tsx), as Codex draws a call: its mark and its words, nothing boxed. Calls,
// thoughts and receipts share it, so a mixed list reads as one (cindy's activityRowChrome).

/** Airy, without a box under the pointer: its words and chevron brighten. On a touch screen a row is a finger tall (40). */
export const ROW_CHROME = "flex w-full min-w-0 gap-2.5 rounded-[8px] min-h-[34px] px-1.5 py-[3px] [@media(pointer:coarse)]:min-h-10 text-left";
export const ROW_HOVER = "group select-none transition-colors duration-150 ease-(--ease-out-strong) motion-reduce:transition-none";
export const STATUS_SLOT = "inline-flex h-[18px] w-4 shrink-0 items-center justify-center text-tool-ink";
export const CHEVRON_SLOT = "inline-flex size-[18px] shrink-0 items-center justify-center text-tool-ink/75 transition-[color,transform] duration-150 ease-(--ease-out-strong) group-hover:text-ink motion-reduce:transition-none";
/** Under the pointer a chevron that points to the right steps that way; one that points down stays where it is. */
export const CHEVRON_STEP = "group-hover:translate-x-[1.5px] motion-reduce:group-hover:translate-x-0";
/** A closed row's chevron: there for the pointer and the keyboard, and always where neither is. */
export const CHEVRON_ON_HOVER = "opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100 [@media(hover:none)]:opacity-100";
