// The model panel of a Persona chat (#5033) and its levels of thinking, loaded on the first press of either
// (conversation-model.tsx useAssistantModel): the shared panel (ui/model-panel, scope "assistant") fed with the assistant
// computer's providers (lib/assistant-panel.ts), a strip on top saying whether the chat follows the default or has its
// own pick, with the way back. On a hub that keeps picks a pick is PUT for the conversation (it holds from the next
// message, on every device), drawn at once and put back with the hub's words if it says no; following the default again
// is a DELETE. An older hub: the pick lasts for this page and goes with each message, as before. The new-conversation
// page: the pick goes with the conversation's start.
import { useMemo, useRef, useState } from "react";
import { t } from "../../i18n";
import { api, ApiError, errorText, sessionPath } from "../../lib/api";
import { assistantPickKey, assistantSetup, assistantSpeedMatches, ASSISTANT_START_SERVICE_TIER_FEATURE, type AssistantChat, type AssistantSetup } from "../../lib/assistant-models";
import { assistantPanel, assistantPickOf } from "../../lib/assistant-panel";
import { pickEffort, pickFast, pickLauncher, pickModel, pickedServiceTier, pickServiceTier } from "../../lib/assistant-chat";
import { conversationModelPath, dropConversationPick } from "../../lib/assistant-pick";
import { modelSpeed, serviceTierForSpeed, speedForServiceTier, startSpeedOptions } from "../../lib/model-speed";
import { useChosenManager } from "../../lib/manager-choice";
import { configSpeed, type PanelConfig } from "../../lib/model-panel";
import { usePanelQuotas } from "../../lib/panel-quotas";
import { TYPED_MODELS_FEATURE } from "../../lib/model-id";
import { providerTitle } from "../../lib/provider-names";
import { speedStep } from "../../lib/session-panel";
import { assistantLaunchers, currentModelRow, forgetModel, modelList, readModels, useModelLists } from "../../lib/session-models";
import { getSession, hubHas, refreshAssistant, upsertSession, useStore } from "../../lib/store";
import type { ModelPick, Session } from "../../lib/types";
import { Button, Dialog, toast } from "../../ui/atoms";
import { SpeedPicker } from "../../ui/SpeedPicker";
import { ModelPanel, type ModelPanelProps } from "../../ui/model-panel/ModelPanel";
import { ASSISTANT_SEGMENTS_FEATURE, assistantSwitchNeeded, prepareConversationSwitch, submitConversationSwitch, type ConversationSwitchRequest } from "../../lib/conversation-switch";
import { LevelMenu } from "./LevelMenu";
import { setServiceTier } from "./SessionDialogs";
import { SessionSpeedPicker, sessionSpeedOptions } from "./SessionSpeedPicker";

/** PUT …/model {launcher, model?, effort?, machine_id}: kept for the conversation. Drawn at once; put back, with the hub's
 *  words (out of the computer's scope, gone, another engine than the chat runs, can't run assistant chats…), if it says
 *  no. */
async function keepPick(s: Session, pick: ModelPick): Promise<boolean> {
  const before = s.model_pick;
  upsertSession({ ...s, model_pick: pick });
  try {
    await api(conversationModelPath(s), { method: "PUT", json: { ...pick, machine_id: s.machine_id } });
    return true;
  } catch (e) {
    upsertSession({ ...(getSession(s.machine_id, s.session_id) ?? s), model_pick: before });
    toast(t("chat-sessiondialogs.change_failed", { error: errorText(e) }), "error");
    return false;
  }
}

/** POST …/modes {effort} on an older hub (what the effort chip did): drawn at once, put back if it fails. */
async function setEffort(s: Session, effort: string): Promise<boolean> {
  const before = s.effort;
  upsertSession({ ...s, effort });
  try {
    await api(`${sessionPath(s.machine_id, s.session_id)}/modes`, { method: "POST", json: { effort } });
    return true;
  } catch (e) {
    upsertSession({ ...(getSession(s.machine_id, s.session_id) ?? s), effort: before });
    toast(t("chat-sessiondialogs.change_failed", { error: errorText(e) }), "error");
    return false;
  }
}

