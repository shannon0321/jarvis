// Decode injection markers on transcripts that lack a structured injection.
import { t } from "../i18n";
import type { PersonaEnvelope } from "./envelope-wire";
import { parsePersonaEnvelope, stripLeadingContexts } from "./injected-envelope";
import { blocksSyntheticInput, leadingContexts, scheduledRunSource, sourceMetadata } from "./message-source";
import type { Todo } from "./todos";
import type { Injected, Item } from "./types";
import { record } from "./wire-guards";

// The hub writes these in English; each LEGACY shape is the Chinese one it wrote before, which old transcripts keep.
const NOTICE_HEAD = /^🔔 Task “(.+)” (finished|is waiting for the user|was interrupted by a model service error|did not start)(?: \((.+)\))?$/u;
const TASK_END = /^(🔔 The task “.+?” that this conversation handed out (?:was accepted and is finished|was cancelled)(?:: \/todos\/\S+| \(\S+\)))\n(?:Acceptance note: [^\n]*\n)?\(This is a Persona notification, not a message from the user\./su;
const LEGACY_NOTICE_HEAD = /^🔔 任务「(.+)」(做完了|在等用户|被模型服务出错打断了|没开起来)(?:（(.+)）)?$/u; // i18n-ignore: matches the hub's injected text
const FOLLOWUP_HEAD = /^⏰ (.+) \((a follow-up you scheduled|scheduled task(?:, every [^)]+)?)\)$/u;
const LEGACY_FOLLOWUP_HEAD = /^⏰ (.+)（(你之前安排的跟进|定时任务(?:，每 [^）]+)?)）$/u; // i18n-ignore: matches the hub's injected text
const WAKE_HEAD = /^⏰（Persona 叫醒你，第 \d+ 次）你上一轮停下时说在等「(.*?)」/u; // i18n-ignore: matches the hub's injected text
const WAKE_MARKER = /^<persona-wake>(.*)<\/persona-wake>$/u;

