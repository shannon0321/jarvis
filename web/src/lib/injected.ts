import { decodeLegacyItemInjection, decodeLegacyScheduledInjection, decodeSupervisorBrief, isLegacyWorkerDigest, isSupervisorBrief } from "./injected-compat";
import { parsePersonaEnvelope, stripLeadingContexts } from "./injected-envelope";
import { blocksSyntheticInput, sourceMetadata, userSourceSentinel } from "./message-source";
import type { Injected, Item } from "./types";

export { parseInjected, taskOfInjected } from "./injected-compat";
export { formatPersonaEnvelope, parsePersonaEnvelope, stripLeadingContexts } from "./injected-envelope";

/** Whether it is a message about its tasks to a supervisor Agent: a digest (`agents/worker_supervise`), or what it starts with. */
export function isWorkerSuperviseDigest(input: string | Item): boolean {
  const item = typeof input === "string" ? undefined : input;
  if (item && (item.role !== "user" || item.kind !== "text" || item.from)) return false;
  const structuredSupervision = item?.injected ? item.injected.state === "supervise" : item?.source?.kind === "supervision";
  const raw = typeof input === "string" ? input : input.text ?? "";
  const metadata = sourceMetadata(raw);
  if (blocksSyntheticInput(metadata)) return false;
  if (isSupervisorBrief(raw)) return true;
  if (!structuredSupervision && (item?.injected || item?.source || item?.facets)) return false;
  if (item?.client_msg_id && !structuredSupervision && metadata.source?.kind !== "supervision") return false;
  const trimmed = stripLeadingContexts(raw).trim();
  if (!trimmed) return false;
  const envelope = parsePersonaEnvelope(trimmed);
  if (envelope) return envelope.meta.channel === "supervision" && envelope.meta.kind === "worker_supervise";
  return !item?.facets && isLegacyWorkerDigest(trimmed);
}

/** A peer Agent's message as A2A delivers it: after the leading context blocks (either a single message_source
 *  conversation block, or a legacy canonical envelope of channel a2a), one "(Persona: …)" paragraph for the receiving
 *  model and a blank line, then the sender's words. The text without that envelope/paragraph, so the chat shows only
 *  the sender's words; any other text as it is. */
export function withoutA2AHead(raw: string): string {
  if (userSourceSentinel(raw)) return raw;
  const rest = stripLeadingContexts(raw);
  const trimmed = rest.trim();
  const envelope = raw.includes("<persona-envelope>") ? parsePersonaEnvelope(trimmed) : null;
  let body = "";
  if (envelope) {
    if (envelope.meta.channel !== "a2a") return raw;
    body = envelope.body;
  } else {
    if (sourceMetadata(raw).source?.kind !== "conversation" || !trimmed.startsWith("(Persona: peer message from ")) return raw;
    body = trimmed;
  }
  const blank = body.indexOf("\n\n");
  if (blank < 0) return raw;
  const note = body.slice(0, blank);
  const words = body.slice(blank + 2);
  if (!note.startsWith("(Persona: ") || !note.endsWith(")") || !words.trim()) return raw;
  return `${raw.slice(0, raw.length - rest.length)}\n${words}`;
}

/** Structured injection owns classification. Earlier marked supervision defaults to triage. */
export function injectedOf(item: Item): Injected | null {
  if (item.role !== "user" || item.kind !== "text") return null;
  if (item.injected) {
    const injected = item.injected;
    return injected.state === "supervise" && injected.level === undefined ? { ...injected, level: "triage" } : injected;
  }
  if (item.from) return null;
  const brief = decodeSupervisorBrief(item.text ?? "");
  if (brief) return brief;
  const decoded = item.source ? decodeLegacyScheduledInjection(item) : decodeLegacyItemInjection(item);
  // Earlier runtimes recorded closeouts as typed input, including on history pages without a delivery ID.
  return item.facets && decoded?.state !== "task_end" ? null : decoded;
}
