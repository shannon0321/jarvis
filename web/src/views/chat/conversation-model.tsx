// What a conversation runs on, for the first two values of the row under its box (ModelPill.tsx), and the choices they open there: the
// model panel (ui/model-panel/ModelPanel.tsx) and the levels of thinking (LevelMenu.tsx). `/model` Enter in the message box opens the
// panel too where the Agent switches models, and so does a model error's "Fix it". A Persona chat (#5033) runs on what the
// assistant's computer can run Persona chats on; its panel says whether the chat follows the default.
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { t } from "../../i18n";
import { dropPick, launcherOffered, pickServiceTier, usePickedEffort, usePickedServiceTier, usePickedLauncher, usePickedModel } from "../../lib/assistant-chat";
import { ASSISTANT_MODEL_PICK_FEATURE, ASSISTANT_START_SERVICE_TIER_FEATURE, assistantPickKey, assistantPillView, assistantSetup, choosesLevel, type AssistantChat, type AssistantSetup } from "../../lib/assistant-models";
import { isMainSession } from "../../lib/conversation-role";
import { startSpeedOptions, speedForServiceTier } from "../../lib/model-speed";
import { onModelPicker, requestModelPicker, sessionLauncher } from "../../lib/model-switch";
import { launchModelForSession } from "../../lib/new-agent";
import { launcherTitle } from "../../lib/provider-names";
import { turnErrorFix, type TurnFix } from "../../lib/readiness";
import {
  agentCatalogScope, assistantCatalogScope, assistantLaunchers, currentModelRow, levelChoices, machineLauncherList, mainDefault, modelList, pendingView, pillView,
  readAgentLauncherNames, readAssistantLaunchers, readForPanel, readMainDefault, readModels, sessionModelHost, sessionSwitches, useModelLists, useRevisionReread, type PillSetup,
} from "../../lib/session-models";
import { getSession, hubHas, useStore } from "../../lib/store";
import type { AssistantInfo, Session } from "../../lib/types";
import { ultracodeOn, workflowBadge } from "../../lib/ultracode";
import { toast } from "../../ui/atoms";
import { lazyOverlay } from "../../ui/LazyOverlay";
import type { ModelPillProps, SetupPart } from "./ModelPill";

// the panels (and what they are built from) load when one is first opened, not with every chat
const SessionModelPanel = lazyOverlay(() => import("./SessionModelPanel").then((m) => m.SessionModelPanel));
const SessionLevelMenu = lazyOverlay(() => import("./SessionModelPanel").then((m) => m.SessionLevelMenu));
const AssistantModelPanel = lazyOverlay(() => import("./AssistantModelPanel").then((m) => m.AssistantModelPanel));
const AssistantLevelMenu = lazyOverlay(() => import("./AssistantModelPanel").then((m) => m.AssistantLevelMenu));

/** What stands in the row, none where there is nothing to say yet, and the choice that is open. */
export interface ModelChoice {
  pill?: ModelPillProps;
  picker: ReactNode;
  /** A Persona chat's setup by its ids, for a place that names the model in other words than the row does. */
  setup?: AssistantSetup;
}

/** Which of the two choices is open, over which value. */
function useChoice() {
  const [open, setOpen] = useState<SetupPart | null>(null);
  const modelRef = useRef<HTMLButtonElement>(null);
  const levelRef = useRef<HTMLButtonElement>(null);
  const close = useCallback(() => setOpen(null), []);
  const press = (part: SetupPart) => () => setOpen((now) => now === part ? null : part);
  return { open, setOpen, close, press, modelRef, levelRef, anchor: open === "level" ? levelRef.current : modelRef.current };
}

/** What an Agent runs on. Loads the session's own model list once, for the name its list gives the model and to say when that
 *  list can't be read. The panel opens where the model or effort can change, and for Codex to explain unsupported effort
 *  controls (including a terminal Agent that may switch engines, #5054). Of an archived one, and while its computer is out of
 *  reach (`away`), it says what is on record, and nothing is read for it. */
