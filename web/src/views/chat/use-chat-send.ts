import { useCallback, useRef } from "react";
import { conversationKey, pickedLauncher, pickedModel } from "../../lib/assistant-chat";
import type { OutgoingPayload } from "../../lib/compact-resend";
import { sendComposerMessage } from "../../lib/outbox";
import { switchRefused } from "../../lib/session-models";
import type { Outgoing } from "./Composer";

interface ChatSendOptions {
  applySwitch?: boolean;
  slashCommand?: string;
  onSending(at: number): void;
  onRetired(): void;
}

/** Owns the composer's send intent and the recent inputs used by compact-and-resend. */
export function useChatSend(mid: string, sid: string, isMain: boolean) {
  const deliveredPayloads = useRef(new Map<string, OutgoingPayload>());
  const internalCompactIds = useRef(new Set<string>());
  const localSendTimes = useRef(new Map<string, number>()).current;

  const post = useCallback((out: Outgoing, id: string, options: ChatSendOptions) => {
    if (!internalCompactIds.current.has(id)) {
      const recent = deliveredPayloads.current;
      if (recent.size >= 20) recent.delete(recent.keys().next().value!);
      recent.set(id, { text: out.text, images: out.images.map(({ mime, data }) => ({ mime, data })) });
    }
    if (localSendTimes.size >= 20) localSendTimes.delete(localSendTimes.keys().next().value!);
    localSendTimes.set(id, performance.now());
    const key = conversationKey(mid, sid);
    const entry = {
      id,
      text: out.text,
      images: out.images,
      at: Date.now(),
      launcher: isMain ? pickedLauncher(key) : undefined,
      model: isMain ? pickedModel(key) : undefined,
      applySwitch: options.applySwitch,
      deliveryMode: out.deliveryMode,
      slashCommand: options.slashCommand,
    };
    return sendComposerMessage(mid, sid, entry, {
      clearDraft: out.edit?.clearDraft,
      onSending: () => options.onSending(entry.at),
      onRetired: options.onRetired,
      // An edit or a launcher switch refused before delivery leaves the draft in the composer.
      restoreDraft: (error) => Boolean(out.edit) || switchRefused(error),
    });
  }, [isMain, localSendTimes, mid, sid]);

  return { post, deliveredPayloads, internalCompactIds, localSendTimes };
}
