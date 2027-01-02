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

export interface InitialDescriptors {
  descriptors?: readonly HarnessDescriptor[];
  protocols?: readonly ProtocolSummary[];
  endpoints?: readonly EndpointSpec[];
}

export interface LoadedDescriptors {
  descriptors: readonly HarnessDescriptor[];
  protocols: readonly ProtocolSummary[];
  endpoints: readonly EndpointSpec[];
  loaded: boolean;
  endpointsLoaded: boolean;
  reloadEndpoints: () => void;
}

/** Loads live GET /api/v1/launchers/descriptors and GET /api/v1/provider-endpoints while open.
 *  When a parent (such as ModelsPage) already loaded them, reuses them immediately without flashing or refetching. */
export function useHarnessDescriptors(active: boolean, initial?: InitialDescriptors): LoadedDescriptors {
  const hasInitialDescriptors = Boolean(initial?.descriptors?.length);
  const hasInitialEndpoints = initial?.endpoints !== undefined;

  const [descriptors, setDescriptors] = useState<readonly HarnessDescriptor[]>(
    () => (hasInitialDescriptors ? initial!.descriptors! : FALLBACK_DESCRIPTORS),
  );
  const [protocols, setProtocols] = useState<readonly ProtocolSummary[]>(
    () => (initial?.protocols?.length ? initial.protocols : FALLBACK_PROTOCOLS),
  );
  const [endpoints, setEndpoints] = useState<readonly EndpointSpec[]>(
    () => (hasInitialEndpoints ? initial!.endpoints! : []),
  );
  const [loaded, setLoaded] = useState(hasInitialDescriptors);
  const [endpointsLoaded, setEndpointsLoaded] = useState(hasInitialEndpoints);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    if (!active || hasInitialDescriptors) return;
    const controller = new AbortController();
    void loadLauncherDescriptors(controller.signal).then(
      (payload) => {
        if (controller.signal.aborted) return;
        setDescriptors(payload.descriptors);
        setProtocols(payload.protocols);
        setLoaded(true);
      },
      () => {
        if (!controller.signal.aborted) setLoaded(true);
      },
    );
    return () => controller.abort();
  }, [active, hasInitialDescriptors]);

  useEffect(() => {
    if (!active || (hasInitialEndpoints && tick === 0)) return;
    const controller = new AbortController();
    void listProviderEndpoints(controller.signal).then(
      (list) => {
        if (controller.signal.aborted) return;
        setEndpoints(list);
        setEndpointsLoaded(true);
      },
      () => {
        if (!controller.signal.aborted) setEndpointsLoaded(true);
      },
    );
    return () => controller.abort();
  }, [active, hasInitialEndpoints, tick]);

  const reloadEndpoints = useCallback(() => setTick((n) => n + 1), []);
  return {
    descriptors: hasInitialDescriptors ? initial!.descriptors! : descriptors,
    protocols: initial?.protocols?.length ? initial.protocols : protocols,
    endpoints: hasInitialEndpoints && tick === 0 ? initial!.endpoints! : endpoints,
    loaded: hasInitialDescriptors || loaded,
    endpointsLoaded: hasInitialEndpoints || endpointsLoaded,
    reloadEndpoints,
  };
}
