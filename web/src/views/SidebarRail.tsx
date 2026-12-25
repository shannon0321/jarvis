// ── the dock: the sidebar folded to its icons on a wide screen (#2524) ──
import { type CSSProperties, type ReactNode, useLayoutEffect, useRef, useState } from "react";
import { t } from "../i18n";
import { stateOf } from "../lib/format";
import { openAgent } from "../lib/handoff";
import { needsYouCountLabel } from "../lib/needs-you";
import { href, type Route } from "../lib/router";
import { AgentMark } from "../ui/AgentMark";
import { StatusMark } from "../ui/StatusMark";
import { NavIcon } from "../ui/icons";
import { BINDINGS, formatChord, chordKeys } from "../lib/shortcuts";
import { takeFocusHandoff, toggleSidebarColumn } from "../lib/layout";
import { AssistantSwitcher, useAssistantLine } from "./AssistantSwitcher";
import { Meter, useNearestLimit } from "./UsageBars";
import { useActiveKey, useGo, useNavPages } from "./SidebarParts";
import { type BeatState, useDockAgents } from "./cockpit/dock-agents";
import { useMissionPart } from "./cockpit/mission-context";
import { DockTip, type TipWords, useDockTip } from "./SidebarRailTooltip";

/** The button that folds the sidebar to the dock and opens it again (⌘⌥B by default; the hint follows a rebinding). `dock`:
 *  the dock's tip takes the place of the browser's. */
export function CollapseButton({ collapsed, chord, dock }: { collapsed: boolean; chord?: string; dock?: (label: string, keys?: string) => ReturnType<ReturnType<typeof useDockTip>["by"]> }) {
  const label = collapsed ? t("sidebar.expand") : t("sidebar.collapse");
  // pressed with the focus on it, this one is drawn in place of the other (the dock ⇄ the sidebar) and takes the focus
  const self = useRef<HTMLButtonElement>(null);
  useLayoutEffect(() => {
    if (takeFocusHandoff()) self.current?.focus({ preventScroll: true });
  }, []);
  return (
    <button
      ref={self}
      type="button"
      data-fold-sidebar
      onClick={(e) => toggleSidebarColumn(document.activeElement === e.currentTarget)}
      {...dock?.(label, chord && formatChord(chord))}
      aria-label={label}
      aria-expanded={!collapsed}
      title={dock ? undefined : chord ? `${label} (${formatChord(chord)})` : label}
      className={dock ? "dock-item" : "touch-hit flex size-(--sidebar-row) shrink-0 items-center justify-center rounded-control text-ink-3 transition-[background-color,color,transform] duration-(--dur-touch) hover:bg-hover hover:text-ink active:scale-[0.94]"}
    >
      <NavIcon name="sidebar" />
    </button>
  );
}

/** An Agent on the dock: its letter in its ring, which takes a quarter turn each time the Agent has done something. */
function Beat({ letter, state, movedAt }: { letter: string; state: BeatState; movedAt: number }) {
  const [beat, setBeat] = useState({ movedAt, turns: 0 });
  if (movedAt > beat.movedAt) setBeat({ movedAt, turns: beat.turns + 1 });
  return (
    <span aria-hidden data-s={state} className="beat" style={{ "--turns": beat.turns } as CSSProperties}>
      <svg width="30" height="30" viewBox="0 0 30 30">
        <circle className="beat-track" cx="15" cy="15" r="13.25" />
        {state !== "away" && <circle className="beat-arc" cx="15" cy="15" r="13.25" pathLength="100" strokeDasharray={state === "needs" ? undefined : "72 28"} />}
      </svg>
      <b>{letter}</b>
    </span>
  );
}

/**
 * The dock: the sidebar folded on a wide screen to one column of icons, each where the open sidebar has it: the assistant, search and
 * Main with the number of what needs the owner, then the Agents that ask something or are at work. Folded to concentrate, the owner
 * still sees who works and who is stuck. The way back is on screen, so the fold is kept across reloads (lib/layout.ts); the rest of
 * the Agents is what folds away, and ⌘K finds any of them.
 */
export function SidebarRail({ route, onSearch, onNewAgent }: { route: Route; onSearch: () => void; onNewAgent: () => void }) {
  const { phase, online, total, main, pages } = useNavPages();
  const activeKey = useActiveKey(route);
  const go = useGo();
  const st = main ? stateOf(main) : undefined;
  const needs = useMissionPart((mission) => mission.needs.length);
  const agents = useDockAgents();
  const assistant = useAssistantLine({ phase, online, total });
  const quota = useNearestLimit();
  const { tip, by } = useDockTip();
  // what the tip says of each icon, as of this drawing
  const words: Record<string, TipWords> = {};
  const says = (key: string, title: string, line?: string, keys?: string) => {
    words[key] = { title, line, keys };
    return by(key);
  };
  const link = (key: string, to: Route, name: string, icon: ReactNode, handlers: ReturnType<typeof by>, open?: () => boolean) => (
    <a key={key} href={href(to)} onClick={go(to, open)} {...handlers} aria-label={name} aria-current={activeKey === key ? "page" : undefined} className="dock-item">{icon}</a>
  );

  return (
    <aside className="dock">
      <AssistantSwitcher dock={says("assistant", assistant.name, assistant.line)} phase={phase} online={online} total={total} route={route} pages={pages} />
      <button type="button" onClick={onSearch} {...says("search", t("sidebar.search"), undefined, chordKeys("jump"))} aria-label={t("sidebar.search")} className="dock-item">
        <NavIcon name="search" />
      </button>
      {link("persona", { name: "persona" }, [t("sidebar.main_chat"), needs > 0 && needsYouCountLabel(needs)].filter(Boolean).join(" · "), <>
        <NavIcon name="main" />
        {activeKey === "persona" ? null : needs > 0 ? <span aria-hidden data-main-needs={needs} className="dock-count">{needs}</span>
          : (st === "working" || st === "unread") && <span aria-hidden className="absolute top-0.5 right-0.5 flex"><StatusMark state={st} size="sm" /></span>}
      </>, says("persona", t("sidebar.main_chat"), needs > 0 ? needsYouCountLabel(needs) : undefined, BINDINGS.persona && formatChord(BINDINGS.persona)))}
      <nav aria-label="Agent" className="dock-list scrollbar-none">
        {agents.map(({ key, mid, sid, name, letter, state, line, movedAt }) => link(`s:${key}`, { name: "session", mid, sid }, [name, line].filter(Boolean).join(" · "),
          <Beat letter={letter} state={state} movedAt={movedAt} />, says(`s:${key}`, name, line), () => { openAgent(mid, sid); return true; }))}
        <button type="button" onClick={onNewAgent} {...says("new-agent", t("sidebar.new_agent"))} aria-label={t("sidebar.new_agent")} className="dock-item"><NavIcon name="plus" /></button>
      </nav>
      {/* the quota nearest its limit; a press opens the column, whose foot has them all */}
      {quota && <button type="button" onClick={() => toggleSidebarColumn(false)} {...says("usage", quota.label)} aria-label={quota.label} data-dock-quota className="dock-item">
        <span className="flex w-5 flex-col items-center gap-1"><AgentMark agent={quota.agent} decorative size={15} /><Meter used={quota.used} label={quota.label} line /></span>
      </button>}
      <CollapseButton collapsed chord={BINDINGS["left-sidebar"]} dock={(label, keys) => says("fold", label, undefined, keys)} />
      <DockTip tip={tip} words={tip && words[tip.of]} />
    </aside>
  );
}
