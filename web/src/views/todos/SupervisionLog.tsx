// The record of a task's supervision: a line for each verdict and each change, the newest first. Looks that came to nothing new are one
// quiet line between two of them. A line opens to what stands behind it: what was checked and on what evidence, all that is missing, whom a
// wait is for, or when each look was and what it was for.
import { useState } from "react";
import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { openAgentBeside } from "../../lib/handoff";
import { safeHref } from "../../lib/peer-a2a";
import { setWhole, useCockpit } from "../../lib/cockpit";
import { calledFor, logLines, type LogLine } from "../../lib/supervision-log";
import type { TodoSupervisionLog, TodoVerdict } from "../../lib/todo-view-wire";
import type { Todo } from "../../lib/todos";
import { Collapse, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { VerdictMark } from "./VerdictMark";

/** Lines before the rest fold away; a single one left over is simply shown. */
const SHOWN = 6;

export function SupervisionLog({ todo, log, named }: { todo: Todo; log: TodoSupervisionLog; named: Parameters<typeof logLines>[1] }) {
  const lines = logLines(log.log, named), name = `${todo.id} log`, whole = useCockpit().whole.includes(name);
  const shown = whole || lines.length <= SHOWN + 1 ? lines : lines.slice(0, SHOWN);
  return <>
    <ol data-supervision-log className="-mx-2.5 flex flex-col">{shown.map((line) => <Line key={line.key} todo={todo} line={line} />)}</ol>
    {shown.length < lines.length && <button type="button" onClick={() => setWhole(name, true)} className="touch-hit mt-0.5 ml-[26px] rounded-chip text-label text-accent-ink tabular-nums hover:underline">
      {t("todos.log_earlier", { count: lines.length - shown.length })}
    </button>}
  </>;
}

/** From when to when a line's verdicts were given. */
function when(verdicts: readonly TodoVerdict[]): string {
  const last = clock(verdicts[0].at), first = clock(verdicts.at(-1)!.at);
  return first === last ? last : `${first} – ${last}`;
}

function Line({ todo, line }: { todo: Todo; line: LogLine }) {
  const [open, setOpen] = useState(false);
  const { kind, word, says, to, verdicts } = line, [verdict] = verdicts, quiet = kind === "heartbeat";
  const review = todo.supervision?.reviews?.find(({ at }) => Date.parse(at) === Date.parse(verdict.at));
  const checks = verdict.kind === "verified" || verdict.kind === "rework" ? review?.checks ?? [] : [];
  const behind = verdicts.length > 1 || checks.length > 0 || Boolean(verdict.points || verdict.until || verdict.link || verdict.to || verdict.signals?.length);
  const mark = kind === "escalated" && verdict.by.kind !== "run" ? "asks_owner" : kind;
  return (
    <li data-log-line={kind}>
      <button type="button" disabled={!behind} aria-expanded={behind ? open : undefined} onClick={() => setOpen(!open)}
        className="flex w-full items-start gap-2.5 rounded-control px-2.5 py-1.5 text-left text-meta leading-5 focus-ring-inset enabled:hover:bg-hover [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:py-3">
        <VerdictMark kind={mark} />
        <span className={cx("min-w-0 flex-1 [overflow-wrap:anywhere]", quiet ? "text-ink-3" : "text-ink-2", !open && (line.answered ? "line-clamp-3" : "line-clamp-2"))}>
          {word && <strong className="font-medium text-ink">{word}</strong>}{word && says && (line.answered ? <br /> : "  ")}{says}{to && ` → ${to}`}
        </span>
        <span className="shrink-0 text-label leading-5 text-ink-3 tabular-nums">{when(verdicts)}</span>
        <Chevron open={open} from="down" className={cx("mt-1 text-ink-3", !behind && "invisible")} />
      </button>
      <Collapse open={open} lazy><div className="flex flex-col gap-1.5 pr-8 pb-2.5 pl-[36px] text-label leading-[18px] text-ink-2">
        {verdicts.length > 1 ? <ul className="flex flex-col gap-0.5">{verdicts.map((v) => <li key={v.at} className="flex gap-2 tabular-nums">
          <time dateTime={v.at} className="shrink-0 text-ink-3">{clock(v.at)}</time><span className="min-w-0 [overflow-wrap:anywhere]">{[calledFor(v.signals), v.says].filter(Boolean).join(" · ")}</span>
        </li>)}</ul> : <>
          {verdict.points && <ul className="flex list-disc flex-col gap-0.5 pl-4">{verdict.points.map((point, i) => <li key={i} className="[overflow-wrap:anywhere]">{point}</li>)}</ul>}
          {checks.map(({ criterion, met, evidence }) => <div key={criterion} className="flex items-start gap-2 [overflow-wrap:anywhere]">
            <Icon name={met ? "check" : "x"} size={12} className={cx("mt-1 shrink-0", met ? "text-green" : "text-red")} />
            <span className="min-w-0"><span className="line-clamp-1 text-ink" title={criterion}>{criterion}</span>{evidence && <span className="line-clamp-2 text-ink-3" title={evidence}>{evidence}</span>}</span>
          </div>)}
          <span className="flex flex-wrap gap-x-2 text-ink-3 tabular-nums">
            {calledFor(verdict.signals) && <span>{t("todos.log_called", { why: calledFor(verdict.signals) })}</span>}
            {verdict.until && <span>{t("todos.verdict_next", { time: clock(verdict.until) })}</span>}
            {verdict.to && <button type="button" onClick={() => openAgentBeside(verdict.to!.machine_id, verdict.to!.session_id)} className="touch-hit rounded-chip text-accent-ink hover:underline">{t("todos.log_message")}</button>}
            {safeHref(verdict.link) && <a href={safeHref(verdict.link)} target="_blank" rel="noreferrer noopener" className="touch-hit rounded-chip text-accent-ink hover:underline">{t("todos.gate_open")}</a>}
          </span>
        </>}
      </div></Collapse>
    </li>
  );
}
