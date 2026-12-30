// The model panel's data for an Agent's chat (#5032), from what
// lib/session-models.ts read: the computer's launchers are the providers, each with its list, and the setup the session
// runs now; and what a pick sends. The session's own launcher may stage settings for its next turn. On a hub that switches a
// running Agent to another launcher (`launcher_switch`, #5035), a Claude Code Agent in a terminal may also pick another
// launcher of its engine: the pick is recorded and the next message carries it out (the agent restarts on that launcher
// and keeps the conversation). On a hub that also moves it to the other engine (`engine_switch`, #5054), a Claude Code or
// Codex Agent in a terminal may pick the other engine's launchers the same way: the next message starts that engine in
// the same terminal with a handoff of the conversation (the panel asks first, EngineSwitchDialog.tsx). Without it another
// engine needs a new conversation, and an agent that can't change its model while it runs (a Codex thread) keeps its
// effort and speed only. Loaded with the panel, not with the composer.
import { harnessCapabilities, sessionHarnessBehavior, stagesModelChange } from "./harness-capabilities";
import { t } from "../i18n";
import { advertisedSpeeds, serviceTierForSpeed, speedForServiceTier, type ModelSpeed } from "./model-speed";
import { sessionCan, stateOf } from "./format";
import { agentId, agentName } from "./agent-kind";
import { defaultModel, launcherAgent, modelName, typedModelOffered, type AgentModel, type LauncherModels } from "./launcher-models";
import { launcherBlock, launcherWarning } from "./launcher-health";
import { validModelId } from "./model-id";
import { cleanSetup, configSpeed, type PanelConfig, type PanelModel, type PanelProvider, type PanelState } from "./model-panel";
import { canQueueTerminalEffort, canSwitchModel, isCurrentModel, modelBusy, sessionLauncher } from "./model-switch";
import { launcherTitle, providerTitle } from "./provider-names";
import { effortTitle } from "./session-actions";
import { currentModelRow, modelLabel, namesEfforts, pendingEngine, rowEfforts, sessionEngine, sessionSwitches, type ModelList } from "./session-models";
import type { Launcher, Session } from "./types";

const hasFast = (s: Session) => Boolean(s.service_tiers?.some((x) => x.id === "priority"));

/** A row of the panel; `listed` false: the model the session runs, which its list doesn't name. */
function panelModel(m: AgentModel, current: boolean, s: Session, listed = true, authoritative = false): PanelModel {
  const out: PanelModel = { id: m.id, name: modelName(m), efforts: rowEfforts(m, listed, current, s, authoritative),
    family: m.family, secondary: m.secondary, series: m.series };
  if (m.description) out.description = m.description;
  if (m.resolved) out.resolved = m.resolved;
  if (m.aliases?.length) out.aliases = m.aliases;
  if (m.default_effort && (!current || s.effort || authoritative)) out.defaultEffort = m.default_effort;
  if (m.custom) out.custom = true;
  if (m.price) out.price = m.price;
  if (current) {
    const speeds = advertisedSpeeds(s.service_tiers);
    if (speeds.length > 1) out.speeds = speeds;
    if (hasFast(s)) out.fast = true;
  }
  if (current && s.context_window) out.context = s.context_window;
  if (current && stagesModelChange(s)) {
    if (out.efforts.length && (sessionSwitches(s).effort || canSwitchModel(s))) out.effortNote = t("chat-modelpanel.effort_next_turn");
    else if (s.state === "offline" || s.status === "offline") out.effortUnavailable = t("chat-modelpanel.effort_offline");
    else if (s.parent_thread_id) out.effortUnavailable = t("chat-modelpanel.effort_parent");
    else if (s.capabilities?.send === false) out.effortUnavailable = t("chat-modelpanel.effort_read_only");
    else if (s.capabilities?.model || s.source_kind === "codex_app_server" || s.space_kind === "codex_app") out.effortUnavailable = t("chat-modelpanel.effort_model_fixed");
    else out.effortUnavailable = t("chat-modelpanel.effort_terminal");
  } else if (current && canQueueTerminalEffort(s) && sessionSwitches(s).effort) {
    if (s.pending_effort && s.effort_change_failed) out.effortNote = t("chat-modelpanel.effort_change_failed", { effort: effortTitle(s.pending_effort) });
    else if (s.pending_effort) out.effortNote = t("chat-modelpanel.effort_pending_turn", { effort: effortTitle(s.pending_effort) });
    else if (modelBusy(s)) out.effortNote = t("chat-modelpanel.effort_next_turn");
  }
  return out;
}

