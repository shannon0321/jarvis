// "Android phone" on a computer's page (/machines/<id>#android): the per-computer switch for the built-in Android
// phone MCP source and its live phone observation (ready / locked / unauthorized / unplugged / missing adb or runtime).
// Reads only from manager state when off (0 node probes) and probes this computer only when enabled and online.
import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { androidPresentation } from "../../lib/machine-alerts";
import { errorText, isAbort } from "../../lib/api";
import { useStore } from "../../lib/store";
import type { MachineAndroid } from "../../lib/types";
import {
  ANDROID_SOURCE_ID,
  readWiring,
  readWiringAndroidStatus,
  setWiringSourceMachine,
  WIRING_ANDROID_STATUS_FEATURE,
} from "../../lib/wiring";
import { Button, cx, EASE, Spinner, toast } from "../../ui/atoms";
import { Away, Here, StatusMark } from "../../ui/StatusMark";
import { Switch } from "../settings/SettingsParts";

export function AndroidSection({ mid, online, work = false, os }: {
  mid: string;
  online: boolean;
  work?: boolean;
  os?: string;
}) {
  const canAndroidStatus = useStore((s) => s.features.includes(WIRING_ANDROID_STATUS_FEATURE));
  const [sourceId, setSourceId] = useState(ANDROID_SOURCE_ID);
  const [enabled, setEnabled] = useState(false);
  const [status, setStatus] = useState<MachineAndroid | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [checking, setChecking] = useState(false);
  const [saving, setSaving] = useState(false);
  const [loadError, setLoadError] = useState("");
  const reqId = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  const prevOnline = useRef(online);

  const load = useCallback(async (targetMid: string, allowAndroidRoute: boolean) => {
    abortRef.current?.abort();
    const ctrl = new AbortController();
    abortRef.current = ctrl;
    const id = ++reqId.current;
    setChecking(true);
    try {
      if (allowAndroidRoute) {
        const res = await readWiringAndroidStatus(targetMid, ctrl.signal);
        if (ctrl.signal.aborted || reqId.current !== id) return;
        const on = (res.machines ?? []).includes(targetMid);
        setSourceId(res.source_id || ANDROID_SOURCE_ID);
        setEnabled(on);
        setStatus(on ? (res.statuses?.[targetMid] ?? null) : null);
      } else {
        const res = await readWiring({ section: "tools", kind: "main", page: 1 }, ctrl.signal);
        if (ctrl.signal.aborted || reqId.current !== id) return;
        const row = res.tools?.roles[0]?.server_summaries.find((r) => r.server_id === "android" || r.id === ANDROID_SOURCE_ID);
        setSourceId(row?.id || ANDROID_SOURCE_ID);
        setEnabled(Boolean(row?.machines?.includes(targetMid)));
        setStatus(null);
      }
      setLoaded(true);
      setLoadError("");
    } catch (e) {
      if (ctrl.signal.aborted || isAbort(e) || reqId.current !== id) return;
      setLoadError(errorText(e));
    } finally {
      if (!ctrl.signal.aborted && reqId.current === id) setChecking(false);
    }
  }, []);

  // Reset and read current enablement whenever the viewed computer or route capability changes.
  useEffect(() => {
    if (work) return;
    setSourceId(ANDROID_SOURCE_ID);
    setEnabled(false);
    setStatus(null);
    setLoaded(false);
    setLoadError("");
    prevOnline.current = online;
    void load(mid, canAndroidStatus);
    return () => {
      abortRef.current?.abort();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mid, work, canAndroidStatus, load]);

  // If the computer comes back online while Android control is already enabled, refresh live phone status once.
  useEffect(() => {
    const wasOnline = prevOnline.current;
    prevOnline.current = online;
    if (work || !loaded || !enabled || !canAndroidStatus) return;
    if (!wasOnline && online) void load(mid, true);
  }, [online, work, loaded, enabled, canAndroidStatus, mid, load]);

  if (work) return null;

  const toggle = async (on: boolean) => {
    setSaving(true);
    try {
      const res = await setWiringSourceMachine(sourceId, mid, on);
      const nextOn = res.machines ? res.machines.includes(mid) : on;
      setEnabled(nextOn);
      setLoaded(true);
      setLoadError("");
      if (!nextOn) {
        abortRef.current?.abort();
        setStatus(null);
        setChecking(false);
      } else if (online && canAndroidStatus) {
        await load(mid, true);
      } else {
        setStatus(null);
      }
    } catch (e) {
      toast(t(on ? "machines-androidsection.turn_on_failed" : "machines-androidsection.turn_off_failed", { error: errorText(e) }), "error");
    } finally {
      setSaving(false);
    }
  };

  const recheck = () => void load(mid, canAndroidStatus);
  const view = status ? androidPresentation(status, os) : null;
  const switchDisabled = saving || !loaded || (!online && !enabled);

  return (
    <section data-testid="android-section">
      <div className="mb-2.5 flex min-h-7 items-center gap-2 px-1">
        <h2 className="text-meta font-medium text-ink">{t("machines-androidsection.title")}</h2>
      </div>
      <div className="overflow-hidden rounded-card bg-surface shadow-card" style={{ animation: `fade-up 420ms ${EASE} both` }}>
        <div className="flex items-center gap-3 px-4 py-3">
          <div className="min-w-0 flex-1">
            <div className="text-meta text-ink">{t("machines-androidsection.allow")}</div>
            <div className="mt-0.5 text-label text-ink-3">{t("machines-androidsection.allow_detail")}</div>
          </div>
          {saving && <Spinner />}
          <Switch
            on={enabled}
            onChange={(on) => void toggle(on)}
            disabled={switchDisabled}
            label={t("machines-androidsection.allow")}
          />
        </div>
        {!loaded && loadError && (
          <div className="flex flex-col items-start gap-2.5 border-t border-line px-4 py-3">
            <p className="text-label text-attention" role="status">{loadError}</p>
            <Button size="sm" tone="secondary" icon="retry" busy={checking} onClick={recheck}>
              {t("machines-androidsection.recheck")}
            </Button>
          </div>
        )}
        {enabled && (
          <div className="flex flex-col items-start gap-2.5 border-t border-line px-4 py-3">
            {!online ? (
              <StatusLine tone="muted" text={t("machines-androidsection.offline")} />
            ) : checking && !view ? (
              <p className="flex items-center gap-2 text-meta text-ink-2" role="status">
                <Spinner />
                {t("machines-androidsection.checking")}
              </p>
            ) : view ? (
              <>
                <StatusLine tone={view.tone} text={view.summary} state={status?.state ?? (status?.ready ? "ready" : "unknown")} />
                {view.detail && <p className="text-label leading-relaxed text-ink-2">{view.detail}</p>}
                {view.command && (
                  <code data-android-command="" className="block max-w-full overflow-x-auto rounded-control bg-inset px-2.5 py-1.5 font-mono text-label text-ink shadow-hairline select-text">
                    {view.command}
                  </code>
                )}
                {canAndroidStatus && (
                  <Button size="sm" tone="secondary" icon="retry" busy={checking} onClick={recheck}>
                    {t("machines-androidsection.recheck")}
                  </Button>
                )}
              </>
            ) : loadError ? (
              <>
                <StatusLine tone="attention" text={loadError} />
                {canAndroidStatus && (
                  <Button size="sm" tone="secondary" icon="retry" busy={checking} onClick={recheck}>
                    {t("machines-androidsection.recheck")}
                  </Button>
                )}
              </>
            ) : (
              <>
                <StatusLine tone="muted" text={t("machines-androidsection.unobserved")} />
                {canAndroidStatus && (
                  <Button size="sm" tone="secondary" icon="retry" busy={checking} onClick={recheck}>
                    {t("machines-androidsection.recheck")}
                  </Button>
                )}
              </>
            )}
          </div>
        )}
      </div>
    </section>
  );
}

function StatusLine({ tone, text, state }: { tone: "ready" | "attention" | "muted"; text: string; state?: string }) {
  return (
    <p className="flex items-start gap-2 text-meta" role="status" data-android-state={state}>
      <span className="mt-1 flex shrink-0 items-center">
        {tone === "ready" ? <Here /> : tone === "attention" ? <StatusMark state="needs_you" size="sm" label={false} /> : <Away />}
      </span>
      <span className={cx("min-w-0 break-words", tone === "attention" ? "font-medium text-attention" : tone === "ready" ? "font-medium text-ink" : "text-ink-2")}>
        {text}
      </span>
    </p>
  );
}
