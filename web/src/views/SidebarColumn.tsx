// The sidebar beside the page: a column on a wide screen, folded to its icons or dragged to a width of its own, and a
// drawer over the page on a narrow one (#1996), which on a phone is as wide as the screen: a page that comes from the left.
import { useEffect, useId, useMemo, useRef, type RefObject } from "react";
import { useCloseOnBack } from "../lib/back-close";
import { drawerA11y, focusBack, useDrawerDrag } from "../lib/drawer";
import { onOpenSidebarDrawer } from "../lib/handoff";
import { sidebarRail, sidebarShown, useLayout } from "../lib/layout";
import { SCRIM_FADE, useLingers } from "../lib/lingers";
import { openPalette } from "../lib/palette";
import type { Route } from "../lib/router";
import { SIDEBAR_LABEL } from "../lib/use-shortcuts";
import { cx } from "../ui/atoms";
import { focusables, trapTabIn } from "../ui/overlay";
import { PageBar } from "../ui/PageHead";
import { PageBoundary } from "./PageBoundary";
import { Sidebar } from "./Sidebar";
import { SidebarResize } from "./ColumnResize";
import { SidebarRail } from "./SidebarRail";
import { useSidebarFold } from "./sidebar-fold";

export function SidebarColumn({ route, narrow, under, drawer, setDrawer, onNewAgent, shell, page, beside }: {
  route: Route;
  narrow: boolean;
  /** On a phone: what the page under it is called. */
  under?: string;
  drawer: boolean;
  setDrawer: (open: boolean) => void;
  onNewAgent: () => void;
  shell: RefObject<HTMLElement | null>;
  /** The page beside it: a finger pulls the drawer out from there. */
  page: RefObject<HTMLElement | null>;
  /** The width what stands on the page's other side needs (ColumnResize.tsx). */
  beside: number;
}) {
  const layout = useLayout();
  const bar = useMemo(() => under === undefined ? null : { name: SIDEBAR_LABEL, under, phone: {} }, [under]);
  const id = useId();
  const box = useRef<HTMLDivElement>(null);
  const scrim = useRef<HTMLDivElement>(null);
  const close = () => setDrawer(false);
  // The scrim leaves the page once it has faded out (#2102): kept there at opacity 0, iOS took its colour for the status
  // bar strip of the installed app.
  const scrimShown = useLingers(drawer, SCRIM_FADE);
  const a11y = drawerA11y(narrow, drawer);
  const rail = !narrow && sidebarRail(layout);
  useSidebarFold(box, rail);
  useEffect(() => {
    if (!narrow) setDrawer(false);
  }, [narrow, setDrawer]);
  useEffect(() => onOpenSidebarDrawer(() => {
    if (narrow) setDrawer(true);
  }), [narrow, setDrawer]);
  useDrawerDrag({
    root: shell, drawer: box, scrim, open: drawer, setOpen: setDrawer, enabled: narrow,
    scope: (at) => [page, box, scrim].some((r) => r.current?.contains(at)),
  });
  useCloseOnBack(drawer, close, narrow && !bar);
  // Its Search hands over to the palette: closed in the same commit, the drawer's history entry becomes the palette's
  // (lib/back-close.ts), so one Back closes the palette, and a pick's page replaces it with no copy of this page left under.
  // On a phone it is the page Back leads to, from the palette and from whatever is picked here.
  const picked = bar ? undefined : close;
  const search = () => {
    picked?.();
    openPalette("jump");
  };
  // Esc closes it (a menu or a dialog over it closes first); Tab stays in it, like a dialog's
  useEffect(() => {
    if (!a11y.modal) return;
    const key = (e: KeyboardEvent) => {
      if (document.querySelector("[role=menu]") || document.querySelectorAll("[role=dialog]").length > 1) return;
      if (e.key === "Tab" && box.current) {
        const list = focusables(box.current);
        const to = trapTabIn(box.current, list, e.shiftKey);
        if (to === null) return;
        e.preventDefault();
        list[to]?.focus();
        return;
      }
      if (e.key !== "Escape") return;
      e.preventDefault();
      e.stopPropagation();
      setDrawer(false);
    };
    addEventListener("keydown", key, true);
    return () => removeEventListener("keydown", key, true);
  }, [a11y.modal, setDrawer]);
  // open, focus moves into it; shut, back to what opened it
  const opener = useRef<HTMLElement | null>(null);
  useEffect(() => {
    const el = box.current;
    if (!el || !narrow) return;
    if (drawer) {
      opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      // the column itself, as every modal does: Tab goes on from there, and no button is ringed that nobody went to
      el.focus({ preventScroll: true });
      return;
    }
    const back = focusBack(opener.current, document.activeElement, el.contains(document.activeElement), document.body);
    opener.current = null;
    back?.focus({ preventScroll: true });
  }, [drawer, narrow]);

  return <>
    <div
      ref={box}
      id={id}
      data-sidebar-column
      role={a11y.modal ? "dialog" : undefined}
      aria-modal={a11y.modal || undefined}
      aria-label={a11y.modal ? SIDEBAR_LABEL : undefined}
      inert={a11y.inert || undefined}
      tabIndex={a11y.modal ? -1 : undefined}
      className={cx(
        "outline-none fixed inset-y-0 left-0 z-30 w-[284px] border-r border-line transition-transform ease-out-strong max-lg:w-[min(calc(100%_-_2.75rem_-_env(safe-area-inset-right)),calc(25rem_+_env(safe-area-inset-left)))] max-sm:w-full max-sm:border-r-0 max-lg:bg-canvas max-lg:pb-[env(safe-area-inset-bottom)] max-lg:pl-[env(safe-area-inset-left)] lg:relative lg:z-auto lg:translate-x-0 lg:shadow-none",
        // the usage details extend past the sidebar over the page
        "lg:has-[[data-usage-popover]]:z-40",
        // the curve and the times are classes: a finger's drag clears the inline transition when it lets go (lib/drawer.ts)
        drawer ? "translate-x-0 shadow-overlay duration-(--dur-layout)" : "-translate-x-full duration-[210ms]",
        rail ? "lg:w-14" : "lg:w-[var(--column-w,284px)]",
        !sidebarShown(layout) && "lg:hidden",
      )}
    >
      <PageBoundary page="sidebar">
        {rail ? <SidebarRail route={route} onSearch={() => openPalette("jump")} onNewAgent={onNewAgent} />
          : <PageBar.Provider value={bar}><Sidebar route={route} onSearch={search} onNewAgent={onNewAgent} onNavigate={picked} /></PageBar.Provider>}
      </PageBoundary>
      {!narrow && !rail && <SidebarResize column={id} beside={beside} />}
    </div>
    {/* the scrim fades out as well as in; a drag sets its opacity as it goes (lib/drawer.ts) */}
    <div
      ref={scrim}
      aria-hidden
      className={cx("fixed inset-0 z-20 bg-black/20 transition-opacity ease-out-strong lg:hidden", drawer ? "duration-(--dur-layout) opacity-100 starting:opacity-0" : "duration-[210ms] pointer-events-none opacity-0", !scrimShown && "hidden")}
      onClick={close}
    />
  </>;
}
