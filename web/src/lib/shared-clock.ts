// One clock for everything that tells the time at the same pace, so that two places never say two ages of one thing.
import { useSyncExternalStore } from "react";

/** A hook that reads the time as it was at the last tick. It ticks every `every` ms while anything reads it. */
export function sharedClock(every: number): () => number {
  let now = Date.now();
  let timer: ReturnType<typeof setInterval> | undefined;
  const listeners = new Set<() => void>();
  const subscribe = (listener: () => void) => {
    listeners.add(listener);
    if (!timer) {
      // the first reader since none: the time it reads is now, not when the last one left
      now = Date.now();
      timer = setInterval(() => {
        now = Date.now();
        for (const l of listeners) l();
      }, every);
    }
    return () => {
      listeners.delete(listener);
      if (listeners.size) return;
      clearInterval(timer);
      timer = undefined;
    };
  };
  const read = () => now;
  return () => useSyncExternalStore(subscribe, read, read);
}
