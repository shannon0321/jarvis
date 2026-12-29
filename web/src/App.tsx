import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { api, ApiError, errorText, getToken, handleUnauthorized, setToken, subscribeCredentialOwner } from "./lib/api";
import { pair, takeToken } from "./lib/auth";
import { PageBoundary } from "./views/PageBoundary";
import { PerAssistant } from "./views/PerAssistant";
import { lazyDialog, lazyOverlay, OverlayBoundary, useOpened } from "./ui/LazyOverlay";
import { navigationCrumb } from "./lib/error-reports";
import { lazyPage, preloadPages } from "./lib/lazy-page";
import type { ToastLiftProps } from "./ui/toast-lift";
import { acceptHubs, here, rememberHub, takeHubs } from "./lib/hubs";
import { holdImportLink, takeImportLink } from "./lib/import-link";
import { stripBase } from "./lib/base";
import { paneRoute, resolveTab, tabOfSessionLink, tabPagePane } from "./lib/session-tree";
import { askTeamWorker, isWorker } from "./lib/team";
import { foldsUnder, isSide, sideFoldOn } from "./lib/side-fold";
import { askSide } from "./lib/side-panel";
import { resolveSessionLink, sessionLinkRoute, type SessionLink } from "./lib/session-link";
import { engineSwitchHome } from "./lib/engine-switch";
import { followChildSession, followSubagentLink, splitSubagentLink } from "./lib/subagent-link";
import { goBack, overlayDepth } from "./lib/back-close";
import { entriesOver, lastMove, onSidebar, openSidebarPage, underEntry, useColumn } from "./lib/entry";
import { href, isConversation, navigate, onLinkClick, onOpenBeside, putMainUnder, type Route, routePath, useRoute } from "./lib/router";
import { conversationRole } from "./lib/conversation-role";
import { copyWithoutToken, dragWithoutToken } from "./lib/leaving-page";
import { goHome, isDirectHandoff, leavePage, openTask } from "./lib/handoff";
import { agentChatKey, noteChatShown } from "./lib/recent-chats";
import { useHerdrTabName } from "./lib/agents-display";
import { ago, sessionTitle, shortPath } from "./lib/format";
import { pageTitle, paneTitle, placeAt, placeName, type Place } from "./lib/page-name";
import { useRoomName } from "./lib/rooms";
import { isMain, pageOn, pageUnder, type Screen, turnBetween } from "./lib/phone-pages";
import type { Session } from "./lib/types";
import { useTabLookup } from "./lib/tab-lookup";
import { mediaMatches, NARROW, PHONE, useKeyboardFrame, useMedia } from "./lib/viewport";
import { connect, disconnect, reconnectNow, reset, type State, useHubUnreachable, useStore } from "./lib/store";
import { watchRoster } from "./lib/managers";
import { useWelcome } from "./lib/owner";
import { t } from "./i18n";
import { Button, Collapse, cx, Loading, Spinner, Toasts } from "./ui/atoms";
import { Empty } from "./views/session/files/parts";
import { ChatView } from "./views/chat/ChatView";
import { AssistantLoadFailed, PersonaAssistant } from "./views/PersonaAssistant";
import { NodePrompt } from "./views/NodePrompt";
import { NewWorktreeHost } from "./views/NewWorktreeHost";
import { CloseAgentHost } from "./views/CloseAgentHost";
import { ForwardHost } from "./views/chat/ForwardHost";
import { InteractionCardAhead } from "./views/chat/InteractionCardSlot";
import { onOpenNewAgent, type NewAgentPreset } from "./lib/new-agent";
import { folderAgentDraft, openFolderAgentDraft, openNewSessionDraft } from "./lib/folder-agent-draft";
import { closeHelp, useHelpOpen } from "./lib/shortcut-help";
import { closePalette, usePalette } from "./lib/palette";
import { PANEL_MIN, railColumn, useLayout } from "./lib/layout";
import { turnColumn } from "./lib/panel";
import type { InteractiveTerminalWait } from "./lib/interactive-terminals";
import { useShortcuts } from "./lib/use-shortcuts";
import { ConnectionPill } from "./views/ConnectionPill";
import { SidebarColumn } from "./views/SidebarColumn";
import { SidebarButton } from "./views/ShellSwitch";
import { DecisionFocus } from "./views/cockpit/DecisionFocus";
import { MissionProvider, useNothingListed } from "./views/cockpit/mission-context";
import { RailContext } from "./views/cockpit/rail-context";
import { ColumnPage, FloatingRail, NeedShortcut, StandingRail } from "./views/cockpit/RailHost";
import { ChatLink } from "./views/people/ChatLink";
import { RailToggle } from "./views/cockpit/RailStrip";
import { type Bar, CLEAR_OF_EDGE, EmptyHead, HomeButton, PageBar } from "./ui/PageHead";
import { usePageTurn } from "./ui/page-turn";
import { TurnToItsTask } from "./views/cockpit/use-agent-tasks";
import { useRail } from "./views/cockpit/use-rail";
import { SidePanel } from "./views/SidePanel";
import { RightColumn } from "./views/right-column";
import { VoiceAway } from "./views/chat/voice/VoiceParts";
import { ExtensionNavPage } from "./views/extensions/ExtensionNavigation";
import { useExtensionPlace } from "./lib/extension-slots";
import { clearDesktopIsland, DesktopIslandSignals } from "./lib/desktop-island";
import "./lib/navigation-sync";
import "./lib/ui-prefs-sync";

