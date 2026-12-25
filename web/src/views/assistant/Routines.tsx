// Scheduled tasks (the iOS app's AssistantRoutinesView): everything Persona does on its own on
// one page — what repeats (every day at a time, every N minutes) and the one-offs it scheduled from a conversation, each
// with its rule in words, next and last run, what it runs with and an on/off switch; what comes next and the history
// of runs beside them. A row opens the editor; "New" starts from a template or blank.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { useAgentTitle } from "../../lib/agent-title";
import { api, ApiError, credentialOwner, enc, errorText, getToken, subscribeCredentialOwner } from "../../lib/api";
import { chosenManager, onManagerChoice, shownManager, stampedHeaders, useChosenManager } from "../../lib/manager-choice";
import { namedLauncher, providerIdNote, useProviderNames } from "../../lib/provider-names";
import { machineLaunchers, type MachineLaunchers } from "../../lib/launcher-models";
import { href, navigate, onLinkClick } from "../../lib/router";
import { isAutoConversation } from "../../lib/conversation-origins";
import {
  agentTargetLabel, runRoute, taskBoundAgent, taskConversations, parseTime,
  fromTemplate, hm, blankTask, dayLabel, lastRunText, nextText, ruleText, runDays, runsWith, splitTasks, taskMark, taskTitle, TEMPLATES,
  momentLabel, skipNextTarget, untilLabel, untilText, upcoming, type Run, type RunOutcome, type RunPlace, type SkipNextTarget, type Task, type TaskChat,
} from "../../lib/routines";
import { isResumed } from "../../lib/reconnect";
import { switchSchedule } from "../../lib/schedule-switch";
import { reloadScheduleTasks, updateScheduleTasks, useScheduleTasks } from "../../lib/schedule-tasks";
import { appSocketReady, onHubEvent, useStore } from "../../lib/store";
import { Button, cx, IconButton, Loading, Menu, toast, useMenu, useNow, type MenuItem } from "../../ui/atoms";
import { PageHead } from "../../ui/PageHead";
import { contextMenuProps } from "../../ui/context-menu";
import { NO_HOVER, useMedia } from "../../ui/media-query";
import type { MenuAt } from "../../ui/menu-model";
import { Icon, type IconName } from "../../ui/icons";
import { Empty, IconTile, SectionTitle, Switch } from "./parts";
import { RunLine, TaskEditor } from "./TaskEditor";
import { t } from "../../i18n";

const RUNS_SHOWN = 30;

let routinesScope = 0;
const currentRoutinesScope = () => routinesScope;
function subscribeRoutinesScope(listener: () => void) {
  const changed = () => { routinesScope++; listener(); };
  const stop = [onManagerChoice(changed), subscribeCredentialOwner(changed)];
  return () => { stop.forEach((off) => off()); };
}

export function Routines() {
  const scope = useSyncExternalStore(subscribeRoutinesScope, currentRoutinesScope, currentRoutinesScope);
  return <RoutinesPage key={scope} scope={scope} />;
}

