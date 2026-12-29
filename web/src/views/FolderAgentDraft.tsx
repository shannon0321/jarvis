import { useEffect, useMemo, useState } from "react";
import { t } from "../i18n";
import { api, ApiError, credentialOwner, errorText } from "../lib/api";
import { computerIcon } from "../lib/computer-icon";
import { launcherStartBehavior } from "../lib/harness-capabilities";
import { launchSlashTarget } from "../lib/cli-slash-commands";
import { agentId } from "../lib/agent-kind";
import { base64File, pickAttachment, releaseAttachments, type LocalAttachment } from "../lib/attachments";
import { useScopedMachines } from "../lib/current-assistant";
import { desktopLauncherSource, startsInDesktopApp } from "../lib/desktop-start";
import { takeFolderAgentDraft, type FolderAgentDraft as Draft } from "../lib/folder-agent-draft";
import { baseName, repositoryOfTree, uuid } from "../lib/format";
import { followedBinding, launcherAgent, machineLaunchers, pickerLauncher, startPicks, type MachineLaunchers } from "../lib/launcher-models";
import { initialLauncher } from "../lib/launcher-health";
import { defaultManager, MANAGER_HEADER } from "../lib/manager-choice";
import { modelPurpose, type ModelBinding } from "../lib/model-config";
import { launchAgent } from "../lib/new-agent";
import { formatFollowDetail, resolveFollowBinding, resolvedStartModel } from "../lib/new-agent-follow";
import { fullPath, sessionFolders, startFolder } from "../lib/new-agent-folders";
import { choiceCarries, startSpeed } from "../lib/new-agent-panel";
import { keepChoice } from "../lib/compatibility";
import { whenStarted } from "../lib/new-agent-started";
import { href, navigate, onLinkClick } from "../lib/router";
import { startModes } from "../lib/session-actions";
import { folderAbove, folderName, projectName } from "../lib/session-place";
import { agentsOn, useFullAgentSessions } from "../lib/sessions";
import { getState, useStore } from "../lib/store";
import { type HostWorkspace, type WorkspaceCatalogList, workspaceTarget } from "../lib/workspace-catalog";
import { directoryKey } from "../lib/workspace-directory";
import { Button, cx, Dialog, Menu, toast, useMenu } from "../ui/atoms";
import { Icon } from "../ui/icons";
import { PageHead } from "../ui/PageHead";
import { Composer, type Outgoing } from "./chat/Composer";
import { useStartContext } from "./new-agent/use-start-context";
import { BarPlace, ComposerBar } from "./chat/ComposerBar";
import { useChatColumn } from "./chat/ChatColumn";
import { NewAgentFolder } from "./NewAgentFolder";
import { NewAgentModel, useModelList } from "./NewAgentModel";
import { NewAgentMode } from "./NewAgentMode";
import { settingsHref } from "../lib/settings-href";

