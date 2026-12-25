import { useState } from "react";
import { t } from "../../i18n";
import { href, onLinkClick, type Route } from "../../lib/router";
import { mergeRefs } from "../../lib/tap-guard";
import type { Interaction } from "../../lib/types";
import { Button, SECRET_INPUT } from "../../ui/atoms";
import { RowConfirm } from "../settings/SettingsParts";
import { InteractionCardFrame } from "./InteractionCardFrame";
import { useChatCardTapGuard } from "./card-tap-guard";
import { resolve } from "./interaction-actions";
import { useDraftField } from "./use-interaction-draft";
import { useTerminalInput } from "./use-terminal-input";

export function InteractiveTerminalCard({ ix }: { ix: Interaction }) {
  const input = useTerminalInput();
  const draft = useDraftField(ix, ix.dialog?.rev ?? "terminal");
  const text = draft.text;
  const [busy, setBusy] = useState<"send" | "terminate" | null>(null);
  const [ending, setEnding] = useState(false);
  // the button that ends it comes up where the first press was: the second tap of a double one is not taken for it
  const tapGuard = useChatCardTapGuard(ix, ending ? "/ending" : "");
  const terminal: Route = { name: "session", mid: ix.machine_id, sid: ix.session_id, view: "term" };
  const send = async (action: "send" | "terminate") => {
    if (busy) return;
    setBusy(action);
    await resolve(ix, action === "terminate" ? { action: "terminate_terminal" } : { text, keys: ["enter"] });
    setBusy(null);
  };
  return (
    <InteractionCardFrame kicker={t("chat-interactions.screen_kicker")} title={t("chat-interactions.terminal_title")} tapGuard={tapGuard} busy={busy !== null}
      footer={<form data-interactive-terminal-input className="flex w-full min-w-0 flex-col gap-1.5"
        onSubmit={(event) => { event.preventDefault(); void send("send"); }}>
        <div className="flex min-w-0 items-center gap-2">
          <input {...draft.input} ref={mergeRefs(input, draft.input.ref)} type="text" value={text} onChange={(event) => draft.change({ text: event.target.value })}
            aria-label={t("chat-interactions.terminal_input")} placeholder={t("chat-interactions.type_and_enter")}
            autoComplete="off" autoCapitalize="off" autoCorrect="off" disabled={busy !== null} {...SECRET_INPUT}
            className="h-8 min-w-0 flex-1 rounded-control bg-surface px-2.5 text-[13px] text-ink shadow-btn outline-none placeholder:text-ink-3 focus-ring" />
          <Button type="submit" tone="primary" busy={busy === "send"} disabled={busy !== null}>{t("chat-interactions.send")}</Button>
        </div>
        <div className="flex w-full flex-wrap items-center justify-end gap-2">
          <a href={href(terminal)} onClick={(event) => onLinkClick(event, terminal)} className="touch-hit px-1.5 text-[13px] text-accent-ink hover:underline">
            {t("chat-interactions.terminal_take_control")}
          </a>
          <RowConfirm open={ending} confirm={t("chat-interactions.terminal_terminate_confirm")} busy={busy === "terminate"} onCancel={() => setEnding(false)}
            onConfirm={() => void send("terminate").finally(() => setEnding(false))}
            trigger={<Button tone="quiet" disabled={busy !== null} onClick={() => setEnding(true)}>{t("chat-interactions.terminal_terminate")}</Button>} />
        </div>
      </form>}
    >
      {ix.screen && <pre className="max-h-28 overflow-auto rounded-control bg-inset px-2.5 py-1.5 font-mono text-[12px] leading-normal whitespace-pre-wrap text-ink-2">{ix.screen}</pre>}
    </InteractionCardFrame>
  );
}
