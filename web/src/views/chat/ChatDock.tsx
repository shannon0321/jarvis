import { hasInteractionDrafts } from "../../lib/interaction-drafts";
import { lazy, Suspense, useEffect, useRef } from "react";
import { t } from "../../i18n";
import { focusedCard, focusedFirst } from "../../lib/card-focus";
import { foldTray } from "../../lib/cockpit";
import { attentionReason, externalLink } from "../../lib/format";
import { lazyPage } from "../../lib/lazy-page";
import { useEchoes } from "../../lib/decision-echo";
import type { CodedFailure } from "../../lib/readiness";
import type { Session } from "../../lib/types";
import { cx } from "../../ui/atoms";
import { StatusMark } from "../../ui/StatusMark";
import { Icon } from "../../ui/icons";
import { CompactionStrip } from "../assistant/AssistantChat";
import { useMissionPart } from "../cockpit/mission-context";
import { ChatOnlyNote, FailureCard, ReadinessCard, type ReadinessGate } from "../assistant/Readiness";
import { PartBoundary } from "../PartBoundary";
import { PendingCards } from "./Interactions";
import { UltracodeLostNote } from "./Ultracode";
import { DOCK_MAX } from "./dock";
import type { useChatCards } from "./use-chat-cards";
import type { useChatDockFocus } from "./use-chat-dock-focus";

// not with the first screen, but there by the time a question is: a page is often opened to one that waits
const DecisionDock = lazyPage(() => import("../cockpit/DecisionDock").then((m) => m.DecisionDock), { idle: true });
const DecisionEchoes = lazyPage(() => import("../cockpit/DecisionEchoes").then((m) => m.DecisionEchoes));
const GoalBar = lazy(() => import("./GoalBar").then((m) => ({ default: m.GoalBar })));
const InteractionDraftNotice = lazyPage(() => import("./InteractionDraftNotice").then((m) => m.InteractionDraftNotice));
const ContextRestartNotice = lazyPage(() => import("./ContextRestartNotice").then((m) => m.ContextRestartNotice));
const ModelFallbackCard = lazy(() => import("./ModelFallbackCard").then((m) => ({ default: m.ModelFallbackCard })));
export function ChatDock({ main, focus, dockAbove, picking, onInput, pills, children, composer }: {
  /** The main conversation reads in a narrower column. */
  main?: boolean;
  focus: Pick<ReturnType<typeof useChatDockFocus>, "short" | "onDockFocus" | "onDockBlur">;
  dockAbove: React.RefObject<HTMLDivElement | null>;
  picking: boolean;
  onInput?: () => void;
  pills: React.ReactNode;
  children: React.ReactNode;
  composer: React.ReactNode;
}) {
  const { short, onDockFocus, onDockBlur } = focus;
  return (
    <div
      data-chat-dock
      className={cx("mx-auto flex max-h-(--dock-max) w-full flex-col justify-end gap-1.5 px-4 pb-3 max-sm:[:root:not([data-kb])_&]:pb-[max(12px,env(safe-area-inset-bottom))] sm:pb-4 [@media(max-height:500px)]:pb-2", main ? "max-w-[760px] sm:px-5" : "max-w-[820px] sm:px-8")}
      style={{ "--dock-max": DOCK_MAX } as React.CSSProperties}
      onInput={onInput}
      onFocus={onDockFocus}
      onBlur={onDockBlur}
    >
      <div ref={dockAbove} data-chat-dock-above data-scroll-box hidden={picking} className="-mx-ring -mb-ring flex min-h-0 shrink flex-col gap-2 overflow-y-auto overscroll-contain p-ring scroll-p-ring not-has-[:not(.contents,:empty)]:hidden">
        {pills && <div className={short ? "shrink-0" : "contents"}>{pills}</div>}
        {children}
      </div>
      {composer}
    </div>
  );
}

/** Everything that waits for the owner, over Main's message box; nothing at all while nothing waits. */
function MainQuestions(props: { keyboard: boolean; onDismissKeyboard: () => void }) {
  const asked = useMissionPart((mission) => mission.needs.length > 0);
  // what waited already as the chat was opened stands there with it; whatever is asked from then on comes late
  const late = useRef(!asked);
  useEffect(() => {
    if (asked) return;
    late.current = true;
    // folded, it was so for the questions that waited then
    foldTray(false);
  }, [asked]);
  // an answer shows in Main the moment it is given
  useEffect(() => { if (asked) void DecisionEchoes.preload().catch(() => {}); }, [asked]);
  return asked ? <PartBoundary><Suspense fallback={null}><DecisionDock late={late.current} {...props} /></Suspense></PartBoundary> : null;
}

