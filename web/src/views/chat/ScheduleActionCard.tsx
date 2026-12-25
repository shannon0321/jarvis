import { t } from "../../i18n";
import { navigate } from "../../lib/router";
import type { WorkOperation } from "../../lib/work-operation";
import { Icon } from "../../ui/icons";
import { WorkProcessCard } from "../../ui/WorkProcessCard";

export function ScheduleActionCard({ operation }: { operation: Extract<WorkOperation, { card: "schedule" }> }) {
  const card = operation.schedule;
  const { status, at, every, cron } = card;
  const label = status === "failed" ? t("chat-followup.action_failed")
    : status === "pending" ? t("chat-followup.action_pending")
    : status === "cancelled" ? t("chat-followup.cancelled")
    : every ? t("chat-followup.repeating_every", { every })
    : cron ? t("chat-followup.repeating")
    : at ? t("chat-followup.once_at", { at })
    : t("chat-followup.once");
  const preview = status === "failed" ? operation.raw : [card.preview, (every || cron) && at, cron].filter(Boolean).join(" · ");
  return <WorkProcessCard
    data={{
      "data-schedule-action": status,
      "data-work-tool": card.tool,
      "data-tool-use": operation.callId,
      "data-items": operation.items,
    }}
    lead={<Icon name="clock" size={15} />}
    title={card.title || t("chat-followup.task")}
    badge={label}
    preview={preview}
    onClick={status === "saved" ? () => navigate({ name: "routines" }) : undefined}
  />;
}
