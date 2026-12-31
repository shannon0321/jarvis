import { lazy, memo, Suspense } from "react";
import { hanLang } from "../../lib/fonts";
import { t } from "../../i18n";
import { useHerdrTabName } from "../../lib/agents-display";
import { sessionDisplayTab, sessionTitleDetail } from "../../lib/format";
import { multiManager, useRoster } from "../../lib/managers";
import { photoOf, useOwner } from "../../lib/owner";
import type { SessionView } from "../../lib/router";
import { takeoverAction } from "../../lib/turn-upcast";
import type { Session } from "../../lib/types";
import { backgroundCount } from "../../lib/workflows";
import { AssistantPhoto } from "../../ui/AssistantAvatar";
import { cx, IconButton } from "../../ui/atoms";
import { HomeButton } from "../../ui/PageHead";
import { RailFold, RailToggle } from "../cockpit/RailStrip";
import { SidebarButton } from "../ShellSwitch";
import { AgentTitle, MainTitle, TITLE, TITLE_ROW } from "./ConversationTitle";

export const TakeoverAction = lazy(() => import("./TakeoverAction"));

/** The head of a conversation: its name, which opens its menu (ConversationTitle.tsx), and one button, the column's; on a phone Back
 *  before the name, and the way to Main at the end. It takes session controls independently of transcript updates. A terminal in the
 *  conversation's place has a way back to it here. */
export const Header = memo(function Header({
  session, title, machineName, main, onSearch, view, onView, onTerminal, onShell, shellOpen, chatWaits, terminalWaits,
}: {
  /** None while it is not read yet, and for one the hub no longer has: its name is no button then. */
  session?: Session;
  title: string;
  machineName: string;
  /** Persona's main conversation, which has a menu of its own. */
  main: boolean;
  /** "Find in chat" (ChatSearch.tsx). */
  onSearch?: () => void;
  /** On an agent's page with a terminal to show: the view in the middle, and how to change it. */
  view?: SessionView;
  onView?: (view: SessionView) => void;
  /** Shows the agent's terminal as its stopped line's Terminal does (in place, or its page's terminal view). */
  onTerminal?: () => void;
  onShell?: () => void;
  shellOpen?: boolean;
  /** The conversation has something that wants an answer while the terminal is shown. */
  chatWaits?: boolean;
  /** The terminal waits on a dialog (lib/session-view.ts terminalWaits, #7343). */
  terminalWaits?: boolean;
}) {
  const preferTab = useHerdrTabName();
  // the name of the row that opened it; with several assistants, whose it is: a phone hides the sidebar's head
  const photo = photoOf(useOwner(), "assistant_photo");
  const several = multiManager(useRoster());
  const name = main ? (several ? title : t("sidebar.main_chat")) : session && sessionDisplayTab(session, preferTab) || title;
  const back = view === "term" && onView ? () => onView("chat") : shellOpen ? onShell : undefined;
  return (
    <>
      <header className="@container flex min-h-12 shrink-0 items-center gap-1.5 border-b border-line/70 bg-page px-3 sm:gap-2 sm:px-4">
        <SidebarButton />
        <div data-chat-title-row className={TITLE_ROW}>
          {main && photo && <AssistantPhoto src={photo} size={20} className="ml-2" />}
          {!session ? <h1 lang={hanLang(name)} data-chat-title className={cx(TITLE, "max-w-full truncate px-2 leading-8")}>{name}</h1>
            : main ? <MainTitle session={session} name={name} machineName={machineName} onSearch={onSearch} onShell={onShell} shellOpen={shellOpen} />
              : <AgentTitle session={session} name={name} detail={sessionTitleDetail(session, preferTab)} machineName={machineName} onSearch={onSearch}
                view={view} onView={onView} onTerminal={onTerminal} onShell={onShell} shellOpen={shellOpen} terminalWaits={terminalWaits}
                background={backgroundCount(session)} />}
        </div>
        <div className="contents">
          {back && (
            <span className="relative flex shrink-0">
              <IconButton icon="chat" iconSize={18} label={t("chat-title.back_to_chat")} onClick={back} />
              {chatWaits && <span aria-hidden data-chat-waits className="pointer-events-none absolute top-0.5 right-0.5 size-1.5 rounded-full bg-amber" />}
            </span>
          )}
          {!main && session && takeoverAction(session) &&
            <Suspense fallback={null}><TakeoverAction key={`${session.machine_id}:${session.session_id}`} session={session} /></Suspense>}
          <RailToggle />
          <HomeButton />
        </div>
      </header>
      <RailFold />
    </>
  );
});
