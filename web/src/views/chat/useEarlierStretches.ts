// The chat's live window and the committed projection of lazily loaded legacy engine history.
import { useCallback, useMemo, useState } from "react";
import { liveStretch, stretchesKey } from "../../lib/engine-switch";
import type { EngineLeg, Item } from "../../lib/types";
import type { ExpandFold } from "./fold-expansion";
import type { EarlierOptions } from "./transcript-earlier";

/** What the chat's own transcript (useTranscript, the live session's) gives the stretches. */
export interface LiveTranscript {
  items: Item[];
  history?: string;
  replaceEpoch?: number;
  hasMore: boolean;
  loading: boolean;
  loadingEarlier: boolean;
  earlierPage?: symbol;
  loadEarlier: (options?: EarlierOptions) => Promise<symbol | undefined>;
  expandFold: ExpandFold;
}

/** One earlier stretch as the chat draws it: its session's items in it, and how its folds open. */
export interface EarlierStretch {
  /** Unique in the conversation: the stretch's index and session. */
  key: string;
  index: number;
  sid: string;
  /** Its engine ("claude" / "codex"), as the row's history says. */
  agent?: string;
  items: Item[];
  expandFold: ExpandFold;
}

/** What the stretches' module tells the chat, each time it changes. */
export interface StretchesReport {
  hasMore: boolean;
  loading: boolean;
  loadEarlier: LiveTranscript["loadEarlier"];
  /** The live session's page accounted for in the rendered stretches. */
  projectedLivePage?: symbol;
  /** The earlier stretches drawn, oldest first: a new array whenever what they draw changes. */
  stretches: EarlierStretch[];
  /** The local calendar days (YYYY-MM-DD) the drawn stretches cover: the live transcript skips its own divider for
   *  them, so a day split across an engine switch gets one divider, not two. */
  dayKeys: string[];
}

/** The stretches' module's props (EarlierStretches.tsx). */
export interface StretchesHost {
  mid: string;
  sid: string;
  /** Identifies the conversation's stretches: a report for another is not used. */
  scope: string;
  /** The row's engine_history: the same array while it says the same. */
  history: readonly EngineLeg[];
  live: LiveTranscript;
  report: (scope: string, r: StretchesReport) => void;
}

export interface Stitched {
  /** The live stretch's items: what the chat draws itself, and all its rail, jumps and search cover. */
  liveItems: Item[];
  /** The live stretch has older items to load: the live session's own pages, until they reach its earlier stretch. A
   *  live session that ran an earlier stretch too (A → B → A) has its live stretch's items in a new array; otherwise
   *  they are the transcript's own. */
  liveHasMore: boolean;
  /** The earlier stretches drawn, oldest first. */
  stretches: EarlierStretch[];
  /** The calendar days the drawn stretches cover (StretchesReport.dayKeys). */
  stretchDays: readonly string[];
  /** Anything older left to load, the live session's own pages included. */
  hasMore: boolean;
  loadingEarlier: boolean;
  /** Loads what comes next going back: the live session's older page, or the next stretch's. */
  loadEarlier: LiveTranscript["loadEarlier"];
  projectedLivePage?: symbol;
  /** The stretches' module's props; null for a conversation that never switched. */
  host: StretchesHost | null;
}

const NO_STRETCHES: EarlierStretch[] = [];
const NO_DAYS: readonly string[] = [];

export function useEarlierStretches(mid: string, sid: string, history: readonly EngineLeg[] | undefined, live: LiveTranscript, windowEpoch = 0): Stitched {
  // A Manager handoff projects all segments at the logical address. Only terminal engine_history needs stitching.
  const key = live.history?.startsWith("logical:") ? "" : stretchesKey(history);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const legs = useMemo(() => key ? history : undefined, [key]);
  const { items, hasMore, loading, loadingEarlier, earlierPage, loadEarlier, expandFold } = live;
  const scope = `${mid}\u0000${sid}\u0000${key}\u0000${live.history ?? ""}\u0000${live.replaceEpoch ?? 0}\u0000${windowEpoch}`;
  const [committed, setCommitted] = useState<{ scope: string; report: StretchesReport }>();
  const projection = legs && committed?.scope === scope ? committed.report : undefined;
  const report = useCallback((scope: string, report: StretchesReport) => setCommitted({ scope, report }), []);
  const own = useMemo(() => liveStretch(items, legs, sid), [items, legs, sid]);
  const host = useMemo<StretchesHost | null>(
    () => legs ? { mid, sid, scope, history: legs, live: { items, hasMore, loading, loadingEarlier, earlierPage, loadEarlier, expandFold }, report } : null,
    [mid, sid, scope, legs, items, hasMore, loading, loadingEarlier, earlierPage, loadEarlier, expandFold, report],
  );
  return {
    liveItems: own ?? items,
    liveHasMore: hasMore && (!own || own.length === items.length),
    stretches: projection?.stretches ?? NO_STRETCHES,
    stretchDays: projection?.dayKeys ?? NO_DAYS,
    hasMore: host ? (projection?.hasMore ?? true) : hasMore,
    loadingEarlier: loadingEarlier || Boolean(projection?.loading),
    loadEarlier: projection?.loadEarlier ?? loadEarlier,
    projectedLivePage: host ? projection?.projectedLivePage : earlierPage,
    host,
  };
}
