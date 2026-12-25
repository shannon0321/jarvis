// Pictures of the chat that could not be read, by address. One picture can stand in two places, the call that read it
// and the strip under its turn: both say the same, and Retry in one of them asks for both.
import { useSyncExternalStore } from "react";

export interface PictureFault {
  /** `gone`: there is no such file any more. `unreadable`: anything else, its computer away included. */
  why: "gone" | "unreadable";
  /** It is being asked for again. */
  asking?: boolean;
}

let faults: ReadonlyMap<string, PictureFault> = new Map();
const listeners = new Set<() => void>();

function put(src: string, fault: PictureFault | undefined) {
  const next = new Map(faults);
  if (fault) next.set(src, fault);
  else next.delete(src);
  faults = next;
  listeners.forEach((tell) => tell());
}

/** Why `src` cannot be read, undefined when it can: an <img> says only that it failed. */
async function ask(src: string): Promise<PictureFault | undefined> {
  const answer = await fetch(src).catch(() => undefined);
  return answer?.ok ? undefined : { why: answer?.status === 404 ? "gone" : "unreadable" };
}

/** An <img> could not draw `src`. One that arrives and still is not drawn is no picture this browser knows. */
export async function pictureFailed(src: string): Promise<void> {
  put(src, (await ask(src)) ?? { why: "unreadable" });
}

export async function retryPicture(src: string): Promise<void> {
  put(src, { why: "unreadable", ...faults.get(src), asking: true });
  put(src, await ask(src));
}

const subscribe = (tell: () => void) => {
  listeners.add(tell);
  return () => void listeners.delete(tell);
};

const now = () => faults;
export const usePictureFaults = () => useSyncExternalStore(subscribe, now, now); // the third: static rendering (tests)
