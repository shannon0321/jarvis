// What a supervisor's report says to a person. The message is written for the model that acts on it
// (server/internal/prompts/assistant/supervise*.md): only the Agent's own words, its evidence and the state of each
// criterion are read out of it, and every other line of the template stays behind.
import { t } from "../i18n";
import { isLegacySupervisionReport, isSupervisionEnvelope, isSupervisorBrief } from "./injected-compat";
import { parsePersonaEnvelope, stripLeadingContexts } from "./injected-envelope";
import { blocksSyntheticInput, isRolloverBriefSource, sourceMetadata } from "./message-source";
import type { ChatLine, UserMessage } from "./timeline-types";
import { isSupervisionWake } from "./turn-input";
import type { MessageSource } from "./types";

export interface ReportCriterion {
  /** Its place in the task's criteria, from 1. */
  number: number;
  state: "met" | "not_met" | "pending";
  /** Met by its own Agent's word: nobody has checked it. */
  claimed: boolean;
}

export interface SupervisionReportEntry {
  todo?: string;
  title?: string;
  /** The signal that brought it, told apart where one signal carries several: `report_blocked`, `report_question`, and
   *  `accepted`, `cancelled` or `cannot` for how a closed to-do ended. `assigned` in what a supervisor Agent starts with.
   *  Its word stands on the report's line (lib/supervision-signals.ts), so nothing in here says it again. */
  state?: string;
  summary?: string;
  /** The criteria the message names. It leaves out those that did not change since the last one. */
  criteria?: ReportCriterion[];
  evidence?: string[];
  /** Pieces of evidence the message only counts. */
  moreEvidence?: number;
}

