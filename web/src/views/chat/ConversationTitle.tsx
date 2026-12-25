// A conversation's name, which is the button of its menu. The menu has where it works, and then what can be done with an Agent, the
// same as from its row (AgentMenus.tsx). What is rarely wanted is behind Details. What it runs on, what it may do and
// where it works stand under its box (ComposerBar.tsx), and are not said here again.
import { memo, useEffect, useState, type ReactNode } from "react";
import { t } from "../../i18n";
import { appArchiveDeps, restoreAgent, useArchived } from "../../lib/agent-archives";
import { resumeInTerminal, terminalResume } from "../../lib/agent-resume";
import { findDispatchTarget } from "../../lib/handoff";
import { togglePanel } from "../../lib/panel";
import { agentKey, isPinned } from "../../lib/pins";
import type { SessionView } from "../../lib/router";
import { isMuted } from "../../lib/session-actions";
import { placeWords } from "../../lib/session-place";
import { chordKeys } from "../../lib/shortcuts";
import { useStore } from "../../lib/store";
import type { Session } from "../../lib/types";
import { hasFinePointer } from "../../lib/viewport";
import { SessionMark } from "../../ui/AgentMark";
import { Menu, useMenu, type MenuItem } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { grouped } from "../../ui/menu-model";
import { usePhonePage } from "../../ui/PageHead";
import { agentMenuGroups, preloadAgentMenu } from "../AgentMenus";
import { useMainActions } from "../assistant/AssistantChat";
import { useRailControls } from "../cockpit/rail-context";
import { RenameDialog, SessionInfoDialog } from "./SessionDialogs";

export const TITLE = "min-w-0 text-[14px] font-medium text-ink";
/** The row a title stands in. */
export const TITLE_ROW = "-m-ring -ml-3 flex h-10 min-w-0 flex-1 items-center p-ring *:h-8 max-sm:basis-auto";

function TitleMenu({ of, lead, name, tip, waits, items, children }: {
  /** The Agent it names (`agentKey`). */
  of?: string;
  /** Whose it is: the logo of an Agent's maker. */
  lead?: ReactNode;
  name: string;
  tip?: string;
  /** Something behind the menu waits for the owner. */
  waits?: boolean;
  /** Asked for once it is opened. */
  items: () => MenuItem[];
  /** The dialogs its rows open. */
  children: ReactNode;
}) {
  const menu = useMenu();
  // the dialogs are chunks of their own: on their way once the menu opens (#10382)
  useEffect(() => {
    if (menu.anchor) preloadAgentMenu();
  }, [menu.anchor]);
  return (
    <>
      <div className="flex max-w-full min-w-0 items-center gap-2">
        <h1 className={TITLE}>
          <button type="button" data-chat-title data-title-of={of} aria-haspopup="menu" aria-expanded={Boolean(menu.anchor)} title={tip} onClick={menu.open}
            className="touch-hit relative flex max-w-full items-center gap-1 rounded-control px-2 py-1 whitespace-nowrap transition-colors duration-(--dur-touch) hover:bg-hover aria-expanded:bg-hover-2">
            {lead}
            <span className="truncate">{name}</span>
            <Icon name="chevron" size={12} className="shrink-0 text-ink-3" />
            {waits && <span aria-hidden data-title-waits className="size-1.5 shrink-0 rounded-full bg-amber" />}
          </button>
        </h1>
      </div>
      {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} width={300} items={items()} />}
      {children}
    </>
  );
}

/** The main conversation's. */
export const MainTitle = memo(function MainTitle({ session, name, machineName, onSearch, onShell, shellOpen }: {
  session: Session;
  name: string;
  machineName: string;
  onSearch?: () => void;
  onShell?: () => void;
  shellOpen?: boolean;
}) {
  const { items, info, dialogs } = useMainActions(session);
  const [details, setDetails] = useState(false);
  return (
    <TitleMenu name={name} items={() => grouped(
      items,
      [
        onSearch && { key: "search", label: t("chat-title.search"), icon: "search", onSelect: onSearch },
        onShell && { key: "terminal", label: t(shellOpen ? "chat-title.back_to_chat" : "chat-title.terminal"), icon: shellOpen ? "chat" : "terminal", onSelect: onShell },
        { key: "details", label: t("chat-title.details"), icon: "info", onSelect: () => setDetails(true) },
      ],
    )}>
      {dialogs}
      <SessionInfoDialog open={details} onClose={() => setDetails(false)} session={session} machineName={machineName} title={name} copyAll={info} />
    </TitleMenu>
  );
});

