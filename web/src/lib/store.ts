// Composes the shared snapshot, domain updates, and the app's one WebSocket.
import { clearInteractionDrafts } from "./interaction-drafts";
import { canonicalBuiltin, setCompatibilityFeatures } from "./compatibility";
import { clearConversationDeletions } from "./conversation-deleted";
import { refreshAgentsDisplay, resetAgentsDisplay } from "./agents-display";
import { agentsChanged, refreshAgentPrefs, refreshAgentSessions, resetAgents } from "./agents";
import { clearMemoryPages } from "./feed-cache";
import { fromShownManager, defaultKnown } from "./manager-choice";
import { setAttachmentUpload } from "./attachment-limits";
import { setPublishedImageLimits } from "./image-limits";
import { A2A_PAIRING_CHANGED } from "./a2a-pairing";
import { DECISIONS_CHANGED } from "./decisions";
import { configureMessageFeedback, observeMessageItems, resetMessageFeedback } from "./message-send";
import { isResumed } from "./reconnect";
import { resetRows, rowsFrame, rowsHello } from "./rows/store";
import { onRuntimeChanges, resumeListDisplay, runtimeRemoval, runtimeSessions, SESSIONS_LOOKUP_FEATURE, SESSIONS_PAGE_COUNTS_FEATURE, setRuntimePageCounts } from "./runtime-list";
import { resetSessionAlertViews } from "./session-list-state";
import { SESSIONS_HIERARCHY_FEATURE } from "./child-sessions";
import { SESSIONS_SIDE_FOLD_FEATURE, setSideFold } from "./side-fold";
import { decodeSessionRow, decodeSessionRows } from "./session-row-decoder";
import { sessionAddress, type HubFrame } from "./socket-frame";
import { refreshAssistant, resetAssistantReads, restoreAssistantPage } from "./store-assistant";
import { cardRowsChanged, forgetCardRows, lookUpCardSessions } from "./store-card-rows";
import { decodeMachines, decodeMesh, isInteraction } from "./store-frame-values";
import { receiveInteraction, resetInteractionVersions, resolveInteraction } from "./store-interactions";
import { receiveMachines, refresh, resetRefresh } from "./store-refresh";
import { resendSeen, resetSeenDelivery } from "./store-seen";
import { dispatchSessionStream, itemWatchCursor, reconnectSessionStreams, resetSessionText, watchCursor } from "./store-session-streams";
import { getSession, invalidateSessionLists, lookUpTaskAgents, markConversationDeleted, pushSession, pushSessionDelta, replaceMachineSessions, resetSessionRows, setSessionListMode } from "./store-sessions";
import { appSocketReady, configureAppSocket, receiptsAllowed, resetAppSocket, send } from "./store-socket";
import { applyPendingSessions, resetState, set, state, subscribe, useStore, type State } from "./store-state";
import { refreshTodos, resetTodoReads, todosPushed } from "./store-todos";
import { id, list, string } from "./wire-guards";
import type { AgentLaunch } from "./new-agent";

export type { ItemsEvent } from "./types";
export type { AnsweredCard } from "./store-interactions";
export type { Conn, State } from "./store-state";
export { cardSessionRow } from "./store-card-rows";
export { patchAssistant, refreshAssistant } from "./store-assistant";
export { cardWithdrawn, dropAnswered, endInteraction, mergeInteractions } from "./store-interactions";
export { applyMachine, refresh, saveMutes, savePins } from "./store-refresh";
export { markResultSeen, markSeen } from "./store-seen";
export { listenSession, sessionListenerKeysForTests } from "./store-session-streams";
export { applyCompleteSessions, applySessionPatch, dropSession, getSession, markConversationDeleted, rememberSessionRow, sessionInState, setOutbox, taskSessionLookup, upsertSession, withTaskRows } from "./store-sessions";
export { appSocketReady, APP_PING_FEATURE, checkSocket, connect, disconnect, HANDSHAKE_MS, isOpen, onAppSocket, onPrivateUIStream, reconnectNow, resumeSocket, sayHello, send, SESSION_LIVE_FEATURE, setHelloExtras } from "./store-socket";
export { flushPushes, getState, subscribe, useHubUnreachable, usePicked, useStore } from "./store-state";
export { computeSpacesSupported, putTodo, refreshTodos, removeTodo, todosPushed } from "./store-todos";

/**
 * Whether the hub has `feature`. `unknown` is the answer until the hub has named any (before hello, or a hub that
 * sends no features): for something the web always used to do, that keeps the old behavior until the hub says.
 */
