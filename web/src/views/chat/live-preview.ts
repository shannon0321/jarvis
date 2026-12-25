import { useSyncExternalStore } from "react";
import type { LiveTextPhase } from "../../lib/types";

export interface LiveTextSource {
  phase?: LiveTextPhase;
  subscribe(listener: () => void): () => void;
  getSnapshot(): string;
}

/** One visible preview. Text can grow independently of the transcript; its owner retires it with the row update. */
export function createLiveTextSource(initial: string, phase?: LiveTextPhase) {
  let text = initial;
  const listeners = new Set<() => void>();
  return {
    phase,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    getSnapshot: () => text,
    publish(next: string) {
      if (text === next) return;
      text = next;
      listeners.forEach(listener => listener());
    },
  };
}

const subscribeInactive = () => () => {};
const inactiveText = () => undefined;

export function useLiveText(source?: LiveTextSource | null): string | undefined {
  const subscribe = source?.subscribe ?? subscribeInactive;
  const getSnapshot = source?.getSnapshot ?? inactiveText;
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}
