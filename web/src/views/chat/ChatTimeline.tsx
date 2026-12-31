import { Fragment, lazy, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState, type RefObject } from "react";
import { t } from "../../i18n";
import { jumpLabel } from "../../lib/disclosure";
import type { ConversationRole } from "../../lib/conversation-role";
import { startOfDay } from "../../lib/feed";
import { AwaitedCode, lazyPage } from "../../lib/lazy-page";
import type { machineWithHub } from "../../lib/mesh";
import type { OutboxEntry } from "../../lib/outbox";
import { projectName } from "../../lib/session-place";
import { isRoundLine, type ChatLine } from "../../lib/timeline-types";
import type { Session } from "../../lib/types";
import { NO_HOVER, useMedia } from "../../lib/viewport";
import { ScrollFade } from "../../ui/ScrollFade";
import { CardConversation } from "../extensions/assistant-card-context";
import { Button, cx, Loading } from "../../ui/atoms";
import { useFlash } from "../../ui/motion";
import { prefersReducedMotion } from "../../lib/busy-motion";
import { DayLine, FeedGroupView, FeedLineView } from "../assistant/Tasks";
import type { useChatSearchControls } from "./ChatSearchControls";
import { EarlierFailure, JumpPill, ReturnPill } from "./ChatTimelinePills";
import { AnchorEdge } from "../cockpit/TaskAnchor";
import { CommentMarks } from "./CommentMarks";
import { ChatLineView, OpenRecapLine } from "./Lines";
import { ModeChangeDivider } from "./ModeChangeDivider";
import { OutboxBubbles } from "./OutboxBubbles";
import { ChatActionsContext, type ChatActions } from "./chat-actions";
import { ChatContext, type ChatContextValue } from "./chat-context";
import { LatestMessageTime } from "./latest-message-time";
import { TranscriptViewport, TranscriptWindow } from "./transcript-window";
import type { useChatRecap, useChatRecovery } from "./use-chat-recovery";
import type { TimelineRow, useChatRows } from "./use-chat-rows";
import type { useChatScroll } from "./use-chat-scroll";
import type { Stitched } from "./useEarlierStretches";
import type { Transcript } from "./useTranscript";

const RolloverCard = lazyPage(() => import("./RolloverCard").then((m) => m.default));
const WorkerSupervisionCard = lazyPage(() => import("./WorkerSupervisionCard").then((m) => m.WorkerSupervisionCard));
const ShellQuestion = lazy(() => import("../ShellQuestionCard"));
const EarlierStretches = lazyPage(() => import("./EarlierStretches").then((m) => m.default));
const NavRail = lazy(() => import("./NavRail").then((m) => ({ default: m.NavRail })));
const transcriptRowId = (row: TimelineRow) => row.id;
const transcriptRowHeight = (row: TimelineRow) => "line" in row && row.line.kind === "segment" ? 148 : 42;
let lastOpenedChat: string | null = null;
/** How long the first words wait at the most for what stands between them. */
const WHOLE_MS = 250;

/** The first words are seen together with what stands between them: a line or a card that came after them would push them away from the
 *  eye. \`partial\`: a part of the conversation is still being read. \`code\`: what of it is drawn and has no code yet. */
function useFirstWords(scroller: RefObject<HTMLElement | null>, partial: boolean) {
  const [code] = useState(() => new Set<Promise<unknown>>()), [waits, setWaits] = useState(false), drawn = useRef(false);
  useLayoutEffect(() => {
    if (drawn.current || !scroller.current?.querySelector("[data-line]")) return;
    drawn.current = true;
    setWaits(partial || code.size > 0);
  });
  useEffect(() => {
    if (!waits) return;
    const enough = setTimeout(() => setWaits(false), WHOLE_MS);
    return () => clearTimeout(enough);
  }, [waits]);
  useLayoutEffect(() => {
    if (!waits || partial) return;
    if (!code.size) return setWaits(false);
    let here = true;
    void Promise.allSettled(code).then(() => { if (here) setWaits(false); });
    return () => { here = false; };
  }, [waits, partial, code]);
  return { code, waits };
}

