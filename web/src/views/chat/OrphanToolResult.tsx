import { t } from "../../i18n";
import type { Item } from "../../lib/types";
import { Disclosure, DisclosurePanel, DisclosureTrigger } from "../../ui/Disclosure";
import { Chevron } from "../../ui/icons/IconTurn";
import { useFullText } from "./FullText";
import { useExpanded } from "./expanded";
import { useReveal } from "./search-reveal";

export function OrphanToolResult({ item, mid, sid, scope }: { item: Item; mid: string; sid: string; scope: string }) {
  const [open, setOpen] = useExpanded(`${scope}result:${item.id}`);
  const { text, more } = useFullText(item, mid, sid);
  useReveal(scope, [item.id], () => {
    if (open) return;
    setOpen(true);
    return () => setOpen(false);
  });

  return (
    <div data-items={item.id}>
      <Disclosure open={open} onOpenChange={setOpen}>
        <DisclosureTrigger className="group touch-hit flex items-center gap-1 rounded-control px-2 py-1 text-meta text-tool-ink hover:bg-hover">
          {t("chat-chatsearch.category_tool_output")}
          <Chevron from="down" size={14} className="group-aria-expanded:[--turn:180deg]" />
        </DisclosureTrigger>
        <DisclosurePanel className="px-2">
          {text ? <pre className="m-0 whitespace-pre-wrap [overflow-wrap:anywhere] text-meta text-tool-ink">{text}</pre>
            : !more && <span className="text-meta text-tool-ink">{t("chat-actionrow.no_content")}</span>}
          {more}
        </DisclosurePanel>
      </Disclosure>
    </div>
  );
}