interface SessionPanel {
  providers: PanelProvider[];
  state: PanelState;
}

/** The hub switches a running Agent to another launcher (#5035): the panel offers other launchers only on such a hub. */
export const LAUNCHER_SWITCH_FEATURE = "launcher_switch";

export interface PanelOptions {
  /** The hub has LAUNCHER_SWITCH_FEATURE. */
  switching?: boolean;
  /** The hub has ENGINE_SWITCH_FEATURE (lib/session-models.ts). */
  engineSwitch?: boolean;
  /** The engine each launcher runs, as the panel's providers say (a pick from a list not read yet still knows it). */
  engineOf?: (launcher: string) => string | undefined;
  /** Display-only advertised model for a newly launched session before `s.model` arrives; never used by `pickPlan`. */
  displayModel?: string;
}

/** The panel and its request use one decision. Only terminal peers predating both fields need inference. */
function canMoveTo(s: Session, engine: string, o: PanelOptions): boolean {
  if (s.assistant || s.is_subagent || s.archived || !sessionCan(s, "send") || stateOf(s) === "offline") return false;
  const { launcher_switch_policy: policy, engine_handoff_target: target } = harnessCapabilities(s);
  const same = engine === sessionEngine(s);
  if (same ? !o.switching : !o.engineSwitch) return false;
  if (s.source_kind && (s.source_kind !== "runtime" || !s.started_by_persona || !policy)) return false;
  if (policy !== undefined || target !== undefined) {
    return same ? Boolean(policy) && canSwitchModel(s) : engine === target;
  }
  const legacy = sessionHarnessBehavior(s);
  if (legacy.terminalModel) return canSwitchModel(s) && (same || engine === legacy.handoff);
  return !same && Boolean(s.pane_id) && engine === legacy.handoff;
}

/** The panel's providers and state for `s`: `launchers` the computer's (undefined before they are read), `listOf` what
 *  was read for each. The session's own launcher is always there, at its place in the list or first. */