export function ChatTimeline({ mid, sid, main, partial, scroll, actions, search, jumpInDock, unreadPill, children }: {
  unreadPill?: React.ReactNode;
  mid: string;
  sid: string;
  /** A part of what it shows is still being read. */
  partial: boolean;
  /** In the main conversation, tasks light up with the rail. */
  main?: boolean;
  scroll: Pick<ReturnType<typeof useChatScroll>, "scrollRef" | "onScroll" | "viewport" | "scroller" | "landRow" | "scrollEl" | "away" | "newSince" | "toEnd">;
  actions: ChatActions;
  search: Pick<ReturnType<typeof useChatSearchControls>, "landing" | "picked" | "search" | "backToOrigin" | "railSource" | "navigationScope">;
  jumpInDock: boolean;
  children: React.ReactNode;
}) {
  const draftKey = `${mid}/${sid}`;
  const { scrollRef, onScroll, viewport, scroller, landRow, scrollEl, away, newSince, toEnd } = scroll;
  const { landing, picked, search: { open }, backToOrigin, railSource, navigationScope } = search;
  const chatFlash = useFlash(draftKey);
  // One that opens where it was left is simply there: the place it keeps would be measured while it slides.
  const [mountEnter, setMountEnter] = useState(
    () => typeof window !== "undefined" && !away && Boolean(lastOpenedChat && lastOpenedChat !== draftKey && !prefersReducedMotion()),
  );
  useEffect(() => {
    lastOpenedChat = draftKey;
  }, [draftKey]);
  const { code, waits } = useFirstWords(scroller, partial);
  return (
    <div className="relative min-h-0 flex-1">
      <div ref={scrollRef} onScroll={onScroll} data-chat-scroll className="relative h-full overflow-y-auto scroll-pt-ring scroll-pb-fade-end [overflow-anchor:none]">
        <TranscriptViewport.Provider value={viewport}>
          <ChatActionsContext.Provider value={actions}>
            <div
              data-chat-content
              className={cx("chat-column flex flex-col gap-5 pt-5 pb-fade-end sm:pt-7", (chatFlash > 0 || mountEnter) && "motion-arrive", (landing || waits) && "invisible")}
              onAnimationEnd={mountEnter ? (e) => { if (e.target === e.currentTarget && e.animationName === "arrive") setMountEnter(false); } : undefined}
            >
              <AwaitedCode.Provider value={code}>{children}</AwaitedCode.Provider>
            </div>
            <CommentMarks scroller={scroller} jump={landRow} />
          </ChatActionsContext.Provider>
        </TranscriptViewport.Provider>
      </div>
      {/* opened at a message, it comes into view where that stands and not at its end first */}
      {landing && <div className="motion-wait absolute inset-x-0 top-0 flex justify-center pt-21 sm:pt-23"><Loading label={t("chat-chatview.loading_chat")} /></div>}
      <ScrollFade surface="page" />
      {main && <AnchorEdge scroller={scrollEl} />}
      {railSource.ticks.length > 0 && (
        <Suspense fallback={null}>
          <NavRail ticks={railSource.ticks} total={railSource.total} scroller={scrollEl} onJump={railSource.select} reset={navigationScope} />
        </Suspense>
      )}
      <JumpPill open={away && !jumpInDock && !landing} label={jumpLabel(newSince)} onClick={toEnd} />
      {!landing && !picked && !open && !waits && unreadPill}
      <ReturnPill open={picked && !open} onClick={backToOrigin} />
    </div>
  );
}

