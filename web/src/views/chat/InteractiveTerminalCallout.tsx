import { t } from "../../i18n";
import type { InteractiveTerminal } from "../../lib/turn-model-wire";
import { Button } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

export function InteractiveTerminalCallout({ terminal, onOpen }: {
  terminal: InteractiveTerminal | undefined;
  onOpen: () => void;
}) {
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2 rounded-card bg-inset p-3 shadow-hairline">
      <Icon name="terminal" size={16} className="shrink-0 text-attention" />
      <div className="min-w-0 grow basis-40 [overflow-wrap:anywhere]">
        <p className="text-label font-medium text-ink">{terminal?.title || terminal?.command || t("chat-interactive-terminal.title")}</p>
        {terminal?.prompt_hint && <p className="mt-0.5 text-meta text-ink-2">{terminal.prompt_hint}</p>}
      </div>
      <Button tone="primary" onClick={onOpen}>{t("chat-interactive-terminal.open")}</Button>
    </div>
  );
}
