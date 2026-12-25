import { t } from "../i18n";
import type { TaskConditions } from "../lib/types";

export function TaskConditionsPanel({ conditions, sessionName }: {
  conditions?: TaskConditions;
  sessionName: (id: string) => string | undefined;
}) {
  if (!conditions?.watches?.length && !conditions?.leases?.length) return null;
  return <div className="space-y-2 px-3 py-2 text-meta text-ink-2" aria-live="polite">
    {!!conditions.watches?.length && <section>
      <h5 className="font-medium text-ink">{t("assistant-tasks.active_conditions")}</h5>
      <ul>
        {conditions.watches.map((watch) => <li className="flex flex-wrap gap-x-2" key={watch.id}>
          <span>{watchLabel(watch.kind)}</span>
          <span>{watch.observation ? t("assistant-tasks.watch_status", { state: watch.observation }) :
            watch.kind === "webhook" ? t("assistant-tasks.watch_pending_callback") : t("assistant-tasks.watch_pending")}</span>
        </li>)}
      </ul>
    </section>}
    {!!conditions.leases?.length && <section>
      <h5 className="font-medium text-ink">{t("assistant-tasks.resource_leases")}</h5>
      <ul>
        {conditions.leases.map((lease) => {
          const session = sessionName(lease.session_id) || lease.session_id;
          return <li className="flex flex-wrap gap-x-2 [overflow-wrap:anywhere]" key={lease.id}>
            <span>{lease.key}</span>
            <span>{lease.mode === "shared" ? t("assistant-tasks.lease_shared") : t("assistant-tasks.lease_exclusive")}</span>
            <span>{lease.state === "held" ? t("assistant-tasks.lease_held", { session }) :
              t("assistant-tasks.lease_waiting", { position: lease.position ?? 1, session })}</span>
          </li>;
        })}
      </ul>
    </section>}
  </div>;
}

function watchLabel(kind: string): string {
  switch (kind) {
    case "command": return t("assistant-tasks.watch_command");
    case "http": return t("assistant-tasks.watch_http");
    case "webhook": return t("assistant-tasks.watch_webhook");
    case "process": return t("assistant-tasks.watch_process");
    case "file": return t("assistant-tasks.watch_file");
    case "event": return t("assistant-tasks.watch_event");
    default: return kind;
  }
}
