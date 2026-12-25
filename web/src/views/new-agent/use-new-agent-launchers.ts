import { useEffect, useEffectEvent, useRef, useState } from "react";
import { ApiError, errorText } from "../../lib/api";
import { machineLaunchers } from "../../lib/launcher-models";
import { modelPurpose, modelSummary } from "../../lib/model-config";
import { resolveFollowBinding } from "../../lib/new-agent-follow";
import { namesFromProviders } from "../../lib/provider-names";

async function readLaunchers(mid: string, manager: string | undefined, signal: AbortSignal) {
  const [result, config] = await Promise.all([
    machineLaunchers(mid, { manager, signal }),
    modelPurpose("agent.new", manager).catch((error: unknown) => {
      if (error instanceof ApiError && error.status === 404) return null;
      throw error;
    }),
  ]);
  const unified = config !== null || Boolean(result.default);
  return {
    launchers: result.launchers ?? [],
    skipped: result.unavailable ?? [],
    unified,
    configured: unified ? resolveFollowBinding(result.default, config ? (config.purpose.effective ?? {}) : null) : null,
    modelDefault: config ? modelSummary(config.purpose, config.providers) : "",
    providerNames: config ? namesFromProviders(config.providers) : [],
  };
}

export type LaunchCatalog = Awaited<ReturnType<typeof readLaunchers>>;

const emptyCatalog: LaunchCatalog = {
  launchers: [], skipped: [], unified: true, configured: null, modelDefault: "", providerNames: [],
};

type ReadState =
  | { status: "idle" | "loading" }
  | { status: "ready"; mid: string }
  | { status: "failed"; mid: string; reason: string };

export function useNewAgentLaunchers(
  open: boolean,
  mid: string,
  manager: string | undefined,
  prepareSelection: () => (catalog: LaunchCatalog) => void,
) {
  const [catalog, setCatalog] = useState(emptyCatalog);
  const [state, setState] = useState<ReadState>({ status: "idle" });
  const retryRead = useRef<(() => void) | null>(null);
  const prepare = useEffectEvent(prepareSelection);

  useEffect(() => {
    if (!open || !mid) return;
    // A retry keeps the selection carried into this target. A different target prepares its own selection.
    const restoreSelection = prepare();
    setCatalog((previous) => ({ ...emptyCatalog, unified: previous.unified }));
    let controller: AbortController;
    const read = async (signal: AbortSignal) => {
      setState({ status: "loading" });
      try {
        const result = await readLaunchers(mid, manager, signal);
        if (signal.aborted) return;
        restoreSelection(result);
        setCatalog(result);
        setState({ status: "ready", mid });
      } catch (error) {
        if (!signal.aborted) setState({ status: "failed", mid, reason: errorText(error) });
      }
    };
    const restart = () => {
      controller = new AbortController();
      void read(controller.signal);
    };
    restart();
    retryRead.current = () => {
      controller.abort();
      restart();
    };
    return () => {
      controller.abort();
      retryRead.current = null;
      setState({ status: "idle" });
    };
  }, [open, mid, manager]);

  return {
    ...catalog,
    loading: state.status === "loading",
    // With no target, the empty picker can still open its model settings link.
    ready: state.status === "ready" ? state.mid === mid : state.status === "idle" && !mid,
    failure: state.status === "failed" && state.mid === mid ? state.reason : "",
    retry: () => retryRead.current?.(),
  };
}
