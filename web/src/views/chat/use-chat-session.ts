import { useEffect, useMemo, useRef } from "react";
import { t } from "../../i18n";
import { useArchived } from "../../lib/agent-archives";
import { waitingSuccessor, waitsForFirstMessage, type WaitingAddress } from "../../lib/codex-waiting";
import { conversationRole, isAgentRole } from "../../lib/conversation-role";
import { sessionCan } from "../../lib/format";
import { CLEAR_MAIN_FEATURE } from "../../lib/main-clear";
import { machineWithHub } from "../../lib/mesh";
import { computerListed, pushedSession, pushedSessions } from "../../lib/rows/sessions";
import { rowsOn } from "../../lib/rows/store";
import { navigate } from "../../lib/router";
import { useRuntimeSession } from "../../lib/runtime-session";
import { agyTerminalAlias } from "../../lib/session-view";
import { sessionRow } from "../../lib/sessions-delta";
import { hubHas, useStore } from "../../lib/store";
import { stableSubagents } from "../../lib/tasks";
import type { Subagent } from "../../lib/types";
import { useAssistantTitle, useManagerOffline } from "../ManagerParts";

interface SessionOptions {
  mid: string;
  sid: string;
  inPage?: boolean;
  offline?: string;
  landAt?: string;
}
export function useChatSession({ mid, sid, inPage, offline, landAt }: SessionOptions) {
  const { session, detail, retry: retryDetail, known, recovering } = useRuntimeSession(mid, sid);
  const waiting = useRef<WaitingAddress | undefined>(undefined);
  const inventory = useStore((s) => {
    if (!inPage) return;
    if (!rowsOn("session")) return sessionRow(s.sessions[mid], sid) ?? s.sessions[mid];
    if (computerListed(mid)) return pushedSession(mid, sid) ?? pushedSessions();
  });
  useEffect(() => {
    const prior = waiting.current;
    if (!inventory) return;
    if ("session_id" in inventory) {
      waiting.current = waitsForFirstMessage(inventory) ? inventory : undefined;
      return;
    }
    const pending = prior?.machine_id === mid && prior.session_id === sid;
    // The pane is evidence only at replacement. A declared alias can arrive in a later frame.
    if (pending && prior.pane_id) waiting.current = { machine_id: mid, session_id: sid };
    const next = pending ? waitingSuccessor(inventory, prior)?.session_id
      : agyTerminalAlias(inventory.filter((s) => s.machine_id === mid), sid);
    if (next) navigate({ name: "session", mid, sid: next, at: landAt }, true);
  }, [inventory, mid, sid, landAt]);
  // an archived agent (lib/agent-archives.ts) is not in the lists: its chat says so and offers Restore
  const archivedHere = useArchived(mid, sid);
  const role = useStore((s) => conversationRole(s, mid, sid, session ?? archivedHere));
  const isMain = role === "main";
  // with a hub that clears its context in place: /clear in Main's command list, once the hub itself names it
  const clears = useStore((s) => isMain && Boolean(s.assistant) && hubHas(s.features, CLEAR_MAIN_FEATURE));
  // its manager offline (several managers): nothing can be sent, wherever it was opened from; the page's own word first
  const ownerOffline = useManagerOffline(session?.manager);
  // the main conversation is titled with the current assistant's name once there are several
  const mainTitle = useAssistantTitle();
  const offlineLine = offline ?? ownerOffline;
  const listed = useStore((s) => (s.sessions[mid] ?? []).find((x) => x.session_id === sid)?.subagents);
  // the same array while nothing a card shows changed: the context, and every exchange reading it, stay put
  const lastSubagents = useRef<Subagent[] | undefined>(undefined);
  const subagents = stableSubagents(lastSubagents.current, listed);
  lastSubagents.current = subagents;
  const machineName = useStore((s) => machineWithHub(mid, s.machines));
  // its computer is out of reach: what the Agent was last seen doing is no longer known to go on
  const away = useStore((s) => isAgentRole(role) && s.machines.find((m) => m.id === mid)?.online === false);
  const waitsFirst = Boolean(session?.pane_id) && waitsForFirstMessage(session);
  // No row for this chat yet is not "you may not write": the box takes typing and says it is connecting, or, when the hub
  // answered that the session is gone, says that instead. Only the main conversation may already send; every other chat
  // waits for its row, because the node would start an Agent for an id nobody has. A lookup that found nothing leaves
  // `session` a stand-in (useRuntimeSession), which is no row either. Retries are refused along with sends.
  const noRow = !session || detail.missing;
  // A runtime's list row can be here before its full detail: without `capabilities.send` yet it says nothing about sending, so
  // the box keeps taking words and Send waits until the detail answers, as it does with no row at all
  const hydrating = recovering || Boolean(session?.source_kind && session.capabilities?.send === undefined && !detail.ready && !detail.legacy && !detail.missing);
  // the hub could not say what this chat is (an older hub without the cached row, or a session it no longer has): the
  // notice above the chat says so, and an opening line under it would claim the chat started
  const noDetails = Boolean(detail.error) && (detail.missing || !session);
  const gone = detail.missing && !isMain && !recovering;
  const refusedNoRow = (noRow && !isMain) || hydrating;
  // A gone chat is read again a few times by itself (runtime-session.ts), and the notice above it keeps a Retry for after
  const noRowBlock = useMemo(() => (refusedNoRow ? { label: t(gone ? "chat-chatview.session_gone" : "chat-chatview.connecting") } : undefined), [refusedNoRow, gone]);
  // A Persona conversation without a title yet is "New chat", as All chats and the sidebar call it, not its folder's name
  const named = archivedHere ?? session;
  const canCompose = sessionCan(session, "send");
  const composerDisabled = Boolean(offlineLine) || (!noRow && !hydrating && !canCompose);
  return { session, detail, retryDetail, known, recovering, role, isMain, clears, archivedHere, offlineLine, mainTitle, subagents, machineName, away, waitsFirst, noRow, gone, noDetails, refusedNoRow, noRowBlock, named, canCompose, composerDisabled };
}
