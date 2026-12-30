// A task's card in a shared chat: a few words and how far it is, as everybody there reads it. For the owner of the task it also
// opens it; what is in it only they see.
import { t } from "../../i18n";
import { stateName } from "../../lib/state-labels";
import { cx } from "../../ui/atoms";
import { Mark, type MarkState } from "../../ui/WorkMark";

/** A card's mark and word. A state a newer version writes has its mark and no word. */
export function cardLook(state: string): [MarkState, string] {
  switch (state) {
    case "working": return ["live", stateName("working")];
    case "waiting": return ["waits", stateName("waiting")];
    case "done": return ["done", stateName("done")];
    case "blocked": return ["failed", t("rooms.card_blocked")];
    default: return ["unknown", ""];
  }
}

export function RoomCard({ title, state, onOpen, className }: { title: string; state: string; onOpen?: () => void; className?: string }) {
  const [mark, word] = cardLook(state);
  const inside = <>
    <Mark state={mark} inline />
    <span className="line-clamp-2 min-w-0 flex-1 leading-snug font-medium text-ink [overflow-wrap:anywhere]">{title}</span>
    {word && <span className={cx("shrink-0 text-label", state === "blocked" ? "text-red" : "text-ink-3")}>{word}</span>}
  </>;
  const sheet = cx("flex max-w-full min-w-0 items-center gap-2 rounded-card bg-surface px-3 py-2 text-left text-meta shadow-hairline sm:rounded-[14px] sm:pr-3.5", className);
  return onOpen
    ? <button type="button" data-task-card={state} title={t("rooms.open_task")} onClick={onOpen} className={cx(sheet, "touch-hit transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-hover")}>{inside}</button>
    : <span data-task-card={state} className={sheet}>{inside}</span>;
}
