import { useCallback, useEffect, useMemo } from "react";
import { t } from "../../i18n";
import { provideBackgroundChat } from "../../lib/background-panel";
import { sessionTitle } from "../../lib/format";
import { provideInspectorChat } from "../../lib/inspector-chat";
import { useShownTurn } from "../../lib/main-pose";
import { LinkManager } from "../../lib/manager-choice";
import { useStore } from "../../lib/store";
import { workerSupervision } from "../../lib/todo-supervisor";
import { segments } from "../../lib/turn-segments";
import { placeFailed } from "../../lib/outbox";
import { composerSlot, terminalWaits } from "../../lib/session-view";
import { shownUndelivered } from "../../lib/undelivered";
import { NARROW, useFinePointer, useMedia } from "../../lib/viewport";
import { useReadinessGate } from "../assistant/Readiness";
import { ViewLayer } from "../session/ViewLayer";
import { ChatComposerSlot } from "./ChatComposerSlot";
import { ChatContext } from "./chat-context";
import { ChatDeliveryTail, DraftRefusalDialog } from "./ChatDeliveryTail";
import { ChatEdges, useChatColumn } from "./ChatColumn";
import { ChatDock, ChatDockCards, ChatDockNotices, DecisionTail } from "./ChatDock";
import { Header } from "./ChatHeader";
import { useRailControls } from "../cockpit/rail-context";
import { useChatProgress } from "./ChatProgress";
import { ChatSearchDialog, useChatSearchControls } from "./ChatSearchControls";
import { ChatSessionNotices } from "./ChatSessionNotices";
import { ChatTerminalFacets, ChatTerminalLayers, useChatTerminal } from "./ChatTerminal";
import { ChatTimeline, ChatTimelineRows, ChatTimelineStart, ChatTimelineSupervision } from "./ChatTimeline";
import type { Outgoing } from "./Composer";
import { pickParts } from "./picking-parts";
import { useChatCards } from "./use-chat-cards";
import { useChatComposer } from "./use-chat-composer";
import { useChatDelivery } from "./use-chat-delivery";
import { useChatDockFocus } from "./use-chat-dock-focus";
import { useChatHistory, useChatResultSeen, useChatTranscript } from "./use-chat-history";
import { useChatMessageActions } from "./use-chat-message-actions";
import { useChatMessageReconciliation, useChatMessages } from "./use-chat-messages";
import { useChatRecap, useChatRecovery } from "./use-chat-recovery";
import { useChatRowLinks } from "./use-chat-row-links";
import { useChatRows } from "./use-chat-rows";
import { useChatSession } from "./use-chat-session";
import { useChatTurn } from "./use-chat-turn";
import { TerminalWaitLine } from "./TerminalWaitLine";
import { useChatVoice } from "./use-chat-voice";
import { VoiceBar, VoiceEnded, VoiceTail } from "./voice/VoiceParts";
export { Header } from "./ChatHeader";

interface ChatViewProps {
  mid: string;
  sid: string;
  starting?: boolean;
  /** The agent's own page (`/s/…`, `/t/…`): its terminal is a view of the middle, switched in place with the header's
   *  "Terminal" | "Chat" and ⌘J. Elsewhere the chat is all there is. */
  inPage?: boolean;
  /** A worker's conversation in its lead's Team panel (#5180, views/chat/TeamPanel.tsx): no header of its own (the panel's
   *  strip says whose it is), a phone's dock, and Esc there closes the panel rather than stopping the worker. */
  embedded?: boolean;
  /** The conversation's manager is offline: what the box says instead, and nothing can be sent. */
  offline?: string;
  /** Only the main conversation keeps its latest page across browser loads. */
  mainCache?: { scope: string; manager?: string };
  /** A message to open the chat at (`?at=`, a search hit's, #6283): landed on once it is in, paging back for it. */
  landAt?: string;
}

export function ChatView(props: ChatViewProps) {
  return <Conversation key={JSON.stringify([props.mid, props.sid])} {...props} />;
}

