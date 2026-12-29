// A Persona conversation's own controls (the app's AssistantTopBar): what "Copy info" copies, and the picks of its model
// pill kept in this page (views/chat/ModelPill.tsx, #5033). On a hub with `assistant_model_pick` a conversation's pick is
// kept on the hub (`model_pick`) and nothing here is used for it. On an older hub a pick holds for that conversation's next
// messages, sent as `launcher` / `model` with each (POST …/messages), and the hub resumes the conversation on it; it lasts
// for this page's life, like the app's `assistantLaunchers`. The new-conversation page has its own pick under
// NEW_CONVERSATION (launcher, model and effort), sent with POST /assistant/conversations.
import { serviceTierForSpeed } from "./model-speed";
import { DEFAULT_AGENT_LAUNCHER } from "./harness-capabilities";
import { useSyncExternalStore } from "react";
import { t } from "../i18n";
import { explicitLauncherModel } from "./compatibility";
import type { Launcher } from "./types";
import { modelName } from "./launcher-models";
import { chosenManager, onManagerChoice } from "./manager-choice";

export const NEW_CONVERSATION = "new";

/** A launcher as GET /machines/{mid}/launchers lists it (the fields the assistant needs). */
export interface AssistantLauncher {
  speed?: string;
  health?: Launcher["health"];
  name: string;
  harness?: Launcher["harness"];
  /** A Persona-managed provider's name for people (lib/provider-names.ts). */
  display_name?: string;
  model?: string;
  agent?: string;
  agent_type?: string;
  base_url?: string;
  assistant?: boolean;
  source?: string;
}

/** Whether the assistant's launcher list offers name. A list not loaded yet (null) offers everything: nothing is dropped
 *  on a guess. A loaded list, empty included, offers only its entries and plain claude: a pick it doesn't offer would be
 *  refused, and a conversation left on one moves to the main chat's. */
export function launcherOffered(list: AssistantLauncher[] | null | undefined, name?: string): boolean {
  return !name || name === DEFAULT_AGENT_LAUNCHER || !list || list.some((l) => l.name === name);
}

/**
 * The launcher a conversation's next message uses (AssistantTopBar.launcher): the main conversation follows Settings › Assistant
 * (the hub resumes it there) unless picked here; a side one keeps its own; the new-conversation page the default.
 */
export function effectiveLauncher(o: { isNew?: boolean; isMain?: boolean; picked?: string; session?: string; config?: string }): string {
  if (o.isNew) return o.picked || o.config || DEFAULT_AGENT_LAUNCHER;
  if (o.isMain) return o.picked || o.config || o.session || DEFAULT_AGENT_LAUNCHER;
  return o.picked || o.session || o.config || DEFAULT_AGENT_LAUNCHER;
}

/** The model a launcher names, shortened (Fmt.model): the last path part, with raw GPT ids made readable. */
export function shortModel(model?: string): string {
  const explicit = explicitLauncherModel(model);
  return modelName({ id: explicit ? explicit.split("/").pop() ?? explicit : "" });
}

/** What "Copy info" copies (AssistantCopyText.info): enough for another agent, or a terminal, to find the conversation.
 *  resume is the command of the CLI the conversation runs in (format.ts resumeCommand); without one the line is left out. */
export function assistantInfoText(o: { title?: string; isMain: boolean; sessionId: string; machine: string; machineId: string; cwd: string; launcher: string; model?: string; resume: string }): string {
  const name = [o.isMain ? t("lib-assistant-chat.main_chat") : "", o.title ? t("lib-assistant-chat.quoted_title", { title: o.title }) : ""].filter(Boolean).join(" ");
  const machine = o.machine && o.machine !== o.machineId ? t("lib-assistant-chat.machine_with_id", { machine: o.machine, id: o.machineId }) : o.machineId;
  return [
    name ? t("lib-assistant-chat.info_title_named", { name }) : t("lib-assistant-chat.info_title"),
    t("lib-assistant-chat.info_session", { id: o.sessionId }),
    t("lib-assistant-chat.info_machine", { machine }),
    t("lib-assistant-chat.info_cwd", { cwd: o.cwd }),
    o.model ? t("lib-assistant-chat.info_launcher_model", { launcher: o.launcher, model: o.model }) : t("lib-assistant-chat.info_launcher", { launcher: o.launcher }),
    ...(o.resume ? [t("lib-assistant-chat.info_resume", { command: o.resume })] : []),
  ].join("\n");
}

