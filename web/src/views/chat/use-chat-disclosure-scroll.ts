import { useEffect, useRef } from "react";

import { nearEnd, UNFOLD_PAUSE } from "../../lib/disclosure";
import { endGap } from "./chat-scroll-place";

type DisclosureOptions = {
  isFollowing: () => boolean;
  hold: (row: Element) => () => boolean;
  follow: (on: boolean) => void;
  release: () => void;
};

const disclosureAt = (e: Event) =>
  e.target instanceof Element ? e.target.closest<HTMLButtonElement>("button[aria-expanded]:not([aria-haspopup])") : null;

/** Keeps what the reader folds or unfolds where it is, then resumes following if the end is still near. */
export function useChatDisclosureScroll(scroller: HTMLDivElement | null, options: DisclosureOptions) {
  const latest = useRef(options);
  latest.current = options;
  useEffect(() => {
    if (!scroller) return;
    let resume = 0;
    let unfolding: { following: boolean; held: () => boolean; pointer?: number } | undefined;
    const begin = (button: HTMLButtonElement, pointer?: number) => {
      const { isFollowing, hold } = latest.current;
      clearTimeout(resume);
      const following = unfolding?.following ?? isFollowing();
      unfolding = { following, pointer, held: hold(button.closest("[data-disclosure-anchor]") ?? button) };
    };
    const finish = () => {
      clearTimeout(resume);
      resume = window.setTimeout(() => {
        const { following, held } = unfolding!;
        unfolding = undefined;
        if (!following) return;
        // Resume following the next update without scrolling the disclosure the reader just opened.
        latest.current.follow(held() && nearEnd(endGap(scroller)));
      }, UNFOLD_PAUSE);
    };
    const readerMoves = () => {
      clearTimeout(resume);
      latest.current.release();
      if (unfolding?.following) latest.current.follow(false);
      unfolding = undefined;
    };
    const onDown = (e: PointerEvent) => {
      const button = disclosureAt(e);
      if (!button) return readerMoves();
      latest.current.release();
      // Work still arriving must not move a work row from under the pointer before its click.
      if (e.button === 0 && e.pointerType !== "touch" && button.matches("[data-work-group] > button")) begin(button, e.pointerId);
    };
    const onUp = (e: Event) => {
      if (unfolding?.pointer === undefined || (e.type !== "blur" && (e as PointerEvent).pointerId !== unfolding.pointer)) return;
      unfolding.pointer = undefined;
      finish();
    };
    const onClick = (e: MouseEvent) => {
      const button = disclosureAt(e);
      if (!button || !scroller.contains(button)) return;
      begin(button);
      finish();
    };

    scroller.addEventListener("pointerdown", onDown, { passive: true });
    scroller.addEventListener("click", onClick, true);
    for (const ev of ["wheel", "touchstart", "keydown"]) scroller.addEventListener(ev, readerMoves, { passive: true });
    for (const ev of ["pointerup", "pointercancel", "blur"]) window.addEventListener(ev, onUp);
    return () => {
      clearTimeout(resume);
      scroller.removeEventListener("pointerdown", onDown);
      scroller.removeEventListener("click", onClick, true);
      for (const ev of ["wheel", "touchstart", "keydown"]) scroller.removeEventListener(ev, readerMoves);
      for (const ev of ["pointerup", "pointercancel", "blur"]) window.removeEventListener(ev, onUp);
    };
  }, [scroller]);
}
