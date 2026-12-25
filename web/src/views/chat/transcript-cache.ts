import {
  discardFeedCache, discardMemoryPage, readFeedCache, readMemoryPage, writeFeedCache, writeMemoryPage, type FeedCache,
  mainConversationMachine,
} from "../../lib/feed-cache";
import { isMainSession } from "../../lib/conversation-role";
import { feedToKeep } from "../../lib/feed";
import { chosenManager } from "../../lib/manager-choice";
import { getState } from "../../lib/store";

export interface TranscriptCache {
  scope: string;
  manager?: string;
}

export interface TranscriptScope {
  mid: string;
  sid: string;
  cacheScope?: string;
  cacheManager: string;
  memoryScope: string | null;
}

type TailPage = Pick<FeedCache, "items" | "hasMore" | "history">;

export function cachedPage({ mid, sid, cacheScope: scope, cacheManager: manager, memoryScope }: TranscriptScope): FeedCache | null {
  if (!scope) return readMemoryPage(memoryScope, mid, sid);
  const page = readFeedCache(scope);
  return page?.machineID === mid && page.sessionID === sid && (page.manager ?? "") === manager ? page : null;
}

export const FEED_CACHE_SAVE_MS = 3000;

export function transcriptCache(
  { mid, sid, cacheScope: scope, cacheManager: manager, memoryScope }: TranscriptScope,
  current: () => TailPage | undefined,
) {
  let timer: number | undefined;
  let idle: number | undefined;
  const cancel = () => {
    clearTimeout(timer);
    timer = undefined;
    if (idle !== undefined) {
      window.cancelIdleCallback?.(idle);
      idle = undefined;
    }
  };
  const save = (view: TailPage) => {
    const page = { ...view, machineID: mid, sessionID: sid, history: view.history || undefined };
    if (!scope) {
      writeMemoryPage(memoryScope, page);
      return;
    }
    // The store can switch the main conversation before React unmounts its chat.
    const assistant = getState().assistant;
    if ((chosenManager() ?? "") !== manager || (assistant && (!isMainSession(assistant, sid) || mainConversationMachine(assistant) !== mid))) return;
    writeFeedCache(scope, { ...page, manager, feed: feedToKeep(sid) });
  };
  const flush = () => {
    if (timer === undefined && idle === undefined) return;
    const view = current();
    cancel();
    if (view) save(view);
  };
  return {
    cancel, flush,
    save(view: TailPage) {
      cancel();
      save(view);
    },
    discard() {
      cancel();
      if (scope) discardFeedCache(scope);
      else discardMemoryPage(memoryScope, mid, sid);
    },
    schedule() {
      if (timer !== undefined || idle !== undefined) return;
      timer = window.setTimeout(() => {
        if (typeof window.requestIdleCallback !== "function") return flush();
        timer = undefined;
        idle = window.requestIdleCallback(flush, { timeout: FEED_CACHE_SAVE_MS });
      }, FEED_CACHE_SAVE_MS);
    },
  };
}
