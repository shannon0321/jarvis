// Every plain terminal of every computer (#4754): the list, and beside it the terminal opened from it by its `pane:`
// address. A running Agent's terminal is on the Agent's own page.
import { useEffect, useMemo, useRef, useState } from "react";
import { api, enc, errorText } from "../../lib/api";
import { computerIcon } from "../../lib/computer-icon";
import { useScopedMachines } from "../../lib/current-assistant";
import { href, navigate, onLinkClick, type Route } from "../../lib/router";
import { openPanel } from "../../lib/panel";
import { refresh as refreshSessions, useStore } from "../../lib/store";
import { usePanes, type Listing } from "../../lib/terminal-panes";
import { buildTerminalTree, homeShellHost, keepOnlyShown, keepRecent, paneCwd, paneTrail, sameTerminal, type OpenTerminal, type TermSpace } from "../../lib/terminals";
import type { Machine } from "../../lib/types";
import { NARROW, useMedia } from "../../lib/viewport";
import { finishedCount } from "../../lib/terminal-list";
import { Button, Collapse, cx, IconButton, toast } from "../../ui/atoms";
import { contextMenuProps } from "../../ui/context-menu";
import type { MenuAt } from "../../ui/menu-model";
import { machineNode, termPaneNode, termSpaceNode, termTabNode, type MenuNode } from "../../lib/node-actions";
import { useFolded } from "../../lib/use-folded";
import { NodeMenu } from "../NodeMenu";
import { onNodeChanged, setKnownTree } from "../../lib/node-palette";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { Empty } from "../session/files/parts";
import { TerminalPanel } from "../session/TerminalPanel";
import { EmptyHead, PageBar, PageHead, usePhonePage } from "../../ui/PageHead";
import { useCloseFinished } from "./CloseFinished";
import { standaloneShells, type ShellSpace, type ShellTab } from "./work-terminal-layout";
import { t } from "../../i18n";

const LIST: Route = { name: "terminal" };

