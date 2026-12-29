import { useCallback, useEffect, useMemo, useRef } from "react";
import { t } from "../../i18n";
import { sessionAgentName } from "../../lib/agent-kind";
import { childCall, childCardKey, childOfCall, childPlaces, childTarget, exchangeStarts, placeChildren, type ChildPlacement } from "../../lib/child-cards";
import { untilStill } from "../../lib/chat-search";
import { externalOpening, openerOf } from "../../lib/conversation-origins";
import { isAgentRole, type ConversationRole } from "../../lib/conversation-role";
import { useStableValue } from "../../lib/stable-lines";
import { doneSubagentLink } from "../../lib/subagent-link";
import { subagentCall, subagentCardKey } from "../../lib/tasks";
import { isRoundLine } from "../../lib/timeline-types";
import type { Item, Session, Subagent } from "../../lib/types";
import { workLineStyle } from "../../lib/work-groups";
import { workflowAgentFor, workflowCalls, workflowCallsKey } from "../../lib/workflows";
import { toast } from "../../ui/atoms";
import type { useChatTerminal } from "./ChatTerminal";
import type { ChatContextValue } from "./chat-context";
import { GIVE_UP_MS, mountedChatRow, nextFrame } from "./chat-line-element";
import { openExpanded, roundKey } from "./expanded";
import { openToCall, seekCall } from "./jump";
import { clearReveal, revealItem } from "./search-reveal";
import type { useChatCards } from "./use-chat-cards";
import type { useChatNavigation } from "./use-chat-navigation";
import type { useChatRows } from "./use-chat-rows";
import type { useChatScroll } from "./use-chat-scroll";
import type { Transcript } from "./useTranscript";

/** How many earlier pages a link to a child loads looking for the exchange its card is in. */
const CHILD_LINK_PAGES = 10;
// no child sessions: no cards, and the exchanges are not walked for where they would go
const NO_PLACES = new Map<string, ChildPlacement>();
// one array, so the chat context does not change with every render
const NO_SUBAGENTS: Subagent[] = [];
type LinksOptions = {
  mid: string;
  sid: string;
  role: ConversationRole;
  embedded?: boolean;
  session?: Session;
  handedOn: boolean;
  detailLoading: boolean;
  tr: Transcript;
  items: React.RefObject<Item[]>;
  projection: Pick<ReturnType<typeof useChatRows>, "lines" | "tasks">;
  scroll: Pick<ReturnType<typeof useChatScroll>, "follow" | "scroller" | "landRow" | "mountLine">;
  locateItem: ReturnType<typeof useChatNavigation>["locateItem"];
  cards: Pick<ReturnType<typeof useChatCards>, "linkedAgent" | "linkedChild" | "childRows" | "childrenLoaded">;
  terminal: Pick<ReturnType<typeof useChatTerminal>, "viewNow" | "setView">;
  subagents?: Subagent[];
  localSendTimes: ReadonlyMap<string, number>;
};

