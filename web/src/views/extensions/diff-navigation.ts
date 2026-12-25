import { useEffect, useRef, type RefObject } from "react";
import { nextOf, type Spot } from "../../lib/code-review";
import { scrollBehavior } from "../../ui/stream/motion";

type FileCommand = "viewed" | "fold" | "comment";

/** Scrolls to an element, under the sticky file head (straight there under reduced motion). */
export function goTo(el: Element | undefined) {
  el?.scrollIntoView({ behavior: scrollBehavior(), block: "start" });
}

/** The elements of a kind on the page, and the one after or before the top of the screen. */
export function step(selector: string, forward: boolean): Element | undefined {
  const els = [...document.querySelectorAll(selector)];
  const i = nextOf(els.map((e) => e.getBoundingClientRect().top), 72, forward);
  return i < 0 ? undefined : els[i];
}

/** The diff at the top of the screen (the last whose head has passed it), else the first. */
export function currentDiff(): HTMLElement | undefined {
  const els = [...document.querySelectorAll<HTMLElement>("[data-diff-path]")];
  let at = els[0];
  for (const e of els) if (e.getBoundingClientRect().top <= 80) at = e;
  return at;
}

export function tellDiff(el: Element | undefined, command: FileCommand) {
  el?.dispatchEvent(new CustomEvent("review", { detail: command }));
}

export function useFileCommand(root: RefObject<HTMLDivElement | null>, handle: (command: FileCommand) => void) {
  const latest = useRef(handle);
  latest.current = handle;
  useEffect(() => {
    const el = root.current;
    const onReview = (event: Event) => {
      if (!(event instanceof CustomEvent)) return;
      const command: unknown = event.detail;
      if (command === "viewed" || command === "fold" || command === "comment") latest.current(command);
    };
    el?.addEventListener("review", onReview);
    return () => el?.removeEventListener("review", onReview);
  }, [root]);
}

export function spotInView(root: HTMLElement): Spot | undefined {
  const numbers = [...root.querySelectorAll<HTMLElement>("[data-ln]")];
  const el = numbers.find((number) => number.getBoundingClientRect().top >= 80) ?? numbers[0];
  const side = el?.dataset.ln;
  const line = Number(el?.dataset.n);
  if ((side === "old" || side === "new") && Number.isInteger(line)) return { side, line };
}