export function TerminalPage({ route }: { route: Extract<Route, { name: "terminal" }> }) {
  const machines = useScopedMachines();
  const allMachines = useStore((s) => s.machines);
  const sessions = useStore((s) => s.sessions);
  const newSpace = useStore((s) => s.features.includes("pane_new_space"));
  const addressed = route.mid;
  // A bookmarked terminal may name another assistant's computer. Only the current one's are listed.
  const targets = addressed && !machines.some((m) => m.id === addressed) ? allMachines.filter((m) => machines.includes(m) || m.id === addressed) : machines;
  const { listing, busy, refresh, reload } = usePanes(targets);
  const [menu, setMenu] = useState<{ node: MenuNode; at: MenuAt; header?: string } | null>(null);
  const shown: OpenTerminal | undefined = route.mid && route.id ? { mid: route.mid, id: route.id } : undefined;
  const phone = usePhonePage() !== null;
  const narrow = useMedia(NARROW);

  const trees = useMemo(() => {
    const out: Record<string, TermSpace[]> = {};
    for (const m of targets) out[m.id] = buildTerminalTree(listing[m.id]?.data, sessions[m.id] ?? []);
    return out;
  }, [targets, listing, sessions]);

  // Node commands in the palette see every pane, the running Agents' ones too, which the list leaves out.
  useEffect(() => {
    for (const m of targets) setKnownTree(m.id, trees[m.id] ?? []);
  }, [targets, trees]);
  useEffect(() => onNodeChanged(() => void refresh()), [refresh]);

  // The terminals opened last stay mounted, so going back to one shows it as it was.
  const [open, setOpen] = useState<OpenTerminal[]>([]);
  const shownKey = shown ? `${shown.mid}\n${shown.id}` : "";
  useEffect(() => {
    if (shown) setOpen((list) => keepRecent(list, shown));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the key describes the open terminal
  }, [shownKey]);
  const current = useRef(shown);
  current.current = shown;
  useEffect(() => {
    const hide = () => document.visibilityState === "hidden" && setOpen((list) => keepOnlyShown(list, current.current));
    document.addEventListener("visibilitychange", hide);
    return () => document.removeEventListener("visibilitychange", hide);
  }, []);
  const opened = useRef(new Map<string, number>());
  const stable = [...open].sort((a, b) => {
    for (const item of [a, b]) if (!opened.current.has(`${item.mid}\n${item.id}`)) opened.current.set(`${item.mid}\n${item.id}`, opened.current.size);
    return opened.current.get(`${a.mid}\n${a.id}`)! - opened.current.get(`${b.mid}\n${b.id}`)!;
  });
  // in a workspace, or (no workspace yet) the node opens one in the home folder
  const opening = useRef(false);
  const openShell = async (mid: string, at: { kind: string; workspace_id: string } | { kind: string; cwd: "~"; new_space: true }) => {
    if (opening.current) return;
    opening.current = true;
    try {
      const r = await api<{ terminal: string }>(`/machines/${enc(mid)}/panes`, { method: "POST", json: at });
      void reload([mid]);
      navigate({ name: "terminal", mid, id: r.terminal });
    } catch (e) {
      toast(t("terminal-terminalpage.new_failed", { error: errorText(e) }), "error");
    } finally {
      opening.current = false;
    }
  };

  // "Close finished terminals" (#4754): previewed, confirmed, then exactly those (CloseFinished.tsx)
  const finished = useCloseFinished({ spacesOf: (id) => trees[id] ?? [], reload: (id) => void reload([id]) });

  return (
    <div className="flex h-full min-w-0 flex-col">
      <PageHead className={shown && "max-lg:hidden"}>
        {/* on a wide screen the head is as wide as the list: its button stands over the list's own, not over the terminal's */}
        <h1 className="min-w-0 flex-1 truncate text-[14px] font-semibold text-ink lg:w-[257px] lg:flex-none">{t("terminal-terminalpage.terminals")}</h1>
        <IconButton icon="retry" label={t("terminal-terminalpage.refresh")} onClick={() => void refresh()} busy={busy} />
      </PageHead>
      {shown && (phone ? <EmptyHead /> :
        <a href={href(LIST)} onClick={(e) => onLinkClick(e, LIST)} className="touch-hit flex h-12 shrink-0 items-center gap-2 border-b border-line px-3 text-[13px] text-accent-ink lg:hidden">
          <Icon name="arrowLeft" size={14} />{t("terminal-terminalpage.back_terminals")}
        </a>
      )}
      <div className="relative flex min-h-0 flex-1">
        <section aria-label={t("terminal-terminalpage.terminals")} data-terminals-list inert={(shown && narrow) || undefined} className={cx("min-h-0 w-full min-w-0 scroll-p-ring overflow-y-auto overscroll-contain px-2 pb-3 lg:w-[320px] lg:shrink-0 lg:border-r lg:border-line", shown && "max-lg:invisible max-lg:absolute max-lg:inset-0")}>
          {!machines.some((m) => m.online) && <p className="px-2.5 py-2 text-[12px] text-ink-3">{t("terminal-terminalpage.none_online")}</p>}
          {machines.filter((m) => m.online).map((m) => (
            <MachineBlock
              key={m.id}
              machine={m}
              named={machines.length > 1}
              spaces={listing[m.id]?.error ? [] : standaloneShells(trees[m.id] ?? [])}
              listing={listing[m.id]}
              loading={busy}
              shown={shown}
              finished={listing[m.id]?.error ? 0 : finishedCount(trees[m.id] ?? [])}
              closing={finished.previewing === m.id}
              onCloseFinished={() => void finished.start(m.id)}
              onOpenShell={(sp) => void openShell(m.id, { kind: sp.host, workspace_id: sp.id })}
              onNewShell={newSpace ? (kind) => void openShell(m.id, { kind, cwd: "~", new_space: true }) : undefined}
              onRetry={() => void refresh()}
              open={(node, at, header, toggle) => setMenu((prev) => (toggle && at.anchor && prev?.at.anchor === at.anchor ? null : { node, at, header }))}
            />
          ))}
        </section>
        {menu && (
          <NodeMenu node={menu.node} at={menu.at} header={menu.header} onClose={() => setMenu(null)}
            changed={() => { void refresh(); void refreshSessions().catch(() => {}); }} />
        )}
        <div className={cx("relative flex min-h-0 min-w-0 flex-1 flex-col", !shown && "max-lg:hidden")}>
          {stable.map((item) => {
            const on = sameTerminal(item, shown);
            const spaces = trees[item.mid] ?? [];
            const cwd = paneCwd(spaces, item.id);
            return (
              <div key={`${item.mid}\n${item.id}`} inert={!on || undefined} className={cx("absolute inset-0 flex flex-col", !on && "pointer-events-none invisible")}>
                {/* the way back is in the page's own bar */}
                <PageBar.Provider value={null}><TerminalPanel mid={item.mid} sid={item.id} label={paneTrail(spaces, item.id) || undefined} cwd={cwd}
                  onFiles={() => openPanel({ kind: "files", mid: item.mid, sid: item.id.startsWith("pane:") ? "" : item.id, cwd })} /></PageBar.Provider>
              </div>
            );
          })}
          {!shown && <Empty icon="terminal" title={t("terminal-terminalpage.pick_terminal")} detail={t("terminal-terminalpage.pick_terminal_detail")} />}
        </div>
      </div>
      {finished.dialog}
    </div>
  );
}

