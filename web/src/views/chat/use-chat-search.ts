import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { isMainSession } from "../../lib/conversation-role";
import type { ChatLine } from "../../lib/timeline-types";
import type { Item } from "../../lib/types";
import { toast } from "../../ui/atoms";
import { openFoldRange } from "./expanded";
import type { useChatNavigation } from "./use-chat-navigation";
import { GIVE_UP_MS, bringIntoView, nextFrame, escapeChatLine, mountedChatItem, mountedChatRow } from "./chat-line-element";
import { useFoldSearch } from "./useFoldSearch";
import type { LoadOutcome } from "./ChatSearch";
import { forgetReveals, revealItem, undoReveals, clearReveal } from "./search-reveal";
import { jumpWhenOpen, peekJump, takeJump } from "../../lib/forward";
import { foldHolding, untilStill, type ChatSearchHit, type SearchLoadOutcome } from "../../lib/chat-search";
import { consumeMainMessageJump, refreshDispatchTarget, useMainMessageJump, type DispatchMessageTarget } from "../../lib/handoff";
import { FEED_WINDOW_FEATURE, lookupDispatchFeed } from "../../lib/feed";
import { getState, useStore } from "../../lib/store";
import { t } from "../../i18n";
import type { Place } from "./chat-scroll-place";
import type { useChatScroll } from "./use-chat-scroll";
import type { Transcript } from "./useTranscript";

/** Going to a search hit: how long the rows that hold it get to open before the line it is on stands in, when to give
 *  up, and how long it stays lit (Android: 3 s). */
const FIND_MS = 400;
const HIT_MS = 3000;
/** How long a chat opened at a message waits, out of sight, to stand there. Then it shows as far as it is. */
const LANDING_MS = 2000;
const SEARCH_NOTICE: Record<SearchLoadOutcome, string | null> = {
  start: null,
  stopped: "chat-chatview.search_stopped",
  busy: "chat-chatview.search_busy",
  load_failed: "chat-chatview.search_load_failed",
  no_progress: "chat-chatview.search_no_progress",
  page_cap: "chat-chatview.search_page_cap",
};

type SearchOptions = {
  mid: string;
  sid: string;
  scope: string;
  landAt?: string;
  lines: readonly ChatLine[];
  liveItems: Item[];
  tr: Transcript;
  trNow: React.RefObject<Transcript>;
  scroll: ReturnType<typeof useChatScroll>;
  navigation: ReturnType<typeof useChatNavigation>;
};

