import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText, isAbort } from "../../lib/api";
import {
  listMachineFileRoots,
  listMachineFiles,
  type MachineFileListResponse,
  type MachineFileRoot,
} from "../../lib/machine-files-api";

export function useMachineFileDirectory(mid: string) {
  const [roots, setRoots] = useState<MachineFileRoot[]>([]);
  const [dir, setDir] = useState<MachineFileListResponse | null>(null);
  const [pathInput, setPathInput] = useState("~");
  const [filter, setFilter] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const request = useRef<AbortController | null>(null);
  const path = useRef({ listed: "", requested: "" });

  const load = useCallback(async (target: string) => {
    request.current?.abort();
    const controller = new AbortController();
    const { signal } = controller;
    request.current = controller;
    path.current.requested = target;
    setLoading(true);
    setError("");
    try {
      const listing = await listMachineFiles(mid, target, signal);
      if (signal.aborted) return;
      path.current = { listed: listing.path, requested: listing.path };
      setDir(listing);
      setPathInput(listing.path);
      setFilter("");
    } catch (error) {
      if (signal.aborted || isAbort(error)) return;
      path.current.requested = path.current.listed;
      setError(t("machines-files.load_error", { error: errorText(error) }));
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, [mid]);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    async function loadRoots() {
      let start = "~";
      try {
        const result = await listMachineFileRoots(mid, signal);
        if (signal.aborted) return;
        const list = result.roots ?? [];
        setRoots(list);
        start = result.home || list[0]?.path || start;
      } catch (error) {
        if (signal.aborted || isAbort(error)) return;
      }
      // An explicit path entered while the shortcuts are loading takes precedence.
      if (!request.current) void load(start);
    }
    void loadRoots();
    return () => controller.abort();
  }, [load, mid]);

  useLayoutEffect(() => () => {
    request.current?.abort();
    request.current = null;
    path.current = { listed: "", requested: "" };
  }, []);

  const isCurrent = (target: string) => target === path.current.listed && target === path.current.requested;
  return { roots, dir, pathInput, setPathInput, filter, setFilter, loading, error, setError, notice, setNotice, load, isCurrent };
}