/** A fold's chevron, in the room the row leaves on its left (no row moves for it): on hover, and on a touch screen; a
 *  folded row shows it. */
function FoldMark({ folded, className }: { folded: boolean; className: string }) {
  return <Chevron open={!folded} size={9} className={cx("pointer-events-none absolute text-ink-3 group-hover/fold:opacity-100 [@media(hover:none)]:opacity-100", folded ? "opacity-100" : "opacity-0", className)} />;
}

/** A row's ⋯ (the menu for a touch screen and for a mouse that has not right clicked): on hover, always on a touch screen. */
function MoreButton({ label, onOpen, className = "" }: { label: string; onOpen: (el: HTMLElement) => void; className?: string }) {
  return (
    <button
      type="button"
      aria-label={label}
      aria-haspopup="menu"
      title={t("terminal-terminalpage.more")}
      onClick={(e) => onOpen(e.currentTarget.parentElement ?? e.currentTarget)}
      className={cx(
        "touch-hit absolute top-1/2 right-1 z-10 hidden size-6 -translate-y-1/2 items-center justify-center rounded-[6px] bg-hover text-ink-3 hover:bg-hover-2 hover:text-ink focus-visible:flex group-hover/fold:flex [@media(hover:none)]:flex [@media(hover:none)]:bg-transparent",
        className,
      )}
    >
      <Icon name="more" size={14} />
    </button>
  );
}

interface Menus {
  /** `toggle`: from a ⋯, which closes its own menu again. */
  open: (node: MenuNode, at: MenuAt, header?: string, toggle?: boolean) => void;
}

