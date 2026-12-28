// Who recorded a criterion's evidence and who accepted the to-do, on the to-do's page (todos/ReviewChecklist.tsx).
// Imported only by the lazy To-dos page.
import { formatList, t } from "../i18n";
import { clock } from "../lib/format";
import { exactTime } from "../lib/relative-time";
import { href, onLinkClick } from "../lib/router";
import { acceptedByLabel, checkKindLabel, recorderLabel, type Acceptor, type CriterionRow } from "../lib/todo-acceptance";
import { sideConversationRoute } from "../lib/todo-supervisor";
import { Icon } from "../ui/icons";

/** Under a criterion: the typed check declared for it (a small mark and its kind), who recorded its evidence, and when. */
export function CriterionWho({ row }: { row: CriterionRow }) {
  if (!row.check && !row.recorder && !row.at && !row.owners) return null;
  const by = row.recorder, to = by?.kind === "conversation" ? sideConversationRoute(by.conversation) : undefined;
  return (
    <span className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] text-ink-3">
      {row.owners && <span data-testid="review-criterion-owners" className="text-ink-2">{t("todos.criterion_owners", { roles: formatList(row.owners) })}</span>}
      {row.check && (
        <span data-testid="review-check-kind" data-check={row.check} title={t("todos.check_declared")} className="inline-flex items-center gap-1 rounded bg-hover px-1.5 py-0.5">
          <Icon name="review" size={12} />
          <span>{checkKindLabel(row.check)}</span>
        </span>
      )}
      {by && (to ? (
        <a data-testid="review-recorder" data-recorder={by.kind} href={href(to)} onClick={(e) => onLinkClick(e, to)}
          className="touch-hit text-link z-10 [overflow-wrap:anywhere]">{recorderLabel(by)}</a>
      ) : <span data-testid="review-recorder" data-recorder={by.kind}>{recorderLabel(by)}</span>)}
      {row.at && <time dateTime={row.at} title={exactTime(row.at)}>{clock(row.at)}</time>}
    </span>
  );
}

/** Who accepted the to-do, under its checklist. */
export function AcceptedByLine({ who }: { who: Acceptor }) {
  return <p data-testid="review-accepted-by" data-acceptor={who} className="mt-2 text-label text-ink-3">{acceptedByLabel(who)}</p>;
}
