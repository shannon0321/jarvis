import { useState } from "react";
import { t } from "../../i18n";
import { interactionDraftEntries } from "../../lib/interaction-drafts";
import { useStore } from "../../lib/store";
import { Button, copyText } from "../../ui/atoms";

/** An externally closed card leaves its draft available in the conversation. */
export function InteractionDraftNotice({ mid, sid }: { mid: string; sid: string }) {
  const interactions = useStore((state) => state.interactions);
  const loaded = useStore((state) => state.loaded);
  const [, refresh] = useState(0);
  if (!loaded) return null;
  const open = new Set(interactions.map((ix) => ix.id));
  for (const entry of interactionDraftEntries()) {
    if (entry.machine !== mid || entry.session !== sid || open.has(entry.id)) continue;
    const text = Object.values(entry.draft?.fields ?? {})
      .map((field) => field.text || field.picked.join(", ")).filter(Boolean).join("\n");
    if (!text) continue;
    return (
      <div role="status" className="flex flex-wrap items-center gap-2 rounded-control bg-inset px-3 py-2 text-meta text-ink-2">
        <span className="min-w-0 grow">{t("chat-interactions.draft_retained")}</span>
        {!entry.private && <Button size="sm" tone="quiet" onClick={() => copyText(text)}>{t("chat-interactions.copy_draft")}</Button>}
        <Button size="sm" tone="quiet" onClick={() => { entry.dismiss(); refresh((value) => value + 1); }}>{t("chat-interactions.discard_draft")}</Button>
      </div>
    );
  }
  return null;
}
