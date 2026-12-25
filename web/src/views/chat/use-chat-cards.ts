import { useCallback, useEffect, useMemo } from "react";
import { childOfCall } from "../../lib/child-cards";
import { stateOf } from "../../lib/format";
import { useLayout } from "../../lib/layout";
import { getPanel, openPanel, usePanel } from "../../lib/panel";
import { hubSides, isSide, SESSIONS_SIDE_FOLD_FEATURE, sidesAmong } from "../../lib/side-fold";
import { doneSideAsk, shownSide, sidesPanelOf, toggleSides, useSideAsk } from "../../lib/side-panel";
import { getSession, useStore } from "../../lib/store";
import { useSubagentLink } from "../../lib/subagent-link";
import { isWorker, recordTeam, shownWorker, teamPanelOf, teamWorkers, useTeamReveal, workerCount } from "../../lib/team";
import type { Interaction, Session } from "../../lib/types";
import { useChildSessions } from "../../lib/use-child-sessions";

// A worker's card as its own conversation shows it: without the fold that makes it "From worker" on its lead's page.
// One copy per card object, so a push that leaves the card alone leaves its copy alone too.
const ownCopies = new WeakMap<Interaction, Interaction>();
function asOwnCard(ix: Interaction): Interaction {
  let c = ownCopies.get(ix);
  if (!c) {
    c = { ...ix, folded_under: undefined, folded_as: undefined, folded_side: undefined };
    ownCopies.set(ix, c);
  }
  return c;
}