export function ChatTimelineStart({ session, isMain, starting, opening, waitsFirst, machineName, noDetails,
  tr, earlier, dayTaken, outgoing, onRetryEarlier }: {
  session?: Session;
  isMain: boolean;
  starting: boolean;
  opening: boolean;
  waitsFirst: boolean;
  machineName: ReturnType<typeof machineWithHub>;
  noDetails: boolean;
  tr: Pick<Transcript, "loading" | "items" | "error" | "reload" | "earlierError">;
  onRetryEarlier: () => void;
  earlier: Pick<Stitched, "loadingEarlier" | "hasMore" | "stretches">;
  dayTaken: ReadonlySet<string>;
  outgoing: number;
}) {
  const [asked, setAsked] = useState(false);
  return <>
    {session?.start_error && (session.start_error_code ? (
      // a refusal with a code: the hub's whole sentence in the user's language, its remedy last, under a title
      <div role="alert" data-testid="start-error-coded" className="rounded-control bg-inset px-3 py-2 text-[13px]">
        <div className="font-medium text-red">{t("chat-chatview.start_failed_title")}</div>
        <p className="mt-0.5 leading-relaxed text-ink-2 [overflow-wrap:anywhere]">{session.start_error}</p>
      </div>
    ) : <div role="alert" className="rounded-control bg-inset px-3 py-2 text-[13px] text-red">{t("chat-chatview.start_failed", { error: session.start_error })}</div>)}
    {session?.start_error_code === "shell_waiting" && <Suspense fallback={null}><ShellQuestion session={session} /></Suspense>}
    {(starting || session?.facets?.start_phase) && !tr.loading && !outgoing && !tr.items.length &&
      <Loading label={startPhaseLabel(session?.facets?.start_phase)} />}
    {/* over the content's top padding, in the scroller: starting and ending an older page move nothing on screen,
        and nothing writes scrollTop for it (that would stop a touch fling) */}
    {!earlier.loadingEarlier && tr.earlierError && (
      <EarlierFailure error={tr.earlierError} onRetry={onRetryEarlier} />
    )}
    {earlier.loadingEarlier && (
      <div data-loading-earlier className="pointer-events-none absolute inset-x-0 top-1 flex justify-center">
        <Loading label={t("chat-chatview.loading_earlier")} />
      </div>
    )}
    {/* also over a chat whose first page came back empty (#2450): it reads as loaded and empty, not as still loading;
        not under a notice that the chat's details are missing */}
    {((!earlier.hasMore && !tr.loading && (tr.items.length > 0 || earlier.stretches.length > 0 || (!tr.error && !starting && !session?.start_error && !noDetails))) || opening) && (isMain && !tr.items.length && !earlier.stretches.length && !opening && !outgoing
      ? <p data-main-start className="flex min-h-[45dvh] items-center justify-center px-4 text-center text-[15px] text-balance text-ink-2">{t("chat-chatview.main_start")}</p>
      : <div className="text-center text-[11.5px] text-ink-3">{session?.cwd && !isMain ? t("chat-chatview.started_in", { project: projectName(session) }) : t("chat-chatview.chat_start")}</div>)}
    {opening && !dayTaken.has(new Date().toLocaleDateString("sv")) && <DayLine date={startOfDay(Date.now())} />}
    {waitsFirst && !tr.items.length && (
      // a Codex opened with no first message (lib/codex-waiting.ts): it waits for one, from here or its terminal
      <p data-testid="codex-waiting" className="rounded-control bg-inset px-3 py-2 text-[13px] leading-relaxed text-ink-2">
        {t("chat-chatview.codex_waiting", { computer: machineName })}
      </p>
    )}
    {/* a chat that did not load says that alone: the hub's next try at it is quiet, and the owner's shows on their button. Nor does
        it say it under the notice that the hub has no such chat, which has a Retry of its own */}
    {tr.loading && !tr.error && !tr.items.length && !opening && (
      <div className="motion-wait flex justify-center py-16">
        <Loading label={starting ? t("chat-chatview.preparing") : t("chat-chatview.loading_chat")} />
      </div>
    )}
    {tr.error && !tr.items.length && !noDetails && (
      <div className="flex flex-col items-center gap-3 py-16 text-center">
        <p className="text-[13px] text-ink-2">{tr.error}</p>
        <Button onClick={() => { setAsked(true); tr.reload(); }} icon="retry" busy={asked && tr.loading}>
          {t("chat-chatview.retry")}
        </Button>
      </div>
    )}
  </>;
}

