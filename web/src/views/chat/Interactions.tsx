import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { t } from "../../i18n";
import { cardState, requestRoute } from "../../lib/card-focus";
import { useNeedsYou } from "../../lib/needs-you";
import { useAgentTitle } from "../../lib/agent-title";
import { href, onLinkClick } from "../../lib/router";
import type { AnsweredCard as Answered } from "../../lib/store";
import type { Interaction } from "../../lib/types";
import { Button, Collapse, cx, EASE } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { StatusMark } from "../../ui/StatusMark";
import { AnsweredSummary } from "./AnsweredInteractions";
import { GrowingBox } from "./GrowingBox";
import { InteractionCard } from "./InteractionCardSlot";
import { nextRun, runPosition } from "./card-stack";
import { useChatTapGuardView } from "./card-tap-guard";
import { cardFold, nextWaiting, showsAnswered } from "./dock";
import { CutReport, DockedCard, QueueSlot, StackCount } from "./interaction-card-context";
import { interactionCardLine, interactionCardSummary } from "./interaction-card-model";

export { InteractionCard } from "./InteractionCardSlot";
export { resolve } from "./interaction-actions";
export { permissionFrom } from "./interaction-attribution";

/** The dock keeps the card mounted while minimized so its answer draft and current question survive. `compact`: the dock
 *  is a phone's (or a phone-width panel's), whose cards box is the one that scrolls (DockFit `flow`). */
function DockedInteraction({ ix, compact }: { ix: Interaction; compact: boolean }) {
  const [minimized, setMinimized] = useState(false);
  const body = useId();
  const detail = interactionCardSummary(ix);
  const heading = ix.questions?.[0]?.header?.trim();
  const summary = heading && heading !== detail ? [heading, detail].filter(Boolean).join(" · ") : detail;
  return (
    <div data-docked-interaction className="relative min-w-0 shrink-0">
      <button
        type="button"
        data-card-minimize
        aria-controls={body}
        aria-expanded={!minimized}
        aria-label={minimized ? t("chat-interactions.expand_card") : t("chat-interactions.collapse_card")}
        onClick={() => setMinimized((value) => !value)}
        className={cx(
          "touch-hit flex items-center rounded-card text-ink-2 transition-colors hover:bg-hover hover:text-ink",
          minimized ? "h-8 pointer-coarse:min-h-11 w-full gap-2 bg-surface px-3 text-left shadow-card"
            : "absolute end-2 top-1 z-10 size-11 justify-center",
        )}
      >
        {minimized && <>
          <StatusMark state="needs_you" size="sm" label={false} />
          <span className="min-w-0 flex-1 truncate text-meta" title={summary}>{summary}</span>
          <span aria-hidden className="shrink-0 text-label">{t("chat-interactions.expand")}</span>
        </>}
        <Chevron open={minimized} from="down" size={14} />
      </button>
      <Collapse open={!minimized} unclipped>
        <div id={body} inert={minimized || undefined} data-docked-interaction-body className="p-ring">
          <DockedCard.Provider value={compact ? "flow" : "capped"}><InteractionCard ix={ix} /></DockedCard.Provider>
        </div>
      </Collapse>
    </div>
  );
}

/**
 * The cards waiting on you, and the ones just answered, above the composer, as one slot: the first waiting card in full
 * with where it stands in the run ("2 / 6", which opens them all), the next taking its place once it is answered, so its
 * answers are where the last one's were; what was just answered is one line over it (AnsweredSummary). On a narrow
 * screen (#1996) they sit in a box that scrolls on its own; while the keyboard is up, one line for all of them (tapping
 * it puts the keyboard away), and on a phone on its side one line until tapped.
 */