function Conversation({ mid, sid, starting: launching, inPage, embedded,
  offline, mainCache, landAt }: ChatViewProps) {
  const column = useChatColumn();
  const chat = useChatSession({ mid, sid, inPage, offline, landAt });
  const { session, detail, recovering, role, isMain, archivedHere, named, machineName, away, subagents, offlineLine, refusedNoRow } = chat;
  const narrow = useMedia(NARROW);
  const fine = useFinePointer();
  const terminal = useChatTerminal(mid, sid, session, { inPage, embedded, isMain });
  const { view, shell, shellHere, switchable, openTerminal } = terminal;
  const chatVisible = view === "chat" && !shell.open;
  const focus = useChatDockFocus(view, fine, narrow, Boolean(embedded));
  const cards = useChatCards(mid, sid, session, { embedded, isMain, narrow });
  const { interactions } = cards;
  const rail = useRailControls();

  const { tr, items, latest, tailItems } = useChatTranscript(mid, sid, session, { launching, embedded, mainCache });
  const messages = useChatMessages(mid, sid, tailItems);
  const { outgoing, pending, outbox } = messages;
  const turn = useChatTurn(mid, sid, session, latest, { recovering, away, outgoing, subagents, escape: !embedded && view === "chat" });
  const { state, working, interrupt, segs } = turn;
  // from the first tool of the turn on, the butler at the head of the column works
  useShownTurn(isMain && latest.authoritative && turn.turnWorking && !outgoing ? latest.items : undefined);
  useChatMessageReconciliation(mid, sid, latest, segs, messages, state, refusedNoRow);
  const history = useChatHistory(mid, sid, tr, {
    isMain, embedded, engines: isMain ? undefined : session?.engine_history, pending, outbox, interactionCount: interactions.length,
  });
  const { earlier, scroll } = history;
  useChatResultSeen(mid, sid, session, tr, scroll, chatVisible, working);

  const gate = useReadinessGate(isMain);
  const stopped = !recovering && composerSlot(session, { assistant: isMain, offline: Boolean(offlineLine) }) === "stopped";
  const composerBlocked = gate.blocked ?? chat.noRowBlock;
  const delivery = useChatDelivery({
    mid, sid, session, embedded, isMain, missing: detail.missing, clears: chat.clears,
    refusedNoRow, blocked: gate.blocked, messages, scroll, terminal,
  });
  const { sendCurrent, stopLoop, localSendTimes } = delivery;

  const projection = useChatRows({
    mid, sid, role, session, tr, earlier, turn, outgoing, inputs: messages.inputs,
  });
  const search = useChatSearchControls(mid, sid, { tr, history, rows: projection.rows, landAt, fine });
  const handedOn = useStore((s) => !isMain && !away && session?.todo ? ["processing", "main"].includes(workerSupervision(session, s.todos, s.interactions, s.assistant?.main)?.state ?? "") : false);
  const { ctx, jump } = useChatRowLinks({
    mid, sid, role, embedded, session, handedOn, detailLoading: detail.loading,
    tr, items, projection, scroll, locateItem: search.locateItem, cards, terminal, subagents, localSendTimes,
  });
  useEffect(() => (isMain || embedded ? undefined : provideBackgroundChat(mid, sid, { stopLoop, jumpToCall: jump })), [isMain, embedded, mid, sid, stopLoop, jump]);

  const voice = useChatVoice(mid, sid, session, { isMain, embedded, offline: offlineLine, items: tailItems });
  const { personaName, voiceOwner, voiceState, voiceCall, voiceLabel, voiceEntry } = voice;
  const notFound = chat.gone && !chat.known && !archivedHere && !tr.loading && !tr.items.length && !outbox.length;
  const title = isMain ? chat.mainTitle : notFound ? t("chat-chatview.not_found_title")
    : named ? sessionTitle(named) : t("chat-chatview.session");
  const messageActions = useChatMessageActions({
    mid, sid, isMain, session, archived: archivedHere, title, personaName, canCompose: chat.canCompose,
    noRow: chat.noRow, working, tr: latest, items,
  });
  const { actions, picker, endPick, forwardFrom } = messageActions;
  const composer = useChatComposer(mid, sid, {
    isMain, embedded, clears: chat.clears, session, named: chat.gone ? archivedHere : named, machineName, away, items: tailItems,
  });
  const recovery = useChatRecovery({
    mid, sid, session, isMain, lines: projection.latestLines, items: tailItems, transcriptItems: latest.items, focusComposer: focus.focusComposer,
    onEditLastMessage: messageActions.onEditLastMessage, turn, delivery, outgoing,
    composerAccess: { canCompose: chat.canCompose, disabled: chat.composerDisabled, stopped, offline: Boolean(offlineLine), blocked: Boolean(gate.blocked) },
  });
  const send = useCallback((out: Outgoing) => {
    recovery.cancelCompactResend();
    return sendCurrent(out);
  }, [recovery.cancelCompactResend, sendCurrent]);
  const recap = useChatRecap(mid, sid, isMain, projection.lines);
  const compactDisabled = Boolean(composerBlocked || chat.composerDisabled || working || stopped);
  const inspectorState = useMemo(() => ({
    items: tr.items,
    hasEarlier: tr.hasMore,
    slashTarget: composer.slashTarget,
    onCompact: delivery.compact,
    compactDisabled,
    team: cards.team,
    sides: cards.sideControl,
    children: cards.children,
    openTerminal,
  }), [tr.items, tr.hasMore, composer.slashTarget, delivery.compact, compactDisabled, cards.team, cards.sideControl, cards.children, openTerminal]);
  useEffect(() => (isMain || embedded ? undefined : provideInspectorChat(mid, sid, inspectorState)), [isMain, embedded, mid, sid, inspectorState]);

  const starting = Boolean(launching) && !tr.items.length && !tr.preview && state !== "working";
  const opening = isMain && !tr.items.length && outgoing > 0;
  const progress = useChatProgress(mid, sid, { session, role, tr: latest, turn, lines: projection.latestLines, messages, localSendTimes, scroll, opening, starting });
  const placed = useMemo(() => placeFailed(projection.lines, messages.failures), [projection.lines, messages.failures]);
  const kept = shownUndelivered(session, latest.items, pending.map((p) => p.id));
  const rounds = useMemo(() => (tr.hasLater ? segments(tr.items) : segs).filter((segment) => segment.user).length, [tr.hasLater, tr.items, segs]);
  return (
    <LinkManager.Provider value={session?.manager ?? mainCache?.manager}>
      <div {...column} className="chat-layout flex h-full min-w-0 flex-col">
        {!embedded && (
          <Header
            session={chat.gone ? archivedHere : named}
            title={title}
            machineName={machineName}
            main={isMain}
            onSearch={search.openSearch}
            view={switchable ? view : undefined}
            onView={switchable ? terminal.setView : undefined}
            onTerminal={openTerminal}
            onShell={shellHere ? shell.toggle : undefined}
            shellOpen={shell.open}
            chatWaits={!chatVisible && (interactions.length > 0 || state === "needs_you")}
            terminalWaits={terminalWaits(session, interactions)}
            onDetails={!isMain && !embedded && session ? rail.inspect : undefined}
          />
        )}
        <ChatTerminalFacets session={session} terminal={terminal} />
        <ChatSessionNotices
          archivedHere={archivedHere} notFound={notFound} noDetails={chat.noDetails} error={detail.error} retry={chat.retryDetail}
        />

        <div className="session-workspace flex min-h-0 min-w-0 flex-1 flex-col">
          <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
            <ViewLayer bare={!switchable && !shellHere} on={chatVisible} from="start">
              <ChatTimeline
                mid={mid} sid={sid} main={isMain && !embedded} partial={projection.partial} scroll={scroll} actions={actions} search={search}
                jumpInDock={progress.jumpInDock}
              >
                <ChatTimelineStart
                  session={session} isMain={isMain} starting={starting} opening={opening}
                  waitsFirst={chat.waitsFirst} machineName={machineName} noDetails={chat.noDetails}
                  onRetryEarlier={() => void tr.loadEarlier({ retry: true })}
                  tr={tr} earlier={earlier} dayTaken={projection.dayTaken} outgoing={outgoing}
                />
                <ChatTimelineRows
                  mid={mid} sid={sid} role={role} session={session} tr={tr} earlier={earlier}
                  projection={projection} ctx={ctx} recovery={recovery} recap={recap}
                  failed={placed.before} canRetry={!refusedNoRow}
                  latestTime={turn.latestTime} compactStarted={progress.compactStarted}
                />
                {!tr.hasLater && <>
                  {isMain && !embedded && <DecisionTail tail={tr.items.at(-1)?.seq} />}
                  <ChatDeliveryTail mid={mid} sid={sid} rest={placed.rest} keptUndelivered={kept} canRetry={!refusedNoRow} />
                  <ChatContext.Provider value={ctx}>{progress.feedback}</ChatContext.Provider>
                  {/* the terminal's card in the dock takes the words itself */}
                  {!cards.pending.some((ix) => ix.interactive_terminal_id && ix.session_id === sid) && <TerminalWaitLine mid={mid} sid={sid} />}
                  {voiceState && <VoiceTail owner={voiceOwner} persona={personaName} />}
                  <ChatTimelineSupervision session={session} isMain={isMain} away={away} />
                </>}
              </ChatTimeline>

              <ChatDock
                focus={focus} dockAbove={recovery.dockAbove} picking={Boolean(picker)} onInput={recap.onDockInput}
                pills={progress.pills}
                composer={
                  <>
                    {voiceEntry.dialog}
                    {voiceState === "live" && voiceCall && (
                      <div className="shrink-0">
                        <VoiceBar call={voiceCall} session={session} cards={interactions} label={voiceLabel} persona={personaName} onStopAgent={interrupt} />
                      </div>
                    )}
                    {picker && pickParts.Bar && <pickParts.Bar pick={picker} chat={forwardFrom} onEnd={endPick} />}
                    {/* a conversation that is not found has nothing to write to: the notice over it has the ways on */}
                    {!notFound && <ChatComposerSlot
                      mid={mid} sid={sid} session={session} isMain={isMain}
                      access={{
                        offline: offlineLine, recovering, disabled: chat.composerDisabled, blocked: composerBlocked,
                        gone: chat.gone, refusedNoRow, waitsFirst: chat.waitsFirst, stopped, away: away ? machineName : undefined,
                      }}
                      voiceOffer={voiceEntry.offer} turn={turn} composer={composer} edits={messageActions} focus={focus}
                      sending={pending.length > 0} onSend={send} openTerminal={openTerminal} hidden={voiceState === "live" || Boolean(picker)}
                    />}
                  </>
                }
              >
                <ChatDockCards
                  mid={mid} sid={sid} isMain={isMain} inPage={inPage} cards={cards} focus={focus}
                />
                <ChatDockNotices
                  mid={mid} sid={sid} session={session} isMain={isMain} archivedHere={archivedHere}
                  gate={gate} failure={delivery.failure} onCloseFailure={delivery.clearFailure}
                  afterSetup={voiceState === "ended" && <VoiceEnded owner={voiceOwner} />} beforeGoal={recovery.banner}
                />
              </ChatDock>
              {!embedded && !narrow && <ChatEdges column={column.id} />}
            </ViewLayer>
            <ChatTerminalLayers mid={mid} sid={sid} session={session} terminal={terminal} termLayer={focus.termLayer} />
          </div>
        </div>
        <ChatSearchDialog controls={search} rounds={rounds} hasMore={earlier.liveHasMore} />
        <DraftRefusalDialog refusal={delivery.draftRefusal} onClose={delivery.closeRefusal} onClear={delivery.clearAndSend} />
      </div>
    </LinkManager.Provider>
  );
}
