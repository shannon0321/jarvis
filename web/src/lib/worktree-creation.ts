import { t } from "../i18n";
import { ApiError, credentialOwner, errorText, getToken } from "./api";
import { fingerprint } from "./feed-cache";
import { uuid } from "./format";
import { defaultManager } from "./manager-choice";
import { getState } from "./store";
import { refreshWorkspaceCatalog } from "./workspace-catalog";
import { emitWorktreeRequest, formProblem, suggestedPath, isWorktreeCreated, sendWorktreeCreate, worktreeReceipt, worktreeAdmission,
  type WorktreeTarget, type WorktreeRequest, type WorktreePrepare, type WorktreeCreateBody, type WorktreeCreated } from "./worktree";
import type { WorkspaceTarget } from "./workspace-target";

export interface CreationDraft {
  source: WorktreeTarget;
  branch: string;
  path: string;
  pathEdited: boolean;
  automaticName: boolean;
}
export interface CreationIntent {
  id: string;
  body: WorktreeCreateBody;
  target: WorktreeTarget;
  phase: "sending" | "pending" | "unknown" | "refused" | "created";
  created?: WorktreeCreated;
  error?: string;
}
export interface CreationSnapshot { draft: CreationDraft; intent?: CreationIntent; storageError?: string }
const sessions = new Map<string, WorktreeCreationSession>();
export const sourceKey = (target: WorktreeTarget) => JSON.stringify([target.manager, target.mid, target.host, target.workspaceId]);
export function creationBody(draft: CreationDraft, info: WorktreePrepare): WorktreeCreateBody {
  const { source } = draft;
  if (draft.automaticName && !info.automatic_name) throw new Error(t("worktree-composer.unsupported"));
  const form = { ...draft, path: draft.pathEdited ? draft.path : suggestedPath(info.path, draft.branch) };
  if (!draft.automaticName) { const problem = formProblem(form); if (problem) throw new Error(problem); }
  return { workspace_id: source.workspaceId, ...(source.host ? { kind: source.host } : {}),
    ...(draft.automaticName ? { auto_name: true as const } : { branch: draft.branch.trim(), path: form.path.trim() }) };
}

export function createdWorkspace(intent: CreationIntent): WorkspaceTarget | undefined {
  if (!intent.created) return;
  const { target, created } = intent;
  return { machineId: target.mid, host: target.host || "", workspaceId: created.workspace_id, cwd: created.path,
    label: created.path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() || created.branch, owner: target.owner, manager: target.manager };
}

