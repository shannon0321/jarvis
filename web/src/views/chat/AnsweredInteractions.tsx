import { useEffect, useId, useState } from "react";
import { t } from "../../i18n";
import { answerLines } from "../../lib/answered";
import { clock } from "../../lib/format";
import { interactionAsk } from "../../lib/interaction-ask";
import { plainMarkdown } from "../../lib/plain-markdown";
import { dropAnswered, type AnsweredCard as Answered } from "../../lib/store";
import type { Interaction } from "../../lib/types";
import { EASE } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { StreamSettledBar } from "../../ui/CardFrame";
import { answeredShown, answeredTally, keptAnswers, latestAnswer, tallyDetail, answeredHideAt } from "./card-stack";
import { ANSWERED_LIST_MAX } from "./dock";

/** What an answered card was about, in one line of plain text: what it asked (interactionAsk). */
function receiptAbout(ix: Interaction): string {
  return plainMarkdown(interactionAsk(ix)).replace(/\s+/g, " ").trim();
}

/** A card this page answered: collapses in place to the shared single-line gray StreamSettledBar. */
export function AnsweredCard({ card }: { card: Answered }) {
  const handedBack = card.resolution.dismiss === true;
  const lines = handedBack ? [] : answerLines(card.ix, card.resolution);
  const about = handedBack || (lines.length === 1 && !lines[0].label) ? receiptAbout(card.ix) : "";
  const summary = lines.map((l) => (l.label ? `${l.label}: ${l.answer}` : l.answer).replace(/\s+/g, " ").trim()).filter(Boolean).join(" · ");
  const text = [summary, about].filter(Boolean).join(" · ");
  return (
    <StreamSettledBar
      data={{ "data-answered": card.ix.id }}
      label={handedBack ? t("chat-interactions.handed_back") : t("chat-interactions.answered")}
      summary={text || undefined}
      time={card.at}
      className="shrink-0 overflow-hidden"
      action={
        <button
          type="button"
          aria-label={t("chat-interactions.collapse")}
          title={t("chat-interactions.collapse")}
          onClick={() => dropAnswered(card.ix.id)}
          className="touch-hit flex size-6 shrink-0 items-center justify-center rounded-chip text-ink-3 focus-ring-inset transition-colors hover:bg-hover hover:text-ink"
        >
          <Icon name="x" size={13} />
        </button>
      }
    />
  );
}

/** An answered card in one line: the answer, and what it answered (the question, the command allowed). */
function answeredLine(card: Answered): { answer: string; about: string } {
  if (card.resolution.dismiss === true) return { answer: t("chat-interactions.handed_back"), about: receiptAbout(card.ix) };
  const lines = answerLines(card.ix, card.resolution);
  const answer = lines.map((l) => l.answer.replace(/\s+/g, " ").trim()).join(" · ");
  const labels = lines.map((l) => l.label).filter(Boolean).join(" · ");
  return { answer, about: labels || receiptAbout(card.ix) };
}

/**
 * What this page just answered, as one compact gray StreamSettledBar over the slot: expands to list every answer
 * while keeping each data-answered element available for screen readers.
 */
export function AnsweredSummary({ answered }: { answered: Answered[] }) {
  const [open, setOpen] = useState(false);
  const [hover, setHover] = useState(false);
  const [focus, setFocus] = useState(false);
  const [kept, setKept] = useState<Answered[]>([]);
  const [released, setReleased] = useState(0);
  const [now, setNow] = useState(() => Date.now());
  const listId = useId();
  const held = open || hover || focus;
  const latest = latestAnswer(answered);
  const hideAt = answeredHideAt(latest, released);
  const visible = answeredShown({ now, latest, released, held });
  useEffect(() => {
    if (held || !visible) return;
    const id = setTimeout(() => setNow(Date.now()), Math.max(0, hideAt - Date.now()));
    return () => clearTimeout(id);
  }, [held, visible, hideAt]);
  const release = () => {
    const at = Date.now();
    setReleased(at);
    setNow(at);
  };
  const items = open ? keptAnswers(kept, answered) : answered;
  if (!visible || !items.length) return null;
  const tally = answeredTally(items);
  const one = items.length === 1 ? answeredLine(items[0]) : null;
  const label = one
    ? items[0].resolution.dismiss === true ? t("chat-interactions.handed_back") : t("chat-interactions.answered")
    : t("chat-interactions.answered_count", { count: items.length });
  const detail = one
    ? items[0].resolution.dismiss === true ? one.about : [one.answer, one.about].filter(Boolean).join(" · ")
    : tallyDetail(tally) || answeredLine(items[items.length - 1]).about;
  const stamp = latest ? clock(latest) : "";
  const toggle = () => {
    if (open) {
      setOpen(false);
      setKept([]);
      release();
    } else {
      setKept(answered);
      setOpen(true);
    }
  };
  return (
    <div
      data-answered-summary
      data-settled-bar="settled"
      className="shrink-0 overflow-hidden rounded-card bg-inset shadow-hairline"
      style={{ animation: `fade-up 250ms ${EASE} both` }}
      onPointerEnter={(e) => e.pointerType === "mouse" && setHover(true)}
      onPointerLeave={(e) => {
        if (e.pointerType !== "mouse") return;
        setHover(false);
        release();
      }}
      onFocus={(e) => e.target.matches(":focus-visible") && setFocus(true)}
      onBlur={(e) => {
        if (e.currentTarget.contains(e.relatedTarget)) return;
        setFocus(false);
        release();
      }}
    >
      <button
        type="button"
        aria-expanded={open}
        aria-controls={listId}
        onClick={toggle}
        className="flex min-h-8.5 w-full items-center gap-2 px-3 py-1.5 text-left focus-ring-inset transition-colors hover:bg-hover [@media(pointer:coarse)]:min-h-11"
      >
        <Icon name="check" size={12} className="shrink-0 text-ink-2" />
        <span aria-live="polite" className="shrink-0 text-label font-medium whitespace-nowrap text-ink-2">{label}</span>
        <span className="min-w-0 flex-1 truncate text-label font-medium text-ink" title={detail}>{detail}</span>
        {stamp && <span data-settled-time={stamp} className="shrink-0 text-submeta text-ink-3 tabular-nums">· {stamp}</span>}
        <Chevron open={open} from="down" size={13} className="text-ink-3" />
      </button>
      <ul
        id={listId}
        className={open ? "flex max-h-(--answered-max) flex-col overflow-y-auto overscroll-contain border-t border-line bg-surface px-3 py-1" : "sr-only"}
        style={{ "--answered-max": ANSWERED_LIST_MAX } as React.CSSProperties}
      >
        {items.map((card) => {
          const { answer, about } = answeredLine(card);
          return (
            <li key={card.ix.id} data-answered={card.ix.id} className="flex min-h-8 min-w-0 items-center gap-2 py-0.5 text-meta">
              <span className="max-w-[45%] shrink-0 truncate font-medium text-ink" title={answer}>{answer}</span>
              {about && <span data-answered-about className="min-w-0 flex-1 truncate text-label text-ink-3" title={about}>{about}</span>}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
