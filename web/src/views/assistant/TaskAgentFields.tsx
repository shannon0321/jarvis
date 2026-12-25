// Direct coding-Agent target configuration for scheduled tasks (reuse_agent / new_agent).
// Lazy-loaded from TaskEditor so the Assistant-only path stays lean.
import { useEffect, useMemo, useRef, useState } from "react";
import { api, errorText } from "../../lib/api";
import { sessionIdPrefix, sessionTitle } from "../../lib/format";
import { cliEfforts, defaultModel, effortChoices, listedModel, machineLaunchers, providerModels, savedEffort, type MachineLaunchers } from "../../lib/launcher-models";
import { useChosenManager, useKnownDefault } from "../../lib/manager-choice";
import { launcherTitle } from "../../lib/provider-names";
import { taskBoundAgent, taskStartsFresh, type AgentBusyPolicy, type AgentTarget, type Task } from "../../lib/routines";
import { computerListed, pushedSessions } from "../../lib/rows/sessions";
import { stateName } from "../../lib/state-labels";
import { useStore } from "../../lib/store";
import type { Session } from "../../lib/types";
import { ModelPicker, type ModelList } from "../../ui/ModelPicker";
import { Button, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Field, inputClass, Segmented } from "./parts";
import { t } from "../../i18n";

const HINT = "mt-1.5 px-1 text-[11.5px] leading-relaxed text-ink-3";

/** Whether the assistant can hand this Agent a task. */
export function isReusableAgent(s: Session): boolean {
  if (s.assistant || s.deleted || s.is_subagent) return false;
  // the hub says who may bring a stopped Agent back: one only the owner can resume takes no work from the assistant
  if (s.capabilities?.resume_by && !s.capabilities.resume_by.includes("assistant")) return false;
  if (s.source_kind && s.capabilities && !s.capabilities.send && s.state !== "offline" && s.status !== "offline") {
    return false;
  }
  return true;
}

function sessionStateTag(s: Session): string {
  if (s.state === "needs_you") return stateName("needs_you");
  if (s.state === "working" || s.status === "working") return stateName("working");
  if (s.state === "offline" || s.status === "offline") return stateName("offline");
  return "";
}

function sessionOptionLabel(s: Session): string {
  const agent = s.agent_label || s.agent || "";
  const state = sessionStateTag(s);
  return [sessionTitle(s), agent, state].filter(Boolean).join(" · ");
}

