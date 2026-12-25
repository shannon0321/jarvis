import { lazy, Suspense, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useCloseOnBack } from "../../lib/back-close";
import { t } from "../../i18n";
import { backgroundPanelOf } from "../../lib/background-panel";
import { setOverviewPage } from "../../lib/cockpit";
import { navigate } from "../../lib/router";
import type { machineWithHub } from "../../lib/mesh";
import { usePanel } from "../../lib/panel";
import type { Item, Session } from "../../lib/types";
import { invalidateOverviewPanel } from "../../lib/use-shortcuts";
import { cx, Loading } from "../../ui/atoms";
import { useEscapeClose, useModalFocus } from "../../ui/overlay";
import { type Bar, CLEAR_OF_EDGE, PageBar, PHONE_PAGE, usePhonePage } from "../../ui/PageHead";
import { useOpenTurn } from "../../ui/page-turn";
import { PageBoundary } from "../PageBoundary";

const SessionOverview = lazy(() => import("./SessionOverview").then((m) => ({ default: m.SessionOverview })));
export function useChatOverview(mid: string, sid: string, showOverview: boolean, panel: ReturnType<typeof usePanel>, panelDrawn: boolean) {
  const overviewId = useId();
  const [overviewOpen, setOverviewOpen] = useState(false);
  useEffect(() => {
    if (!showOverview || !overviewOpen) return;
    // The origin owns both the visible dependent detail and the one Cmd+B remembers. Its closure, including leaving
    // this conversation, invalidates both; while it stays open, Cmd+B can close and restore the detail as usual.
    return () => invalidateOverviewPanel(mid, sid);
  }, [showOverview, overviewOpen, mid, sid]);
  const overview = useMemo(() => showOverview
    ? { id: overviewId, open: overviewOpen, toggle: () => setOverviewOpen((open) => !open) }
    : undefined, [overviewId, overviewOpen, showOverview]);
  // Its background detail takes the side panel's space, rather than squeezing the mounted overview and losing its place.
  const overviewDetail = panelDrawn && backgroundPanelOf(panel, mid, sid)?.from === "overview";
  return { control: overview, hidden: overviewDetail };
}

export function ChatOverview({ mid, sid, session, machineName, children, overview, items, hasEarlier, slashTarget,
  compactDisabled, onCompact, team, sides }: {
  mid: string;
  sid: string;
  session?: Session;
  machineName: ReturnType<typeof machineWithHub>;
  children: React.ComponentProps<typeof SessionOverview>["children"];
  overview: ReturnType<typeof useChatOverview>;
  items: Item[];
  hasEarlier: boolean;
  slashTarget: React.ComponentProps<typeof SessionOverview>["slashTarget"];
  compactDisabled: boolean;
  onCompact: () => Promise<boolean>;
  team: React.ComponentProps<typeof SessionOverview>["team"];
  sides: React.ComponentProps<typeof SessionOverview>["sides"];
}) {
  const { control, hidden } = overview;
  // on a phone it is a page over the conversation
  const bar = useContext(PageBar), phone = usePhonePage() !== null, open = useOpenTurn(phone, Boolean(session && control?.open)), close = control?.toggle;
  const own = useMemo<Bar | null>(() => bar && { name: t("chat-chatview.session_overview"), under: bar.name, ...(phone ? { phone: { home: () => navigate({ name: "persona" }) } } : { back: close }) }, [bar, phone, close]);
  const covered = usePanel() !== null, isPage = open && phone, box = useRef<HTMLDivElement>(null);
  useModalFocus(box, isPage);
  useEscapeClose(isPage && !covered, () => close?.());
  useCloseOnBack(isPage, () => close?.());
  useLayoutEffect(() => { if (isPage) { setOverviewPage(true); return () => setOverviewPage(false); } }, [isPage]);
  if (!session || !control || !open) return null;
  const body = (
    <PageBoundary bar page={`overview:${mid}/${sid}`}>
      <Suspense fallback={<div className="p-3"><Loading /></div>}>
        <SessionOverview id={control.id} session={session} machineName={machineName}
          children={children} hidden={hidden && !phone} items={items} hasEarlier={hasEarlier} slashTarget={slashTarget}
          compactDisabled={compactDisabled} onCompact={onCompact} team={team} sides={sides} />
      </Suspense>
    </PageBoundary>
  );
  return <PageBar.Provider value={own}>{phone ? createPortal(<div ref={box} role="dialog" aria-modal aria-label={own?.name} tabIndex={-1} inert={covered || undefined} data-over-page className={cx(covered ? "z-20" : "z-30", PHONE_PAGE, CLEAR_OF_EDGE)}>{body}</div>, document.body) : body}</PageBar.Provider>;
}
