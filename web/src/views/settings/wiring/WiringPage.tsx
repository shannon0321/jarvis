// Settings › Capabilities: what the owner's Agents have wired up — tools and MCP, hooks, channels and the inbox, and
// the record — read only, with the brakes. Every change is asked of the main conversation.
import { useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { prefillPersona } from "../../../lib/outbox";
import { href, onLinkClick } from "../../../lib/router";
import { useStore } from "../../../lib/store";
import type { Tab } from "../../../lib/settings-href";
import type { Wiring } from "../../../lib/types";
import { pauseWiring, readWiring } from "../../../lib/wiring";
import { Button, Collapse, cx, IconButton, Menu, toast } from "../../../ui/atoms";
import { Notice } from "../../../ui/ErrorNotice";
import { lazyDialog } from "../../../ui/LazyOverlay";
import { SearchField } from "../../../ui/SearchField";
import { SegmentedTrack } from "../../../ui/Segmented";
import { SettingsHint, Group } from "../SettingsParts";
import { WIRING_FEATURE } from "../nav";
import { HooksTab } from "./HooksTab";
import { InboxTab } from "./InboxTab";
import { Unread, useHeld, WaitContext, WiringCache } from "./parts";
import { ToolsTab } from "./ToolsTab";
import { TraceTab } from "./TraceTab";

const ImportDialog = lazyDialog(() => import("./ImportDialog").then((m) => m.ImportDialog));

type Section = "tools" | "hooks" | "inbox" | "trace";
const SECTIONS: Section[] = ["tools", "hooks", "inbox", "trace"];
const sectionLabel: Record<Section, string> = {
  tools: t("wiring.tab_tools"), hooks: t("wiring.tab_hooks"), inbox: t("wiring.tab_inbox"), trace: t("wiring.tab_trace"),
};

function sectionNamed(): Section {
  const named = new URLSearchParams(location.search).get("section");
  return SECTIONS.find((s) => s === named) ?? "tools";
}

/** The address keeps the section, so a link or a reload opens it again. */
function nameSection(section: Section) {
  const url = new URL(location.href);
  url.searchParams.set("section", section);
  history.replaceState(history.state, "", url.pathname + url.search + url.hash);
}

export function WiringPage({ onOpenTab }: { onOpenTab: (tab: Tab) => void }) {
  const supported = useStore((s) => s.features.includes(WIRING_FEATURE));
  const connected = useStore((s) => s.features.length > 0);
  const [section, setSection] = useState<Section>(sectionNamed);
  const [switchCount, setSwitchCount] = useState(0);
  const [pressedTab, setPressedTab] = useState<Section | null>(null);
  const [header, setHeader] = useState<Wiring | null>(null);
  // Bumped by a brake or a refresh: clears the page's SWR cache and re-reads the open section.
  const [turn, setTurn] = useState(0);
  const [building, setBuilding] = useState(false);
  const [importing, setImporting] = useState(false);
  const [menu, setMenu] = useState<HTMLElement | null>(null);
  const [busy, setBusy] = useState(false);
  const cacheRef = useRef<Map<string, unknown> | null>(null);
  if (!cacheRef.current) cacheRef.current = new Map();
  const area = useHeld();

  const go = (next: Section) => {
    if (next === section) return;
    area.hold();
    setSwitchCount((n) => n + 1);
    setSection(next);
    nameSection(next);
  };
  const refresh = useCallback(() => {
    cacheRef.current?.clear();
    setTurn((n) => n + 1);
  }, []);
  const paused = header?.alerts.all_hooks_paused === true;

  const pauseAll = useCallback(async (on: boolean) => {
    setBusy(true);
    try {
      await pauseWiring({ target: "all_hooks", paused: on });
      cacheRef.current?.clear();
      setTurn((n) => n + 1);
      setHeader((h) => h && { ...h, alerts: { ...h.alerts, all_hooks_paused: on } });
      toast(t(on ? "wiring.paused_toast" : "wiring.resumed_toast"), "ok", { label: t("wiring.undo"), run: () => void pauseAll(!on) });
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy(false);
    }
  }, []);

  if (!supported) {
    return connected ? <Group anchor="wiring-unsupported"><SettingsHint>{t("wiring.unsupported")}</SettingsHint></Group> : null;
  }
  const alerts = (header?.exceptions ?? []).filter((a) => a.kind !== "all_hooks_paused" && a.kind !== "source_error");
  const brake = header?.capabilities.global_hook_pause !== false;
  const dryRun = header?.capabilities.dry_run !== false;
  const arrive = switchCount > 0;
  return (
    <WiringCache.Provider value={cacheRef.current}>
      <div data-wiring-page="">
        <div className="mb-3 flex items-center justify-end gap-2">
          <h2 className="min-w-0 flex-1 truncate text-sm font-semibold text-ink max-sm:hidden">{t("wiring.title")}</h2>
          <Button size="sm" icon="plus" expanded={building} aria-controls="wiring-build" onClick={() => setBuilding((b) => !b)}>{t("wiring.ask_build")}</Button>
          <IconButton icon="more" label={t("wiring.menu")} onClick={(e) => { if (!menu) void ImportDialog.preload(); setMenu(menu ? null : e.currentTarget); }} />
          {menu && <Menu anchor={menu} align="right" width={264} onClose={() => setMenu(null)} items={[
            { key: "import", label: t("wiring.import_menu"), icon: "download", disabled: !dryRun, onSelect: () => setImporting(true) },
            { key: "pause", label: t(paused ? "wiring.resume_all" : "wiring.pause_all"), icon: paused ? "play" : "pause", disabled: busy || !brake, onSelect: () => void pauseAll(!paused) },
            { key: "refresh", label: t("wiring.refresh"), icon: "retry", onSelect: refresh },
          ]} />}
        </div>

        <ImportDialog open={importing} onClose={() => setImporting(false)} />

        <Collapse open={building} lazy><BuildBar /></Collapse>

        <SegmentedTrack role="group" label={t("wiring.tabs")} className="mb-3 flex rounded-control p-0.5" thumbClassName="rounded-chip">
          {SECTIONS.map((s) => (
            <button key={s} type="button" data-wiring-tab={s} data-selected={section === s} aria-pressed={section === s}
              onClick={() => go(s)}
              onPointerDown={() => setPressedTab(s)}
              onPointerUp={() => setPressedTab(null)}
              onPointerLeave={() => setPressedTab(null)}
              onPointerCancel={() => setPressedTab(null)}
              className={cx(
                "relative z-[1] flex min-h-8 flex-auto items-center justify-center gap-1.5 whitespace-nowrap rounded-chip px-1.5 text-label leading-tight transition-colors duration-(--dur-state) motion-reduce:transition-none pointer-coarse:min-h-11 sm:flex-1 sm:px-3 sm:text-meta",
                section === s ? "font-medium text-ink" : pressedTab === s ? "text-ink" : "text-ink-2 hover:text-ink",
              )}>
              {sectionLabel[s]}
            </button>
          ))}
        </SegmentedTrack>

        {/* Mounted once the first header lands so initial entry never bounces, and later changes glide open/shut. */}
        {header && (
          <>
            <Collapse open={paused} lazy>
              <Notice tone="attention" compact className="mb-3" message={t("wiring.paused_all")} data-wiring-paused=""
                actions={<Button size="sm" busy={busy} onClick={() => void pauseAll(false)}>{t("wiring.resume")}</Button>} />
            </Collapse>
            <Collapse open={alerts.length > 0} lazy>
              <Alerts alerts={alerts} section={section} onGo={go} />
            </Collapse>
          </>
        )}

        <div ref={area.box} data-wiring-panel="" style={area.style}>
          <WaitContext.Provider value={area.wait}>
            {section === "tools" && <ToolsTab turn={turn} arrive={arrive} onHeader={setHeader} />}
            {section === "hooks" && <HooksTab turn={turn} arrive={arrive} onHeader={setHeader} onOpenTab={onOpenTab} />}
            {section === "inbox" && <InboxTab turn={turn} arrive={arrive} onHeader={setHeader} />}
            {section === "trace" && <Record turn={turn} known={header !== null} arrive={arrive} onHeader={setHeader} />}
          </WaitContext.Provider>
        </div>

        {header && header.kernel_invariants.length > 0 && (
          <p data-wiring-invariants="" className="mt-5 flex flex-wrap gap-x-3 gap-y-0.5 text-label leading-relaxed text-ink-3">
            <span className="font-medium">{t("wiring.always_on")}</span>
            {header.kernel_invariants.map((k) => <span key={k}>{t(`wiring.invariant_${k}`)}</span>)}
          </p>
        )}
      </div>
    </WiringCache.Provider>
  );
}

/** The record's read carries no header, so one is read beside it: what is in force stands over the record too. Opened by
 *  its address, the two show together, so nothing moves under a finger. */
function Record({ turn, known, arrive, onHeader }: { turn: number; known: boolean; arrive: boolean; onHeader: (h: Wiring) => void }) {
  const [ready, setReady] = useState(known);
  const wait = useContext(WaitContext);
  useLayoutEffect(() => (!ready ? wait?.register() : undefined), [ready, wait]);
  useEffect(() => {
    // another section's read holds the header already: only a brake or a refresh since makes it old
    if (known && turn === 0) return;
    const controller = new AbortController();
    const settle = (h?: Wiring) => {
      if (controller.signal.aborted) return;
      if (h) onHeader(h);
      setReady(true);
    };
    readWiring({ section: "hooks", limit: 1 }, controller.signal).then(settle, () => settle());
    return () => controller.abort();
  }, [turn]);
  return ready ? <TraceTab turn={turn} arrive={arrive} /> : <Unread error="" onRetry={() => {}} />;
}

const ALERT_SECTION: Record<string, Section> = {
  tripped_hooks: "hooks", uncertain_inbox: "inbox", offline_nodes: "trace", overflow_roles: "tools",
  awaiting_approval: "tools", definition_changed: "tools", config_error: "tools",
};

/** What wants a look, each a press that goes to it. The record names an offline computer by a link, so from the record a
 *  single one's press goes straight on to its page. */
function Alerts({ alerts, section, onGo }: { alerts: Wiring["exceptions"]; section: Section; onGo: (s: Section) => void }) {
  // Keep the last non-empty alert set visible while the strip folds shut.
  const [last, setLast] = useState(alerts);
  if (alerts.length > 0 && alerts !== last) setLast(alerts);
  // real 44 px boxes on a touch screen: these wrap, and centred touch squares would cover one another's press
  const look = "inline-flex items-center text-link pointer-coarse:min-h-11";
  return (
    <Notice
      tone="attention"
      compact
      role="status"
      className="mb-3"
      data-wiring-alerts=""
      message={
        <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span className="font-medium text-ink max-sm:basis-full">{t("wiring.alerts")}</span>
          {last.map((a) => {
            const words = t(`wiring.alert_${a.kind}`, { count: a.count });
            const mid = section === "trace" && a.kind === "offline_nodes" && a.count === 1 ? a.links[0]?.id : undefined;
            if (mid) {
              const to = { name: "machine", mid } as const;
              return <a key={a.kind} href={href(to)} onClick={(e) => onLinkClick(e, to)} className={look}>{words}</a>;
            }
            return <button key={a.kind} type="button" onClick={() => onGo(ALERT_SECTION[a.kind] ?? "tools")} className={look}>{words}</button>;
          })}
        </span>
      }
    />
  );
}

const IDEAS = () => [t("wiring.idea_tool"), t("wiring.idea_hook"), t("wiring.idea_inbox"), t("wiring.idea_role")];

/** One line of intent, sent to the main conversation to build. */
function BuildBar() {
  const [what, setWhat] = useState("");
  const field = useRef<HTMLDivElement>(null);
  useEffect(() => { field.current?.querySelector("input")?.focus(); }, []);
  const send = () => {
    if (what.trim()) void prefillPersona(t("wiring.build_text", { what: what.trim() }));
  };
  return (
    <div id="wiring-build" className="mb-3 rounded-card bg-surface p-3 shadow-card">
      <div ref={field} className="flex items-center gap-2">
        <SearchField icon={false} value={what} onChange={setWhat} placeholder={t("wiring.build_placeholder")}
          onKeyDown={(e) => { if (e.key === "Enter" && !e.nativeEvent.isComposing) send(); }} className="min-w-0 flex-1 pointer-coarse:h-11" />
        <Button tone="primary" disabled={!what.trim()} onClick={send}>{t("wiring.build_send")}</Button>
      </div>
      <div className="mt-2 flex flex-wrap gap-1.5">
        {IDEAS().map((idea) => (
          <button key={idea} type="button" onClick={() => setWhat(t("wiring.idea_prefill", { idea }))}
            className="touch-hit inline-flex h-5.5 items-center rounded-chip bg-field px-2 text-label text-ink-2 hover:text-ink">
            {idea}
          </button>
        ))}
      </div>
    </div>
  );
}
