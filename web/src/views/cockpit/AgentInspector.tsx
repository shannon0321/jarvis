// Session info in the right column or phone page for the selected conversation.
// 1. Context usage (Manager limit_tokens, /compact, default-collapsed breakdown)
// 2. Foreground running commands / wait / interactive terminal (sanitized commandName, jumpToCall)
// 3. Background commands & tasks (3-tier running / waiting / ended inside one flat Glide, 700ms DrawnTick, 2s log tail)
// 4. CLI internal subagents (Model A + Model B with model & activity parity, 3-tier inside one flat Glide)
// 5. On-demand changes, team/sides, independent output files, and quiet copyable path/branch footer.
// Blocks with no data hide completely (0px).
import "./AgentInspector.css";
import { useEffect, useMemo, useRef, useState } from "react";
import { formatList, formatNumber, t } from "../../i18n";
import { api, credentialOwner, errorText, sessionPath } from "../../lib/api";
import { inspectorBackgroundItems, inspectorSubagents, type InspectorBackgroundItem, type InspectorSubagentItem } from "../../lib/agent-inspector";
import { useBackgroundChat } from "../../lib/background-panel";
import { useCLISlashCommands } from "../../lib/cli-slash-commands";
import { isCompaction } from "../../lib/compaction";
import { missingPermissions, screenPath, showsScreen } from "../../lib/computer";
import { contextProgress } from "../../lib/context-progress";
import { conversationRole } from "../../lib/conversation-role";
import { below, joinPath } from "../../lib/files";
import { foregroundTools, type ForegroundCommand } from "../../lib/foreground-tools";
import { baseName, sessionCanRename, sessionTitle, shortPath, stateOf } from "../../lib/format";
import { useInspectorChat } from "../../lib/inspector-chat";
import { machineWithHub } from "../../lib/mesh";
import { leaveColumn, openPanel, turnColumn } from "../../lib/panel";
import { usePathLinks } from "../../lib/path-presence";
import { parseCallArgs, personaToolAddress, toolString } from "../../lib/persona-tool-address";
import { navigate } from "../../lib/router";
import { stopBackgroundTask } from "../../lib/session-actions";
import { stateName } from "../../lib/state-labels";
import { getSession, useStore } from "../../lib/store";
import { followChildSession, followSubagentLink } from "../../lib/subagent-link";
import { turnChanges } from "../../lib/turn-changes";
import { exchangeSteps, segments } from "../../lib/turn-segments";
import type { BackgroundTaskSnapshot, Item, Machine, Session } from "../../lib/types";
import { mediaMatches, NARROW } from "../../lib/viewport";
import { waitLine, waitOf } from "../../lib/waits";
import { tsMs, workDuration } from "../../lib/work-groups";
import { Button, Collapse, copyText, cx, IconButton, Spinner, toast, useNow } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { PageHead, usePhonePage } from "../../ui/PageHead";
import { ScrollFade } from "../../ui/ScrollFade";
import { StatusMark } from "../../ui/StatusMark";
import { RenameDialog, SessionInfoDialog } from "../chat/SessionDialogs";
import { OverviewContext, overviewButton, overviewRow } from "../chat/SessionOverviewCards";
import { turnPhaseWords } from "../chat/WorkGroup";
import type { TaskStep } from "../../lib/entry";
import { DrawnTick, Glide } from "./Glide";
import type { AgentRef } from "./rail-context";
import { RollCount } from "./RollCount";

/** Hold duration for a newly-finished row showing DrawnTick before gliding into the ended fold (motion physics §4). */
const FINISHED_HOLD_MS = 700;
const MAX_DIRECT_FOREGROUND = 3;
const normalizeLine = (text: string) => text.trim().replace(/\s+/g, " ");

function loadedChanges(items: readonly Item[], cwd: string) {
  const steps = segments([...items]).flatMap(exchangeSteps);
  const available = steps.filter((step) => step.kind !== "fold" || Array.isArray(step.item.fold?.changes));
  const changes = turnChanges(available, cwd);
  return changes && { ...changes, partial: available.length !== steps.length };
}

function formatElapsed(elapsed: number): string {
  const seconds = Math.floor(Math.max(0, elapsed) / 1000);
  if (seconds < 3600) return workDuration(seconds * 1000, { minimumSeconds: 0, alwaysShowRemainder: true });
  const pad = (value: number) => formatNumber(value, { minimumIntegerDigits: 2 });
  return t("chat-sessionoverview.background_elapsed", {
    hours: formatNumber(Math.floor(seconds / 3600)),
    minutes: pad(Math.floor(seconds / 60) % 60),
    seconds: pad(seconds % 60),
  });
}

function LiveClock({ since, fallback }: { since?: number; fallback?: number }) {
  const now = useNow(1000, since !== undefined);
  const elapsed = since !== undefined ? Math.max(0, now - since) : fallback;
  if (elapsed == null) return null;
  return (
    <span className="min-w-[4.5ch] shrink-0 text-right font-mono text-label text-ink-3 tabular-nums">
      {formatElapsed(elapsed)}
    </span>
  );
}

/** The screen a running tool works on: the computer to watch it on, and what stands in its way there. */
interface PeripheralScreen {
  mid: string;
  name: string;
  href: string;
  locked: boolean;
  missingPerms: string[];
}

// Tools that drive a desktop, a browser or a phone: told by their own name, or by their server's.
const PERIPHERAL_TOOL = /^(computer|browser|mobile)_|_mobile_|playwright|devtools/;
const PERIPHERAL_SERVER = /playwright|devtools|chrome|mobile/;

export function peripheralScreenTarget(toolName: string | undefined, targetMachineId: string | undefined, sessionMachineId: string, machines: Machine[]): PeripheralScreen | null {
  const [, server = "", tool = ""] = /^(?:mcp__(.+?)__)?(.*)$/.exec(toolName ?? "") ?? [];
  if (!PERIPHERAL_TOOL.test(tool) && !PERIPHERAL_SERVER.test(server)) return null;
  // computer_run and browser_run take a computer's id or its name.
  const key = targetMachineId || sessionMachineId;
  const named = machines.filter((m) => m.name.toLowerCase() === key.toLowerCase());
  const machine = machines.find((m) => m.id === key) ?? (named.length === 1 ? named[0] : undefined);
  if (!machine || !showsScreen(machine)) return null;
  return {
    mid: machine.id,
    name: machineWithHub(machine.id, machines),
    href: screenPath(machine.id),
    locked: machine.computer?.desktop === "locked",
    // Only computer control needs the macOS permissions: a browser or a phone runs without them.
    missingPerms: tool.startsWith("computer_") && machine.computer?.enabled ? missingPermissions(machine.computer) : [],
  };
}

