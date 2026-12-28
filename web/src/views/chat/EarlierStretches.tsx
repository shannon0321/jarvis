import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useSyncExternalStore } from "react";
import { planStretches, sameItems, splitStretches, stretchWindows } from "../../lib/engine-stretches";
import type { ConversationRole } from "../../lib/conversation-role";
import { buildTaskIndex } from "../../lib/tasks";
import { useAssistantName } from "../../lib/assistant-identity";
import { presentChat } from "../../lib/chat-lines";
import { type ChatLine } from "../../lib/timeline-types";
import { namedPictures } from "../../lib/turn-images";
import { NO_WORKFLOW_CALLS } from "../../lib/workflows";
import { Button } from "../../ui/atoms";
import { t } from "../../i18n";
import { DayLine } from "../assistant/Tasks";
import { ChatActionsContext, useChatActions, type ChatActions } from "./chat-actions";
import { ChatContext, useChatContext, type ChatContextValue } from "./chat-context";
import { ChatLineView } from "./Lines";
import { dayRowKey, withDayDividers, type ChatDayRow } from "./day-dividers";
import type { ExpandFold } from "./fold-expansion";
import { legacyStretchReader } from "./legacy-stretch-reader";
import { TranscriptWindow, WINDOW_MIN_ROWS } from "./transcript-window";
import type { EarlierStretch, LiveTranscript, StretchesHost } from "./useEarlierStretches";

type Offscreen = (line: ChatLine) => boolean;

const NO_STRETCHES: EarlierStretch[] = [];
const NO_SUBAGENTS: never[] = [];
const stretchRowId = (row: ChatDayRow) => row.id;
const stretchRowHeight = (row: ChatDayRow) => row.kind === "line" && row.line.kind === "segment" ? 148 : 42;

/** Renders read-only physical stretches above the active terminal session. */
export default memo(function EarlierStretches({ mid, sid, scope, history, live, report, offscreen, role }: StretchesHost & { offscreen?: Offscreen; role: ConversationRole }) {
  const reader = useMemo(() => legacyStretchReader(mid), [mid, scope]);
  const { sources, earlierPage: page, loadingEarlier: loading, earlierError: error } = useSyncExternalStore(reader.subscribe, reader.snapshot);
  useEffect(reader.activate, [reader]);

  const windows = useMemo(() => stretchWindows(history, sid), [history, sid]);
  const plan = useMemo(() => planStretches(windows, (source) => source === sid
    ? { ready: !live.loading, items: live.items, hasMore: live.hasMore }
    : sources.get(source)), [windows, sid, live.loading, live.items, live.hasMore, sources]);
  const next = plan.next === undefined ? undefined : windows[plan.next].sid;
  const { loadEarlier: loadLive, earlierPage, expandFold } = live;
  // Keep the callback stable while pages arrive, without redirecting a callback from a replaced window.
  const cursor = useRef({ reader, next, loadLive });
  cursor.current = { reader, next, loadLive };
  const loadEarlier = useCallback<LiveTranscript["loadEarlier"]>((options) => {
    const target = cursor.current;
    if (target.reader !== reader || target.next === undefined) return Promise.resolve(undefined);
    return target.next === sid ? target.loadLive(options) : reader.load(target.next, options);
  }, [reader, sid]);

  const folds = useMemo(() => {
    const out = new Map<string, ExpandFold>();
    for (const w of windows) {
      if (w.sid !== sid && !out.has(w.sid)) out.set(w.sid, (fold, signal, batch) => reader.expandOther(w.sid, fold, signal, batch));
    }
    return out;
  }, [windows, sid, reader]);
  const earlierItems = useMemo(() => {
    const split = new Map<number, EarlierStretch["items"]>();
    for (const [source, { items }] of sources) {
      for (const [index, rows] of splitStretches(items, windows, source)) split.set(index, rows);
    }
    return split;
  }, [windows, sources]);
  const returnsToLive = windows.some((w) => !w.live && w.sid === sid);
  const liveItemsToSplit = returnsToLive ? live.items : undefined;
  const liveItemsByStretch = useMemo(() => liveItemsToSplit && splitStretches(liveItemsToSplit, windows, sid), [windows, sid, liveItemsToSplit]);
  const last = useRef(NO_STRETCHES);
  const stretches = useMemo(() => {
    const previous = last.current;
    const byKey = new Map(previous.map((stretch) => [stretch.key, stretch]));
    const drawn = plan.shown.map((index): EarlierStretch => {
      const w = windows[index];
      const key = `${index}:${w.sid}`;
      const expand = w.sid === sid ? expandFold : folds.get(w.sid)!;
      const items = (w.sid === sid ? liveItemsByStretch?.get(index) : earlierItems.get(index)) ?? [];
      const was = byKey.get(key);
      return was && was.agent === w.agent && was.expandFold === expand && sameItems(was.items, items)
        ? was
        : { key, index, sid: w.sid, agent: w.agent, items, expandFold: expand };
    });
    return drawn.length === previous.length && drawn.every((stretch, i) => stretch === previous[i]) ? previous : drawn;
  }, [plan.shown, windows, sid, earlierItems, liveItemsByStretch, expandFold, folds]);
  last.current = stretches;
  const name = useAssistantName(); // some of their lines name the assistant

  const { rows, dayKeys } = useMemo(() => {
    // Derive the live divider guard from the exact rows that the earlier windows draw.
    const seen = new Set<string>();
    const now = Date.now();
    const rows = stretches.map((stretch) => {
      const lines = presentChat(stretch.items, { role }).lines.map((line) => ({ ...line, id: `${stretch.key}/${line.id}` }));
      return withDayDividers(lines, now, { includeLeadingDay: true }).filter((row) => {
        const day = dayRowKey(row);
        if (day === undefined) return true;
        if (seen.has(day)) return false;
        seen.add(day);
        return true;
      });
    });
    return { rows, dayKeys: [...seen] };
  }, [stretches, role, name]);
  const hasMore = next !== undefined;
  useLayoutEffect(() => {
    report(scope, { hasMore, loading, loadEarlier, stretches, dayKeys, projectedLivePage: earlierPage });
    reader.committed(page);
  }, [report, scope, hasMore, loading, loadEarlier, stretches, dayKeys, earlierPage, page, reader]);

  const retry = () => void loadEarlier({ retry: true });
  if (!stretches.length && !error) return null;
  return (
    <>
      {error && (
        <div role="alert" className="flex flex-col items-center gap-2 py-2 text-center" data-engine-stretch-error>
          <p className="text-[13px] text-ink-2 [overflow-wrap:anywhere]">{t("chat-engine.earlier_failed", { error })}</p>
          <Button onClick={retry} icon="retry">{t("chat-chatview.retry")}</Button>
        </div>
      )}
      {stretches.map((s, i) => <StretchLines key={s.key} mid={mid} stretch={s} rows={rows[i]} offscreen={offscreen} isMain={role === "main"} />)}
    </>
  );
});