export function useChatRowLinks({ mid, sid, role, embedded, session, handedOn, detailLoading, tr,
  items, projection: { lines, tasks }, scroll: { follow, scroller, landRow, mountLine },
  locateItem, cards: { linkedAgent, linkedChild, childRows, childrenLoaded }, terminal: { viewNow, setView },
  subagents, localSendTimes }: LinksOptions) {
  const isMain = role === "main";
  const seenAt = useMemo(() => new Map<string, string>(), [mid, sid]);
  const places = useStableValue(useMemo(
    () => childRows.length ? placeChildren(exchangeStarts(lines), childPlaces(childRows, seenAt), !tr.hasMore) : NO_PLACES,
    [lines, childRows, seenAt, tr.hasMore],
  ));
  const placesNow = useRef(places);
  placesNow.current = places;
  const linesNow = useRef(lines);
  linesNow.current = lines;
  // Brings a call's row into view and lights it a moment. Whether it is loaded, the records say, not what is drawn: its
  // exchange can be out of the window or folded, and its card's code can be on its way.
  const expandFold = tr.expandFold;
  const jumpToCall = useCallback(
    async (requested: string) => {
      if (viewNow.current === "term") setView("chat");
      const scope = `${mid}/${sid}:`;
      const target = childTarget(placesNow.current, requested);
      const call = target ? childCall(target.sid) : requested;
      if (target) openExpanded([childCardKey(scope, target.sid)]);
      const child = childOfCall(call);
      /** The row of the chat it is in. The rows follow the records a frame or two later. */
      const line = () => child ? childTarget(placesNow.current, call)?.line
        : step() && locateItem(items.current, step()!);
      const step = () => child ? call : items.current.find((i) => i.kind === "tool_use" && i.tool_use_id === call)?.id;
      // a child's card is there once it has a place; a subagent's own subagent has no step: only the exchange that draws it knows it
      const loaded = () => Boolean(child ? line() : step()) || openToCall(scope, call);
      // fetched, a fold gives way to its steps with the next render, however long that takes
      const unfold = async (fold: Item) => {
        if (await expandFold(fold) === false) return;
        for (const end = performance.now() + GIVE_UP_MS; items.current.some((i) => i.id === fold.id) && performance.now() < end;) await nextFrame();
      };
      if (!await seekCall(loaded, items.current, unfold)) return void toast(t("chat-chatview.call_not_loaded"));
      const sought = step();
      follow(false);
      if (sought) revealItem(scope, sought, false);
      // the groups just opened grow over the next frames (Collapse): move once the row holds still, the chat's own
      // scroller only (scrollIntoView would also scroll the opening group's clipped box)
      let opened = false;
      const drawn = await untilStill<HTMLElement>({
        frame: nextFrame, now: () => performance.now(), cancelled: () => false, giveUpMs: GIVE_UP_MS,
        locate: () => {
          const row = scroller.current?.querySelector<HTMLElement>(`[data-tool-use="${CSS.escape(call)}"]`);
          if (row) return { y: row.getBoundingClientRect().top, value: row };
          if (!opened) {
            const at = line();
            if (at && linesNow.current.some((l) => l.id === at && isRoundLine(l))) openExpanded([roundKey(scope, at)]);
            mountLine(at);
            opened = openToCall(scope, call);
          }
          return null;
        },
      });
      if (sought) clearReveal();
      const sc = scroller.current;
      if (!sc) return;
      // still not drawn: its exchange, where it will be
      const at = line(), row = typeof drawn === "string" ? at && mountedChatRow(sc, at) : drawn.value;
      if (!row) return;
      landRow(row, -Math.max(12, (sc.clientHeight - row.getBoundingClientRect().height) / 2));
      row.animate?.([{ backgroundColor: "var(--accent-tint)" }, { backgroundColor: "transparent" }], { duration: 1800, easing: "ease-out" });
    },
    [mid, sid, follow, expandFold, landRow, locateItem, mountLine, setView, items, scroller, viewNow],
  );
  const jump = useCallback((call: string) => void jumpToCall(call), [jumpToCall]);
  useEffect(() => {
    if (!linkedAgent || childOfCall(linkedAgent) || !session || tr.loading || detailLoading) return;
    doneSubagentLink(mid, sid);
    const agent = subagents?.find((a) => a.id === linkedAgent);
    const address = `${sid}@${linkedAgent}`;
    const child = childCall(agent?.session_id || address);
    if (childTarget(places, child)) return jump(child);
    const call = agent ? subagentCall(agent) : workflowAgentFor(session, address)?.run.tool_use_id;
    if (!call) return;
    if (agent) openExpanded([subagentCardKey(`${mid}/${sid}:`, call)]);
    jump(call);
  }, [linkedAgent, session, tr.loading, detailLoading, subagents, places, mid, sid, jump]);
  // its workflow runs by the Workflow call that launched each: rebuilt only when a run starts or goes, not with
  // each push of a run's progress (the cards read that themselves), so the exchanges do not all render again
  const runs = session?.workflows;
  const wfKey = workflowCallsKey(runs);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const wfCalls = useMemo(() => workflowCalls(runs), [wfKey]);
  // Preserve conversation identity; execution summaries have the same collapsed default everywhere.
  const lineStyle = workLineStyle(!isAgentRole(role));
  // an extension opened this conversation: "From Lark /agent" under its first message, once the page reaches it
  const openedWith = useMemo(() => (isMain ? externalOpening(session, tr.items, tr.hasMore) : undefined), [isMain, session, tr.items, tr.hasMore]);
  const openingId = openedWith?.id;
  const openingOrigin = openedWith?.origin;
  // and the extension that opened it, whose own icon its mark is once known
  const openingBy = openerOf(openingOrigin, session);
  const openingManager = session?.manager;
  // A link to a child's own conversation (lib/subagent-link.ts): its card opened, in view, once its row is in. A child
  // that started before the loaded history: earlier pages until its exchange is in (at most CHILD_LINK_PAGES); a child
  // that is not this session's (any more): just the chat.
  const childLinkPages = useRef({ child: "", pages: 0 });
  useEffect(() => {
    // a link followed to its end gives the next one, the same child's again too, its whole budget of earlier pages
    if (!linkedChild) childLinkPages.current.child = "";
    if (!linkedChild || !session || tr.loading || detailLoading || tr.loadingEarlier) return;
    if (!childRows.some((c) => c.session_id === linkedChild)) {
      if (childrenLoaded) doneSubagentLink(mid, sid);
      return;
    }
    if (!childTarget(places, childCall(linkedChild))) {
      const pages = childLinkPages.current;
      if (pages.child !== linkedChild) Object.assign(pages, { child: linkedChild, pages: 0 });
      if (tr.hasMore && pages.pages++ < CHILD_LINK_PAGES) void tr.loadEarlier();
      else doneSubagentLink(mid, sid);
      return;
    }
    doneSubagentLink(mid, sid);
    jump(childCall(linkedChild));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [linkedChild, session, tr.loading, tr.loadingEarlier, tr.hasMore, detailLoading, childrenLoaded, childRows, places, mid, sid, jump]);
  // what runs its subagents: its own agent, by its name
  const harness = session && !isMain ? sessionAgentName(session) : undefined;
  const ctx = useMemo<ChatContextValue>(
    () => ({ tasks, localSendTimes, subagents: subagents ?? NO_SUBAGENTS, scope: `${mid}/${sid}:`, jumpToCall: jump, workflowCalls: wfCalls, lineStyle, handedOn, harness, opening: openingId && openingOrigin ? { id: openingId, origin: openingOrigin, opened_by: openingBy, manager: openingManager } : undefined, children: places, embedded }),
    [tasks, localSendTimes, subagents, mid, sid, jump, wfCalls, lineStyle, handedOn, harness, openingId, openingOrigin, openingBy, openingManager, places, embedded],
  );
  return { ctx, jump };
}