export function TaskAgentFields({
  draft,
  saved,
  disabled,
  busyFresh,
  onChange,
  onStartOver,
  onOpenAgent,
}: {
  draft: Task;
  saved?: Task | null;
  disabled: boolean;
  busyFresh: boolean;
  onChange: (patch: Partial<Task>) => void;
  onStartOver: () => void;
  onOpenAgent: (mid: string, sid: string) => void;
}) {
  const target = draft.agent_target;
  const machines = useStore((s) => s.machines);
  const storeSessions = useStore((s) => s.sessions);
  const sessionSummaries = useStore((s) => s.sessionSummaries);
  const pushed = useStore((s) => s.pushedSessions);
  const picked = useChosenManager();
  const knownDefault = useKnownDefault();
  const manager = picked ?? knownDefault;

  const availableMachines = useMemo(
    () => machines.filter((m) => !m.manager || m.manager === manager),
    [machines, manager],
  );
  const machineId = target?.machine_id ?? "";
  const mode = target?.mode ?? "reuse_agent";

  // Lazily fetch full session list when picking an existing Agent and store has no sessions for that computer.
  const [fetchedSessions, setFetchedSessions] = useState<Session[] | null>(null);
  const [loadingSessions, setLoadingSessions] = useState(false);

  const cachedMachineSessions = useMemo(() => {
    if (!machineId) return [] as Session[];
    const byId = new Map<string, Session>();
    for (const s of sessionSummaries) {
      if (s.machine_id === machineId && isReusableAgent(s)) byId.set(s.session_id, s);
    }
    for (const s of storeSessions[machineId] ?? []) {
      if (isReusableAgent(s)) byId.set(s.session_id, s);
    }
    if (pushed) for (const s of pushedSessions()) {
      if (s.machine_id === machineId && !byId.has(s.session_id) && isReusableAgent(s)) byId.set(s.session_id, s);
    }
    return [...byId.values()];
  }, [machineId, sessionSummaries, storeSessions, pushed]);

  useEffect(() => {
    if (mode !== "reuse_agent" || !machineId || cachedMachineSessions.length > 0 || computerListed(machineId)) return;
    const controller = new AbortController();
    setLoadingSessions(true);
    api<{ sessions?: Session[] }>("/sessions?summary=0&limit=200", { signal: controller.signal })
      .then((res) => {
        if (!controller.signal.aborted) setFetchedSessions(res.sessions ?? []);
      })
      .catch(() => {})
      .finally(() => {
        if (!controller.signal.aborted) setLoadingSessions(false);
      });
    return () => controller.abort();
  }, [mode, machineId, cachedMachineSessions.length]);

  const agentSessions = useMemo(() => {
    if (!machineId) return [] as Session[];
    const byId = new Map<string, Session>();
    for (const s of fetchedSessions ?? []) {
      if (s.machine_id === machineId && isReusableAgent(s)) byId.set(s.session_id, s);
    }
    for (const s of cachedMachineSessions) {
      byId.set(s.session_id, s);
    }
    return [...byId.values()].sort((a, b) => {
      const aOff = a.state === "offline" || a.status === "offline" ? 1 : 0;
      const bOff = b.state === "offline" || b.status === "offline" ? 1 : 0;
      if (aOff !== bOff) return aOff - bOff;
      return (b.updated_at ?? "").localeCompare(a.updated_at ?? "");
    });
  }, [machineId, fetchedSessions, cachedMachineSessions]);

  // Agent launchers & models for new_agent (without purpose: "task" so Agent launchers are fetched).
  const [launcherCatalog, setLauncherCatalog] = useState<{ key: string; list?: MachineLaunchers; error?: string }>();
  const [modelCatalog, setModelCatalog] = useState<{ key: string; models: ModelList }>();
  const [reload, setReload] = useState(0);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [query, setQuery] = useState("");
  const search = useRef<HTMLInputElement>(null);

  const launcherKey = JSON.stringify([manager, machineId, reload]);
  const launchers = launcherCatalog?.key === launcherKey ? launcherCatalog.list : undefined;
  const defaultLauncher = launchers?.default?.provider?.replace(/^launcher\./, "") ?? "";
  const effectiveLauncher = target?.launcher || defaultLauncher;
  const modelKey = JSON.stringify([manager, machineId, effectiveLauncher, reload]);
  const models: ModelList = modelCatalog?.key === modelKey ? modelCatalog.models : { status: "idle" };
  const modelsPending = models.status === "idle" || models.status === "loading";

  useEffect(() => {
    if (mode !== "new_agent" || !manager || !machineId) return;
    const controller = new AbortController();
    machineLaunchers(machineId, { manager, signal: controller.signal }).then(
      (list) => { if (!controller.signal.aborted) setLauncherCatalog({ key: launcherKey, list }); },
      (e) => { if (!controller.signal.aborted) setLauncherCatalog({ key: launcherKey, error: errorText(e) }); },
    );
    return () => controller.abort();
  }, [mode, manager, machineId, reload, launcherKey]);

  useEffect(() => {
    setPickerOpen(false);
    setQuery("");
    if (mode !== "new_agent" || !manager || !machineId || !effectiveLauncher) return;
    const controller = new AbortController();
    setModelCatalog({ key: modelKey, models: { status: "loading" } });
    providerModels(`launcher.${effectiveLauncher}`, { manager, machine: machineId, signal: controller.signal, refresh: reload > 0 })
      .then((list) => { if (!controller.signal.aborted) setModelCatalog({ key: modelKey, models: { status: "ready", list } }); })
      .catch((e) => { if (!controller.signal.aborted) setModelCatalog({ key: modelKey, models: { status: "error", error: errorText(e) } }); });
    return () => controller.abort();
  }, [mode, manager, machineId, effectiveLauncher, reload, modelKey]);

  if (!target) return null;

  const setTarget = (patch: Partial<AgentTarget>) => onChange({ agent_target: { ...target, ...patch } });
  const busyPolicy: AgentBusyPolicy = target.if_busy === "queue" ? "queue" : "skip";
  const freshEachRun = taskStartsFresh(draft);
  const bound = taskBoundAgent(saved && saved.agent_target?.mode === target.mode ? saved : draft);

  const knownLaunchers = launchers?.launchers ?? [];
  const list = models.list;
  const selectedModel = target.model ? listedModel(list?.models ?? [], target.model) : defaultModel(list?.models ?? []);
  const inherited = !target.launcher && launchers?.default ? launchers.default : {};
  const efforts = list
    ? effortChoices(list, target.model || "", inherited, cliEfforts(list.agent, knownLaunchers.find((l) => l.name === effectiveLauncher)))
    : [];
  const defaultLabel = t("assistant-taskeditor.follow_launcher");
  const defaultEffort = inherited.effort || selectedModel?.default_effort;
  const launcherError = launcherCatalog?.key === launcherKey ? launcherCatalog.error : "";

  return (
    <div className="flex flex-col gap-3 rounded-card bg-inset p-3 shadow-hairline">
      <Field label={t("assistant-taskeditor.agent_computer")}>
        <select
          className={inputClass}
          value={machineId}
          disabled={disabled}
          onChange={(e) => {
            const nextMid = e.target.value;
            if (mode === "reuse_agent") {
              setTarget({ machine_id: nextMid, session_id: "", session_title: undefined, session_agent: undefined, session_state: undefined });
            } else {
              setTarget({ machine_id: nextMid, launcher: "", model: "", effort: "" });
            }
          }}
        >
          <option value="">{t("assistant-taskeditor.agent_computer_pick")}</option>
          {machineId && !availableMachines.some((m) => m.id === machineId) && (
            <option value={machineId}>{target.machine_name || machineId}</option>
          )}
          {availableMachines.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name}{m.online ? "" : ` · ${t("assistant-taskeditor.computer_offline")}`}
            </option>
          ))}
        </select>
      </Field>

      {mode === "reuse_agent" ? (
        <>
          <Field label={t("assistant-taskeditor.agent_session")}>
            <select
              className={inputClass}
              value={target.session_id ?? ""}
              disabled={disabled || !machineId}
              onChange={(e) => {
                const sid = e.target.value;
                const pickedSess = agentSessions.find((s) => s.session_id === sid);
                setTarget({
                  session_id: sid,
                  session_title: pickedSess?.title?.trim() || undefined,
                  session_agent: pickedSess?.agent || undefined,
                  session_state: pickedSess?.state || pickedSess?.status || undefined,
                });
              }}
            >
              <option value="">
                {loadingSessions
                  ? t("assistant-taskeditor.agent_session_loading")
                  : agentSessions.length === 0 && machineId
                    ? t("assistant-taskeditor.agent_session_empty")
                    : t("assistant-taskeditor.agent_session_pick")}
              </option>
              {target.session_id && !agentSessions.some((s) => s.session_id === target.session_id) && (
                <option value={target.session_id}>
                  {[target.session_title || sessionIdPrefix(target.session_id), target.session_agent, t("assistant-taskeditor.execution_unavailable")].filter(Boolean).join(" · ")}
                </option>
              )}
              {agentSessions.map((s) => (
                <option key={s.session_id} value={s.session_id}>
                  {sessionOptionLabel(s)}
                </option>
              ))}
            </select>
          </Field>

          {bound && (
            <div className="overflow-hidden rounded-card bg-surface shadow-card">
              <button
                type="button"
                disabled={disabled}
                onClick={() => onOpenAgent(bound.mid, bound.sid)}
                className="flex w-full items-center gap-2.5 whitespace-nowrap px-3.5 py-2.5 text-left text-[13px] text-accent-ink focus-ring-inset transition-colors enabled:hover:bg-hover disabled:opacity-50"
              >
                <Icon name="agent" size={14} />
                <span className="min-w-0 flex-1 truncate">{t("assistant-taskeditor.agent_open_bound")}</span>
                <Icon name="chevronRight" size={12} className="text-ink-3" />
              </button>
            </div>
          )}
        </>
      ) : (
        <>
          <Field label={t("assistant-taskeditor.agent_cwd")}>
            <input
              className={inputClass}
              value={target.cwd ?? ""}
              disabled={disabled}
              placeholder={t("assistant-taskeditor.agent_cwd_placeholder")}
              spellCheck={false}
              autoComplete="off"
              onChange={(e) => setTarget({ cwd: e.target.value })}
            />
          </Field>

          <Field label={t("assistant-taskeditor.agent_launcher")}>
            <select
              className={inputClass}
              value={target.launcher ?? ""}
              disabled={disabled || !machineId}
              onChange={(e) => setTarget({ launcher: e.target.value, model: "", effort: "" })}
            >
              <option value="">
                {t("assistant-taskeditor.agent_launcher_default", { name: launcherTitle(defaultLauncher, knownLaunchers) || "…" })}
              </option>
              {target.launcher && !knownLaunchers.some((l) => l.name === target.launcher) && (
                <option value={target.launcher}>{target.launcher}</option>
              )}
              {knownLaunchers.map((l) => (
                <option key={l.name} value={l.name}>
                  {launcherTitle(l.name, knownLaunchers)}{l.agent ? ` · ${l.agent}` : ""}
                </option>
              ))}
            </select>
          </Field>

          {machineId && effectiveLauncher && (
            <div>
              <span className="mb-1 block text-label font-medium text-ink-2">{t("settings-modelconfiguration.specific_model")}</span>
              <fieldset className="min-w-0" disabled={disabled || modelsPending}>
                <ModelPicker
                  models={models}
                  model={target.model || ""}
                  followed={inherited}
                  defaultLabel={defaultLabel}
                  open={pickerOpen}
                  onToggle={() => setPickerOpen((v) => !v)}
                  query={query}
                  onQuery={setQuery}
                  search={search}
                  onPick={(model) => { if (!disabled && !modelsPending) { setTarget({ model }); setPickerOpen(false); } }}
                  onReload={() => setReload((v) => v + 1)}
                  custom
                  failedNote={t("settings-modelconfiguration.list_failed")}
                />
              </fieldset>
              {models.status === "error" && <p role="alert" className="mt-1 break-words text-label text-red">{models.error}</p>}
            </div>
          )}

          {(efforts.length > 0 || target.effort) && (
            <Field label={t("settings-modelconfiguration.effort")}>
              <select
                className={inputClass}
                value={target.effort ?? ""}
                disabled={disabled}
                onChange={(e) => setTarget({ effort: e.target.value })}
              >
                <option value="">{[defaultLabel, defaultEffort].filter(Boolean).join(" · ")}</option>
                {target.effort && !efforts.includes(target.effort) && <option value={target.effort}>{savedEffort(target.effort, list, efforts)}</option>}
                {efforts.map((effort) => <option key={effort} value={effort}>{effort}</option>)}
              </select>
            </Field>
          )}

          {launcherError && (
            <div role="alert" className="flex items-center gap-2 text-label text-red">
              <span className="min-w-0 flex-1 break-words">{launcherError}</span>
              <Button tone="quiet" onClick={() => setReload((v) => v + 1)}>{t("settings-modelconfiguration.retry")}</Button>
            </div>
          )}

          {draft.repeat !== "once" && (
            <label className="flex min-h-9 cursor-pointer items-center gap-2 text-[12.5px] text-ink">
              <input
                type="checkbox"
                disabled={disabled}
                checked={Boolean(draft.fresh_each_run)}
                onChange={(e) => onChange({ fresh_each_run: e.target.checked })}
              />
              <span>{t("assistant-taskeditor.agent_fresh_each_run")}</span>
            </label>
          )}

          {!freshEachRun && saved?.run_session_id && bound && (
            <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
              <button
                type="button"
                disabled={disabled}
                onClick={() => onOpenAgent(bound.mid, bound.sid)}
                className="flex w-full items-center gap-2.5 whitespace-nowrap px-3.5 py-2.5 text-left text-[13px] text-accent-ink focus-ring-inset transition-colors enabled:hover:bg-hover disabled:opacity-50"
              >
                <Icon name="agent" size={14} />
                <span className="min-w-0 flex-1 truncate">{t("assistant-taskeditor.agent_open_bound")}</span>
                <Icon name="chevronRight" size={12} className="text-ink-3" />
              </button>
              <button
                type="button"
                disabled={disabled || busyFresh}
                onClick={onStartOver}
                className="flex w-full items-center gap-2.5 whitespace-nowrap px-3.5 py-2.5 text-left text-[13px] text-accent-ink focus-ring-inset transition-colors enabled:hover:bg-hover disabled:opacity-50"
              >
                <Icon name="plus" size={14} />
                <span className="min-w-0 flex-1 truncate">{t("assistant-taskeditor.agent_fresh_next_btn")}</span>
                {busyFresh ? <Spinner /> : null}
              </button>
            </div>
          )}
        </>
      )}

      <div>
        <Field label={t("assistant-taskeditor.agent_if_busy")}>
          <Segmented<AgentBusyPolicy>
            label={t("assistant-taskeditor.agent_if_busy")}
            value={busyPolicy}
            onChange={(if_busy) => setTarget({ if_busy })}
            options={[
              { v: "skip", label: t("assistant-taskeditor.agent_if_busy_skip") },
              { v: "queue", label: t("assistant-taskeditor.agent_if_busy_queue") },
            ]}
          />
        </Field>
        <p className={HINT}>
          {busyPolicy === "queue"
            ? t("assistant-taskeditor.agent_if_busy_queue_hint")
            : t("assistant-taskeditor.agent_if_busy_skip_hint")}
        </p>
      </div>
    </div>
  );
}