/** What was just answered over Main's message box, at the end of the conversation. */
export function DecisionTail({ tail }: { tail?: number }) {
  return useEchoes().length > 0 && <Suspense fallback={null}><DecisionEchoes tail={tail} /></Suspense>;
}

/** The questions this conversation asks, over its message box. Main's are everyone's, in one tray. */
export function ChatDockCards({ mid, sid, isMain, inPage, cards, focus }: {
  mid: string;
  sid: string;
  isMain: boolean;
  inPage?: boolean;
  cards: Pick<ReturnType<typeof useChatCards>, "pending" | "dockAnswered">;
  focus: Pick<ReturnType<typeof useChatDockFocus>, "compactDock" | "short" | "keyboard" | "cardField" | "dismissKeyboard">;
}) {
  const { pending, dockAnswered } = cards;
  const { compactDock, short, keyboard, cardField, dismissKeyboard } = focus;
  if (isMain) return <MainQuestions keyboard={keyboard && !cardField} onDismissKeyboard={dismissKeyboard} />;
  return (
    <PendingCards
      interactions={focusedFirst(pending, focusedCard())}
      answered={dockAnswered}
      offerNext={inPage ? { mid, sid } : undefined}
      narrow={compactDock}
      short={short && !cardField}
      keyboard={keyboard && !cardField}
      onDismissKeyboard={dismissKeyboard}
    />
  );
}

export function ChatDockNotices({ mid, sid, session, isMain, archivedHere, gate, failure, onCloseFailure,
  beforeGoal, afterSetup }: {
  mid: string;
  sid: string;
  session?: Session;
  isMain: boolean;
  archivedHere?: Session | null;
  gate: ReadinessGate;
  failure: CodedFailure | null;
  onCloseFailure: () => void;
  beforeGoal: React.ReactNode;
  afterSetup: React.ReactNode;
}) {
  return <>
    {hasInteractionDrafts() && <Suspense fallback={null}><InteractionDraftNotice mid={mid} sid={sid} /></Suspense>}
    {!isMain && session?.model_fallback && <Suspense fallback={null}><ModelFallbackCard session={session} headless={false} /></Suspense>}
    {isMain && session && <CompactionStrip session={session} />}
    {session?.context_restart_recommended && !archivedHere && (
      <Suspense fallback={null}>
        <ContextRestartNotice key={JSON.stringify([session.manager, mid, sid])} session={session} isMain={isMain} />
      </Suspense>
    )}
    {failure ? <FailureCard failure={failure} onClose={onCloseFailure} onHelp={gate.help} onConfirm={gate.confirm} /> : <ReadinessCard gate={gate} />}
    <ChatOnlyNote gate={gate} />
    {gate.dialog}
    {session && !isMain && <AttentionNote session={session} />}
    {session && !isMain && <UltracodeLostNote session={session} />}
    {afterSetup}
    {beforeGoal}
    {session?.goal && !isMain && <Suspense fallback={null}><GoalBar goal={session.goal} /></Suspense>}
  </>;
}

/** Above the composer while a session needs you and its host says why (a botmux attention, iOS AttentionNote):
 *  the reason and "Open in Lark" its topic. */
function AttentionNote({ session }: { session: Session }) {
  const reason = attentionReason(session);
  if (!reason) return null;
  const link = externalLink(session);
  return (
    <div role="status" data-testid="chat-attention" className="flex items-start gap-2 rounded-[12px] border-l-2 border-attention bg-inset px-3 py-2 text-[12.5px]" style={{ animation: "fade-up 200ms var(--ease-out-strong) both" }}>
      <span className="flex h-[18px] shrink-0 items-center"><StatusMark state="needs_you" /></span>
      <span className="min-w-0 flex-1 whitespace-pre-wrap break-words text-ink-2 [overflow-wrap:anywhere]">{reason}</span>
      {link && (
        <a href={link} target="_blank" rel="noopener noreferrer" className="flex shrink-0 items-center gap-1 whitespace-nowrap font-medium text-accent-ink hover:underline">
          <Icon name="external" size={12} />
          {t("chat-chatview.open_in_lark")}
        </a>
      )}
    </div>
  );
}
