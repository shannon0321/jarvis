import { useEffect, useEffectEvent, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { credentialOwner, subscribeCredentialOwner } from "../../lib/api";
import { keepChoice, storedValue } from "../../lib/compatibility";
import { useScopedMachines } from "../../lib/current-assistant";
import { projectsFolder } from "../../lib/desktop-start";
import { defaultManager, otherManager, useKnownDefault } from "../../lib/manager-choice";
import type { NewAgentPreset } from "../../lib/new-agent";
import { fullPath, sessionFolders } from "../../lib/new-agent-folders";
import { agentsOn, useFullAgentSessions } from "../../lib/sessions";
import { getState } from "../../lib/store";
import { useWorkspaceCatalog } from "../../lib/workspace-catalog";
import { directoryKey } from "../../lib/workspace-directory";
import type { WorkspaceTarget } from "../../lib/workspace-target";

type PresetFolder = { mid: string; cwd: string };

export function useNewAgentDestination(open: boolean, preset?: NewAgentPreset | null) {
  const machines = useScopedMachines();
  const online = useMemo(() => machines.filter((m) => m.online), [machines]);
  const [mid, setMid] = useState(() => storedValue("new.machine") ?? "");
  const [cwd, setCwd] = useState("");
  const [pickedFor, setPickedFor] = useState<string | null>(null);
  const [newFolderTarget, setNewFolderTarget] = useState<string | null>(null);
  const [workspace, setWorkspace] = useState<WorkspaceTarget | null>(null);
  const presetCwd = useRef<PresetFolder | null>(null);
  const credential = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, credentialOwner);
  const knownDefault = useKnownDefault();
  const machine = machines.find((m) => m.id === mid);
  const manager = machine?.manager || knownDefault || defaultManager();
  const purposeManager = otherManager(machine?.manager);
  const folderOwner = `${credential}\n${manager}\n${mid}`;
  const cwdPicked = pickedFor === folderOwner;
  const targetOnline = online.some((m) => m.id === mid);
  const workspaceCurrent = !workspace || (workspace.owner === credential && workspace.manager === manager
    && workspace.machineId === mid && workspace.cwd === cwd && Boolean(workspace.host.trim() && workspace.workspaceId.trim()));

  const pickCwd = (directory: string) => {
    setCwd(directory);
    setPickedFor(folderOwner);
    setNewFolderTarget(null);
  };

  const pickNewFolder = (directory: string) => {
    const trimmed = directory.trim();
    setCwd(trimmed);
    setPickedFor(folderOwner);
    setNewFolderTarget(trimmed || null);
  };

  const applyPreset = useEffectEvent((initial: NewAgentPreset | null | undefined) => {
    presetCwd.current = null;
    const target = initial?.workspace;
    setWorkspace(target ? {
      ...target,
      owner: target.owner ?? credentialOwner(),
      manager: target.manager ?? (getState().machines.find((m) => m.id === target.machineId)?.manager || defaultManager()),
    } : null);
    let folder: PresetFolder | null = null;
    if (target) folder = { mid: target.machineId, cwd: target.cwd };
    else if (initial?.machineId && initial.cwd !== undefined && online.some((m) => m.id === initial.machineId)) {
      folder = { mid: initial.machineId, cwd: initial.cwd };
    }
    if (!folder) return;
    presetCwd.current = folder;
    setMid(folder.mid);
    pickCwd(folder.cwd);
  });

  useEffect(() => {
    if (open) applyPreset(preset);
  }, [open, preset]);

  useEffect(() => {
    if (open && !workspace && !preset?.workspace && !presetCwd.current && !targetOnline && online[0]) setMid(online[0].id);
  }, [open, online, targetOnline, mid, workspace, preset]);

  useEffect(() => {
    if (!open || !mid) return;
    keepChoice("new.machine", mid);
    const folder = presetCwd.current;
    if (folder?.mid === mid) {
      presetCwd.current = null;
      pickCwd(folder.cwd);
    } else {
      setCwd(storedValue(`new.cwd.${mid}`) ?? "");
      setPickedFor(null);
      setNewFolderTarget(null);
    }
  }, [open, mid, purposeManager]);

  const { sessions } = useFullAgentSessions(open);
  const sessionRecents = useMemo(() => sessionFolders(sessions.filter((s) => s.machine_id === mid)), [sessions, mid]);

  return {
    mid, setMid, machines, machine, targetOnline, manager, purposeManager, credential,
    cwd, cwdPicked, newFolderTarget, pickCwd, pickNewFolder, sessionRecents, workspace, workspaceCurrent,
    useTemporary: () => {
      setPickedFor(null);
      setNewFolderTarget(null);
    },
    clearWorkspace: () => {
      presetCwd.current = null;
      setWorkspace(null);
      setNewFolderTarget(null);
    },
  };
}

type Destination = ReturnType<typeof useNewAgentDestination>;

export function useDesktopDestination(
  open: boolean,
  { mid, machine, manager, purposeManager, credential, cwd, cwdPicked, newFolderTarget, workspace }: Pick<Destination,
    "mid" | "machine" | "manager" | "purposeManager" | "credential" | "cwd" | "cwdPicked" | "newFolderTarget" | "workspace">,
  { desktopStart, launcher, source, agent }: { desktopStart: boolean; launcher: string; source?: string; agent: string },
  preset?: NewAgentPreset | null,
) {
  const catalog = useWorkspaceCatalog(open);
  const [naming, setNaming] = useState(false);
  // A remembered folder is only a browsing hint when starting a desktop app.
  const desktopScratch = desktopStart && (!cwdPicked || !cwd.trim()) && !workspace;
  const presetProject = desktopStart && preset?.machineId === mid && preset.launcher === launcher ? preset.desktopProjectId : undefined;
  const directory = desktopScratch ? "" : cwd.trim();
  const desktopProjectId = useMemo(() => {
    if (!presetProject) return undefined;
    const selected = directoryKey(directory);
    if (!selected) return undefined;
    const roots = catalog.owner === credential && catalog.manager === manager
      ? catalog.workspaces.filter((w) => w.machine_id === mid && w.source === source && w.source_id === presetProject).map((w) => w.cwd)
      : [];
    const inProject = (roots.length ? roots : [preset?.cwd ?? ""]).some((path) => {
      const root = directoryKey(path);
      return root !== null && (selected === root || selected.startsWith(root.endsWith("/") ? root : `${root}/`));
    });
    return inProject ? presetProject : undefined;
  }, [catalog, credential, directory, manager, mid, preset?.cwd, presetProject, source]);

  const browseStart = useMemo(
    () => (desktopStart ? projectsFolder(agentsOn(mid), agent) ?? "" : ""),
    [mid, desktopStart, agent],
  );
  useEffect(() => { setNaming(false); }, [open, mid, desktopStart, purposeManager]);

  const canCreateDir = Boolean(machine?.can_create_dir);
  const createDir = Boolean(canCreateDir && newFolderTarget && !workspace && !desktopScratch && directory === newFolderTarget);
  return {
    browseStart, canCreateDir, createDir, desktopProjectId, desktopScratch, directory, naming, setNaming,
    detached: Boolean(presetProject && !desktopProjectId),
    placeable: Boolean(workspace) || desktopScratch || fullPath(cwd),
  };
}
