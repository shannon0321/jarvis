// A terminal an Agent opened that waits for the owner to type: what for, where, and the way into it. The line over the
// card names the task or the Agent.
import { t } from "../../i18n";
import { openAgent } from "../../lib/handoff";
import { waitingAgent, type InteractiveTerminalWait } from "../../lib/interactive-terminals";
import { Button } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { StatusMark } from "../../ui/StatusMark";
import { CardFrame } from "../../ui/CardFrame";
import { useRailControls } from "../cockpit/rail-context";

export default function TerminalWaitRow({ terminal: x, onOpen }: { terminal: InteractiveTerminalWait; onOpen: () => void }) {
  const machine = x.machine_name || x.machine_id;
  const asks = x.waiting && x.hint;
  const here = useRailControls().agent;
  return (
    <CardFrame
      kind={x.waiting ? "ask" : "notice"}
      data={{ "data-terminal-wait": x.id, "data-waiting": x.waiting ? "true" : undefined }}
      identity={
        <div className="mb-0.5 flex min-w-0 items-center gap-1.5 text-label font-medium text-ink">
          {x.waiting ? <StatusMark state="needs_you" size="sm" label={false} /> : <Icon name="terminal" size={13} className="shrink-0 text-ink-3" />}
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
            {asks || t(x.waiting ? "main-terminal-wait.waiting" : "main-terminal-wait.running", { agent: waitingAgent(x), machine })}
          </span>
        </div>
      }
      reason={[x.title, asks ? machine : x.hint].filter(Boolean).join(" · ") || undefined}
      actions={
        <>
          <Button size="sm" tone="primary" icon="terminal" onClick={onOpen} data-open-interactive-terminal>{t("main-terminal-wait.open")}</Button>
          {!(here?.mid === x.machine_id && here.sid === x.session_id) && <Button size="sm" tone="quiet" onClick={() => openAgent(x.machine_id, x.session_id)}>{t("main-terminal-wait.view_agent")}</Button>}
        </>
      }
    />
  );
}