export function sessionPanel(s: Session, launchers: Launcher[] | undefined, listOf: (launcher: string) => ModelList, o: PanelOptions = {}): SessionPanel {
  const own = sessionLauncher(s);
  const engine = sessionEngine(s);
  const modelSwitch = canSwitchModel(s);
  const all = launchers ?? [];
  const names = all.some((l) => l.name === own) ? all.map((l) => l.name) : [own, ...all.map((l) => l.name)];
  const ownList = listOf(own).list;
  const shownModel = s.model || o.displayModel;
  const row = currentModelRow(ownList?.models ?? [], shownModel);

  const providers = names.map((name): PanelProvider => {
    const e = listOf(name);
    const mine = name === own;
    const kind = mine ? engine : agentId(launcherAgent(name, all, e.list));
    // another launcher of the engine, on a hub that switches to it with the next message; or one of the other engine, on
    // a hub that moves the conversation there (#5054)
    const other = !mine && canMoveTo(s, kind, o);
    const launcher = all.find((l) => l.name === name);
    const defaultRow = currentModelRow(e.list?.models ?? [], launcher?.model) ?? defaultModel(e.list?.models ?? []);
    const defaultName = defaultRow ? (defaultRow.resolved ? modelLabel(defaultRow.resolved) : modelName(defaultRow)) : launcher?.model ? modelLabel(launcher.model) : undefined;
    // called as the computer's list calls it: a wrapper's own catalogue can carry its engine's name, and two would be alike
    const p: PanelProvider = { id: name, name: launcher ? providerTitle(launcher) : e.list?.display_name || name, engine: kind, models: null, defaultModel: defaultName, status: launcherBlock(launcher)?.reason, launchWarning: launcherWarning(launcher?.health), catalogOrder: e.list?.catalog_order };
    // the session's own provider is called what its row calls it (#8142)
    if (mine && s.agent_label) p.engineLabel = s.agent_label;
    if (e.list === undefined) {
      if (e.error) p.error = e.error;
      else p.loading = true;
      // the model it runs stays there while its list is read or couldn't be: its flyout (effort, Fast, ultracode) works
      // as the old popover's tabs did with no list
      if (mine && shownModel) p.models = [panelModel({ id: shownModel, name: modelLabel(shownModel) }, true, s, false)];
    } else {
      const listed = e.list?.models ?? [];
      const authoritative = namesEfforts(e.list);
      let models = listed.map((m) => panelModel(m, mine && m === row, s, true, authoritative));
      // a launcher that fixes its own --model takes no model with a switch: its default entry, only
      if (other && e.list?.locked) models = models.filter((m) => m.id === defaultModel(e.list?.models ?? [])?.id);
      // the model it runs, when the list doesn't name it (a list that couldn't be read, an older hub, a model it lacks)
      if (mine && !row && shownModel) models.push(panelModel({ id: shownModel, name: modelLabel(shownModel) }, true, s, false));
      p.models = models;
    }
    if (other) {
      if (typedModelOffered(kind, e.list)) p.typable = true;
    } else if (!mine) {
      p.unavailable = kind === engine ? t("chat-modelpanel.other_provider") : t("chat-modelpanel.other_engine", { from: agentName(engine, s.agent_label), to: agentName(kind) });
    } else if (!modelSwitch) {
      p.unavailable = t("chat-modelpanel.model_fixed", { agent: agentName(engine, s.agent_label) });
    } else {
      if (e.list?.locked) p.locked = t("composer.locked");
      if (typedModelOffered(engine, e.list)) p.typable = true;
    }
    return p;
  });

  const model = row?.id ?? shownModel;
  const shownEffort = s.pending_effort && !s.effort_change_failed ? s.pending_effort : (s.effort || (ownList?.catalog_order ? row?.default_effort : undefined));
  const activeSpeed = speedForServiceTier(s.service_tier);
  const state: PanelState = {
    current: model ? cleanSetup({ provider: own, model, effort: shownEffort, speed: activeSpeed === "standard" ? undefined : activeSpeed }) : null,
    // the models that switch at once: the session's own launcher's
    recommended: modelSwitch ? [own] : [],
  };
  const ps = s.pending_switch;
  if (ps?.launcher && (ps.launcher !== own || stagesModelChange(s) && (ps.model || ps.effort))) {
    const pendingModel = ps.launcher === own ? shownModel : defaultModel(listOf(ps.launcher).list?.models ?? [])?.id;
    state.pending = cleanSetup({ provider: ps.launcher, model: ps.model || pendingModel || "", effort: ps.effort });
    if (pendingEngine(s)) {
      state.note = t("chat-modelpanel.engine_note");
    } else if (ps.launcher !== own) {
      const provider = providers.find((p) => p.id === ps.launcher)?.name ?? launcherTitle(ps.launcher, all);
      state.note = t("chat-modelpanel.pending_note", { provider });
    } else {
      state.note = t("chat-modelpanel.settings_next_turn");
      state.noteTone = "info";
    }
  }
  const busy = modelSwitch ? modelBusy(s) : "";
  if (busy) state.busy = busy;
  return { providers, state };
}

/** One POST …/modes of a pick. `launcher`: a switch to another launcher with the user's next message (#5035), or the
 *  session's own to drop one that waits; `from` the launcher the session runs on as the panel saw it. */
export type ModeStep = { model: string; effort?: string } | { effort: string } | { service_tier: string } | { launcher: string; from: string; model?: string; effort?: string };

/** What applying `config` sends, in order. On the session's own launcher: a switch that waits is dropped first, then the
 *  model (the efforts a model takes depend on it), then the effort, then the speed; each only when it differs from the
 *  session's. On another launcher of the engine (a hub with the switch), or of the other engine (a hub that moves the
 *  conversation there, #5054): one request recording the switch, with the model unless it is that launcher's default
 *  entry, and the effort when the setup has one. null: it can't be applied here (another launcher without the switch,
 *  another engine without its switch, a model this agent can't switch to while it runs, an ID the hub would refuse). An
 *  normalized model and its effort can be applied atomically. `listOf`: each launcher's list as read. */
