import { memo, type ReactNode, useMemo } from "react";
import { formatList, t } from "../../i18n";
import { openTask } from "../../lib/handoff";
import { useStore } from "../../lib/store";
import { supervisionInputText, supervisionReport, supervisionReportSessions, type ReportCriterion, type SupervisionReportEntry } from "../../lib/supervision-report";
import { supervisionSignals } from "../../lib/supervision-signals";
import type { Segment, Step, UserMessage } from "../../lib/timeline-types";
import { personaCall, personaCallTarget } from "../../lib/turn-labels";
import { spokenTarget, turnVerdict, wroteToAgent } from "../../lib/turn-supervision";
import { PHONE, useMedia } from "../../lib/viewport";
import { splitWork, type WorkGroupNode } from "../../lib/work-groups";
import { Disclosure, DisclosurePanel, DisclosureTrigger } from "../../ui/Disclosure";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { Markdown } from "../../ui/Markdown";
import { VerdictMark } from "../todos/VerdictMark";
import { keepLineBreaks } from "./Messages";
import { WorkGroup, type WorkProps } from "./WorkGroup";

/** What was decided has its mark from the task's log: the line is of what was done then, whatever became of the task since. So a
 *  question it asked has the drawing of the act; amber is for one that still waits for the owner. */
const DECIDED: Readonly<Record<string, string>> = { accepted: "verified", rework: "rework", waiting: "waiting", cancelled: "closed", cannot: "closed", asked: "escalated" };

/** The tasks that came in for this conversation to supervise, Main or a supervisor Agent, each the head of the work it started
 *  (`work`, the turn's first stretch): one line that says so and why, then names the task, and opens to what its Agent said and
 *  then to the steps. With several, a step is on the line of the task it names. */
export default memo(function SupervisionReportCard({ msg, segment, work, p }: { msg: UserMessage; segment?: Segment; work?: WorkGroupNode; p: WorkProps }) {
  const rawText = supervisionInputText(msg);
  const entries = useMemo(() => {
    const reported = supervisionReport(rawText, msg.source);
    // a wake always has its line, also one whose text reads as no report
    return reported.length ? reported : [{} as SupervisionReportEntry];
  }, [rawText, msg.source]);
  // A send in mixed work counts only for the report whose task or Agent it names.
  const sole = !!work && entries.length === 1;
  const reportedSessions = useMemo(() => sole ? [] : supervisionReportSessions(rawText), [sole, rawText]);
  // the Agents of each task: a call names its task by one of them as well
  const agents = useStore((s) => sole ? "" : entries.map(({ todo }) => s.todos.find((x) => x.id === todo)?.agents?.map((agent) => agent.session_id).join(" ") ?? "").join("\n"));
  const lineOf = useMemo(() => {
    const sessions = agents.split("\n").map((line) => line.split(" "));
    return (step: Step) => {
      if (sole) return 0;
      const call = step.kind === "tool" ? personaCall(step.use) : undefined;
      const target = (call && personaCallTarget(call)) ?? spokenTarget(step);
      return target ? entries.findIndex(({ todo }, i) => target.of === "todo" ? todo === target.id : reportedSessions[i]?.includes(target.id) || sessions[i].includes(target.id)) : -1;
    };
  }, [entries, agents, reportedSessions, sole]);
  const parts = useMemo(() => {
    const none: WorkGroupNode = { kind: "group", id: `report-${msg.id}`, children: [], live: false };
    return splitWork(work ?? none, entries.map((_, i) => i ? `${none.id}:${i}` : none.id), lineOf, p.turnStart);
  }, [entries, work, lineOf, msg.id, p.turnStart]);
  // the round a task was sent back in is its ledger's to say: the review recorded while this turn ran
  const rounds = useStore((s) => entries.map((entry) => segment && entry.todo
    ? s.todos.find((todo) => todo.id === entry.todo)?.supervision?.reviews?.findLast((review) => review.verdict === "rework" &&
      Date.parse(review.at) >= Date.parse(segment.start ?? "") && !(Date.parse(review.at) > Date.parse(segment.end ?? "")))?.round ?? 0 : 0).join()).split(",");
  // a message leaves out the criteria that did not change: it has a count only when it names all of the task's
  const sizes = useStore((s) => entries.map(({ todo }) => s.todos.find((x) => x.id === todo)?.supervision?.done_when?.length ?? 0).join()).split(",");
  return (
    // a batch stands as close as the steps of a stretch, and a finger's width apart on a touch screen
    <div className="flex w-full min-w-0 flex-col gap-1.5 [@media(pointer:coarse)]:gap-3.5" data-supervision-report={msg.id} data-message-source="supervision" data-items={msg.id}>
      {entries.map((entry, i) => {
        const verdict = segment && entry.todo ? turnVerdict(segment.steps, entry.todo) : undefined;
        // why it came in stands before its name, what the turn decided after it, and only where the mark cannot say which it was
        const word = !p.turnLive && segment?.cut ? t("chat-supervisionreport.interrupted")
          : verdict === "rework" ? Number(rounds[i]) ? t("chat-supervisionreport.sent_back_round", { round: Number(rounds[i]) }) : t("chat-supervisionreport.sent_back")
            : verdict === "cancelled" || verdict === "cannot" ? t(supervisionSignals([verdict])[0]) : undefined;
        const title = entry.title || msg.injected?.title || msg.source?.title || t("chat-supervisionreport.task");
        const became = verdict ?? entry.state ?? "";
        // a turn that decided nothing wrote to an Agent, or only looked
        const mark = DECIDED[became] ?? (!segment ? "none" : segment.steps.some((step) => wroteToAgent(step) && lineOf(step) === i) ? "steer" : "heartbeat");
        return <ReportLine key={i} g={parts[i]} p={p} title={title} entry={entry} size={Number(sizes[i])} accepted={became === "accepted"} mark={mark} word={word} />;
      })}
    </div>
  );
});

