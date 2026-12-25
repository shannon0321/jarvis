// The terminal a `personad tty-exec` command waits in, over the page (TerminalWaitHost): the session's own
// terminal panel, its one pane driven at this size, so the owner types the password or the code straight into the
// command. The keys go over the hub's terminal stream to the pane; nothing is sent as a message, kept in the
// conversation or shown to a model. When the command ends the sheet says so and goes away by itself.
import { lazy, Suspense, useEffect, useRef } from "react";
import { t } from "../../i18n";
import { waitingAgent, type InteractiveTerminalWait } from "../../lib/interactive-terminals";
import { Button, Dialog, Loading } from "../../ui/atoms";
import { Icon } from "../../ui/icons";

const TerminalPanel = lazy(() => import("../session/TerminalPanel").then((m) => ({ default: m.TerminalPanel })));

/** How long "the command has ended" stays before the sheet goes. */
export const FINISHED_MS = 2400;

export default function TerminalWaitSheet({ terminal: x, live, onClose }: { terminal: InteractiveTerminalWait; live: boolean; onClose: () => void }) {
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => {
    if (live) return;
    const timer = setTimeout(() => close.current(), FINISHED_MS);
    return () => clearTimeout(timer);
  }, [live]);
  const what = [x.title, x.hint].filter(Boolean).join(" · ");
  return (
    <Dialog
      open
      onClose={onClose}
      width={760}
      title={t("main-terminal-wait.sheet_title")}
      footer={
        <div className="flex w-full min-w-0 items-center justify-between gap-3">
          <p data-terminal-safety className="flex min-w-0 items-center gap-1.5 text-meta text-ink-3">
            <Icon name="lock" size={12} className="shrink-0" />
            <span>{t("main-terminal-wait.safety")}</span>
          </p>
          <Button onClick={onClose}>{t("main-terminal-wait.close")}</Button>
        </div>
      }
    >
      <p className="mb-2.5 text-meta text-ink-2 [overflow-wrap:anywhere]">
        {t(x.waiting ? "main-terminal-wait.waiting" : "main-terminal-wait.running", { agent: waitingAgent(x), machine: x.machine_name || x.machine_id })}
        {what && <span className="text-ink-3"> · {what}</span>}
      </p>
      {live ? (
        <div data-terminal-wait-sheet className="-mx-5 flex h-[min(56vh,520px)] min-h-60 flex-col border-y border-line/60">
          <Suspense fallback={<div className="flex flex-1 items-center justify-center"><Loading /></div>}>
            <TerminalPanel mid={x.machine_id} sid={x.session_id} label={waitingAgent(x)} embedded singlePane drive />
          </Suspense>
        </div>
      ) : (
        <p role="status" data-terminal-finished className="flex items-center gap-2 rounded-control bg-inset px-3 py-3 text-label text-ink">
          <Icon name="check" size={14} className="shrink-0 text-green" />
          {t("main-terminal-wait.finished")}
        </p>
      )}
    </Dialog>
  );
}