/** The running tools that get "View screen": one row a computer, under its first tool, so it is said once. */
function foregroundScreens(items: readonly Item[] | undefined, tools: readonly ForegroundCommand[], mid: string, machines: Machine[]) {
  const screens = new Map<string, PeripheralScreen>();
  const rows = new Map<string, string>(); // computer → the tool its row stands under
  for (const { id } of tools) {
    const use = items?.findLast((item) => item.kind === "tool_use" && (item.tool_use_id ?? item.id) === id);
    if (!use) continue;
    // Persona's own tools, also when called through persona_call; another server's as the CLI names it.
    const { name, args } = personaToolAddress(use);
    const mcp = use.facets?.tool?.mcp;
    const input = parseCallArgs(args) ?? {};
    const target = peripheralScreenTarget(
      name || (mcp ? `mcp__${mcp.server}__${mcp.tool}` : use.tool_name),
      toolString(input.machine) || toolString(input.machine_id),
      mid,
      machines,
    );
    if (!target) continue;
    const row = rows.get(target.mid) ?? id;
    rows.set(target.mid, row);
    // A later computer control on that Mac adds its missing permissions to the row.
    if (!screens.has(row) || target.missingPerms.length > 0) screens.set(row, target);
  }
  return screens;
}

/** Holds items that just transitioned from running → ended in their EXACT original slot for 700ms
 *  so DrawnTick draws cleanly in place without shifting order or changing data-flip keys (motion physics §4). */