/** One session outlives its dialog; in-flight completions cannot mutate another draft. */
export class WorktreeCreationSession {
  private snapshot: CreationSnapshot;
  private listeners = new Set<() => void>();
  private sending?: Promise<void>;
  constructor(private key: string, snapshot: CreationSnapshot) { this.snapshot = snapshot; }
  getSnapshot = () => this.snapshot;
  subscribe = (listener: () => void) => { this.listeners.add(listener); return () => { this.listeners.delete(listener); }; };
  private publish(next: CreationSnapshot): boolean {
    try {
      sessionStorage.setItem(this.key, JSON.stringify(next));
      this.snapshot = next;
      this.listeners.forEach((listener) => listener());
      return true;
    } catch {
      this.snapshot = { ...next, storageError: t("worktree-composer.storage_failed") };
      this.listeners.forEach((listener) => listener());
      return false;
    }
  }
  update(patch: Partial<CreationDraft>) {
    if (this.snapshot.intent && this.snapshot.intent.phase !== "refused") return;
    this.publish({ ...this.snapshot, draft: { ...this.snapshot.draft, ...patch } });
  }
  fresh() {
    if (this.snapshot.intent?.phase !== "created") return;
    this.publish({ draft: this.snapshot.draft });
  }
  submit(info?: WorktreePrepare): Promise<void> {
    if (this.sending) return this.sending;
    const { draft } = this.snapshot;
    if (!worktreeAdmission(draft.source)) return Promise.reject(new Error(t("worktree.owner_changed")));
    let intent = this.snapshot.intent;
    if (intent?.phase === "created") return Promise.resolve();
    if (!intent || intent.phase === "refused") {
      if (!info) throw new Error(t("worktree-composer.not_ready"));
      const body = creationBody(draft, info);
      if (!intent || JSON.stringify(body) !== JSON.stringify(intent.body) || sourceKey(intent.target) !== sourceKey(draft.source)) {
        intent = { id: uuid(), body, target: { ...draft.source }, phase: "sending" };
      }
    }
    const current = { ...intent, phase: "sending" as const, error: undefined };
    // Persist before dispatch: even a terminated page must recover the same ID and body.
    const previous = this.snapshot;
    if (!this.publish({ draft, intent: current })) {
      this.snapshot = { ...previous, storageError: t("worktree-composer.storage_failed") };
      this.listeners.forEach((listener) => listener());
      return Promise.resolve();
    }
    this.sending = this.deliver(current, Boolean(this.snapshot.intent && intent.phase !== "sending")).finally(() => { this.sending = undefined; });
    return this.sending;
  }
  private async deliver(intent: CreationIntent, retry: boolean) {
    let next: CreationIntent;
    try {
      if (retry) {
        let state = "";
        try { state = (await worktreeReceipt(intent.target, intent.id)).state; } catch { /* Exact-ID replay remains safe when receipt reads are unavailable. */ }
        if (state === "unknown" || state === "failed") {
          this.publish({ ...this.snapshot, intent: { ...intent, phase: state === "failed" ? "refused" : "unknown" } });
          return;
        }
      }
      const result = await sendWorktreeCreate(intent.target, intent.body, intent.id);
      next = isWorktreeCreated(result) ? { ...intent, phase: "created", created: result }
        : { ...intent, phase: "state" in result && result.state === "pending" ? "pending" : "unknown" };
    } catch (error) {
      let state = "";
      try { state = (await worktreeReceipt(intent.target, intent.id)).state; } catch { /* An unavailable receipt never proves a timeout was refused. */ }
      const refused = state === "failed" || !state && error instanceof ApiError && error.body.delivered === "none";
      next = { ...intent, phase: refused ? "refused" : state === "pending" ? "pending" : "unknown", error: errorText(error) };
    }
    this.publish({ ...this.snapshot, intent: next });
    if (next.phase === "created" && worktreeAdmission(intent.target)) void refreshWorkspaceCatalog();
  }
}

export async function creationSession(request: WorktreeRequest): Promise<WorktreeCreationSession> {
  const owner = credentialOwner();
  const manager = request.target.manager || getState().machines.find((m) => m.id === request.target.mid)?.manager || defaultManager();
  const source: WorktreeTarget = { ...request.target, owner: request.target.owner ?? owner, manager: request.target.manager ?? manager };
  if (!worktreeAdmission(source)) throw new Error(t("worktree.owner_changed"));
  const key = `persona.worktree-create.v1.${fingerprint(getToken())}.${sourceKey(source)}`;
  const cached = sessions.get(`${owner}:${key}`);
  if (cached) return cached;
  let snapshot: CreationSnapshot = { draft: { source, branch: "", path: "", pathEdited: false, automaticName: false } };
  try {
    const raw = sessionStorage.getItem(key);
    if (raw) {
      const saved = JSON.parse(raw) as CreationSnapshot;
      if (!saved.draft?.source?.workspaceId || saved.intent && (!saved.intent.id || !saved.intent.body || !saved.intent.target)) throw new Error();
      saved.draft.source.owner = owner;
      if (saved.intent) { saved.intent.target.owner = owner; if (saved.intent.phase === "sending") saved.intent.phase = "unknown"; }
      snapshot = saved;
    }
  } catch { throw new Error(t("worktree-composer.recovery_failed")); }
  const session = new WorktreeCreationSession(key, snapshot);
  sessions.set(`${owner}:${key}`, session);
  return session;
}

/** Opens the creation dialog on a workspace the catalog lists, bound to the credentials and manager it was read with. */
export function openChildWorktree(source: WorkspaceTarget, options: { changed?: () => void; onCreated?: WorktreeRequest["onCreated"] } = {}) {
  const request: WorktreeRequest = { target: { mid: source.machineId, workspaceId: source.workspaceId, host: source.host,
    label: source.label, cwd: source.cwd, owner: source.owner ?? credentialOwner(),
    manager: source.manager ?? (getState().machines.find((m) => m.id === source.machineId)?.manager || defaultManager()) },
    changed: options.changed ?? (() => {}), onCreated: options.onCreated };
  emitWorktreeRequest(request);
}

