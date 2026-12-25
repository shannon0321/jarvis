// The criteria a completed task changed or added beyond its brief.
import { t } from "../../i18n";
import type { BriefCriterion } from "../../lib/brief";
import { StateGlyph } from "../../ui/icons/StateGlyph";

function Lines({ items }: { items: string[] }) {
  if (items.length === 1) return <>{items[0]}</>;
  return (
    <ul className="flex list-disc flex-col gap-0.5 pl-4">
      {items.map((x, i) => (
        <li key={i}>{x}</li>
      ))}
    </ul>
  );
}

/** Under a finished task's criteria (the review box's own list says met, missing and not checked, #3635): the
 *  criteria a scope change dropped, struck through with the change that dropped them, then what was done beyond the
 *  brief. In a mark and in words, never by color alone. */
export function BriefResultExtras({ dropped, alsoDone }: { dropped: BriefCriterion[]; alsoDone: string[] }) {
  if (!dropped.length && !alsoDone.length) return null;
  return (
    <div data-testid="brief-result" className="flex min-w-0 flex-col text-meta leading-5">
      {dropped.length > 0 && (
        <ul className="flex flex-col">
          {dropped.map((c, i) => (
            <li key={i} data-criterion-state="dropped" className="flex items-start gap-2.5 py-1.5">
              <span aria-hidden className="flex h-5 w-4 shrink-0 items-center justify-center"><StateGlyph state="undone" size={15} /></span>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5 select-text [overflow-wrap:anywhere]">
                <span className="text-ink-3 line-through">{c.criterion}</span>
                <span className="text-label text-ink-3">
                  {c.change ? t("assistant-taskbrief.state_detail", { state: t("assistant-taskbrief.state_dropped"), detail: c.change }) : t("assistant-taskbrief.state_dropped")}
                </span>
              </span>
            </li>
          ))}
        </ul>
      )}
      {alsoDone.length > 0 && (
        <div data-testid="brief-also-done" className="flex min-w-0 flex-col gap-0.5 py-1.5 pl-[26px] text-ink select-text [overflow-wrap:anywhere]">
          <Lines items={alsoDone} />
          <span className="text-label text-ink-3">{t("assistant-taskbrief.also_done")}</span>
        </div>
      )}
    </div>
  );
}
