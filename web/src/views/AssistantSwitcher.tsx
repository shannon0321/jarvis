// The head of the left column: the current assistant and whose it is, whose menu has the pages, its own profile and Settings, and, where
// there are several assistants or hubs, those to change to. The remembered identity stands there while the roster loads or a temporary
// read fails; a hub without a roster has the product's mark in its place. The current pick is kept per hub (lib/manager-choice.ts),
// including while its roster loads after a reload.
import { memo, useId, useState } from "react";
import { t } from "../i18n";
import { useAssistantIdentity } from "../lib/assistant-identity";
import { BREATHING, connStatus, phaseTone, type ConnPhase } from "../lib/connection";
import { chooseManager, useShownManager } from "../lib/manager-choice";
import { NONE_WAITING, useWaitingManagers } from "../lib/manager-attention";
import { needsYouLabel } from "../lib/needs-you";
import { loadRoster, managerError, managerOf, managerOrder, multiManager, renewCode, shownName, statusLine, switcherLine, switcherManagers, useRoster, type InstallCode, type Manager, type Tone } from "../lib/managers";
import { useMainPose } from "../lib/main-pose";
import { useOwner } from "../lib/owner";
import { refreshReadiness } from "../lib/readiness";
import { navigate, type Route } from "../lib/router";
import { routeAfterSwitch, sidebarActiveKey } from "../lib/persona-nav";
import { AppMark } from "../ui/AppMark";
import { AssistantAvatar } from "../ui/AssistantAvatar";
import { PersonaAvatar } from "./assistant/Persona";
import { cx, Menu, Spinner, toast, useMenu, useNow, type MenuItem } from "../ui/atoms";
import { Icon } from "../ui/icons";
import { usePhonePage } from "../ui/PageHead";
import { hubMenuItems, useHubs } from "./Hubs";
import { lazyDialog } from "../ui/LazyOverlay";
import type { ShownCode } from "./ManagerInstall";
import { pageItems, type NavPage } from "./SidebarParts";

// The install code of an assistant still installing opens only on a click: its chunk loads on the first open, not with
// the first screen (src/startup-preload.ts FIRST_SCREEN_BUDGET).
type CodeProps = { open: boolean; shown: ShownCode | null; onClose: () => void; onCode: (c: InstallCode, id: string) => void };
const CodeDialog = lazyDialog<CodeProps>(() => import("./ManagerInstall").then(({ CodeDialog: Code }) => ({ open: _open, ...rest }: CodeProps) => <Code {...rest} />));

// The install codes this page was given, by manager: a row still installing shows its code again while it lasts,
// rather than asking for a new one (which ends the old).
const codes = new Map<string, InstallCode>();

/** Makes `m` the current assistant and shows the page that is its own: a page about one thing of the assistant left
 *  behind goes back to that thing's list (lib/persona-nav.ts routeAfterSwitch). */
function switchAssistant(m: Manager, route: Route) {
  chooseManager(m.id);
  const to = routeAfterSwitch(route);
  if (to) navigate(to);
  void refreshReadiness({ force: true });
  toast(t("sidebar.switched_to", { assistant: shownName(m) }), "ok");
}

type Connection = { phase: ConnPhase; online: number; total: number };
/** `pages`: what its menu leads to. `dock`: on the folded sidebar it is its face alone, with these handlers for the dock's tip. */
type SwitcherProps = Connection & { route: Route; pages: readonly NavPage[]; onNavigate?: () => void; dock?: React.HTMLAttributes<HTMLButtonElement> };

/** The current assistant by name, its record once it is installed, and its state in a line: its own, or the connection's
 *  while the hub is out of reach, which matters more. */
export function useAssistantLine({ phase, online, total }: Connection, now = Date.now()) {
  const record = managerOf(useRoster(), useShownManager());
  const known = record?.installing ? null : record;
  const own = known && phase === "online";
  const identity = useAssistantIdentity();
  return { name: identity ? shownName(identity) : "Persona", known, own: Boolean(own), line: own ? switcherLine(known, now) : connStatus(phase, online, total) };
}

// The status dot's colours, matching AssistantAvatar's (its disc is replaced by the look's face for the default
// assistant, but the corner marks read the same).
const FACE_STATUS: Record<Tone, string> = { green: "bg-green", grey: "bg-line-strong", accent: "bg-orange" };

/** How large the face is, in the column and on the dock: twice what the butler's head is drawn at, so that he is sharp. */
const FACE = 32;