// The pages a first screen doesn't need load when they are opened (#1996), or as a link to their route is reached
// (lib/lazy-page.ts); "Chat", Persona and the extension navigation header stay in the main bundle.
// The sign-in page is only for a browser that isn't signed in yet (#4603): every load after that would carry it on the
// first screen for nothing. Its chunk (and its words, the login namespace) loads when it is drawn.
const Login = lazyPage(() => import("./views/Login").then((m) => m.Login));
const ExtensionCards = lazyPage(() => import("./views/OverviewBody").then((m) => m.OverviewBody), { routes: ["home"] });
const AgentsView = lazyPage(() => import("./views/agents/AgentsView").then((m) => m.AgentsView), { routes: ["agents"] });
const AgentArchives = lazyPage(() => import("./views/agents/AgentArchives").then((m) => m.AgentArchives), { routes: ["agent-archives"] });
const RequestPage = lazyPage(() => import("./views/RequestPage").then((m) => m.RequestPage), { routes: ["request"] });
const Machines = lazyPage(() => import("./views/Machines").then((m) => m.Machines), { routes: ["machines"] });
const TerminalPage = lazyPage(() => import("./views/terminal/TerminalPage").then((m) => m.TerminalPage), { routes: ["terminal"] });
const MachineDetail = lazyPage(() => import("./views/machines/MachineDetail").then((m) => m.MachineDetail), { routes: ["machine"] });
const SpacePage = lazyPage(() => import("./views/SpacePage").then((m) => m.SpacePage), { routes: ["space"] });
const Settings = lazyPage(() => import("./views/Settings").then((m) => m.Settings), { routes: ["settings"] });
const Profile = lazyPage(() => import("./views/assistant/Profile").then((m) => m.Profile), { routes: ["profile"] });
const Welcome = lazyPage(() => import("./views/names/Welcome").then((m) => m.Welcome), { routes: ["welcome"] });
const SharedChat = lazyPage(() => import("./views/people/SharedChat").then((m) => m.SharedChat), { routes: ["chat"] });
const PeoplePage = lazyPage(() => import("./views/people/PeoplePage").then((m) => m.PeoplePage), { routes: ["people"] });
const Routines = lazyPage(() => import("./views/assistant/Routines").then((m) => m.Routines), { routes: ["routines"] });
const InboxPage = lazyPage(() => import("./views/inbox/InboxPage").then((m) => m.InboxPage), { routes: ["inbox"] });
const ExternalDelegations = lazyPage(() => import("./views/todos/ExternalDelegations").then((m) => m.ExternalDelegations));
// an address that is no page (lib/router.ts "not-found"): loaded only by one
const NotFound = lazyPage(() => import("./views/NotFound").then((m) => m.NotFound));
// Keep the shortcut palette warm. The new-agent dialog loads only when opened.
const Palette = lazyPage(() => import("./views/Palette").then((m) => m.Palette), { idle: true });
// Where the toasts sit (ui/toast-lift.tsx). A load that fails leaves them at the bottom of the page until the next toast
// tries again.
const ToastLift = lazyPage(() => import("./ui/toast-lift").then((m) => m.ToastLift), { idle: true });
function PlacedToasts(props: ToastLiftProps) {
  return (
    <OverlayBoundary open onClose={() => {}}>
      <ToastLift {...props} />
    </OverlayBoundary>
  );
}
// Draws nothing: the tab's count and the notifications come right after the first paint.
const AttentionSignals = lazyOverlay(() => import("./lib/attention-signals").then((m) => m.AttentionSignals));
const TerminalWait = lazyOverlay(() => import("./views/assistant/TerminalWaitHost").then((m) => m.TerminalWaitHost));
const FolderAgentDraft = lazyPage(() => import("./views/FolderAgentDraft").then((m) => m.FolderAgentDraft), { routes: ["agent-draft"] });
const NewAgent = lazyPage(() => import("./views/NewAgent").then((m) => m.NewAgent));
const StartingAgent = lazyPage(() => import("./views/StartingAgent").then((m) => m.StartingAgent));
const ShortcutHelpDialog = lazyDialog(() => import("./views/ShortcutHelp").then((m) => m.ShortcutHelp));
// The keyboard opener stays in the eager shell even before this dialog's first load.
function ShortcutHelp() {
  return <ShortcutHelpDialog open={useHelpOpen()} onClose={closeHelp} />;
}

// A link with the hub's token (`?token=…` or `#token=…`) signs in without the form. The token leaves the address bar
// before anything else runs (history, bookmarks, a copied link), and is traded for this browser's own one.
const linked = typeof window === "undefined" ? null : takeToken(window.location.href);
if (linked) window.history.replaceState(window.history.state, "", linked.rest);

