// New Agent's model choice in the unified model panel (#5104, after Cindy's new-task composer: the user picks a model,
// the engine follows from it and stays visible): the chosen computer's launchers as the
// panel's providers, each led by its "Default" row (no model sent: the model settings' model where the launcher is
// theirs, else the launcher's own), the setup that runs now, what a pick puts in the form and what the pill says. Pure:
// views/NewAgentModel.tsx draws it, views/NewAgent.tsx holds the form.
import { t } from "../i18n";
import { modelSpeed } from "./model-speed";
import { agentId } from "./agent-kind";
import {
  cliEfforts, defaultDetail, defaultModel, effortChoices, followedBinding, launcherAgent, modelEffortChoices, modelName, takesEffort, typedModelOffered, type AgentModel, type LauncherModels,
  type UnavailableLauncher,
} from "./launcher-models";
import { launcherBlock, launcherWarning } from "./launcher-health";
import type { ModelBinding } from "./model-config";
import { cleanSetup, type PanelConfig, type PanelModel, type PanelProvider, type PanelState } from "./model-panel";
import { providerIdNote, providerTitle } from "./provider-names";
import { bindingSpeed, currentModelRow, modelLabel, type ModelList, type PillSetup } from "./session-models";
import type { Launcher } from "./types";

/** What the form holds for the model: `launcher` "" follows Model settings › New agent; `model` "" is the launcher's
 *  default (the model settings' model where the launcher is theirs); `effort` "" is the model's own. */
export interface ModelChoice {
  speed?: string;
  launcher: string;
  model: string;
  effort: string;
}

const usesNativeStartEffort = (list?: LauncherModels | null): boolean => list?.supports_start_effort === true;

function settingsEffort(choice: ModelChoice, followed: ModelBinding, list?: LauncherModels | null): string | undefined {
  return usesNativeStartEffort(list) && choice.launcher ? undefined : followed.effort;
}

/** The id of a launcher's "Default" row, which sends no model: Claude Code's own name for its default entry, which that
 *  row stands in for. A list whose default entry is a model of its own (Codex's) keeps that model as a row of its own, so
 *  a favorite or a recent setup of it is that model, never "no model". */
const DEFAULT_ROW = "default";

/** A list's model by an id it may stand for (its own id, or what an alias resolves to; a named model before the default
 *  entry standing for the same one). */
const listed = (list: LauncherModels | null | undefined, id: string): AgentModel | undefined => (id && list ? currentModelRow(list.models, id) : undefined);

/** A model's name for people: its list's name, else a short form of the id (a gateway's path without its vendor). */
export function modelTitle(list: LauncherModels | null | undefined, id: string): string {
  const m = listed(list, id);
  return m && m.id !== DEFAULT_ROW ? modelName(m) : modelLabel(id);
}

/** The model a default entry stands for, by the name the list gives it elsewhere (Claude Code's "Opus 5.5"), else a short
 *  form of its id. */
function resolvedTitle(models: AgentModel[], d: AgentModel): string {
  const twin = currentModelRow(models, d.resolved ?? d.id);
  return twin && twin !== d ? modelName(twin) : modelLabel(d.resolved ?? d.id);
}

/** What a launcher's Default row runs, by name ("" when nothing says): the launcher's own `--model` when it fixes it,
 *  else Model settings' model on their launcher, else what the default entry stands for, else the launcher's model when
 *  its list has no default entry. The Default row and the pill both say it. */
function defaultRuns(l: Launcher | undefined, list: LauncherModels | null | undefined, followed: ModelBinding): string {
  const d = list ? defaultModel(list.models) : undefined;
  if (list?.locked) return l?.model ? modelLabel(l.model) : "";
  if (followed.model && followed.model !== DEFAULT_ROW) return modelTitle(list, followed.model);
  if (d?.resolved && list) return resolvedTitle(list.models, d);
  if (d && d.id !== DEFAULT_ROW) return modelName(d);
  return l?.model && l.model !== DEFAULT_ROW ? modelLabel(l.model) : "";
}

export interface NewAgentPanelInput {
  launchers: Launcher[];
  listOf: (launcher: string) => ModelList;
  choice: ModelChoice;
  /** Model settings › New agent as it applies now; null: not followed (an older hub, or none set). */
  configured: ModelBinding | null;
  /** The launcher the start runs on ("" when the model settings run something that is not a launcher). */
  runs: string;
  /** The hub's `unavailable` for this computer (#8109): Persona-managed providers its own-service rule leaves out here,
   *  with why. Absent from an older hub. */
  unavailable?: UnavailableLauncher[];
}

