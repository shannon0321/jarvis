// Settings › Capabilities: what the owner's Agents have wired up — tools and MCP, hooks, channels and the inbox, and
// the record — read only, with the brakes. Every change is asked of the main conversation.
import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { prefillPersona } from "../../../lib/outbox";
import { useStore } from "../../../lib/store";
import type { Tab } from "../../../lib/settings-href";
import type { Wiring } from "../../../lib/types";
import { pauseWiring, readWiring } from "../../../lib/wiring";
import { Button, cx, IconButton, Loading, Menu, toast } from "../../../ui/atoms";
import { Notice } from "../../../ui/ErrorNotice";
import { SearchField } from "../../../ui/SearchField";
import { SegmentedTrack } from "../../../ui/Segmented";
import { SettingsHint, Group } from "../SettingsParts";
import { WIRING_FEATURE } from "../nav";
import { HooksTab } from "./HooksTab";
import { InboxTab } from "./InboxTab";
import { ToolsTab } from "./ToolsTab";
import { TraceTab } from "./TraceTab";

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
  const [header, setHeader] = useState<Wiring | null>(null);
  // Bumped by a brake or a refresh: the open section reads again.
  const [turn, setTurn] = useState(0);
  const [building, setBuilding] = useState(false);
  const [menu, setMenu] = useState<HTMLElement | null>(null);
  const [busy, setBusy] = useState(false);
  const go = (next: Section) => {
    setSection(next);
    nameSection(next);
  };
  const paused = header?.alerts.all_hooks_paused === true;

  const pauseAll = useCallback(async (on: boolean) => {
    setBusy(true);
    try {
      await pauseWiring({ target: "all_hooks", paused: on });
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
  const alerts = (header?.exceptions ?? []).filter((a) => a.kind !== "all_hooks_paused");
  const brake = header?.capabilities.global_hook_pause !== false;
  return (
    <div data-wiring-page="">
      <div className="mb-3 flex items-center justify-end gap-2">
        <h2 className="min-w-0 flex-1 truncate text-sm font-semibold text-ink max-sm:hidden">{t("wiring.title")}</h2>
        <Button size="sm" icon="plus" expanded={building} aria-controls="wiring-build" onClick={() => setBuilding((b) => !b)}>{t("wiring.ask_build")}</Button>
        <IconButton icon="more" label={t("wiring.menu")} onClick={(e) => setMenu(menu ? null : e.currentTarget)} />
        {menu && <Menu anchor={menu} align="right" width={264} onClose={() => setMenu(null)} items={[
          { key: "pause", label: t(paused ? "wiring.resume_all" : "wiring.pause_all"), icon: paused ? "play" : "pause", disabled: busy || !brake, onSelect: () => void pauseAll(!paused) },
          { key: "refresh", label: t("wiring.refresh"), icon: "retry", onSelect: () => setTurn((n) => n + 1) },
        ]} />}
      </div>

      {building && <BuildBar />}

      <SegmentedTrack role="group" label={t("wiring.tabs")} className="mb-3 flex rounded-control p-0.5" thumbClassName="rounded-chip">
        {SECTIONS.map((s) => (
          <button key={s} type="button" data-wiring-tab={s} data-selected={section === s} aria-pressed={section === s} onClick={() => go(s)}
            className={cx("relative z-[1] flex min-h-8 flex-1 items-center justify-center gap-1.5 whitespace-nowrap rounded-chip px-2 text-meta leading-tight transition-colors duration-150 pointer-coarse:min-h-11",
              section === s ? "font-medium text-ink" : "text-ink-2 hover:text-ink")}>
            {sectionLabel[s]}
          </button>
        ))}
      </SegmentedTrack>

      {paused && (
        <Notice tone="attention" compact className="mb-3" message={t("wiring.paused_all")} data-wiring-paused=""
          actions={<Button size="sm" busy={busy} onClick={() => void pauseAll(false)}>{t("wiring.resume")}</Button>} />
      )}
      {alerts.length > 0 && <Alerts alerts={alerts} onGo={go} />}

      {section === "tools" && <ToolsTab turn={turn} onHeader={setHeader} />}
      {section === "hooks" && <HooksTab turn={turn} onHeader={setHeader} onOpenTab={onOpenTab} />}
      {section === "inbox" && <InboxTab turn={turn} onHeader={setHeader} />}
      {section === "trace" && <Record turn={turn} known={header !== null} onHeader={setHeader} />}

      {header && header.kernel_invariants.length > 0 && (
        <p data-wiring-invariants="" className="mt-5 flex flex-wrap gap-x-3 gap-y-0.5 text-label leading-relaxed text-ink-3">
          <span className="font-medium">{t("wiring.always_on")}</span>
          {header.kernel_invariants.map((k) => <span key={k}>{t(`wiring.invariant_${k}`)}</span>)}
        </p>
      )}
    </div>
  );
}

/** The record's read carries no header, so one is read beside it: what is in force stands over the record too. Opened by
 *  its address, the two show together, so nothing moves under a finger. */
function Record({ turn, known, onHeader }: { turn: number; known: boolean; onHeader: (h: Wiring) => void }) {
  const [ready, setReady] = useState(known);
  useEffect(() => {
    const controller = new AbortController();
    const settle = (h?: Wiring) => {
      if (controller.signal.aborted) return;
      if (h) onHeader(h);
      setReady(true);
    };
    readWiring({ section: "hooks", limit: 1 }, controller.signal).then(settle, () => settle());
    return () => controller.abort();
  }, [turn]);
  return ready ? <TraceTab turn={turn} /> : <Loading />;
}

const ALERT_SECTION: Record<string, Section> = {
  tripped_hooks: "hooks", uncertain_inbox: "inbox", offline_nodes: "trace", overflow_roles: "tools",
  awaiting_approval: "tools", definition_changed: "tools", config_error: "tools", source_error: "tools",
};

/** What wants a look, each a press that goes to it. */
function Alerts({ alerts, onGo }: { alerts: Wiring["exceptions"]; onGo: (s: Section) => void }) {
  return (
    <div data-wiring-alerts="" role="status" className="mb-3 flex flex-wrap items-center gap-x-3 gap-y-1 rounded-card border border-line bg-surface px-3 py-2 text-label">
      <span className="text-attention">{t("wiring.alerts")}</span>
      {alerts.map((a) => (
        <button key={a.kind} type="button" onClick={() => onGo(ALERT_SECTION[a.kind] ?? "tools")}
          className="touch-hit text-accent-ink underline-offset-2 hover:underline">
          {t(`wiring.alert_${a.kind}`, { count: a.count })}
        </button>
      ))}
    </div>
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