// Switching from another hub's page hands its list of hubs over in the fragment (`#hubs=`, lib/hubs.ts): take it into
// this browser's list and out of the address bar the same way.
const carried = typeof window === "undefined" ? null : takeHubs(window.location.href);
if (carried) {
  acceptHubs(carried.hubs, carried.removed);
  window.history.replaceState(window.history.state, "", carried.rest);
}

// A provider import link (`/settings?tab=models#import=…`, #5420) left the address bar before anything loaded (main.tsx,
// lib/import-link.ts says why). Pasted into the address bar of a page already open, only the fragment changes and
// nothing loads: it is taken then, the rest of the fragment with it (this page is signed in: nothing reads it now).
function takeImportLinkHere() {
  const importing = takeImportLink(window.location.href);
  if (!importing) {
    // a sign-in link pasted over the open page changes only the fragment: load it, as a new tab would
    if (new URLSearchParams(location.hash.slice(1)).has("token")) location.reload();
    return;
  }
  // the fragment goes first: navigate does nothing for an address that differs only in it, and on an open page another
  // address goes through the router, or the page the link was pasted over would stay
  window.history.replaceState(window.history.state, "", location.pathname + location.search);
  navigate(stripBase(importing.rest.replace(/#.*$/, "")), true);
  holdImportLink(importing.text);
}
if (typeof window !== "undefined") window.addEventListener("hashchange", takeImportLinkHere);
if (typeof window !== "undefined" && mediaMatches(PHONE)) putMainUnder();
if (typeof document !== "undefined") {
  document.addEventListener("copy", copyWithoutToken);
  document.addEventListener("dragstart", dragWithoutToken);
}

export function App() {
  const [authed, setAuthed] = useState(() => !linked?.token && Boolean(getToken()));
  const [joining, setJoining] = useState(() => Boolean(linked?.token));
  const [linkError, setLinkError] = useState("");

  useEffect(() => {
    if (!linked?.token) return;
    let live = true;
    // Already signed in here (the link opened again): keep this browser's token instead of minting another one.
    const signedIn = getToken() ? api("/machines").then(() => true, () => false) : Promise.resolve(false);
    signedIn
      .then((ok) => (ok ? undefined : pair(linked.token)))
      .then(() => live && setAuthed(true))
      .catch((err) => {
        if (!live) return;
        const msg = errorText(err);
        const invalid = (err instanceof ApiError && err.status === 401) || msg === "invalid token";
        setLinkError(t(invalid ? "app.link_token_invalid" : "app.offline_detail"));
        setAuthed(Boolean(getToken())); // still signed in from before: stay in
      })
      .finally(() => live && setJoining(false));
    return () => {
      live = false;
    };
  }, []);

  useEffect(() => {
    handleUnauthorized(() => {
      setToken("");
      reset();
      // and the notch island's agents (#7669), as signing out clears them: not left to the shell's unmount
      clearDesktopIsland();
      // say why the sign-in page is back: this browser's credential stopped working (revoked, or the hub forgot it)
      setLinkError(t("app.signed_out"));
      setAuthed(false);
    });
  }, []);

  // another tab signed in: this one is in too, instead of asking for a link that has been used
  useEffect(() => authed || joining ? undefined : subscribeCredentialOwner(() => { if (getToken()) setAuthed(true); }), [authed, joining]);

  useEffect(() => {
    if (!authed) return;
    connect();
    // the managers' roster from the start: what goes by the default waits for it
    watchRoster();
    return () => disconnect();
  }, [authed]);

  return (
    <>
      {joining ? (
        <Joining />
      ) : authed ? (
        <PageBoundary page="app"><MissionProvider><Shell /></MissionProvider></PageBoundary>
      ) : (
        <PageBoundary page="login">
          <Suspense fallback={<PageLoading />}>
            <Login error={linkError} onDone={() => setAuthed(true)} />
          </Suspense>
        </PageBoundary>
      )}
      <Toasts lift={PlacedToasts} />
    </>
  );
}

// A page whose chunk is still on its way: shown only if that takes a moment, so a quick load does not flash it.
function PageLoading() {
  return (
    <div className="flex h-full flex-col">
      <EmptyHead />
      <div className="motion-wait flex min-h-0 flex-1 items-center justify-center"><Loading /></div>
    </div>
  );
}

// A machine's sessions as a `/s/…` or `/t/…` page looks them up: the complete rows, then the summaries not among them.
function pageRows(s: State, mid: string): Session[] {
  const complete = s.sessions[mid] ?? [];
  const details = new Set(complete.map((row) => row.session_id));
  return [...complete, ...s.sessionSummaries.filter((row) => row.machine_id === mid && !details.has(row.session_id))];
}

/** What a `/s/…` or `/t/…` page opens, settled from its machine's rows. Only plain values: a push for another session on
 *  the machine leaves it equal (useStore's shallow compare), so the shell and everything it draws are left alone. */
interface PageTarget {
  /** How a `/s/…` link's id settled (lib/session-link.ts); undefined on a `/t/…` page. */
  link?: SessionLink["kind"];
  /** Where the link really goes, replacing it in place (Back doesn't come here again); "" when it stays. */
  to: string;
  /** The page's machine: a tab's panes are all on it. */
  mid: string;
  /** The conversation shown; undefined while there is none to show. */
  sid?: string;
  /** Why the hub could not identify Main for a pending session link. */
  error?: string;
  /** The link is a child session's (#5120): the session it folds under, whose chat `to` opens at its card. */
  parent?: string;
  /** The link is a lead's worker's (#5180): the worker, which the lead's page (`to`, `parent` the lead) shows in its Team panel. */
  worker?: string;
  /** The link is a side session's, or a row's that belongs to one (#7944): the side, which its parent's page (`to`,
   *  `parent`) shows in its Side sessions panel; `child`, the row of the side's own that the link named. */
  side?: string;
  child?: string;
}

/** A side session's link (#7944), or a link to a row of a side's own (`folded_side`): the parent's page, its Side
 *  sessions panel on the side; undefined when `row` is neither. */
function sideTarget(rows: Session[], mid: string, row: Session | undefined): PageTarget | undefined {
  if (!row) return undefined;
  const side = isSide(row) ? row.session_id : sideFoldOn() && row.folded_side ? row.folded_side : undefined;
  const parent = side ? row.folded_under : undefined;
  if (!side || !parent || parent === row.session_id) return undefined;
  const parentRow = rows.find((r) => r.session_id === parent);
  const to = routePath(parentRow ? paneRoute(parentRow) : { name: "session", mid, sid: parent });
  return { link: undefined, to, mid, sid: undefined, parent, side, child: side === row.session_id ? undefined : row.session_id };
}

/** A worker's link (#5180): the lead's page, its Team panel on the worker; undefined when `row` is not a worker. */
function workerTarget(rows: Session[], mid: string, row: Session | undefined): PageTarget | undefined {
  const lead = row && isWorker(row) && row.folded_under && row.folded_under !== row.session_id ? row.folded_under : undefined;
  if (!lead || !row) return undefined;
  const leadRow = rows.find((r) => r.session_id === lead);
  const to = routePath(leadRow ? paneRoute(leadRow) : { name: "session", mid, sid: lead });
  return { link: undefined, to, mid, sid: undefined, parent: lead, worker: row.session_id };
}

/** What a link needs to know of Persona's main conversation first. Which one that is, is the hub's word: a session link,
 *  or any link to what this browser last knew as Main, waits for it before a transcript mounts or a redirect is followed.
 *  Main's page is `/`, whatever address names it. Its terminal stays where it is. */
function mainTarget(s: State, route: Extract<Route, { name: "session" | "tab" }>): PageTarget | undefined {
  const isMain = conversationRole(s, route.mid, route.sid ?? "", undefined) === "main";
  if ((isMain || route.name === "session") && (!s.assistant || s.assistantSnapshotManager !== null)) {
    return { link: "pending", to: "", mid: route.mid, error: s.assistantError ?? undefined };
  }
  if (!isMain || route.view === "term") return undefined;
  return { link: undefined, to: routePath({ name: "persona", at: route.at }), mid: route.mid, sid: undefined };
}

function pageTarget(s: State, route: Route): PageTarget | undefined {
  const main = route.name === "session" || route.name === "tab" ? mainTarget(s, route) : undefined;
  if (main) return main;
  if (route.name === "tab") {
    // the pane a tab opens on: the asked-for one, its session, or the tab's most urgent (lib/session-tree.ts); a worker's
    // is its lead's page, the worker in its Team panel (#5180)
    const rows = pageRows(s, route.mid);
    const at = resolveTab(rows, route);
    if (at?.awaiting_first_message && route.sid === at.session_id) {
      const { mid, sid, view, at: landing } = route;
      return { mid, sid, to: routePath({ name: "session", mid, sid, view, at: landing }) };
    }
    // a link naming a worker: the lead's chat at once (the tab is the lead's too), its panel on the worker
    const named = at && route.sid === at.session_id ? workerTarget(rows, route.mid, at) : undefined;
    if (named) return { ...named, sid: named.parent };
    // a tab opened without a pane whose most urgent one is a worker: its lead, the panel left as the lead's page has it
    const lead = at && isWorker(at) && !named ? rows.find((r) => r.session_id === at.folded_under) : undefined;
    const pane = tabPagePane(lead ?? at, route, s.loaded);
    return { link: undefined, to: "", mid: route.mid, sid: pane?.sid };
  }
  if (route.name !== "session") return undefined;
  // A compact card or another engine's conversation cannot land on this transcript's message.
  const exact = (): PageTarget => ({ link: "exact", to: "", mid: route.mid, sid: route.sid });
  if (route.at?.startsWith("input:") || isDirectHandoff(route)) return exact();
  // a link to a subagent's own conversation (#5030): its parent's chat, which shows the subagent's card (lib/subagent-link.ts)
  const sub = splitSubagentLink(route.sid);
  if (sub) return route.at ? exact() : { link: undefined, to: routePath({ ...route, sid: sub.parent }), mid: route.mid, sid: undefined };
  const rows = pageRows(s, route.mid);
  const row = rows.find((r) => r.session_id === route.sid);
  // a lead's worker's (#5180): the lead's page, the worker in its Team panel
  const worker = workerTarget(rows, route.mid, row);
  if (worker) return worker;
  // a side session's (#7944): its parent's page, the side in its Side sessions panel
  const side = sideTarget(rows, route.mid, row);
  if (side) return route.at && side.child ? exact() : side;
  // a child session's (#5120): its parent's chat, which shows the child's card; known once its row is (a listed one, or
  // the lookup of an unlisted chat), the session itself until then
  const parent = row ? foldsUnder(row) : undefined;
  if (parent && parent !== route.sid) return route.at ? exact() : { link: undefined, to: routePath({ name: "session", mid: route.mid, sid: parent }), mid: route.mid, sid: undefined, parent };
  // an earlier session of a conversation that moved between Claude Code and Codex (#5054): the conversation's own row,
  // whose chat reads that session's stretch in its place
  const home = engineSwitchHome(rows, route.sid);
  if (home) return route.at ? exact() : { link: undefined, to: routePath({ name: "session", mid: route.mid, sid: home.session_id }), mid: route.mid, sid: undefined };
  // an old `/s/…` link of a pane in a tab becomes that tab's `/t/…`
  const tab = tabOfSessionLink(rows, route);
  // a `/s/…` link with only the front of an id (the 8-character ones shown everywhere, #2464): the whole id's link;
  // several sessions starting with it are listed to pick from (SessionChoices)
  const link = resolveSessionLink(rows, route.mid, route.sid, s.loaded);
  const resolved = tab ?? (link.kind === "prefix" ? sessionLinkRoute(rows, link.session, route.view) : undefined);
  const landing = resolved && (resolved.name === "session" || resolved.name === "tab") && route.at ? { ...resolved, at: route.at } : resolved;
  const to = landing ? routePath(landing) : "";
  const shown = link.kind === "exact" || link.kind === "unlisted";
  return { link: link.kind, to, mid: route.mid, sid: shown ? route.sid : undefined };
}

const toMain = () => { if (!goHome()) navigate({ name: "persona" }); };
const MAIN = placeAt("/");
/** What the bar of a page says: `place`, that page; `under`, what the way back from it leads to and how far that is, or Main. */
function useBar(place: Place, under: { place: Place; steps?: number } | undefined, phone: boolean, middle: boolean): Bar {
  const tab = useHerdrTabName(), name = useStore((s) => placeName(s, place, tab)), below = useStore((s) => under && placeName(s, under.place, tab)), steps = under?.steps;
  const task = under && "task" in under.place ? under.place.task : undefined, home = under && !isMain(under.place) ? toMain : undefined;
  return useMemo(() => ({
    name, under: below, back: steps ? () => goBack(steps + overlayDepth()) : toMain,
    ...(middle && { start: <SidebarButton />, end: <><RailToggle /><HomeButton /></> }), ...(phone && { phone: { task, home } }),
  }), [name, below, steps, task, home, phone, middle]);
}

/** A page with a message box at its foot, or a terminal, minds a phone's edge itself. */
const endsInBox = (r: Route) => isConversation(r) || r.name === "agent-draft" || r.name === "terminal" || r.name === "agents" && Boolean(r.id);

function Shell() {
  const now = useRoute(), phone = useMedia(PHONE), narrow = useMedia(NARROW);
  // On a phone one page is on the screen, and it changes as a whole.
  const screen = usePageTurn<Screen>(phone, { route: now, under: underEntry(), column: useColumn(), sidebar: phone && onSidebar() }, (from, to) => turnBetween(from, to, lastMove()));
  const [pulled, setPulled] = useState(false), drawer = phone ? screen.sidebar : pulled;
  const setDrawer = useCallback((open: boolean) => {
    if (!phone) setPulled(open);
    else if (open) openSidebarPage();
    else if (onSidebar()) goBack(entriesOver());
  }, [phone]);
  useEffect(() => { if (!phone && onSidebar()) goBack(entriesOver()); }, [phone]);
  const { route, column } = screen, { panel } = column;
  const middle = { ...screen, column: {}, sidebar: false };
  const bar = useBar(pageOn(screen), pageUnder(screen), true, false), ground = useBar({ route }, phone ? pageUnder(middle) : narrow && route.name !== "persona" ? { place: MAIN } : undefined, phone, true);
  // an error report's breadcrumb: the kind of page only (its name), never the ids or the query in its address
  useEffect(() => navigationCrumb(route.name), [route.name]);
  const conn = useStore((s) => s.conn);
  // this hub goes on the list of hubs to switch between, under the name it gives itself
  const hubName = useStore((s) => s.hubName);
  useEffect(() => void rememberHub(here(), hubName), [hubName]);
  // the conversation on the page: a session's (`/s/…`), or the pane a tab (`/t/…`) opens on
  const target = useStore((s) => pageTarget(s, route));
  const loaded = useStore((s) => s.loaded);
  const tabLinkPath = target?.to ?? "";
  const linkMid = route.name === "session" ? route.mid : "";
  const linkSid = route.name === "session" ? route.sid : "";
  const linkAt = route.name === "session" || route.name === "tab" ? route.at : undefined;
  const linkParent = target?.parent;
  const linkWorker = target?.worker;
  const linkSide = target?.side;
  const linkChild = target?.child;
  const targetMid = target?.mid ?? "";
  useEffect(() => {
    if (!tabLinkPath) return;
    if (linkWorker && linkParent) askTeamWorker(targetMid, linkParent, linkWorker, linkAt);
    else if (linkSide && linkParent) {
      askSide(targetMid, linkParent, linkSide, linkAt);
      // a row of the side's own (its Codex child): the side's chat opens at its card
      if (linkChild) followChildSession(targetMid, linkChild, linkSide);
    } else if (linkSid) followSubagentLink(linkMid, linkSid, linkParent);
    navigate(tabLinkPath, true);
  }, [tabLinkPath, linkMid, linkSid, linkAt, linkParent, linkWorker, linkSide, linkChild, targetMid]);
  // a tab not among the page's rows (a paged hub lists only active and pinned ones): asked of the hub before it is gone
  const tabRoute = route.name === "tab" ? route : undefined;
  const lookup = useTabLookup(tabRoute, !!tabRoute && loaded && !target?.sid);
  const found = lookup.state === "found" ? { mid: lookup.mid, sid: lookup.sid } : undefined;
  const pane = target?.sid ? { mid: target.mid, sid: target.sid } : found;
  const launch = useStore((s) => (pane ? s.launches[pane.sid] : undefined));
  const starting = useStore((s) => (pane ? (s.sessions[pane.mid] ?? []).find((session) => session.session_id === pane.sid)?.starting : undefined));
  const agentTitle = useStore((s) => (pane ? paneTitle(s, pane.mid, pane.sid) : ""));
  const shell = useRef<HTMLDivElement>(null);
  useKeyboardFrame(shell);
  // a tab opened without a pane settles on the one it picked: another pane needing you later does not swap the page
  const picked = route.name === "tab" && !route.sid ? pane?.sid : undefined;
  useEffect(() => {
    if (picked && route.name === "tab") navigate({ ...route, sid: picked }, true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [picked]);
  const palette = usePalette();
  const layout = useLayout();
  const { maximized } = layout;
  const [newAgent, setNewAgent] = useState(false);
  const [preset, setPreset] = useState<NewAgentPreset | null>(null);
  useEffect(() => preloadPages(), []);
  useWelcome(now);
  useEffect(() => onOpenNewAgent((p) => {
    if (openFolderAgentDraft(p)) {
      setNewAgent(false);
      setPreset(null);
      return;
    }
    setPreset(p);
    setNewAgent(true);
  }), []);
  const openNewAgent = useCallback(() => {
    if (openNewSessionDraft()) {
      setNewAgent(false);
      setPreset(null);
      return;
    }
    setNewAgent(true);
  }, []);
  useEffect(() => {
    if (newAgent) void StartingAgent.preload().catch(() => {});
  }, [newAgent]);
  const closeNewAgent = useCallback(() => {
    setNewAgent(false);
    setPreset(null);
  }, []);
  const paletteOpened = useOpened(palette.open);
  const newAgentOpened = useOpened(newAgent);

  // ── the right column ──
  const at = pane ? `${pane.mid}/${pane.sid}` : route.name;
  // The Agent in the middle owns the task selection. Main leaves the list in place.
  const agent = useMemo(() => pane && isConversation(route) ? { mid: pane.mid, sid: pane.sid } : undefined, [pane?.mid, pane?.sid, route.name]); // eslint-disable-line react-hooks/exhaustive-deps
  // a shared chat in the middle has its own column: its tasks
  const chat = route.name === "chat" ? route.id : undefined;
  const rail = useRail(column, { apart: route.name === "terminal", maximized, bare: useNothingListed(), agent, chat });
  const [terminal, setTerminal] = useState<InteractiveTerminalWait | null>(null);
  const railControls = useMemo(() => ({ shown: rail.shown, stands: rail.stands, floating: rail.floating, agent, toggle: rail.toggle, show: rail.show, openTerminal: setTerminal }),
    [rail.shown, rail.stands, rail.floating, agent, rail.toggle, rail.show]);
  const settings = route.name === "settings";
  // a task has no page of its own: it turns the column, and so does the old address of the list of all
  useEffect(() => onOpenBeside((to) => {
    // Main is the lowest page of a phone: the way there goes down, not up
    if (to.name === "persona" && !to.at && phone) return goHome();
    if (to.name !== "todos" || to.view) return false;
    if (to.id) openTask(to.id);
    else turnColumn(null);
    return true;
  }), [phone]);
  // a load at one of those addresses: Main, with that beside it
  const linked = now.name === "todos" && !now.view ? now : undefined, linkedTo = linked && href(linked);
  useEffect(() => {
    if (!linked) return;
    navigate({ name: "persona" }, true);
    navigate(linked);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once for each such address
  }, [linkedTo]);
  // the keyboard shortcuts (⌘K and the rest, lib/shortcuts.ts): what they do here, and the listener that runs them
  useShortcuts({ route, pane, narrow, toggleDrawer: () => setDrawer(!drawer), closeDrawer: () => setDrawer(false), toggleRail: rail.toggle, toggleSettings: () => settings ? leavePage() : navigate({ name: "settings" }) });
  useEffect(() => setPulled(false), [route.name, pane ? pane.sid : route.name === "agents" ? route.id : ""]); // eslint-disable-line react-hooks/exhaustive-deps
  const page = useRef<HTMLElement>(null);

  // the Agent on the page goes first among the recently opened ones, ⌘K's first group (#2191); any other page shows none
  const shownChat = pane ? agentChatKey(pane.mid, pane.sid) : "";
  useEffect(() => noteChatShown(shownChat), [shownChat]);

  const draft = route.name === "agent-draft" ? folderAgentDraft(route.id) : undefined;
  const extensionTitle = useExtensionPlace(route.name === "extension" ? route.extension : "", route.name === "extension" ? route.ui : "")?.title;
  const chatName = useRoomName(route.name === "chat" ? route.id : "");
  const title = pane ? agentTitle || "Agent" : route.name === "agent-draft" ? draft?.label || "Agent" : route.name === "persona" ? "Persona" : route.name === "extension" ? pageTitle(route, extensionTitle) : chatName || ground.name;

  // never reached the hub: say so with a way to try again, instead of pages loading forever (kept through a retry); the
  // Agents list reads the same flag, so the two always agree
  const offline = useHubUnreachable();
  let main: React.ReactNode;
  if (offline && !draft) main = <Offline trying={conn === "connecting"} />;
  else switch (route.name) {
    case "agent-draft":
      main = draft ? <FolderAgentDraft key={draft.id} draft={draft} /> : <NotFound />;
      break;
    case "session":
    case "tab":
      main = target?.error ? <AssistantLoadFailed error={target.error} />
        : route.name === "session" && target?.link === "ambiguous" ? <SessionChoices mid={route.mid} sid={route.sid} />
        : !pane ? (loaded && route.name === "tab" && lookup.state === "missing" ? <TabGone /> : <Loading />)
        : launch ? <StartingAgent launch={launch} />
        : <ChatLink mid={pane.mid} sid={pane.sid}><ChatView key={`${pane.mid}/${pane.sid}`} mid={pane.mid} sid={pane.sid} starting={starting} inPage landAt={route.at} /></ChatLink>;
      break;
    case "agents": main = <AgentsView key={route.id ?? ""} id={route.id} />; break;
    case "terminal": main = <TerminalPage route={route} />; break;
    case "settings": main = <Settings />; break;
    case "request": main = <RequestPage id={route.id} />; break;
    case "profile": main = <Profile />; break;
    case "welcome": main = <Welcome />; break;
    case "chat": main = <SharedChat key={route.id} id={route.id} />; break;
    case "people": main = <PeoplePage />; break;
    case "routines": main = <Routines />; break;
    case "inbox": main = <InboxPage />; break;
    case "agent-archives": main = <AgentArchives />; break;
    case "machines": main = <Machines />; break;
    case "machine": main = <MachineDetail key={route.mid} mid={route.mid} />; break;
    case "space": main = <SpacePage key={`${route.mid}/${route.space}`} mid={route.mid} space={route.space} />; break;
    case "extension": main = <ExtensionNavPage key={`${route.extension}/${route.ui}`} extension={route.extension} ui={route.ui} />; break;
    case "home": main = <ExtensionCards />; break;
    case "not-found": main = <NotFound />; break;
    // a task's address is Main's in a moment
    case "todos": main = route.view ? <ExternalDelegations key={route.task} focus={route.task} /> : null; break;
    case "persona": main = <PersonaAssistant at={route.at} />;
  }

  // Keep recovery on the page that takes input. A phone's full-screen column makes the chat inert.
  const columnPage = phone && rail.floating;
  const connection = (
    <Collapse open={conn !== "online" && (loaded || (offline && (!!draft || columnPage)))} lazy unclipped className="shrink-0">
      <div className="flex justify-center px-4 pt-2 pb-1"><ConnectionPill /></div>
    </Collapse>
  );
  return (
    // #root is 100dvh (index.html); with a soft keyboard up (iOS) the shell is only the part above it (lib/viewport.ts)
    <PageBar.Provider value={phone ? bar : null}>
    <RailContext.Provider value={railControls}>
    <div ref={shell} data-app-shell className="relative h-full overflow-hidden bg-page">
      <div data-stage data-cut={conn !== "online" || undefined} className="relative flex h-full bg-page">
        <SidebarColumn route={route} narrow={narrow} under={phone ? ground.name : undefined} drawer={drawer} setDrawer={setDrawer} onNewAgent={openNewAgent} shell={shell} page={page} beside={rail.standing ? railColumn.min : panel ? PANEL_MIN : 0} />
        <main ref={page} inert={narrow && drawer || columnPage || undefined} className={cx("relative flex flex-1 flex-col", columnPage && "invisible", rail.standing ? "min-w-110" : "min-w-0")}>
          {!columnPage && connection}
          <VoiceAway />
          <div className={cx("relative min-h-0 flex-1", phone && !endsInBox(route) && CLEAR_OF_EDGE)}>
            <PageBar.Provider value={ground}>
              <PageBoundary bar page={href(route)}><Suspense fallback={<PageLoading />}><PerAssistant route={route}>{main}</PerAssistant></Suspense></PageBoundary>
            </PageBar.Provider>
          </div>
        </main>
        {agent && column.task === undefined && <TurnToItsTask agent={agent} />}
        <SidePanel panel={narrow ? undefined : panel}>{(hidden) => <ColumnPage column={column} agent={agent} chat={chat} hidden={hidden} />}</SidePanel>
        {rail.standing && <StandingRail column={column} agent={agent} chat={chat} />}
        {rail.floating && <FloatingRail column={column} agent={agent} chat={chat} bar={phone ? bar : null} connection={columnPage && connection} />}
        <RightColumn page={`${at} ${narrow || maximized}`} column={narrow || maximized ? "" : panel ? "panel" : rail.standing ? "rail" : ""} />
      </div>
      {terminal && <TerminalWait terminal={terminal} onClose={() => setTerminal(null)} />}
      <NodePrompt />
      <NeedShortcut />
      <DecisionFocus />
      <InteractionCardAhead />
      {paletteOpened && (
        <OverlayBoundary open={palette.open} onClose={closePalette}>
          <Suspense fallback={null}>
            <Palette open={palette.open} onClose={closePalette} onNewAgent={openNewAgent} pane={pane} route={route} />
          </Suspense>
        </OverlayBoundary>
      )}
      <ShortcutHelp />
      {newAgentOpened && (
        <OverlayBoundary open={newAgent} onClose={closeNewAgent}>
          <Suspense fallback={null}>
            <NewAgent open={newAgent} preset={preset} onClose={closeNewAgent} />
          </Suspense>
        </OverlayBoundary>
      )}
      <NewWorktreeHost />
      <CloseAgentHost />
      <ForwardHost />
      {/* tab title with the "Needs you" count, favicon badge (#2332): a leaf, so a sessions push re-renders
          only it, not the whole shell */}
      <AttentionSignals label={title} />
      {/* the counts for the desktop app's island at the MacBook notch (#7669), only in a desktop app that has it */}
      {window.personaDesktop?.setIslandState && <DesktopIslandSignals />}
    </div>
    </RailContext.Provider>
    </PageBar.Provider>
  );
}

// The hub was never reached (offline, or it is down): an empty state that says so and tries again on a tap, instead of
// every page loading forever. Once connected, the page comes back by itself.
function Offline({ trying }: { trying: boolean }) {
  const paused = useStore((s) => s.link.paused);
  return (
    <div className="flex h-full flex-col">
      <EmptyHead />
      <div className="flex min-h-0 flex-1 flex-col pb-[10vh]" role="status">
        <Empty
          icon="hub"
          title={t(paused ? "lib-connection.paused" : "app.offline_title")}
          detail={t("app.offline_detail")}
          action={<Button tone="secondary" icon="retry" busy={trying} onClick={reconnectNow}>{trying ? t("app.connecting") : t("app.retry")}</Button>}
        />
      </div>
    </div>
  );
}

// A tab link whose tab is gone (closed, or herdr restarted with new ids) and no pane to fall back to.
function TabGone() {
  return (
    <NoticePage>
      <p className="text-[13px] text-ink-2">{t("app.tab_gone")}</p>
    </NoticePage>
  );
}

// A notice in the middle of the page, in place of what the address names.
function NoticePage({ children }: { children: React.ReactNode }) {
  return (
    <div className="flex h-full flex-col">
      <EmptyHead />
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-6 text-center">{children}</div>
    </div>
  );
}

// A `/s/…` link whose id prefix more than one session on the machine starts with (#2464): pick one, none is guessed.
function SessionChoices({ mid, sid }: { mid: string; sid: string }) {
  // read here, not in the shell: the list keeps up with the machine's pushes without drawing the whole app again
  const all = useStore((s) => pageRows(s, mid));
  const loaded = useStore((s) => s.loaded);
  const preferTab = useHerdrTabName();
  const link = resolveSessionLink(all, mid, sid, loaded);
  const candidates = link.kind === "ambiguous" ? link.candidates : [];
  return (
    <NoticePage>
      <p className="text-[13px] text-ink-2">{t("app.session_choices", { count: candidates.length, sid })}</p>
      <ul className="flex w-full max-w-96 flex-col gap-1">
        {candidates.map((s) => {
          const to = sessionLinkRoute(all, s);
          return (
            <li key={s.session_id}>
              <a href={href(to)} onClick={(e) => onLinkClick(e, to)} className="flex flex-col items-start gap-0.5 rounded-control px-3 py-2 text-left hover:bg-hover">
                <span className="w-full truncate text-[13px] font-medium text-ink">{sessionTitle(s, preferTab)}</span>
                <span className="w-full truncate font-mono text-[11.5px] text-ink-3">{s.session_id}</span>
                {(s.cwd || s.activity_at || s.updated_at) && (
                  <span className="w-full truncate text-[11.5px] text-ink-3">{[shortPath(s.cwd), ago(s.activity_at || s.updated_at)].filter(Boolean).join(" · ")}</span>
                )}
              </a>
            </li>
          );
        })}
      </ul>
    </NoticePage>
  );
}

// Signing in with the link's token: a moment, no form.
function Joining() {
  return (
    <div className="flex min-h-full items-center justify-center bg-page" role="status" aria-live="polite">
      <span className="flex items-center gap-2 text-[13px] text-ink-2">
        <Spinner />
        {t("app.joining")}
      </span>
    </div>
  );
}