/** The strip on top: where the setup comes from and, for a pick, the way back. */
function PickStrip({ chat, setup, named, onBack }: { chat: AssistantChat; setup: AssistantSetup; named: string; onBack?: () => void }) {
  const text = !chat.session
    ? t("chat-modelpill.header_new", { setup: named })
    : setup.source === "pick"
      ? t(chat.kept ? "chat-modelpill.header_picked" : "chat-modelpill.header_picked_page", { setup: named })
      : setup.source === "default"
        ? t("chat-modelpill.header_default", { setup: named })
        : t("chat-modelpill.header_own", { setup: named });
  // the main chat and the new one go back to the default; another chat's pick is undone (it then keeps what it runs)
  const back = chat.session && !(chat.followsDefault ?? chat.isMain) ? t("chat-modelpill.undo_pick") : t("chat-modelpill.follow_default");
  return (
    <div data-pick-strip={setup.source} className="flex min-w-0 items-baseline gap-2 border-b border-line px-3.5 py-2 text-[12px] leading-[1.45] text-ink-2">
      <span className="min-w-0 flex-1 break-words">{text}</span>
      {setup.source === "pick" && onBack && (
        <button type="button" onClick={onBack} className="shrink-0 font-medium whitespace-nowrap text-accent-ink hover:underline">
          {back}
        </button>
      )}
    </div>
  );
}

interface ChoiceProps {
  chat: AssistantChat;
  mid: string;
  anchor: HTMLElement;
  onClose: () => void;
}