export function hubHas(features: string[], feature: string, unknown = false): boolean {
  return features.length ? features.includes(feature) : unknown;
}

/**
 * Feishu through the Lark gateway (feature `lark`, which an extension brings): /api/v1/lark/…, the "Messages" page, the Lark settings,
 * the side panel's readers for Feishu documents and Moments posts. Without it those links are ordinary links.
 */
export const LARK_FEATURE = "lark";

export function larkOn(s: Pick<State, "features"> = state): boolean {
  return hubHas(s.features, LARK_FEATURE, true);
}

export function useLarkOn(): boolean {
  return useStore(larkOn);
}

/**
 * The Feishu plugin writes document comments for the user (feature `lark_doc_comments`, #1290): the reader can reply,
 * comment, resolve and reopen. Not "unknown is what it used to do": a hub that does not say so has no such routes.
 */
export const LARK_DOC_COMMENTS_FEATURE = "lark_doc_comments";

export function docCommentsOn(s: Pick<State, "features"> = state): boolean {
  return larkOn(s) && s.features.includes(LARK_DOC_COMMENTS_FEATURE);
}

export function useDocCommentsOn(): boolean {
  return useStore(docCommentsOn);
}

type HubListener = (msg: Record<string, unknown>) => void;
const hubListeners = new Map<string, Set<HubListener>>();
/** Listen to one type of WebSocket message (`inbox`, `lark`, `terminal`, `terminal_control`…); returns the unsubscribe. */
export function onHubEvent(type: string, l: HubListener) {
  if (!hubListeners.has(type)) hubListeners.set(type, new Set());
  hubListeners.get(type)!.add(l);
  return () => {
    hubListeners.get(type)?.delete(l);
  };
}

const helloHooks = new Set<() => void>();
/** Runs `f` on every hello (lib/new-version.ts asks for the shell then); loaded after the first screen, so it is not in it. */
export function onHello(f: () => void): () => void {
  helloHooks.add(f);
  return () => void helloHooks.delete(f);
}

// The assistant's live updates about the page itself rather than one conversation: only the shown manager's count.
const PAGE_EVENTS = new Set(["assistant_schedule", "assistant_saved_prompts"]);

function notifyTaskLists() {
  if (typeof window === "undefined") return;
  window.dispatchEvent?.(new Event(DECISIONS_CHANGED));
  window.dispatchEvent?.(new Event(A2A_PAIRING_CHANGED));
}

function onHelloFrame(msg: Record<string, unknown>) {
  const features = Array.isArray(msg.features) ? msg.features.filter(string) : [];
  // First: what follows reads each list from the pushed rows or by request.
  rowsHello(msg.rows);
  setPublishedImageLimits(msg.image_limits);
  setAttachmentUpload(msg.attachment_upload);
  setCompatibilityFeatures(features);
  // Set side folding before publishing features, which redraw the lists.
  setSideFold(features.includes(SESSIONS_SIDE_FOLD_FEATURE));
  set({
    version: string(msg.server_version) ? msg.server_version : "",
    features,
    pushGrading: msg.push_grading === true,
    userLocale: string(msg.locale) ? msg.locale : "",
    hubName: typeof msg.hub_name === "string" ? msg.hub_name : "",
    mesh: decodeMesh(msg.mesh),
  });
  helloHooks.forEach((hook) => hook());
  void refreshAgentsDisplay();
  const summaryMode = features.includes(SESSIONS_LOOKUP_FEATURE);
  const rootsMode = features.includes(SESSIONS_HIERARCHY_FEATURE);
  setSessionListMode(summaryMode, rootsMode);
  setRuntimePageCounts(features.includes(SESSIONS_PAGE_COUNTS_FEATURE));
  forgetCardRows(true);
  void lookUpTaskAgents();
  reconnectSessionStreams();
  resendSeen();
  if (!isResumed(msg)) {
    void refresh();
    void refreshAgentSessions();
    void refreshAgentPrefs();
    notifyTaskLists();
  }
}

const ids = list(id);