export function PendingCards({ interactions, answered, offerNext, narrow, short = false, keyboard, onDismissKeyboard }: {
  interactions: Interaction[];
  answered: Answered[];
  /** This chat: offer what other chats wait on you with (#4091), one line under "Answered" once it has no card left. */
  offerNext?: { mid: string; sid: string };
  narrow: boolean;
  /** A phone on its side: all of them in one line until tapped. */
  short?: boolean;
  keyboard: boolean;
  onDismissKeyboard: () => void;
}) {
  const [open, setOpen] = useState(false);
  const count = interactions.length;
  // stamp the chat the dock belongs to before any card paints, so a card that arrives after opening is judged against
  // the open-grace rather than mistaken for the opening itself
  useChatTapGuardView();
  useEffect(() => {
    if (!count) setOpen(false);
  }, [count]);
  // the cards cut off below the box (each Card says): while any is, a stack of two or more says how many it holds
  const [cutCards, setCutCards] = useState<ReadonlySet<string>>(() => new Set());
  const report = useCallback((key: string, cut: boolean) => setCutCards((had) => {
    if (had.has(key) === cut) return had;
    const next = new Set(had);
    if (cut) next.add(key);
    else next.delete(key);
    return next;
  }), []);
  const ids = interactions.map((ix) => ix.id).join("\n");
  const run = useRun(ids);
  const slot = useSlotFocus(interactions[0]?.id);
  const { full, summary } = cardFold(count, { narrow, keyboard, open, short });
  const shown = showsAnswered({ narrow, keyboard, open, short });
  const done = shown && answered.length ? [<AnsweredSummary key="answered" answered={answered} />] : [];
  // the cut-off count only while all the cards are opened: a stack folded to its first says where it stands instead (the
  // position chip). Each card has its own keyed provider, so a card moving up to first as the one above it goes keeps
  // its node, its typed answer and its focus.
  const stack = count > 1 && cutCards.size > 0 && full > 1 ? count : 0;
  // opened, the same chip folds them back: no line of its own under the cards, which would take a line of the dock's room
  // (a tall card's title then went out of view above the box) and put the control away from where it was opened
  const queue = count > 1 && (full === 1 || (open && !short && full > 1))
    ? { ...runPosition(run, count), open: full > 1, onToggle: () => setOpen(full === 1) }
    : null;
  const cards = (narrow ? interactions : interactions.slice(0, full)).map((ix, i) => (
    <div key={ix.id} hidden={i >= full} className={narrow && i > 0 ? "mt-2" : undefined}>
      <CutReport.Provider value={report}>
        <StackCount.Provider value={i === 0 ? stack : 0}>
          <QueueSlot.Provider value={i === 0 ? queue : null}><DockedInteraction ix={ix} compact={narrow} /></QueueSlot.Provider>
        </StackCount.Provider>
      </CutReport.Provider>
    </div>
  ));
  // only right after answering here (the "Answered" receipt shows), never while this chat still has a card: no jump, no nag
  const onward = !count && shown && answered.length > 0 && offerNext ? <NextWaitingRow {...offerNext} /> : null;
  // a phone on its side, opened from its one line: one quiet button puts them back into it
  const fold = open && short && !keyboard ? (
    <Button tone="quiet" onClick={() => setOpen(false)} className="touch-hit -mt-1 self-center">
      {t("chat-interactions.collapse")}
    </Button>
  ) : null;
  // whatever comes, goes or takes another's place in the slot gives it another height
  const shape = count || answered.length ? [ids, answered.map(({ ix }) => ix.id).join(), full, summary?.kind].join("|") : "";
  return (
    <GrowingBox shape={shape} className={narrow ? "min-h-0 shrink" : "shrink-0"}>
      <div data-chat-cards={narrow || undefined} data-scroll-box={narrow || undefined}
        className={narrow ? cx("-m-ring flex min-h-0 shrink flex-col gap-2 overflow-y-auto overscroll-contain p-ring scroll-p-ring", !done.length && !full && "hidden") : "contents"}>
        {done.length > 0 && <div className={narrow ? "flex flex-col gap-2" : "contents"}>{done}</div>}
        <div {...slot} data-pending-card-stack className={narrow ? "flex flex-col empty:hidden" : "contents"}>{cards}</div>
      </div>
      {/* the line for what is folded stays in view under the box (in it, a tall first card would scroll it away) */}
      {summary && (
        <FoldRow
          label={t("chat-interactions.pending", { count: summary.count })}
          detail={interactions.map(interactionCardLine).join(" · ")}
          onClick={summary.kind === "typing" ? onDismissKeyboard : () => setOpen(true)}
        />
      )}
      {onward}
      {fold}
    </GrowingBox>
  );
}

/** The cards seen waiting since the stack was last empty (card-stack.ts nextRun), from the waiting ids joined by "\n". */
function useRun(ids: string) {
  const [seen, setSeen] = useState<readonly string[]>(() => (ids ? ids.split("\n") : []));
  const next = nextRun(seen, ids ? ids.split("\n") : []);
  // adjusted while rendering (React's "storing information from previous renders"): the count is right on the frame
  // the card comes or goes, with no second render after it
  if (next !== seen) setSeen(next);
  return next;
}

