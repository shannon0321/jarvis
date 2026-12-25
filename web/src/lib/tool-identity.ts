import { PERSONA_SERVERS } from "./compatibility";
import { canonicalizeMcpToolName } from "./tool-registry";

/** The server part of mcp__<server>__<tool> ("mcp__<server>" alone for a server-wide request), else null. */
export function mcpServer(rawName?: string): string | null {
  const name = canonicalizeMcpToolName(rawName);
  if (!name?.startsWith("mcp__")) return null;
  const rest = name.slice(5);
  const i = rest.lastIndexOf("__");
  return i > 0 ? rest.slice(0, i) : rest || null;
}

/** Whether a tool is one of Persona's own MCP tools (mcp__persona__agent_read…). */
export function isPersonaTool(rawName?: string): boolean {
  const name = canonicalizeMcpToolName(rawName);
  const server = mcpServer(name);
  return server !== null && PERSONA_SERVERS.has(server.replace(/^plugin_/, "")) && name!.length > 5 + server.length + 2;
}
