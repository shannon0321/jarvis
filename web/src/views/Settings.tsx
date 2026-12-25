// Settings: appearance and language, this browser, "Notifications" (this browser's), "Models" (settings/models: who works
// with which model and what can be used), the other devices, the owner's rules and the external assistants. Everything else
// is changed by telling the main conversation.
import { BASE, stripBase } from "../lib/base";
import { pushInner } from "../lib/entry";
import { useScrollMemory } from "../lib/scroll-memory";
import { lazy, Suspense, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api, errorText } from "../lib/api";
import { revokeDeviceToken, SCOPED_DEVICE_MINT, splitDevices } from "../lib/devices";
import { ago } from "../lib/format";
import { install, useInstall, type InstallState } from "../lib/pwa";
import { useStore } from "../lib/store";
import { Button, cx, EASE, Loading, toast } from "../ui/atoms";
import { Icon, type IconName } from "../ui/icons";
import { SegmentedTrack } from "../ui/Segmented";
import { setTheme, useTheme, type Theme } from "./theme";
import { Group, Row, Pill, RowConfirm } from "./settings/SettingsParts";
import { LanguageRow } from "./settings/LanguageRow";
import { DeviceOnlyRow } from "./settings/DeviceOnlyRow";
import { useDisconnect } from "./DisconnectBrowser";
import { ModelsPage } from "./settings/models/ModelsPage";
import { NotificationSettings } from "./settings/NotificationSettings";
import { DesktopSettings } from "./settings/DesktopSettings";
import { ConnectDevice } from "./settings/ConnectDevice";
import { ScopedDeviceToken } from "./settings/ScopedDeviceToken";
import { otherManager, pinManagerAt, useChosenManager } from "../lib/manager-choice";
import { ASSISTANT_TABS, redirectLegacySettings, settingsAt, TAB_GROUPS, TAB_INFO } from "./settings/nav";
import { settingsHref, type Tab } from "../lib/settings-href";
import { SHEET_QUERY, useMedia } from "../ui/overlay";
import { usePageTurn } from "../ui/page-turn";
import { PageBar, PageHead } from "../ui/PageHead";
import { t } from "../i18n";

// ── types ───────────────────────────

interface DeviceToken {
  id: string;
  name: string;
  kind: string;
  role: string;
  scopes?: string[];
  created_at?: string;
  last_seen?: string;
  /** Set once revoked: the hub keeps listing it (lib/devices.ts). */
  revoked_at?: string;
}

/** What the current assistant's pages ask of its manager besides their merged lists and configuration editors (which
 *  name it themselves): model providers and external connections. */
const ASSISTANT_PREFIXES = ["/launchers", "/a2a"];
const Connections = lazy(() => import("./settings/Connections").then((m) => ({ default: m.Connections })));
const KnowledgeRules = lazy(() => import("./settings/KnowledgeRules").then((m) => ({ default: m.KnowledgeRules })));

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
  // Back from a category opened from the list: the URL went back, the page follows it.
  useEffect(() => {
    const back = () => {
      if (stripBase(location.pathname) !== "/settings") return;
      const now = readSettingsLocation();
      setAt((was) => (was.tab === now.tab && was.sub === now.sub && was.section === now.section ? was : now));
    };
    addEventListener("popstate", back);
    return () => removeEventListener("popstate", back);
  }, []);
  const listed = phone && !at.tab;
  const tab: Tab = at.tab ?? "general";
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
    const section = document.getElementById(`settings-${at.section}`);
    if (!section) return;
    section.scrollIntoView?.({ block: "start" });
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => section.scrollIntoView?.({ block: "start" }));
    observer.observe(section);
    if (scroller.current) observer.observe(scroller.current);
    const timer = setTimeout(() => observer.disconnect(), 500);
    return () => { clearTimeout(timer); observer.disconnect(); };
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
            <div key={ASSISTANT_TABS.has(tab) ? `${tab}@${picked ?? ""}` : tab} className="mx-auto max-w-[760px] px-5 py-6 sm:px-8" style={phone ? undefined : { animation: `fade-up 320ms ${EASE} both` }}>
              {tab === "general" && <General onOpenRules={() => drill("rules")} />}
              {tab === "notifications" && <NotificationSettings />}
              {tab === "models" && <ModelsPage purpose={sub} onPurpose={(id) => pick("models", id)} />}
              {tab === "connections" && <Suspense fallback={<Loading />}><Connections focus={sub} /></Suspense>}
              {tab === "devices" && <Devices />}
              {tab === "rules" && <Suspense fallback={<Loading />}><KnowledgeRules /></Suspense>}
            </div>
          )}
        </div>
      </div>
    </div></PageBar.Provider>
  );
}