export interface NewAgentPanel {
  providers: PanelProvider[];
  state: PanelState;
}

/**
 * The panel's data for New Agent: one provider per launcher of the computer in the hub's order (its engine from its
 * list, else what the launcher list says), its "Default" row first, then the other models of its list (a model typed
 * for this start that the list lacks at the end); a launcher that failed its check here (#1643) is listed with its rows
 * off and its reason, never hidden. The row lit is the model picked, else the Default row of the launcher that runs.
 * No Recommended group (a new task has none in Cindy).
 */
export function newAgentPanel({ launchers, listOf, choice, configured, runs, unavailable = [] }: NewAgentPanelInput): NewAgentPanel {
  const providers = launchers.map((l): PanelProvider => {
    const e = listOf(l.name);
    const list = e.list;
    const agent = launcherAgent(l.name, launchers, list);
    const followed = followedBinding(l.name, configured);
    const p: PanelProvider = { id: l.name, name: providerTitle(l), engine: agentId(agent), models: null, catalogOrder: list?.catalog_order, nativeStartEffort: usesNativeStartEffort(list) };
    p.defaultModel = l.model;
    p.isDefault = Boolean(configured?.provider === `launcher.${l.name}`);
    const idNote = providerIdNote(l);
    if (idNote) p.idNote = idNote;
    const block = launcherBlock(l);
    if (block) p.unavailable = block.reason;
    if (!block) p.launchWarning = launcherWarning(l.health);
    // a launcher that can't start here isn't asked for its list (its rows are off anyway): its Default row stands for it
    if (list === undefined && !e.error && !block && !p.launchWarning) {
      p.loading = true;
      return p;
    }
    // a list that couldn't be read says why, with Retry; the launcher still starts with its default, and Claude Code and
    // Codex still take a typed ID (the old picker's "Enter model ID…" beside the error)
    if (list === undefined && e.error) p.error = e.error;
    const own = cliEfforts(agent, l);
    const effortsOf = (m: AgentModel | undefined) => modelEffortChoices(list, m, own);
    const all = list?.models ?? [];
    const d = defaultModel(all);
    // Claude Code's `default` entry is folded into the Default row; a real model marked default stays a row of its own
    const folded = d?.id === DEFAULT_ROW ? d : undefined;
    const locked = list?.locked;
    // the Default row: what runs with no model sent, in its name (the model settings' model, the model the default entry
    // stands for, the launcher's own --model when it fixes it); a launcher that fixes it says why under it
    const runsModel = defaultRuns(l, list, followed);
    p.defaultModel = runsModel;
    const first: PanelModel = {
      id: DEFAULT_ROW,
      name: runsModel ? t("lib-launcher-models.default_named", { name: runsModel }) : t("lib-launcher-models.default"),
      efforts: effortChoices(list, "", followed, own),
      providerDefault: true,
      speeds: currentModelRow(all, followed.model || l.model)?.speeds,
    };
    const note = locked || folded?.description;
    if (note) first.description = note;
    const defaultEffort = settingsEffort(choice, followed, list) || d?.default_effort;
    if (defaultEffort) first.defaultEffort = defaultEffort;
    const resolved = (locked ? l.model : defaultDetail(all, followed) || l.model);
    if (resolved && resolved !== DEFAULT_ROW) first.resolved = resolved;
    const models: PanelModel[] = [first];
    // a launcher that fixes its own --model takes no pick of a model: its Default row alone
    const typed = typedModelOffered(agent, list);
    if (!locked) {
      for (const m of all) {
        if (m === folded) continue;
        const row: PanelModel = { id: m.id, name: modelName(m), efforts: effortsOf(m), speeds: m.speeds, family: m.family, secondary: m.secondary, series: m.series };
        if (m.description) row.description = m.description;
        if (m.resolved) row.resolved = m.resolved;
        if (m.aliases?.length) row.aliases = m.aliases;
        const defaultEffort = m.default_effort;
        if (defaultEffort) row.defaultEffort = defaultEffort;
        if (m.custom) row.custom = true;
        models.push(row);
      }
      if (typed && list !== null) p.typable = true;
      // the ID typed for this start, when the list doesn't name it (yet): its own row, so it is lit (not one the hub
      // remembers yet: no "Typed before", nothing to forget)
      if (p.typable && l.name === choice.launcher && choice.model && choice.model !== first.id && !listed(list, choice.model)) {
        models.push({ id: choice.model, name: choice.model, description: t("newagent.typed_now"), efforts: effortsOf(undefined) });
      }
    }
    p.models = models;
    return p;
  });
  // a provider left out on this computer (#8109: its own-service rule, where Claude Code is signed in) is listed off,
  // with why, after the ones that start here: the panel says it rather than leaving it missing
  for (const u of unavailable) {
    if (providers.some((p) => p.id === u.name)) continue;
    providers.push({ id: u.name, name: providerTitle(u), engine: agentId(u.agent || "claude"), models: null, unavailable: u.reason });
  }

  // the row lit: the model picked, else the launcher's Default row (which says what it runs)
  const followed = followedBinding(runs, configured);
  const list = listOf(runs).list;
  const inheritedEffort = settingsEffort(choice, followed, list);
  const state: PanelState = {
    current: runs ? cleanSetup({ provider: runs, model: choice.model || DEFAULT_ROW, effort: choice.effort || inheritedEffort, speed: modelSpeed(choice.speed) }) : null,
    recommended: [],
    starting: true,
  };
  if (!choice.effort && inheritedEffort && usesNativeStartEffort(list)) state.currentEffortDisplayOnly = true;

  return { providers, state };
}

