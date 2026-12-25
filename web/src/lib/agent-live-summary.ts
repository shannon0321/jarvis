// Lightweight first-screen projection for the 32px sticky AgentLiveStrip and narrow RailStrip:
// unfinished foreground tool calls (with sanitized short command names) and one-line telemetry summary.
import { t } from "../i18n";
import { backgroundWork } from "./background-work";
import { contextShare, sessionContextCompacting } from "./context-usage";
import { baseName, stateOf } from "./format";
import { overviewContextReading } from "./session-overview-data";
import { describeTool, isKindTitle } from "./tool-registry";
import { personaCall, pickSubject, toolWords } from "./turn-labels";
import { exchangeSteps, segments } from "./turn-segments";
import { commandText, itemFacets, sessionTimer } from "./turn-upcast";
import type { Item, Session } from "./types";
import { waitLine, waitOf } from "./waits";
import { commandCallName, isCommandCall, tsMs } from "./work-groups";

export interface ForegroundCommand {
  /** tool_use_id used for jumpToCall highlighting in the chat timeline. */
  id: string;
  /** Sanitized short command name (commandName) or concise action + target label. */
  label: string;
  /** Optional muted secondary label. */
  detail?: string;
  /** Start time in ms from the tool_use item timestamp. */
  startedAt?: number;
  isCommand: boolean;
}

export interface LiveStripSummary {
  contextPercent?: number;
  contextTone: "normal" | "warn" | "danger";
  compacting: boolean;
  foreground?: {
    kind: "terminal" | "tool" | "working" | "waiting";
    text: string;
    startedAt?: number;
    waiting: boolean;
  };
  backgroundActive: number;
  subagentsActive: number;
  hasTelemetry: boolean;
}

function isAsideTool(use: Item): boolean {
  const name = use.tool_name ?? "";
  if (name === "ToolSearch") return true;
  const own = personaCall(use)?.tool;
  return Boolean(own?.aside);
}

const normalizeLine = (text: string) => text.trim().replace(/\s+/g, " ");
const looksLikeRawPath = (text: string) => !/\s/.test(text) && (/^[/~]/.test(text) || /^[A-Za-z]:[\\/]/.test(text));

/** Returns a tool-provided description for a command only when the tool explicitly supplied one
 *  (never synthesized KIND_TITLES like "Execute", never raw cwd paths, and never duplicating the command). */
function commandDescription(use: Item, short: string, rawName: string): string | undefined {
  const explicitTitle = typeof use.facets?.tool?.title === "string" ? normalizeLine(use.facets.tool.title) : "";
  const rawDesc = typeof use.tool_input?.description === "string" ? normalizeLine(use.tool_input.description) : "";
  const rawCmd = normalizeLine(commandText(use.tool_input ?? {}));
  const shortNorm = normalizeLine(short);
  for (const candidate of [explicitTitle, rawDesc]) {
    if (!candidate) continue;
    if (isKindTitle(candidate)) continue;
    if (rawName && candidate.toLowerCase() === rawName.toLowerCase()) continue;
    if (looksLikeRawPath(candidate)) continue;
    if (shortNorm && candidate === shortNorm) continue;
    if (rawCmd && candidate === rawCmd) continue;
    return candidate;
  }
  return undefined;
}

function foregroundLabel(use: Item): { label: string; detail?: string; isCommand: boolean } {
  const facet = itemFacets(use).tool;
  const rawName = use.tool_name ?? "";
  const kind = facet?.kind ?? describeTool(rawName).kind;
  if (isCommandCall(use)) {
    const short = commandCallName(use);
    const desc = commandDescription(use, short, rawName);
    if (short) return { label: short, detail: desc, isCommand: true };
    return { label: desc || toolWords(rawName, kind), isCommand: true };
  }
  const verb = toolWords(rawName, kind);
  const loc = facet?.locations?.[0]?.path;
  const subject = loc ? baseName(loc) : pickSubject(use.tool_input ?? {});
  if (subject) {
    const clean = subject.includes("/") && !subject.includes(" ") ? baseName(subject) : subject;
    return { label: `${verb} ${clean}`, isCommand: false };
  }
  const explicitTitle = typeof use.facets?.tool?.title === "string" ? normalizeLine(use.facets.tool.title) : "";
  const label = explicitTitle && !isKindTitle(explicitTitle) ? explicitTitle : verb;
  return { label, isCommand: false };
}

