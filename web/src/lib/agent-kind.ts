// Which agent a row, a header or a launcher is: the `agent` string the node reports (herdr's own name for the program in
// the pane, a runtime's id, "" for Claude Code) turned into one of the kinds that have a mark (ui/AgentMark.tsx), or
// left as it is for any other. Nothing here decides what the mark looks like.
import { t } from "../i18n";
import type { Session } from "./types";

const NAMED_AGENTS = ["claude", "codex"] as const;
/** The agents whose own mark is drawn (ui/AgentMark.tsx). */
export const MARKED_AGENTS = [...NAMED_AGENTS, "agy"] as const;
export type MarkedAgent = (typeof MARKED_AGENTS)[number];

/** Other names for the same program (the CLI's binary, the product's own name), by the lowercased `agent` string with
 *  its spaces, dots, dashes and underscores left out ("claude-code", "Claude Code" → claudecode). */
const ALIASES: Record<string, string> = {
  claudecode: "claude",
  codexcli: "codex",
};

// Alternate product and CLI ids for the artwork. Engine and provider IDs still key filters and launchers.
const MARK_ALIASES: Record<string, MarkedAgent> = {
  antigravity: "agy",
  antigravitycli: "agy",
  googleantigravity: "agy",
};

const agentKey = (id: string) => id.replace(/[\s._-]/g, "");

/** The agent a reported `agent` string names: lowercase, aliases folded in, "" (Claude Code reports nothing) is Claude. */
export function agentId(raw: string | undefined | null): string {
  const id = (raw ?? "").trim().toLowerCase();
  return ALIASES[agentKey(id)] ?? (id || "claude");
}

export function isMarked(id: string): id is MarkedAgent {
  return (MARKED_AGENTS as readonly string[]).includes(id);
}

/** The agent whose mark is drawn: the reported one, else the one its name says when the app has that mark (a runtime's
 *  provider named "Antigravity", #8142). */
export function markId(raw: string | undefined | null, label?: string): string {
  const id = brandedId(agentId(raw));
  if (isMarked(id)) return id;
  const product = label?.split("·", 1)[0]?.trim();
  const named = product ? brandedId(agentId(product)) : "";
  return isMarked(named) ? named : id;
}

function brandedId(id: string): string {
  const key = agentKey(id);
  return Object.hasOwn(MARK_ALIASES, key) ? MARK_ALIASES[key] : id;
}

/** The terminal command that resumes a session of this agent, without the id: "" for an agent with none of its own (agy,
 *  another runtime's). The codex sources count as Codex's whatever `agent` says. */
const RESUME_COMMANDS: Record<string, string> = { claude: "claude --resume", codex: "codex resume" };
const CODEX_SOURCES = new Set(["codex_app_server", "codex_history"]);
export function resumeProgram(s: Pick<Session, "agent" | "source_kind">): string {
  if (CODEX_SOURCES.has(s.source_kind ?? "")) return RESUME_COMMANDS.codex;
  return RESUME_COMMANDS[agentId(s.agent)] ?? "";
}

/** What the agent is called: the product's name for the ones the app knows, else the runtime's own label, else the string as reported. */
export function agentName(raw: string | undefined | null, label?: string): string {
  if (raw === "agy") return label?.trim() || t("agent-mark.agy");
  if (raw === "unknown") return label?.trim() || t("agent-mark.unknown");
  const id = agentId(raw);
  if ((NAMED_AGENTS as readonly string[]).includes(id)) return t(`agent-mark.${id}`); // spec/fixtures/agent-names
  return label?.trim() || (raw ?? "").trim() || t("agent-mark.unknown");
}

/** Display name for a non-default agent on an interaction card (empty when unnamed or default Claude). */
export function interactionAgentName(raw: string | undefined | null, label?: string): string {
  return raw && raw !== "claude" ? agentName(raw, label) : "";
}

/** A space row keeps the reported label next to the tab and omits the default agent. */
export function spaceAgentName({ agent, agent_label }: Session): string {
  if (!agent || agent === "claude") return "";
  return agent_label || (agent === "codex" ? t("agent-mark.codex") : agent);
}

/** A cached transcript can outlive the row that supplied its engine. */
export function sessionIDEngine(sid?: string): string | undefined {
  const prefix = sid?.split("-", 1)[0];
  switch (prefix) {
    case "c0de":
    case "codex": return "codex";
    case "agy": return "agy";
    case "claude": return "claude";
    default: return undefined;
  }
}

/** A native Codex source identifies its engine. A cached row can also identify it by its session namespace. */
export function sessionAgent(s: Pick<Session, "agent" | "agent_label" | "source_kind" | "agent_surface"> &
  Partial<Pick<Session, "session_id" | "archived" | "read_only_reason">>): { agent: string; label?: string; surface?: AgentSurface } {
  const codex = s.source_kind === "codex_app_server" || s.source_kind === "codex_history";
  const prefix = sessionIDEngine(s.session_id);
  const agent = codex ? "codex" : s.agent || prefix || (s.archived || s.read_only_reason ? "unknown" : "");
  const surface = agentSurface(s.agent_surface) ?? (prefix === agent ? "cli" : undefined);
  return { agent, label: s.agent_label, surface };
}

/** What a session's agent is called (agentName): "Claude Code", "Codex", else a runtime provider's label. */
export function sessionAgentName(s: Parameters<typeof sessionAgent>[0]): string {
  const { agent, label } = sessionAgent(s);
  return agentName(agent, label);
}

/** The client an agent runs in (the node's `agent_surface`, #6390): its desktop app, or its command line in a terminal. */
export type AgentSurface = "desktop" | "cli";

/** A reported surface the app knows, else none: an older node, an SDK, a runtime say nothing. */
export function agentSurface(raw: string | undefined | null): AgentSurface | undefined {
  return raw === "desktop" || raw === "cli" ? raw : undefined;
}

/** The letter drawn for an agent with no mark of its own: the first letter or digit of its name, upper case. */
export function agentLetter(name: string): string {
  const first = Array.from(name.trim()).find((c) => /[\p{L}\p{N}]/u.test(c));
  return first ? first.toUpperCase() : "?";
}

/** Codex exports a child thread identity separately from its displayed row ID. */
export function codexChildThread(session: Session): string | undefined {
  return sessionAgent(session).agent === "codex" ? session.source_thread_id : undefined;
}