export function useAgentModel(session: Session, away?: boolean): ModelChoice {
  useModelLists();
  const scope = agentCatalogScope();
  const mid = session.machine_id;
  const own = sessionLauncher(session);
  const ownHost = sessionModelHost(session);
  const launchModel = useStore((s) => launchModelForSession(s.launches, session));
  const switches = sessionSwitches(session);
  const view = pillView(session, modelList(mid, own, undefined, ownHost), launchModel);
  const opens = !away && !session.archived && (switches.model || switches.effort || session.status !== "offline" && session.state !== "offline" && Boolean(view.model || session.service_tiers?.length || session.efforts?.length));
  useEffect(() => {
    if (opens) void readModels(mid, own, { first: true, host: ownHost });
  }, [opens, mid, own, ownHost, scope]);
  const { open, setOpen, close, press, modelRef, levelRef, anchor } = useChoice();
  const key = `${mid}/${session.session_id}`;
  // `/model` Enter in the composer opens it where the agent switches models (the composer sends the text otherwise)
  const pickable = opens && switches.model;
  useEffect(() => (pickable ? onModelPicker(key, () => setOpen("model")) : undefined), [pickable, key, setOpen]);
  useEffect(() => {
    if (!opens) close();
  }, [opens, close]);
  useEffect(close, [close, scope]);
  const shown = opens ? open : null;
  // the lists again behind what is shown, once per opening (while its code loads, the first time): the panel has every launcher's
  useEffect(() => {
    if (!shown) return;
    if (shown === "level") void readModels(mid, own, { again: true, first: true, host: ownHost });
    else readForPanel(mid, own, ownHost);
  }, [shown, mid, own, ownHost, scope]);

  // a switch to another launcher that the next message carries out (#5035): its list names the model picked
  const target = session.pending_switch?.launcher;
  useEffect(() => {
    if (target && target !== own) void readModels(mid, target);
  }, [target, own, mid, scope]);
  // the names it is said with
  const names = opens && Boolean(session.launcher || target);
  useEffect(() => {
    if (names) void readAgentLauncherNames(mid);
  }, [names, mid, scope]);

  if (!opens && !view.model) return { picker: null };
  const launchers = machineLauncherList(mid);
  const listOf = (name: string) => modelList(mid, name, undefined, name === own ? ownHost : undefined);
  const current: PillSetup = { ...view, launcherName: session.launcher && launcherTitle(session.launcher, launchers) };
  const waiting = pendingView(session, listOf);
  const next = waiting ? { ...waiting, launcherName: launcherTitle(waiting.provider, launchers) }
    : session.pending_effort && !session.effort_change_failed ? { ...current, effort: session.pending_effort } : undefined;
  const Choice = shown === "level" ? SessionLevelMenu : SessionModelPanel;
  return {
    pill: {
      current, next, loading: view.loading, failed: view.failed, unknownModel: !opens, open: shown, modelRef, levelRef,
      workflow: next ? undefined : workflowBadge(session.effort, ultracodeOn(session)),
      onModel: opens ? press("model") : undefined,
      onLevel: opens && levelChoices(session, listOf, launchModel).length > 1 ? press("level") : undefined,
    },
    picker: shown && anchor && <Choice session={session} displayModel={launchModel} anchor={anchor} onClose={close} />,
  };
}

/** The key a Persona chat's panel opens on (requestModelPicker): apart from an Agent's, which `/model` Enter
 *  opens, so the text still goes to a Persona chat as it is. */
export const assistantPickerKey = (mid: string, sid: string) => `assistant:${mid}/${sid}`;

/** AssistantChat.followsDefault of chat `session` (the rule of useAssistantModel). */
function followsDefaultOf(assistant: AssistantInfo | null, session: Session): boolean {
  return isMainSession(assistant, session.session_id) ||
    session.origin === "task";
}

/** A Persona chat's card for its last turn's model error (turnErrorFix of the session's turn_error_code): a model the chat
 *  can't run opens the chat's own model panel, where another one is picked; while the hub keeps a pick for the chat the
 *  card also offers the panel's way back (follow the default again, or undo the pick), whose code (lib/assistant-pick.ts)
 *  loads on the tap, not with the first screen (startup-preload's budget). `on`: a Persona chat. */
export function useAssistantTurnFix(session: Session | undefined, on: boolean): TurnFix | null {
  const assistant = useStore((s) => s.assistant);
  const kept = useStore((s) => hubHas(s.features, ASSISTANT_MODEL_PICK_FEATURE));
  const fix = on ? turnErrorFix(session?.turn_error_code, session?.launcher) : null;
  if (!fix || !session || fix.action !== "pick_model") return fix;
  const { machine_id: mid, session_id: sid } = session;
  fix.onPickModel = () => requestModelPicker(assistantPickerKey(mid, sid));
  if (kept && session.model_pick) {
    fix.back = {
      label: t(followsDefaultOf(assistant, session) ? "chat-modelpill.follow_default" : "chat-modelpill.undo_pick"),
      run: () => void import("../../lib/assistant-pick").then((m) => m.dropConversationPick(getSession(mid, sid) ?? session)),
    };
  }
  return fix;
}

/** What a Persona chat's next message runs on (#5033): its own pick, the default, or what it started with
 *  (lib/assistant-models.ts), and the unified panel (scope "assistant"). `session` absent: the new-conversation page,
 *  whose pick goes with the start. Every Persona chat has it (#9248) and switches whatever its state: the hub applies a pick
 *  from the next message. No `pill`: there is nothing to run it on yet. */