/** Unfinished foreground tool_use steps from the latest exchange of the live transcript, excluding internal
 *  aside calls, subagent spawns, and calls already listed as background tasks. */
export function foregroundTools(items: readonly Item[] | undefined, session: Session | undefined): ForegroundCommand[] {
  if (!items?.length) return [];
  const segs = segments([...items]);
  const last = segs.at(-1);
  if (!last) return [];
  const steps = exchangeSteps(last);
  const bgIds = new Set<string>([
    ...(session?.background ?? []).map((b) => b.id),
    ...(session?.subagents ?? []).flatMap((a) => [a.id, ...(a.tool_use_id ? [a.tool_use_id] : [])]),
  ]);
  const out: ForegroundCommand[] = [];
  for (const step of steps) {
    if (step.kind !== "tool" || step.result) continue;
    if (isAsideTool(step.use)) continue;
    const relation = step.use.facets?.subagent?.relation;
    if (relation ? relation === "spawn" : itemFacets(step.use).tool?.kind === "agent") continue;
    const callId = step.use.tool_use_id ?? step.id;
    if (bgIds.has(callId)) continue;
    const { label, detail, isCommand } = foregroundLabel(step.use);
    const started = tsMs(step.use.ts) ?? undefined;
    out.push({ id: callId, label, detail, startedAt: started, isCommand });
  }
  return out;
}

/** Compact one-line summary for the 32px sticky AgentLiveStrip and narrow RailStrip. */
export function liveStripSummary(
  session: Session | undefined,
  fgTools: readonly ForegroundCommand[],
  now: number,
  turnPhaseText?: string,
): LiveStripSummary {
  if (!session) {
    return { contextTone: "normal", compacting: false, backgroundActive: 0, subagentsActive: 0, hasTelemetry: false };
  }
  const reading = overviewContextReading(session);
  const used = reading.used_tokens;
  const limit = reading.limit_tokens || undefined;
  const contextPercent = used != null && limit ? contextShare(used, limit) : undefined;
  const contextTone = contextPercent == null ? "normal" : contextPercent >= 90 ? "danger" : contextPercent >= 80 ? "warn" : "normal";
  const compacting = sessionContextCompacting(session);

  let foreground: LiveStripSummary["foreground"];
  const term = session.facets?.interactive_terminal;
  if (term) {
    foreground = { kind: "terminal", text: term.command || t("cockpit.need_terminal"), waiting: true };
  } else if (fgTools.length > 0) {
    const first = fgTools[0]!;
    foreground = { kind: "tool", text: first.label, startedAt: first.startedAt, waiting: false };
  } else if (stateOf(session) === "working") {
    const text = session.activity?.trim() || session.facets?.turn_thinking_preview?.trim() || turnPhaseText || t("lib-work-groups.in_progress");
    foreground = { kind: "working", text, startedAt: tsMs(session.activity_at) ?? undefined, waiting: false };
  } else {
    const wait = waitOf(session);
    if (wait) {
      const text = waitLine(wait, now);
      if (text) foreground = { kind: "waiting", text, waiting: true };
    }
  }

  const work = backgroundWork(session);
  const timer = sessionTimer(session) ? 1 : 0;
  const backgroundActive = (work?.tasks ?? 0) + (work?.workflows ?? 0) + timer;
  const subagentsActive = work?.subagents ?? 0;
  const endedBg = (session.background_ended?.length ?? 0) + (session.workflows?.filter((w) => !w.running).length ?? 0);
  const endedSub = (session.subagents?.filter((a) => !a.running).length ?? 0);
  const hasTelemetry = contextPercent != null || compacting || foreground != null
    || backgroundActive > 0 || endedBg > 0 || subagentsActive > 0 || endedSub > 0;

  return { contextPercent, contextTone, compacting, foreground, backgroundActive, subagentsActive, hasTelemetry };
}
