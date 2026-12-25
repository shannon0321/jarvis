// "Change" in Settings › Models for a use that the page saves itself (what Agents start on, the small jobs, the main chat
// where it has no conversation yet): the shared model panel over what the model configuration offers that use, and the one
// patch that a pick saves. The rest of a use (its permission mode, following its category again) is its editor's, under
// Advanced.
import type { ModelProvider, ModelPurpose } from "./model-config";
import { providerAgent } from "./model-config";
import { chooseProvider, draftFor, effortOffered, modelPatch, permissionModesForProvider, providersFor } from "./model-config-execution";
import type { PanelConfig } from "./model-panel";
import { launcherOf } from "./model-uses";
import { formChoice, newAgentPanel, type NewAgentPanel } from "./new-agent-panel";
import type { ModelList } from "./session-models";

/** What the use may run on. */
export const providersForUse = (p: ModelPurpose, providers: ModelProvider[]): ModelProvider[] => providersFor(p, providers).filter((v) => launcherOf(v.id));

/** A direct connection has no program to ask for a list: the models saved with it. */
function savedList(v: ModelProvider | undefined): ModelList | undefined {
  if (v?.kind !== "api") return undefined;
  const models = v.models?.length ? v.models : v.model ? [{ id: v.model }] : [];
  return { list: { agent: providerAgent(v), models: models.map((m) => ({ ...m, name: ("name" in m && m.name) || m.id })) } };
}

/** The panel for a use, what it runs on now lit. `listOf`: a launcher's list as read. */
export function panelForUse(p: ModelPurpose, providers: ModelProvider[], listOf: (launcher: string) => ModelList): NewAgentPanel {
  const offered = providersForUse(p, providers), now = p.effective ?? {}, runs = launcherOf(now.provider);
  return newAgentPanel({
    launchers: offered.map((v) => ({ name: launcherOf(v.id), display_name: v.name, agent: providerAgent(v), model: v.model, harness: v.harness, permission_modes: v.permission_modes })),
    listOf: (name) => savedList(offered.find((v) => launcherOf(v.id) === name)) ?? listOf(name),
    choice: { launcher: runs, model: now.model ?? "", effort: now.effort ?? "" },
    configured: null,
    runs,
  });
}

/** What a pick saves: the provider, its model and level, and the permission mode that was set for the same provider. */
export function patchForUse(p: ModelPurpose, providers: ModelProvider[], config: PanelConfig): Record<string, string | number | null> {
  const to = formChoice(config), id = `launcher.${to.launcher}`;
  const chosen = providers.find((v) => v.id === id), now = providers.find((v) => v.id === p.effective?.provider);
  return modelPatch(p, { ...chooseProvider(draftFor(p), id), model: to.model, effort: to.effort },
    effortOffered(p, chosen, now, providers.some((v) => v.chat_effort === true)),
    permissionModesForProvider(p, chosen).length > 0);
}