const picks = new Map<string, string>();
/** The model picked for the next messages, with the launcher pick (`pickedModel`); absent: the launcher's default. */
const models = new Map<string, string>();
const listeners = new Set<() => void>();

export function conversationKey(mid: string, sid: string) {
  return `${mid}/${sid}`;
}

/** Whose draft the box that starts a main conversation holds (views/PersonaAssistant.tsx Starter): the shown assistant's. */
export function newMainDraft() {
  const manager = chosenManager();
  return manager ? `persona-new:${manager}` : "persona-new";
}

/** This conversation's pick, if any (key: conversationKey, or NEW_CONVERSATION). */
export function pickedLauncher(key: string): string | undefined {
  return picks.get(key);
}

export function pickLauncher(key: string, name: string | undefined) {
  if (name) picks.set(key, name);
  else picks.delete(key);
  models.delete(key); // another launcher: back to its default model
  listeners.forEach((l) => l());
}

/** The model picked for key, if any. */
export function pickedModel(key: string): string | undefined {
  return models.get(key);
}

/** Pick a model for key (undefined: the launcher's default); the launcher pick stays. */
export function pickModel(key: string, model: string | undefined) {
  if (model) models.set(key, model);
  else models.delete(key);
  listeners.forEach((l) => l());
}

export function usePickedModel(key: string): string | undefined {
  return useSyncExternalStore(subscribe, () => models.get(key), () => models.get(key));
}

/** The reasoning effort picked for key (the new-conversation page's, sent with its start); absent: the default's. */
const efforts = new Map<string, string>();

export function pickedEffort(key: string): string | undefined {
  return efforts.get(key);
}

export function pickEffort(key: string, effort: string | undefined) {
  if (effort) efforts.set(key, effort);
  else efforts.delete(key);
  listeners.forEach((l) => l());
}

export function usePickedEffort(key: string): string | undefined {
  return useSyncExternalStore(subscribe, () => efforts.get(key), () => efforts.get(key));
}

/** The draft inherits until the user chooses a native service tier. */
let startTier: string | undefined;

export function pickedFast(): boolean {
  return startTier === serviceTierForSpeed("fast");
}

export function pickedServiceTier() {
  return startTier;
}

export function pickServiceTier(tier?: string) {
  startTier = tier;
  listeners.forEach((l) => l());
}

export function pickFast(on?: boolean) {
  pickServiceTier(on === undefined ? undefined : serviceTierForSpeed(on ? "fast" : "standard"));
}

export function usePickedServiceTier() {
  return useSyncExternalStore(subscribe, pickedServiceTier, pickedServiceTier);
}

// What was picked for one assistant's new conversation came from its catalog: none of it goes to another, even with no pill mounted.
onManagerChoice(() => dropPick(NEW_CONVERSATION));

/** Drop key's whole pick, launcher, model, effort and speed together: none of it outlives the others (the
 *  new-conversation page's would go with the start, and a hub that keeps picks would keep what nobody chose). */
export function dropPick(key: string) {
  picks.delete(key);
  models.delete(key);
  efforts.delete(key);
  if (key === NEW_CONVERSATION) startTier = undefined;
  listeners.forEach((l) => l());
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => {
    listeners.delete(l);
  };
}

export function usePickedLauncher(key: string): string | undefined {
  return useSyncExternalStore(subscribe, () => picks.get(key), () => picks.get(key));
}