/** The default assistant's head: the chosen look, which shows what Main is doing where it is the butler, with the same presence and
 *  waiting marks as a monogram. */
const DefaultAssistantFace = memo(function DefaultAssistantFace({ tone, waiting }: { tone?: Tone; waiting: boolean }) {
  const mark = 9;
  return (
    <span aria-hidden className="relative inline-flex shrink-0">
      <PersonaAvatar size={FACE} state={useMainPose()} />
      {tone && (
        <span
          data-avatar-status={tone}
          className={cx("absolute -right-px -bottom-px rounded-full ring-2 ring-canvas", FACE_STATUS[tone])}
          style={{ width: mark, height: mark }}
        />
      )}
      {waiting && (
        <span
          data-avatar-waiting
          className="absolute -top-px -right-px rounded-full bg-amber ring-2 ring-canvas"
          style={{ width: mark, height: mark }}
        />
      )}
    </span>
  );
});

// What waits keeps its separate gate: only several installed assistants subscribe to sessions, cards and tasks. One
// assistant still shows identity and the roster without subscribing to them.
export const AssistantSwitcher = memo(function AssistantSwitcher(props: SwitcherProps) {
  return multiManager(useRoster()) ? <WatchedSwitcher {...props} /> : <SwitcherRow {...props} waiting={NONE_WAITING} />;
});

function WatchedSwitcher(props: SwitcherProps) {
  return <SwitcherRow {...props} waiting={useWaitingManagers()} />;
}

/** The roster's rows (each assistant) and the install code a row still installing opens: the list the sidebar's head
 *  shows. `open`: whether the list is open (its lines count minutes then). */
function useAssistantList(route: Route, waiting: ReadonlySet<string>, open: boolean) {
  const roster = useRoster();
  const current = useShownManager();
  const [shown, setShown] = useState<ShownCode | null>(null);
  const [asking, setAsking] = useState(false);
  // the lines count minutes (an install code running out, "last synced"): once a minute while the list is open
  const now = useNow(30_000, open);

  // a manager still installing: its install commands, with the code this page has while it lasts, else a new one
  const showCode = async (m: Manager) => {
    const kept = codes.get(m.id);
    if (kept && Date.parse(kept.expires_at) > Date.now()) return setShown({ id: m.id, name: shownName(m), code: kept, fresh: true });
    setAsking(true);
    try {
      const r = await renewCode(m.id, m.name, true);
      codes.set(r.id, r.code);
      setShown({ id: r.id, name: shownName(m), code: r.code, fresh: true });
      void loadRoster();
    } catch (e) {
      toast(managerError(e), "error");
    } finally {
      setAsking(false);
    }
  };

  const installed = roster ? managerOrder(roster) : [];
  const installing = roster ? roster.managers.filter((m) => m.installing) : [];
  // the Default tag counts a hidden built-in too (it still runs); only its row is left out (#9055)
  const several = installed.length > 1;
  const listed = roster ? switcherManagers(roster) : [];
  const row = (m: Manager): MenuItem => ({
    key: `assistant:${m.id}`,
    label: shownName(m),
    tag: several && m.id === roster?.default ? t("settings-managers.default") : undefined,
    detail: switcherLine(m, now),
    lead: <AssistantAvatar id={m.id} name={shownName(m)} isDefault={m.id === roster?.default} size={28} status={statusLine(m, now).tone} ring="ring-surface" />,
    // an offline one: the whole row faded (avatar, name and line), still chosen like the others
    dim: !m.online && !m.installing,
    ...(m.installing ? {} : { radio: true, checked: m.id === current, waiting: m.id !== current && waiting.has(m.id) ? needsYouLabel() : undefined }),
    onSelect: () => {
      if (m.installing) void showCode(m);
      else if (m.id !== current) switchAssistant(m, route);
    },
  });
  const items: MenuItem[] = roster ? [...listed, ...installing].map(row) : [];
  const dialogs = (
    <CodeDialog
      open={Boolean(shown)}
      shown={shown}
      onClose={() => setShown(null)}
      onCode={(code, id) => {
        codes.set(id, code);
        setShown((s) => (s ? { ...s, code, id } : s));
        void loadRoster();
      }}
    />
  );
  return { items, dialogs, asking, now };
}

