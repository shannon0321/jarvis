import { formatNumber, t } from "../../i18n";
import { contextSource } from "../../lib/context-policy";
import { contextProgress } from "../../lib/context-progress";
import type { Session } from "../../lib/types";
import { Dialog } from "../../ui/atoms";

type Progress = ReturnType<typeof contextProgress>;

function reason(trigger?: string) {
  switch (trigger) {
    case "auto": case "automatic": return t("context-policy.automatic");
    case "manual": case "user": return t("context-policy.manual");
    default: return t("context-policy.unknown");
  }
}

export function contextFacts(session: Session, { reading, limit, rollover, compacts }: Progress) {
  const binding = session.facets?.context_binding;
  const native = session.facets?.native_context;
  const boundary = reading.compact_boundary;
  const rows: [string, string][] = [];
  const tokens = (value: number) => t("chat-sessioninfo.tokens", { value: formatNumber(value) });
  const fact = (name: string, actual?: number, request?: number, source?: string) => {
    if (!actual && !request) return;
    const value = actual ? tokens(actual) : t("chat-modelpill.context_wait");
    const requested = request && request !== actual && t("context-policy.requested", { value: formatNumber(request) });
    rows.push([name, [value, requested, contextSource(source)].filter(Boolean).join(" · ")]);
  };
  const usable = reading.usable_window_tokens ?? reading.context_window;
  const selected = reading.basis ? native?.selected_window_tokens : undefined;
  fact(t("context-policy.capacity"), selected || usable, binding?.policy.context_window_tokens, binding?.window_source);
  if (selected && selected !== usable) fact(t("context-policy.usable"), usable);
  const at = reading.auto_compact_at_tokens ?? reading.compact_threshold_tokens ?? (compacts ? limit : undefined);
  if (reading.basis && native?.auto_compact_enabled === false) {
    rows.push([t("context-policy.compact"), t("context-policy.off")]);
  } else {
    fact(t("context-policy.compact"), at, binding?.policy.auto_compact_tokens, binding?.auto_compact_source);
  }
  if (rollover) fact(t("context-policy.rollover"), limit);
  if (boundary) {
    const { pre_tokens: before, post_tokens: after } = boundary;
    const change = before != null && after != null && `${formatNumber(before)} → ${tokens(after)}`;
    rows.push([t("context-policy.reason"), [reason(boundary.trigger), change].filter(Boolean).join(" · ")]);
  }
  return rows;
}

export function ContextFacts({ session, progress }: { session: Session; progress: Progress }) {
  const rows = contextFacts(session, progress);
  if (!rows.length) return null;
  return (
    <dl className="mt-3 divide-y divide-line text-label tabular-nums" data-context-facts>
      {rows.map(([label, value]) => (
        <div key={label} className="flex items-baseline justify-between gap-3 py-2">
          <dt className="shrink-0 text-ink-2">{label}</dt>
          <dd className="text-right text-ink">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function ContextUsageDialog({ open, onClose, session, main }: { open: boolean; onClose: () => void; session: Session; main: boolean }) {
  const progress = contextProgress(session, main);
  const { label, percent, used, limit, mismatch } = progress;
  const detail = mismatch ? t("context-policy.difference") : progress.reading.state === "awaiting_confirmation" ? t("context-policy.awaiting")
    : percent == null ? t("context-policy.no_limit") : progress.rollover ? t("context-policy.until_rollover")
    : progress.compacts ? t("context-policy.until_compact") : t("context-policy.until_full");
  return (
    <Dialog open={open} onClose={onClose} title={t("context-policy.title")}>
      <div data-context-details>
        <div className="flex flex-wrap items-baseline justify-between gap-x-3 tabular-nums">
          <strong className="text-title text-ink">{label}</strong>
          {used != null && <span className="text-meta text-ink-2">{t("chat-sessioninfo.tokens", { value: percent != null && limit ? `${formatNumber(used)} / ${formatNumber(limit)}` : formatNumber(used) })}</span>}
        </div>
        <p className="mt-1 text-label text-ink-2">{detail}</p>
        <ContextFacts session={session} progress={progress} />
      </div>
    </Dialog>
  );
}
