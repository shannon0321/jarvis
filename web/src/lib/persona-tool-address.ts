import { canonicalTool, PERSONA_SERVERS, PRODUCT } from "./compatibility";
import { describeTool } from "./tool-registry";
import type { Item } from "./types";

export const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null && !Array.isArray(value);

export const toolString = (value: unknown): string => typeof value === "string" ? value.trim() : "";

/** A call's arguments, which some runtimes record as JSON text. */
export function parseCallArgs(raw: unknown): Record<string, unknown> | undefined {
  if (isRecord(raw)) return raw;
  if (typeof raw === "string") {
    try {
      const decoded: unknown = JSON.parse(raw);
      if (isRecord(decoded)) return decoded;
    } catch { /* ignore malformed args */ }
  }
  return undefined;
}

const SCOPED_NAME = new RegExp(`^(?:mcp__(?:plugin_)?([^_]+)__|mcp_(${PRODUCT})_(?:[0-9a-f]{8,16}_)?|([^:/.]+)[:/.])(.+)$`);

function barePersonaToolName(rawName?: string): string {
  if (!rawName) return "";
  const name = rawName.trim().toLowerCase();
  const scoped = SCOPED_NAME.exec(name);
  if (!scoped) return canonicalTool(name);
  if (!PERSONA_SERVERS.has(scoped[1] ?? scoped[2] ?? scoped[3])) return "";
  return canonicalTool(scoped[4].replace(/^a2a_(?=a2a_)/, ""));
}

/** The direct or wrapped tool address, independent of how its arguments are encoded. A persona_call that calls nothing
 *  (it lists, loads or describes tools) is its own address. */
export function personaToolAddress(use: Item) {
  const inp = use.tool_input ?? {};
  const name = barePersonaToolName(use.tool_name);
  if (name === "persona_call" && inp.describe !== true && toolString(inp.name)) {
    return { name: barePersonaToolName(toolString(inp.name)), args: inp.arguments ?? inp.args };
  }
  if (name === "call_mcp_tool" && (inp.ServerName ?? inp.server_name) === "persona") {
    return {
      name: barePersonaToolName(toolString(inp.ToolName) || toolString(inp.tool_name) || toolString(inp.name)),
      args: inp.Arguments ?? inp.arguments ?? inp.args,
    };
  }
  return { name, args: inp };
}

/** A terminal transcript can contain several invocations. The detail renderer reads arguments only on expansion. */
export function* terminalPersonaCalls(use: Item) {
  const { command, cmd } = use.tool_input ?? {};
  const text = toolString(command) || toolString(cmd) || (Array.isArray(command) ? command.map(String).join(" ") : "");
  if (!text.includes(" tool ") || !describeTool(use.tool_name ?? "").isCommand) return;
  for (const match of text.matchAll(/(?:['"]?(?:[^\s'"]*\/)?(?:personad|persona-node)['"]?)\s+tool\s+([a-z][a-z0-9_]+)\b/g)) {
    yield { name: match[1], after: text.slice(match.index + match[0].length) };
  }
}