const WORDS = /^(?:It said|It is asking|What the Agent said last|Its last reply|Its report and last reply, merged|Questions waiting for your decision|- Card interaction_id=\S+)(?: \([^)]*\))?:\s*(.*)$/u;
const EVIDENCE = /^(?:Evidence it gave|Its evidence):/u;
const FACT = /^#(\d+) \[(met|not_met|pending)\]/u;
const LISTED = /^(\d+)\. \[(met|not_met|pending)\] .*?(\(by agent:[^)]*\))?$/u;
const UNVERIFIED = /^Needs verification:/u;
/** Lines that only a model has a use for, wherever they stand. */
const PROTOCOL = /^(?:#\d+ \[\w+\] source=|Needs verification:|Cut to fit this message:|spec_rev=|Evidence ref:|Reports require independent checks|Recheck missing|<\/?persona-|\(This is a supervision message from Persona)/u;
/** The other headings of the template. */
const HEADING = new RegExp(`^(?:${[
  "Its worker's last reply", "Files it handed back", "Acceptance criteria", "Review criteria", "Specification updated", "Already settled", "Independent review",
  "Original request", "Recommended", "Its supervisor Agent recommends", "How to handle", "fresh_required criteria", "Parent request:",
  "Part of:", "Satisfied prerequisites:", "Prerequisites that will not finish:", "It cannot start on its own", "To-do notes / launch",
  "Saved notes / launch", "Why this exists", "Inbox event", "Decision sent to the user", "Terminal waiting for the user", "Where each stands:",
].join("|")})`, "u");
/** Why a wake was sent, as the template puts it (agents/worker_supervise_what.md), and the detail it adds. */
const REASON = /^(?:the worker (?:ended its turn|reported completion|could not continue|needs input)|the task stands still|the check you set is due(?: again, unchanged since the last (?:notice|\d+ notices))?|the child to-dos are complete(?:[A-Z].*)?|checks passed, still open for Main to decide|the prerequisites are satisfied|a prerequisite ended without its result)(?: \([a-z_]+\))?(?: \((.+?)\)?)?(?:; since your last look .*)?$/u;
/** What an Agent's own report is about: worded by itself, or as what the Agent needs. */
const ASKS = /^(?:the worker needs input \()?(?:(needs your call|question)|(blocked|stuck))\b/iu;
/** How a closed to-do ended, as the template puts it (assistant/todo_accepted.md): who accepted it and its PR, or that it
 *  was not done; then the reason, and a call only a model makes. */
const ENDED = /^\((?:Accepted by ([^;)]+)(?:; PR (https?:[^\s;)]+)(?: \([^)]*\))?)?|(Closed as cannot be done|Cancelled, not done))(?:[;:] (?!todo_get\()(.+?))?(?:; todo_get\(id="[^"]*"\))?\)?$/u;
/** A task in what a supervisor Agent starts with, and its criteria under it (agents/task_supervisor_attached.md). Where it stood
 *  then is said for the model alone: its mark shows where it stands. */
const ASSIGNED = /^- (\S+) "(.+?)"(?= on |:|$).*((?:\n {2,}.*)*)/gmu;
const SUMMARY_LIMIT = 800;

/** Whether the template wrote the line, and not the Agent. */
export const isReportTemplateLine = (text: string) =>
  [WORDS, EVIDENCE, FACT, LISTED, PROTOCOL, HEADING].some((pattern) => pattern.test(text));

/** The words around a cut, without how many characters it took. */
const withoutCuts = (text: string) => text.replace(/\s*(?:…|\.{3})?\s*\[omitted \d+ chars\]\s*(?:…|\.{3})?\s*/gu, " … ").trim();
const clip = (text: string) => text.length > SUMMARY_LIMIT ? `${text.slice(0, SUMMARY_LIMIT).trimEnd()}…` : text;
/** Why the wake was sent, without where the Agent runs. */
const withoutPlace = (text: string) => text.replace(/\s*;\s*on\s+[^;]*(?:\bsession_id=\S+)?(?:;.*)?$/u, "").trim();

/** What a reason says besides the signal; any other text as it is. */
function withoutReason(text: string): string {
  const reason = REASON.exec(text);
  return reason ? reason[1] ?? "" : text;
}

/** The states that ask for the most, first: the signals of one task come in no order. */
const GRAVEST = ["report_blocked", "worker_fault", "report_question", "worker_input"];

/** What a signal says of its task, and what there is to read of it. */
function signalOf(signal: string, text: string): { state: string; words: string } {
  const [, question, blocked] = (signal === "report" || signal === "worker_input") && ASKS.exec(text) || [];
  return (signal === "accepted" ? endingOf(text) : undefined) ??
    { state: question ? "report_question" : blocked ? "report_blocked" : signal, words: withoutReason(text) };
}

/** How a closed to-do ended, and that in the owner's language with its reason and its PR. */
function endingOf(text: string): { state: string; words: string } | undefined {
  const [match, by, pr, undone, reason] = ENDED.exec(text) ?? [];
  if (!match) return undefined;
  const who = by?.startsWith("its supervisor") && t("chat-supervisionreport.supervisor_accepted");
  return { state: !undone ? "accepted" : undone.startsWith("Cancelled") ? "cancelled" : "cannot",
    words: [[who, reason].filter(Boolean).join(" · "), pr].filter(Boolean).join("\n") };
}

interface Line { raw: string; text: string; indent: number }

/** What stands under the heading at `at`: everything indented deeper than it or, when its text is not, everything up to
 *  the template's next line. */
function section(lines: readonly Line[], at: number): Line[] {
  const own = lines[at].indent;
  const rest = lines.slice(at + 1);
  const nested = (rest.find((line) => line.text)?.indent ?? 0) > own;
  const end = rest.findIndex(({ text, indent }) => text && (nested ? indent <= own : indent < own || isReportTemplateLine(text)));
  return end < 0 ? rest : rest.slice(0, end);
}

/** The Agent's words with the layout it gave them, and a question without the id it is answered by. */
function wordsOf(body: readonly Line[], asked: boolean): string {
  const margin = Math.min(...body.filter((line) => line.text).map((line) => line.indent));
  return body.filter((line) => !/^<\/?persona-/u.test(line.text)).map((line) => line.raw.slice(margin).replace(asked ? /^- \S+: /u : "", "")).join("\n");
}

function piecesOf(body: readonly Line[]): string[] {
  const pieces: string[] = [];
  for (const { text } of body) {
    if (text.startsWith("- ")) pieces.push(text.slice(2));
    else if (text && pieces.length) pieces[pieces.length - 1] += `\n${text}`;
  }
  return pieces.map(withoutCuts);
}

/** One task's part of the message, after its heading. */
function readBlock(block: string) {
  const lines = block.split("\n").map((raw): Line => ({ raw: raw.trimEnd(), text: raw.trim(), indent: raw.search(/\S/u) }));
  let words = "", detail = "";
  const reasons = new Map<string, string>();
  let evidence: string[] = [];
  const criteria = new Map<number, ReportCriterion>();
  const unverified = new Set<number>();
  for (let at = 0; at < lines.length; at++) {
    const { text } = lines[at];
    const said = WORDS.exec(text);
    if (said || EVIDENCE.test(text)) {
      const body = section(lines, at);
      at += body.length;
      if (!said) evidence = evidence.length ? evidence : piecesOf(body);
      else words ||= [said[1], wordsOf(body, text.startsWith("Questions"))].filter(Boolean).join("\n").trim();
      continue;
    }
    const criterion = FACT.exec(text) ?? LISTED.exec(text);
    if (criterion) {
      const number = Number(criterion[1]);
      if (!criteria.has(number)) criteria.set(number, { number, state: criterion[2] as ReportCriterion["state"], claimed: Boolean(criterion[3]) });
    } else if (UNVERIFIED.test(text)) for (const [, number] of text.matchAll(/#(\d+)/gu)) unverified.add(Number(number));
    else if (text && !isReportTemplateLine(text)) {
      const signal = /^- (\w+)(?:: (.*))?$/u.exec(text); // one of several, with what it says
      if (signal && !reasons.has(signal[1])) reasons.set(signal[1], withoutPlace(signal[2] ?? ""));
      detail ||= signal?.[2] ?? text;
    }
  }
  const more = /^\(\+(\d+) more\)$/u.exec(evidence.at(-1) ?? "");
  return {
    words, detail: withoutPlace(detail), reasons,
    evidence: more ? evidence.slice(0, -1) : evidence, moreEvidence: Number(more?.[1] ?? 0),
    criteria: [...criteria.values()].map((criterion) => ({ ...criterion, claimed: criterion.state === "met" && (criterion.claimed || unverified.has(criterion.number)) })),
  };
}

/** The Agent session IDs named in each entry of a supervision wake (`session_id=...`), aligned with `supervisionReport`. */
export function supervisionReportSessions(raw: string): string[][] {
  const rest = stripLeadingContexts(raw), text = rest.trim(), envelope = parsePersonaEnvelope(text);
  const body = (envelope?.body ?? rest).split(/^\s*How to handle (?:this signal|these signals):/m, 1)[0];
  const headings = [...body.matchAll(/^\d+\. (?:Task|Worker to-do) “(.+?)” \(([^,\n)]+), signals?=([^)\n]+)\)(?::\s*([^\n]+))?/gm)];
  return headings.slice(0, 32).map((entry, index) => {
    const block = body.slice(entry.index! + entry[0].length, headings[index + 1]?.index);
    const out = new Set<string>();
    const scan = (line: string) => {
      for (const [, sid] of line.matchAll(/\bsession_id=(\S+)/gu)) out.add(sid.replace(/[.,;:)]+$/u, ""));
    };
    scan(entry[4] ?? "");
    for (const line of block.split("\n")) {
      const trimmed = line.trim();
      if (WORDS.test(trimmed) || EVIDENCE.test(trimmed)) break;
      scan(trimmed);
    }
    return [...out];
  });
}

/** Read the visible report before the template's handling instructions. The envelope gives the durable links. */
export function supervisionReport(raw: string, source?: MessageSource): SupervisionReportEntry[] {
  if ((source && (source.kind !== "supervision" || isRolloverBriefSource(source))) || blocksSyntheticInput(sourceMetadata(raw))) return [];
  const rest = stripLeadingContexts(raw);
  const text = rest.trim();
  const envelope = parsePersonaEnvelope(text);
  if (!envelope && isSupervisorBrief(raw)) return [...text.matchAll(ASSIGNED)].map(([, todo, title, criteria]) => {
    const summary = clip(criteria.split("\n").map((line) => line.trim()).filter(Boolean).join("\n"));
    return { todo, title, state: "assigned", ...(summary ? { summary } : {}) };
  });
  const legacy = !envelope && isLegacySupervisionReport(text);
  if (envelope ? !isSupervisionEnvelope(envelope.meta) : !source && !legacy) return [];
  const meta = envelope?.meta;
  const body = (envelope?.body ?? rest).split(/^\s*How to handle (?:this signal|these signals):/m, 1)[0];
  const headings = [...body.matchAll(/^\d+\. (?:Task|Worker to-do) “(.+?)” \(([^,\n)]+), signals?=([^)\n]+)\)(?::\s*([^\n]+))?/gm)];
  const entries = headings.slice(0, 32).map((entry, index): SupervisionReportEntry => {
    const { words, detail, reasons, criteria, evidence, moreEvidence } = readBlock(body.slice(entry.index! + entry[0].length, headings[index + 1]?.index));
    const reason = withoutPlace(entry[4] ?? "").replace(/^the Agent is reporting to you on its own initiative:\s*/i, "");
    const signals = entry[3].split(", ").filter((signal) => /^\w+$/u.test(signal)); // a link can follow them
    const read = signals.map((signal) => signalOf(signal, signals.length > 1 ? reasons.get(signal) ?? "" : reason || detail));
    const told = GRAVEST.flatMap((state) => read.filter((signal) => signal.state === state))[0] ?? read[0];
    return { todo: meta?.todo_ids?.includes(entry[2]) ? entry[2] : meta?.todo_ids?.[index] ?? entry[2],
      title: entry[1], state: told.state, summary: clip(withoutCuts(words || told.words)) || undefined,
      ...(criteria.length ? { criteria } : {}), ...(evidence.length ? { evidence } : {}), ...(moreEvidence ? { moreEvidence } : {}) };
  });
  if (entries.length) return entries;
  // a report that is only words, with nothing of the template around them
  const plain = envelope || legacy || raw.includes("<persona-") ? "" :
    text.split("\n").filter((line) => !PROTOCOL.test(line.trim())).join("\n").trim();
  return (meta?.todo_ids?.length ? meta.todo_ids : [undefined]).map((todo) => ({ todo, title: meta?.title, state: meta?.state,
    ...(plain ? { summary: clip(plain) } : {}) }));
}

export const supervisionInputText = (msg: UserMessage) =>
  msg.rawInput?.find((item) => item.kind === "text")?.text ?? msg.text;

/** Finds the task in Main's projected turn rows, preferring its active review to its last finished one. */
export function supervisionAnchor(lines: readonly ChatLine[], todoId: string, liveInput?: string): string | undefined {
  let latest: string | undefined;
  for (let index = lines.length - 1; index >= 0; index--) {
    const line = lines[index];
    if (line.kind !== "segment") continue;
    const { user, end, answer, steps, cut } = line.seg;
    if (!user || !isSupervisionWake(user)) continue;
    const queued = user.rawInput?.[0]?.queued;
    const worked = Boolean(end || answer || steps.length || cut);
    const working = line.live && (!queued || worked || liveInput === user.id);
    if (queued && !working && !worked) continue;
    if ((!latest || working) && supervisionReport(supervisionInputText(user), user.source).some((entry) => entry.todo === todoId)) {
      if (working) return user.id;
      latest = user.id;
    }
  }
  return latest;
}
