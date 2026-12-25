import { useLayoutEffect, type RefObject } from "react";
import { ZOOM_STEP, type CameraControls } from "./use-graph-camera";

interface Point { x: number; y: number }

const KEY_PAN = new Map<string, [number, number]>([
  ["ArrowLeft", [48, 0]], ["ArrowRight", [-48, 0]], ["ArrowUp", [0, 48]], ["ArrowDown", [0, -48]],
]);

function gesture(points: Map<number, Point>) {
  const [a, b] = points.values();
  // Called only after checking that the moving pointer belongs to this gesture.
  return b
    ? { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2, distance: Math.hypot(a.x - b.x, a.y - b.y) }
    : { ...a, distance: 0 };
}

function controlAt(target: EventTarget | null) {
  return target instanceof Element ? target.closest("button, a, input, select, textarea") : null;
}

export function useGraphInput(
  stage: RefObject<HTMLDivElement | null>,
  controls: RefObject<CameraControls | null>,
  full: boolean,
  still: boolean,
) {
  useLayoutEffect(() => {
    const area = stage.current;
    if (!area || still) return;

    // Gestures belong to the stage element. Redraws update the camera without replacing active pointers.
    const points = new Map<number, Point>();
    let swallowed: Element | null = null;
    let releaseClick = 0;
    const stopClick = (e: Event) => e.stopPropagation();
    const dropSwallow = () => {
      window.clearTimeout(releaseClick);
      swallowed?.removeEventListener("click", stopClick, true);
      swallowed = null;
    };
    const local = (e: PointerEvent | WheelEvent): Point => {
      const rect = area.getBoundingClientRect();
      return { x: e.clientX - rect.left, y: e.clientY - rect.top };
    };

    const wheel = (e: WheelEvent) => {
      e.preventDefault();
      const unit = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? area.clientHeight : 1;
      if (e.ctrlKey || e.metaKey) {
        const { x, y } = local(e);
        const delta = Math.min(1, Math.max(-1, -e.deltaY * unit * 0.004));
        controls.current?.zoomAt(Math.exp(delta), x, y);
      } else {
        controls.current?.panBy(-e.deltaX * unit, -e.deltaY * unit);
      }
    };

    const down = (e: PointerEvent) => {
      if (e.button !== 0 || points.size >= 2) return;
      if (swallowed && controlAt(e.target) === swallowed) dropSwallow();
      points.set(e.pointerId, local(e));
    };
    const move = (e: PointerEvent) => {
      const previous = points.get(e.pointerId);
      if (!previous) return;
      const next = local(e);
      const control = controlAt(e.target);
      if (!area.hasPointerCapture(e.pointerId)) {
        // A control keeps its press until the pointer moves far enough to drag.
        if (control && Math.hypot(next.x - previous.x, next.y - previous.y) < 4) return;
        area.setPointerCapture(e.pointerId);
        if (control) {
          dropSwallow();
          control.addEventListener("click", stopClick, { capture: true, once: true });
          swallowed = control;
        }
      }
      const before = gesture(points);
      points.set(e.pointerId, next);
      const after = gesture(points);
      if (before.distance > 0 && after.distance > 0) {
        controls.current?.zoomAt(after.distance / before.distance, before.x, before.y);
      }
      controls.current?.panBy(after.x - before.x, after.y - before.y);
    };
    const end = (e: PointerEvent) => {
      points.delete(e.pointerId);
      // Let the click from pointerup finish before removing its capture listener.
      if (swallowed) {
        window.clearTimeout(releaseClick);
        releaseClick = window.setTimeout(dropSwallow, 0);
      }
    };

    const keydown = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || e.target !== area) return;
      const pan = KEY_PAN.get(e.key);
      if (pan) controls.current?.panBy(...pan);
      else if (e.key === "+" || e.key === "=") controls.current?.zoom(ZOOM_STEP);
      else if (e.key === "-" || e.key === "_") controls.current?.zoom(1 / ZOOM_STEP);
      else if (e.key === "0") controls.current?.fit();
      else return;
      e.preventDefault();
    };

    area.addEventListener("wheel", wheel, { passive: false });
    area.addEventListener("pointerdown", down);
    // A drag continues when the pointer crosses into the outline or inspector.
    document.addEventListener("pointermove", move);
    document.addEventListener("pointerup", end);
    document.addEventListener("pointercancel", end);
    area.addEventListener("lostpointercapture", end);
    area.addEventListener("keydown", keydown);
    return () => {
      dropSwallow();
      area.removeEventListener("wheel", wheel);
      area.removeEventListener("pointerdown", down);
      document.removeEventListener("pointermove", move);
      document.removeEventListener("pointerup", end);
      document.removeEventListener("pointercancel", end);
      area.removeEventListener("lostpointercapture", end);
      area.removeEventListener("keydown", keydown);
    };
  }, [stage, controls, full, still]);
}
