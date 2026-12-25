import { formatDate, t } from "../../i18n";
import { duration } from "../../lib/format";
import { safeHref } from "../../lib/peer-a2a";
import { stateName } from "../../lib/state-labels";
import type { TodoPlace } from "../../lib/todo-place";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Tag } from "../assistant/parts";

/** What a wait outside says, the same in the row and on the page: its tag (the producer's label, else the state's own
 *  word), what ends it, who holds it, how long it has lasted and its link. The words are drawn
 *  as the producer wrote them; nothing here picks a word or an icon by them. */
function gateParts(place: TodoPlace) {
  const gate = place.gate ?? {};
  const label = gate.label?.trim() || stateName("waiting");
  const summary = gate.summary?.trim() ?? "";
  return { label, summary, actor: gate.actor?.trim() ?? "", href: safeHref(gate.link), until: gate.until, watched: gate.watched };
}

/** The gate on the to-do's page: its words in full, when it is looked at next, whether a watch probes it, its link. */
export function GateCard({ place }: { place: TodoPlace }) {
  const { label, summary, actor, href, until, watched } = gateParts(place);
  const next = until ? formatDate(until, { dateStyle: "medium", timeStyle: "short" }) : "";
  return (
    <div data-testid="todo-gate-card" data-nudge={place.nudge || undefined}
      className={cx("mt-4 rounded-card border p-3", place.nudge ? "border-attention/40 bg-field" : "border-line bg-surface")}>
      <div className="flex min-w-0 items-center gap-2 text-[12.5px]">
        <Icon name="clock" size={14} className={cx("shrink-0", place.nudge ? "text-attention" : "text-status-waiting")} />
        <span className="font-semibold text-ink">{t("todos.gate_heading")}</span>
        <Tag>{label}</Tag>
        {place.nudge && <span className="ml-auto font-medium text-attention">{t("todos.gate_nudge")}</span>}
      </div>
      {summary && <p className="mt-2 text-[13px] text-ink [overflow-wrap:anywhere]" data-testid="todo-gate-summary">{summary}</p>}
      <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[12px] text-ink-3">
        {actor && <span>{t("todos.gate_actor", { actor })}</span>}
        {place.since > 0 && <span>{t("todos.gate_since", { duration: duration(Date.now() - place.since) })}</span>}
        {next && <span>{t("todos.gate_next", { time: next })}</span>}
        {watched && <span>{t("todos.gate_watched")}</span>}
      </div>
      {href && <a href={href} target="_blank" rel="noreferrer" className="mt-2.5 inline-block text-[12.5px] font-medium text-accent-ink hover:underline" data-testid="todo-gate-link">{t("todos.gate_open")}</a>}
    </div>
  );
}
