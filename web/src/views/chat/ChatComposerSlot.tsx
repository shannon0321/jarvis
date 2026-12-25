import { Suspense } from "react";
import { t } from "../../i18n";
import { sessionCan } from "../../lib/format";
import { takesMessagesAtWork } from "../../lib/harness-capabilities";
import { useTerminalWait } from "../../lib/interactive-terminals";
import { externalTranscriptAction, viewOnlyRow } from "../../lib/session-view";
import type { Session } from "../../lib/types";
import type { ReadinessGate } from "../assistant/Readiness";
import { TakeoverAction } from "./ChatHeader";
import { Composer, type Outgoing } from "./Composer";
import { StoppedAgentLine } from "./StoppedAgentLine";
import type { useChatComposer } from "./use-chat-composer";
import type { useChatDockFocus } from "./use-chat-dock-focus";
import type { useChatMessageActions } from "./use-chat-message-actions";
import type { useChatTurn } from "./use-chat-turn";
import type { VoiceOffer } from "./voice/VoiceParts";

type ComposerSlotOptions = {
  mid: string;
  sid: string;
  session?: Session;
  isMain: boolean;
  access: {
    offline?: string; recovering: boolean; disabled: boolean; blocked: ReadinessGate["blocked"];
    gone: boolean; refusedNoRow: boolean; waitsFirst: boolean; stopped: boolean;
    /** The computer its Agent runs on, by name, while it is offline. */
    away?: string;
  };
  turn: Pick<ReturnType<typeof useChatTurn>, "state" | "resumesOnSend" | "interruptibleTurn" | "backgroundOnly" | "interrupt" | "stopping">;
  voiceOffer: VoiceOffer | undefined;
  composer: ReturnType<typeof useChatComposer>;
  edits: Pick<ReturnType<typeof useChatMessageActions>, "onEditLastMessage" | "editProp" | "editingLast">;
  focus: Pick<ReturnType<typeof useChatDockFocus>, "composerBox" | "setTyping">;
  hidden: boolean;
  sending: boolean;
  onSend: (out: Outgoing) => Promise<boolean>;
  openTerminal: () => void;
};

export function ChatComposerSlot({ mid, sid, session, isMain, access, turn, voiceOffer, composer, edits, focus,
  hidden, sending, onSend, openTerminal }: ComposerSlotOptions) {
  const draftKey = `${mid}/${sid}`;
  const { offline: offlineLine, recovering, stopped: stoppedLine, disabled: composerDisabled, blocked: composerBlocked,
    gone, refusedNoRow, waitsFirst, away } = access;
  const { state, resumesOnSend, interruptibleTurn, backgroundOnly, interrupt, stopping } = turn;
  const { composerBox, setTyping } = focus;
  const { onEditLastMessage, editProp, editingLast } = edits;
  const { steerWhileBusy, commands, slashTarget, mention, bar, planMode } = composer;
  const transcriptHost = !recovering && !isMain && !offlineLine ? externalTranscriptAction(session) : undefined;
  const desktopLink = transcriptHost?.link;
  const terminalWaits = Boolean(useTerminalWait(mid, sid));
  const placeholder = offlineLine || away && t("chat-chatview.offline_placeholder", { device: away }) || t(
    waitsFirst ? "chat-chatview.codex_first_placeholder"
      : refusedNoRow ? (gone ? "chat-chatview.session_gone_placeholder" : "chat-chatview.connecting_placeholder")
        : viewOnlyRow(session) ? "chat-chatview.view_only"
          : terminalWaits ? "chat-chatview.terminal_waits_placeholder"
          : isMain ? "chat-chatview.ask_placeholder"
            : resumesOnSend || state === "offline" ? "chat-chatview.resume_placeholder"
              : interruptibleTurn && state !== "needs_you" && takesMessagesAtWork(session) ? "chat-chatview.working_placeholder" : "chat-chatview.agent_placeholder",
  );
  return (
    <div ref={composerBox} className="shrink-0" hidden={hidden}>
      {transcriptHost && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-control bg-inset px-3 py-2 text-sm text-ink-2">
          <p>{t(transcriptHost.text)}</p>
          {transcriptHost.canResume && session
            ? <Suspense fallback={null}><TakeoverAction key={draftKey} session={session} /></Suspense>
            : desktopLink && <a href={desktopLink} className="shrink-0 whitespace-nowrap text-accent-ink hover:underline">{t("chat-chatview.open_in_codex")}</a>}
        </div>
      )}
      {stoppedLine ? (
        <StoppedAgentLine mid={mid} sid={sid} onTerminal={openTerminal} />
      ) : (
        <div hidden={Boolean(transcriptHost)}>
          <Composer
            draftKey={draftKey}
            placeholder={placeholder}
            machineId={mid}
            agent={session?.agent}
            working={interruptibleTurn}
            steerWhileBusy={steerWhileBusy}
            needsYou={state === "needs_you"}
            onSend={onSend}
            disabled={composerDisabled}
            onEditLastMessage={onEditLastMessage}
            editingLast={editProp}
            loadingDraft={editingLast}
            onStop={!backgroundOnly && sessionCan(session, "interrupt") ? interrupt : undefined}
            sending={sending}
            stopping={stopping}
            commands={commands}
            slashTarget={slashTarget}
            suggestion={session?.suggestion}
            suggestionRisky={session?.suggestion_risky}
            mention={mention}
            autoFocus={!transcriptHost}
            carryDraft={isMain}
            onFocusChange={setTyping}
            blocked={composerBlocked}
            bar={bar}
            planMode={planMode}
            voice={voiceOffer}
          />
        </div>
      )}
    </div>
  );
}
