import { useCallback, useLayoutEffect, useMemo, useState } from "react";

export interface CameraView { x: number; y: number; zoom: number }

interface GraphStore {
  camera: { view: CameraView; moved: boolean };
  folds: Set<string> | null;
}

const stores = new Map<string, GraphStore>();
const held = new Map<string, number>();
const STORE_CAP = 128;

function createStore(): GraphStore {
  return { camera: { view: { x: 0, y: 0, zoom: 1 }, moved: false }, folds: null };
}

function storeFor(id: string): GraphStore {
  const existing = stores.get(id);
  if (existing) {
    stores.delete(id);
    stores.set(id, existing);
    return existing;
  }
  if (stores.size >= STORE_CAP) {
    for (const key of stores.keys()) {
      if (held.has(key)) continue;
      stores.delete(key);
      break;
    }
  }
  const store = createStore();
  stores.set(id, store);
  return store;
}

/** Resets the graph state between tests. */
export function forgetGraphStores() {
  stores.clear();
}

export function useGraphStore(scope: string, key: string | undefined, defaultFolds: readonly string[] | undefined) {
  const id = key === undefined ? null : `${scope}\u0000${key}`;
  const [instance] = useState(createStore);
  const readStore = useCallback(() => id === null ? instance : storeFor(id), [id, instance]);
  const [personFolds, setPersonFolds] = useState(() => readStore().folds);
  useLayoutEffect(() => {
    if (id === null) return;
    // Only unmounted entries may be evicted, even if several canvases share this key.
    held.set(id, (held.get(id) ?? 0) + 1);
    setPersonFolds(readStore().folds);
    return () => {
      const count = held.get(id);
      if (count && count > 1) held.set(id, count - 1);
      else held.delete(id);
    };
  }, [id, readStore]);

  const folds = useMemo(() => personFolds ?? new Set(defaultFolds), [personFolds, defaultFolds]);
  const toggleFold = useCallback((nodeId: string) => {
    const next = new Set(folds);
    if (next.has(nodeId)) next.delete(nodeId);
    else next.add(nodeId);
    readStore().folds = next;
    setPersonFolds(next);
  }, [folds, readStore]);

  const readCamera = useCallback(() => readStore().camera, [readStore]);
  return { folds, toggleFold, readCamera };
}
