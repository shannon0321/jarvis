// What a task's supervision came to, in the owner's words. The manager reads the verdicts from the ledger
// (server/internal/assistant/supervision/log.go) and says what each is; here each appears in the log with its evidence.
import { agentKey } from "./agent-role";
import { t } from "../i18n";
import { supervisionSignals } from "./supervision-signals";
import type { TodoRunRef, TodoVerdict } from "./todo-view-wire";

export interface VerdictWords {
  /** What it is, in a word: "Sent back, round 2"; "" for a look, which came to nothing to name. */
  word: string;
  /** What there is to say of it; "" where the word says all. */
  says: string;
  /** Keep a recorded answer with its action and time, even if two excerpts read alike. */
  answered?: boolean;
  /** The Agent it was handed to, by its name on the page. */
  to?: string;
}

const KINDS: readonly string[] = ["verified", "rework", "steer", "waiting", "escalated", "closed", "heartbeat"];

/** `nameOf`: what the page calls an Agent of the task; undefined for the one worker of a run that does not say whom it wrote to. */
export function verdictWords(v: TodoVerdict, nameOf: (to: TodoRunRef | undefined) => string | undefined): VerdictWords {
  const says = v.says ?? "";
  switch (v.kind) {
    case "verified":
      return { word: t(v.final ? "todos.verdict_accepted" : "todos.verdict_checked"), says };
    case "rework":
      return { word: v.round ? t("chat-supervisionreport.sent_back_round", { round: v.round }) : t("todos.verdict_rework"),
        says: v.points ? t("todos.verdict_points", { first: says, count: v.points.length }) : says };
    case "steer": {
      const to = nameOf(v.to), question = v.signals?.includes("worker_input");
      if (question && says) return { word: t("todos.verdict_answered"), says, to, answered: true };
      const did = question ? "todos.verdict_answered" : v.signals?.includes("worker_fault") ? "todos.verdict_resumed" : "todos.verdict_told";
      return { word: t("todos.verdict_steer"), says: says || t(did), to };
    }
    case "waiting":
      return { word: t("todos.verdict_waiting"), says: !v.on || says.includes(v.on) ? says : says ? t("todos.verdict_held", { who: v.on, what: says }) : v.on };
    case "escalated":
      return { word: t(v.by.kind === "run" ? "todos.verdict_asks_main" : "todos.verdict_asks_owner"), says };
    case "closed":
      return { word: t("todos.verdict_closed"), says };
    default:
      return { word: "", says: says || t("todos.verdict_nothing") };
  }
}

/** The same in one line. What a message or a look did says it without the word. */
export function verdictLine(v: TodoVerdict, words: VerdictWords): string {
  const plain = v.kind === "heartbeat" || (v.kind === "steer" && !words.answered);
  const line = plain ? words.says : words.says ? t("todos.verdict_line", { word: words.word, says: words.says }) : words.word;
  return words.to ? `${line} → ${words.to}` : line;
}

/** One line of the log, and the verdicts it stands for, newest first. */
export interface LogLine extends VerdictWords { key: string; kind: string; verdicts: TodoVerdict[] }

const author = ({ by }: TodoVerdict) => by.run ? agentKey(by.run) : by.conversation?.conversation_id ?? by.kind;

/** The log as lines: looks in a row that came to nothing new are one, and so are messages in a row that would read the same. */
export function logLines(log: readonly TodoVerdict[], nameOf: Parameters<typeof verdictWords>[1]): LogLine[] {
  const lines: LogLine[] = [];
  for (const v of log) {
    if (!KINDS.includes(v.kind)) continue;
    const words = verdictWords(v, nameOf), last = lines.at(-1);
    const joins = last?.kind === v.kind && author(last.verdicts[0]) === author(v) && (v.kind === "heartbeat" ||
      v.kind === "steer" && !words.answered && !last.answered && last.says === words.says && last.to === words.to);
    if (joins) last.verdicts.push(v);
    else lines.push({ key: `${v.at} ${v.kind} ${author(v)} ${v.to?.session_id ?? ""}`, kind: v.kind, ...words, verdicts: [v] });
  }
  return lines.map((line) => {
    const count = line.verdicts.length;
    return count === 1 ? line : { ...line, says: line.kind === "heartbeat" ? t("todos.verdict_looks", { count }) : t("todos.verdict_times", { says: line.says, count }) };
  });
}

const FAULTS: Readonly<Record<string, string>> = {
  worker_offline: "todos.fault_offline", worker_interrupted: "todos.fault_interrupted", turn_error: "todos.fault_turn",
  session_gone: "todos.fault_gone", start_failed: "todos.fault_start", task_stalled: "todos.fault_stalled",
};

/** Why the supervisor was called, in words: what was wrong where the ledger says it, not only that something was. */
export function calledFor(signals: readonly string[] | undefined): string {
  const faults = (signals ?? []).flatMap((signal) => Object.hasOwn(FAULTS, signal) ? [t(FAULTS[signal])] : []);
  const rest = supervisionSignals(faults.length ? signals?.filter((signal) => signal !== "worker_fault") : signals).map((label) => t(label));
  return [...new Set([...faults, ...rest])].join(" · ");
}