function MachineBlock({
  machine,
  named,
  spaces,
  listing,
  loading,
  shown,
  finished,
  closing,
  onCloseFinished,
  onOpenShell,
  onNewShell,
  onRetry,
  open,
}: {
  machine: Machine;
  named: boolean;
  spaces: ShellSpace[];
  listing?: Listing;
  loading: boolean;
  shown?: OpenTerminal;
  /** How many of its terminals stopped Agents left (#4754): "Close finished terminals" shows when there are any. */
  finished: number;
  closing: boolean;
  onCloseFinished: () => void;
  onOpenShell: (space: TermSpace) => void;
  /** A terminal on a computer with no workspace yet, in the engine `kind` (the node opens one in the home folder);
   *  absent where the hub lacks `pane_new_space`. */
  onNewShell?: (kind: string) => void;
  onRetry: () => void;
} & Menus) {
  const mid = machine.id;
  const [folded, toggle] = useFolded(`term:m:${mid}`);
  const hide = named && folded;
  const name = machine.name;
  const empty = Boolean(machine.online && listing?.data && !listing.error && spaces.length === 0);
  const homeKind = empty && onNewShell ? homeShellHost(listing?.data) : undefined;
  const newShell = homeKind && onNewShell ? () => onNewShell(homeKind) : undefined;
  const node = machineNode(machine, { fold: { folded, toggle }, onRefresh: onRetry, onOpenShell: newShell });
  return (
    <div className="mt-2">
      {named && (
        <div className="group/fold relative flex h-7 items-center pointer-coarse:min-h-11" {...contextMenuProps((at) => open(node, at, name))}>
          <button type="button" aria-expanded={!hide} onClick={toggle} className="touch-hit flex h-7 min-w-0 flex-1 items-center gap-2 px-2.5 text-left pointer-coarse:min-h-11 pointer-coarse:pl-3.5">
            <Icon name={computerIcon(machine)} size={12} className={machine.online ? "text-ink-2" : "text-ink-3"} />
            <span className={cx("min-w-0 flex-1 truncate text-[12.5px] font-semibold", machine.online ? "text-ink" : "text-ink-3")}>{machine.name}</span>
            {!machine.online && <span className="shrink-0 whitespace-nowrap text-[11px] text-ink-3">{t("terminal-terminalpage.offline")}</span>}
          </button>
          <FoldMark folded={hide} className="top-1/2 left-0.5 -translate-y-1/2" />
          <MoreButton label={t("terminal-terminalpage.actions_for", { name })} onOpen={(el) => open(node, { anchor: el }, name, true)} />
        </div>
      )}
      <Collapse open={!hide}>
        <div inert={hide || undefined}>
          {machine.online && !listing && loading && <p className="px-2.5 py-2 text-[12px] text-ink-3">{t("terminal-terminalpage.loading")}</p>}
          {machine.online && listing?.error && (
            <p className="flex items-center gap-2 px-2.5 py-2 text-[12px] text-red">
              <span className="min-w-0 flex-1 truncate" title={listing.error}>{listing.error}</span>
              <button type="button" onClick={onRetry} className="shrink-0 whitespace-nowrap rounded-control px-2 py-0.5 text-ink-2 hover:bg-hover hover:text-ink">
                {t("terminal-terminalpage.retry")}
              </button>
            </p>
          )}
          {empty && (
            <p className="flex items-center gap-2 px-2.5 py-2 text-[12px] text-ink-3">
              <span className="min-w-0 flex-1">{t(newShell ? "terminal-terminalpage.no_panes" : "terminal-terminalpage.no_panes_agent")}</span>
              {newShell && (
                <button type="button" onClick={newShell} className="shrink-0 whitespace-nowrap rounded-control px-2 py-0.5 text-accent-ink hover:bg-hover">
                  {t("terminal-terminalpage.new_terminal")}
                </button>
              )}
            </p>
          )}
          {finished > 0 && (
            <div className="flex px-1 pt-1">
              <Button tone="quiet" icon="x" busy={closing} onClick={onCloseFinished}>{t("terminal-terminalpage.close_finished")}</Button>
            </div>
          )}
          {spaces.map((sp) => (
            <SpaceBlock key={`${sp.host}/${sp.id}`} machine={machine} sp={sp} shown={shown} onOpenShell={onOpenShell} open={open} />
          ))}
        </div>
      </Collapse>
    </div>
  );
}

function SpaceBlock({ machine, sp, shown, onOpenShell, open }: { machine: Machine; sp: ShellSpace; shown?: OpenTerminal; onOpenShell: (space: TermSpace) => void } & Menus) {
  const mid = machine.id;
  const [folded, toggle] = useFolded(`term:w:${mid}/${sp.host}:${sp.label}`);
  const hide = folded;
  const node = termSpaceNode(mid, sp, machine.online, { fold: { folded, toggle }, onOpenShell: sp.canOpen ? () => onOpenShell(sp) : undefined });
  return (
    <div className="mt-1">
      <div className="group/fold relative flex h-7 items-center gap-1.5 pr-1 pl-2.5 pointer-coarse:min-h-11 pointer-coarse:pl-3.5" {...contextMenuProps((at) => open(node, at, t("terminal-terminalpage.space_header", { name: sp.label })))}>
        <button type="button" aria-expanded={!hide} onClick={toggle} className="touch-hit flex h-7 min-w-0 flex-1 items-center gap-1.5 text-left pointer-coarse:min-h-11">
          <Icon name="layers" size={12} className="shrink-0 text-ink-3" />
          <span className="min-w-0 truncate text-[12px] font-medium text-ink-2">{sp.label}</span>
          {sp.branch && <span className="min-w-0 shrink truncate rounded-chip bg-field px-1.5 text-[10.5px] text-ink-3">{sp.branch}</span>}
          <span className="flex-1" />
        </button>
        <FoldMark folded={hide} className="top-1/2 left-0.5 -translate-y-1/2" />
        {sp.canOpen && <IconButton icon="plus" label={t("terminal-terminalpage.new_in_space", { name: sp.label })} size={24} iconSize={13} onClick={() => onOpenShell(sp)} />}
        <MoreButton label={t("terminal-terminalpage.actions_for", { name: sp.label })} onOpen={(el) => open(node, { anchor: el }, t("terminal-terminalpage.space_header", { name: sp.label }), true)} className="right-8" />
      </div>
      <Collapse open={!hide}>
        <div inert={hide || undefined}>
          {sp.tabs.map((t) => (
            <TabBlock key={t.id} machine={machine} sp={sp} t={t} shown={shown} open={open} />
          ))}
        </div>
      </Collapse>
    </div>
  );
}

