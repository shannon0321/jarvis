import { t } from "../../i18n";
import { isInteractiveUnhandledEventNotice } from "../../lib/turn-upcast";
import type { Item } from "../../lib/types";
import { Icon } from "../../ui/icons";

export function UnknownEventNotice({ item }: { item: Item }) {
  const args = item.facets?.notice?.args;
  const event = args?.event || args?.event_kind || args?.type || item.facets?.native?.type;
  const harness = args?.harness || item.facets?.native?.agent;
  const interactive = isInteractiveUnhandledEventNotice(item);
  const title = interactive
    ? (harness && event ? t("chat-eventdiag.interactive_event", { harness, event })
      : event ? t("chat-eventdiag.interactive_event_only", { event })
      : item.text || t("chat-eventdiag.title"))
    : (harness && event ? t("chat-eventdiag.event", { harness, event })
      : event ? t("chat-eventdiag.event_only", { event })
      : item.text || t("chat-eventdiag.title"));

  if (!interactive) {
    return (
      <div data-items={item.id} className="flex min-w-0 items-start gap-2 px-1 py-1 text-meta text-ink-2">
        <Icon name="info" size={13} className="mt-0.5 shrink-0 text-ink-3" />
        <div className="min-w-0 [overflow-wrap:anywhere]">
          <p>{title}</p>
          {args?.reason && <p className="whitespace-pre-wrap text-ink-3">{args.reason}</p>}
        </div>
      </div>
    );
  }

  return (
    <div data-items={item.id} className="flex min-w-0 items-start gap-2 rounded-card bg-inset px-3 py-2 text-meta">
      <Icon name="warning" size={14} className="mt-0.5 shrink-0 text-attention" />
      <div className="min-w-0 [overflow-wrap:anywhere]">
        <p className="font-medium text-ink">{title}</p>
        <p className="text-ink-2">{t("chat-eventdiag.interactive_hint")}</p>
        {args?.reason && <p className="whitespace-pre-wrap text-ink-3">{args.reason}</p>}
      </div>
    </div>
  );
}
