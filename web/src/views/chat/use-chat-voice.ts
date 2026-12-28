import { useCallback, useEffect, useId, useMemo } from "react";
import { useAssistantName } from "../../lib/assistant-identity";
import { sessionCan } from "../../lib/format";
import { agentLabel } from "../../lib/mentions";
import type { Item, Session } from "../../lib/types";
import { useVoiceCall, useVoiceState, voiceCalls } from "../../lib/voice/calls";
import { useVoiceEntry } from "./voice/VoiceParts";

export function useChatVoice(mid: string, sid: string, session: Session | undefined, options: {
  isMain: boolean;
  embedded?: boolean;
  offline?: string;
  items: React.RefObject<Item[]>;
}) {
  const { isMain, embedded, offline, items } = options;
  const assistantName = useAssistantName();
  // Voice chat: the call is this page's to draw (the same chat may be open twice, a page and a side panel) and goes on
  // without it (lib/voice/calls.ts). A chat drawn inside another page takes none back. ChatView learns only whether a call
  // is on here.
  const voiceId = useId();
  const voiceOwner = useMemo(() => ({ mid, sid, owner: voiceId }), [mid, sid, voiceId]);
  useEffect(() => {
    if (!embedded) voiceCalls.arrive(voiceOwner);
    return () => voiceCalls.leave(voiceOwner);
  }, [voiceOwner, embedded]);
  const voiceState = useVoiceState(voiceOwner);
  const voiceCall = useVoiceCall(voiceOwner);
  const voiceLabel = isMain ? assistantName : session ? agentLabel(session) : "Claude";
  const readItems = useCallback(() => items.current, [items]);
  const voiceEntry = useVoiceEntry({ ...voiceOwner, session, items: readItems, label: voiceLabel, off: Boolean(offline) || !sessionCan(session, "send") });
  return { personaName: assistantName, voiceOwner, voiceState, voiceCall, voiceLabel, voiceEntry };
}
