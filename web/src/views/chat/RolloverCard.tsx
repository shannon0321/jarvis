import { useId, useMemo } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { handoffSnapshot } from "../../lib/handoff-snapshot";
import { handoffBody, type HandoffRow } from "../../lib/rollover";
import { Collapse } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { useExpanded } from "./expanded";
import { useFullText } from "./FullText";

const sections: Record<string, string> = {
  summary: "chat-rollover.summary", choices: "chat-rollover.choices", constraints: "chat-rollover.constraints",
  waiting: "chat-rollover.waiting", notes: "chat-rollover.notes", tasks: "chat-rollover.tasks", agents: "chat-rollover.agents",
  pending: "chat-rollover.pending", followups: "chat-rollover.followups", excerpts: "chat-rollover.excerpts",
  brief: "chat-rollover.brief", snapshot: "chat-rollover.snapshot",
  rules: "chat-rollover.rules", decisions: "chat-rollover.decisions", quotes: "chat-rollover.quotes",
};

/** Where the conversation went on in a fresh session: one quiet line that says why, and opens what was handed over. */
export default function RolloverCard({ row, mid, sid }: { row: HandoffRow; mid: string; sid: string }) {
  const [open, setOpen] = useExpanded(mid + "/" + sid + ":" + row.id);
  const panel = useId();
  const full = useFullText(row.body && row.item.full_size ? row.item : undefined, mid, sid);
  const { at: since, reason, automatic, groups } = useMemo(() => handoffSnapshot(handoffBody(full.text) ?? row.body ?? "", row.snapshot), [full.text, row.body, row.snapshot]);
  const at = clock(since || row.item.ts);
  return (
    <section className="w-full min-w-0 py-1" data-rollover>
      <div className="flex items-center justify-center gap-3 text-label text-ink-2">
        <span className="h-px flex-1 bg-line-strong max-sm:hidden" />
        {/* one text, so that where it does not fit in a line it goes on in the next without a hole */}
        <p className="min-w-0 text-center text-balance [overflow-wrap:anywhere]">
          <Icon name="arrowLeftRight" size={14} className="mr-2 inline-block align-[-2px]" />
          {automatic ? t("chat-rollover.automatic") : reason || t("chat-rollover.title")}
          {at && <span className="whitespace-nowrap"> · <time className="tabular-nums">{at}</time></span>}
          {(row.snapshot || row.body) && (
            <button type="button" className="touch-hit ml-2 inline-flex items-center gap-1 rounded-control px-1 whitespace-nowrap hover:text-ink"
              aria-expanded={open} aria-controls={panel} onClick={() => {
                if (!open && full.more) void full.getText().catch(() => {});
                setOpen(!open);
              }}>
              {t("chat-rollover.open")}
              <Chevron open={open} from="down" />
            </button>
          )}
        </p>
        <span className="h-px flex-1 bg-line-strong max-sm:hidden" />
      </div>
      <Collapse open={open} lazy>
        <div id={panel} className="mx-auto mt-2 max-w-xl space-y-3 rounded-card bg-surface px-3 py-3 text-meta text-ink shadow-card select-text">
          {groups.map(({ key, text }) => (
            <div key={key}>
              <h4 className="mb-1 text-label font-medium text-ink-2">{Object.hasOwn(sections, key) ? t(sections[key]) : key}</h4>
              <div className="whitespace-pre-wrap [overflow-wrap:anywhere]">{text}</div>
            </div>
          ))}
          {full.more}
        </div>
      </Collapse>
    </section>
  );
}
