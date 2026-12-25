import { useInteractiveTerminals, type InteractiveTerminalWait } from "../../lib/interactive-terminals";
import TerminalWaitSheet from "./TerminalWaitSheet";

/** The opened terminal, followed while its command waits, and said to be over once it is. */
export function TerminalWaitHost({ terminal, onClose }: { terminal: InteractiveTerminalWait; onClose: () => void }) {
  const current = useInteractiveTerminals().find((x) => x.id === terminal.id);
  return <TerminalWaitSheet terminal={current ?? terminal} live={Boolean(current)} onClose={onClose} />;
}
