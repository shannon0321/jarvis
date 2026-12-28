// Settings: appearance and language, this browser, "Notifications" (this browser's), "Models" (settings/models: who works
// with which model and what can be used), the other devices, the owner's rules, what is wired up (settings/wiring) and the
// external assistants. Everything else is changed by telling the main conversation. Each category but General loads its
// own code when it is opened.
import { BASE, stripBase } from "../lib/base";
import { pushInner, useEntry } from "../lib/entry";
import { useScrollMemory } from "../lib/scroll-memory";
import { lazy, Suspense, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { lazyPage } from "../lib/lazy-page";
import { install, useInstall, type InstallState } from "../lib/pwa";
import { useStore } from "../lib/store";
import { useOwner } from "../lib/owner";
import { Button, cx, Loading } from "../ui/atoms";
import { Icon, type IconName } from "../ui/icons";
import { SegmentedTrack } from "../ui/Segmented";
import { setTheme, useTheme, type Theme } from "./theme";
import { Group, Row, Pill } from "./settings/SettingsParts";
import { LanguageRow } from "./settings/LanguageRow";
import { DeviceOnlyRow } from "./settings/DeviceOnlyRow";
import { useDisconnect } from "./DisconnectBrowser";
import { DesktopSettings } from "./settings/DesktopSettings";
import { otherManager, pinManagerAt, useChosenManager } from "../lib/manager-choice";
import { ASSISTANT_TABS, redirectLegacySettings, settingsAt, TAB_GROUPS, TAB_INFO, WIRING_FEATURE } from "./settings/nav";
import { settingsHref, type Tab } from "../lib/settings-href";
import { SHEET_QUERY, useMedia } from "../ui/overlay";
import { usePageTurn } from "../ui/page-turn";
import { PageBar, PageHead } from "../ui/PageHead";
import { t } from "../i18n";

/** What the current assistant's pages ask of its manager besides their merged lists and configuration editors (which
 *  name it themselves): model providers and external connections. */
const ASSISTANT_PREFIXES = ["/launchers", "/a2a"];
const Connections = lazy(() => import("./settings/Connections").then((m) => ({ default: m.Connections })));
const NamesSettings = lazyPage(() => import("./names/NamesSettings").then((m) => m.NamesSettings));
const KnowledgeRules = lazy(() => import("./settings/KnowledgeRules").then((m) => ({ default: m.KnowledgeRules })));
const ModelsPage = lazyPage(() => import("./settings/models/ModelsPage").then((m) => m.ModelsPage));
const NotificationSettings = lazyPage(() => import("./settings/NotificationSettings").then((m) => m.NotificationSettings));
const Devices = lazyPage(() => import("./settings/Devices").then((m) => m.Devices));
const WiringPage = lazyPage(() => import("./settings/wiring/WiringPage").then((m) => m.WiringPage));

// ── page ────────────────────────────────────────────────

function readSettingsLocation() {
  const redirect = redirectLegacySettings(location.search, location.hash);
  if (redirect) history.replaceState(history.state, "", BASE + redirect);
  return settingsAt(location.search, location.hash);
}

export function Settings() {
  const phone = useMedia(SHEET_QUERY);
  // The category (null: none named, the phone's list) and the purpose (model configuration) it has open.
  const [place, setAt] = useState(readSettingsLocation);
  // Back from the list's categories, and from the Rules page a row of General opened, turns the other way.
  const { at, bar } = usePageTurn(phone, { at: place, bar: useContext(PageBar) }, ({ at: { tab: from } }, { at: { tab: to } }) => from === to ? undefined : to && !(from === "rules" && to === "general") ? "on" : "back");
  // The address changed under the open page (⌘K or a link went to a category, or Back): the page follows it.
  const entry = useEntry();
  useEffect(() => {
    if (stripBase(location.pathname) !== "/settings") return;
    const now = readSettingsLocation();
    setAt((was) => (was.tab === now.tab && was.sub === now.sub && was.section === now.section ? was : now));
  }, [entry]);
  const listed = phone && !at.tab;
  const answered = useStore((s) => Boolean(s.assistant)), named = Boolean(useOwner());
  // a manager from before names has no Names page: an address that names it opens General
  const tab: Tab = at.tab === "names" && answered && !named ? "general" : at.tab ?? "general";
  // one scroller shows the list and every page: each keeps its own spot, and Back to the list lands where it was.
  // A purpose opens in a dialog over the Models page, not a page: the key leaves it out, so opening and closing it
  // leave the page where it was.
  const scroller = useRef<HTMLDivElement>(null);
  useScrollMemory(scroller, listed ? "settings" : `settings/${tab}`);
  const { sub } = at;
  // The Models page reads and writes the current assistant only:
  // its model providers ask that assistant's manager while the page is open.
  const picked = useChosenManager();
  useLayoutEffect(() => (ASSISTANT_TABS.has(tab) ? pinManagerAt(ASSISTANT_PREFIXES, otherManager(picked ?? undefined)) : undefined), [tab, picked]);
  // Another assistant made current with a purpose open: that purpose is the last assistant's, so the page goes back to its list.
  const [pickSeen, setPickSeen] = useState(picked);
  if (pickSeen !== picked) {
    setPickSeen(picked);
    if (ASSISTANT_TABS.has(tab) && sub) setAt({ tab, sub: null, section: null });
  }
  // the address follows a purpose closed so
  useLayoutEffect(() => {
    if (ASSISTANT_TABS.has(tab) && !sub && settingsAt(location.search, location.hash).sub) history.replaceState(history.state, "", BASE + settingsHref(tab, null, phone));
  }, [tab, sub, phone]);
  useEffect(() => {
    if (!at.section || listed) return;
    const id = `settings-${at.section}`;
    let resize: ResizeObserver | undefined, watch: MutationObserver | undefined, timer: ReturnType<typeof setTimeout> | undefined;
    const land = (section: HTMLElement) => {
      section.scrollIntoView?.({ block: "start" });
      if (typeof ResizeObserver === "undefined") return;
      resize = new ResizeObserver(() => section.scrollIntoView?.({ block: "start" }));
      resize.observe(section);
      if (scroller.current) resize.observe(scroller.current);
      timer = setTimeout(() => resize?.disconnect(), 500);
    };
    const section = document.getElementById(id);
    if (section) land(section);
    else if (scroller.current && typeof MutationObserver !== "undefined") {
      // its page's code is still on the way: land once the section is there
      watch = new MutationObserver(() => {
        const there = document.getElementById(id);
        if (!there) return;
        watch?.disconnect();
        land(there);
      });
      watch.observe(scroller.current, { childList: true, subtree: true });
    }
    return () => { watch?.disconnect(); resize?.disconnect(); clearTimeout(timer); };
  }, [tab, at.section, listed]);
  const contentId = useId();
  const pick = (k: Tab, id: string | null = null) => {
    setAt({ tab: k, sub: id, section: null });
    const to = settingsHref(k, id, phone);
    // from the phone's list the category goes on top of it, so Back returns to it; another category or purpose keeps the
    // entry's way back to the list
    if (listed) pushInner({}, BASE + to);
    else history.replaceState(history.state, "", BASE + to);
  };
  // A row of General that opens another category: a phone goes down into it, so Back returns to General.
  const drill = (k: Tab) => {
    if (!phone) return pick(k);
    setAt({ tab: k, sub: null, section: null });
    pushInner({}, BASE + settingsHref(k, null, true));
  };
  const title = phone && at.tab ? TAB_INFO[tab].label : t("settings.title"), page = useMemo(() => bar && { ...bar, name: title }, [bar, title]);
  return (
    <PageBar.Provider value={page}><div className="relative flex h-full min-h-0 min-w-0 flex-col overflow-hidden">
      <PageHead><h1 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{title}</h1></PageHead>
      <div className="flex min-h-0 min-w-0 flex-1">
        {!phone && <SettingsNav tab={tab} onPick={pick} contentId={contentId} />}
        <div ref={scroller} id={contentId} role={listed ? undefined : "region"} aria-label={listed ? undefined : TAB_INFO[tab].label} tabIndex={0} className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain focus-ring focus-ring-inset">
          {listed ? (
            <div className="px-4 py-5">
              <SettingsList onPick={pick} />
            </div>
          ) : (
            <div key={ASSISTANT_TABS.has(tab) ? `${tab}@${picked ?? ""}` : tab} className="mx-auto max-w-[760px] px-5 py-6 sm:px-8">
              {tab === "names" && <Suspense fallback={<Loading />}><NamesSettings /></Suspense>}
              {tab === "general" && <General onOpenRules={() => drill("rules")} />}
              {tab === "notifications" && <Suspense fallback={<Loading />}><NotificationSettings /></Suspense>}
              {tab === "models" && <Suspense fallback={<Loading />}><ModelsPage purpose={sub} onPurpose={(id) => pick("models", id)} /></Suspense>}
              {tab === "connections" && <Suspense fallback={<Loading />}><Connections focus={sub} /></Suspense>}
              {tab === "devices" && <Suspense fallback={<Loading />}><Devices /></Suspense>}
              {tab === "rules" && <Suspense fallback={<Loading />}><KnowledgeRules /></Suspense>}
              {tab === "wiring" && <Suspense fallback={<Loading />}><WiringPage onOpenTab={drill} /></Suspense>}
            </div>
          )}
        </div>
      </div>
    </div></PageBar.Provider>
  );
}

/** The categories this server has: Capabilities only where it serves them, Names only where the assistant keeps the owner's name. */
function useTabGroups() {
  const wired = useStore((s) => s.features.includes(WIRING_FEATURE));
  const named = Boolean(useOwner());
  return TAB_GROUPS.map((group) => ({ ...group, tabs: group.tabs.filter((k) => (wired || k !== "wiring") && (named || k !== "names")) }));
}

/** The desktop category list. */
function SettingsNav({ tab, onPick, contentId }: { tab: Tab; onPick: (k: Tab) => void; contentId: string }) {
  const groups = useTabGroups();
  return (
    <aside className="relative z-10 flex w-46 shrink-0 flex-col border-r border-line bg-canvas">
      <nav aria-label={t("settings.categories")} className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-2">
        {groups.map((group) => (
          <div key={group.label} role="group" aria-label={group.label} className="pt-3 first:pt-1">
            <p aria-hidden="true" className="px-2.5 pb-1 text-label text-ink-3">{group.label}</p>
            {group.tabs.map((k) => <NavRow key={k} k={k} selected={tab === k} contentId={contentId} onPick={onPick} />)}
          </div>
        ))}
      </nav>
    </aside>
  );
}

function NavRow({ k, selected, contentId, onPick }: { k: Tab; selected: boolean; contentId: string; onPick: (k: Tab) => void }) {
  const info = TAB_INFO[k];
  return (
    <button
      type="button"
      onClick={() => onPick(k)}
      aria-current={selected ? "page" : undefined}
      aria-controls={contentId}
      className={cx(
        "relative flex h-8 w-full items-center gap-2 rounded-control px-2.5 text-left text-meta transition-colors focus-visible:z-10",
        selected ? "sidebar-row-float font-medium text-ink" : "text-ink-2 hover:bg-hover hover:text-ink",
      )}
    >
      <Icon name={info.icon} size={15} className="shrink-0" />
      <span className="truncate" title={info.label}>{info.label}</span>
    </button>
  );
}

/** The phone's first page of Settings: the categories in a grouped card, each opening its page (as on iOS). */
function SettingsList({ onPick }: { onPick: (k: Tab) => void }) {
  const groups = useTabGroups();
  return (
    <nav aria-label={t("settings.categories")}>
      {groups.map((group) => (
        <Group key={group.label} title={group.label} anchor="nav">
          {group.tabs.map((k) => (
            <Row key={k} icon={TAB_INFO[k].icon} label={TAB_INFO[k].label} hint={TAB_INFO[k].hint} onClick={() => onPick(k)} />
          ))}
        </Group>
      ))}
    </nav>
  );
}


// ── General ─────────────────────────────────────────────

const KnowledgeSettings = lazy(() => import("./settings/KnowledgeSettings").then((module) => ({ default: module.KnowledgeSettings })));

function General({ onOpenRules }: { onOpenRules: () => void }) {
  const theme = useTheme();
  const themes: { k: Theme; label: string; icon: IconName }[] = [
    { k: "system", label: t("language.system"), icon: "monitor" },
    { k: "light", label: t("settings.theme_light"), icon: "sun" },
    { k: "dark", label: t("settings.theme_dark"), icon: "moon" },
  ];

  return (
    <>
      <Group title={t("settings.appearance")} anchor="appearance">
        <div className="p-2" data-settings-row="theme">
          <SegmentedTrack role="group" label={t("settings.appearance")} className="flex rounded-control p-0.5" thumbClassName="rounded-chip">
            {themes.map((th) => (
              <button
                key={th.k}
                type="button"
                onClick={() => setTheme(th.k)}
                data-selected={theme === th.k}
                aria-pressed={theme === th.k}
                className={cx(
                  "relative z-[1] flex min-h-8 flex-1 items-center justify-center gap-1.5 whitespace-nowrap rounded-chip px-2 text-meta leading-tight transition-colors duration-150 pointer-coarse:min-h-11",
                  theme === th.k ? "font-medium text-ink" : "text-ink-2 hover:text-ink",
                )}
              >
                <Icon name={th.icon} size={14} />
                {th.label}
              </button>
            ))}
          </SegmentedTrack>
        </div>
        <LanguageRow />
        <DeviceOnlyRow />
      </Group>

      <DesktopSettings />
      <Suspense fallback={null}><KnowledgeSettings onOpenRules={onOpenRules} /></Suspense>
      <About />
    </>
  );
}

function About() {
  const hubName = useStore((s) => s.hubName);
  const disconnect = useDisconnect();
  return (
    <Group title={t("settings.this_browser")} footer={t("settings.this_browser_footer")} anchor="this-browser">
      <Row label={t("settings.hub_address")} mono anchor="hub-address">
        {location.host}
      </Row>
      {hubName && <Row label={t("settings.hub")}>{hubName}</Row>}
      <InstallRow />
      <div className="flex justify-end px-4 py-2.5" data-settings-row="disconnect">
        <Button tone="quiet" icon="logout" onClick={disconnect.start} busy={disconnect.busy} className="text-red enabled:hover:text-red">
          {t("settings.disconnect_browser")}
        </Button>
      </div>
      {disconnect.dialog}
    </Group>
  );
}

// Installing the web client as an app (lib/pwa.ts): the browser's prompt where it has one, else where to find it.
const INSTALL_HINT: Record<InstallState, string> = {
  installed: t("settings.install_installed"),
  prompt: t("settings.install_prompt"),
  ios: t("settings.install_ios"),
  safari: t("settings.install_safari"),
  insecure: t("settings.install_insecure"),
  menu: t("settings.install_menu"),
};

function InstallRow() {
  const state = useInstall();
  return (
    <Row label={t("settings.install_app")} hint={INSTALL_HINT[state]} wrapHint anchor="install-app">
      {state === "installed" && <Pill tone="green">{t("settings.installed")}</Pill>}
      {state === "prompt" && (
        <Button icon="download" onClick={() => void install()}>
          {t("settings.install")}
        </Button>
      )}
    </Row>
  );
}
