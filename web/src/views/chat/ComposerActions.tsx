import { useLayoutEffect, useRef } from "react";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { IconTurn } from "../../ui/icons/IconTurn";
import { t } from "../../i18n";
import type { VoiceOffer } from "./voice/VoiceParts";

const TOOL = "touch-hit flex size-8 shrink-0 items-center justify-center rounded-[9px] border border-transparent transition-[background-color,color,scale,transform] duration-150 ease-(--ease-out-strong) hover:bg-hover hover:text-ink active:scale-[0.94] aria-expanded:bg-hover-2 aria-expanded:text-ink motion-reduce:transition-none";
const GO = "touch-hit relative flex size-8 shrink-0 items-center justify-center rounded-[10px] transition-[background-color,color,opacity,scale,transform] duration-(--dur-state) ease-(--ease-out-strong) enabled:active:scale-[0.94] motion-reduce:transition-none";
const SEND = "bg-accent text-[#faf9f5] enabled:hover:opacity-90 disabled:bg-ink/12 disabled:text-ink-3";
const STOP = "bg-ink text-page enabled:hover:opacity-90";
const ROUND = "touch-hit flex size-8 shrink-0 items-center justify-center rounded-[10px] bg-ink text-surface transition-[opacity,scale,transform] duration-150 ease-(--ease-out-strong) enabled:hover:opacity-90 enabled:active:scale-[0.94] disabled:opacity-40 motion-reduce:transition-none";

/** Stop comes where Send was as the message goes: a tap or a key this soon after it was still meant for Send. */
const SEND_ECHO_MS = 600;

/** Send and Stop are one button, and what is on it is one drawing: the arrow closes into the square with the press that sends (`sending`: there is
 *  nothing to stop yet, and it says no other thing in between), and opens again when the turn is over or the owner writes on. While a
 *  stop is on its way a spinner stands over it. */
function SendStop({ onStop, sending, stopping, steer, canSend, onSend }: { onStop?: () => void; sending?: boolean; stopping?: boolean; steer: boolean; canSend: boolean; onSend: () => void }) {
  const stop = Boolean(onStop || sending && !canSend), waits = Boolean(onStop && stopping);
  const turned = useRef(-Infinity);
  useLayoutEffect(() => () => { turned.current = performance.now(); }, [stop]);
  return (
    <button
      type="button"
      data-testid={stop ? "composer-stop" : "composer-send"}
      aria-label={stop ? t(waits ? "chat-composer.stopping" : "chat-composer.interrupt") : t(steer ? "chat-composer.steer" : "chat-composer.send")}
      title={stop ? t(waits ? "chat-composer.stopping" : "chat-composer.interrupt_hint") : t(steer ? "chat-composer.steer" : "chat-composer.send_hint")}
      disabled={stop ? waits || !onStop : !canSend}
      // a key that is held goes on from the press before
      onKeyDown={(e) => { if (e.repeat) e.preventDefault(); }}
      // presses that go on from the one on Send (detail > 1), or come right after it, stop nothing
      onClick={(e) => { if (!stop) onSend(); else if (e.detail < 2 && performance.now() - turned.current > SEND_ECHO_MS) onStop?.(); }}
      className={cx(GO, stop ? STOP : SEND, waits && "opacity-45")}
      style={{ animation: "pop-in 180ms var(--ease-out-strong) both" }}
    >
      <IconTurn turn="send-stop" on={stop} size={16} className={waits ? "opacity-0" : undefined} />
      {waits && <span className="absolute"><Spinner size={12} /></span>}
    </button>
  );
}

export function ComposerPlus({ open, disabled, uploading, onClick }: {
  open?: boolean;
  disabled: boolean;
  uploading: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      data-composer-plus
      aria-label={t(open === undefined ? "chat-composerpanel.add_files" : "chat-composer.add_more")}
      title={t(open === undefined ? "chat-composerpanel.add_files" : "chat-composer.more_actions")}
      aria-haspopup={open === undefined ? undefined : "listbox"}
      aria-expanded={open}
      disabled={disabled}
      onMouseDown={(e) => e.preventDefault()}
      onClick={onClick}
      className={cx(TOOL, "text-ink-3 disabled:opacity-50")}
    >
      {uploading ? <Spinner /> : <Icon name="plus" size={15} />}
    </button>
  );
}

export function ComposerActions({ voice, roundVoice, editingPrompt, onStop, sending, stopping, blocked, nudge, steer, canSend, onSend }: {
  voice?: VoiceOffer;
  roundVoice: boolean;
  editingPrompt: boolean;
  onStop?: () => void;
  /** A message is on its way, and no turn has begun on it yet. */
  sending?: boolean;
  stopping?: boolean;
  blocked?: { label: string; onClick?: () => void; onNudge?: () => void };
  nudge: number;
  steer: boolean;
  canSend: boolean;
  onSend: () => void;
}) {
  return (
    <>
      {voice && !roundVoice && (
        <button
          type="button"
          data-testid="composer-voice"
          data-voice-mode={voice.mode}
          aria-label={t("voice.voice_chat")}
          title={voice.label}
          onClick={voice.onClick}
          className={cx(TOOL, voice.mode === "start" ? "text-ink-2" : "text-ink-3")}
        >
          <Icon name="voice" size={15} />
        </button>
      )}
      {editingPrompt ? null : roundVoice && voice ? (
        <button
          key="voice"
          type="button"
          data-testid="composer-voice"
          data-voice-mode="start"
          aria-label={t("voice.voice_chat")}
          title={voice.label}
          onClick={voice.onClick}
          className={ROUND}
          style={{ animation: "pop-in 180ms var(--ease-out-strong) both" }}
        >
          <Icon name="voice" size={15} />
        </button>
      ) : blocked && !onStop ? (
        // with a card over the box (`onNudge`), which has the words and the button, Send stays an arrow, quiet, and leads to
        // the same step
        <button
          key={`blocked-${nudge}`}
          type="button"
          data-testid="composer-blocked"
          aria-label={blocked.label}
          title={blocked.label}
          onClick={blocked.onClick}
          disabled={!blocked.onClick}
          className={blocked.onNudge ? cx(TOOL, "bg-ink/12 text-ink-3")
            : "touch-hit flex h-8 max-w-[60%] shrink-0 items-center gap-1 rounded-[10px] bg-ink px-3 text-[12px] font-medium whitespace-nowrap text-surface transition-[opacity,scale,transform] duration-150 ease-(--ease-out-strong) enabled:hover:opacity-90 enabled:active:scale-[0.94] disabled:bg-ink/12 disabled:text-ink-3 motion-reduce:transition-none"}
          style={{ animation: nudge ? "nudge-x 420ms ease-out both" : "pop-in 180ms var(--ease-out-strong) both" }}
        >
          {blocked.onNudge ? <Icon name="arrowUp" size={16} /> : <><span className="truncate">{blocked.label}</span>{blocked.onClick && <Icon name="chevronRight" size={11} className="shrink-0" />}</>}
        </button>
      ) : (
        <SendStop key="go" onStop={onStop} sending={sending} stopping={stopping} steer={steer} canSend={canSend} onSend={onSend} />
      )}
    </>
  );
}
