// What an Agent is to its task. What it is called is its title in the sidebar (lib/agent-title.ts).
import { t } from "../i18n";
import { byTime } from "./times";
import type { TodoAgent } from "./todos";

export const agentKey = (a: Pick<TodoAgent, "machine_id" | "session_id">) => `${a.machine_id}/${a.session_id}`;

export const agentRole = ({ source }: Pick<TodoAgent, "source">) =>
  t(source === "leader" ? "cockpit.role_supervisor" : source === "spawned" ? "cockpit.role_collaborator" : "cockpit.role_worker");

/** What each Agent is to its task: the part it was given, else its role, a helper's with its number among them. */
export function agentPlace({ agents = [] }: { agents?: TodoAgent[] }): (agent: TodoAgent) => string {
  const helpers = agents.filter(({ source }) => source === "spawned").sort((a, b) => byTime(a.linked_at, b.linked_at)).map(agentKey);
  return (agent) => agent.assignment?.title?.trim() || (agent.source === "spawned" ? t("cockpit.role_collaborator_n", { number: helpers.indexOf(agentKey(agent)) + 1 }) : agentRole(agent));
}

/** The part it was given, else its role, and its computer: what stands under its title, and in a line about its task. */
export const agentLabel = (agent: Pick<TodoAgent, "source" | "assignment">, machine?: string) =>
  [agent.assignment?.title?.trim() || agentRole(agent), machine].filter(Boolean).join(" · ");
