import { useEffect, useRef, useState } from "react";
import { api, enc, errorText, isAbort } from "../../../lib/api";
import type { FsListing } from "../../../lib/files";
import type { WorkspaceOwner } from "./use-file-ops-scope";

type FolderListing =
  | { at: string; kind: "ready"; dirs: string[] }
  | { at: string; kind: "error"; error: string };

export function useFileTargetFolders(owner: WorkspaceOwner, at: string, current: () => boolean) {
  const [listing, setListing] = useState<FolderListing | null>(null);
  const currentRef = useRef(current);
  currentRef.current = current;

  useEffect(() => {
    if (!at || !currentRef.current()) return;
    const ac = new AbortController();
    const isCurrent = () => !ac.signal.aborted && currentRef.current();
    setListing(null);
    const { mid, cwd, credential } = owner;

    api<FsListing>(`/machines/${enc(mid)}/fs?path=${enc(at)}&cwd=${enc(cwd)}`, {
      signal: ac.signal,
      token: credential.token,
      tokenOwner: credential.owner,
      isAuthContextCurrent: isCurrent,
    }).then(({ entries }) => {
      if (!isCurrent()) return;
      const dirs = entries.filter((entry) => entry.dir && !entry.name.startsWith(".")).map((entry) => entry.name);
      setListing({ at, kind: "ready", dirs });
    }).catch((error) => {
      if (isCurrent() && !isAbort(error)) setListing({ at, kind: "error", error: errorText(error) });
    });

    return () => ac.abort();
  }, [owner, at]);

  return listing?.at === at ? listing : null;
}