const StretchLines = memo(function StretchLines({ mid, stretch, rows, offscreen, isMain }: { mid: string; stretch: EarlierStretch; rows: ChatDayRow[]; offscreen?: Offscreen; isMain: boolean }) {
  const base = useChatContext();
  const actions = useChatActions();
  const { items, key, sid } = stretch;
  const tasks = useMemo(() => buildTaskIndex(items), [items]);
  const ctx = useMemo<ChatContextValue>(
    () => ({ tasks, subagents: NO_SUBAGENTS, scope: `${mid}/${sid}:${key}:`, workflowCalls: NO_WORKFLOW_CALLS, lineStyle: base.lineStyle }),
    [tasks, mid, sid, key, base.lineStyle],
  );
  const readOnly = useMemo<ChatActions | null>(
    () => (actions ? { ...actions, canCompose: false, forward: undefined, fork: undefined, rewind: undefined, images: () => namedPictures(items) } : null),
    [actions, items],
  );
  if (!rows.length) return null;
  return (
    <ChatContext.Provider value={ctx}>
      <ChatActionsContext.Provider value={readOnly}>
        <div className="contents" data-engine-stretch={sid} data-stretch-index={stretch.index} data-stretch-first={items[0]?.seq}>
          {/* past WINDOW_MIN_ROWS the window leaves out what is off screen: content-visibility (.seg-cv) would skew its measurements */}
          <TranscriptWindow scope={ctx.scope} rows={rows} idOf={stretchRowId} estimate={stretchRowHeight} kind="lines" gap={20} draw={(row) => row.kind === "day" ? (
            <div key={row.id} data-day-divider={row.id}><DayLine date={row.date} /></div>
          ) : (
            <ChatLineView key={row.line.id} line={row.line} mid={mid} sid={sid} expandFold={stretch.expandFold} offscreen={rows.length <= WINDOW_MIN_ROWS && offscreen?.(row.line)} isMain={isMain} />
          )} />
        </div>
      </ChatActionsContext.Provider>
    </ChatContext.Provider>
  );
});
