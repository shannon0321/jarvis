import { lazyDialog } from "../../ui/LazyOverlay";
import { GIVE_UP_MS, nextFrame } from "./chat-line-element";
import type { useChatHistory } from "./use-chat-history";
import { useChatNavigation } from "./use-chat-navigation";
import type { useChatRows } from "./use-chat-rows";
import { useChatSearch } from "./use-chat-search";
import type { Transcript } from "./useTranscript";

const ChatSearch = lazyDialog(() => import("./ChatSearch").then((m) => m.ChatSearch));
export function useChatSearchControls(mid: string, sid: string, input: {
  tr: Transcript;
  history: ReturnType<typeof useChatHistory>;
  projection: Pick<ReturnType<typeof useChatRows>, "lines" | "rows">;
  landAt?: string;
  fine: boolean;
}) {
  const { tr, history: { earlier, scroll, revealedSeq, trNow, historyWindow }, projection: { lines, rows }, landAt, fine } = input;
  const { scroller, mountLine, beginJump, landInput } = scroll;
  const navigationScope = `${mid}/${sid}/${tr.history ?? ""}/${historyWindow}/${tr.replaceEpoch ?? 0}/${earlier.host?.scope ?? ""}`;
  const navigation = useChatNavigation({
    mid, sid, scope: navigationScope, history: tr.history, revealedSeq,
    enabled: fine, loading: tr.loading, loadingEarlier: tr.loadingEarlier, error: tr.earlierError || tr.error,
    items: tr.items, liveItems: earlier.liveItems, hasMore: earlier.liveHasMore,
    rolloverID: tr.rollover?.rollover_id, latestItems: tr.latestItems, hasLater: tr.hasLater, loadLater: tr.loadLater, seekInput: earlier.host ? undefined : tr.seekInput,
    projectedPage: earlier.projectedLivePage, rows, scroller,
    load: (waitForRetry) => tr.loadEarlier({ waitForRetry }), reload: tr.reload, mount: mountLine,
    begin: beginJump,
    land: landInput, frame: nextFrame, giveUpMs: GIVE_UP_MS,
  });
  const { source: railSource, locateItem } = navigation;
  const searchControls = useChatSearch({ mid, sid, scope: `${mid}/${sid}:`, landAt, lines, liveItems: earlier.liveItems, tr, trNow, scroll, navigation });
  return { ...searchControls, railSource, locateItem, navigationScope };
}

export function ChatSearchDialog({ controls, rounds, hasMore }: {
  controls: ReturnType<typeof useChatSearchControls>;
  rounds: number;
  hasMore: boolean;
}) {
  const { search, setSearch, searchItems, folds, loadForSearch, goTo, closeSearch } = controls;
  return (
    <ChatSearch
      open={search.open}
      query={search.query}
      onQuery={(query) => setSearch((x) => ({ ...x, query }))}
      items={searchItems}
      folds={folds}
      loadScope={controls.navigationScope}
      rounds={rounds}
      hasMore={hasMore}
      onLoadEarlier={loadForSearch}
      onPick={goTo}
      onClose={closeSearch}
    />
  );
}
