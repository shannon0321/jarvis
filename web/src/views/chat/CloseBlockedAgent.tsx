import { useState } from "react";
import { t } from "../../i18n";
import { appArchiveDeps, archiveAgent, archiveSession } from "../../lib/agent-archives";
import { getSession, useStore } from "../../lib/store";
import type { Interaction } from "../../lib/types";
import { Button } from "../../ui/atoms";

export function CloseBlockedAgent({ ix, disabled }: { ix: Interaction; disabled: boolean }) {
  const session = useStore(() => getSession(ix.machine_id, ix.session_id));
  const [confirming, setConfirming] = useState(false);
  const [closing, setClosing] = useState(false);
  if (!session || session.assistant || session.status !== "blocked") return null;
  const close = async () => {
    if (closing) return;
    setClosing(true);
    await archiveAgent(session, true, { ...appArchiveDeps, archive: s => archiveSession(s, true, true) });
    setClosing(false);
    setConfirming(false);
  };
  if (!confirming) return <Button className="pointer-coarse:min-h-11" disabled={disabled} onClick={() => setConfirming(true)}>{t("chat-interactions.close_agent")}</Button>;
  return <div className="flex min-w-0 flex-col gap-2">
    <p className="text-ink-2">{t("chat-interactions.close_agent_hint")}</p>
    <div className="flex flex-wrap gap-2">
      <Button className="pointer-coarse:min-h-11" disabled={disabled || closing} onClick={() => setConfirming(false)}>{t("chat-interactions.close_agent_cancel")}</Button>
      <Button tone="danger" className="pointer-coarse:min-h-11" busy={closing} disabled={disabled || closing} onClick={() => void close()}>{t("chat-interactions.close_agent_confirm")}</Button>
    </div>
  </div>;
}
