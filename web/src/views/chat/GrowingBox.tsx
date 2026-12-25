import { useCallback, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { exitsPlay } from "../../lib/busy-motion";
import { useLingers } from "../../lib/lingers";
import { cx } from "../../ui/atoms";
import { growth } from "../cockpit/growth";
import { DEPTH } from "../cockpit/motion";

const roomNow = () => `${window.innerWidth}x${window.visualViewport?.height ?? window.innerHeight}`;

/** A box over a message box, under words that are being read: as it comes, changes and goes its height glides, and the words with it
 *  (cockpit/growth.ts). What it is opened with stands. `shape`: what gives it its height, and nothing while there is nothing in it: then
 *  what was in it last goes out with it. */
export function GrowingBox({ shape, className, children, ...data }: { shape: string; className?: string; children: ReactNode } & Record<`data-${string}`, unknown>) {
  const [place] = useState(growth);
  const box = useRef<HTMLDivElement>(null), last = useRef(children), here = shape !== "";
  const lately = useLingers(here, DEPTH.duration);
  const drawn = useCallback((el: HTMLDivElement | null) => {
    box.current = el;
    if (!el || typeof ResizeObserver === "undefined") return;
    let room = roomNow();
    const sizes = new ResizeObserver(() => {
      const was = room;
      room = roomNow();
      // a line in it may go by itself, as an answer's does after a while. What is typed there has its room at once, and so has
      // all of it when the window or a phone's keyboard takes another size
      place.stands(el, room === was && !el.contains(document.activeElement));
    });
    sizes.observe(el);
    return () => { sizes.disconnect(); box.current = null; };
  }, [place]);
  useLayoutEffect(() => { place.begin(!here); }, [place]); // eslint-disable-line react-hooks/exhaustive-deps -- as the chat was opened
  useLayoutEffect(() => {
    if (here) last.current = children;
    place.grow(box.current, shape);
  });
  return (here || lately && exitsPlay()) && (
    <div {...data} ref={drawn} inert={!here || undefined} style={here ? undefined : { height: 0, overflow: "hidden" }}
      className={cx("flex flex-col gap-2 [&.ck-grows]:overflow-hidden [&.ck-grows>*]:shrink-0", className)}>
      {here ? children : last.current}
    </div>
  );
}