/** What a Persona chat can run on, and what a choice sends or keeps. */
function useAssistantChoices({ chat, mid, onClose }: Omit<ChoiceProps, "anchor">) {
  const version = useModelLists();
  const canSwitch = useStore((s) => hubHas(s.features, ASSISTANT_SEGMENTS_FEATURE));
  const [switchPick, setSwitchPick] = useState<ModelPick | null>(null);
  const [switchError, setSwitchError] = useState("");
  const [switching, setSwitching] = useState(false);
  const [switchUncertain, setSwitchUncertain] = useState(false);
  const switchFlight = useRef(false);
  const switchRequest = useRef<ConversationSwitchRequest | null>(null);
  const typed = useStore((s) => hubHas(s.features, TYPED_MODELS_FEATURE));
  const chosen = useChosenManager();
  const startServiceTier = useStore((s) => hubHas(s.features, ASSISTANT_START_SERVICE_TIER_FEATURE)) && !chosen;
  const { info } = assistantLaunchers(mid);
  const setup = assistantSetup(chat, info, (name) => modelList(mid, name, "assistant"));
  const engine = chat.session?.agent || "claude";
  const running = Boolean(chat.session?.agent);
  const activeList = modelList(mid, setup.provider, "assistant");
  const liveSpeeds = chat.session && assistantSpeedMatches(chat.session, setup, activeList) ? sessionSpeedOptions(chat.session) : [];
  const fast = liveSpeeds.includes("fast");
  const { providers, state } = useMemo(
    () => assistantPanel(setup, info, (name) => modelList(mid, name, "assistant"), { typed, engine, running, switching: Boolean(canSwitch && chat.kept && chat.session), starting: !chat.session && startServiceTier, fast, liveSpeeds }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `version` stands for what was read
    [setup.provider, setup.model, setup.effort, setup.speed, info, mid, typed, engine, running, fast, chat.session, startServiceTier, canSwitch, version],
  );
  const latest = () => (chat.session ? (getSession(chat.session.machine_id, chat.session.session_id) ?? chat.session) : undefined);
  const key = assistantPickKey(chat);

  // the page's own pick (an older hub, the new-conversation page): launcher, then its model, then the effort
  const keepHere = (pick: ModelPick) => {
    pickLauncher(key, pick.launcher);
    pickModel(key, pick.model);
    if (!chat.session) pickEffort(key, pick.effort);
  };
  const apply = async (pick: ModelPick): Promise<boolean> => {
    const s = latest();
    const provider = providers.find((p) => p.id === pick.launcher);
    const target = info?.launchers.find((l) => l.name === pick.launcher);
    if (s && chat.kept && canSwitch && provider && target && assistantSwitchNeeded(s, target, provider.engine)) {
      setSwitchPick(pick);
      switchRequest.current = null;
      setSwitchError("");
      setSwitchUncertain(false);
      return false; // Confirmation, not a model pick, owns the explicit operation.
    }
    if (s && chat.kept) return keepPick(s, pick);
    keepHere(pick);
    // an older hub keeps the effort on the session (what the effort chip did)
    if (s && pick.effort && pick.effort !== s.effort) return setEffort(s, pick.effort);
    return true;
  };
  const onPick = async (config: PanelConfig) => {
    const list = modelList(mid, config.provider, "assistant").list;
    const pick = assistantPickOf(config, list, state.current);
    if (pick) {
      if (!(await apply(pick))) return false;
    } else if (config.provider !== state.current?.provider || config.model !== state.current.model) {
      return false;
    }
    const speed = configSpeed(config);
    if (!chat.session) {
      const row = currentModelRow(list?.models ?? [], config.model);
      if (speed && startServiceTier && row && startSpeedOptions(row.speeds).includes(speed)) {
        // A catalog default is a specific model when the user chooses one of its tiers.
        const pin = pick ?? assistantPickOf(config, list, null);
        if (!pin) return false;
        keepHere({ ...pin, model: pin.model || row.id });
        pickServiceTier(serviceTierForSpeed(speed));
      } else if (config.provider !== state.current?.provider || config.model !== state.current.model) {
        pickServiceTier();
      }
    } else if (speed && config.provider === state.current?.provider && config.model === state.current.model) {
      const session = latest();
      const step = session && liveSpeeds.includes(speed) && speedStep(session, speed);
      if (step && "service_tier" in step) return setServiceTier(session, step.service_tier);
    }
    return true;
  };
  const chooseStartSpeed = (now: PanelConfig, value: string) => {
    if (!value) {
      pickServiceTier();
      return true;
    }
    const list = modelList(mid, now.provider, "assistant").list;
    const row = currentModelRow(list?.models ?? [], now.model);
    const speed = modelSpeed(value);
    if (!startServiceTier || !speed || !row || !startSpeedOptions(row.speeds).includes(speed)) return false;
    // Pin the displayed setup so a carried launcher cannot replace it.
    const pick = assistantPickOf(now, list, null);
    if (!pick) return false;
    keepHere({ ...pick, model: pick.model || row.id });
    pickServiceTier(serviceTierForSpeed(speed));
    return true;
  };
  const onApplyCurrent = async (patch: { effort?: string; fast?: boolean }) => {
    const s = latest();
    const now = state.current;
    if (!now || (patch.effort === undefined && patch.fast === undefined)) return false;
    let effortApplied = false;
    if (patch.fast !== undefined) {
      if (!s) {
        if (!chooseStartSpeed({ ...now, effort: patch.effort ?? now.effort }, patch.fast ? "fast" : "standard")) return false;
        effortApplied = patch.effort !== undefined;
      } else {
        const speed = liveSpeeds.length > 1 && speedStep(s, patch.fast, true);
        if (!(speed && "service_tier" in speed && (await setServiceTier(s, speed.service_tier)))) return false;
      }
    }
    if (patch.effort === undefined || effortApplied) return true;
    const pick = assistantPickOf({ ...now, effort: patch.effort }, modelList(mid, now.provider, "assistant").list, null);
    return pick ? apply(pick) : false;
  };
  const back = () => {
    const s = latest();
    if (s && chat.kept) void dropConversationPick(s);
    else {
      pickLauncher(key, undefined);
      pickEffort(key, undefined);
      pickFast();
    }
  };
  const onReload = (provider: string) => void readModels(mid, provider, { purpose: "assistant", refresh: true, first: provider === setup.provider });
  const onForget = (provider: string, model: string) => {
    void forgetModel(mid, provider, model, "assistant").then((error) => error && toast(error, "error"));
  };
  const launcher = info?.launchers.find((l) => l.name === setup.provider);
  const row = providers.find((p) => p.id === setup.provider)?.models?.find((m) => m.id === state.current?.model);
  const nativeRow = currentModelRow(activeList.list?.models ?? [], setup.model);
  const draftSpeeds = startServiceTier && !chat.session ? startSpeedOptions(nativeRow?.speeds) : [];
  const current = state.current;
  const session = chat.session;
  const currentSpeed: ModelPanelProps["currentSpeed"] = session && liveSpeeds.length > 1
    ? (onApplied) => <SessionSpeedPicker session={session} speeds={liveSpeeds} onApplied={onApplied} />
    : draftSpeeds.length > 1 && current ? (onApplied) => (
      <SpeedPicker speeds={draftSpeeds} value={speedForServiceTier(pickedServiceTier())} inherited={setup.speed}
        onChange={(speed) => { if (chooseStartSpeed(current, speed)) onApplied(modelSpeed(speed)); }} />
    ) : undefined;
  const named = [launcher ? providerTitle(launcher) : setup.provider, row?.name].filter(Boolean).join(" · ");

  const confirmSwitch = async () => {
    const session = latest();
    if (!session || !switchPick || switchFlight.current) return;
    switchFlight.current = true;
    setSwitching(true);
    setSwitchError("");
    let submitted = false;
    try {
      switchRequest.current ??= await prepareConversationSwitch(session, switchPick);
      submitted = true;
      await submitConversationSwitch(session, switchRequest.current);
      setSwitchPick(null);
      toast(t("chat-modelpanel.switch_requested"));
      void refreshAssistant().catch(() => {});
      onClose();
    } catch (error) {
      const uncertain = submitted && !(error instanceof ApiError && error.body.delivered === "none");
      setSwitchUncertain(uncertain);
      setSwitchError(uncertain ? t("chat-modelpanel.switch_unconfirmed", { error: errorText(error) }) : errorText(error));
    }
    finally { switchFlight.current = false; setSwitching(false); }
  };
  const cancelSwitch = () => { if (!switchFlight.current) { setSwitchPick(null); switchRequest.current = null; } };

  return {
    choices: { providers, state, scope: "assistant" as const, onPick, onApplyCurrent }, launchers: info?.launchers, onReload, onForget,
    currentSpeed,
    strip: <PickStrip chat={chat} setup={setup} named={named} onBack={back} />,
    engineSwitch: { pick: switchPick, error: switchError, busy: switching, uncertain: switchUncertain, confirm: confirmSwitch, cancel: cancelSwitch },
  };
}

export function AssistantModelPanel({ chat, mid, anchor, onClose }: ChoiceProps) {
  const { choices, launchers, onReload, onForget, strip, currentSpeed, engineSwitch: { pick: switchPick, error: switchError, busy: switching, uncertain: switchUncertain, confirm: confirmSwitch, cancel: cancelSwitch } } = useAssistantChoices({ chat, mid, onClose });
  const quotas = usePanelQuotas(mid, choices.providers, launchers);
  return ( <>
    <ModelPanel
      {...choices}
      anchor={anchor}
      held={Boolean(switchPick)}
      onClose={onClose}
      quotas={quotas}
      onReload={onReload}
      onForget={onForget}
      header={strip}
      currentSpeed={currentSpeed}
    />
    <Dialog open={Boolean(switchPick)} title={t("chat-modelpanel.switch_title")} onClose={cancelSwitch}
      footer={<><Button disabled={switching} onClick={cancelSwitch}>{t(switchUncertain ? "ui-atoms.close" : "common.cancel")}</Button><Button disabled={switching} busy={switching} onClick={() => void confirmSwitch()}>{t("chat-modelpanel.switch_confirm")}</Button></>}>
      <p>{t("chat-modelpanel.switch_explanation", { name: choices.providers.find((p) => p.id === switchPick?.launcher)?.name ?? switchPick?.launcher ?? "" })}</p>
      {switchError && <p role="alert" className="text-red">{switchError}</p>}
    </Dialog>
  </> );
}

/** Its levels of thinking alone. A level is chosen on the launcher the chat already has, so there is nothing to confirm. */
export function AssistantLevelMenu({ chat, mid, anchor, onClose }: ChoiceProps) {
  return <LevelMenu {...useAssistantChoices({ chat, mid, onClose }).choices} anchor={anchor} onClose={onClose} />;
}
