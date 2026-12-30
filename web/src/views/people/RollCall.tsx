// The roll call of a question an assistant asked: a row for each side asked, with what it answered and how that was said, or
// what its assistant is at. It is open while the question waits; once over it folds by itself to one line that says how it
// went, by name where somebody said no or nothing, and opens on a press.
import { useState } from "react";
import { formatList, t } from "../../i18n";
import { clock } from "../../lib/format";
import { isGroup, personOf } from "../../lib/rooms";
import { questionOf, type TalkLine } from "../../lib/room-talk";
import type { RoomPerson, RoomRow } from "../../lib/types";
import { cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { RoomAnswer } from "./RoomAnswer";
import { RoomAvatar, RoomFace } from "./parts";

export function RollCall({ room, line }: { room: RoomRow; line: TalkLine }) {
  const question = questionOf(line)!;
  const state = line.ask ?? { answers: [], missing: question.people, over: false, agreed: false };
  /** The reader's own press; until then it is open while the question is. */
  const [chosen, setChosen] = useState<boolean>();
  const open = chosen ?? !state.over;
  // an ended room takes no more answers, over or not
  const settled = state.over || room.state === "closed";
  const asker = personOf(room, line.side);
  const answers = new Map(state.answers.map((one) => [one.side, one]));
  // somebody who left before it was over is asked no more
  const asked = question.people.filter((side) => answers.has(side) || state.missing.includes(side)).flatMap((side) => personOf(room, side) ?? []);
  const named = (people: RoomPerson[]) => formatList(people.map((one) => one.side === room.me ? t("rooms.you_object") : one.name));
  const everyone = isGroup(room) && room.people.every((one) => one.left || question.people.includes(one.side));
  const name = asker?.assistant ?? "";
  const no = asked.filter((one) => answers.get(one.side)?.yes === false), silent = asked.filter((one) => !answers.has(one.side));
  const yes = answers.size - no.length;
  const [icon, tone, verdict]: [IconName, string, string] = no.length
    ? ["x", "text-red", [t("rooms.said_no", { people: named(no) }), ...(silent.length ? [t("rooms.no_answer_from", { people: named(silent) })] : [])].join(" · ")]
    : silent.length ? ["clock", "text-attention", t("rooms.no_answer_from", { people: named(silent) })]
      : ["check", "text-green", asked.length === 1 ? t("rooms.said_yes", { people: named(asked) }) : t("rooms.all_yes", { count: yes, all: asked.length })];

  const pending = !settled && room.prompts?.some((p) => p.line === line.id);
  if (pending && asked.length === 1) return (
    <div data-ask={line.id} className="flex flex-wrap items-center gap-2 rounded-control bg-surface px-3 py-1.5 text-meta text-ink">
      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{name} · {question.question} {question.if_yes}</span>
      <RoomAnswer room={room.id} line={line.id} />
    </div>
  );
  if (!open) return (
    <button type="button" data-ask={line.id} data-ask-over={state.over || undefined} aria-expanded={false} onClick={() => setChosen(true)}
      className="group touch-hit -mx-1.5 flex w-[calc(100%+12px)] min-w-0 items-center gap-2 rounded-control px-1.5 py-1 text-left text-meta text-tool-ink focus-ring-inset sm:text-[length:var(--chat-secondary)]">
      {asker && <span aria-hidden className="flex shrink-0"><RoomFace room={room.id} person={asker} size={16} /></span>}
      <span className="min-w-0 truncate transition-colors group-hover:text-ink">{everyone ? t("rooms.asked_everyone", { name, question: question.question }) : t("rooms.asked", { name, people: named(asked), question: question.question })}</span>
      {state.over
        ? <span className={cx("flex max-w-[50%] shrink-0 items-center gap-1 text-label", tone)}><Icon name={icon} size={11} className="shrink-0" /><span className="truncate">{verdict}</span></span>
        : <span className="shrink-0 text-label text-ink-3 tabular-nums">{t("rooms.answered", { count: answers.size, all: asked.length })}</span>}
      <Chevron open={false} from="down" size={12} />
    </button>
  );

  // narrow: the question takes the whole width under who asks and how far it is
  const head = (
    <span className="grid min-w-0 flex-1 grid-cols-[16px_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 sm:grid-cols-[24px_minmax(0,1fr)_auto] sm:items-start sm:gap-x-2.5 sm:gap-y-0.5">
      <span aria-hidden className="flex sm:hidden">{asker && <RoomFace room={room.id} person={asker} size={16} />}</span>
      <span aria-hidden className="row-span-2 mt-0.5 hidden sm:flex">{asker && <RoomFace room={room.id} person={asker} size={24} />}</span>
      <span className="min-w-0 truncate text-label text-ink-3">{everyone ? t("rooms.asks_everyone", { name }) : t("rooms.asks", { name, people: named(asked) })} · {clock(line.at)}</span>
      <span className={cx("flex max-w-[12rem] items-center gap-1 text-label @lg:row-span-2", state.over ? tone : "text-ink-3")}>
        {state.over ? <><Icon name={icon} size={11} className="shrink-0" /><span className="truncate">{verdict}</span></>
          : <span className="tabular-nums">{t("rooms.answered", { count: answers.size, all: asked.length })}</span>}
      </span>
      <span className="col-span-3 col-start-1 text-card-title leading-snug font-medium text-ink [overflow-wrap:anywhere] sm:col-span-2 sm:col-start-2 sm:text-meta @lg:col-span-1">{question.question} {question.if_yes}</span>
    </span>
  );
  return (
    <section data-ask={line.id} data-ask-over={state.over || undefined} aria-label={t("rooms.question_of", { name, question: question.question })}
      className="@container flex min-w-0 flex-col overflow-hidden rounded-card bg-surface shadow-hairline sm:rounded-[14px]">
      {state.over
        ? <button type="button" aria-expanded onClick={() => setChosen(false)} className="flex min-w-0 items-start gap-2.5 px-3 py-2 text-left focus-ring-inset sm:px-3.5 sm:py-2.5">{head}<Chevron open from="down" size={12} /></button>
        : <div className="flex min-w-0 items-start gap-2.5 px-3 py-2 sm:px-3.5 sm:py-2.5">{head}</div>}
      <ul>
        {asked.map((person) => <Row key={person.side} line={pending ? line.id : undefined} room={room} person={person} answer={answers.get(person.side)} over={settled} />)}
      </ul>
    </section>
  );
}

function Row({ line, room, person, answer, over }: { line?: string; room: RoomRow; person: RoomPerson; answer?: { yes: boolean; note?: string; person?: boolean }; over: boolean }) {
  const mine = person.side === room.me;
  const doing = over ? undefined : room.now?.find((one) => one.side === person.side)?.doing;
  const words = answer
    ? answer.note ? t(answer.yes ? "rooms.yes_note" : "rooms.no_note", { note: answer.note }) : t(answer.yes ? "rooms.yes" : "rooms.no")
    : doing === "asking" ? t("rooms.is_asking", { assistant: person.assistant, person: mine ? t("rooms.you_object") : person.name })
      : doing === "thinking" ? t("rooms.now_thinking", { name: person.assistant })
        : doing === "checking" ? t("rooms.now_checking", { name: person.assistant })
          : doing === "writing" ? t("rooms.now_writing", { name: person.assistant })
            : t(over ? "rooms.no_answer" : "rooms.no_answer_yet");
  return (
    // narrow: who and how it was said on one line, what was said under it; wide: all in a row
    <li data-answer={answer ? answer.yes ? "yes" : "no" : "none"} className="grid min-w-0 grid-cols-[13px_20px_minmax(0,1fr)_auto] items-center gap-x-2.5 border-t border-line px-3 py-2 text-meta sm:px-3.5 sm:py-1.5 @lg:grid-cols-[13px_20px_7rem_minmax(0,1fr)_auto]">
      <Icon name={answer ? answer.yes ? "check" : "x" : "clock"} size={13} className={answer ? answer.yes ? "text-green" : "text-red" : "text-ink-3"} />
      <span aria-hidden className="flex"><RoomAvatar room={room.id} person={person} size={20} /></span>
      <span className="truncate font-medium text-ink">{mine ? t("rooms.you_name", { name: person.name }) : person.name}</span>
      <span className={cx("col-span-3 col-start-2 row-start-2 min-w-0 [overflow-wrap:anywhere] sm:col-span-2 sm:col-start-3 @lg:col-span-1 @lg:col-start-4 @lg:row-start-1", answer ? "text-ink" : "text-ink-3")}>{line && mine ? <RoomAnswer room={room.id} line={line} /> : words}</span>
      {answer && !answer.person && <span className="col-start-4 row-start-1 max-w-[9rem] truncate text-label text-ink-3 @lg:col-start-5">{t("rooms.via", { assistant: person.assistant })}</span>}
    </li>
  );
}
