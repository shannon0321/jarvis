import { useCallback, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { credentialOwner, getToken, subscribeCredentialOwner } from "../../../lib/api";
import { onManagerChoice, shownManager, useShownManager } from "../../../lib/manager-choice";
import type { FileCredential } from "../../../lib/file-ops";

/** A row the actions are about. */
export interface OpTarget {
  path: string;
  name: string;
  dir: boolean;
}

export interface WorkspaceOwner {
  credential: FileCredential;
  manager: string;
  mid: string;
  cwd: string;
}

export interface MutationOwner {
  workspaceOwner: WorkspaceOwner;
  path: string;
}

/** A workspace owns admitted remote writes. Its current path owns interactive writes. */
export function useFileOpsScope(mid: string, cwd: string, path: string, workspace: string) {
  const owner = useSyncExternalStore(subscribeCredentialOwner, credentialOwner);
  const manager = useShownManager();
  const [managerRevision, setManagerRevision] = useState(0);
  const lastManager = useRef(manager);
  const workspaceOwner = useMemo<WorkspaceOwner>(() => ({ credential: { owner, token: getToken() }, manager, mid, cwd }), [owner, manager, managerRevision, mid, cwd, workspace]);
  const mutationOwner = useMemo<MutationOwner>(() => ({ workspaceOwner, path }), [workspaceOwner, path]);
  const liveWorkspace = useRef<WorkspaceOwner | null>(workspaceOwner);
  const liveOwner = useRef<MutationOwner | null>(mutationOwner);
  useLayoutEffect(() => {
    liveWorkspace.current = workspaceOwner;
    return () => { if (liveWorkspace.current === workspaceOwner) liveWorkspace.current = null; };
  }, [workspaceOwner]);
  useLayoutEffect(() => {
    liveOwner.current = mutationOwner;
    return () => { if (liveOwner.current === mutationOwner) liveOwner.current = null; };
  }, [mutationOwner]);
  useLayoutEffect(() => onManagerChoice(() => {
    const nextManager = shownManager();
    if (lastManager.current === nextManager) return;
    lastManager.current = nextManager;
    liveWorkspace.current = null;
    liveOwner.current = null;
    setManagerRevision((revision) => revision + 1);
  }), []);
  const currentWorkspace = useCallback((candidate: WorkspaceOwner) => liveWorkspace.current === candidate
    && candidate.credential.owner === credentialOwner() && Boolean(candidate.credential.token)
    && candidate.credential.token === getToken() && candidate.manager === shownManager(), []);
  const currentOwner = useCallback((candidate: MutationOwner) => liveOwner.current === candidate && currentWorkspace(candidate.workspaceOwner), [currentWorkspace]);
  const visiblePath = useCallback((candidate: MutationOwner) =>
    currentWorkspace(candidate.workspaceOwner) && liveOwner.current?.path === candidate.path, [currentWorkspace]);
  return { workspaceOwner, mutationOwner, currentWorkspace, currentOwner, visiblePath };
}
