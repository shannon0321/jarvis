// Shared sizes and recipes for the rows of the personal Agents. countsRefresh: the least time between two reads of their numbers,
// however many hints come.
export const SESSION_LIST_METRICS = { estimate: 44, overscan: 6, searchDelay: 250, avatar: 22, icon: 12, countsRefresh: 1500 } as const;
export const SESSION_LIST_STYLE = {
  foldButton: "touch-hit relative z-10 flex size-6 shrink-0 items-center justify-center rounded-control text-ink-3 hover:bg-hover hover:text-ink-2 [@media(pointer:coarse)]:size-11",
  personalPage: "mx-auto max-w-[760px] px-5 py-6 sm:px-8",
  personalRow: "flex items-center gap-2 px-4 py-2 hover:bg-hover",
  personalTitle: "min-w-0 flex-1 truncate text-[13px] text-ink",
  personalBadge: "rounded-full bg-accent px-1.5 text-[10.5px] font-semibold text-white tabular-nums",
  pinButton: "flex size-6 shrink-0 items-center justify-center rounded-control text-ink-3 hover:bg-hover",
} as const;
