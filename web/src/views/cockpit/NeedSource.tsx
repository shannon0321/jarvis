import { t } from "../../i18n";
import type { MissionNeed } from "../../lib/mission";
import { cx } from "../../ui/atoms";
import { openNeedSubject } from "./rail-rows";

/** Who asks, a subtask's with its goal's name. */
export const askerOf = ({ parent, from }: MissionNeed) => from && parent ? t("cockpit.subtask_path", { parent: parent.title, title: from }) : from;

/** What a question is about: the task, which it opens, else the Agent that asks. One that Main asks for itself names nobody, and a reminder is
 *  its own name. */
export function NeedSource({ need, className }: { need: MissionNeed; className?: string }) {
  const open = openNeedSubject(need);
  if (!open || !need.from) return null;
  const about = askerOf(need);
  return (
    <button type="button" data-need-source={need.todo?.id ?? ""} title={about} onClick={open}
      className={cx("touch-hit flex min-w-0 text-left text-label text-ink-3 decoration-line-strong underline-offset-3 transition-colors hover:text-ink hover:underline", className)}>
      <span className="min-w-0 truncate">{about}</span>
    </button>
  );
}
