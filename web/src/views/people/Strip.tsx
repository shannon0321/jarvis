// What was agreed last in a group, over the chat: the words, how far it is done, and under them the cards still open with
// their state, face, title and assistant, in two columns (one on a phone). It folds to one line, as a phone starts it.
import { t } from "../../i18n";
import { personOf } from "../../lib/rooms";
import { useFolded } from "../../lib/use-folded";
import type { RoomRow, RoomTop } from "../../lib/types";
import { PHONE, useMedia } from "../../lib/viewport";
import { Collapse, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { Mark } from "../../ui/WorkMark";
import { RoomFace } from "./parts";
import { cardLook } from "./RoomCard";

export function Strip({ room, top, narrow }: { room: RoomRow; top: RoomTop; narrow?: boolean }) {
  const phone = useMedia(PHONE);
  const [folded, toggle] = useFolded(`room-top:${room.id}`, Boolean(narrow) || phone);
  return (
    <section data-strip={top.ask} aria-label={t("rooms.agreed")} className="shrink-0 border-b border-line bg-canvas">
      <div className={cx("min-w-0", narrow ? "px-3.5" : "chat-column")}>
        <button type="button" aria-expanded={!folded} onClick={toggle} className="touch-hit -mx-1.5 flex min-h-9 w-[calc(100%+12px)] min-w-0 items-center gap-2 rounded-control px-1.5 py-1.5 text-left text-meta focus-ring-inset">
          <Icon name="check" size={13} className="shrink-0 text-green" />
          <span className="shrink-0 text-ink-2">{t("rooms.agreed")}</span>
          <span className={cx("min-w-0 flex-1 font-medium text-ink", folded ? "truncate" : "[overflow-wrap:anywhere]")}>{top.text}</span>
          <span className="shrink-0 text-label text-ink-3 tabular-nums">{t("rooms.done_of", { count: top.done, all: top.all })}</span>
          <Chevron open={!folded} from="down" size={12} />
        </button>
        <Collapse open={!folded} lazy>
          <ul className={cx("grid max-h-[30vh] grid-cols-1 gap-x-6 overflow-y-auto overscroll-contain pb-2", !narrow && "sm:grid-cols-2")}>
            {top.cards.map((card) => {
              const person = personOf(room, card.side), [mark, word] = cardLook(card.state);
              return (
                <li key={`${card.side}:${card.card}`} data-strip-card={card.state} className="flex h-7 min-w-0 items-center gap-2 text-label">
                  <Mark state={mark} inline />
                  {person && <span aria-hidden className="flex shrink-0"><RoomFace room={room.id} person={person} size={16} /></span>}
                  <span title={card.title} className="min-w-0 flex-1 truncate text-ink">{card.title}</span>
                  <span title={person?.assistant} className="max-w-[35%] shrink-0 truncate text-ink-3">{person?.assistant}</span>
                  {word && <span className="sr-only">{word}</span>}
                </li>
              );
            })}
          </ul>
        </Collapse>
      </div>
    </section>
  );
}
