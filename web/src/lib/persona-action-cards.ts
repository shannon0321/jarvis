import { canonicalTool, PERSONA_SERVERS } from "./compatibility";
import { personaToolAddress, terminalPersonaCalls } from "./persona-tool-address";
import type { Item } from "./types";

export const collaborationTools = new Set(["a2a_create", "agent_create", "agent_start", "a2a_send", "agent_send", "interaction_answer"]);
export const scheduleTools = new Set(["schedule_followup", "schedule_cancel"]);
export const taskPlanTools = new Set(["task_plan"]);
const processTools = new Set([...collaborationTools, ...scheduleTools, ...taskPlanTools]);

/** Check a tool's address on the closed rail; presentation decodes encoded arguments when it opens. */
export function workProcessAddress(use: Item) {
  const direct = personaToolAddress(use);
  const mcp = use.facets?.tool?.mcp;
  if (mcp && PERSONA_SERVERS.has(mcp.server)) {
    const name = canonicalTool(mcp.tool.replace(/^a2a_(?=a2a_)/, ""));
    if (processTools.has(name)) {
      if (processTools.has(direct.name) && direct.name !== name) return;
      return { name, args: direct.args, terminal: false };
    }
  }
  if (processTools.has(direct.name)) return { ...direct, terminal: false };
  const calls = [...terminalPersonaCalls(use)];
  if (calls.length === 1 && processTools.has(calls[0].name)) return { name: calls[0].name, args: undefined, terminal: true };
}
