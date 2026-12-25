import { useMemo } from "react";
import { conversationKey, usePickedLauncher } from "../../lib/assistant-chat";
import { WORKFLOWS_COMMAND } from "../../lib/background-panel";
import { agentCommands } from "../../lib/composer-commands";
import { computerIcon } from "../../lib/computer-icon";
import { stateOf } from "../../lib/format";
import { maySteerSession, sessionOffersSlash } from "../../lib/harness-capabilities";
import { mainCommands } from "../../lib/main-clear";
import { useShownManager } from "../../lib/manager-choice";
import { chatFiles } from "../../lib/mentions";
import { permissionsCommand } from "../../lib/permissions-command";
import { hasModes } from "../../lib/session-actions";
import { useStore } from "../../lib/store";
import type { Item, Session } from "../../lib/types";
import { AGENT_COMMANDS } from "./Composer";
import { usePlanMode } from "./conversation-permission";
import { ConversationBar } from "./ConversationBar";

export function useChatComposer(mid: string, sid: string, options: {
  isMain: boolean;
  embedded?: boolean;
  clears: boolean;
  session?: Session;
  /** The conversation as its page names it, an archived one too; none for one the hub no longer has. */
  named?: Session | null;
  machineName: string;
  away: boolean;
  items: React.RefObject<Item[]>;
}) {
  const { isMain, embedded, clears, session, named, machineName, away, items } = options;
  const draftKey = `${mid}/${sid}`;
  const shownManager = useShownManager();
  const skillLauncher = usePickedLauncher(conversationKey(mid, sid));
  const assistantLauncher = useStore((s) => isMain ? s.assistant?.launcher : undefined);
  const skillManager = useStore((s) => session?.manager ?? s.machines.find((m) => m.id === mid)?.manager) ?? shownManager;
  const skillEnvironment = JSON.stringify([session?.launcher, session?.model_pick, session?.pending_switch, session?.source_kind, assistantLauncher]);
  const mention = useMemo(() => ({ cwd: session?.cwd, self: draftKey, files: () => chatFiles(items.current), workspaces: isMain,
    repositories: isMain ? skillManager : undefined,
    skills: { manager: skillManager, session: sid, launcher: isMain ? skillLauncher : undefined, environment: skillEnvironment, agent: !isMain },
  }), [session?.cwd, skillManager, draftKey, isMain, sid, skillLauncher, skillEnvironment]);
  const steerWhileBusy = maySteerSession(session);
  const slashTarget = !isMain && sessionOffersSlash(session) && mid && sid
    ? { machine: mid, session: sid, cwd: session?.cwd, launcher: session?.launcher } : undefined;
  // the main conversation's /clear (#5095, lib/main-clear.ts) and every Persona conversation's /permissions
  // /workflows opens this page's side panel: a chat drawn inside a panel (the Team panel's worker) does not offer it
  const commands = useMemo(
    () => isMain ? [...(clears ? mainCommands() : []), ...(session ? [permissionsCommand()] : [])]
      : agentCommands(AGENT_COMMANDS, session).filter((c) => !(embedded && c.text === WORKFLOWS_COMMAND)),
    [isMain, clears, session, embedded],
  );
  // Plan mode is the + panel's check row too; the mode itself is picked in the row under the box
  const planMode = usePlanMode(session && (isMain || (hasModes(session) && stateOf(session) !== "offline")) ? session : undefined, isMain);
  const computerMark = useStore((s) => computerIcon(s.machines.find((m) => m.id === mid)));
  const bar = useMemo(() => <ConversationBar session={named} main={isMain} machineName={machineName} computerMark={computerMark} away={away} />, [named, isMain, machineName, computerMark, away]);
  return { mention, steerWhileBusy, slashTarget, commands, bar, planMode };
}
