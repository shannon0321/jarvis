// The shell's side of the keyboard shortcuts (lib/shortcuts.ts): what each command does here,
// and the one keydown listener that dispatches them. Mounted once, by the shell.
import { useEffect, useRef } from "react";
import { t } from "../i18n";
import { adjacentTab, machineAt, panelToggle, terminalChat, type PaneRef } from "./shortcut-nav";
import { closeHelp, toggleHelp } from "./shortcut-help";
import { focusInColumn, toggleMaximized, toggleSidebarColumn } from "./layout";
import { closePalette, getPalette, togglePalette, type PaletteMode } from "./palette";
import { closePanel, getPanel, openPanel, type Panel } from "./panel";
import { navigate, type Route } from "./router";
import { canShowTerminal, readView, resolveView } from "./session-view";
import { setAllFolded, stepSidebarRow } from "./sidebar-api";
import { focusWaitingCard } from "./card-keys";
import { dispatchKey, registerShortcut } from "./shortcuts";
import { getSession, getState } from "./store";

export interface ShortcutContext {
  route: Route;
  /** The conversation on the page. */
  pane?: PaneRef;
  /** A phone-width screen: the sidebar is a drawer, there is no column to fold. */
  narrow: boolean;
  toggleDrawer: () => void;
  closeDrawer: () => void;
  /** Opens Settings, or goes back from them. */
  toggleSettings: () => void;
  /** Folds the mission rail or stands it up. */
  toggleRail: () => void;
}

/** ⌘K / ⌘⇧P and ⌘/: the palette and the shortcut help take each other's place, never one over the other (with two
 *  modals stacked Esc and Tab serve only the top one, and the one under it waits behind for its own Esc). Closing one and
 *  opening the other in one render gives the focus back where the first was opened from (ui/overlay.ts useModalFocus). */
export function paletteKey(mode: PaletteMode) {
  closeHelp();
  togglePalette(mode);
}
export function helpKey() {
  if (getPalette().open) closePalette();
  toggleHelp();
}

/** The panel ⌘B closed last, to bring back. */
let lastPanel: Panel | null = null;

/** An overview-origin detail is valid only while that overview is open. Invalidate its visible and Cmd+B-remembered
 * states together when the origin goes away; a list-origin detail and an unrelated remembered panel stay untouched. */
export function invalidateOverviewPanel(mid: string, sid: string) {
  const dependent = (p: Panel | null) => p?.kind === "background" && p.from === "overview" && p.mid === mid && p.sid === sid;
  if (dependent(lastPanel)) lastPanel = null;
  if (dependent(getPanel())) closePanel();
}

/** The narrow layout's sidebar drawer's label (views/SidebarColumn.tsx): a modal dialog the page's shortcuts don't stand
 *  aside for. */
export const SIDEBAR_LABEL = t("lib-use-shortcuts.sidebar");

/** A dialog or the palette is open: the shortcuts that act on the page stand aside. */
function overlayOpen(doc: Pick<Document, "querySelector"> = document): boolean {
  return Boolean(doc.querySelector(`[data-shortcut-layer], [role="dialog"][aria-modal="true"]:not([aria-label=${JSON.stringify(SIDEBAR_LABEL)}])`));
}

const visible = (el: Element) => el.getClientRects().length > 0;

/** ⌘I: the conversation's input box, else the terminal that is showing. */
function focusInput(route: Route): boolean {
  const chat = ["session", "tab", "persona", "agents"].includes(route.name);
  const box = chat ? [...document.querySelectorAll<HTMLTextAreaElement>("main textarea:not(.xterm-helper-textarea)")].find((t) => !t.disabled && visible(t)) : undefined;
  const el = box ?? [...document.querySelectorAll<HTMLTextAreaElement>(".xterm-helper-textarea")].find((t) => visible(t.closest(".xterm") ?? t));
  if (!el) return false;
  el.focus();
  return true;
}

/** Registers the commands while the shell is mounted, and listens for the keys that run them. */
export function useShortcuts(ctx: ShortcutContext) {
  const at = useRef(ctx);
  at.current = ctx;

  useEffect(() => {
    const off = [
      registerShortcut("jump", () => paletteKey("jump")),
      registerShortcut("commands", () => paletteKey("command")),
      registerShortcut("help", helpKey),
      registerShortcut("settings", () => at.current.toggleSettings()),
      registerShortcut("persona", () => {
        navigate({ name: "persona" });
        // a route change closes the drawer; already on Main it would stay open over it
        at.current.closeDrawer();
      }),
      registerShortcut("machine", ({ digit }) => {
        const m = machineAt(getState().machines, digit ?? 0);
        if (!m) return false;
        navigate({ name: "machine", mid: m.id });
      }),
      registerShortcut("left-sidebar", () => {
        if (at.current.narrow) at.current.toggleDrawer();
        else toggleSidebarColumn(focusInColumn());
      }),
      registerShortcut("rail", () => at.current.toggleRail()),
      registerShortcut("maximize", () => (at.current.narrow ? false : void toggleMaximized())),
      registerShortcut("terminal-chat", () => {
        const { route, pane } = at.current;
        const can = !!pane && canShowTerminal(getSession(pane.mid, pane.sid));
        const url = route.name === "session" || route.name === "tab" ? route.view : undefined;
        const to = terminalChat(route, pane ? resolveView(url, readView(pane.mid, pane.sid), can) : "chat", can);
        if (!to) return false;
        // on an agent's page the view changes in place: Back leaves the page, it does not undo each switch
        navigate(to.go, route.name === "session" || route.name === "tab");
      }),
      registerShortcut("right-panel", () => {
        const current = getPanel();
        const pane = at.current.pane;
        const to = panelToggle(current, lastPanel, pane, pane ? getSession(pane.mid, pane.sid)?.cwd : undefined);
        if (!to) return false;
        if ("close" in to) {
          lastPanel = current;
          closePanel();
        } else openPanel(to.open);
      }),
      registerShortcut("focus-input", () => focusInput(at.current.route)),
      // the card then answers on its own keys (lib/card-keys.ts, Interactions.tsx)
      registerShortcut("focus-card", () => focusWaitingCard()),
      registerShortcut("prev-tab", () => step(-1)),
      registerShortcut("next-tab", () => step(1)),
      registerShortcut("prev-row", () => stepSidebarRow(-1)),
      registerShortcut("next-row", () => stepSidebarRow(1)),
      registerShortcut("collapse-tree", () => setAllFolded(true)),
      registerShortcut("expand-tree", () => setAllFolded(false)),
    ];
    function step(dir: 1 | -1): boolean | void {
      const s = getState();
      const to = adjacentTab(s.machines, Object.values(s.sessions).flat(), at.current.pane, dir);
      if (!to) return false;
      navigate(to);
    }
    const key = (e: KeyboardEvent) => void dispatchKey(e, { overlay: overlayOpen() });
    addEventListener("keydown", key);
    return () => {
      removeEventListener("keydown", key);
      off.forEach((f) => f());
    };
  }, []);
}
