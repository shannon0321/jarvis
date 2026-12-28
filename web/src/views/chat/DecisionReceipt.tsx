// What the owner decided, as a card on their side of the chat. One card for an answer on its way (views/cockpit/DecisionEchoes.tsx), for the
// record the hub keeps of it (views/assistant/Tasks.tsx) and for the message Main hears it by (Messages.tsx), so nothing changes on screen
// as one takes the place of another.
import { useLayoutEffect, type ReactNode } from "react";
import { formatDate, t } from "../../i18n";
import { BUSY_MOTION } from "../../lib/busy-motion";
import type { ResumedDecision } from "../../lib/continuity-wire";
import { DECISION_CUSTOM_ACTION } from "../../lib/decision-drafts";
import { replaceEchoes, type Echo } from "../../lib/decision-echo";
import { ownersAnswers } from "../../lib/decision-receipt";
import { useAssistantName } from "../../lib/assistant-identity";
import { openTask } from "../../lib/handoff";
import { useStore } from "../../lib/store";
import { Collapse, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { useClamped } from "../../ui/use-clamped";
import { useExpanded } from "./expanded";
import { useArrival } from "./receipt-arrival";
import "./DecisionReceipt.css";

/** Of more answers than this the card shows the first ones, and all of them when it is opened. */
const LINES = 5;

interface Props {
  decisions: readonly ResumedDecision[];
  /** This page sent them, and the hub has shown nothing of them yet. */
  echo?: Echo["state"];
  /** What is known of it where no question is: from before Main's message had them. */
  line?: string;
  /** Who asked is gone, and Main hears it. */
  passedOn?: boolean;
}

export function DecisionReceipt({ decisions, echo, line, passedOn }: Props) {
  const ids = decisions.map(({ id }) => id), count = decisions.length, many = count > 1, other = count > 0 && !ownersAnswers(decisions);
  const tasks = [...new Set(decisions.map(({ todo_id }) => todo_id))];
  const [open, setOpen] = useExpanded(`receipt:${ids.join()}`);
  const { card, early, arrives } = useArrival(ids);
  useLayoutEffect(() => { if (!echo) replaceEchoes(ids); }, []); // eslint-disable-line react-hooks/exhaustive-deps -- once, as it comes in
  const sending = echo === "sending" || early;
  useAssistantName(); // it stands in memoized lines, which a new name does not reach
  return (
    <section ref={card} data-decision-receipt={sending ? "sending" : "sent"} data-echo={echo ? ids.join(" ") : undefined} className={cx("dr max-w-full px-3.5 pt-2.5 pb-3 sm:max-w-[420px]", many ? "w-full" : "w-fit min-w-[min(100%,17rem)]", other ? "mx-auto" : "ml-auto")}>
      <header className="flex h-5 min-w-0 items-center gap-2 text-label text-ink-3">
        <span aria-hidden data-lead className={cx("dr-dot", sending && BUSY_MOTION)} data-other={other || undefined} />
        <h4 className="shrink-0 font-medium text-ink-2">{many
          ? <Swap last={!sending} first={t("decisions.receipt_count", { count })} then={t("decisions.receipt_sent", { count })} />
          : t(other ? "decisions.receipt_other" : "decisions.receipt")}</h4>
        {tasks.length === 1 && tasks[0] && <Source id={tasks[0]} />}
        {!other && <span role="status" className="ml-auto shrink-0 pl-2">
          <Swap end last={!sending} first={t("decisions.echo_sending")} then={<><Icon name="check" size={12} className="text-ink-2" /><span className={cx(many && "sr-only")}>{t("decisions.echo_sent")}</span></>} />
        </span>}
        {many && <button type="button" aria-expanded={open} aria-label={t(open ? "cockpit.show_less" : "decisions.show_all")} onClick={() => setOpen(!open)}
          className="touch-hit -mr-1 -ml-1 flex size-5 shrink-0 items-center justify-center rounded-chip text-ink-3 transition-colors hover:text-ink">
          <Chevron open={open} from="down" size={13} />
        </button>}
      </header>
      {!count ? <p className="mt-1.5 text-meta text-ink">{line}</p>
        : many ? <Several decisions={decisions} open={open} named={tasks.length > 1} onOpen={() => setOpen(true)} />
          : <Answer d={decisions[0]} open={open} onOpen={setOpen} own={!other} className="mt-1.5" />}
      {passedOn && <p data-passed-on className="mt-1.5 text-label text-ink-3">{t("decisions.receipt_passed_on")}</p>}
      {arrives && <span aria-hidden className="dr-rim"><span data-light /></span>}
    </section>
  );
}

/** Two words for one place, of which one is seen. */
function Swap({ last, first, then, end }: { last: boolean; first: ReactNode; then: ReactNode; end?: boolean }) {
  return <span className={cx("dr-swap", end && "justify-items-end")}><span aria-hidden={last}>{first}</span><span aria-hidden={!last} className="flex items-center gap-1">{then}</span></span>;
}

/** A line for each answer, and in their place, once opened, the whole of them. */
function Several({ decisions, open, named, onOpen }: { decisions: readonly ResumedDecision[]; open: boolean; named: boolean; onOpen: () => void }) {
  const more = decisions.length > LINES ? decisions.length - LINES + 1 : 0;
  return (
    <div className="mt-1 grid">
      <div inert={open} className={cx("self-start transition-opacity duration-(--dur-state) [grid-area:1/1]", open && "opacity-0")}>
        <ul data-decision-lines className="dr-lines text-meta">
          {decisions.slice(0, more ? LINES - 1 : LINES).map((d, i) => <li key={i}>
            <span title={d.question} className="min-w-0 truncate text-ink-3">{parted(d.question)[0] || t("decisions.receipt")}</span>
            <Icon name="arrowRight" size={11} className="text-ink-3" />
            <span title={d.answer} className="min-w-0 truncate font-medium text-ink">{parted(d.answer)[0]}</span>
          </li>)}
        </ul>
        {more > 0 && <button type="button" onClick={onOpen} className="touch-hit mt-0.5 text-label text-ink-3 hover:text-ink">{t("decisions.more", { count: more })}</button>}
      </div>
      <div className="self-start [grid-area:1/1]">
        <Collapse open={open} lazy>
          <ul className="divide-y divide-line">
            {decisions.map((d, i) => <li key={i} className="py-2 first:pt-1 last:pb-0"><Answer d={d} open own named={named} /></li>)}
          </ul>
        </Collapse>
      </div>
    </div>
  );
}

/** The first line is what was asked, or chosen. What follows it is the plan or the command that was asked about, or words added to a choice. */
const parted = (text = ""): [string, string] => { const at = text.indexOf("\n"); return at < 0 ? [text, ""] : [text.slice(0, at), text.slice(at + 1).trim()]; };

/** One question and what was chosen on it. `named`: with its task, where the card's head does not say it. */
function Answer({ d, open, own, named, onOpen, className }: { d: ResumedDecision; open: boolean; own: boolean; named?: boolean; onOpen?: (open: boolean) => void; className?: string }) {
  const written = d.action_id === DECISION_CUSTOM_ACTION, [asked, about] = parted(d.question), [chosen, added] = written ? [d.answer] : parted(d.answer);
  const topic = useClamped<HTMLParagraphElement>(open, "y", asked), choice = useClamped<HTMLParagraphElement>(open, "y", chosen), more = useClamped<HTMLParagraphElement>(open, "y", added);
  const at = d.closed_at || d.resolved_at, status = d.status && hasState(d.status) ? t(`decisions.state_${d.status}`) : d.status;
  const basis = d.evidence?.length || d.external_ref;
  return (
    <div className={cx("min-w-0 [overflow-wrap:anywhere]", className)} data-decision={d.id} title={at && Number.isFinite(Date.parse(at)) ? formatDate(at, { dateStyle: "medium", timeStyle: "short" }) : undefined}>
      {asked && <p ref={topic.ref} className={cx("text-meta leading-5 text-ink-3", !open && "line-clamp-2")}>{asked}</p>}
      {about && open && <p className="my-1 text-meta leading-5 whitespace-pre-wrap text-ink-3">{about}</p>}
      <p ref={choice.ref} data-decision-answer className={cx("mt-0.5 text-reading leading-[22px] text-ink", written ? "font-medium" : "font-semibold", open ? "whitespace-pre-wrap" : "line-clamp-4 whitespace-pre-line")}>{own ? chosen : status}</p>
      {own && added && <p ref={more.ref} className={cx("mt-0.5 text-meta leading-5 text-ink-2", open ? "whitespace-pre-wrap" : "line-clamp-4 whitespace-pre-line")}>{added}</p>}
      {d.note && <p className="mt-0.5 text-meta leading-5 whitespace-pre-wrap text-ink-2">{t("decisions.note_shown", { note: d.note })}</p>}
      {basis && (open || !own) && <div className="mt-1 flex flex-col gap-0.5 text-label text-ink-3">
        {d.evidence?.map((text, i) => <p key={i} className="whitespace-pre-wrap">{t("decisions.resume_basis", { text })}</p>)}
        {d.external_ref && <p>{d.external_ref}</p>}
      </div>}
      {named && d.todo_id && <Source id={d.todo_id} className="mt-1" />}
      {onOpen && (about || topic.cut || choice.cut || more.cut || basis && own) && <button type="button" aria-expanded={open} onClick={() => onOpen(!open)}
        className="touch-hit mt-1 text-label font-medium text-ink-3 hover:text-ink">{t(open ? "cockpit.show_less" : "decisions.show_all")}</button>}
    </div>
  );
}

const STATES = ["completed", "rejected", "cancelled", "failed", "resolved_externally", "cancelled_externally"];
const hasState = (status: string) => STATES.includes(status);

/** The task a question was about, which it opens. */
function Source({ id, className }: { id: string; className?: string }) {
  const title = useStore((s) => s.todos.find((todo) => todo.id === id)?.title) ?? t("decisions.task_unknown");
  return (
    <button type="button" data-decision-todo={id} title={title} onClick={() => openTask(id)}
      className={cx("touch-hit flex max-w-full min-w-0 text-left text-label text-ink-3 decoration-line-strong underline-offset-3 transition-colors hover:text-ink hover:underline", className)}>
      <span className="min-w-0 truncate">{title}</span>
    </button>
  );
}
