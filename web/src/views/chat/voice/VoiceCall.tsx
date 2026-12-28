// What a voice call draws in the conversation's page besides the composer's entry (docs/assistant/voice.md 6.2,
// docs/web/web.md "Voice chat"): the bar (VoiceBar.tsx), its captions as the thread's last rows, the row that stays after a
// call ended by itself, and the dialog that says why a call cannot start here. A chunk of its own, off the first screen:
// VoiceParts.tsx loads it with the call's code when the page's first call starts (so the bar takes the composer's place
// at once), or once the composer's button explains instead of starting. Each part reads the call itself, so ChatView
// (the hot path) only learns whether a call is on.
import { useMemo, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { useAssistantName } from "../../../lib/assistant-identity";
import { isMainSession } from "../../../lib/conversation-role";
import { openAgent } from "../../../lib/handoff";
import { agentLabel } from "../../../lib/mentions";
import { navigate } from "../../../lib/router";
import { getSession, useStore } from "../../../lib/store";
import { CAPTIONS_SHOWN } from "../../../lib/voice/captions";
import { useVoiceCall, useVoiceSnapshot, useVoiceState, voiceCalls, type VoiceOwner } from "../../../lib/voice/calls";
import { endNote, unavailableNote } from "../../../lib/voice/notes";
import { Button, Dialog, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { interruptConversation } from "../chat-session-requests";
import { CaptionRow, VoiceBar } from "./VoiceBar";
import type { VoiceUnavailableWhy } from "./VoiceParts";

export { VoiceBar } from "./VoiceBar";

/** Why the composer's voice button cannot start a call here, what its click opens: `why` is the availability it explains
 *  and the hub's HTTPS address for this page (null when it advertises none). */
export function VoiceUnavailableDialog({ open, why, onClose }: { open: boolean; why: VoiceUnavailableWhy | null; onClose: () => void }) {
  const note = why ? unavailableNote(why.availability, why.https) : null;
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={note?.title}
      width={420}
      footer={
        <>
          <Button tone="quiet" onClick={onClose}>{t("voice.close")}</Button>
          {note?.settings && (
            <Button
              tone="primary"
              onClick={() => {
                onClose();
                navigate(note.settings!);
              }}
            >
              {t("voice.open_settings")}
            </Button>
          )}
          {note?.https && (
            <Button tone="primary" icon="external" href={note.https}>
              {t("voice.open_https")}
            </Button>
          )}
        </>
      }
    >
      <p data-testid="voice-unavailable" className="text-[13px] leading-relaxed whitespace-pre-line text-ink-2">{note?.message}</p>
      {note?.https && <p className="mt-2 rounded-control bg-inset px-2.5 py-1.5 font-mono text-[12px] break-all text-ink shadow-hairline">{new URL(note.https).origin}</p>}
    </Dialog>
  );
}

/** The call's captions at the end of the thread: temporary rows, in this tab only, not saved (docs/assistant/voice.md 1.2
 *  C): the last few, in the order they were said; ⋯ › All captions has them all. Not a live region: a screen reader
 *  would read them over the voice itself. */
export function VoiceTail({ owner, persona }: { owner: VoiceOwner; persona: string }) {
  const call = useVoiceCall(owner);
  const snap = useVoiceSnapshot(call);
  const captions = snap?.captions.slice(-CAPTIONS_SHOWN) ?? [];
  if (!captions.length) return null;
  return (
    <div data-testid="voice-tail" aria-label={t("voice.tail_title")} className="flex flex-col gap-1.5 border-l-2 border-ai/40 pl-3" style={{ animation: "fade-up 200ms ease-out both" }}>
      <div className="flex items-center gap-1.5 text-[11.5px] font-medium text-ink-3">
        <Icon name="voice" size={12} />
        <span className="truncate">{t("voice.tail_title")}</span>
      </div>
      {captions.map((c) => (
        <div key={c.id} data-voice-caption={c.role} data-final={c.final || undefined}>
          <CaptionRow who={c.role === "user" ? t("voice.you") : persona} user={c.role === "user"} text={c.text} final={c.final} />
        </div>
      ))}
    </div>
  );
}

/** The call over a page that is not its conversation's: the way back, and its bar, or why it ended. */
export function VoiceAway({ owner }: { owner: VoiceOwner }) {
  const { mid, sid } = owner;
  const call = useVoiceCall(owner);
  const live = useVoiceState(owner) === "live";
  const assistantName = useAssistantName();
  const isMain = useStore((s) => isMainSession(s.assistant, sid));
  const session = useStore(() => getSession(mid, sid));
  const interactions = useStore((s) => s.interactions);
  const cards = useMemo(() => interactions.filter((ix) => ix.machine_id === mid && ix.session_id === sid), [interactions, mid, sid]);
  if (!call) return null;
  const name = isMain ? assistantName : session ? agentLabel(session) : "Agent";
  return (
    <section data-voice-away aria-label={t("voice.voice_chat")} className="mx-auto flex w-full max-w-[640px] shrink-0 flex-col gap-1 px-4 pt-2">
      <button type="button" onClick={() => isMain ? navigate({ name: "persona" }) : openAgent(mid, sid)} className="touch-hit flex h-7 max-w-full items-center gap-1 self-center rounded-control px-2 text-label text-ink-3 focus-ring-inset hover:bg-hover hover:text-ink">
        <span className="min-w-0 truncate">{t("voice.away", { name })}</span>
        <Icon name="chevronRight" size={13} className="shrink-0" />
      </button>
      {live ? <VoiceBar call={call} session={session} cards={cards} label={name} persona={assistantName}
        onStopAgent={() => void interruptConversation(mid, sid).catch((e) => toast(t("chat-chatview.interrupt_failed", { error: errorText(e) }), "error"))} />
        : <VoiceEnded owner={owner} />}
    </section>
  );
}

/** Over the composer after a call ended by itself, until the page leaves the conversation: "Voice ended · <why>", with
 *  Continue (an ending that may just pass) or Retry (a failure), Open settings and Details (the extension's own words). */
export function VoiceEnded({ owner }: { owner: VoiceOwner }) {
  const call = useVoiceCall(owner);
  const snap = useVoiceSnapshot(call);
  const [details, setDetails] = useState(false);
  if (!call || !snap || snap.phase.kind !== "ended") return null;
  const note = endNote(snap.phase.end, call.extensionID);
  if (!note) return null;
  return (
    <div role="status" data-testid="voice-ended" className="flex flex-wrap items-center gap-x-2 gap-y-1.5 rounded-[12px] bg-inset px-3 py-2 text-[12.5px] shadow-hairline" style={{ animation: "fade-up 200ms ease-out both" }}>
      <span className="flex min-w-[12rem] flex-1 items-center gap-2">
        <Icon name="voice" size={13} className="shrink-0 text-ink-3" />
        <span className="min-w-0 text-ink-2">{t("voice.ended", { why: note.text })}</span>
      </span>
      <span className="ml-auto flex flex-wrap items-center gap-1.5">
        {note.again && (
          <Button tone="secondary" className="h-7 px-2.5 text-[12px]" onClick={() => voiceCalls.resume(owner)}>
            {note.again === "resume" ? t("voice.continue") : t("voice.retry")}
          </Button>
        )}
        {note.settings && (
          <Button tone="quiet" className="h-7 px-2.5 text-[12px]" onClick={() => navigate(note.settings!)}>
            {t("voice.open_settings")}
          </Button>
        )}
        {note.details && (
          <Button tone="quiet" className="h-7 px-2.5 text-[12px]" onClick={() => setDetails(true)}>
            {t("voice.details")}
          </Button>
        )}
        <button
          type="button"
          aria-label={t("voice.close")}
          title={t("voice.close")}
          onClick={() => voiceCalls.leave(owner)}
          className="touch-hit flex size-7 shrink-0 items-center justify-center rounded-[8px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
        >
          <Icon name="x" size={13} />
        </button>
      </span>
      <Dialog open={details} onClose={() => setDetails(false)} title={t("voice.details")} width={460}>
        <pre className="max-h-60 overflow-auto rounded-[8px] bg-inset px-2.5 py-2 font-mono text-[12px] whitespace-pre-wrap text-ink shadow-hairline">{note.details}</pre>
      </Dialog>
    </div>
  );
}