export function useAssistantModel(session: Session | undefined, mainStart = false): ModelChoice {
  const version = useModelLists();
  const scope = assistantCatalogScope();
  const assistant = useStore((s) => s.assistant);
  const kept = useStore((s) => hubHas(s.features, ASSISTANT_MODEL_PICK_FEATURE));
  const startServiceTier = useStore((s) => hubHas(s.features, ASSISTANT_START_SERVICE_TIER_FEATURE));
  const mid = session?.machine_id ?? assistant?.machine_id ?? "";
  const isMain = mainStart || isMainSession(assistant, session?.session_id);
  const followsDefault = Boolean(session && followsDefaultOf(assistant, session));
  const chat: AssistantChat = { session, isMain, followsDefault, kept, config: assistant?.launcher, ...(isMain ? { def: mainDefault(mid) } : {}) };
  const key = assistantPickKey(chat);
  // this page's picks (an older hub, the new-conversation page) draw it again
  const picked = usePickedLauncher(key);
  usePickedModel(key);
  usePickedEffort(key);
  const tier = usePickedServiceTier();
  const { info } = assistantLaunchers(mid);
  // the computer's default and what can run a Persona chat: once for the pill, again behind it on each opening
  useEffect(() => {
    if (!mid) return;
    void readAssistantLaunchers(mid);
    if (isMain) void readMainDefault(mid, { again: true });
  }, [mid, scope, isMain]);
  // A long-open page must still show the effective Main chat model after a hub-side change (#6542): a push that moves
  // this conversation's revision re-reads the picker, so the pill can't keep an old model the hub no longer resolves.
  // Once per turn: the revision moves with every write while the turn streams (useRevisionReread).
  useRevisionReread(session, Boolean(mid), () => {
    if (!mid) return;
    void readAssistantLaunchers(mid, { again: true });
    if (isMain) void readMainDefault(mid, { again: true });
  });
  // a pick of this page's that the list no longer offers (gone, or it can't run the assistant) goes back to the default,
  // its model and effort with it: on the new-conversation page they would otherwise go with the start
  useEffect(() => {
    if (!picked || (session && kept) || launcherOffered(info?.launchers ?? null, picked)) return;
    dropPick(key);
    toast(t("chat-modelpill.pick_dropped", { launcher: picked }), "info");
  }, [key, picked, info, session, kept]);
  const setup = assistantSetup(chat, info, (name) => modelList(mid, name, "assistant"));
  // A hub or native catalog that can't honor Fast disarms the draft even while the lazy panel is closed. A manager
  // change disarms it in the store, before this pill or its destination catalog answers.
  useEffect(() => {
    if (session || tier === undefined) return;
    if (!startServiceTier) {
      pickServiceTier();
      return;
    }
    const list = modelList(mid, setup.provider, "assistant").list;
    if (!list) return;
    const speed = speedForServiceTier(tier);
    if (!speed || !startSpeedOptions(currentModelRow(list.models, setup.model)?.speeds).includes(speed)) pickServiceTier();
  }, [key, mid, session, setup.provider, setup.model, tier, startServiceTier, version]);
  useEffect(() => {
    if (mid && setup.provider) void readModels(mid, setup.provider, { purpose: "assistant", first: true });
  }, [mid, scope, setup.provider]);
  const { open, setOpen, close, press, modelRef, levelRef, anchor } = useChoice();
  useEffect(close, [close, scope]);
  // a model error's "Fix it" opens it (useAssistantTurnFix): the chat's own pick, not a new provider
  const sid = session?.session_id;
  useEffect(() => (sid && mid ? onModelPicker(assistantPickerKey(mid, sid), () => setOpen("model")) : undefined), [mid, sid, setOpen]);
  const shown = mid ? open : null;
  // the lists again behind what is shown, once per opening: the panel has every launcher's
  useEffect(() => {
    if (!shown) return;
    if (setup.provider) void readModels(mid, setup.provider, { purpose: "assistant", again: true, first: true });
    if (isMain) void readMainDefault(mid, { again: true });
    if (shown === "level") return;
    void readAssistantLaunchers(mid, { again: true }).then(() => {
      if (scope !== assistantCatalogScope()) return;
      for (const l of assistantLaunchers(mid).info?.launchers ?? []) if (l.name !== setup.provider) void readModels(mid, l.name, { purpose: "assistant", again: true });
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per opening
  }, [shown, mid, scope]);
  if (!mid || (!setup.provider && !info?.launchers.length)) return { picker: null };
  const list = modelList(mid, setup.provider, "assistant");
  const view = assistantPillView(chat, setup, info, list);
  const Choice = shown === "level" ? AssistantLevelMenu : AssistantModelPanel;
  return {
    pill: {
      current: view, loading: view.loading, failed: view.failed, open: shown, modelRef, levelRef, workflow: workflowBadge(view.effort),
      onModel: press("model"), onLevel: choosesLevel(setup, list) ? press("level") : undefined,
    },
    picker: shown && anchor && <Choice chat={chat} mid={mid} anchor={anchor} onClose={close} />,
    setup,
  };
}