export function useChatCards(mid: string, sid: string, session: Session | undefined, options: {
  embedded?: boolean;
  isMain: boolean;
  narrow: boolean;
}) {
  const { embedded, isMain, narrow } = options;
  const leads = !embedded && !isMain;
  useTeamReveal(mid, sid, session, leads);
  const panel = usePanel();
  // drawn: ⌘⇧↵ (the middle alone) keeps a wide screen's panel open but not drawn, so it shows nothing there
  const maximized = useLayout().maximized;
  const panelDrawn = !maximized || narrow;
  const teamOpen = Boolean(leads && panelDrawn && teamPanelOf(panel, mid, sid));
  // its side sessions (#7944, lib/side-fold.ts): in its Side sessions panel, never rows or cards of their own; the panel
  // opens by hand or for a link to one of them (lib/side-panel.ts), never by itself
  const sideFold = useStore((s) => s.features.includes(SESSIONS_SIDE_FOLD_FEATURE));
  const sidesHere = leads && sideFold;
  const sidesOpen = Boolean(sidesHere && panelDrawn && sidesPanelOf(panel, mid, sid));
  const sideAsk = useSideAsk(mid, sid);
  useEffect(() => {
    // after the page's other effects, as the Team panel's link does: App may bring back this session's own panel
    if (sideAsk && sidesHere) queueMicrotask(() => doneSideAsk(mid, sid, sideAsk));
  }, [sideAsk, sidesHere, mid, sid]);
  // a side session's own chat (in its parent's panel): its own children fold under that parent, naming it (folded_side)
  const sideParent = session && isSide(session) ? session.folded_under : undefined;
  // its own requests and those of the child sessions folded under it: a child's are answered here, in the order
  // they came, each saying which child asks; a side session's chat takes the cards of the rows that belong to it
  const ownCard = (ix: Interaction) => ix.machine_id === mid && (ix.session_id === sid || ix.folded_under === sid || ix.folded_side === sid);
  const interactions = useStore((s) => s.interactions.filter(ownCard));
  const answered = useStore((s) => Object.values(s.answered).filter((a) => ownCard(a.ix)));
  const linkedAgent = useSubagentLink(mid, sid);
  const linkedChild = linkedAgent ? childOfCall(linkedAgent) : undefined;
  // a side's chat reads its own children among its parent's folded rows, while that parent has some besides its sides
  const sideKids = useStore(() => {
    const c = sideParent ? getSession(mid, sideParent)?.children : undefined;
    return Boolean(c && c.total > (c.sides ?? 0));
  });
  const kids = useChildSessions(mid, sid, (sideParent ? sideKids : Boolean(session?.children?.total)) || Boolean(linkedChild), true, sideParent);
  // a lead's workers are in its Team panel, not cards in its chat, and so are a parent's side sessions in its Side
  // sessions panel; the rest of what folds under it are child cards
  const childRows = useMemo(() => (kids.rows.some((c) => isWorker(c) || isSide(c)) ? kids.rows.filter((c) => !isWorker(c) && !isSide(c)) : kids.rows), [kids.rows]);
  const workers = useMemo(() => (leads ? teamWorkers(kids.rows) : []), [leads, kids.rows]);
  const sides = useMemo(() => (sidesHere ? sidesAmong(kids.rows) : []), [sidesHere, kids.rows]);
  // the worker the open Team panel shows: its cards are in its own conversation there, so the dock leaves them out (one
  // request in one place on the page, DESIGN_SYSTEM 3.4); every other worker's wait in this dock, marked as theirs. The
  // side the open Side sessions panel shows, the same way
  const teamShown = teamOpen ? shownWorker(workers, mid, sid, teamPanelOf(panel, mid, sid)?.worker)?.session_id : undefined;
  const sideShown = sidesOpen ? shownSide(sides, mid, sid, sidesPanelOf(panel, mid, sid)?.side)?.session_id : undefined;
  const teamCount = leads ? workerCount(session) : 0;
  const teamNeeds = workers.some((w) => stateOf(w) === "needs_you");
  const toggleTeam = useCallback(() => {
    if (teamPanelOf(getPanel(), mid, sid)) return openPanel(null);
    recordTeam(mid, sid, "open");
    openPanel({ kind: "team", mid, sid });
  }, [mid, sid]);
  const team = useMemo(() => (teamCount > 0 ? { open: teamOpen, needs: teamNeeds, onToggle: toggleTeam } : undefined), [teamCount, teamOpen, teamNeeds, toggleTeam]);
  // the way to its side sessions in its details: while it has some, with their count and whether one needs you, both
  // from the side rows held here (a side seen here shows at once), else the hub's rollup for them
  const hubSide = sidesHere && session ? hubSides(session) : undefined;
  const sideCount = kids.loaded ? sides.length : Math.max(sides.length, hubSide?.sides ?? 0);
  const sideNeeds = sides.some((w) => stateOf(w) === "needs_you") || (!kids.loaded && (hubSide?.needs_you ?? 0) > 0);
  const toggleSide = useCallback(() => toggleSides(mid, sid, Boolean(sidesPanelOf(getPanel(), mid, sid))), [mid, sid]);
  const sideControl = useMemo(() => (sideCount > 0 ? { count: sideCount, open: sidesOpen, needs: sideNeeds, onToggle: toggleSide } : undefined), [sideCount, sidesOpen, sideNeeds, toggleSide]);
  // A folded request has one rendered owner.
  const { pending, dockAnswered } = useMemo(() => {
    const elsewhere = (ix: Interaction) => teamShown === ix.session_id ||
      Boolean(sideShown && (ix.session_id === sideShown || ix.folded_side === sideShown));
    const owned = interactions.filter((ix) => !ix.supervisor_pending);
    const inDock = owned.filter((ix) => !elsewhere(ix));
    return {
      pending: embedded ? inDock.map((ix) => ix.session_id === sid && ix.folded_under ? asOwnCard(ix) : ix) : inDock,
      dockAnswered: teamShown || sideShown ? answered.filter((a) => !elsewhere(a.ix)) : answered,
    };
  }, [interactions, answered, teamShown, sideShown, embedded, sid]);

  return { panel, panelDrawn, team, sideControl, interactions, pending, dockAnswered,
    linkedAgent, linkedChild, childRows, children: kids.rows, childrenLoaded: kids.loaded };
}