/** What a pick puts in the form: the launcher and model (a provider's Default row is no model), the effort. */
export function formChoice(config: PanelConfig): ModelChoice {
  const speed = config.speed ?? (config.fast ? "fast" : undefined);
  return { launcher: config.provider, model: config.model === DEFAULT_ROW ? "" : config.model, effort: config.effort ?? "", ...(speed ? { speed } : {}) };
}

export function startSpeed(choice: ModelChoice, followed: ModelBinding, launcher?: Launcher, list?: LauncherModels | null) {
  const model = (!list?.locked && choice.model) || followed.model;
  const rows = list?.models ?? [];
  const speeds = currentModelRow(rows, model)?.speeds;
  const inherited = bindingSpeed(rows, model, followed.model, followed.speed) || launcher?.speed;
  const active = choice.speed || inherited;
  return {
    speeds, inherited, speed: choice.speed,
    blocked: Boolean(choice.speed && !speeds?.includes(choice.speed)),
    active: active && speeds?.includes(active) ? active : undefined,
  };
}

/** The pill: the engine and provider of the launcher that runs, the model it runs (its list's name for it), the effort
 *  it starts with (the one picked, else the model settings' on their launcher); `loading` while that launcher's list is
 *  read the first time, `failed` when that failed. */
export function newAgentPill(o: { launchers: Launcher[]; runs: string; list: ModelList; choice: ModelChoice; configured: ModelBinding | null; fallback: string }): PillSetup & { loading: boolean; failed: boolean } {
  const { runs, list: e, choice } = o;
  const list = e.list;
  const agent = launcherAgent(runs, o.launchers, list);
  const l = o.launchers.find((x) => x.name === runs);
  const followed = followedBinding(runs, o.configured);
  const d = list ? defaultModel(list.models) : undefined;
  // the model picked, else what the launcher's Default row runs; with nothing to say once the list is in, its default
  // entry's name or "Default model"
  const selectable = !list?.locked;
  const named = selectable && choice.model ? modelTitle(list, choice.model) : defaultRuns(l, list, followed);
  const model = !runs ? o.fallback : named || (list !== undefined ? (d ? modelName(d) : t("chat-modelpill.default_model")) : undefined);
  const engine = agentId(agent);
  const activeId = (selectable && choice.model) || followed.model || d?.id;
  const modelDefault = activeId ? listed(list, activeId)?.default_effort : d?.default_effort;
  const out: PillSetup & { loading: boolean; failed: boolean } = {
    engine,
    provider: l ? providerTitle(l) : runs,
    loading: list === undefined && Boolean(e.loading),
    failed: list === undefined && Boolean(e.error),
  };
  if (model) out.model = model;
  const speed = startSpeed(choice, followed, l, list);
  if (speed.speeds && speed.speeds.length > 1) out.speed = modelSpeed(speed.active) ?? "auto";
  const compact = (activeId ? listed(list, activeId) : d)?.compact_name;
  if (compact) out.compactModel = compact;
  const effort = takesEffort(list, cliEfforts(agent, l)) ? choice.effort || settingsEffort(choice, followed, list) || modelDefault : "";
  if (effort) out.effort = effort;
  return out;
}

/** Whether a choice made on one computer can stay on another (#5104, Cindy: a choice the target can't run falls back to
 *  its default): following the model settings always can; a launcher picked by hand only where that computer has it and
 *  can start it. */
export function choiceCarries(choice: ModelChoice, launchers: Launcher[]): boolean {
  if (!choice.launcher) return true;
  const l = launchers.find((x) => x.name === choice.launcher);
  return Boolean(l) && !launcherBlock(l);
}
