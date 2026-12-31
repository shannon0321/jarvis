// The card a task the agent started draws in the chat where it started it (#5030, after cindy's AgentTaskCard): a
// subagent's (SubagentCard) and a workflow run's (WorkflowCallCard) share it. Two lines: the avatar, a small kind label,
// the title and the status word; then what ran it, what it ran on, what it used and how long it took ("Running for …",
// each second, while it runs). The head is one button: it opens the card in place, or opens where the task lives.
import type { ReactNode } from "react";
import { hanLang } from "../../lib/fonts";
import { t } from "../../i18n";
import { StatusMark } from "../../ui/StatusMark";
import { cx, Spinner, useNow } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { workDuration, type AgentStatus } from "../../lib/work-groups";

/** The status word, the same four on every task card. */
export function taskStatusWord(status: AgentStatus): string {
  return t(`chat-subagentcard.status_${status}`);
}

/** The status mark: a unified circular spinner while it runs, otherwise the outcome's icon; only a failure is red. */
function TaskStatus({ status, unread }: { status: AgentStatus; unread?: boolean }) {
  if (status === "completed") return unread ? <StatusMark state="unread" /> : null;
  if (status === "running") return <Spinner size={13} className="text-status-working" />;
  return (
    <span className="inline-flex shrink-0 items-center justify-center">
      <Icon name={status === "failed" ? "warning" : "stop"} size={12} />
    </span>
  );
}

/** "Running for 1m 5s", counted each second in its own leaf: the ticking redraws nothing else of the card. */
export function RunningFor({ since }: { since: number }) {
  const now = useNow(1000);
  return (
    <span className="tabular-nums" data-task-elapsed>
      {t("chat-subagentcard.running_for", { duration: workDuration(Math.max(0, now - since)) })}
    </span>
  );
}

/** The model chip on the second line: the line's own size and color, only a chip's fill and radius. */
export function ModelChip({ children }: { children: ReactNode }) {
  return (
    <span className="inline-flex items-center rounded-full bg-field px-1.5 py-0.5" data-task-model>
      {children}
    </span>
  );
}

export interface TaskCardProps {
  icon: IconName;
  /** The small word before the title ("Subagent"); none for a workflow. */
  label?: string;
  title: string;
  status?: AgentStatus;
  unread?: boolean;
  /** The second line's pieces, in order (the harness, the model chip, tokens, tool uses, the time). */
  meta: ReactNode[];
  /** Lines under the second one (a workflow's phase and its agents). */
  extra?: ReactNode;
  /** The head's own button: what it does, and how it says so. */
  onClick: () => void;
  ariaLabel: string;
  /** Set when the head opens the card in place; unset when it opens something else (`trailing` says what). */
  expanded?: boolean;
  /** The mark at the head's end; the chevron (turned while open) when unset. */
  trailing?: ReactNode;
  /** The card's opened part, under the head. */
  children?: ReactNode;
  data?: Record<string, string | undefined>;
}

export function TaskCard({ icon, label, title, status, unread, meta, extra, onClick, ariaLabel, expanded, trailing, children, data }: TaskCardProps) {
  const running = status === "running";
  return (
    <div className="flex w-full min-w-0" {...data}>
      <div
        className="relative w-full min-w-0 overflow-hidden rounded-card bg-surface px-3 py-2 shadow-card transition-colors duration-200 ease-(--ease-out-strong) motion-reduce:transition-none"
        data-running={running || undefined}
      >
        <button
          type="button"
          onClick={onClick}
          aria-expanded={expanded}
          aria-label={ariaLabel}
          className="group/task flex w-full min-w-0 cursor-pointer items-start gap-2 rounded-lg text-left focus-ring-inset select-none transition-colors duration-150 ease-(--ease-out-strong) motion-reduce:transition-none [@media(pointer:coarse)]:min-h-10"
        >
          <span className="mt-0.5 inline-flex size-5 shrink-0 items-center justify-center rounded-full bg-field text-ink-2 transition-colors duration-150 ease-(--ease-out-strong) group-hover/task:text-ink motion-reduce:transition-none">
            <Icon name={icon} size={14} />
          </span>
          <span className="min-w-0 flex-1">
            <span className="flex min-w-0 items-center gap-2">
              {label && <span className="shrink-0 text-[11px] text-ink-3 transition-colors duration-150 group-hover/task:text-ink-2 motion-reduce:transition-none">{label}</span>}
              <span lang={hanLang(title)} className="min-w-0 flex-1 truncate text-[length:var(--chat-secondary)] leading-[1.428571] font-medium text-ink">{title}</span>
              {status && <span className={cx("inline-flex shrink-0 items-center gap-1.5 text-[12px] leading-[1.333333] whitespace-nowrap transition-colors duration-150 motion-reduce:transition-none", status === "failed" ? "text-red" : running ? "text-ink" : "text-ink-2 group-hover/task:text-ink")} data-task-status={status}>
                <TaskStatus status={status} unread={unread} />
                {taskStatusWord(status)}
              </span>}
            </span>
            {meta.length > 0 && (
              <span className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[12px] leading-[1.333333] text-ink-3" data-task-meta>
                {meta}
              </span>
            )}
            {extra}
          </span>
          {trailing ?? (
            <Chevron open={expanded} size={14} className="mt-1 text-ink-3 group-hover/task:text-ink" />
          )}
        </button>
        {children}
      </div>
    </div>
  );
}