/**
 * Answering with the keyboard goes on with the keyboard: when the slot's card is answered while the keyboard was on it
 * (its Enter, a digit, a focused button's Enter), the next card in the slot gets the focus, so Enter answers it in turn.
 * A pointer answer leaves the focus where the browser puts it: a card that took it would show the keyboard's hints.
 */
function useSlotFocus(first: string | undefined) {
  const ref = useRef<HTMLDivElement>(null);
  const keyed = useRef(false);
  const prev = useRef(first);
  useLayoutEffect(() => {
    if (prev.current === first) return;
    prev.current = first;
    const el = ref.current;
    const active = document.activeElement;
    if (!first || !el || !keyed.current || (active && active !== document.body)) return;
    el.querySelector<HTMLElement>("[data-card-keys]")?.focus({ preventScroll: true });
  }, [first]);
  return {
    ref,
    onKeyDown: () => {
      keyed.current = true;
    },
    onPointerDown: () => {
      keyed.current = false;
    },
    onBlur: (e: React.FocusEvent<HTMLDivElement>) => {
      // focus that goes somewhere else ends it; focus lost with the answered card (to nothing) does not
      if (e.relatedTarget && !ref.current?.contains(e.relatedTarget)) keyed.current = false;
    },
  };
}

/** One line in place of folded cards: how many, what they are, ›. */
function FoldRow({ label, detail, onClick }: { label: string; detail: string; onClick: () => void }) {
  return (
    <button
      type="button"
      data-chat-cards-fold
      // the composer keeps its focus until the click (Android): the row must not move out from under the finger first
      onMouseDown={(e) => e.preventDefault()}
      onClick={onClick}
      className="flex min-h-8.5 shrink-0 items-center gap-2 rounded-card bg-surface px-3 py-1.5 text-left shadow-card transition-colors hover:bg-hover [@media(pointer:coarse)]:min-h-11"
      style={{ animation: `fade-up 250ms ${EASE} both` }}
    >
      <span className="size-1.5 shrink-0 rounded-full bg-amber" />
      <span className="shrink-0 text-meta font-medium whitespace-nowrap text-ink">{label}</span>
      <span className="min-w-0 flex-1 truncate text-label text-ink-3">{detail}</span>
      <Icon name="chevronRight" size={13} className="shrink-0 text-ink-3" />
    </button>
  );
}

/** "N more need you · Next: <agent> · <what it asks> ›", opening that chat with that card first (lib/card-focus.ts).
 *  Mounted only right after an answer here: the cards of other chats coming and going redraw this, not the chat. */
function NextWaitingRow({ mid, sid }: { mid: string; sid: string }) {
  const { actions } = useNeedsYou();
  const next = useMemo(() => nextWaiting(actions.flatMap((action) => action.kind === "interaction" ? [action.interaction] : []), mid, sid), [actions, mid, sid]);
  const agent = useAgentTitle(next?.ix.machine_id, next?.ix.session_id ?? "");
  if (!next) return null;
  const { ix, count } = next;
  // worded as the folded cards' line (cardLine)
  const title = agent || ix.session_title?.trim() || ix.cwd || t("home.session");
  const ask = interactionCardSummary(ix);
  const to = requestRoute(ix);
  return (
    <a
      href={href(to)}
      data-chat-next-waiting
      onClick={(e) => onLinkClick(e, to, cardState(ix.id))}
      className="flex min-h-8.5 shrink-0 items-center gap-2 rounded-card bg-surface px-3 py-1.5 shadow-card transition-colors hover:bg-hover [@media(pointer:coarse)]:min-h-11"
      style={{ animation: `fade-up 250ms ${EASE} both` }}
    >
      <span className="size-1.5 shrink-0 rounded-full bg-amber" />
      <span className="shrink-0 text-meta font-medium whitespace-nowrap text-ink">{t("chat-interactions.next_waiting", { count })}</span>
      <span className="min-w-0 flex-1 truncate text-label text-ink-3">{t("chat-interactions.next_waiting_detail", { title, ask })}</span>
      <Icon name="chevronRight" size={13} className="shrink-0 text-ink-3" />
    </a>
  );
}