function ReportLine({ g, p, title, entry, size, accepted, mark, word }: { g: WorkGroupNode; p: WorkProps; title: string; entry: SupervisionReportEntry; /** How many criteria the task has; 0 when it is not known. */ size: number; accepted: boolean; mark: string; word?: string }) {
  const { todo, summary, criteria = [], evidence = [], moreEvidence = 0 } = entry;
  const onGo = todo ? () => openTask(todo) : undefined;
  // accepted: what its Agent claimed on the way no longer matters
  const facts = accepted ? "" : criteriaOf(criteria, size);
  let said: ReactNode;
  // over its steps the way to the task is there also where the message had nothing more to say
  if (summary || facts || evidence.length || onGo && g.children.length) said = (
    <div data-report-body className="flex min-w-0 flex-col gap-2 select-text [overflow-wrap:anywhere]">
      {summary && <div className="chat-source-body text-meta leading-[1.7] [&_.prose-j]:text-ink-2!" data-report-summary><Markdown text={keepLineBreaks(summary)} small entityRefs /></div>}
      <Disclosure className="text-label text-ink-3">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1" data-report-facts>
          {facts && <span className="min-w-0">{facts}</span>}
          {evidence.length > 0 && <DisclosureTrigger data-report-evidence className="touch-hit group -mx-1 flex items-center gap-1 rounded-chip px-1 hover:text-ink">
            {t("chat-supervisionreport.evidence", { count: evidence.length + moreEvidence })}
            <Chevron from="down" className="group-aria-expanded:[--turn:180deg]" />
          </DisclosureTrigger>}
          {onGo && <button type="button" data-report-task onClick={onGo} aria-label={t("chat-supervisionreport.open", { title })} className="touch-hit -mx-1 flex items-center gap-0.5 rounded-chip px-1 text-accent-ink hover:underline">
            {t("chat-supervisionreport.open_task")}<Icon name="chevronRight" size={12} />
          </button>}
        </div>
        <DisclosurePanel>
          <ul className="flex flex-col gap-1.5 pt-2 leading-[1.7]" data-report-pieces>
            {evidence.map((piece, index) => <li key={index} className="relative pl-3 whitespace-pre-wrap before:absolute before:top-[.75em] before:left-0 before:size-[3px] before:rounded-full before:bg-current before:opacity-60">{piece}</li>)}
            {moreEvidence > 0 && <li className="pl-3">{t("chat-supervisionreport.evidence_more", { count: moreEvidence })}</li>}
          </ul>
        </DisclosurePanel>
      </Disclosure>
    </div>
  );
  const [why] = supervisionSignals([entry.state ?? ""]), phone = useMedia(PHONE);
  const label = why ? t(phone ? "chat-supervisionreport.why_phone" : "chat-supervisionreport.why", { why: t(why) }) : t("chat-supervisionreport.label");
  return <WorkGroup g={g} p={p} head={{ name: title, label, mark: <VerdictMark kind={mark} />, word, said, task: todo, onGo }} />;
}

const numbersOf = (criteria: readonly ReportCriterion[]) => formatList(criteria.map(({ number }) => String(number)), { type: "conjunction", style: "narrow" });

/** What the message says of the task's criteria: by whose word they are met, how many when it names all of them, and which are
 *  not or are still open. A message leaves out those that did not change. */
function criteriaOf(criteria: readonly ReportCriterion[], size: number): string {
  const [met, unmet, open] = (["met", "not_met", "pending"] as const).map((state) => criteria.filter((criterion) => criterion.state === state));
  if (!met.length && !unmet.length) return "";
  const whole = criteria.length === size && criteria.every(({ number }) => number <= size);
  return [met.length > 0 && [t(met.some(({ claimed }) => claimed) ? "chat-supervisionreport.by_agent" : "chat-supervisionreport.by_check"), whole && `${met.length}/${size}`].filter(Boolean).join(" "),
    !whole && met.length > 0 && t("chat-supervisionreport.met", { numbers: numbersOf(met) }),
    unmet.length > 0 && t("chat-supervisionreport.unmet", { numbers: numbersOf(unmet) }),
    open.length > 0 && t("chat-supervisionreport.open_criteria", { numbers: numbersOf(open) })].filter(Boolean).join(" · ");
}
