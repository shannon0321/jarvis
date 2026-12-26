import { useEffect, useRef } from "react";
import { extIdOf } from "../../../lib/extension-api";
import { isResumed } from "../../../lib/reconnect";
import { onHubEvent } from "../../../lib/store";

/**
 * Draws again while the view is on screen: `delay` ms after it was last drawn, never while the
 * page is hidden; coming back after the delay draws at once.
 */
export function useRefresh(delay: number, drawnAt: number, draw: () => void) {
  const drawRef = useRef(draw);
  drawRef.current = draw;
  useEffect(() => {
    if (!delay || !drawnAt) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const arm = () => {
      clearTimeout(timer);
      if (document.visibilityState !== "visible") return;
      const left = drawnAt + delay - Date.now();
      if (left <= 0) drawRef.current();
      else timer = setTimeout(() => drawRef.current(), left);
    };
    arm();
    document.addEventListener("visibilitychange", arm);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", arm);
    };
  }, [delay, drawnAt]);
}

/**
 * extension_ui {invalidate} for this extension (and this ui, or all of its): `draw` now when the page is visible, else
 * once it is visible again. At most once a second.
 */
export function useInvalidate(extension: string, ui: string, draw: () => void, skipHello?: () => boolean) {
  const drawRef = useRef(draw);
  drawRef.current = draw;
  const skipHelloRef = useRef(skipHello);
  skipHelloRef.current = skipHello;
  useEffect(() => {
    let dirty = false;
    let last = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const fire = () => {
      dirty = false;
      last = Date.now();
      drawRef.current();
    };
    const now = () => {
      if (document.visibilityState !== "visible") {
        dirty = true;
        return;
      }
      const wait = last + 1000 - Date.now();
      clearTimeout(timer);
      if (wait <= 0) fire();
      else timer = setTimeout(fire, wait);
    };
    const off = onHubEvent("extension_ui", (msg) => {
      if (msg.invalidate !== true || extIdOf(msg) !== extension) return;
      const id = typeof msg.id === "string" ? msg.id : "";
      if (id && id !== ui) return;
      now();
    });
    // a reconnect the hub could not resume: an invalidate missed meanwhile is not replayed (#4954)
    const offHello = onHubEvent("hello", (msg) => !isResumed(msg) && !skipHelloRef.current?.() && now());
    const shown = () => {
      if (dirty && document.visibilityState === "visible") now();
    };
    document.addEventListener("visibilitychange", shown);
    return () => {
      off();
      offHello();
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", shown);
    };
  }, [extension, ui]);
}