function useOrderedWithHold<T extends { id: string }>(
  running: readonly T[],
  ended: readonly T[],
): { topActive: T[]; settledEnded: T[]; heldIds: ReadonlySet<string> } {
  const prevRunning = useRef<Set<string>>(new Set(running.map((item) => item.id)));
  const slotOrder = useRef<string[]>(running.map((item) => item.id));
  const [held, setHeld] = useState<string[]>([]);
  const timers = useRef<Map<string, number>>(new Map());
  const runIds = running.map((item) => item.id);
  const endIds = ended.map((item) => item.id);
  const runKey = runIds.join("\0");
  const endKey = endIds.join("\0");

  // Synchronously detect items leaving `running` into `ended` on the very commit frame so they never blink out.
  const activeHeld = useMemo(() => {
    const out = new Set(held);
    const runSet = new Set(running.map((i) => i.id));
    const endSet = new Set(ended.map((i) => i.id));
    if (typeof document === "undefined" || document.visibilityState !== "hidden") {
      for (const id of prevRunning.current) {
        if (!runSet.has(id) && endSet.has(id)) out.add(id);
      }
    }
    return out;
  }, [held, running, ended]);

  useEffect(() => {
    const prev = prevRunning.current;
    const endedSet = new Set(endIds);
    const runSet = new Set(runIds);
    const newlyDone = [...prev].filter((id) => !runSet.has(id) && endedSet.has(id) && !timers.current.has(id));
    prevRunning.current = runSet;
    if (!newlyDone.length || (typeof document !== "undefined" && document.visibilityState === "hidden")) return;
    setHeld((cur) => [...new Set([...cur, ...newlyDone])]);
    for (const id of newlyDone) {
      const handle = window.setTimeout(() => {
        timers.current.delete(id);
        setHeld((cur) => cur.filter((x) => x !== id));
      }, FINISHED_HOLD_MS);
      timers.current.set(id, handle);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [runKey, endKey]);

  useEffect(() => () => {
    for (const handle of timers.current.values()) window.clearTimeout(handle);
    timers.current.clear();
  }, []);

  const topActive = useMemo(() => {
    const byId = new Map<string, T>();
    for (const item of running) byId.set(item.id, item);
    for (const item of ended) {
      if (activeHeld.has(item.id) && !byId.has(item.id)) byId.set(item.id, item);
    }
    const ordered: T[] = [];
    const placed = new Set<string>();
    for (const id of slotOrder.current) {
      const item = byId.get(id);
      if (item) {
        ordered.push(item);
        placed.add(id);
      }
    }
    for (const item of running) {
      if (!placed.has(item.id)) {
        ordered.push(item);
        placed.add(item.id);
      }
    }
    return ordered;
  }, [running, ended, activeHeld]);

  useEffect(() => {
    slotOrder.current = topActive.map((item) => item.id);
  }, [topActive]);

  const settledEnded = useMemo(() => ended.filter((item) => !activeHeld.has(item.id)), [ended, activeHeld]);
  return { topActive, settledEnded, heldIds: activeHeld };
}

export function AgentInspector({ agent, task }: { agent: AgentRef; task?: TaskStep | null }) {
  const { mid, sid } = agent;
  const session = useStore(() => getSession(mid, sid));
  const main = useStore((s) => conversationRole(s, mid, sid, session) === "main");
  const machines = useStore((s) => s.machines);
  const machineName = machineWithHub(mid, machines);
  const chat = useInspectorChat(mid, sid);
  const bgChat = useBackgroundChat(mid, sid);
  const phone = usePhonePage() !== null;
  const [infoOpen, setInfoOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [copiedPath, setCopiedPath] = useState(false);
  const [outputsOpen, setOutputsOpen] = useState(false);
  const [fgShowAll, setFgShowAll] = useState(false);
  const [bgWaitingUserOpen, setBgWaitingUserOpen] = useState<boolean | null>(null);
  const [bgEndedOpen, setBgEndedOpen] = useState(false);
  const [bgConfirmLoop, setBgConfirmLoop] = useState(false);
  const [subWaitingUserOpen, setSubWaitingUserOpen] = useState<boolean | null>(null);
  const [subEndedOpen, setSubEndedOpen] = useState(false);
  const owner = credentialOwner();
  const legacyScope = `${mid}\0${sid}\0${session?.manager ?? ""}\0${owner}`;
  const [legacy, setLegacy] = useState<{ scope: string; data: BackgroundTaskSnapshot }>();
  const currentLegacy = legacy?.scope === legacyScope ? legacy.data : undefined;

  const listed = useStore((s) => {
    if (!session) return [] as Session[];
    return (s.sessions[mid] ?? []).filter((row) =>
      row.session_id !== sid && row.manager === session.manager && (
        row.parent_session_id === sid || row.root_session_id === sid
        || (!row.parent_session_id && session.source_thread_id && row.parent_thread_id === session.source_thread_id)
      ),
    );
  });

  const cwd = session?.cwd ?? "";
  const manager = session?.manager;
  const repo = session?.repo_root;
  const worktree = session?.worktree;
  const revision = session?.rev;

  const rules = useMemo(() => {
    if (!cwd) return [];
    const root = worktree || repo;
    const dirs = root && root !== cwd && below(root, cwd) ? [cwd, root] : [cwd];
    return dirs.flatMap((dir) => ["AGENTS.md", "CLAUDE.md", ".claude/CLAUDE.md"].map((name) => joinPath(dir, name)));
  }, [cwd, repo, worktree]);
  const presence = usePathLinks(session ? mid : undefined, cwd, rules);
  const presentRules = rules.filter((rule) => presence.stat(rule)?.kind === "file");

  const { rows: commands } = useCLISlashCommands(chat?.slashTarget, Boolean(session));
  const compactAvailable = commands.some((command) => command.name === "/compact" && command.execution !== "unavailable");

  useEffect(() => {
    if (!session) return;
    const request = new AbortController();
    void api<BackgroundTaskSnapshot>(sessionPath(mid, sid) + "/overview/background", { signal: request.signal }).then(
      (result) => { if (!request.signal.aborted) setLegacy({ scope: legacyScope, data: result }); },
      () => {},
    );
    return () => request.abort();
  }, [session?.session_id, mid, sid, manager, owner, revision, legacyScope]); // eslint-disable-line react-hooks/exhaustive-deps

  const items = chat?.items;
  const lastCompacted = useMemo(() => items?.findLast(isCompaction)?.ts, [items]);
  const changes = useMemo(() => (items && cwd ? loadedChanges(items, cwd) : undefined), [items, cwd]);
  const fgTools = useMemo(() => foregroundTools(items, session), [items, session]);
  const fgScreens = useMemo(() => foregroundScreens(items, fgTools, mid, machines), [items, fgTools, mid, machines]);
  const nowMin = useNow(60_000, Boolean(session && (session.wait || session.background_waiting || session.loop || session.workflows?.length)));
  const bg = useMemo(() => inspectorBackgroundItems(session, currentLegacy?.items, nowMin), [session, currentLegacy?.items, nowMin]);
  const subs = useMemo(() => inspectorSubagents(session, listed, chat?.children ?? []), [session, listed, chat?.children]);
  const bgHold = useOrderedWithHold(bg.running, bg.ended);
  const subHold = useOrderedWithHold(subs.running, subs.ended);

  const activeBgOutputs = useMemo(() => new Set(
    [...bg.running, ...bg.waiting].flatMap((item) => item.outputFile ? [item.outputFile] : []),
  ), [bg.running, bg.waiting]);
  const independentOutputs = useMemo(() => {
    const all = [...(session?.background ?? []), ...(session?.background_ended ?? [])];
    return [...new Set(all.flatMap((item) => item.output_file && !activeBgOutputs.has(item.output_file) ? [item.output_file] : []))];
  }, [session?.background, session?.background_ended, activeBgOutputs]);

  if (!session) {
    return (
      <>
        <PageHead><span aria-hidden className="min-w-0 flex-1 basis-0! opacity-0" /></PageHead>
        <div className="min-h-0 flex-1 overflow-y-auto px-4 pt-4">
          <p className="text-meta text-ink-3">{t("chat-chatview.session_unavailable")}</p>
        </div>
      </>
    );
  }

  const current = () => {
    const live = getSession(mid, sid);
    return owner === credentialOwner() && Boolean(live) && live?.manager === session.manager;
  };
  const openRule = (path: string) => {
    if (current()) openPanel({ kind: "file", mid, sid, path, cwd });
  };

  const working = stateOf(session) === "working";
  const interactiveTerm = session.facets?.interactive_terminal;
  const wait = !working ? waitOf(session) : undefined;
  const hasForeground = Boolean(interactiveTerm || fgTools.length > 0 || working || wait);
  const hasBackground = bg.running.length + bg.waiting.length + bg.ended.length > 0;
  const hasSubagents = subs.total > 0;
  const hasLiveSurface = hasForeground || hasBackground || hasSubagents;

  const bgWaitingOpen = bgWaitingUserOpen ?? (bgHold.topActive.length === 0);
  const subWaitingOpen = subWaitingUserOpen ?? (subHold.topActive.length === 0);

  // At most one spinning mark across the whole inspector (motion physics §6).
  const fgSpins = Boolean(fgTools.length > 0 || (working && !interactiveTerm));
  const bgSpins = !fgSpins && bg.running.length > 0;
  const subSpins = !fgSpins && !bgSpins && subs.running.length > 0;

  const renames = phone && !main && sessionCanRename(session);
  const pathText = [shortPath(cwd), session.branch].filter(Boolean).join(" · ");

  // Key on OverviewContext's rendered structural sections so arriving telemetry figures glide the card below smoothly
  // instead of jumping 113 px (G4, insp-context), while leaving noop text/timestamp updates zero-motion.
  const progress = contextProgress(session, main);
  const { reading: ctxReading } = progress;
  const ctxSig = [
    ctxReading.state ?? "",
    progress.percent != null,
    progress.rollingOver,
    Boolean(ctxReading.compact_threshold_tokens),
    Boolean(ctxReading.segments?.length),
    session.output_tokens != null,
    progress.compacting,
    Boolean(lastCompacted || (session.compaction?.state === "done" && session.compaction.finished_at)),
    Boolean(compactAvailable && chat?.onCompact),
    presentRules.length,
  ].map((v) => (typeof v === "string" ? v : Number(v))).join(",");

  // One structural order key for the entire inspector body so every section below a changing list glides smoothly
  // on DEPTH instead of jumping in one frame (G4).
  const inspectorOrder = [
    `ctx:${ctxSig}`,
    hasForeground ? `fg:${Boolean(interactiveTerm)}:${fgShowAll ? fgTools.length : Math.min(fgTools.length, MAX_DIRECT_FOREGROUND)}:${working}:${Boolean(wait)}` : "no-fg",
    hasBackground ? [
      bgHold.topActive.map((i) => i.id).join(","),
      bgWaitingOpen ? `W:${bg.waiting.map((i) => i.id).join(",")}` : `w:${bg.waiting.length}`,
      bgEndedOpen ? `E:${bgHold.settledEnded.map((i) => i.id).join(",")}` : `e:${bgHold.settledEnded.length}`,
      bgConfirmLoop ? "lc" : "",
    ].join(";") : "no-bg",
    hasSubagents ? [
      subHold.topActive.map((i) => i.id).join(","),
      subWaitingOpen ? `W:${subs.waiting.map((i) => i.id).join(",")}` : `w:${subs.waiting.length}`,
      subEndedOpen ? `E:${subHold.settledEnded.map((i) => i.id).join(",")}` : `e:${subHold.settledEnded.length}`,
    ].join(";") : "no-sub",
    changes ? `ch:${changes.files.length}` : "",
    chat?.team || chat?.sides || renames ? `more:${Boolean(chat?.team)}:${chat?.sides?.count ?? 0}:${renames}` : "",
    independentOutputs.length ? `out:${independentOutputs.length}:${outputsOpen}` : "",
    pathText ? "path" : "",
  ].join("|");

  const copyFooterPath = () => {
    if (!cwd) return;
    void copyText(cwd).then(() => {
      setCopiedPath(true);
      window.setTimeout(() => setCopiedPath(false), 1500);
    });
  };

  return (
    <aside data-agent-inspector className="flex min-h-0 flex-1 flex-col bg-canvas max-sm:bg-page">
      <PageHead>
        <span aria-hidden className="min-w-0 flex-1 basis-0! opacity-0" />
        <Button tone="quiet" size="sm" onClick={() => setInfoOpen(true)}>{t("chat-sessioninfo.info_title")}</Button>
      </PageHead>

      {phone && task && (
        <div className="shrink-0 border-b border-line/70 px-3 py-1.5">
          <button
            type="button"
            data-inspector-phone-task
            onClick={() => turnColumn(task)}
            className="touch-hit flex min-h-11 w-full items-center gap-2 rounded-control px-2 text-left text-meta text-ink-2 transition-colors hover:bg-hover hover:text-ink focus-ring-inset"
          >
            <Icon name="todo" size={14} className="shrink-0 text-ink-3" />
            <span className="min-w-0 flex-1 truncate">{t("chat-sessionoverview.open_task", { title: task.title || t("assistant-tasks.task_fallback") })}</span>
            <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
          </button>
        </div>
      )}

      <div className="relative min-h-0 flex-1 [--spacing-fade:calc(var(--spacing)*3)]">
        <div data-rail-scroll className="h-full scroll-p-ring scroll-pb-fade-end overflow-x-clip overflow-y-auto overscroll-contain pb-fade-end scrollbar-none">
          <Glide tree order={inspectorOrder} className="relative">
            <div data-flip="insp-context">
              <OverviewContext
                session={session}
                progress={progress}
                lastCompacted={lastCompacted}
                onCompact={compactAvailable ? chat?.onCompact : undefined}
                compactDisabled={chat?.compactDisabled}
                rules={presentRules}
                openRule={openRule}
              />
            </div>

            {hasLiveSurface && (
              <div data-sheet="insp-live" className="px-2.5 py-2">
                <div className="relative">
                  <div data-ground="insp-live" data-ground-box="" aria-hidden className="pointer-events-none absolute inset-0 z-0 rounded-[14px]" style={{ background: "var(--rail-tint)" }} />
                  {hasForeground && (
                  <ForegroundSection
                    session={session}
                    tools={fgTools}
                    screens={fgScreens}
                    working={working}
                    wait={wait}
                    now={nowMin}
                    spins={fgSpins}
                    showAll={fgShowAll}
                    onToggleShowAll={() => setFgShowAll((open) => !open)}
                    onJump={(callId) => {
                      bgChat?.jumpToCall?.(callId);
                      if (mediaMatches(NARROW)) leaveColumn();
                    }}
                    onOpenTerminal={() => {
                      if (chat?.openTerminal) chat.openTerminal();
                      else navigate({ name: "session", mid, sid, view: "term" });
                      if (mediaMatches(NARROW)) leaveColumn();
                    }}
                  />
                )}

                {hasBackground && (
                  <BackgroundSection
                    mid={mid}
                    sid={sid}
                    bg={bg}
                    topActive={bgHold.topActive}
                    settledEnded={bgHold.settledEnded}
                    heldDone={bgHold.heldIds}
                    waitingOpen={bgWaitingOpen}
                    endedOpen={bgEndedOpen}
                    confirmLoop={bgConfirmLoop}
                    onToggleWaiting={() => setBgWaitingUserOpen(!bgWaitingOpen)}
                    onToggleEnded={() => setBgEndedOpen((open) => !open)}
                    onSetConfirmLoop={setBgConfirmLoop}
                    spins={bgSpins}
                    onOpenTask={(id) => {
                      if (current()) openPanel({ kind: "background", mid, sid, task: id, from: "overview" });
                    }}
                    onOpenRun={(runId) => {
                      if (current()) openPanel({ kind: "background", mid, sid, run: runId, from: "overview" });
                    }}
                    onStopTask={async (id) => {
                      if (current()) await stopBackgroundTask(mid, sid, id);
                    }}
                    onStopLoop={bgChat ? () => bgChat.stopLoop() : undefined}
                  />
                )}

                {hasSubagents && (
                  <SubagentsSection
                    subs={subs}
                    topRunning={subHold.topActive}
                    settledEnded={subHold.settledEnded}
                    heldDone={subHold.heldIds}
                    waitingOpen={subWaitingOpen}
                    endedOpen={subEndedOpen}
                    onToggleWaiting={() => setSubWaitingUserOpen(!subWaitingOpen)}
                    onToggleEnded={() => setSubEndedOpen((open) => !open)}
                    spins={subSpins}
                    onOpen={(item) => {
                      if (!current()) return;
                      if (item.embedded) followSubagentLink(mid, `${sid}@${item.id}`);
                      else if (item.sessionId) followChildSession(mid, item.sessionId, sid);
                      if (mediaMatches(NARROW)) leaveColumn();
                    }}
                  />
                )}
                </div>
              </div>
            )}

            {changes && (
              <section data-flip="insp-changes" className="inspector-section relative z-1" data-overview-changes>
                <button
                  type="button"
                  data-rail-stop
                  onClick={() => { if (current()) openPanel({ kind: "changes", mid, sid, scope: "session" }); }}
                  title={t("chat-sessionoverview.open_changes")}
                  className={cx(overviewRow, overviewButton, "-mx-2 w-[calc(100%+16px)] px-2 tabular-nums")}
                >
                  <Icon name="fileDiff" size={16} className="shrink-0 text-ink-3" />
                  {changes.exact && <>
                    <span className="font-medium text-diff-add-fg">+{changes.add}</span>
                    <span className="font-medium text-diff-del-fg">−{changes.del}</span>
                  </>}
                  <span className="min-w-0 flex-1 truncate text-label text-ink-3">
                    {t(chat?.hasEarlier || changes.partial ? "chat-sessionoverview.loaded_files" : "chat-sessionoverview.changed_files", { count: changes.files.length })}
                  </span>
                  <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
                </button>
              </section>
            )}

            {(chat?.team || chat?.sides || renames) && (
              <section data-flip="insp-more" className="inspector-section relative z-1" data-overview-more>
                {chat?.team && <MoreEntry icon="users" name={t("chat-chatview.team")} needs={chat.team.needs} onOpen={chat.team.onToggle} />}
                {chat?.sides && <MoreEntry icon="sideSessions" name={t("chat-chatview.side_sessions_count", { count: chat.sides.count })} needs={chat.sides.needs} onOpen={chat.sides.onToggle} />}
                {renames && <MoreEntry icon="pencil" name={t("chat-chatview.rename")} onOpen={() => setRenaming(true)} />}
              </section>
            )}

            {independentOutputs.length > 0 && (
              <section data-flip="insp-outputs" className="inspector-section relative z-1" data-inspector-outputs>
                <button
                  type="button"
                  aria-expanded={outputsOpen}
                  onClick={() => setOutputsOpen((open) => !open)}
                  className={cx(overviewRow, overviewButton, "-mx-2 w-[calc(100%+16px)] px-2 text-ink-2")}
                >
                  <Chevron open={outputsOpen} size={13} className="text-ink-3" />
                  <span className="min-w-0 flex-1 truncate text-label font-medium text-ink-2">{t("chat-sessionoverview.outputs")}</span>
                  <span className="shrink-0 text-submeta text-ink-3 tabular-nums">{formatNumber(independentOutputs.length)}</span>
                </button>
                <Collapse open={outputsOpen} lazy>
                  <ul className="mt-1 -mx-2 flex flex-col gap-0.5">
                    {independentOutputs.map((path) => (
                      <li key={path}>
                        <button
                          type="button"
                          onClick={() => { if (current()) openPanel({ kind: "file", mid, path, cwd }); }}
                          title={path}
                          className={cx(overviewRow, overviewButton, "w-full px-2")}
                        >
                          <Icon name="read" size={13} className="shrink-0 text-ink-3" />
                          <span className="min-w-0 flex-1 truncate font-mono text-submeta text-ink">{baseName(path) || shortPath(path)}</span>
                          <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3/70" />
                        </button>
                      </li>
                    ))}
                  </ul>
                </Collapse>
              </section>
            )}

            {pathText && (
              <footer data-flip="insp-footer" className="inspector-section relative z-1" data-inspector-footer>
                <button
                  type="button"
                  data-rail-stop
                  data-inspector-copy-path
                  onClick={copyFooterPath}
                  title={cwd}
                  aria-label={t(copiedPath ? "chat-sessionoverview.copied" : "chat-sessionoverview.copy_path")}
                  className={cx(overviewRow, overviewButton, "-mx-2 w-[calc(100%+16px)] px-2 text-label text-ink-3")}
                >
                  <span className="min-w-0 flex-1 truncate font-mono text-submeta">{pathText}</span>
                  <Icon name={copiedPath ? "check" : "copy"} size={13} className={cx("shrink-0", copiedPath ? "text-green" : "text-ink-3")} />
                </button>
              </footer>
            )}
          </Glide>
        </div>
        <ScrollFade surface="canvas" className="z-1" />
      </div>

      <RenameDialog session={session} open={renaming} onClose={() => setRenaming(false)} />
      <SessionInfoDialog session={session} title={sessionTitle(session)} machineName={machineName} open={infoOpen} onClose={() => setInfoOpen(false)} />
    </aside>
  );
}

/** Block 2: Foreground running command / tool, interactive terminal wait, or #35 quiet wait state. */
function ForegroundSection({ session, tools, screens, working, wait, now, spins, showAll, onToggleShowAll, onJump, onOpenTerminal }: {
  session: Session;
  tools: readonly ForegroundCommand[];
  screens: ReadonlyMap<string, PeripheralScreen>;
  working: boolean;
  wait: ReturnType<typeof waitOf>;
  now: number;
  spins: boolean;
  showAll: boolean;
  onToggleShowAll: () => void;
  onJump: (callId: string) => void;
  onOpenTerminal: () => void;
}) {
  const term = session.facets?.interactive_terminal;
  const visibleTools = showAll ? tools : tools.slice(0, MAX_DIRECT_FOREGROUND);
  const overflow = Math.max(0, tools.length - MAX_DIRECT_FOREGROUND);
  const phase = session.facets?.turn_phase ?? (session.facets?.start_phase === "first_turn_sent" ? "submitting" : session.starting ? "starting" : undefined);
  const fallbackText = session.activity?.trim() || turnPhaseWords(phase) || t("lib-work-groups.in_progress");
  const thinkingPreview = session.facets?.turn_thinking_preview?.trim();
  const waitText = wait ? waitLine(wait, now) : "";

  return (
    <section data-flip="insp-foreground" data-zone="insp-live" className="inspector-group relative z-1 px-2.5 py-2.5" data-inspector-foreground>
      {(term || tools.length > 0 || working) && (
        <div className="mb-1 flex items-center justify-between gap-2 px-1">
          <h3 className="text-label font-medium text-ink-2">{t("chat-sessionoverview.running_now")}</h3>
          {tools.length > 0 && <span className="text-submeta text-ink-3">{t("chat-sessionoverview.jump_to_card")}</span>}
        </div>
      )}

      {term && (
        <button
          type="button"
          data-rail-stop
          data-inspector-terminal
          onClick={onOpenTerminal}
          className="flex min-h-8 w-full items-center gap-2 rounded-control px-1.5 py-1 text-left text-meta transition-colors hover:bg-hover focus-ring-inset [@media(pointer:coarse)]:min-h-11"
        >
          <span aria-hidden className="size-2 shrink-0 rounded-full bg-amber" />
          <span className="min-w-0 flex-1 truncate font-medium text-attention">
            {term.command ? `${t("chat-sessionoverview.terminal_waiting")} · ${term.command}` : t("chat-sessionoverview.terminal_waiting")}
          </span>
          <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
        </button>
      )}

      {visibleTools.length > 0 ? (
        <ul className="flex flex-col gap-0.5">
          {visibleTools.map((tool, index) => (
            <li key={tool.id} data-inspector-fg-tool={tool.id}>
              <button
                type="button"
                data-rail-stop
                onClick={() => onJump(tool.id)}
                title={tool.label}
                className="flex min-h-8 w-full items-start gap-2 rounded-control px-1.5 py-1.5 text-left transition-colors hover:bg-hover focus-ring-inset [@media(pointer:coarse)]:min-h-11"
              >
                <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
                  {spins && index === 0 ? <Spinner size={12} className="text-status-working" /> : <span aria-hidden className="size-2 rounded-full bg-status-working" />}
                </span>
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className={cx("truncate text-meta text-ink", tool.isCommand && "font-mono text-[12.5px]")}>{tool.label}</span>
                  {tool.detail && <span className="truncate text-submeta text-ink-3">{tool.detail}</span>}
                </span>
                <LiveClock since={tool.startedAt} />
              </button>
              <ScreenRow screen={screens.get(tool.id)} />
            </li>
          ))}
        </ul>
      ) : working ? (
        <div data-inspector-fg-fallback className="flex min-h-8 items-start gap-2 px-1.5 py-1.5">
          <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
            {spins ? <Spinner size={12} className="text-status-working" /> : <span aria-hidden className="size-2 rounded-full bg-status-working" />}
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="truncate text-meta text-ink">{fallbackText}</span>
            {thinkingPreview && thinkingPreview !== fallbackText && (
              <span className="truncate text-submeta text-ink-3">{thinkingPreview}</span>
            )}
          </span>
          <LiveClock since={tsMs(session.activity_at) ?? undefined} />
        </div>
      ) : waitText ? (
        <div data-inspector-wait className="flex min-h-8 items-center gap-2 px-1.5 py-1 text-label text-ink-2">
          <Icon name="clock" size={13} className="shrink-0 text-status-waiting" />
          <span className="min-w-0 flex-1 truncate">{waitText}</span>
        </div>
      ) : null}

      {overflow > 0 && (
        <button
          type="button"
          data-inspector-fg-more
          aria-expanded={showAll}
          onClick={onToggleShowAll}
          className="touch-hit mt-0.5 flex h-7 w-full items-center gap-1.5 rounded-control px-2 text-left text-label text-ink-3 transition-colors hover:bg-hover hover:text-ink focus-ring-inset [@media(pointer:coarse)]:h-11"
        >
          <span>{showAll ? t("cockpit.show_less") : t("chat-sessionoverview.more_running", { count: overflow })}</span>
          <Chevron open={showAll} from="down" size={12} />
        </button>
      )}
    </section>
  );
}

/** Under a tool that works a computer's screen: what stands in its way there, and the screen one press away. */
function ScreenRow({ screen }: { screen?: PeripheralScreen }) {
  if (!screen) return null;
  const { name, locked, missingPerms } = screen;
  const fact = locked ? t("chat-sessionoverview.screen_locked", { name })
    : missingPerms.length > 0 ? t("chat-sessionoverview.screen_permissions", { name, permissions: formatList(missingPerms, { type: "conjunction", style: "narrow" }) })
      : "";
  return (
    <div data-inspector-screen className="flex items-center gap-2 px-1.5 pb-1 text-label">
      <span aria-hidden className="size-4 shrink-0" />
      {/* Words at the top of the 44 px a finger needs, so they read with the tool above them. */}
      <span className="flex min-w-0 flex-1 flex-wrap items-start gap-x-2">
        {fact && <span className="min-w-0 break-words text-attention">{fact}</span>}
        <a
          href={screen.href}
          target="_blank"
          rel="noopener noreferrer"
          data-rail-stop
          data-inspector-view-screen
          title={t("machines-machinedetail.screen_hint")}
          className="touch-hit inline-flex shrink-0 items-start gap-1 rounded-chip text-accent-ink hover:underline pointer-coarse:min-h-11"
        >
          <Icon name="monitor" size={12} className="mt-0.5" />
          {t("machines-machinedetail.screen")}
        </a>
      </span>
    </div>
  );
}

function statusWord(status: InspectorBackgroundItem["status"]) {
  switch (status) {
    case "running": return t("chat-sessionoverview.task_running");
    case "completed": return t("chat-sessionoverview.task_completed");
    case "failed": return t("chat-sessionoverview.task_failed");
    case "stopped": return t("chat-sessionoverview.task_stopped");
    default: return "";
  }
}

/** Block 3: Unified background commands, monitors, loops, and workflows with 3-tier ordering and dual folding inside the inspector's single Glide tree. */
function BackgroundSection({ mid, sid, bg, topActive, settledEnded, heldDone, waitingOpen, endedOpen, confirmLoop, onToggleWaiting, onToggleEnded, onSetConfirmLoop, spins, onOpenTask, onOpenRun, onStopTask, onStopLoop }: {
  mid: string;
  sid: string;
  bg: { running: InspectorBackgroundItem[]; waiting: InspectorBackgroundItem[]; ended: InspectorBackgroundItem[] };
  topActive: readonly InspectorBackgroundItem[];
  settledEnded: readonly InspectorBackgroundItem[];
  heldDone: ReadonlySet<string>;
  waitingOpen: boolean;
  endedOpen: boolean;
  confirmLoop: boolean;
  onToggleWaiting: () => void;
  onToggleEnded: () => void;
  onSetConfirmLoop: (open: boolean) => void;
  spins: boolean;
  onOpenTask: (id: string) => void;
  onOpenRun: (runId: string) => void;
  onStopTask: (id: string) => Promise<void>;
  onStopLoop?: () => void;
}) {
  const [stopping, setStopping] = useState<string>();

  const stopSpace = useRef<Set<string>>(new Set());
  for (const item of bg.running) if (item.canStop) stopSpace.current.add(item.id);

  const allEndedOnly = topActive.length === 0 && bg.waiting.length === 0 && settledEnded.length > 0;

  const stop = async (id: string) => {
    setStopping(id);
    try { await onStopTask(id); } catch (error) { toast(errorText(error), "error"); }
    finally { setStopping(undefined); }
  };

  const renderItem = (item: InspectorBackgroundItem, index: number, fresh = false) => {
    const isRunning = item.tier === "running" && !fresh;
    const isWaiting = item.tier === "waiting";
    const iconName: IconName = item.kind === "workflow" ? "workflow" : item.kind === "loop" ? "loop" : item.kind === "monitor" ? "monitor" : "terminal";
    const onOpen = item.kind === "workflow" && item.workflow
      ? () => onOpenRun(item.workflow!.task_id)
      : item.opensDetail ? () => onOpenTask(item.id) : undefined;
    const badge = !isRunning && !isWaiting ? statusWord(item.status) : undefined;
    const showCommand = Boolean(item.command && normalizeLine(item.command) !== normalizeLine(item.title));
    const content = (
      <>
        <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
          {item.status === "failed" ? <Icon name="alertCircle" size={14} className="text-red" />
            : fresh && item.status === "completed" ? <DrawnTick />
            : isWaiting ? <Icon name="clock" size={13} className="text-status-waiting" />
              : isRunning && spins && index === 0 ? <Spinner size={12} className="text-status-working" />
                : <Icon name={iconName} size={14} className="text-ink-3" />}
        </span>
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span data-flip-title className="line-clamp-2 break-words text-meta text-ink" title={item.title}>{item.title}</span>
          {showCommand && (
            <code data-flip-sub data-overview-command className="truncate font-mono text-submeta text-ink-3" title={item.command}>
              {`$ ${item.command}`}
            </code>
          )}
          {item.meta && !showCommand && (
            <span data-flip-sub className="truncate text-submeta text-ink-3">{item.meta}</span>
          )}
        </span>
        {badge && <span className={cx("shrink-0 text-submeta", item.status === "failed" ? "text-red" : "text-ink-3")}>{badge}</span>}
        <LiveClock since={isRunning ? item.startedAt : undefined} fallback={isRunning ? undefined : item.durationMs} />
      </>
    );

    return (
      <div role="listitem" key={item.id} data-flip={`bg:${item.id}`} data-zone="insp-live" data-fresh-done={fresh ? "true" : undefined} data-bg-task={item.id} data-overview-task={item.status ?? item.tier}>
        <div className="flex min-w-0 items-start gap-1">
          {onOpen ? (
            <button
              type="button"
              data-rail-stop
              data-bg-row-button
              onClick={onOpen}
              className="flex min-h-8 min-w-0 flex-1 items-start gap-2 rounded-control px-1.5 py-1.5 text-left transition-colors hover:bg-hover focus-ring-inset [@media(pointer:coarse)]:min-h-11"
            >
              {content}
            </button>
          ) : (
            <div className="flex min-h-8 min-w-0 flex-1 items-start gap-2 px-1.5 py-1.5">
              {content}
            </div>
          )}
          {isRunning && item.canStop ? (
            <button
              type="button"
              aria-label={t("chat-sessionoverview.stop_task")}
              title={t("chat-sessionoverview.stop_task")}
              disabled={stopping != null}
              onClick={() => { void stop(item.id); }}
              className="touch-hit grid min-h-8 min-w-8 shrink-0 place-items-center rounded-control transition-colors hover:bg-hover focus-ring-inset disabled:opacity-50 [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11"
            >
              <span className="grid size-4 place-items-center rounded-sm bg-surface text-ink ring-1 ring-line-strong dark:bg-ink dark:text-canvas dark:ring-transparent">
                <Icon name="stop" size={11} />
              </span>
            </button>
          ) : fresh && stopSpace.current.has(item.id) ? (
            <span aria-hidden className="min-h-8 min-w-8 shrink-0 [@media(pointer:coarse)]:min-h-11 [@media(pointer:coarse)]:min-w-11" />
          ) : null}
          {item.kind === "loop" && onStopLoop && (
            <IconButton
              icon="square"
              label={t("chat-activity.stop_loop")}
              size={28}
              iconSize={11}
              active={confirmLoop}
              onClick={() => onSetConfirmLoop(!confirmLoop)}
              className="mt-0.5 shrink-0"
            />
          )}
        </div>
        {item.kind === "loop" && confirmLoop && onStopLoop && (
          <div role="group" aria-label={t("chat-activity.stop_loop")} className="mx-1.5 mt-1 mb-1.5 flex flex-col gap-2 rounded-control bg-surface px-3 py-2 shadow-hairline" data-bg-loop-confirm>
            <p className="text-label leading-relaxed text-ink-2">{t("chat-activity.stop_loop_explain")}</p>
            <div className="flex justify-end gap-2">
              <Button tone="quiet" size="sm" onClick={() => onSetConfirmLoop(false)}>{t("common.cancel")}</Button>
              <Button tone="danger" size="sm" onClick={() => { onSetConfirmLoop(false); onStopLoop(); }}>{t("chat-activity.stop_loop")}</Button>
            </div>
          </div>
        )}
      </div>
    );
  };

  return (
    <section data-flip-section="bg" className="inspector-group relative z-1 px-2.5 py-2.5" data-overview-background data-inspector-background data-session={`${mid}/${sid}`}>
      {!allEndedOnly && (
        <div data-flip="bg-heading" data-zone="insp-live" className="mb-1 flex items-center justify-between gap-2 px-1">
          <h3 className="text-label font-medium text-ink-2">{t("chat-sessionoverview.background_section")}</h3>
          {bg.running.length > 0 && <span className="text-submeta tabular-nums text-ink-2">{t("chat-sessionoverview.running_count", { count: bg.running.length })}</span>}
        </div>
      )}

      <div role="list" className="flex flex-col gap-0.5">
        {topActive.map((item, idx) => renderItem(item, idx, heldDone.has(item.id)))}

        {bg.waiting.length > 0 && (
          <div role="listitem" data-flip="bg-head:waiting" data-zone="insp-live" data-holds={waitingOpen ? undefined : bg.waiting.map((i) => `bg:${i.id}`).join(" ")}>
            <button
              type="button"
              data-rail-stop
              data-bg-waiting-toggle
              aria-expanded={waitingOpen}
              onClick={onToggleWaiting}
              className="touch-hit relative flex min-h-7 w-full items-center gap-2 rounded-control px-1.5 text-left text-label text-ink-3 transition-colors hover:bg-hover hover:text-ink focus-ring-inset [@media(pointer:coarse)]:min-h-11"
            >
              <span data-head-lit aria-hidden />
              <span className="flex size-4 shrink-0 items-center justify-center">
                <Icon name="clock" size={12} className="text-status-waiting" />
              </span>
              <span data-flip-title className="min-w-0 flex-1 truncate">{t("chat-sessionoverview.background_waiting", { count: bg.waiting.length })}</span>
              <Chevron open={waitingOpen} from="down" size={12} />
            </button>
          </div>
        )}
        {waitingOpen && bg.waiting.length > 0 && (
          <div data-sheet="bg-waiting" data-zone="insp-live" className="flex flex-col gap-0.5">
            {bg.waiting.map((item, idx) => renderItem(item, idx))}
          </div>
        )}

        {settledEnded.length > 0 && (
          <div role="listitem" data-flip="bg-head:ended" data-zone="insp-live" data-flip-home data-holds={endedOpen ? undefined : settledEnded.map((i) => `bg:${i.id}`).join(" ")}>
            <button
              type="button"
              data-rail-stop
              data-bg-ended-toggle
              aria-expanded={endedOpen}
              onClick={onToggleEnded}
              className="touch-hit relative flex min-h-7 w-full items-center gap-2 rounded-control px-1.5 text-left text-label text-ink-3 transition-colors hover:bg-hover hover:text-ink focus-ring-inset [@media(pointer:coarse)]:min-h-11"
            >
              <span data-head-lit aria-hidden />
              <span className="flex size-4 shrink-0 items-center justify-center">
                <Icon name="check" size={12} className="text-ink-3" />
              </span>
              <span data-flip-title className="min-w-0 flex-1 truncate">
                {allEndedOnly
                  ? t("chat-sessionoverview.background_all_ended", { count: settledEnded.length })
                  : t("chat-sessionoverview.background_ended", { count: settledEnded.length })}
              </span>
              <RollCount value={settledEnded.length} className="sr-only" />
              <Chevron open={endedOpen} from="down" size={12} />
            </button>
          </div>
        )}
        {endedOpen && settledEnded.length > 0 && (
          <div data-sheet="bg-ended" data-zone="insp-live" className="flex flex-col gap-0.5">
            {settledEnded.map((item, idx) => renderItem(item, idx))}
          </div>
        )}
      </div>
    </section>
  );
}

/** Block 4: CLI internal subagents (Model A + Model B) with 3-tier ordering and dual folding inside the inspector's single Glide tree. */
function SubagentsSection({ subs, topRunning, settledEnded, heldDone, waitingOpen, endedOpen, onToggleWaiting, onToggleEnded, spins, onOpen }: {
  subs: { running: InspectorSubagentItem[]; waiting: InspectorSubagentItem[]; ended: InspectorSubagentItem[]; total: number };
  topRunning: readonly InspectorSubagentItem[];
  settledEnded: readonly InspectorSubagentItem[];
  heldDone: ReadonlySet<string>;
  waitingOpen: boolean;
  endedOpen: boolean;
  onToggleWaiting: () => void;
  onToggleEnded: () => void;
  spins: boolean;
  onOpen: (item: InspectorSubagentItem) => void;
}) {
  const allEndedOnly = topRunning.length === 0 && subs.waiting.length === 0 && settledEnded.length > 0;

  const renderRow = (item: InspectorSubagentItem, index: number, fresh = false) => {
    const isRunning = item.tier === "running" && !fresh;
    const isWaiting = item.tier === "waiting";
    return (
      <div
        role="listitem"
        key={item.id}
        data-flip={`sub:${item.id}`}
        data-zone="insp-live"
        data-fresh-done={fresh ? "true" : undefined}
        data-inspector-subagent={item.id}
        data-subagent-tier={item.tier}
        className={cx(item.depth > 0 && "inspector-subagent-nested")}
        style={item.depth > 0 ? ({ "--depth": item.depth, paddingInlineStart: `calc(${item.depth} * 16px)` } as React.CSSProperties) : undefined}
      >
        <button
          type="button"
          data-rail-stop={item.sessionId ? "" : undefined}
          disabled={!item.sessionId}
          onClick={() => onOpen(item)}
          className="flex min-h-8 w-full items-start gap-2 rounded-control px-1.5 py-1.5 text-left transition-colors enabled:hover:bg-hover focus-ring-inset [@media(pointer:coarse)]:min-h-11"
        >
          <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
            {isWaiting ? <Icon name="clock" size={12} className="text-status-waiting" />
              : isRunning ? (spins && index === 0 ? <Spinner size={12} className="text-status-working" /> : <span aria-hidden className="size-2 rounded-full bg-status-working" />)
              : item.status === "failed" ? <Icon name="alertCircle" size={14} className="text-red" />
              : item.status === "completed" ? (fresh ? <DrawnTick /> : <Icon name="check" size={14} className="text-green" />)
              : <Icon name="stop" size={12} className="text-ink-3" />}
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-0.5">
            <span className="flex min-w-0 items-baseline gap-1.5">
              <span data-flip-title className={cx("min-w-0 flex-1 truncate text-meta", item.tier === "ended" ? "text-ink-2" : "text-ink")} title={item.title}>{item.title}</span>
              {item.model && <span data-subagent-model className="shrink-0 whitespace-nowrap text-submeta text-ink-3">{item.model}</span>}
            </span>
            {item.doing && <span data-flip-sub data-subagent-doing className="truncate text-submeta text-ink-3">{item.doing}</span>}
          </span>
          {isRunning ? (
            <><span className="sr-only">{t("chat-sessionoverview.task_running")}</span><LiveClock since={item.startedAt} /></>
          ) : (
            <span className={cx("mt-0.5 shrink-0 text-submeta", item.status === "failed" ? "text-red" : "text-ink-3")}>
              {isWaiting ? stateName("waiting") : statusWord(item.status) || t("chat-sessionoverview.ended")}
            </span>
          )}
        </button>
      </div>
    );
  };

  return (
    <section data-flip-section="sub" className="inspector-group relative z-1 px-2.5 py-2.5" data-inspector-subagents>
      {!allEndedOnly && (
        <div data-flip="sub-heading" data-zone="insp-live" className="mb-1 flex items-center justify-between gap-2 px-1">
          <h3 className="text-label font-medium text-ink-2">{t("chat-sessionoverview.subagents")}</h3>
          {subs.running.length > 0 && (
            <span className="text-submeta tabular-nums text-ink-2">
              {t("chat-sessionoverview.running_count", { count: subs.running.length })}
            </span>
          )}
        </div>
      )}

      <div role="list" className="flex flex-col gap-0.5">
        {topRunning.map((item, idx) => renderRow(item, idx, heldDone.has(item.id)))}

        {subs.waiting.length > 0 && (
          <div role="listitem" data-flip="sub-head:waiting" data-zone="insp-live" data-holds={waitingOpen ? undefined : subs.waiting.map((i) => `sub:${i.id}`).join(" ")}>
            <button
              type="button"
              data-rail-stop
              data-sub-waiting-toggle
              aria-expanded={waitingOpen}
              onClick={onToggleWaiting}
              className="touch-hit relative flex min-h-7 w-full items-center gap-2 rounded-control px-1.5 text-left text-label text-ink-3 transition-colors hover:bg-hover hover:text-ink focus-ring-inset [@media(pointer:coarse)]:min-h-11"
            >
              <span data-head-lit aria-hidden />
              <span className="flex size-4 shrink-0 items-center justify-center">
                <Icon name="clock" size={12} className="text-status-waiting" />
              </span>
              <span data-flip-title className="min-w-0 flex-1 truncate">{`${stateName("waiting")} · ${formatNumber(subs.waiting.length)}`}</span>
              <Chevron open={waitingOpen} from="down" size={12} />
            </button>
          </div>
        )}
        {waitingOpen && subs.waiting.length > 0 && (
          <div data-sheet="sub-waiting" data-zone="insp-live" className="flex flex-col gap-0.5">
            {subs.waiting.map((item, idx) => renderRow(item, idx))}
          </div>
        )}

        {settledEnded.length > 0 && (
          <div role="listitem" data-flip="sub-head:ended" data-zone="insp-live" data-flip-home data-holds={endedOpen ? undefined : settledEnded.map((i) => `sub:${i.id}`).join(" ")}>
            <button
              type="button"
              data-rail-stop
              data-sub-ended-toggle
              aria-expanded={endedOpen}
              onClick={onToggleEnded}
              className="touch-hit relative flex min-h-7 w-full items-center gap-2 rounded-control px-1.5 text-left text-label text-ink-3 transition-colors hover:bg-hover hover:text-ink focus-ring-inset [@media(pointer:coarse)]:min-h-11"
            >
              <span data-head-lit aria-hidden />
              <span className="flex size-4 shrink-0 items-center justify-center">
                <Icon name="check" size={12} className="text-ink-3" />
              </span>
              <span data-flip-title className="min-w-0 flex-1 truncate">
                {allEndedOnly
                  ? t("chat-sessionoverview.subagents_all_ended", { count: settledEnded.length })
                  : t("chat-sessionoverview.ended_count", { count: settledEnded.length })}
              </span>
              <RollCount value={settledEnded.length} className="sr-only" />
              <Chevron open={endedOpen} from="down" size={12} />
            </button>
          </div>
        )}
        {endedOpen && settledEnded.length > 0 && (
          <div data-sheet="sub-ended" data-zone="insp-live" className="flex flex-col gap-0.5">
            {settledEnded.map((item, idx) => renderRow(item, idx))}
          </div>
        )}
      </div>
    </section>
  );
}

function MoreEntry({ icon, name, needs, onOpen }: { icon: IconName; name: string; needs?: boolean; onOpen: () => void }) {
  return (
    <button type="button" data-rail-stop onClick={onOpen} className={cx(overviewRow, overviewButton, "-mx-2 w-[calc(100%+16px)] px-2")}>
      <Icon name={icon} size={15} className="shrink-0 text-ink-3" />
      <span className="min-w-0 flex-1 truncate">{name}</span>
      {needs && <StatusMark state="needs_you" size="sm" />}
      <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
    </button>
  );
}
