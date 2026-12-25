// Who works with which model, in words a person has, from the model configuration: what the Agents of tasks run on is one
// line for each setup, with the kinds of work behind it, not one for each name the main chat dispatches by.
import { t } from "../i18n";
import type { ModelBinding, ModelTier } from "./model-config";

/** The model configuration's uses that the page leads with. */
export const USE = { main: "assistant.main", chats: "assistant", agents: "agent.new", small: "kb" } as const;

/** What somebody works with, in words: whose program it is, the model by its name, the level. */
export interface ShownSetup {
  /** The maker's program for its mark; "" for a connection that needs none. */
  engine: string;
  engineLabel?: string;
  model: string;
  effort?: string;
  /** Whose account, where another line would read the same. */
  via?: string;
  /** Nothing was picked: `model` says so. */
  unset?: boolean;
}

/** A setup as read from its ids, with whom it signs in as: two launchers of one account are the same thing to a person. */
export interface ReadSetup extends ShownSetup {
  account: string;
}

export interface AgentSetup extends ReadSetup {
  key: string;
  /** The kinds of work that run on it. */
  kinds: string[];
  /** What names no kind runs on it too. */
  isDefault: boolean;
}

const SUPERVISOR = "supervisor-";

/** The launcher of a model provider's id, "" for none. */
export const launcherOf = (provider = ""): string => (provider.startsWith("launcher.") ? provider.slice("launcher.".length) : "");

/** What a kind of work is called: its title, else its description up to the first bracket or colon; never its bare id. */
export function kindTitle(tier: ModelTier): string {
  const words = tier.title?.trim() || (tier.description ?? "").split(/[(（:：]/u, 1)[0].trim();
  return words || tier.name.replace(/[-_]+/g, " ");
}

/** The tiers by what they run on, as a person reads it. Whoever supervises a kind of work (`supervisor-<tier>`, the hub's
 *  rule) is only named where that is another setup than the work's own. */
export function agentSetups(tiers: readonly ModelTier[], fallback: ModelBinding | undefined, read: (launcher: string, model: string, effort: string) => ReadSetup): AgentSetup[] {
  const named = new Map(tiers.map((tier) => [tier.name, tier]));
  const out = new Map<string, AgentSetup>();
  const setupOf = (launcher: string, model = "", effort = "") => {
    const shown = read(launcher, model, effort), key = JSON.stringify([shown.account, shown.model, shown.effort ?? ""]);
    const setup = out.get(key) ?? { ...shown, key, kinds: [], isDefault: false };
    out.set(key, setup);
    return setup;
  };
  for (const tier of tiers) {
    const work = tier.name.startsWith(SUPERVISOR) ? named.get(tier.name.slice(SUPERVISOR.length)) : undefined;
    const setup = setupOf(tier.launcher, tier.model, tier.effort);
    if (work && setup === setupOf(work.launcher, work.model, work.effort)) continue;
    const kind = work && !tier.title?.trim() ? t("settings-models.supervises", { kind: kindTitle(work) }) : kindTitle(tier);
    if (!setup.kinds.includes(kind)) setup.kinds.push(kind);
  }
  const launcher = launcherOf(fallback?.provider);
  if (launcher) setupOf(launcher, fallback?.model, fallback?.effort).isDefault = true;
  return [...out.values()].filter((s) => s.kinds.length || s.isDefault).sort((a, b) => b.kinds.length - a.kinds.length || Number(b.isDefault) - Number(a.isDefault));
}

/** Two setups that read the same. */
export const readsSame = (a: ShownSetup, b: ShownSetup): boolean => a.engine === b.engine && a.model === b.model && (a.effort ?? "") === (b.effort ?? "");
