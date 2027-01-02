import { useCallback, useEffect, useState } from "react";
import {
  FALLBACK_DESCRIPTORS,
  FALLBACK_PROTOCOLS,
  listProviderEndpoints,
  loadLauncherDescriptors,
  type EndpointSpec,
  type HarnessDescriptor,
  type ProtocolSummary,
} from "../../lib/harness-descriptors";

export interface LoadedDescriptors {
  descriptors: readonly HarnessDescriptor[];
  protocols: readonly ProtocolSummary[];
  endpoints: readonly EndpointSpec[];
  loaded: boolean;
  reloadEndpoints: () => void;
}

/** Loads live GET /api/v1/launchers/descriptors and GET /api/v1/provider-endpoints while open.
 *  Falls back gracefully to FALLBACK_DESCRIPTORS while loading or on hubs predating Model A. */
export function useHarnessDescriptors(active: boolean): LoadedDescriptors {
  const [descriptors, setDescriptors] = useState<readonly HarnessDescriptor[]>(FALLBACK_DESCRIPTORS);
  const [protocols, setProtocols] = useState<readonly ProtocolSummary[]>(FALLBACK_PROTOCOLS);
  const [endpoints, setEndpoints] = useState<readonly EndpointSpec[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    void loadLauncherDescriptors(controller.signal).then(
      (payload) => {
        if (controller.signal.aborted) return;
        setDescriptors(payload.descriptors);
        setProtocols(payload.protocols);
        setLoaded(true);
      },
      () => {},
    );
    return () => controller.abort();
  }, [active]);

  useEffect(() => {
    if (!active) return;
    const controller = new AbortController();
    void listProviderEndpoints(controller.signal).then(
      (list) => {
        if (!controller.signal.aborted) setEndpoints(list);
      },
      () => {},
    );
    return () => controller.abort();
  }, [active, tick]);

  const reloadEndpoints = useCallback(() => setTick((n) => n + 1), []);
  return { descriptors, protocols, endpoints, loaded, reloadEndpoints };
}