/** The desktop category list. */
function SettingsNav({ tab, onPick, contentId }: { tab: Tab; onPick: (k: Tab) => void; contentId: string }) {
  return (
    <aside className="relative z-10 flex w-46 shrink-0 flex-col bg-inset">
      <nav aria-label={t("settings.categories")} className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-2">
        {TAB_GROUPS.map((group) => (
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
        "relative flex h-8 w-full items-center gap-2 rounded-[7px] px-2.5 text-left text-[13px] transition-colors",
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
  return (
    <nav aria-label={t("settings.categories")}>
      {TAB_GROUPS.map((group) => (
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

// ── Models ──────────────────────────────────────────────

function deviceScopeLabel(scope: string) {
  const [kind, id] = scope.split(":");
  if (kind === "a2a.lease") return t("settings-scoped-device.scope_a2a_lease") + " · " + id;
  if (kind === "a2a.callback") return id ? t("settings-scoped-device.scope_a2a_callback_peer") + " · " + id : t("settings-scoped-device.scope_a2a_callback");
  return scope;
}

function Devices() {
  const canMint = useStore((s) => s.features.includes(SCOPED_DEVICE_MINT));
  const [data, setData] = useState<{ tokens: DeviceToken[]; current?: string } | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [confirm, setConfirm] = useState<string | null>(null);
  const [connecting, setConnecting] = useState(false);
  const load = () => {
    setLoading(true);
    return api<{ tokens: DeviceToken[]; current?: string }>("/auth/tokens")
      .then((r) => (setData({ tokens: r.tokens ?? [], current: r.current }), setError("")))
      .catch((e) => setError(errorText(e)))
      .finally(() => setLoading(false));
  };
  useEffect(() => void load(), []);

  const revoke = async (id: string) => {
    try {
      await revokeDeviceToken(id);
      toast(t("settings.revoked_toast"), "ok");
      setConfirm(null);
      void load();
    } catch (e) {
      toast(errorText(e), "error");
    }
  };
  const kind: Record<string, string> = { phone: t("settings.kind_phone"), watch: t("settings.kind_watch"), other: t("settings.kind_cli"), web: t("settings.kind_web") };
  const roles: Record<string, string> = { answer: t("settings.role_answer"), scoped: t("settings.role_scoped") };
  const { active, revoked } = splitDevices(data?.tokens ?? [], data?.current);
  const current = active.find((device) => device.id === data?.current);

  // A revoked credential is shown greyed, with when it was revoked and no "Revoke" (iOS DeviceCredentials.swift).
  const row = (tok: DeviceToken, gone: boolean) => (
    <div key={tok.id} className="flex items-center gap-3 px-4 py-2.5">
      <Icon name={tok.kind === "phone" ? "phone" : tok.kind === "watch" ? "watch" : "web"} size={15} className="shrink-0 text-ink-3" />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-2">
          <span className={cx("truncate text-[13px]", gone ? "text-ink-3" : "text-ink")}>{tok.name || tok.id}</span>
          {tok.id === data?.current && <Pill tone="green">{t("settings.this_browser")}</Pill>}
          {tok.role !== "full" && <Pill>{roles[tok.role] ?? tok.role}</Pill>}
        </div>
        <div className="mt-0.5 truncate text-[11.5px] text-ink-3">
          {kind[tok.kind] ?? tok.kind}
          {gone && tok.revoked_at ? ` · ${t("settings.revoked_ago", { time: ago(tok.revoked_at) })}` : ""}
          {!gone && tok.last_seen ? ` · ${t("settings.used_ago", { time: ago(tok.last_seen) })}` : ""}
          {tok.created_at ? ` · ${t("settings.added_ago", { time: ago(tok.created_at) })}` : ""}
        </div>
        {tok.scopes?.length ? (
          <div className="mt-0.5 break-words text-xs text-ink-3">{tok.scopes.map(deviceScopeLabel).join(" · ")}</div>
        ) : null}
        {/* the bare a2a.callback reports on every external Agent's tasks: older tokens hold it */}
        {!gone && tok.scopes?.includes("a2a.callback") && (
          <div className="mt-0.5 break-words text-xs text-attention" data-broad-scope="a2a.callback">{t("settings-scoped-device.broad_callback")}</div>
        )}
      </div>
      {!gone && tok.id !== data?.current && (
        <RowConfirm
          open={confirm === tok.id}
          confirm={t("settings.confirm_revoke")}
          onCancel={() => setConfirm(null)}
          onConfirm={() => void revoke(tok.id)}
          trigger={
            <Button tone="quiet" onClick={() => setConfirm(tok.id)} className="text-red enabled:hover:text-red">
              {t("settings.revoke")}
            </Button>
          }
        />
      )}
    </div>
  );

  return (
    <>
      {!data && !error && <Loading />}
      {error && <div className="mb-4 flex items-center gap-3">
        <p role="alert" className="min-w-0 flex-1 text-[13px] break-words text-red">{error}</p>
        <Button icon="retry" onClick={() => void load()} busy={loading}>{t("settings.retry")}</Button>
      </div>}
      {data && (
        <Group
          anchor="devices"
          title={t("settings.devices_title", { count: active.length })}
          footer={t("settings.devices_footer")}
          right={
            <div className="flex shrink-0 flex-wrap items-center justify-end gap-1">
              <Button tone="quiet" icon="plus" onClick={() => setConnecting(true)} className="whitespace-nowrap">
                {t("settings-connectdevice.add")}
              </Button>
            </div>
          }
        >
          {active.length === 0 && <p className="px-4 py-3 text-[12.5px] text-ink-3">{t("settings.no_devices")}</p>}
          {active.map((tok) => row(tok, false))}
        </Group>
      )}
      {canMint && (data?.current === "" || current?.role === "full" && current.kind === "web") &&
        <ScopedDeviceToken onCreated={() => void load()} />}
      {data && revoked.length > 0 && <Group title={t("settings.revoked_title", { count: revoked.length })}>{revoked.map((tok) => row(tok, true))}</Group>}
      <ConnectDevice open={connecting} onClose={() => setConnecting(false)} onPaired={() => void load()} />
    </>
  );
}
