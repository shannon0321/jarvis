// The end of an Agent's conversation while a terminal it opened waits for the owner to type: what it waits for and the way
// in, where the page would else say that it is at work.
import { t } from "../../i18n";
import { useTerminalWait, waitingAgent } from "../../lib/interactive-terminals";
import { Button } from "../../ui/atoms";
import { StatusMark } from "../../ui/StatusMark";
import { useRailControls } from "../cockpit/rail-context";

export function TerminalWaitLine({ mid, sid }: { mid: string; sid: string }) {
  const terminal = useTerminalWait(mid, sid);
  const { openTerminal } = useRailControls();
  if (!terminal) return null;
  return (
    <div role="status" data-terminal-waits={terminal.id} className="flex flex-wrap items-center gap-x-2 gap-y-2">
      <StatusMark state="needs_you" size="sm" label={false} />
      <span className="min-w-0 text-[length:var(--chat-body)] font-medium text-attention [overflow-wrap:anywhere]">
        {terminal.hint || t("main-terminal-wait.waiting", { agent: waitingAgent(terminal), machine: terminal.machine_name || terminal.machine_id })}
      </span>
      <Button size="sm" tone="primary" icon="terminal" className="[@media(pointer:coarse)]:min-h-11" onClick={() => openTerminal(terminal)}>{t("main-terminal-wait.open")}</Button>
    </div>
  );
}