export function FolderAgentDraft({ draft }: { draft: Draft }) {
  const column = useChatColumn();
  const machines = useScopedMachines();
  const [mid, setMid] = useState(draft.machine);
  const [cwd, setCwd] = useState(draft.cwd);
  const [choice, setChoice] = useState(draft.choice);
  const [mode, setMode] = useState(draft.permissionMode);
  const [options, setOptions] = useState<{ mid: string; list: MachineLaunchers; effective: ModelBinding | null }>();
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [placeStatus, setPlaceStatus] = useState(!draft.spaceId || draft.workspace ? "ready" : "loading");
  const [workspace, setWorkspace] = useState(draft.workspace);
  const [catalogSpaces, setCatalogSpaces] = useState<HostWorkspace[]>([]);
  const [folderDialogOpen, setFolderDialogOpen] = useState(false);

  const machine = useStore((s) => s.machines.find((m) => m.id === mid)) ?? machines.find((m) => m.id === mid);
  const manager = machine?.manager || draft.manager || defaultManager();
  const { sessions } = useFullAgentSessions();
  const sessionRecents = useMemo(() => sessionFolders(sessions.filter((s) => s.machine_id === mid)), [sessions, mid]);

  const sameOwner = draft.owner === credentialOwner() && (machine?.manager || defaultManager()) === manager;
  const online = sameOwner && Boolean(machine?.online);

  useEffect(() => {
    if (!online) return;
    const controller = new AbortController();
    setFailed(false);
    const { signal } = controller;
    void Promise.all([
      machineLaunchers(mid, { manager, signal }),
      modelPurpose("agent.new", manager).catch((e) => {
        if (e instanceof ApiError && e.status === 404) return null;
        throw e;
      }),
    ]).then(([list, config]) => {
      if (signal.aborted) return;
      const effective = resolveFollowBinding(list.default, config?.purpose.effective);
      setOptions({ mid, list, effective });
      if (choice.launcher && !choiceCarries(choice, list.launchers ?? [])) {
        const reset = { launcher: "", model: "", effort: "" };
        draft.choice = reset;
        setChoice(reset);
      }
    }).catch(() => { if (!signal.aborted) setFailed(true); });
    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mid, manager, online, retry]);

  useEffect(() => {
    if (!online) return;
    const controller = new AbortController();
    const { signal } = controller;
    const resolvingSpace = Boolean(draft.spaceId && !draft.workspace && mid === draft.machine && cwd === draft.cwd);
    if (resolvingSpace) setPlaceStatus("loading");
    void api<WorkspaceCatalogList>("/workspaces", { signal, headers: { [MANAGER_HEADER]: manager } }).then(({ workspaces }) => {
      if (signal.aborted) return;
      const all = workspaces ?? [];
      setCatalogSpaces(all.filter((w) => w.machine_id === mid));
      if (!resolvingSpace) return;
      const places = all.filter((w) => w.machine_id === mid && w.source_id === draft.spaceId && directoryKey(w.cwd) === directoryKey(cwd));
      const terminalPlaces = places.filter((w) => !startsInDesktopApp({ source: w.source }));
      const candidates = terminalPlaces.length ? terminalPlaces : places;
      const place = candidates.length === 1 ? workspaceTarget(candidates[0], draft.owner, manager) : undefined;
      // A desktop entry found by folder lookup is optional. Only an explicit desktop target can pin the draft to that app.
      if (place && terminalPlaces.length) draft.workspace = place;
      setWorkspace(place);
      setPlaceStatus(terminalPlaces.length > 1 ? "unavailable" : "ready");
    }).catch((error) => {
      if (signal.aborted) return;
      if (resolvingSpace) setPlaceStatus(error instanceof ApiError && error.status === 404 ? "ready" : "unavailable");
    });
    return () => controller.abort();
  }, [draft, mid, manager, online, cwd, retry]);

  const currentOptions = options?.mid === mid ? options : undefined;
  const pinnedDesktopSource = startsInDesktopApp({ source: draft.workspace?.host }) && mid === draft.machine && cwd === draft.cwd ? draft.workspace?.host
    : draft.desktopProjectId ? desktopLauncherSource(choice.launcher) : undefined;
  const folderDesktopSource = startsInDesktopApp({ source: workspace?.host }) ? workspace?.host : undefined;
  const terminalWorkspace = folderDesktopSource ? undefined : workspace;
  const launchers = (currentOptions?.list.launchers ?? []).filter((l) => pinnedDesktopSource ? l.source === pinnedDesktopSource
    : !startsInDesktopApp(l) || l.source === folderDesktopSource);
  const configuredProvider = pickerLauncher("", currentOptions?.effective ?? {});
  const configured = configuredProvider && launchers.some((l) => l.name === configuredProvider) ? currentOptions?.effective ?? null : null;
  const picked = choice.launcher || (!configured ? initialLauncher(null, launchers) : "");
  const runs = pickerLauncher(picked, followedBinding(picked, configured));
  const launcher = launchers.find((l) => l.name === runs);
  const desktopStart = startsInDesktopApp(launcher);
  const hostCurrent = desktopStart || Boolean(pinnedDesktopSource) || (terminalWorkspace?.host || "herdr") === "herdr";
  const followed = followedBinding(picked, configured);
  const models = useModelList(mid, runs);
  const speed = startSpeed(choice, followed, launcher, models.list);
  const context = useStartContext(true, choice, followed, launcher, models.list);
  const defaultModels = useModelList(mid, configuredProvider);
  const agent = launcherAgent(runs, launchers, models.list);
  const modes = startModes(agent, launcher);
  const permissionMode = modes.options.some((m) => m.id === mode) ? mode : undefined;

  const draftKey = `agent-draft/${draft.id}`;
  const launcherPinned = Boolean(choice.launcher || pinnedDesktopSource);
  const launcherReady = !launcherPinned || Boolean(launcher);
  const retryCatalog = () => setRetry((n) => n + 1);
  const folderMissing = !desktopStart && !workspace && !fullPath(cwd);
  const blocked = !sameOwner || !hostCurrent ? { label: t("newagent.draft_destination_changed") }
    : !online ? { label: t("chat-chatview.agent_device_offline", { device: machine?.name || "" }) }
    : placeStatus === "unavailable" ? { label: t("newagent.draft_destination_changed"), onClick: retryCatalog }
    : placeStatus === "loading" || (launcherPinned && !currentOptions && !failed) ? { label: t("common.loading") }
    : !launcherReady ? { label: t("chat-modelpill.failed"), onClick: retryCatalog }
    : context.problem ? { label: context.problem }
    : speed.blocked ? { label: t("newagent.inherit_speed"), onClick: () => changeChoice({ ...choice, speed: undefined }) }
    : folderMissing ? { label: t("newagent.pick_folder"), onClick: () => setFolderDialogOpen(true) }
    : undefined;

  const selectMachine = (nextMid: string) => {
    if (nextMid === mid) return;
    const nextMachine = getState().machines.find((m) => m.id === nextMid);
    if (!nextMachine) return;
    const nextManager = nextMachine.manager || defaultManager();
    const nextCwd = startFolder(localStorage.getItem(`new.cwd.${nextMid}`), agentsOn(nextMid), nextMachine.home);
    keepChoice("new.machine", nextMid);
    draft.machine = nextMid;
    draft.manager = nextManager;
    draft.cwd = nextCwd;
    draft.label = nextCwd ? baseName(nextCwd) || nextCwd : "";
    draft.spaceId = undefined;
    draft.workspace = undefined;
    draft.desktopProjectId = undefined;
    setMid(nextMid);
    setCwd(nextCwd);
    setWorkspace(undefined);
    setPlaceStatus("ready");
  };

  const selectFolder = (nextCwd: string, nextWorkspace?: Draft["workspace"]) => {
    const trimmed = nextCwd.trim();
    if (trimmed) keepChoice(`new.cwd.${mid}`, trimmed);
    draft.cwd = trimmed;
    draft.label = nextWorkspace?.label || (trimmed ? baseName(trimmed) || trimmed : "");
    draft.spaceId = undefined;
    draft.workspace = nextWorkspace;
    setCwd(trimmed);
    setWorkspace(nextWorkspace);
    setPlaceStatus("ready");
  };

  const changeChoice = (value: typeof choice) => {
    draft.choice = value;
    setChoice(value);
  };
  const changeMode = (value: string) => {
    draft.permissionMode = value;
    keepChoice(`new.mode.${mid}`, value || null);
    setMode(value);
  };

  const recentDirectories = useMemo(() => {
    const seen = new Set<string>();
    const out: { path: string; git?: boolean; branch?: string; workspace?: Draft["workspace"] }[] = [];
    const push = (rawPath: string | undefined, extra?: { git?: boolean; branch?: string; workspace?: Draft["workspace"] }) => {
      const p = rawPath?.trim();
      if (!p || !fullPath(p)) return;
      const k = directoryKey(p) ?? p;
      if (seen.has(k)) return;
      seen.add(k);
      out.push({ path: p, ...extra });
    };
    if (cwd) push(cwd, { workspace });
    for (const w of catalogSpaces) {
      // a worktree is where one Agent works, no project to start another in
      if (w.cwd && !startsInDesktopApp({ source: w.source }) && w.workspace_kind !== "worktree" && !repositoryOfTree(w.cwd)) {
        push(w.cwd, {
          git: Boolean(w.branch || w.workspace_kind === "git"),
          branch: w.branch,
          workspace: workspaceTarget(w, draft.owner, manager),
        });
      }
    }
    for (const s of sessionRecents) push(s.path);
    const saved = typeof localStorage !== "undefined" ? localStorage.getItem(`new.cwd.${mid}`) ?? undefined : undefined;
    push(saved);
    push(machine?.home);
    return out.slice(0, 5);
  }, [cwd, workspace, catalogSpaces, sessionRecents, mid, machine?.home, draft.owner, manager]);

  // two folders of one name are told apart by what they are in
  const twice = (path: string) => recentDirectories.filter((d) => folderName(d.path) === folderName(path)).length > 1;

  const send = async (message: Outgoing) => {
    const current = getState().machines.find((m) => m.id === mid);
    if (draft.submitting || draft.owner !== credentialOwner() || !current?.online || (current.manager || defaultManager()) !== manager || blocked) return false;
    const attachments: LocalAttachment[] = [];
    try {
      for (const img of message.images) {
        attachments.push({ ...pickAttachment(base64File(img.name || "image.png", img.mime, img.data), Infinity), image: { mime: img.mime, data: img.data } });
      }
      for (const file of message.localFiles ?? []) {
        attachments.push({ id: uuid(), name: file.name, mime: "application/octet-stream", file, fileTag: true });
      }
      if (cwd.trim()) keepChoice(`new.cwd.${mid}`, cwd.trim());
      keepChoice("new.machine", mid);
      const picks = startPicks({ agent, list: models.list, followed, launcher, model: choice.model, effort: choice.effort });
      const target = launcherStartBehavior(agent, launcher).inline ? { launcher: runs, agentType: agent, inlinePrompt: true } : undefined;
      draft.submitting = true;
      const id = launchAgent({
        machineId: mid, cwd, workspaceId: desktopStart ? undefined : terminalWorkspace?.workspaceId,
        desktopProjectId: desktopStart ? (folderDesktopSource === launcher?.source ? workspace?.workspaceId : undefined) || draft.desktopProjectId : undefined,
        launcher: desktopStart ? runs : picked, ...picks, permissionMode,
        displayLauncher: runs || undefined, displayEngine: runs ? agentId(agent) : undefined,
        displayModel: resolvedStartModel({ model: picks.model, followed, launcher, list: models.list }),
        contextPolicy: context.policy,
        speed: speed.speed,
        launcherDefaultEffort: Boolean(models.list?.supports_start_effort) && Boolean(picked) && !picks.effort || undefined,
        ...target, text: message.text, attachments,
      }, { replace: true });
      takeFolderAgentDraft(draft.id);
      if (draft.onStarted) whenStarted(id, draft.onStarted);
      return true;
    } catch (error) {
      draft.submitting = false;
      releaseAttachments(attachments);
      toast(errorText(error), "error");
      return false;
    }
  };

  const deviceMenu = useMenu();
  const machineLabel = machine?.name || mid || t("newagent.computer");

  const modelControl = (
    <NewAgentModel mid={mid} manager={manager} launchers={launchers} ready={Boolean(currentOptions)}
      onRetry={failed ? retryCatalog : undefined}
      context={context} choice={choice} runs={runs} configured={configured} unavailable={currentOptions?.list.unavailable}
      follow={configured ? { active: !choice.launcher, label: t("newagent.follow_row"), detail: formatFollowDetail(configured, configuredProvider, defaultModels.list, launchers) } : undefined}
      fallback={t("chat-modelpill.default_model")} onChoice={changeChoice}
      onFollow={() => changeChoice({ launcher: "", model: "", effort: "" })}
      onHelp={() => navigate(settingsHref("models", null, false, null, "providers"))}
      onConfigure={() => navigate(settingsHref("models", null, false, null, "providers"))} />
  );
  const permissionControl = modes.options.length > 0 ? (
    <NewAgentMode value={permissionMode ?? modes.initial} modes={modes} onChange={changeMode} />
  ) : null;

  const deviceItems = machines.map((m) => ({
    key: m.id,
    label: m.name || m.id,
    icon: computerIcon(m),
    radio: true,
    checked: m.id === mid,
    disabled: !m.online,
    hint: m.online ? undefined : t("sidebar.offline"),
    onSelect: () => selectMachine(m.id),
  }));

  return (
    <section {...column} className="chat-layout flex h-full min-h-0 min-w-0 flex-col bg-page" data-testid="folder-agent-draft">
      <PageHead><h1 className="min-w-0 flex-1 truncate text-[14px] font-medium text-ink">{t("newagent.title")}</h1></PageHead>

      <div className="flex min-h-0 flex-1 flex-col items-center justify-center overflow-y-auto px-5 py-6">
        <div data-testid="new-session-projects" className="flex w-full max-w-[360px] flex-col gap-2.5">
          <p data-testid="new-session-purpose" className="px-3.5 text-meta text-ink-2">
            {t("newagent.purpose")}<a href={href({ name: "persona" })} onClick={(e) => onLinkClick(e, { name: "persona" })} className="touch-hit text-accent-ink hover:underline">{t("newagent.purpose_main")}</a>
          </p>
          <div className="overflow-hidden rounded-card bg-surface shadow-card divide-y divide-line">
            {recentDirectories.length > 0 && (
              <div className="flex flex-col py-1">
                {recentDirectories.map((item) => {
                  const selected = Boolean(cwd && directoryKey(item.path) === directoryKey(cwd));
                  return (
                    <button
                      key={item.path}
                      type="button"
                      data-recent-folder={item.path}
                      title={item.path}
                      onClick={() => selectFolder(item.path, item.workspace)}
                      className={cx(
                        "flex h-9 w-full items-center gap-2.5 px-3.5 text-left text-meta transition-colors duration-100 hover:bg-hover [@media(pointer:coarse)]:min-h-11",
                        selected ? "font-medium text-ink" : "text-ink-2 hover:text-ink",
                      )}
                    >
                      <Icon name={item.git ? "git" : "folder"} size={14} className="shrink-0 text-ink-3" />
                      <span className="min-w-0 flex-1 truncate">{folderName(item.path)}{twice(item.path) && <span className="ml-2 font-normal text-ink-3">{folderAbove(item.path)}</span>}</span>
                      {selected && <Icon name="check" size={13} className="shrink-0 text-ink-2" />}
                    </button>
                  );
                })}
              </div>
            )}
            <div className="flex flex-col py-1">
              <button
                type="button"
                data-testid="card-choose-folder"
                onClick={() => setFolderDialogOpen(true)}
                className="flex h-9 w-full items-center gap-2 px-3.5 text-left text-label text-ink-2 transition-colors duration-100 hover:bg-hover hover:text-ink [@media(pointer:coarse)]:min-h-11"
              >
                <span className="min-w-0 flex-1 truncate">{t("newagent.choose_folder_more")}</span>
                <Icon name="chevron" size={12} className="shrink-0 text-ink-3" />
              </button>
              {machines.length > 1 && (
                <button
                  type="button"
                  data-testid="card-choose-device"
                  aria-haspopup="menu"
                  aria-expanded={Boolean(deviceMenu.anchor)}
                  onClick={deviceMenu.open}
                  className="flex h-9 w-full items-center gap-2 px-3.5 text-left text-label text-ink-3 transition-colors duration-100 hover:bg-hover hover:text-ink [@media(pointer:coarse)]:min-h-11"
                >
                  <Icon name={computerIcon(machine)} size={13} className="shrink-0 text-ink-3" />
                  <span className="min-w-0 flex-1 truncate">{machineLabel}</span>
                  <Icon name="chevron" size={12} className="shrink-0 text-ink-3" />
                </button>
              )}
            </div>
          </div>
        </div>
      </div>

      <div className="chat-column flex shrink-0 flex-col justify-end gap-1.5 pb-3 max-sm:[:root:not([data-kb])_&]:pb-[max(12px,env(safe-area-inset-bottom))] sm:pb-4 [@media(max-height:500px)]:pb-2">
        <Composer draftKey={draftKey} machineId={mid} agent={agent} autoFocus commands={[]}
          slashTarget={online && hostCurrent && !desktopStart && launcher ? launchSlashTarget(mid, runs, cwd, launcher.harness?.slash_commands === true) : undefined}
          deferredAttachments={draft.attachments} placeholder={t("newagent.prompt_placeholder")}
          mention={{ cwd, self: draftKey, fileManager: manager, files: () => [] }}
          blocked={blocked}
          onSend={send}
          bar={<ComposerBar place={<BarPlace computer={machineLabel} computerMark={computerIcon(machine)} directory={cwd ? projectName({ cwd }) : undefined}
            title={[machineLabel, cwd].filter(Boolean).join("\n")} onComputer={deviceMenu.open} onOpen={() => setFolderDialogOpen(true)} />}>{modelControl}{permissionControl}</ComposerBar>} />
      </div>

      {deviceMenu.anchor && (
        <Menu anchor={deviceMenu.anchor} onClose={deviceMenu.close} align="left" width={240} header={t("newagent.choose_computer")} items={deviceItems} />
      )}
      <Dialog
        open={folderDialogOpen}
        onClose={() => setFolderDialogOpen(false)}
        title={t("newagent.folder")}
        width={520}
        footer={
          <>
            <Button tone="quiet" onClick={() => setFolderDialogOpen(false)}>{t("common.cancel")}</Button>
            <Button tone="primary" disabled={!fullPath(cwd)} onClick={() => setFolderDialogOpen(false)}>{t("common.save")}</Button>
          </>
        }
      >
        {online ? (
          <NewAgentFolder
            open={folderDialogOpen}
            mid={mid}
            home={machine?.home ?? ""}
            scope={`${credentialOwner()}\n${manager}`}
            cwd={cwd}
            picked={folderDialogOpen}
            scratch={false}
            browseStart=""
            sessions={sessionRecents}
            onType={(dir) => selectFolder(dir)}
            onPick={(dir) => {
              selectFolder(dir);
              setFolderDialogOpen(false);
            }}
            onSubmit={() => {
              if (fullPath(cwd)) setFolderDialogOpen(false);
            }}
          />
        ) : (
          <p className="rounded-card bg-inset px-3.5 py-3 text-label text-ink-3 shadow-hairline">{t("newagent.folder_needs_computer")}</p>
        )}
      </Dialog>
    </section>
  );
}