/** An Agent's. */
export const AgentTitle = memo(function AgentTitle({ session, name, detail, machineName, onSearch, view, onView, onTerminal, onShell, shellOpen, terminalWaits, background, onDetails }: {
  session: Session;
  name: string;
  /** What else it is called, on hover. */
  detail?: string;
  machineName: string;
  onSearch?: () => void;
  /** The view in the middle and how to change it, for an Agent with a terminal. */
  view?: SessionView;
  onView?: (view: SessionView) => void;
  onTerminal?: () => void;
  /** A terminal in its folder, for one without a terminal of its own. */
  onShell?: () => void;
  shellOpen?: boolean;
  terminalWaits?: boolean;
  /** How many of its background tasks run. */
  background?: number;
  /** Shows what there is to say of it beside the conversation; an archived one has only what is on record. */
  onDetails?: () => void;
}) {
  const { machine_id: mid, session_id: sid, cwd } = session;
  const features = useStore((s) => s.features), pinned = useStore((s) => isPinned(session, s.pins)), muted = useStore((s) => isMuted(session, s.mutes));
  const archived = useArchived(mid, sid);
  const [renaming, setRenaming] = useState(false);
  const [info, setInfo] = useState(false);
  // a phone has no column beside the conversation: its task is a row here, and its name is changed in the details
  const rail = useRailControls(), phone = usePhonePage() !== null;
  const terminal = (): MenuItem | undefined => {
    // a stopped Agent comes back in a terminal on its computer (#5521), as its stopped line's Resume brings it back
    if (onTerminal && terminalResume(session) !== "hidden") {
      return { key: "resume", label: t("chat-chatview.resume_in_terminal"), icon: "play", onSelect: () => void resumeInTerminal(mid, sid, onTerminal) };
    }
    const shown = view ? view === "term" : shellOpen;
    const flip = view && onView ? () => onView(shown ? "chat" : "term") : onShell;
    return flip && {
      key: "terminal", label: t(shown ? "chat-title.back_to_chat" : "chat-title.terminal"), icon: shown ? "chat" : "terminal", onSelect: flip,
      hint: view && hasFinePointer() ? chordKeys("terminal-chat") : undefined,
      waiting: terminalWaits && !shown ? t("chat-title.terminal_waits") : undefined,
    };
  };
  return (
    <TitleMenu of={agentKey(session)} lead={<SessionMark s={session} size={14} decorative className="mr-0.5" />} name={name} tip={[name, detail].filter(Boolean).join("\n")} waits={terminalWaits}
      items={() => grouped(
        [
          phone && rail.shown && { key: "tasks", label: t("cockpit.palette_tasks"), icon: "todo", onSelect: rail.toggle },
          Boolean(cwd) && { key: "files", label: t("chat-title.files"), detail: placeWords(session, machineName), icon: "folder", onSelect: () => togglePanel({ kind: "files", mid, sid, cwd }) },
          terminal(),
          onSearch && { key: "search", label: t("chat-title.search"), icon: "search", onSelect: onSearch },
        ],
        ...agentMenuGroups(session, {
          pinned, muted, features, hasDispatch: Boolean(findDispatchTarget(session)),
          restore: archived && { key: "restore", label: t("chat-chatview.restore"), icon: "undo", onSelect: () => void restoreAgent(archived, appArchiveDeps) },
          onRename: phone && onDetails ? undefined : () => setRenaming(true),
          onDetails: onDetails ?? (() => setInfo(true)), detailsHint: background ? t("chat-title.background", { count: background }) : undefined,
        }),
      )}>
      <RenameDialog open={renaming} onClose={() => setRenaming(false)} session={session} />
      <SessionInfoDialog open={info} onClose={() => setInfo(false)} session={session} machineName={machineName} title={name} />
    </TitleMenu>
  );
});