const SwitcherRow = memo(function SwitcherRow({ phase, online, total, route, pages, onNavigate, dock, waiting }: SwitcherProps & { waiting: ReadonlySet<string> }) {
  const menu = useMenu();
  const roster = useRoster();
  const current = useShownManager();
  const otherHubs = hubMenuItems(useHubs());
  const { items, dialogs, asking, now } = useAssistantList(route, waiting, Boolean(menu.anchor));
  const statusId = useId();
  const { name, known, line } = useAssistantLine({ phase, online, total }, now);
  const me = useAssistantIdentity();
  const owner = useOwner()?.name.trim();
  const linked = phase === "online";
  const othersWaiting = [...waiting].some((id) => id !== current);
  // a mark on its face, and a line under the name, only where something is wrong: the assistant, or the hub out of reach
  const state = known ? statusLine(known, now).tone : undefined, tone = linked && state !== "green" ? state : undefined;
  const wrong = !linked || tone ? line : "";
  // on a phone it stands in the page's bar, after the way back
  const bar = usePhonePage() !== null;
  // The pill over the page tells the lost connection, with a button; here it is for the ear alone. A phone's column lies over that.
  const shown = linked || bar;
  // The default assistant is the Persona of the main conversation: show its chosen look's face (so changing the look
  // changes this face too), not the first-letter disc every other assistant keeps (#6401).
  const isDefaultAssistant = !!me && me.id === roster?.default;
  return (
    <>
      <button
        type="button"
        onClick={menu.open}
        aria-haspopup="menu"
        aria-expanded={Boolean(menu.anchor)}
        aria-label={othersWaiting ? t("sidebar.switcher_label_waiting", { name }) : dock ? name : undefined}
        aria-describedby={wrong && !dock ? statusId : undefined}
        aria-description={dock ? line : undefined}
        data-assistant-switcher={me?.id ?? ""}
        {...dock}
        className={dock ? "dock-item dock-face" : cx("flex h-9 min-w-0 items-center gap-2 rounded-control text-left transition-[background-color] duration-(--dur-touch) hover:bg-hover max-sm:h-11", bar ? "px-1.5" : "flex-1 pr-1.5 pl-0.5", menu.anchor && "bg-hover")}
      >
        {me ? (
          isDefaultAssistant ? (
            <DefaultAssistantFace tone={tone} waiting={othersWaiting} />
          ) : (
            <AssistantAvatar id={me.id} name={shownName(me)} isDefault={false} size={FACE} status={tone} waiting={othersWaiting} />
          )
        ) : (
          <AppMark size={FACE} />
        )}
        {dock ? !linked && <span aria-hidden data-conn-dot className={cx("absolute right-px bottom-px size-[9px] rounded-full ring-2 ring-canvas", phaseTone(phase).color)} style={phaseTone(phase).breathing ? BREATHING : undefined} /> : <><span className="min-w-0">
          <span className="flex items-center gap-1.5 text-card-title font-semibold text-ink">
            <span className="min-w-0 truncate">{name}</span>
            {/* the menu is gone while the hub makes an install code: the row says it is busy */}
            {asking ? <Spinner size={12} /> : <Icon name="chevron" size={12} className="shrink-0 text-ink-3" />}
          </span>
          {wrong && <span id={statusId} data-assistant-line className={shown ? "-mt-0.5 flex items-center gap-1.5 text-submeta text-ink-3" : "sr-only"}>
            {!linked && <span aria-hidden data-conn-dot className={cx("size-1.5 shrink-0 rounded-full", phaseTone(phase).color)} style={phaseTone(phase).breathing ? BREATHING : undefined} />}
            <span className="min-w-0 truncate">{wrong}</span>
          </span>}
          {/* whose assistant it is, unless the line has a problem to tell */}
          {owner && !(wrong && shown) && <span data-assistant-owner className="-mt-0.5 block truncate text-submeta text-ink-3">{t("sidebar.owner_assistant", { person: owner })}</span>}
        </span></>}
      </button>
      {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} width={240} items={[
        // one assistant is the name the menu hangs on
        ...(items.length > 1 ? [{ key: "assistants", label: t("sidebar.assistants"), heading: true, onSelect: () => {} }, ...items] : []),
        ...pageItems(pages, sidebarActiveKey(route), onNavigate).map((item, i) => i === 0 && items.length > 1 ? { ...item, divider: true } : item),
        ...(me ? [{ key: "profile", label: t("sidebar.assistant_profile"), icon: "info" as const, onSelect: () => { navigate({ name: "profile" }); onNavigate?.(); } }] : []),
        // the other hubs in this browser's list (#1014)
        ...otherHubs,
      ]} />}
      {dialogs}
    </>
  );
});