export function pickPlan(s: Session, config: PanelConfig, listOf: (launcher: string) => LauncherModels | null | undefined, o: PanelOptions = {}): ModeStep[] | null {
  const own = sessionLauncher(s);
  if (config.provider !== own) return switchPlan(s, config, listOf(config.provider), o);
  const models = listOf(own)?.models ?? [];
  const row = currentModelRow(models, config.model);
  const current = currentModelRow(models, s.model);
  const staged = stagesModelChange(s);
  const same = row ? row === current || (!current || !staged) && isCurrentModel(row, s.model) : config.model === s.model;
  if (!same && (!canSwitchModel(s) || listOf(own)?.locked || (!row && !validModelId(config.model)))) return null;
  const steps: ModeStep[] = [];
  const effort = config.effort || (harnessCapabilities(s).effort_display_only ? row?.default_effort : undefined);
  const effortChanged = Boolean(effort) && (s.pending_effort ? (effort !== s.pending_effort || Boolean(s.effort_change_failed)) : effort !== s.effort);
  const pending = s.pending_switch;
  if (pending?.launcher && (pending.launcher !== own || same && !effortChanged)) steps.push({ launcher: own, from: own });
  if (!same && (staged || Boolean(row?.family))) {
    if (pending?.launcher !== own || pending.model !== config.model || pending.effort !== effort) {
      steps.push({ model: config.model, ...(effort ? { effort } : {}) });
    }
  } else {
    if (!same) steps.push({ model: config.model });
    if (effortChanged && effort) steps.push({ effort });
  }
  // A saved setup without a speed is Standard, including copies from before the speed field.
  const speed = speedStep(s, configSpeed(config) ?? "standard");
  if (speed) steps.push(speed);
  return steps;
}

/** The engine launcher `name` runs: what the panel's providers say, else its list's agent; undefined when neither knows. */
export function launcherEngine(name: string, list: LauncherModels | null | undefined, o: PanelOptions): string | undefined {
  return o.engineOf?.(name) || (list?.agent ? agentId(list.agent) : undefined);
}

/** A pick on another launcher: the switch the next message carries out; nothing when that very switch waits already. */
function switchPlan(s: Session, config: PanelConfig, list: LauncherModels | null | undefined, o: PanelOptions): ModeStep[] | null {
  const kind = launcherEngine(config.provider, list, o) ?? sessionEngine(s);
  if (!canMoveTo(s, kind, o)) return null;
  const row = list?.models.find((m) => m.id === config.model);
  if (!row && !validModelId(config.model)) return null;
  const model = row?.default && (!row.explicit_only || list?.locked) ? undefined : config.model;
  if (model && list?.locked) return null;
  const step: { launcher: string; from: string; model?: string; effort?: string } = { launcher: config.provider, from: sessionLauncher(s) };
  if (model) step.model = model;
  if (config.effort) step.effort = config.effort;
  const ps = s.pending_switch;
  if (ps && ps.launcher === step.launcher && (ps.model || undefined) === step.model && (ps.effort || undefined) === step.effort) return [];
  return [step];
}

/** The speed a setup asks for (Codex's service tier): only where the thread has a Fast speed, and (a pick) only when it
 *  changes. `always`: the flyout's switch, sent whatever the session says: the session learns a speed only from the push
 *  after the agent took it, so Fast on and straight back off must send the second tap too. */
export function speedStep(s: Session, value: ModelSpeed | boolean | undefined, always = false): ModeStep | undefined {
  const speed = typeof value === "boolean" ? value ? "fast" : "standard" : value;
  const supported = advertisedSpeeds(s.service_tiers);
  if (!speed || supported.length < 2 || !supported.includes(speed)) return undefined;
  const tier = serviceTierForSpeed(speed);
  return always || tier !== (s.service_tier ?? "default") ? { service_tier: tier } : undefined;
}
