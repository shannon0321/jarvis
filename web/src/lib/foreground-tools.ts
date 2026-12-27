import { baseName } from "./format";
import { describeTool, isKindTitle } from "./tool-registry";
import { personaCall, pickSubject, toolWords } from "./turn-labels";
import { exchangeSteps, segments } from "./turn-segments";
import { commandText, itemFacets } from "./turn-upcast";
import type { Item, Session } from "./types";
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