export function ChatTimelineRows({ mid, sid, role, session, tr, earlier, projection, ctx,
  recovery, recap, failed, canRetry, latestTime, compactStarted, unread }: {
  unread?: ReturnType<typeof import("./UnreadBoundary").useUnreadBoundary>;
  mid: string;
  sid: string;
  role: ConversationRole;
  session?: Session;
  tr: Pick<Transcript, "preview" | "expandFold" | "hasLater">;
  earlier: Pick<Stitched, "host">;
  projection: ReturnType<typeof useChatRows>;
  ctx: ChatContextValue;
  recovery: Pick<ReturnType<typeof useChatRecovery>, "bannerError" | "turnFix" | "limitOn" | "limitLine" | "exhausted">;
  recap: ReturnType<typeof useChatRecap>;
  failed: ReadonlyMap<string, OutboxEntry[]>;
  canRetry: boolean;
  latestTime?: string;
  compactStarted?: string;
}) {
  const isMain = role === "main";
  const { lines, rows: transcriptRows, lastLine, activePreview, busySegment } = projection;
  const { bannerError, turnFix, limitOn, limitLine, exhausted } = recovery;
  const { open, onClose: dismissRecap } = recap;
  const sessionKey = `${mid}/${sid}`;
  // off screen (SegmentView `offscreen`). Not on a touch-only screen: keeping the view still as one is drawn can stop a
  // fling there.
  const touch = useMedia(NO_HOVER);
  const drawnLast = useMemo(() => new Set(lines.filter((l) => l.kind === "segment").slice(-2).map((l) => l.id)), [lines]);
  const offscreen = (line: ChatLine) => !touch && line.kind === "segment" && !line.live && !drawnLast.has(line.id);
  // After the end marker the last reply can still be waiting for its item. Its text stays visible
  // without keeping the exchange working, even if the host already reported completion.
  const previewFor = (line: ChatLine) => (line.kind === "segment" || isRoundLine(line)) &&
    line.live && activePreview ? tr.preview || undefined : undefined;
  const failedBefore = (id: string) => {
    const list = failed.get(id);
    return list ? <OutboxBubbles mid={mid} sid={sid} entries={list} canRetry={canRetry} /> : null;
  };
  const renderChat = (row: Extract<TimelineRow, { kind: "chat" | "line" }>) => {
    const line = row.line;
    const latest = !tr.hasLater && line.id === lastLine?.id;
    const failed = failedBefore(line.id);
    const body = !isMain && open?.line === line.id ? <OpenRecapLine open={open} onClose={dismissRecap} />
      : line.id === bannerError?.id ? null : (
        <ChatLineView
          line={line}
          unread={unread?.anchor?.row === row.id && unread.divider ? { id: unread.anchor.id, divider: unread.divider } : undefined}
          mid={mid}
          sid={sid}
          preview={previewFor(line)}
          expandFold={tr.expandFold}
          launcher={isMain ? session?.launcher : undefined}
          fix={isMain && latest ? turnFix : undefined}
          turnErrorCode={latest ? session?.turn_error_code : undefined}
          limit={line.kind === "apiError" && line.id === limitOn ? limitLine : undefined}
          exhausted={line.kind === "apiError" && latest ? exhausted : undefined}
          isMain={isMain}
          busy={line.id === busySegment || undefined}
          compacting={(line.kind === "segment" || isRoundLine(line)) && line.live && Boolean(compactStarted) || undefined}
        />
      );
    return <Fragment key={row.id}>{failed ? <div className="flex flex-col gap-5">{failed}{body}</div> : body}</Fragment>;
  };
  const timelineRenderers = {
    handoff: (row) => <div key={row.id} className="contents" data-line={row.id}><Suspense fallback={null}><RolloverCard row={row} mid={mid} sid={sid} /></Suspense></div>,
    day: (row) => isMain ? <DayLine key={row.id} date={row.date} /> : <div key={row.id} data-day-divider={row.id}><DayLine date={row.date} /></div>,
    feed: (row) => <FeedLineView key={row.id} item={row.item} undone={row.undone} />,
    rule_group: (row) => <FeedGroupView key={row.id} receiptKind={row.receiptKind} items={row.items} />,
    mode: (row) => <ModeChangeDivider key={row.id} change={row.change} session={session} />,
    chat: renderChat,
    line: renderChat,
  } satisfies { [K in TimelineRow["kind"]]: (row: Extract<TimelineRow, { kind: K }>) => React.ReactNode };

  return (
    <LatestMessageTime.Provider value={latestTime}>
      <ChatContext.Provider value={ctx}>
        <CardConversation.Provider value={isMain ? sid : ""}>
          {earlier.host && <Suspense fallback={null}><EarlierStretches key={earlier.host.scope} {...earlier.host} offscreen={offscreen} role={role} /></Suspense>}
          <TranscriptWindow
            key={sessionKey}
            scope={sessionKey}
            rows={transcriptRows}
            pin={unread?.anchor?.row}
            idOf={transcriptRowId}
            estimate={transcriptRowHeight}
            kind="lines"
            gap={20}
            draw={(row) => {
              switch (row.kind) {
                case "handoff": return timelineRenderers.handoff(row);
                case "day": return timelineRenderers.day(row);
                case "feed": return timelineRenderers.feed(row);
                case "rule_group": return timelineRenderers.rule_group(row);
                case "mode": return timelineRenderers.mode(row);
                case "chat": return timelineRenderers.chat(row);
                case "line": return timelineRenderers.line(row);
                default: { const exhaustive: never = row; return exhaustive; }
              }
            }}
          />
        </CardConversation.Provider>
      </ChatContext.Provider>
    </LatestMessageTime.Provider>
  );
}

export function ChatTimelineSupervision({ session, isMain, away }: { session?: Session; isMain: boolean; away: boolean }) {
  return !isMain && !away && session?.todo && <Suspense fallback={null}><WorkerSupervisionCard session={session} /></Suspense>;
}

function startPhaseLabel(phase: string | undefined) {
  switch (phase) {
    case "spawned": return t("chat-chatview.start_phase_spawned");
    case "signing_in": return t("chat-chatview.start_phase_signing_in");
    case "tools_ready": return t("chat-chatview.start_phase_tools_ready");
    case "first_turn_sent": return t("chat-chatview.start_phase_first_turn_sent");
    default: return t("chat-chatview.starting_agent");
  }
}
