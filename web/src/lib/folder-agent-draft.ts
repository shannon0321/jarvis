import { credentialOwner, onCredentialChange } from "./api";
import { storeDraft, type DraftImage } from "./drafts";
import { baseName, uuid } from "./format";
import { addContext } from "./links";
import { defaultManager } from "./manager-choice";
import { presetPrompt, type NewAgentPreset, type WorkspaceTarget } from "./new-agent";
import { startFolder } from "./new-agent-folders";
import type { ModelChoice } from "./new-agent-panel";
import { navigate } from "./router";
import { agentsOn } from "./sessions";
import { getState } from "./store";

export interface FolderAgentDraft {
  id: string;
  key: string;
  machine: string;
  manager: string;
  owner: string;
  cwd: string;
  label: string;
  spaceId?: string;
  workspace?: WorkspaceTarget;
  desktopProjectId?: string;
  attachments: { images: DraftImage[] };
  choice: ModelChoice;
  permissionMode: string;
  onStarted?: NewAgentPreset["onStarted"];
  submitting: boolean;
}

const drafts = new Map<string, FolderAgentDraft>();
onCredentialChange(() => drafts.clear());

export function folderAgentDraft(id: string): FolderAgentDraft | undefined {
  const draft = drafts.get(id);
  return draft?.owner === credentialOwner() ? draft : undefined;
}

export function takeFolderAgentDraft(id: string) {
  drafts.delete(id);
}

/** Open or reuse a full-page New Session draft on the best available computer and recent folder. */
export function openNewSessionDraft(): boolean {
  const state = getState();
  const machines = state.machines;
  const online = machines.filter((m) => m.online);
  const rememberedMid = typeof localStorage !== "undefined" ? localStorage.getItem("new.machine") ?? "" : "";
  const selected = online.find((m) => m.id === rememberedMid) ?? online[0] ?? machines.find((m) => m.id === rememberedMid) ?? machines[0];
  if (!selected) return false;
  const machine = selected.id;
  const manager = selected.manager || defaultManager();
  const owner = credentialOwner();
  const cwd = startFolder(typeof localStorage !== "undefined" ? localStorage.getItem(`new.cwd.${machine}`) : null, agentsOn(machine), selected.home);
  const key = JSON.stringify([owner, manager, machine, cwd, "new-session"]);
  const existing = [...drafts.values()].find((d) => d.key === key && !d.submitting);
  if (existing) {
    navigate({ name: "agent-draft", id: existing.id });
    return true;
  }
  const id = uuid();
  const draft: FolderAgentDraft = {
    id,
    key,
    machine,
    manager,
    owner,
    cwd,
    label: cwd ? baseName(cwd) || cwd : "",
    attachments: { images: [] },
    choice: { launcher: "", model: "", effort: "" },
    permissionMode: typeof localStorage !== "undefined" ? localStorage.getItem(`new.mode.${machine}`) ?? "" : "",
    submitting: false,
  };
  drafts.set(id, draft);
  navigate({ name: "agent-draft", id });
  return true;
}

/** Open a local draft only when the source already identifies the agent's computer and folder. */
export function openFolderAgentDraft(preset: NewAgentPreset): boolean {
  const workspace = preset.workspace;
  const machine = workspace?.machineId || preset.machineId;
  const cwd = (workspace?.cwd || preset.cwd || "").trim();
  if (!machine || !cwd) return false;
  const selected = getState().machines.find((m) => m.id === machine);
  if (!selected) return false;
  const manager = workspace?.manager || selected.manager || defaultManager();
  const owner = workspace?.owner || credentialOwner();
  if (owner !== credentialOwner()) return false;
  const key = JSON.stringify([owner, manager, machine, cwd, workspace?.host, workspace?.workspaceId, preset.spaceId, preset.desktopProjectId, preset.launcher]);
  const seeded = preset.prompt || preset.forwards?.length || preset.images?.length || preset.onStarted;
  const existing = seeded ? undefined : [...drafts.values()].find((d) => d.key === key && !d.submitting);
  if (existing) {
    navigate({ name: "agent-draft", id: existing.id });
    return true;
  }
  const id = uuid();
  const draft = {
    id, key, machine, manager, owner, cwd, label: workspace?.label || baseName(cwd) || cwd,
    spaceId: preset.spaceId, workspace, desktopProjectId: preset.desktopProjectId,
    attachments: { images: [...(preset.images ?? [])] },
    choice: { launcher: preset.launcher || "", model: "", effort: "" },
    permissionMode: localStorage.getItem(`new.mode.${machine}`) ?? "",
    onStarted: preset.onStarted, submitting: false,
  };
  drafts.set(id, draft);
  if (preset.prompt) storeDraft(`agent-draft/${id}`, presetPrompt(preset.prompt, ""));
  for (const ref of preset.forwards ?? []) addContext(`agent-draft/${id}`, ref);
  navigate({ name: "agent-draft", id });
  return true;
}