const NOTICE_MARKER = "This is a Persona task notice";
const LEGACY_NOTICE_MARKER = "这是 Persona 的任务通知"; // i18n-ignore: matches the hub's injected text
const LOST_TASKS_HEADS = ["⚠️ The node running you was just restarted", "⚠️ 运行你的 node 刚重启过"]; // i18n-ignore: matches the hub's injected text
const ASK_NOTICE_HEAD = /^🔔 At .+ you asked the user (?:with ask_user|a question)(?: \((?:wait: false, )?without waiting for the answer\):|; nobody answered in time and it became the to-do \S+\. You asked:)$/u;
const LEGACY_ASK_NOTICE_HEAD = /^🔔 你 .+ 用 ask_user 问过用户(?:（wait: false，当时没有等回答）：|，到点没人回，转成了待办 \S+。当时问的是：)$/u; // i18n-ignore: matches the hub's injected text
const ASK_NOTICE_TAILS = ["(This is a notice from Persona, not a message the user sent here.)", "（这是 Persona 的通知，不是用户在这里发的消息。）"]; // i18n-ignore: matches the hub's injected text
const KB_HINT_HEAD = "（知识库"; // i18n-ignore: matches the hub's injected text
const SUPERVISE_HEAD = /^📋 Supervision: (\d+) of the tasks you handed out need you$/u;
const SUPERVISE_MARKER = "This is a supervision message from Persona";
const LEGACY_SUPERVISE_HEAD = /^📋 督办：你派出去的任务有 (\d+) 个要你处理$/u; // i18n-ignore: matches the hub's injected text
const LEGACY_SUPERVISE_MARKER = "这是 Persona 的督办消息"; // i18n-ignore: matches the hub's injected text
const SUPERVISE_LEVEL = /^\s*<persona-supervision level="(info|triage|user)"[^>]*\/>\s*$/m; // other attributes on the tag are ignored
// The digest a supervisor Agent gets in its own chat about the tasks of its to-do (agents/worker_supervise): the first
// line says how many need it and that the message is not from the user. Routine triage, as the main chat's digests.
const AGENT_SUPERVISE_HEAD = /^Persona · supervision: (\d+) of (?:your to-do's tasks|the worker tasks you handed out with task_plan) need you\. This message is not from the user\.$/u;

// What a supervisor Agent starts with: the tasks it is to look after (agents/task_supervisor_attached), behind the rules of its
// role. It goes in as a session's first message, which carries no mark.
const SUPERVISOR_BRIEF = /^\s*Monitor and review the Agents working on these to-dos\b/u;

const NOTICE_STATES: Record<string, string> = {
  finished: "done", "is waiting for the user": "needs", "was interrupted by a model service error": "interrupted", "did not start": "failed",
  做完了: "done", 在等用户: "needs", 被模型服务出错打断了: "interrupted", 没开起来: "failed", // i18n-ignore: matches the hub's injected text
};
const NOTICE_LINES: Record<string, string> = { done: "lib-injected.task_done", needs: "lib-injected.task_needs", interrupted: "lib-injected.task_interrupted", failed: "lib-injected.task_failed" };

function envelopeCount(meta: PersonaEnvelope): number {
  const value = meta.args?.count;
  return value && /^\d+$/u.test(value) && Number.isSafeInteger(Number(value)) ? Number(value) : meta.todo_ids?.length ?? 0;
}

export function isSupervisionEnvelope(meta: PersonaEnvelope): boolean {
  return meta.channel === "supervision" && (meta.kind === "supervise" || meta.kind === "worker_supervise");
}

function decisionNotice(state: "decision" | "decision_resumed" | "decision_clarification"): Injected {
  return { kind: "system", state, line: t(state === "decision" ? "lib-injected.decision_resolved" : `lib-injected.${state}`) };
}

function decisionWakeKind(kind: string): kind is "decision" | "decision_resumed" | "decision_clarification" {
  return kind === "decision" || kind === "decision_resumed" || kind === "decision_clarification";
}

function envelopeInjected(meta: PersonaEnvelope, body: string): Injected {
  const title = meta.title;
  const todo_id = meta.todo_ids?.length === 1 ? meta.todo_ids[0] : undefined;
  const state = meta.state;
  const fields = { state: state && decisionWakeKind(state) ? undefined : state, title, machine: meta.machine };
  if (isSupervisionEnvelope(meta)) {
    const level = meta.level === "user" || meta.level === "info" ? meta.level : "triage";
    return { ...fields, kind: "system", state: "supervise", level, line: t("lib-injected.supervise", { count: envelopeCount(meta) }) };
  }
  if (meta.channel === "schedule" && meta.kind === "task_notice") {
    return { ...fields, todo_id, kind: "task_notice", line: t(NOTICE_LINES[meta.state ?? ""] ?? "lib-injected.task_done", { title: title ?? "" }) };
  }
  if (meta.channel === "schedule" && meta.kind === "task_run") {
    const key = meta.state === "once" ? "lib-injected.followup_due" : "lib-injected.scheduled_started";
    const detail = followupDetail(body.slice(body.indexOf("\n") + 1)) || undefined;
    return { ...fields, kind: "followup", line: t(key, { title: title ?? "" }), detail };
  }
  if (meta.channel === "system" && meta.kind === "condition_wake") {
    return { ...fields, kind: "system", line: t("lib-injected.condition_wake") };
  }
  if (meta.channel === "system" && decisionWakeKind(meta.kind)) return decisionNotice(meta.kind);
  if (meta.channel === "system" && meta.kind === "card_action") {
    return meta.state === "ask_expired" ? { kind: "system", state: "ask_expired", line: t("lib-injected.ask_expired") }
      : { kind: "system", state: "ask_answered", line: "Persona" };
  }
  if (meta.channel === "inbox" && meta.kind === "external_message") {
    return { ...fields, kind: "system", state: "inbox", line: t("lib-injected.inbox_external", { title: title ?? "" }) };
  }
  if (meta.channel === "system" && meta.kind === "lost_tasks") {
    const count = envelopeCount(meta);
    return { ...fields, kind: "system", state: "lost_tasks", line: count ? t("lib-injected.lost_tasks_count", { count }) : t("lib-injected.lost_tasks") };
  }
  if (meta.channel === "system" && meta.kind === "ask_later") {
    const line = meta.state === "ask_answered" ? t("lib-injected.ask_answered", { title: title ?? "" })
      : meta.state === "ask_expired" ? t("lib-injected.ask_expired") : t("lib-injected.ask_closed");
    return { ...fields, kind: "system", line };
  }
  return { ...fields, kind: "system", line: title || "Persona" };
}

/** Decode raw transcript text when the caller has no structured item. */
export function parseInjected(raw: string): Injected | null {
  const metadata = sourceMetadata(raw);
  if (blocksSyntheticInput(metadata)) return null;
  const text = stripLeadingContexts(raw).trim();
  const envelope = parsePersonaEnvelope(text);
  return envelope
    ? decodeEnvelopeInjection(envelope, metadata.author === "persona")
    : decodeLegacyInjectedBody(text);
}

function decodeEnvelopeInjection(envelope: NonNullable<ReturnType<typeof parsePersonaEnvelope>>, personaAuthored: boolean): Injected | null {
  const { meta, body } = envelope;
  if (meta.channel === "a2a") return null;
  if (meta.channel === "system" && (decisionWakeKind(meta.kind) || meta.kind === "card_action") && !personaAuthored) return null;
  return envelopeInjected(meta, body);
}

/** A worker digest's plain-text header is a compatibility marker. */
export function isLegacyWorkerDigest(text: string): boolean {
  return AGENT_SUPERVISE_HEAD.test(text.split("\n", 1)[0]);
}

/** Whether it is what a supervisor Agent starts with, and not somebody's words that begin like it. */
export function isSupervisorBrief(raw: string): boolean {
  return SUPERVISOR_BRIEF.test(stripLeadingContexts(raw)) && [...leadingContexts(raw)].some(({ attrs }) => /\bkind="conversation-role"/u.test(attrs));
}

/** The mark of what a supervisor Agent starts with, by the tasks it lists. */
export function decodeSupervisorBrief(raw: string): Injected | null {
  if (!isSupervisorBrief(raw) || blocksSyntheticInput(sourceMetadata(raw))) return null;
  const count = stripLeadingContexts(raw).split("\n").filter((line) => line.startsWith("- ")).length;
  return { kind: "system", state: "supervise", level: "triage", line: t("lib-injected.supervise", { count }) };
}

function decodeLegacyInjectedBody(text: string, clippedReceipt = false): Injected | null {
  const nl = text.indexOf("\n");
  const head = nl < 0 ? text : text.slice(0, nl);
  const rest = nl < 0 ? "" : text.slice(nl + 1);
  const supervision = decodeLegacySupervision(head, rest);
  if (supervision) {
    const { level, count } = supervision;
    return { kind: "system", state: "supervise", level, line: t("lib-injected.supervise", { count }) };
  }
  const end = TASK_END.exec(text);
  if (end) return { kind: "system", state: "task_end", line: end[1].replace(/\s+/gu, " ") };
  if (head.startsWith("🔔 Task “") || head.startsWith("🔔 任务「")) { // i18n-ignore: matches the hub's injected text
    const m = (rest.includes(NOTICE_MARKER) && NOTICE_HEAD.exec(head)) || (rest.includes(LEGACY_NOTICE_MARKER) && LEGACY_NOTICE_HEAD.exec(head));
    if (!m) return null;
    const state = NOTICE_STATES[m[2]];
    return { kind: "task_notice", state, title: m[1], machine: m[3] || undefined, line: t(NOTICE_LINES[state] ?? "lib-injected.task_done", { title: m[1] }) };
  }
  if (head === "<persona-decision />") {
    const row = rest.split("\n", 1)[0];
    const sep = row.indexOf(": ");
    if (sep > 0 && row.length > sep + 2 &&
        rest.endsWith("\nOwner resolved: call decision_get, act, then decision_complete.")) {
      return decisionNotice("decision");
    }
  }
  if (head === "<persona-decision-resumed />") {
    const row = rest.split("\n", 1)[0];
    const instructions = rest.slice(row.length + 1);
    if (hasDecisionReference(row.startsWith("- ") ? row.slice(2) : row) &&
        (clippedReceipt || instructions === "Its decision closed; continue the task." || instructions.endsWith("don't ask again."))) {
      return decisionNotice("decision_resumed");
    }
  }
  if (head === "<persona-decision-clarification />") {
    const row = rest.split("\n", 1)[0];
    const instructions = rest.slice(row.length + 1);
    if (hasDecisionReference(row) && instructions.startsWith("The owner has NOT decided") &&
        instructions.endsWith("Do NOT treat this as a decision or execute any option yet.")) {
      return decisionNotice("decision_clarification");
    }
  }
  if (head === "<persona-peer-task />" && rest.trim()) return { kind: "system", state: "peer_task", line: t("lib-injected.peer_task") };
  if (head.startsWith("<persona-wake")) {
    // The wake's language-independent marker: one JSON object with the title it waits for, then the message.
    const m = WAKE_MARKER.exec(head);
    if (!m || !rest.trim()) return null;
    try {
      const meta: unknown = JSON.parse(m[1]);
      if (!record(meta) || Object.keys(meta).length !== 1 || typeof meta.title !== "string") return null;
      const { title } = meta;
      return { kind: "followup", state: "wake", title, line: t("lib-injected.wake", { title }) };
    } catch { return null; }
  }
  if (head.startsWith("⏰（")) { // i18n-ignore: matches the hub's injected text
    const m = WAKE_HEAD.exec(head);
    return m ? { kind: "followup", state: "wake", title: m[1], line: t("lib-injected.wake", { title: m[1] }) } : null;
  }
  if (head.startsWith("⏰ ")) {
    const m = FOLLOWUP_HEAD.exec(head) ?? LEGACY_FOLLOWUP_HEAD.exec(head);
    if (!m) return null;
    const detail = followupDetail(rest) || undefined;
    // i18n-ignore: matches the hub's injected text
    if (m[2] === "a follow-up you scheduled" || m[2] === "你之前安排的跟进") return { kind: "followup", state: "once", title: m[1], line: t("lib-injected.followup_due", { title: m[1] }), detail };
    const state = m[2].startsWith("scheduled task, every ") || m[2].startsWith("定时任务，每 ") ? "interval" : "daily"; // i18n-ignore: matches the hub's injected text
    return { kind: "followup", state, title: m[1], line: t("lib-injected.scheduled_started", { title: m[1] }), detail };
  }
  if (LOST_TASKS_HEADS.some((h) => head.startsWith(h))) {
    const n = rest.split("\n").filter((l) => l.startsWith("- ")).length;
    return { kind: "system", state: "lost_tasks", line: n ? t("lib-injected.lost_tasks_count", { count: n }) : t("lib-injected.lost_tasks") };
  }
  if ((ASK_NOTICE_HEAD.test(head) || LEGACY_ASK_NOTICE_HEAD.test(head)) && ASK_NOTICE_TAILS.some((tail) => rest.trimEnd().endsWith(tail))) {
    const lines = rest.split("\n");
    const answeredIdx = lines.findIndex((l) => l === "The user answered on the card:" || l === "用户在卡片上回答了："); // i18n-ignore: matches the hub's injected text
    if (answeredIdx >= 0) {
      const answers = lines.slice(answeredIdx + 1).filter((l) => l.startsWith("- ")).map((l) => {
        const k = l.lastIndexOf(" → ");
        return k >= 0 ? l.slice(k + 3).trim() : l.slice(2).trim();
      });
      const summary = answers.join(" · ").slice(0, 60);
      return { kind: "system", state: "ask_answered", title: summary, line: t("lib-injected.ask_answered", { title: summary }) };
    }
    const expired = rest.includes("Nobody answered the card in time:") || rest.includes("The card ran out with no answer on it.") ||
      rest.includes("The user had not answered by the deadline") || rest.includes("卡片到点没人回：") || rest.includes("卡片到点了，没人在卡片上回答。") || rest.includes("到截止时间 "); // i18n-ignore: matches the hub's injected text
    return { kind: "system", state: expired ? "ask_expired" : "ask_closed", line: t(expired ? "lib-injected.ask_expired" : "lib-injected.ask_closed") };
  }
  return null;
}

function followupDetail(rest: string): string {
  const s = "\n" + rest;
  const at = s.indexOf("\n\n");
  if (at < 0) return "";
  let body = s.slice(at + 2).trim();
  const hint = body.lastIndexOf("\n\n" + KB_HINT_HEAD);
  if (hint >= 0) body = body.slice(0, hint).trim();
  else if (body.startsWith(KB_HINT_HEAD)) body = "";
  return body;
}

function hasDecisionReference(row: string): boolean {
  const fields = row.indexOf(" ");
  return row.startsWith("decision=") && fields > "decision=".length && fields < row.length - 1;
}

function legacyDeliveryID(state: string | undefined, body: string, id: string): boolean {
  let prefix: string;
  switch (state) {
    case "task_end": prefix = "relay-"; break;
    case "decision_resumed": prefix = body.startsWith("- decision=", body.indexOf("\n") + 1) ? "dcrb_" : "dcr_"; break;
    case "decision": prefix = "dcd_"; break;
    case "decision_clarification": prefix = "dcc_"; break;
    default: return false;
  }
  return id.length > prefix.length && id.startsWith(prefix);
}


function decodeLegacySupervision(head: string, rest: string): { level: NonNullable<Injected["level"]>; count: number } | undefined {
  const supervision = (rest.includes(SUPERVISE_MARKER) && SUPERVISE_HEAD.exec(head)) || (rest.includes(LEGACY_SUPERVISE_MARKER) && LEGACY_SUPERVISE_HEAD.exec(head));
  if (supervision) {
    const level = SUPERVISE_LEVEL.exec(rest)?.[1];
    return { level: level === "info" || level === "user" ? level : "triage", count: Number(supervision[1]) };
  }
  const digest = AGENT_SUPERVISE_HEAD.exec(head);
  if (digest) return { level: "triage", count: Number(digest[1]) };
}

export function isLegacySupervisionReport(text: string): boolean {
  const nl = text.indexOf("\n");
  return decodeLegacySupervision(nl < 0 ? text : text.slice(0, nl), nl < 0 ? "" : text.slice(nl + 1)) !== undefined;
}

/** Transcript rows from earlier producers can still carry prompt markers and delivery IDs. */
export function decodeLegacyItemInjection(item: Item): Injected | null {
  const raw = item.text ?? "";
  const metadata = sourceMetadata(raw);
  if (blocksSyntheticInput(metadata)) return null;
  const body = stripLeadingContexts(raw).trim();
  const id = item.client_msg_id?.replace(/^segment-once:/, "") ?? "";
  const personaAuthored = metadata.author === "persona";
  const envelope = parsePersonaEnvelope(body);
  if (envelope) {
    const { meta } = envelope;
    if (item.client_msg_id && !personaAuthored && !(isSupervisionEnvelope(meta) && metadata.source?.kind === "supervision") &&
        !(meta.id === id && meta.channel === "system" && (meta.kind === "condition_wake" || meta.kind === "execution_notice"))) return null;
    return decodeEnvelopeInjection(envelope, personaAuthored);
  }

  const legacyResumption = Boolean(id) && legacyDeliveryID("decision_resumed", body, id);
  const injected = decodeLegacyInjectedBody(body, Boolean(item.full_size) && (personaAuthored || legacyResumption));
  if (!injected || !item.client_msg_id || personaAuthored) return injected;
  if (injected.state === "supervise" && metadata.source?.kind === "supervision") return injected;
  return legacyDeliveryID(injected.state, body, id) ? injected : null;
}

/** Some scheduled runs carried a structured source before storing the prompt detail. */
export function decodeLegacyScheduledInjection(item: Item): Injected | null {
  if (!item.source?.schedule_run_id || item.source.kind === "scheduled_task") return null;
  const injected = parseInjected(item.text ?? "");
  return injected?.kind === "followup" && scheduledRunSource(item.source, injected) ? injected : null;
}

/** A notice carries its task ID, or links by an unambiguous title on legacy rows. */
export function taskOfInjected(notice: Injected, todos: readonly Todo[], conversation: string): string | undefined {
  if (notice.kind !== "task_notice") return;
  if (notice.todo_id) return notice.todo_id;
  let match: string | undefined;
  for (const todo of todos) {
    if (todo.title !== notice.title || todo.origin !== conversation) continue;
    if (match !== undefined) return;
    match = todo.id;
  }
  return match;
}
