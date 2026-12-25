// The session overview's scrollable contents, loaded when the user turns it on.
import "./SessionOverview.css";
import { useEffect, useId, useMemo, useState } from "react";
import { t } from "../../i18n";
import { agentId, agentName } from "../../lib/agent-kind";
import { api, credentialOwner, sessionPath } from "../../lib/api";
import { useCLISlashCommands, type SlashTarget } from "../../lib/cli-slash-commands";
import { isCompaction } from "../../lib/compaction";
import { below, joinPath } from "../../lib/files";
import { baseName, sessionCanRename, sessionTitle, shortPath, stateOf } from "../../lib/format";
import { modelName } from "../../lib/launcher-models";
import { sessionLauncher } from "../../lib/model-switch";
import { openPanel } from "../../lib/panel";
import { usePathLinks } from "../../lib/path-presence";
import { launcherTitle } from "../../lib/provider-names";
import { effortTitle, stopBackgroundTask } from "../../lib/session-actions";
import { currentModelRow, machineLauncherList, modelLabel, modelList, sessionModelHost, useModelLists } from "../../lib/session-models";
import { overviewBackgroundTasks } from "../../lib/session-overview-data";
import { getSession, useStore } from "../../lib/store";
import { followChildSession, followSubagentLink } from "../../lib/subagent-link";
import { subagentTitle } from "../../lib/tasks";
import { turnChanges } from "../../lib/turn-changes";
import { exchangeSteps, segments } from "../../lib/turn-segments";
import type { BackgroundTaskSnapshot, Item, Session, Subagent } from "../../lib/types";
import { Button, Collapse, cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { ProviderMark } from "../../ui/model-panel/ProviderMark";
import { HomeButton, usePhonePage } from "../../ui/PageHead";
import { PanelHeader } from "../../ui/PanelHeader";
import { StatusMark } from "../../ui/StatusMark";
import { BackgroundList, backgroundSections } from "./BackgroundPanel";
import { OverviewBackground, OverviewContext, overviewButton, overviewHeading, overviewRow } from "./SessionOverviewCards";
import { RenameDialog, SessionInfoDialog } from "./SessionDialogs";

interface OverviewProps {
  session: Session;
  machineName: string;
  id: string;
  children: readonly Session[];
  hidden?: boolean;
  items?: Item[];
  hasEarlier?: boolean;
  slashTarget?: SlashTarget;
  onCompact?: () => Promise<unknown>;
  compactDisabled?: boolean;
  /** A lead's workers and an Agent's side sessions, each with a panel of its own; `needs`: one of them needs you. */
  team?: { needs: boolean; onToggle: () => void };
  sides?: { count: number; needs: boolean; onToggle: () => void };
}

export function SessionOverview({
  id, session, machineName, children, hidden, items, hasEarlier, slashTarget, onCompact, compactDisabled, team, sides,
}: OverviewProps) {
  const [infoOpen, setInfoOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  // on a phone the menu of its title has its task in the place of this (ConversationTitle.tsx)
  const renames = usePhonePage() !== null && sessionCanRename(session);
  const shellRows = useMemo(() => [...(session.background ?? []), ...(session.background_ended ?? [])],
    [session.background, session.background_ended]);
  const outputs = useMemo(() => [...new Set(shellRows.flatMap((task) => task.output_file ? [task.output_file] : []))], [shellRows]);
  const taskDetails = useMemo(() => new Set(shellRows.filter((task) => task.kind === "shell").map((task) => task.id)), [shellRows]);
  const listed = useStore((s) => (s.sessions[session.machine_id] ?? []).filter((row) =>
    row.session_id !== session.session_id && row.manager === session.manager && (
      row.parent_session_id === session.session_id || row.root_session_id === session.session_id ||
      (!row.parent_session_id && session.source_thread_id && row.parent_thread_id === session.source_thread_id)
    ),
  ));
  const agents = useMemo(() => {
    const embedded = session.subagents ?? [];
    const ids = new Set(embedded.map((a) => a.session_id));
    const rows = new Map(listed.map((child) => [child.session_id, child]));
    for (const child of children) {
      if (!child.folded_as && (child.is_subagent || child.parent_session_id || child.parent_thread_id)) rows.set(child.session_id, child);
    }
    const threads = [...rows.values()].filter((child) => !ids.has(child.session_id)).map((child): Subagent => ({
      id: child.session_id,
      session_id: child.session_id,
      parent_id: child.parent_session_id,
      description: sessionTitle(child),
      running: stateOf(child) === "working" || stateOf(child) === "needs_you" || Boolean(child.background_working),
      started_at: child.started_at ?? child.updated_at,
    }));
    return [...embedded, ...threads];
  }, [children, listed, session.subagents]);
  const running = agents.filter((a) => a.running).length;
  const otherWork = useMemo(() => ({
    ...session,
    background: session.background?.filter((task) => task.kind === "monitor"),
    background_ended: session.background_ended?.filter((task) => task.kind === "monitor"),
  }), [session]);
  const sections = backgroundSections(otherWork, Date.now());
  const hasOtherWork = sections.loop || sections.running.length || sections.completed.length || sections.tasks.length || sections.completedTasks.length;
  const mid = session.machine_id;
  const sid = session.session_id;
  const owner = credentialOwner();
  const [legacy, setLegacy] = useState<BackgroundTaskSnapshot>();
  const { cwd, manager, repo_root: repo, worktree } = session;
  const rules = useMemo(() => {
    if (!cwd) return [];
    const root = worktree || repo;
    const dirs = root && root !== cwd && below(root, cwd) ? [cwd, root] : [cwd];
    return dirs.flatMap((dir) => ["AGENTS.md", "CLAUDE.md", ".claude/CLAUDE.md"].map((name) => joinPath(dir, name)));
  }, [cwd, repo, worktree]);
  const presence = usePathLinks(hidden ? undefined : mid, cwd, rules);
  const presentRules = rules.filter((rule) => presence.stat(rule)?.kind === "file");
  const { rows: commands } = useCLISlashCommands(slashTarget, !hidden);
  const compactAvailable = commands.some((command) => command.name === "/compact" && command.execution !== "unavailable");
  const lastCompacted = items?.findLast(isCompaction)?.ts;
  const changes = useMemo(() => items && loadedChanges(items, cwd), [items, cwd]);
  const revision = session.rev;
  useEffect(() => {
    setLegacy(undefined);
    if (hidden) return;
    const request = new AbortController();
    void api<BackgroundTaskSnapshot>(sessionPath(mid, sid) + "/overview/background", { signal: request.signal }).then(
      (result) => { if (!request.signal.aborted) setLegacy(result); },
      () => {},
    );
    return () => request.abort();
  }, [hidden, mid, sid, manager, owner, revision]);
  const backgroundTasks = useMemo(() => overviewBackgroundTasks(session, legacy?.items), [session, legacy]);
  const current = () => {
    const live = getSession(mid, sid);
    return owner === credentialOwner() && live && live.manager === session.manager;
  };

  const openRule = (path: string) => {
    if (current()) openPanel({ kind: "file", mid, sid, path, cwd });
  };

  return (
    <aside id={id} data-session-overview aria-labelledby={`${id}-title`} hidden={hidden}
      className="session-overview flex min-h-0 shrink-0 flex-col bg-canvas max-sm:bg-page">
      <PanelHeader title={<h2 id={`${id}-title`}>{t("chat-chatview.session_overview")}</h2>}
        actions={<><Button tone="quiet" size="sm" onClick={() => setInfoOpen(true)}>{t("chat-sessioninfo.info_title")}</Button><HomeButton /></>} />
      <div className="overview-scroll min-h-0 flex-1 overflow-y-auto overscroll-contain scroll-p-ring">
        <RuntimeAndEnvironment session={session} machineName={machineName} rules={presentRules} openRule={openRule} />
        <OverviewContext session={session} lastCompacted={lastCompacted} onCompact={compactAvailable ? onCompact : undefined}
          compactDisabled={compactDisabled} rules={presentRules} openRule={openRule} />
        {changes && <OverviewChanges changes={changes} partial={Boolean(hasEarlier || changes.partial)}
          onOpen={() => { if (current()) openPanel({ kind: "changes", mid, sid, scope: "session" }); }} />}
        <OverviewBackground tasks={backgroundTasks} detailIDs={taskDetails}
          onOpen={(task) => { if (current()) openPanel({ kind: "background", mid, sid, task, from: "overview" }); }}
          onStop={async (task) => { if (current()) await stopBackgroundTask(mid, sid, task); }}>
          {hasOtherWork ? (
            <BackgroundList session={otherWork} mid={mid} sid={sid} inOverview
              onOpenRun={(task) => { if (current()) openPanel({ kind: "background", mid, sid, run: task, from: "overview" }); }}
              onOpenTask={(task) => { if (current()) openPanel({ kind: "background", mid, sid, task: task.id, from: "overview" }); }}
            />
          ) : null}
        </OverviewBackground>
        {agents.length > 0 && <Subagents agents={agents} running={running} open={(agent) => {
          if (!current()) return;
          if (session.subagents?.some((entry) => entry.session_id === agent.session_id)) {
            followSubagentLink(mid, `${sid}@${agent.id}`);
          } else {
            followChildSession(mid, agent.session_id, sid);
          }
        }} />}
        {(team || sides || renames) && (
          <section className="overview-section" data-overview-more>
            {team && <Entry icon="users" name={t("chat-chatview.team")} needs={team.needs} onOpen={team.onToggle} />}
            {sides && <Entry icon="sideSessions" name={t("chat-chatview.side_sessions_count", { count: sides.count })} needs={sides.needs} onOpen={sides.onToggle} />}
            {renames && <Entry icon="pencil" name={t("chat-chatview.rename")} onOpen={() => setRenaming(true)} />}
          </section>
        )}
        {outputs.length > 0 && <Outputs paths={outputs}
          onOpen={(path) => { if (current()) openPanel({ kind: "file", mid, path, cwd: session.cwd }); }} />}
      </div>
      <RenameDialog session={session} open={renaming} onClose={() => setRenaming(false)} />
      <SessionInfoDialog session={session} title={sessionTitle(session)} machineName={machineName} open={infoOpen} onClose={() => setInfoOpen(false)} />
    </aside>
  );
}

function RuntimeAndEnvironment({ session, machineName, rules, openRule }: Pick<OverviewProps, "session" | "machineName"> & {
  rules: readonly string[];
  openRule: (path: string) => void;
}) {
  const [open, setOpen] = useState(true);
  const id = useId();
  useModelLists();
  const launchers = machineLauncherList(session.machine_id);
  const engine = agentId(session.agent);
  const own = sessionLauncher(session);
  const ownList = modelList(session.machine_id, own, undefined, sessionModelHost(session)).list;
  const runtimeLabel = session.launcher ? launcherTitle(session.launcher, launchers) : agentName(engine, session.agent_label);
  const matchedModel = session.model ? currentModelRow(ownList?.models ?? [], session.model) : undefined;
  const rawModelText = matchedModel ? modelName(matchedModel) : session.model ? modelLabel(session.model) : "";
  const effortText = session.effort ? effortTitle(session.effort) : "";
  const modelText = effortText ? rawModelText.replace(/\s*\((?:low|medium|high|xhigh|max)\)\s*$/i, "").trim() || rawModelText : rawModelText;
  const worktree = session.worktree && session.worktree !== session.repo_root ? session.worktree : undefined;
  const cwd = shortPath(session.cwd);
  const rows = [
    { label: t("chat-sessioninfo.machine"), icon: "monitor", value: machineName },
    { label: t("chat-sessiondialogs.folder"), icon: "folder", value: baseName(session.cwd), path: cwd, full: session.cwd },
    { label: t("chat-sessionoverview.worktree"), icon: "folder", value: baseName(worktree), full: worktree },
    { label: t("chat-sessioninfo.branch"), icon: "git", value: session.branch },
  ] as const;

  return (
    <section className="overview-section overview-environment" data-overview-environment>
      <h3>
        <button type="button" className={cx(overviewRow, overviewButton, overviewHeading, "w-full")}
          aria-controls={id} aria-expanded={open} onClick={() => setOpen(!open)}>
          {t("chat-sessionoverview.environment")}
          <Chevron open={open} size={13} className="text-ink-3" />
        </button>
      </h3>
      <Collapse open={open} unclipped>
        <div id={id} className="pt-1">
          <dl>
            {rows.map(({ label, icon, value, ...extra }) => value ? (
              <div key={label} className={overviewRow}>
                <dt className="shrink-0 text-ink-3">
                  <Icon name={icon} size={15} />
                  <span className="sr-only">{label}</span>
                </dt>
                <dd className="min-w-0 truncate text-ink" title={("full" in extra && extra.full) || value}>
                  {value}{"path" in extra && extra.path && extra.path !== value && <span className="text-ink-3"> · {extra.path}</span>}
                </dd>
              </div>
            ) : null)}
            {(runtimeLabel || modelText || effortText) && (
              <div data-overview-runtime className={overviewRow}>
                <dt className="shrink-0 text-ink-3" title={runtimeLabel}>
                  <ProviderMark engine={engine} label={session.agent_label} size={15} />
                  <span className="sr-only">{runtimeLabel}</span>
                </dt>
                <dd className="min-w-0 flex-1 truncate text-ink" title={session.model || runtimeLabel}>{modelText || runtimeLabel}</dd>
                {effortText && <dd data-overview-effort={session.effort} className="shrink-0 whitespace-nowrap text-label text-ink-3">{effortText}</dd>}
              </div>
            )}
          </dl>
          {rules.map((rule) => (
            <button key={rule} type="button" onClick={() => openRule(rule)} className={cx(overviewRow, overviewButton, "w-full")} title={rule}>
              <Icon name="read" size={15} className="shrink-0 text-ink-3" />
              <span className="min-w-0 flex-1 truncate">{t("chat-sessionoverview.rules")} <span className="text-ink-3">· {baseName(rule)}</span></span>
              <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
            </button>
          ))}
        </div>
      </Collapse>
    </section>
  );
}

function loadedChanges(items: Item[], cwd: string) {
  const steps = segments(items).flatMap(exchangeSteps);
  const available = steps.filter((step) => step.kind !== "fold" || Array.isArray(step.item.fold?.changes));
  const changes = turnChanges(available, cwd);
  return changes && { ...changes, partial: available.length !== steps.length };
}

function OverviewChanges({ changes, partial, onOpen }: {
  changes: NonNullable<ReturnType<typeof loadedChanges>>;
  partial: boolean;
  onOpen: () => void;
}) {
  return (
    <section className="overview-section" data-overview-changes>
      <h3 className={overviewHeading}>{t("sidepanel.changes")}</h3>
      <button type="button" onClick={onOpen} title={t("chat-sessionoverview.open_changes")}
        className={cx(overviewRow, overviewButton, "mt-1 w-full tabular-nums")}>
        <Icon name="fileDiff" size={16} className="shrink-0 text-ink-3" />
        {changes.exact && <>
          <span className="font-medium text-diff-add-fg">+{changes.add}</span>
          <span className="font-medium text-diff-del-fg">−{changes.del}</span>
        </>}
        <span className="min-w-0 flex-1 truncate text-label text-ink-3">
          {t(partial ? "chat-sessionoverview.loaded_files" : "chat-sessionoverview.changed_files", { count: changes.files.length })}
        </span>
        <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
      </button>
    </section>
  );
}

function Subagents({ agents, running, open }: { agents: Subagent[]; running: number; open: (agent: Subagent) => void }) {
  const [expanded, setExpanded] = useState(false);
  const ended = agents.length - running;
  return (
    <section className="overview-section">
      <h3>
        <button type="button" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}
          className="flex min-h-8 w-full items-center gap-2 rounded-lg px-2 py-1 text-left text-label transition-colors hover:bg-hover">
          <Icon name="agent" size={14} className="shrink-0 text-ink-3" />
          <span className="flex-1 font-medium text-ink-2">{t("chat-sessionoverview.subagents")}</span>
          {running > 0 && (
            <span className="rounded-chip bg-hover px-1.5 py-0.5 text-submeta font-medium whitespace-nowrap text-accent-ink tabular-nums">
              {t("chat-sessionoverview.running_count", { count: running })}
            </span>
          )}
          {ended > 0 && (
            <span className="text-submeta whitespace-nowrap text-ink-3 tabular-nums">
              {t("chat-sessionoverview.ended_count", { count: ended })}
            </span>
          )}
          <Chevron open={expanded} from="down" className="text-ink-3" />
        </button>
      </h3>
      {expanded && (
        <ul className="mt-1 flex flex-col gap-0.5">
          {subagentTree(agents).map(({ agent, depth }) => {
            const doing = agent.running ? agent.last_tool?.summary || agent.last_tool?.name : undefined;
            return (
              <li key={agent.id} style={{ paddingInlineStart: `calc(var(--spacing) * ${Math.min(depth, 4) * 3})` }}>
                <button type="button" onClick={() => open(agent)}
                  className="flex min-h-8 w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-label transition-colors hover:bg-hover">
                  {agent.running ? <StatusMark state="working" size="sm" /> : <Icon name="check" size={12} className="shrink-0 text-ink-3" />}
                  <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="truncate text-ink" title={subagentTitle(agent)}>{subagentTitle(agent)}</span>
                    {doing && <span className="truncate text-submeta text-ink-3">{doing}</span>}
                  </span>
                  <span className="shrink-0 text-submeta whitespace-nowrap text-ink-3">
                    {agent.running ? t("chat-subagentcard.status_running") : t("chat-sessionoverview.ended")}
                  </span>
                  <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3/70" />
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

/** What else there is of it: its team, its side sessions, its name. */
function Entry({ icon, name, needs, onOpen }: { icon: IconName; name: string; needs?: boolean; onOpen: () => void }) {
  return (
    <button type="button" onClick={onOpen} className={cx(overviewRow, overviewButton, "w-full")}>
      <Icon name={icon} size={15} className="shrink-0 text-ink-3" />
      <span className="min-w-0 flex-1 truncate">{name}</span>
      {needs && <StatusMark state="needs_you" size="sm" />}
      <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
    </button>
  );
}

function Outputs({ paths, onOpen }: { paths: readonly string[]; onOpen: (path: string) => void }) {
  return (
    <section className="overview-section">
      <h3 className="text-submeta font-medium text-ink-3">{t("chat-sessionoverview.outputs")}</h3>
      <ul className="mt-1.5 -mx-2 flex flex-col gap-0.5">
        {paths.map((path) => (
          <li key={path}>
            <button type="button" onClick={() => onOpen(path)} title={path}
              className="flex min-h-8 w-full min-w-0 items-center gap-2 rounded-lg px-2 text-left text-label transition-colors hover:bg-hover">
              <Icon name="read" size={13} className="shrink-0 text-ink-3" />
              <span className="min-w-0 flex-1 truncate font-mono text-submeta text-ink">{baseName(path) || shortPath(path)}</span>
              <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3/70" />
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}

interface SubagentRow {
  agent: Subagent;
  depth: number;
}

function subagentTree(all: Subagent[] | undefined): SubagentRow[] {
  const list = all ?? [];
  const listed = new Set(list.map((a) => a.id));
  const newest = (a: Subagent) => Date.parse(a.started_at ?? "") || 0;
  const order = (a: Subagent, b: Subagent) => Number(Boolean(b.running)) - Number(Boolean(a.running)) || newest(b) - newest(a);
  const kids = new Map<string, Subagent[]>();
  for (const a of [...list].sort(order)) {
    const p = a.parent_id && a.parent_id !== a.id && listed.has(a.parent_id) ? a.parent_id : "";
    kids.set(p, [...(kids.get(p) ?? []), a]);
  }
  const out: SubagentRow[] = [];
  const placed = new Set<string>();
  const place = (a: Subagent, depth: number) => {
    if (placed.has(a.id)) return;
    placed.add(a.id);
    out.push({ agent: a, depth });
    for (const k of kids.get(a.id) ?? []) place(k, depth + 1);
  };
  for (const a of kids.get("") ?? []) place(a, 0);
  // launchers naming each other (only a runtime could write that) are reached from nowhere: list them at the top
  for (const a of [...list].sort(order)) place(a, 0);
  return out;
}
