// The left column (DESIGN_SYSTEM.md 3.4): the assistant, whose menu has the pages, then search and a new Agent, Main, the chats
// with colleagues where the server has them, and the Agents in their groups. Folded on a wide screen it is the dock (SidebarRail.tsx).
import { memo, Suspense, useId, type KeyboardEvent } from "react";
import { t } from "../i18n";
import { lazyPage } from "../lib/lazy-page";
import { useRooms } from "../lib/rooms";
import type { Route } from "../lib/router";
import { BINDINGS, chordKeys } from "../lib/shortcuts";
import { NARROW, useMedia } from "../lib/viewport";
import { cx, Kbd } from "../ui/atoms";
import { IconButton } from "../ui/atoms/IconButton";
import { NavIcon } from "../ui/icons";
import { PageHead, usePhonePage } from "../ui/PageHead";
import { AgentList } from "./agents/AgentList";
import { AssistantSwitcher } from "./AssistantSwitcher";
import { MARK, rowClass, useActiveKey, useGo, useNavPages, type GoFn } from "./SidebarParts";
import { CollapseButton } from "./SidebarRail";
import { PersonaRow } from "./SidebarRows";
import { SidebarUsage as SidebarUsageContent } from "./UsageBars";

// a push of what it does not show leaves it alone
const SidebarUsage = memo(SidebarUsageContent);

const PeopleList = lazyPage(() => import("./people/PeopleList").then((m) => m.PeopleList));

/** People stands between Main chat and the Agents once the assistant's server has shared chats. */
function People({ activeKey, go }: { activeKey: string; go: GoFn }) {
  return useRooms().here ? <Suspense fallback={null}><PeopleList activeKey={activeKey} go={go} /></Suspense> : null;
}

/** Up and down go from row to row, as in any list; Enter is the row's own. */
function walk(e: KeyboardEvent<HTMLElement>) {
  const by = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0, row = (e.target as Element).closest(".sidebar-row");
  if (!by || !row || e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  const rows = [...e.currentTarget.querySelectorAll<HTMLElement>(".sidebar-row")].filter((el) => !el.closest("[inert]"));
  e.preventDefault();
  rows[rows.indexOf(row as HTMLElement) + by]?.focus();
}

export function Sidebar({ route, onSearch, onNewAgent, onNavigate }: { route: Route; onSearch: () => void; onNewAgent: () => void; onNavigate?: () => void }) {
  const { main, ...assistant } = useNavPages();
  const narrow = useMedia(NARROW), phone = usePhonePage() !== null, activeKey = useActiveKey(route), go = useGo(onNavigate);
  const who = <AssistantSwitcher {...assistant} route={route} onNavigate={onNavigate} />, label = useId();
  return (
    <aside data-sidebar-rows onKeyDown={walk} className="flex h-full w-full flex-col bg-canvas">
      {phone ? <PageHead className="mb-2">{who}</PageHead> : <div className="mb-1.5 flex items-center gap-1 px-2.5 pt-2.5">
        {who}
        {!narrow && <CollapseButton collapsed={false} chord={BINDINGS["left-sidebar"]} />}
      </div>}
      <div data-sidebar-head className="px-2.5">
        <div className="mb-2 flex items-center gap-0.5">
          <button type="button" onClick={onSearch} aria-labelledby={label} className={cx(rowClass(false), "side-well")}>
            <span className={MARK}><NavIcon name="search" /></span>
            <span id={label} className="min-w-0 flex-1 truncate">{t("sidebar.search")}</span>
            <span className="[@media(hover:none)]:hidden"><Kbd>{chordKeys("jump")}</Kbd></span>
          </button>
          <span data-new-agent><IconButton icon="plus" nav label={t("sidebar.new_agent")} onClick={onNewAgent} className="size-(--sidebar-row)!" /></span>
        </div>
        <PersonaRow active={activeKey === "persona"} seen={activeKey === "persona" && !narrow} go={go} main={main} chord={BINDINGS.persona} />
      </div>
      <People activeKey={activeKey} go={go} />
      <AgentList activeKey={activeKey} go={go} onNavigate={onNavigate} />
      {/* subscription rate-limit windows (#2432): nothing is drawn without data */}
      <SidebarUsage />
    </aside>
  );
}
