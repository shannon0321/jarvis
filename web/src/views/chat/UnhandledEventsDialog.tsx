import { formatDate, t } from "../../i18n";
import type { SessionDiagnostics } from "../../lib/turn-model-wire";
import { Dialog } from "../../ui/atoms";

export function UnhandledEventsDialog({ diagnostics, open, onClose }: {
  diagnostics: SessionDiagnostics;
  open: boolean;
  onClose: () => void;
}) {
  return (
    <Dialog open={open} onClose={onClose} title={t("chat-eventdiag.title")} width={560}>
      {diagnostics.log_path && (
        <dl className="mb-4 text-meta">
          <dt className="font-medium text-ink">{t("chat-eventdiag.log_path")}</dt>
          <dd className="break-all font-mono text-ink-2">{diagnostics.log_path}</dd>
        </dl>
      )}
      <ol className="flex flex-col gap-2">
        {diagnostics.recent.slice().reverse().map((sample, index) => (
          <li key={index} className="rounded-card bg-inset p-3 text-meta [overflow-wrap:anywhere]">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3">
              <span className="font-medium">{t("chat-eventdiag.event", { harness: sample.harness, event: sample.event_kind })}</span>
              <time className="text-ink-3" dateTime={sample.at}>{formatDate(sample.at, { dateStyle: "medium", timeStyle: "medium" })}</time>
            </div>
            <p className="mt-1 whitespace-pre-wrap text-ink-2">{sample.reason}</p>
            {sample.excerpt && <pre className="mt-2 whitespace-pre-wrap font-mono text-submeta text-ink-2">{sample.excerpt}</pre>}
          </li>
        ))}
      </ol>
    </Dialog>
  );
}