function TabBlock({ machine, sp, t: tab, shown, open }: { machine: Machine; sp: ShellSpace; t: ShellTab; shown?: OpenTerminal } & Menus) {
  const mid = machine.id;
  const labelled = sp.tabs.length > 1 || tab.source.panes.length > 1; // the tab's name is shown (and folds) when it tells tabs or panes apart
  const [folded, toggle] = useFolded(`term:t:${mid}/${sp.host}:${sp.label}/${tab.label}`);
  const hide = labelled && folded;
  const tabNode = termTabNode(mid, sp, tab.source, machine.online, { fold: labelled ? { folded, toggle } : undefined });
  const tabHeader = t("terminal-terminalpage.tab_header", { name: tab.label });
  return (
    <div>
      {labelled && (
        <div className="group/fold relative" {...contextMenuProps((at) => open(tabNode, at, tabHeader))}>
          <button type="button" aria-expanded={!hide} onClick={toggle} className="touch-hit block w-full truncate px-2.5 pt-1 pl-7 text-left text-[11px] text-ink-3 pointer-coarse:flex pointer-coarse:min-h-11 pointer-coarse:items-center pointer-coarse:pt-0 pointer-coarse:pl-8">
            {tab.label}
          </button>
          <FoldMark folded={hide} className="top-[calc(50%+2px)] left-4 -translate-y-1/2" />
          {tab.source.panes.length > 1 && <MoreButton label={t("terminal-terminalpage.actions_for", { name: tab.label })} onOpen={(el) => open(tabNode, { anchor: el }, tabHeader, true)} />}
        </div>
      )}
      <Collapse open={!hide}>
        <div inert={hide || undefined}>
          {tab.panes.map((p) => {
            const to: Route = { name: "terminal", mid, id: p.id };
            const on = sameTerminal(shown, { mid, id: p.id });
            // a tab with one pane is that pane: its menu has the tab's rename and close too
            const node = tab.source.panes.length === 1 ? termTabNode(mid, sp, tab.source, machine.online) : termPaneNode(mid, sp, tab.source, p, machine.online);
            const header = tab.source.panes.length === 1 ? tabHeader : p.title;
            return (
              <div key={p.id} className="group/fold relative">
                <a
                  href={href(to)}
                  onClick={(e) => onLinkClick(e, to)}
                  aria-current={on ? "page" : undefined}
                  {...contextMenuProps((at) => open(node, at, header))}
                  className={cx("flex min-h-9 items-center gap-2.5 rounded-[7px] py-1 pr-2.5 pl-7 transition-colors", on ? "bg-hover" : "hover:bg-hover")}
                >
                  <span className="flex size-4 shrink-0 items-center justify-center text-ink-3">
                    <Icon name="terminal" size={13} />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className={cx("block truncate text-[12.5px]", on ? "font-medium text-ink" : "text-ink")}>{p.title}</span>
                    {p.detail && <span className="block truncate text-[11px] text-ink-3">{p.detail}</span>}
                  </span>
                </a>
                <MoreButton label={t("terminal-terminalpage.actions_for", { name: p.title })} onOpen={(el) => open(node, { anchor: el }, header, true)} />
              </div>
            );
          })}
        </div>
      </Collapse>
    </div>
  );
}
