import { useCallback, useState } from "react";
import { formatNumber, t } from "../../i18n";
import type { InteractiveTerminal, SessionDiagnostics } from "../../lib/turn-model-wire";
import { Button } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { lazyDialog } from "../../ui/LazyOverlay";
import { InteractiveTerminalCallout } from "./InteractiveTerminalCallout";

const UnhandledEventsDialog = lazyDialog(() => import("./UnhandledEventsDialog").then((m) => m.UnhandledEventsDialog));

export function SessionFacetStrip({ diagnostics, interactiveTerminal, onOpenTerminal }: {
  diagnostics?: SessionDiagnostics;
  interactiveTerminal?: InteractiveTerminal;
  onOpenTerminal?: () => void;
}) {
  return (
    <>
      {diagnostics && <SessionDiagnosticsSummary diagnostics={diagnostics} />}
      {onOpenTerminal && (
        <div className="mx-auto w-full max-w-[820px] px-5 pt-3 sm:px-8">
          <InteractiveTerminalCallout terminal={interactiveTerminal} onOpen={onOpenTerminal} />
        </div>
      )}
    </>
  );
}

function SessionDiagnosticsSummary({ diagnostics }: { diagnostics: SessionDiagnostics }) {
  const [open, setOpen] = useState(false);
  const close = useCallback(() => setOpen(false), []);
  return (
    <div className="flex shrink-0 px-3 py-1">
      <Button onClick={() => setOpen(true)}>
        <Icon name="warning" size={14} className="text-attention" />
        {t("chat-eventdiag.count", { count: formatNumber(diagnostics.unhandled_count) })}
      </Button>
      <UnhandledEventsDialog diagnostics={diagnostics} open={open} onClose={close} />
    </div>
  );
}
