import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { conversationDeleted, onConversationDeleted } from "../../lib/conversation-deleted";
import { feedCacheScope, retainMemoryPage } from "../../lib/feed-cache";
import { clearLive } from "../../lib/live";
import { listenSession, send } from "../../lib/store";
import { watchCursor } from "../../lib/store-session-streams";
import type { ExpandFold } from "./fold-expansion";
import { cachedPage, type TranscriptCache } from "./transcript-cache";
import { initialHistoryStatus, STALE_TICK_MS, transcriptHistory, type HistoryOptions, type HistoryStatus } from "./transcript-history";
import type { SeekInput } from "./transcript-range";

export type { TranscriptCache } from "./transcript-cache";

type Watch = ReturnType<typeof transcriptHistory>;

interface Actions {
  /** Navigation and scrolling share a page receipt until React commits its rows. */
  loadEarlier: Watch["loadEarlier"];
  seekInput?: SeekInput;
  loadLater?: Watch["loadLater"];
  /** Keep the loaded prefix until the viewport returns to the end. */
  setFollowing?: Watch["setFollowing"];
  pinUnread?: Watch["pinUnread"];
  expandFold: ExpandFold;
  reload: () => void;
}

export type Transcript = HistoryStatus & Actions;

export function useTranscript(mid: string, sid: string, opts: HistoryOptions & { cache?: TranscriptCache } = {}): Transcript {
  const cacheScope = opts.cache?.scope;
  const cacheManager = opts.cache?.manager ?? "";
  const memoryScope = cacheScope ? null : feedCacheScope();
  const scope = useMemo(() => {
    const key = { mid, sid, cacheScope, cacheManager, memoryScope };
    const cached = cachedPage(key);
    return { ...key, initial: initialHistoryStatus(cached) };
  }, [mid, sid, cacheScope, cacheManager, memoryScope]);
  const [rendered, show] = useState({ scope, status: scope.initial });
  // A scope change renders its own cache even before the previous watch's cleanup runs.
  const status = rendered.scope === scope ? rendered.status : scope.initial;
  const active = useRef<{ scope: typeof scope; sync: Watch } | null>(null);
  const options = useRef(opts);
  useLayoutEffect(() => { options.current = opts; });
  useEffect(() => retainMemoryPage(memoryScope, mid, sid), [memoryScope, mid, sid]);

  useLayoutEffect(() => {
    const { mid, sid } = scope;
    const sync = transcriptHistory(scope, () => options.current, (status) => show({ scope, status }),
      (since, cursor) => send({
        type: "subscribe", machine_id: mid, session_id: sid, since_seq: since || undefined,
        item_cursor: cursor, lazy_images: true, fold_work: true,
      }));
    active.current = { scope, sync };
    const unlisten = listenSession(mid, sid, sync.listener);
    const offDeleted = onConversationDeleted((machine, session) => {
      if (machine !== mid || session !== sid) return;
      sync.deleted();
      send({ type: "unsubscribe", machine_id: mid, session_id: sid });
    });
    const check = window.setInterval(sync.checkStale, STALE_TICK_MS);
    const onVisibility = () => {
      if (document.visibilityState === "hidden") sync.flushCache();
      else sync.shown();
    };
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("pagehide", sync.flushCache);
    sync.readPage();

    return () => {
      active.current = null;
      unlisten();
      offDeleted();
      clearInterval(check);
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("pagehide", sync.flushCache);
      sync.dispose();
      // another view still follows it: the hub keeps one watch per conversation, not one per view
      if (watchCursor(mid, sid) !== undefined) return;
      clearLive(mid, sid);
      send({ type: "unsubscribe", machine_id: mid, session_id: sid });
    };
  }, [scope]);

  useLayoutEffect(() => active.current?.sync.earlierCommitted(status.earlierPage), [status.earlierPage]);
  useEffect(() => {
    active.current?.sync.optionsChanged();
  }, [opts.completion, opts.starting, opts.rev]);

  const actions = useMemo<Actions>(() => {
    const current = () => active.current?.scope === scope && !conversationDeleted(scope.mid, scope.sid)
      ? active.current.sync : undefined;
    return {
      loadEarlier: (options) => current()?.loadEarlier(options) ?? Promise.resolve(undefined),
      seekInput: (target, signal) => current()?.seekInput(target, signal) ?? Promise.resolve("cancelled"),
      loadLater: () => current()?.loadLater() ?? Promise.resolve(undefined),
      expandFold: (fold, signal, batch) => current()?.expandFold(fold, signal, batch) ?? Promise.resolve(false),
      setFollowing: (following) => current()?.setFollowing(following),
      pinUnread: (pin) => current()?.pinUnread(pin),
      reload: () => current()?.readPage(),
    };
  }, [scope]);
  return { ...status, ...actions };
}