function dispatchFrame(msg: HubFrame) {
  if (msg.type !== "sessions_delta") applyPendingSessions();
  switch (msg.type) {
    case "hello":
      onHelloFrame(msg);
      break;
    case "machines": {
      const machines = decodeMachines(msg.machines ?? []);
      if (!machines) return;
      receiveMachines(machines);
      break;
    }
    case "sessions_list":
      invalidateSessionLists();
      break;
    case "sessions": {
      if (!id(msg.machine_id)) return;
      const sessions = decodeSessionRows(msg.sessions ?? [], msg.machine_id);
      if (!sessions) return;
      replaceMachineSessions(msg.machine_id, sessions);
      if (Array.isArray(msg.sessions)) msg = { ...msg, sessions };
      break;
    }
    case "sessions_delta": {
      if (!id(msg.machine_id)) return;
      const upsert = decodeSessionRows(msg.upsert ?? [], msg.machine_id);
      const remove = msg.remove ?? [];
      if (!upsert || !ids(remove)) return;
      pushSessionDelta(msg.machine_id, upsert, remove);
      if (Array.isArray(msg.upsert)) msg = { ...msg, upsert };
      break;
    }
    case "session": {
      const session = decodeSessionRow(msg.session);
      if (!session) return;
      pushSession(session);
      if (msg.session !== session) msg = { ...msg, session };
      break;
    }
    case "interaction":
      if (!isInteraction(msg.interaction)) return;
      receiveInteraction(msg.interaction);
      break;
    case "interaction_resolved":
      if (!id(msg.id)) return;
      resolveInteraction(msg.id);
      break;
    case "push_grading":
      if (typeof msg.enabled !== "boolean") return;
      set({ pushGrading: msg.enabled });
      break;
    case "locale":
      if (!string(msg.locale)) return;
      set({ userLocale: msg.locale });
      break;
    case "conversation_deleted":
      if (!sessionAddress(msg)) return;
      markConversationDeleted(msg.machine_id, msg.session_id);
      break;
    case "agents.prefs":
      void refreshAgentPrefs();
      break;
    case "agents": {
      const sessions = msg.session_ids ?? [];
      if (!ids(sessions)) return;
      agentsChanged(sessions);
      break;
    }
    case "look":
      if (string(msg.effective)) msg = {
        ...msg, id: string(msg.id) ? canonicalBuiltin(msg.id) : msg.id, effective: canonicalBuiltin(msg.effective),
      };
      break;
    case "rows":
      rowsFrame(msg);
      break;
    case "todos":
      todosPushed();
      notifyTaskLists();
      break;
    case "items": {
      const batch = dispatchSessionStream(msg);
      if (!batch) return;
      observeMessageItems(batch.machine_id, batch.session_id, batch.items);
      msg = { ...batch, type: "items" };
      break;
    }
    default:
      dispatchSessionStream(msg);
  }
  // another manager's schedule than the assistant page shows (lib/manager-choice.ts) is not this page's; what names a
  // conversation (feed items, cards) goes by it, whichever manager's it is, and an open conversation of another stays live.
  // Before the roster says which manager is the default, every one passes: it only makes the page read its own again.
  if (PAGE_EVENTS.has(msg.type) && defaultKnown() && !fromShownManager(msg)) return;
  hubListeners.get(msg.type)?.forEach((l) => l(msg));
}

export function putLaunch(launch: AgentLaunch) {
  set({ launches: { ...state.launches, [launch.id]: launch } });
}

export function reset() {
  resetRows();
  resetSessionRows();
  resetSessionAlertViews();
  clearInteractionDrafts();
  resetSessionText();
  resetAgentsDisplay();
  resetAppSocket();
  clearConversationDeletions();
  resetMessageFeedback();
  resetInteractionVersions();
  resetTodoReads();
  resetAssistantReads();
  resetRefresh();
  resetAgents();
  runtimeSessions.reset();
  clearMemoryPages();
  resetSeenDelivery();
  resetState();
  // Lookups triggered by the list resets belong to the old login.
  forgetCardRows(false);
}

restoreAssistantPage();
subscribe(() => lookUpCardSessions());
onRuntimeChanges((upsert, remove) => cardRowsChanged(upsert, remove.map(runtimeRemoval)));

configureAppSocket({
  receive: dispatchFrame,
  opening: resetSessionText,
  coldStart() {
    void refreshAssistant().catch(() => {});
    void refreshTodos();
  },
  visible: resumeListDisplay,
});

configureMessageFeedback({
  getSession, send, onHubEvent, subscribe, receiptsAllowed,
  watchCursor: (mid, sid) => appSocketReady() ? watchCursor(mid, sid) : undefined,
  itemWatchCursor: (mid, sid) => appSocketReady() ? itemWatchCursor(mid, sid) : undefined,
});