function RoutinesPage({ scope }: { scope: number }) {
  const [origin] = useState(() => ({ manager: shownManager(), chosen: chosenManager(), token: getToken(), owner: credentialOwner() }));
  const alive = useRef(false);
  useLayoutEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);
  const current = useCallback(() => alive.current && scope === currentRoutinesScope() && shownManager() === origin.manager &&
    credentialOwner() === origin.owner, [origin, scope]);
  const readOptions = useMemo(() => ({
    token: origin.token, tokenOwner: origin.owner, headers: stampedHeaders(origin.chosen ?? undefined), isAuthContextCurrent: current,
  }), [current, origin]);
  const assistant = useStore((s) => s.assistant);
  const timezone = (assistant as { timezone?: string } | null)?.timezone;
  const { tasks, error, active } = useScheduleTasks();
  const [launcherNames, setLauncherNames] = useState<Record<string, MachineLaunchers["launchers"]>>({});
  const [runs, setRuns] = useState<Run[] | null>(null);
  const [runsError, setRunsError] = useState("");
  const [editing, setEditing] = useState<Task | null>(null);
  const [allRuns, setAllRuns] = useState(false);
  const [rowMenu, setRowMenu] = useState<{ task: Task; at: MenuAt } | null>(null);
  const menu = useMenu();
  const changingSkip = useRef(false);
  const [skipBusy, setSkipBusy] = useState(false);
  const [skipError, setSkipError] = useState("");
  // A touch screen sends no right click (iOS Safari has no contextmenu on long press): the footer names it only where it exists.
  const noHover = useMedia(NO_HOVER);
  const nowMs = useNow(30_000);
  const now = useMemo(() => new Date(nowMs), [nowMs]);
  const seq = useRef(0);

  useEffect(() => {
    const controller = new AbortController();
    const machines = [...new Set((tasks ?? []).map((task) => task.execution?.machine_id).filter((id): id is string => !!id))];
    setLauncherNames({});
    // Each computer's catalog is authoritative as soon as it answers.
    for (const id of machines) {
      void machineLaunchers(id, { purpose: "task", manager: origin.chosen ?? undefined, signal: controller.signal }).then(
        ({ launchers }) => {
          if (!controller.signal.aborted) setLauncherNames((known) => ({ ...known, [id]: launchers }));
        },
        () => {}, // The row keeps the provider names while this catalog is unavailable.
      );
    }
    return () => controller.abort();
  }, [tasks, origin]);

  const loadRuns = useCallback(async () => {
    if (!current()) return;
    const mine = ++seq.current;
    try {
      const reply = await api<{ runs: Run[] }>("/assistant/runs", readOptions);
      if (mine !== seq.current || !current()) return;
      setRuns(reply.runs ?? []);
      setRunsError("");
    } catch (e) {
      if (mine === seq.current && current()) setRunsError(errorText(e));
    }
  }, [current, readOptions]);

  const load = () => {
    void reloadScheduleTasks();
    void loadRuns();
  };

  useEffect(() => {
    if (!appSocketReady()) void reloadScheduleTasks();
    void loadRuns();
    // History is only loaded on this page. The shared list follows the same pushes independently.
    let timer: number | undefined;
    const changed = () => {
      clearTimeout(timer);
      timer = window.setTimeout(() => void loadRuns(), 300);
    };
    const off = onHubEvent("assistant_schedule", changed);
    // a reconnect the hub could not resume: the assistant_schedule pushes missed meanwhile are not replayed (#4954)
    const offHello = onHubEvent("hello", (msg) => !isResumed(msg) && changed());
    return () => {
      off();
      offHello();
      clearTimeout(timer);
    };
  }, [loadRuns]);

  const toggle = async (task: Task, on: boolean) => {
    if (!await switchSchedule(task, on)) void loadRuns();
  };

  const saved = (task: Task) => {
    updateScheduleTasks((list) => (list ? (list.some((x) => x.id === task.id) ? list.map((x) => (x.id === task.id ? task : x)) : [...list, task]) : [task]));
    void load();
  };
  const deleted = (task: Task) => {
    updateScheduleTasks((list) => list?.filter((x) => x.id !== task.id) ?? list);
    void load();
  };

  // A row's right click (iOS / Mac contextMenu): "Run now" opens the run's conversation, as the editor's does.
  const runNow = async (task: Task) => {
    if (!current()) return;
    if (task.repeat === "once") updateScheduleTasks((list) => list?.filter((x) => x.id !== task.id) ?? list);
    try {
      const res = await api<RunPlace>(`/assistant/tasks/${enc(task.id)}/run`, { ...readOptions, method: "POST", json: {} });
      if (!current()) return;
      toast(t("assistant-taskeditor.run_started", { title: taskTitle(task) }), "ok");
      navigate(runRoute(res));
    } catch (e) {
      if (!current()) return;
      toast(e instanceof ApiError && e.status === 409 ? e.message || t("assistant-taskeditor.still_running") : errorText(e), "error");
      // the one-off did not run: bring it back, as switchSchedule does, whether or not the reload can read the list
      if (task.repeat === "once") updateScheduleTasks((list) => (list && !list.some((x) => x.id === task.id) ? [...list, task] : list));
      void load();
    }
  };
  const remove = async (task: Task) => {
    if (!current()) return;
    try {
      await api(`/assistant/tasks/${enc(task.id)}`, { ...readOptions, method: "DELETE" });
      if (!current()) return;
      toast(t("assistant-taskeditor.deleted", { title: taskTitle(task) }), "ok");
      deleted(task);
    } catch (e) {
      if (current()) toast(errorText(e), "error");
    }
  };
  const changeSkip = async (task: Task, selected: SkipNextTarget) => {
    if (changingSkip.current || !current()) return;
    const latest = tasks?.find((row) => row.id === task.id);
    const currentTarget = latest && skipNextTarget(latest);
    if (!currentTarget || currentTarget.at !== selected.at || currentTarget.cancel !== selected.cancel || currentTarget.token !== selected.token) {
      setSkipError(t("assistant-routines.skip_conflict"));
      void load();
      return;
    }

    changingSkip.current = true;
    setSkipBusy(true);
    setSkipError("");
    const path = `/assistant/tasks/${enc(task.id)}/skip-next`;
    const options = { ...readOptions, headers: stampedHeaders(origin.manager) };
    try {
      const reply = selected.cancel
        ? await api<{ task: Task }>(`${path}?at=${enc(selected.at)}&token=${enc(selected.token)}`, { ...options, method: "DELETE" })
        : await api<{ task: Task }>(path, { ...options, method: "POST", json: { at: selected.at } });
      if (!current()) return;
      if (reply.task?.id === task.id) {
        updateScheduleTasks((list) => list?.includes(latest) ? list.map((row) => row === latest ? reply.task : row) : list);
      }
      void load();
    } catch (failure) {
      if (!current()) return;
      setSkipError(failure instanceof ApiError && failure.status === 409
        ? t("assistant-routines.skip_conflict")
        : t("assistant-routines.skip_failed", { error: errorText(failure) }));
      void load();
    } finally {
      changingSkip.current = false;
      if (current()) setSkipBusy(false);
    }
  };
  const rowItems = (task: Task): MenuItem[] => {
    const target = skipNextTarget(task);
    return [
      { key: "run", label: t("assistant-routines.menu_run"), icon: "play", onSelect: () => void runNow(task) },
      ...(target ? [{
        key: "skip-next",
        label: t(target.cancel ? "assistant-routines.menu_cancel_skip" : "assistant-routines.menu_skip_next"),
        detail: momentLabel(target.time, now),
        icon: target.cancel ? "undo" as const : "minus" as const,
        disabled: skipBusy,
        onSelect: () => void changeSkip(task, target),
      }] : []),
      { key: "edit", label: t("assistant-routines.menu_edit"), icon: "pencil", onSelect: () => setEditing(task) },
      { key: "delete", label: t("assistant-routines.menu_delete"), icon: "trash", danger: true, divider: true, closes: true, confirm: t("assistant-routines.menu_delete_confirm"), onSelect: () => void remove(task) },
    ];
  };
  const openRowMenu = (task: Task) => (at: MenuAt) => setRowMenu({ task, at });

  const items: MenuItem[] = [
    ...TEMPLATES.map((tpl) => ({ key: tpl.key, label: tpl.title, icon: tpl.icon, hint: tpl.repeat === "interval" ? t("assistant-routines.every_30_min") : undefined, onSelect: () => setEditing(fromTemplate(tpl)) })),
    { key: "blank", label: t("assistant-routines.blank"), icon: "pencil" as IconName, onSelect: () => setEditing(blankTask()) },
  ];

  const { repeating, oneOff } = splitTasks(tasks ?? []);
  // each task's conversations (#2824): the sidebar folds them into "Automatic", here they are under their task
  const titles = useMemo(() => new Map((assistant?.conversations ?? []).map((c) => [c.session_id, c.title])), [assistant?.conversations]);
  // the user's own (the main one, one the hub says the user opened) are never a task's, even if a run went into them
  const mine = useMemo(() => {
    const own = new Set((assistant?.conversations ?? []).filter((c) => !isAutoConversation(c) && c.origin).map((c) => c.session_id));
    if (assistant?.main) own.add(assistant.main);
    return (sid: string) => own.has(sid);
  }, [assistant?.conversations, assistant?.main]);
  const chatsOf = (task: Task) => (task.agent_target ? [] : taskConversations(task, runs ?? [], 3, mine).map((c) => ({ ...c, title: titles.get(c.sid) })));
  const next = upcoming(tasks ?? []);
  const browserTZ = Intl.DateTimeFormat().resolvedOptions().timeZone;

  return (
    <div className="flex h-full flex-col">
      <PageHead>
        <h1 className="min-w-0 flex-1 truncate text-[14px] font-semibold text-ink">
          {t("assistant-routines.title")}
          {active !== null && <span className="ml-2 text-meta font-normal text-ink-3 tabular-nums">{t("sidebar.routines_active_count", { count: active })}</span>}
        </h1>
        <IconButton icon="retry" label={t("assistant-routines.refresh")} onClick={() => void load()} />
        <span className="inline-flex" onClick={menu.open}>
          <Button tone="primary" icon="plus">{t("assistant-routines.new")}</Button>
        </span>
        {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} items={items} align="right" header={t("assistant-routines.from_template")} width={220} />}
      </PageHead>

      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex max-w-[1120px] flex-col gap-6 px-4 py-6 sm:px-8 lg:flex-row lg:items-start">
          <div className="min-w-0 flex-1">
            {skipError && <div className="mb-4 flex items-center gap-3 rounded-card bg-surface px-4 py-3 shadow-card">
              <p role="alert" className="min-w-0 flex-1 break-words text-meta text-red">{skipError}</p>
              <Button tone="quiet" onClick={() => setSkipError("")}>{t("ui-atoms.close")}</Button>
            </div>}
            {tasks === null && !error && (
              <div className="flex justify-center py-16">
                <Loading />
              </div>
            )}
            {error && tasks === null && (
              <Empty icon="info" title={t("assistant-routines.load_failed")}>
                {error}
              </Empty>
            )}
            {tasks !== null && tasks.length === 0 && (
              <Empty icon="clock" title={t("assistant-routines.empty_title")}>
                {t("assistant-routines.empty_body")}
              </Empty>
            )}
            {repeating.length > 0 && (
              <section className="mb-6">
                <SectionTitle>{t("assistant-routines.section_scheduled")}</SectionTitle>
                <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
                  {repeating.map((task) => (
                    <TaskRow key={task.id} task={task} launchers={launcherNames[task.execution?.machine_id ?? ""]} now={now} noHover={noHover} chats={chatsOf(task)} onOpen={() => setEditing(task)} onMenu={openRowMenu(task)} onToggle={(on) => void toggle(task, on)} />
                  ))}
                </div>
                <p className="mt-1.5 px-1 text-[11.5px] leading-relaxed text-ink-3">
                  {timezone && browserTZ && timezone !== browserTZ
                    ? t("assistant-routines.scheduled_footer_browser", { zone: timezone, browser: browserTZ })
                    : timezone
                      ? t("assistant-routines.scheduled_footer_zone", { zone: timezone })
                      : t("assistant-routines.scheduled_footer_local")}
                </p>
              </section>
            )}
            {oneOff.length > 0 && (
              <section className="mb-6">
                <SectionTitle>{t("assistant-routines.section_follow_ups")}</SectionTitle>
                <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
                  {oneOff.map((task) => (
                    <TaskRow key={task.id} task={task} launchers={launcherNames[task.execution?.machine_id ?? ""]} now={now} noHover={noHover} chats={chatsOf(task)} onOpen={() => setEditing(task)} onMenu={openRowMenu(task)} onToggle={(on) => void toggle(task, on)} />
                  ))}
                </div>
                <p className="mt-1.5 px-1 text-[11.5px] leading-relaxed text-ink-3">{noHover ? t("assistant-routines.follow_ups_footer") : t("assistant-routines.follow_ups_footer_pointer")}</p>
              </section>
            )}
          </div>

          <aside className="w-full shrink-0 lg:sticky lg:top-6 lg:w-[340px]">
            {next.length > 0 && (
              <section className="mb-6">
                <SectionTitle>{t("assistant-routines.section_upcoming")}</SectionTitle>
                <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
                  {next.map((u) => (
                    <div key={u.id} className="flex items-center gap-3 px-3.5 py-2.5">
                      <div className="w-[52px] shrink-0">
                        <div className="text-[15px] leading-tight font-semibold text-ink tabular-nums">{hm(u.at)}</div>
                        <div className="text-[11px] text-ink-3">{dayLabel(u.at, now)}</div>
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                          <Icon name={u.repeating ? "loop" : "bell"} size={12} className="shrink-0 text-ink-3" />
                          <span className="truncate text-[13px] font-medium text-ink">{u.title}</span>
                        </div>
                        <div className="truncate text-[11.5px] text-ink-3">{u.detail} · {untilLabel(u.at, now)}</div>
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            )}
            <section>
              <SectionTitle right={runs && runs.length > 0 ? <span className="text-[11px] text-ink-3 tabular-nums">{t("assistant-routines.run_count", { count: runs.length })}</span> : undefined}>{t("assistant-routines.section_runs")}</SectionTitle>
              {runsError ? (
                <div className="flex items-center gap-3 rounded-card bg-surface px-4 py-3 shadow-card">
                  <p role="alert" className="min-w-0 flex-1 text-[12.5px] break-words text-red">{t("assistant-routines.runs_load_failed", { error: runsError })}</p>
                  <Button tone="secondary" icon="retry" onClick={() => void load()}>{t("settings-channels.retry")}</Button>
                </div>
              ) : runs === null ? (
                <div className="rounded-card bg-surface px-4 py-6 shadow-card">
                  <Loading />
                </div>
              ) : runs.length === 0 ? (
                <div className="rounded-card bg-surface px-4 py-6 text-center text-[12.5px] leading-relaxed text-ink-3 shadow-card">
                  {t("assistant-routines.runs_empty")}
                </div>
              ) : (
                <div className="flex flex-col gap-3">
                  {runDays(allRuns ? runs : runs.slice(0, RUNS_SHOWN), now).map((d) => (
                    <div key={d.day}>
                      <div className="mb-1 px-1 text-[11px] font-medium text-ink-3">{d.day}</div>
                      <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">
                        {d.runs.map((r) => (
                          <RunLine
                            key={r.id}
                            run={r}
                            now={now}
                            showTitle
                            onOpen={r.session_id ? () => navigate(runRoute(r)) : undefined}
                          />
                        ))}
                      </div>
                    </div>
                  ))}
                  {!allRuns && runs.length > RUNS_SHOWN && (
                    <Button tone="quiet" onClick={() => setAllRuns(true)}>{t("assistant-routines.show_all_runs", { count: runs.length })}</Button>
                  )}
                </div>
              )}
            </section>
          </aside>
        </div>
      </div>

      {rowMenu && <Menu anchor={rowMenu.at.anchor ?? null} point={rowMenu.at.point} onClose={() => setRowMenu(null)} items={rowItems(rowMenu.task)} />}

      {editing && (
        <TaskEditor
          key={editing.id || "new"}
          task={editing}
          onClose={() => setEditing(null)}
          onSaved={saved}
          onDeleted={deleted}
        />
      )}
    </div>
  );
}

// Work under way is a blue mark beside neutral words (DESIGN_SYSTEM.md 2.1); orange stays for what a press opens.
const OUTCOME_LOOK: Record<RunOutcome, { icon: IconName; tone: string; mark?: string }> = {
  running: { icon: "loop", tone: "text-ink-2", mark: "text-status-working" },
  ok: { icon: "check", tone: "text-ink-3" },
  skipped: { icon: "minus", tone: "text-ink-3" },
  failed: { icon: "x", tone: "text-red" },
};

/** One task: its mark, title, rule in words, next and last run, what it runs with when not the default, a switch. */
function TaskRow({ task, launchers, now, noHover, chats, onOpen, onMenu, onToggle }: { task: Task; launchers?: MachineLaunchers["launchers"]; now: Date; noHover: boolean; chats: (TaskChat & { title?: string })[]; onOpen: () => void; onMenu: (at: MenuAt) => void; onToggle: (on: boolean) => void }) {
  const providers = useProviderNames(useChosenManager() ?? "");
  const machines = useStore((s) => s.machines);
  const storeSessions = useStore((s) => s.sessions);
  const sessionSummaries = useStore((s) => s.sessionSummaries);
  const names = launchers ?? providers;
  const with_ = runsWith(task, names);
  const launcher = task.execution?.launcher || task.launcher;
  const launcherId = launcher ? providerIdNote(namedLauncher(launcher, names)) : "";
  const last = lastRunText(task, now);
  const next = nextText(task, now);
  const until = untilText(task, now);
  const menu = contextMenuProps(onMenu);
  const boundAgent = taskBoundAgent(task);
  const targetSessions = useMemo(() => {
    const mid = boundAgent?.mid || task.agent_target?.machine_id;
    if (!mid) return undefined;
    const list = storeSessions[mid];
    return list?.length ? list : sessionSummaries;
  }, [boundAgent?.mid, task.agent_target?.machine_id, storeSessions, sessionSummaries]);
  const agentLabel = task.agent_target ? agentTargetLabel(task, machines, targetSessions) : "";
  const boundTitle = useAgentTitle(boundAgent?.mid, boundAgent?.sid ?? "");
  const boundAgentName = boundAgent ? boundTitle || task.agent_target?.session_title?.trim() || boundAgent.sid.slice(0, 8) : "";
  const hasFooterChips = chats.length > 0 || !!boundAgent;
  return (
    <div>
    <div className={cx("flex items-start gap-3 px-4 transition-colors hover:bg-hover focus-within:bg-hover", hasFooterChips ? "pt-3 pb-1.5" : "py-3")}>
    <div
      role="button"
      tabIndex={0}
      onClick={onOpen}
      onContextMenu={menu.onContextMenu}
      onKeyDown={(e) => {
        menu.onKeyDown(e);
        if (e.defaultPrevented) return;
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onOpen();
        }
      }}
      aria-label={t("assistant-routines.row_label", { title: taskTitle(task), rule: ruleText(task), next })}
      className="flex min-w-0 flex-1 cursor-pointer items-start gap-3 focus-ring focus-ring-inset focus-visible:rounded-control"
    >
      <span className={cx("mt-0.5", !task.enabled && "opacity-60")}>
        <IconTile icon={taskMark(task)} tone={with_?.danger ? "red" : task.enabled ? "neutral" : "muted"} />
      </span>
      <div className={cx("min-w-0 flex-1", !task.enabled && "opacity-75")}>
        <div className="flex min-w-0 items-baseline gap-2">
          <span className="truncate text-[13.5px] font-medium text-ink">{taskTitle(task)}</span>
          {task.created_by === "assistant" && task.repeat !== "once" && <span className="shrink-0 text-label whitespace-nowrap text-ink-3">{t("assistant-routines.created_by_persona")}</span>}
        </div>
        {/* a phone's row is narrow: the rule in words wraps there rather than losing its days */}
        <div className="mt-0.5 truncate text-[12px] text-ink-2 max-sm:line-clamp-3 max-sm:break-keep max-sm:whitespace-normal">
          {ruleText(task)}
          {/* "Push when done" on the rule's line, not as a pill: two pills squeezed the title away on a phone */}
          {task.agent_target && task.push === "asked" && ` · ${t("assistant-routines.push_asked")}`}
          {/* and the Inbox setting beside it, so the list shows which tasks land in the Inbox */}
          {!task.agent_target && task.inbox === "every" && ` · ${t("assistant-routines.inbox_every")}`}
        </div>
        {agentLabel && (
          <div className="mt-0.5 flex items-center gap-1 truncate text-[11.5px] text-ink-3">
            <Icon name="agent" size={11} className="shrink-0" />
            <span className="truncate" title={agentLabel}>{agentLabel}</span>
          </div>
        )}
        {until ? <div className="mt-0.5 truncate text-[11.5px] text-ink-3 tabular-nums">{until}</div> : null}
        {next && <div className="mt-0.5 truncate text-[11.5px] text-ink-3 tabular-nums">{next}</div>}
        {with_ && (
          <div className={cx("mt-0.5 flex items-center gap-1 truncate text-[11.5px]", with_.danger ? "font-medium text-red" : "text-ink-3")}>
            <Icon name={with_.danger ? "info" : "gear"} size={11} className="shrink-0" />
            <span className="truncate" title={task.execution ? [with_.text, launcherId].filter(Boolean).join("\n") : launcherId || undefined}>{with_.text}</span>
          </div>
        )}
        {last && (
          <div data-last-run={last.outcome} className={cx("mt-0.5 flex items-center gap-1 text-[11.5px]", OUTCOME_LOOK[last.outcome].tone)}>
            <Icon name={OUTCOME_LOOK[last.outcome].icon} size={11} className={cx("shrink-0", OUTCOME_LOOK[last.outcome].mark)} />
            <span className="truncate tabular-nums">{last.reason ? t("assistant-routines.last_failed", { text: last.text, error: last.reason }) : last.text}</span>
          </div>
        )}
      </div>
    </div>
      <span className="mt-1.5">
        <Switch checked={task.enabled} label={task.enabled ? t("assistant-routines.turn_off", { title: taskTitle(task) }) : t("assistant-routines.turn_on", { title: taskTitle(task) })} onChange={onToggle} />
      </span>
      {/* a touch screen sends no right click, so every row there has its menu on a button; elsewhere only a row that can
          skip its next run shows one */}
      {(noHover || skipNextTarget(task)) && <IconButton icon="more" label={t("assistant-routines.menu_actions", { title: taskTitle(task) })} className="mt-0.75"
        onClick={(event) => onMenu({ anchor: event.currentTarget })} />}
    </div>
      {boundAgent && (
        <div className="flex min-w-0 flex-wrap gap-1.5 pb-3 pl-[60px] pr-4">
          <a
            href={href({ name: "session", mid: boundAgent.mid, sid: boundAgent.sid })}
            onClick={(e) => onLinkClick(e, { name: "session", mid: boundAgent.mid, sid: boundAgent.sid })}
            title={agentLabel}
            className="touch-hit inline-flex h-6 max-w-full items-center gap-1 whitespace-nowrap rounded-full bg-inset px-2 text-[11.5px] text-ink-2 shadow-hairline transition-colors hover:bg-hover hover:text-ink"
          >
            <Icon name="agent" size={11} className="shrink-0" />
            <span className="truncate">{t("assistant-routines.open_bound_agent", { name: boundAgentName })}</span>
          </a>
        </div>
      )}
      {chats.length > 0 && (
        // its conversations (#2824), under the row (not inside its button): a tap opens one
        <div aria-label={t("assistant-routines.chats_label", { title: taskTitle(task) })} role="group" className="flex min-w-0 flex-wrap gap-1.5 pb-3 pl-[60px] pr-4">
          {chats.map((c, i) => {
            const at = parseTime(c.at);
            const to = runRoute({ machine_id: c.mid, session_id: c.sid });
            const label = at ? t("assistant-routines.chat_at", { when: dayLabel(at, now), time: hm(at) }) : t("assistant-routines.chat_n", { n: i + 1 });
            return (
              <a
                key={c.sid}
                href={href(to)}
                onClick={(e) => onLinkClick(e, to)}
                title={c.title || label}
                className="touch-hit inline-flex h-6 max-w-full items-center gap-1 whitespace-nowrap rounded-full bg-inset px-2 text-[11.5px] text-ink-2 shadow-hairline transition-colors hover:bg-hover hover:text-ink"
              >
                <Icon name="chat" size={11} className="shrink-0" />
                <span className="truncate tabular-nums">{label}</span>
              </a>
            );
          })}
        </div>
      )}
    </div>
  );
}
