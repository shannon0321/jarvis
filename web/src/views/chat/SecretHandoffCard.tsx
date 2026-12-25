import { useState } from "react";
import { t } from "../../i18n";
import { answerCard } from "../../lib/card-answer";
import { secretHandoffInput } from "../../lib/tool-detail";
import type { Interaction } from "../../lib/types";
import { Button, toast } from "../../ui/atoms";
import { InteractionCardFrame } from "./InteractionCardFrame";
import { useChatCardTapGuard } from "./card-tap-guard";
import { useCardKeys } from "./use-card-keys";

/**
 * The hand-off card: an Agent asks to store a secret into a provider (secret_store), once the user approves here. Only
 * this card approves it (lib/card-answer.ts sends its approval with the card's feature; Overview's rows and the
 * notifications open the chat instead), and no key does: Allow is a press of its button. It says what is stored
 * where: each field with the item it goes to, and the note the manager adds.
 */
export function SecretHandoffCard({ ix }: { ix: Interaction }) {
  const [busy, setBusy] = useState<"allow" | "deny" | null>(null);
  const keys = useCardKeys();
  const tapGuard = useChatCardTapGuard(ix);
  const { variables, prompt } = secretHandoffInput(ix.tool_input);
  // nothing says what would be stored: only Deny
  const ready = variables.length > 0;
  const go = async (body: Record<string, unknown>, key: "allow" | "deny") => {
    setBusy(key);
    const r = await answerCard(ix, body, { handoffCard: true });
    if (!r.ok) r.shown || toast(r.error, "error");
    else if (r.already) toast(t("chat-interactions.already_answered"), "info");
    setBusy(null);
  };
  return (
    <InteractionCardFrame
      kicker={t("chat-interactions.permission_kicker")}
      waits
      title={ix.tool_title || ix.summary || t("chat-interactions.secret_handoff_title")}
      cardKeys={keys}
      tapGuard={tapGuard}
      footer={
        <>
          <Button tone="quiet" busy={busy === "deny"} disabled={busy !== null} onClick={() => void go({ allow: false }, "deny")}>
            {t("chat-interactions.deny")}
          </Button>
          <span className="flex gap-1.5">
            <Button tone="primary" busy={busy === "allow"} disabled={busy !== null || !ready} onClick={() => void go({ allow: true }, "allow")}>
              {t("chat-interactions.allow")}
            </Button>
          </span>
        </>
      }
    >
      <div className="flex flex-col gap-2">
        <p className="text-[13px] leading-relaxed text-ink">{ix.summary}</p>
        <ul className="flex flex-col gap-1">
          {variables.map((v) => (
            <li key={v.name} data-handoff-variable className="flex min-w-0 items-baseline gap-2">
              <code className="shrink-0 font-mono text-[12px] text-ink">{v.name}</code>
              <span className="min-w-0 break-words text-[13px] text-ink-2">{v.title ? `${v.provider} › ${v.title}` : v.provider}</span>
            </li>
          ))}
        </ul>
        {prompt && (
          <div className="flex flex-col gap-0.5 text-[12px] leading-snug text-ink-3">
            <span data-handoff-prompt className="whitespace-pre-wrap break-words [overflow-wrap:anywhere]">{prompt}</span>
          </div>
        )}
        <span className="text-[12px] leading-snug text-ink-3">{t("chat-interactions.secret_handoff_note")}</span>
      </div>
    </InteractionCardFrame>
  );
}