/** Search and deep links share the visible-row locator and the committed paging cursor. */
export function useChatSearch({ mid, sid, scope, landAt, lines, liveItems, tr, trNow, scroll, navigation }: SearchOptions) {
  const { scroller, follow, mountLine, land, here, goBack, beginJump } = scroll;
  const { locateItem, openMessage, searchEarlier } = navigation;
  const [search, setSearch] = useState<{ open: boolean; query: string }>({ open: false, query: "" });
  const origin = useRef<Place | null>(null);
  const [picked, setPicked] = useState(false);
  const going = useRef(0);
  const drawnLines = useRef(lines);
  useEffect(() => { drawnLines.current = lines; }, [lines]);
  // the ring on the hit gone to: one timer, restarted when another (or the same) row lights
  const lit = useRef<{ el: HTMLElement; timer: number } | null>(null);
  const unlight = useCallback(() => {
    if (!lit.current) return;
    clearTimeout(lit.current.timer);
    lit.current.el.removeAttribute("data-search-hit");
    lit.current = null;
  }, []);
  useEffect(() => {
    setSearch({ open: false, query: "" });
    setPicked(false);
    origin.current = null;
    going.current++;
    unlight();
    forgetReveals();
  }, [mid, sid, unlight]);
  const openSearch = useCallback(() => {
    origin.current ??= here();
    setSearch((x) => ({ ...x, open: true }));
  }, []);
  const closeSearch = useCallback(() => {
    setSearch((x) => ({ ...x, open: false }));
    if (!picked) origin.current = null;
  }, [picked]);
  // brings an item into view, opening what holds it, and lights it: a search hit, or a forward's original (#3899)
  const seekItem = useCallback((itemId: string, quiet = false, todoId?: string) => {
    const sc = scroller.current;
    if (!sc) return;
    follow(false);
    revealItem(scope, itemId);
    const run = ++going.current;
    let itemsForLine: Item[] | undefined;
    let owner: string | undefined;
    return untilStill<HTMLElement>({
      frame: nextFrame,
      now: () => performance.now(),
      cancelled: () => run !== going.current,
      giveUpMs: GIVE_UP_MS,
      // the rows that hold it take a few frames to open: the line it is on only once they had the time
      locate: (waited) => {
        const mounted = mountedChatItem(sc, itemId);
        const exact = todoId
          ? mounted?.querySelector<HTMLElement>(`:scope > [data-work-group] > [data-task-anchor="${escapeChatLine(todoId)}"]`)
          : mounted;
        if (!exact && itemsForLine !== trNow.current.items) {
          itemsForLine = trNow.current.items;
          owner = locateItem(itemsForLine, itemId);
        }
        const row = !exact && owner ? mountedChatRow(sc, owner) : null;
        if (!exact && !row) mountLine(owner);
        const el = exact ?? (!todoId && waited > FIND_MS ? row : null);
        return el instanceof HTMLElement ? { y: el.getBoundingClientRect().top - sc.getBoundingClientRect().top + sc.scrollTop, value: el } : null;
      },
    }).then((r) => {
      if (r === "cancelled") return;
      clearReveal();
      if (r === "missing") return void (quiet || toast(t("chat-chatview.search_not_found")));
      const el = r.value;
      bringIntoView(sc, el);
      land(el);
      unlight();
      // the ring hugs what it marks: your bubble itself, not its row's padding (#6426)
      const ring = (el.matches("[data-user-bubble]") && el.querySelector<HTMLElement>("[data-hit-target]")) || el;
      void ring.getBoundingClientRect(); // the same row picked again lights again
      ring.setAttribute("data-search-hit", "");
      lit.current = { el: ring, timer: window.setTimeout(unlight, HIT_MS) };
    });
  }, [scope, follow, unlight, land, locateItem, mountLine]);
  // the work the hub folded, fetched for the search while it is open (useFoldSearch, #6281): a hit in it opens its fold
  // into the chat first, as "Jump to the step" does (jump.ts seekCall)
  const folds = useFoldSearch(mid, sid, tr.history, liveItems, search.open, tr.replaceEpoch);
  const searchItems = useMemo(() => (folds.items.length ? [...liveItems, ...folds.items] : liveItems), [liveItems, folds.items]);
  const goTo = useCallback((hit: ChatSearchHit) => {
    setSearch((x) => ({ ...x, open: false }));
    setPicked(true);
    const fold = liveItems.some((i) => i.id === hit.itemId) ? undefined : foldHolding(folds.fetched, hit.itemId);
    if (!fold?.fold) return seekItem(hit.itemId);
    openFoldRange(scope, fold.seq, fold.fold.through_seq); // its steps land in open groups
    tr.expandFold(fold, undefined, { throughEnd: true }).then(
      (ok) => {
        if (ok === false) toast(t("chat-chatview.search_not_found"));
        else requestAnimationFrame(() => seekItem(hit.itemId));
      },
      () => toast(t("chat-chatview.search_not_found")),
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps -- tr.expandFold follows the chat, as seekItem does
  }, [seekItem, liveItems, folds.fetched, scope]);
  const backToOrigin = useCallback(() => {
    const o = origin.current;
    origin.current = null;
    setPicked(false);
    const run = ++going.current;
    unlight();
    undoReveals();
    if (!o) return;
    // What the hits opened closes over a few hundred ms (Collapse): the end is aimed at once that has begun, and a row
    // is held where it was throughout.
    if (o.kind === "end") return void requestAnimationFrame(() => requestAnimationFrame(() => run === going.current && goBack(o)));
    if (!goBack(o)) toast(t("chat-chatview.search_origin_changed"));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [unlight]);
  // Translate the paging outcome for "Load earlier and keep searching".
  const loadForSearch = useCallback(async (onPage: (n: number) => void, stopped: () => boolean): Promise<LoadOutcome> => {
    const outcome = await searchEarlier(onPage, stopped);
    const key = SEARCH_NOTICE[outcome];
    return key ? t(key) : null;
  }, [searchEarlier]);
  // a message to open the chat at: a search hit's (`?at=`, #6283) or a forward card's original (#3899, lib/forward.ts
  // jumpWhenOpen). Brought into view once the transcript is in; for one further up the chat opens around it. Where the
  // hub cannot, it is paged back for, as "Load earlier and keep searching" does (at most SEARCH_PAGES pages, the reader
  // scrolling away or another landing stops it); not reached, the chat says the message is further up.
  useEffect(() => {
    if (!landAt) return;
    jumpWhenOpen(mid, sid, landAt);
    return () => void takeJump(mid, sid); // left before it was read: the chat opened later is not sent there
  }, [mid, sid, landAt]);
  const msgLanding = useRef(0);
  const unread = Boolean(tr.error) && !tr.items.length; // the target stays for the retry
  const [landing, setLanding] = useState(() => Boolean(landAt ?? peekJump(mid, sid)));
  useEffect(() => {
    if (!landing) return;
    const late = window.setTimeout(() => setLanding(false), LANDING_MS);
    return () => clearTimeout(late);
  }, [landing]);
  useEffect(() => {
    const target = peekJump(mid, sid);
    if (!target) return;
    const ready = import("./land-message");
    if (tr.loading || unread) return;
    takeJump(mid, sid);
    const run = ++msgLanding.current;
    const current = () => run === msgLanding.current;
    void ready.then(({ landMessage }) => landMessage({
      target, mid, sid, scope, fromLink: Boolean(landAt), current,
      transcript: () => trNow.current, seek: seekItem, openAround: openMessage, loadEarlier: (stop) => loadForSearch(() => {}, stop),
    }), () => { if (current()) toast(t("chat-chatview.message_not_found")); }).finally(() => { if (current()) setLanding(false); });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- a new landing is a new item asked for, not the items changing
  }, [mid, sid, tr.loading, unread, landAt, seekItem, openMessage, loadForSearch]);
  useEffect(() => () => void msgLanding.current++, [mid, sid, landAt]); // a different destination ends a pending landing

  // Supervision links search back from Main's live tail. Explicit dispatch links go straight to their dispatch anchor.
  const isMainConversation = useStore((s) => isMainSession(s.assistant, sid));
  const mainJump = useMainMessageJump();
  const mainLanding = useRef(0);
  const supervisionRead = useRef<number | undefined>(undefined);
  useEffect(() => {
    if (!mainJump || !isMainConversation || tr.loading) return;
    const { supervisionTodo } = mainJump;
    if (supervisionTodo && (!tr.authoritative || tr.loadingEarlier || supervisionRead.current === mainJump.seq)) return;
    const run = ++mainLanding.current;
    going.current++;
    if (supervisionTodo && tr.hasLater) {
      follow(true); // Release an indexed history window before resolving "latest".
      return;
    }
    const current = () => run === mainLanding.current;

    const findCardDom = (sc: HTMLElement, cur: DispatchMessageTarget): HTMLElement | null => {
      const selectors = [
        ...(cur.worker ? [`[data-handoff-card="${escapeChatLine(`${cur.worker.machine_id}/${cur.worker.session_id}`)}"]`] : []),
        ...(cur.todoId ? [
          `[data-handoff-card="${escapeChatLine(`todo:${cur.todoId}`)}"]`,
          `[data-work-todo="${escapeChatLine(cur.todoId)}"]`,
        ] : []),
        ...(cur.planId ? [`[data-plan-id="${escapeChatLine(cur.planId)}"]`] : []),
      ];
      for (const selector of selectors) {
        const hit = sc.querySelector<HTMLElement>(selector);
        if (hit) return hit;
      }
      return null;
    };

    const findFallbackDom = (sc: HTMLElement, cur: DispatchMessageTarget): HTMLElement | null =>
      cur.feedItemId ? sc.querySelector<HTMLElement>(`[data-line="${escapeChatLine(`feed-${cur.feedItemId}`)}"]`) : null;

    const findTranscriptItem = (items: readonly Item[], cur: DispatchMessageTarget): string | undefined => {
      const needles = [cur.todoId, cur.planId, cur.worker?.session_id].filter((v): v is string => Boolean(v));
      if (!needles.length) return undefined;
      const matches = (item: Item) => {
        const text = item.text ?? "";
        const input = item.tool_input ? JSON.stringify(item.tool_input) : "";
        return needles.some((needle) => text.includes(needle) || input.includes(needle));
      };
      // Prefer tool_use / tool_result dispatch calls over plain text mentions.
      const toolHit = items.find((item) => (item.kind === "tool_use" || item.kind === "tool_result") && matches(item));
      if (toolHit) return toolHit.id;
      return items.find((item) => item.role === "assistant" && item.kind === "text" && matches(item))?.id;
    };

    const highlightDom = (sc: HTMLElement, el: HTMLElement) => {
      follow(false);
      bringIntoView(sc, el);
      land(el);
      unlight();
      void el.getBoundingClientRect();
      el.setAttribute("data-search-hit", "");
      lit.current = { el, timer: window.setTimeout(unlight, HIT_MS) };
    };

    void (async () => {
      const sc = scroller.current;
      if (!sc || !current()) return;
      if (supervisionTodo) {
        const { supervisionAnchor } = await import("../../lib/supervision-report");
        if (!current() || !trNow.current.authoritative || trNow.current.loadingEarlier) return;
        const find = () => supervisionAnchor(drawnLines.current, supervisionTodo, trNow.current.previewInput);
        supervisionRead.current = mainJump.seq;
        try {
          beginJump();
          if (!find() && trNow.current.hasMore) {
            await searchEarlier(() => {}, () => !current() || !trNow.current.authoritative || Boolean(find()));
          }
        } finally {
          if (supervisionRead.current === mainJump.seq) supervisionRead.current = undefined;
        }
        // Keep the request pending if the live tail lost coverage during this read.
        if (!current() || !trNow.current.authoritative || trNow.current.loadingEarlier) return;
        consumeMainMessageJump(mainJump.seq);
        const input = find();
        if (input) {
          void seekItem(input, false, supervisionTodo);
          return;
        }
        // Incomplete history cannot establish that Main has never supervised this task.
        if (trNow.current.hasMore) {
          toast(t("chat-chatview.message_not_found"), "info");
          return;
        }
      } else consumeMainMessageJump(mainJump.seq);
      let target = mainJump.dispatch;
      const resolveTarget = () => target.feedItemId && target.planId ? target : refreshDispatchTarget(sid, target);
      // Under feed_window_v1 Main loads only the newest feed window; ask the hub for the dispatch item on demand.
      const initial = resolveTarget();
      if (!initial.feedItemId && getState().features.includes(FEED_WINDOW_FEATURE)) {
        const fetched = await lookupDispatchFeed(sid, { todoId: initial.todoId, planId: initial.planId, sessionId: initial.worker?.session_id });
        if (!current()) return;
        if (fetched) {
          target = { ...initial, feedItemId: fetched.id };
          if (fetched.kind === "plan") target.planId ??= fetched.ref;
          if (fetched.kind === "task" || fetched.kind === "routed") target.todoId ??= fetched.ref;
          // Jump straight around an older anchored dispatch (seq-only seek, tolerating folded work ranges).
          if (fetched.after_seq !== undefined && fetched.after_seq < (trNow.current.items[0]?.seq ?? Number.POSITIVE_INFINITY)) {
            await openMessage({ id: "", seq: fetched.after_seq } as Item);
            if (!current()) return;
          }
        }
      }
      for (let page = 0; page < 4 && current(); page++) {
        await nextFrame();
        if (!current()) return;
        const cur = resolveTarget();
        const cardHit = findCardDom(sc, cur);
        if (cardHit) {
          highlightDom(sc, cardHit);
          return;
        }
        // Plan/task feed items live inside a WorkGroup as `work-feed-${feedItemId}`; reveal and expand it first.
        if (cur.feedItemId) {
          const workFeedId = `work-feed-${cur.feedItemId}`;
          const owner = locateItem(trNow.current.items, workFeedId);
          if (owner) mountLine(owner);
          mountLine(`feed-${cur.feedItemId}`);
          if (owner || findFallbackDom(sc, cur)) {
            follow(false);
            revealItem(scope, workFeedId);
            const settled = await untilStill<HTMLElement>({
              frame: nextFrame,
              now: () => performance.now(),
              cancelled: () => !current(),
              giveUpMs: GIVE_UP_MS,
              locate: (waited) => {
                const exact = findCardDom(sc, cur);
                const el = exact ?? (waited > FIND_MS ? findFallbackDom(sc, cur) : null);
                return el ? { y: el.getBoundingClientRect().top - sc.getBoundingClientRect().top + sc.scrollTop, value: el } : null;
              },
            });
            clearReveal();
            if (!current()) return;
            if (settled !== "cancelled" && settled !== "missing") {
              highlightDom(sc, settled.value);
              return;
            }
          }
        }
        const itemId = findTranscriptItem(trNow.current.items, cur);
        if (itemId) {
          seekItem(itemId, true);
          return;
        }
        if (!trNow.current.hasMore) break;
        await searchEarlier(() => {}, () => {
          if (!current()) return true;
          const next = resolveTarget();
          return Boolean(findCardDom(sc, next))
            || Boolean(next.feedItemId && locateItem(trNow.current.items, `work-feed-${next.feedItemId}`))
            || Boolean(findTranscriptItem(trNow.current.items, next));
        });
      }
      if (current()) toast(t(supervisionTodo ? "chat-chatview.message_not_found" : "chat-chatview.dispatch_message_not_found"), "info");
    })();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mainJump, isMainConversation, tr.loading, tr.authoritative, tr.loadingEarlier, tr.hasLater, scope, seekItem, searchEarlier, locateItem, mountLine, follow, land, unlight, beginJump]);
  useEffect(() => () => void mainLanding.current++, [mid, sid]);

  return { landing: landing && !unread, search, setSearch, picked, openSearch, closeSearch, folds, searchItems, goTo, backToOrigin, loadForSearch };
}
