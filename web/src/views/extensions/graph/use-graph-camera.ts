import { useCallback, useLayoutEffect, useRef } from "react";
import { EASE } from "../../../ui/atoms";
import { NODE_H, NODE_W, type CanvasLayout } from "./graph-layout";
import type { CameraView } from "./use-graph-store";

const INSET = 40;
const MIN_ZOOM = 0.25;
const MIN_PREVIEW_ZOOM = 0.01;
const MAX_ZOOM = 2;
export const ZOOM_STEP = 1.25;

function clamp(value: number, min: number, max: number) {
  return Math.min(max, Math.max(min, value));
}

export interface CameraControls {
  panBy(dx: number, dy: number): void;
  zoomAt(factor: number, x: number, y: number): void;
  zoom(factor: number): void;
  fit(): void;
}

interface Camera extends CameraControls {
  focusNode(id: string): void;
  revealNode(id: string): void;
}

interface CameraOptions {
  layout: CanvasLayout;
  selectedId?: string;
  attentionId?: string;
  still: boolean;
  full: boolean;
  readCamera(): { view: CameraView; moved: boolean };
}

export function useGraphCamera({ layout, selectedId, attentionId, still, full, readCamera }: CameraOptions) {
  const stage = useRef<HTMLDivElement>(null);
  const layer = useRef<HTMLDivElement>(null);
  const controls = useRef<Camera | null>(null);
  const currentView = useRef<CameraView>({ x: 0, y: 0, zoom: 1 });
  const stopFocusAnimation = useRef<(() => void) | null>(null);

  useLayoutEffect(() => () => stopFocusAnimation.current?.(), [full, still]);

  useLayoutEffect(() => {
    const area = stage.current;
    const pane = layer.current;
    if (!area || !pane) return;
    const { at, width, height, down, foldGap, origin } = layout;
    const kept = still ? null : readCamera();
    let moved = kept?.moved ?? false;
    if (kept?.moved) currentView.current = kept.view;

    const apply = (view: CameraView) => {
      currentView.current = view;
      pane.style.transform = `translate(${view.x}px, ${view.y}px) scale(${view.zoom})`;
      pane.style.setProperty("--graph-fold-scale", String(Math.max(1, 1 / view.zoom)));
      if (!still) {
        const saved = readCamera();
        saved.view = view;
        saved.moved = moved;
      }
    };

    const clampPan = ({ x, y, zoom }: CameraView, w = area.clientWidth, h = area.clientHeight): CameraView => {
      const cw = width * zoom;
      const ch = height * zoom;
      return {
        zoom,
        x: cw <= w ? (w - cw) / 2 : clamp(x, INSET - cw, w - INSET),
        y: ch <= h ? (h - ch) / 2 : clamp(y, INSET - ch, h - INSET),
      };
    };

    const centeredOn = (id: string, zoom: number, w: number, h: number): CameraView => {
      const [x, y] = at(id);
      return { zoom, x: w / 2 - (x + NODE_W / 2) * zoom, y: h / 2 - (y + NODE_H / 2) * zoom };
    };

    const panBy = (dx: number, dy: number) => {
      const { x, y, zoom } = currentView.current;
      moved = true;
      apply(clampPan({ x: x + dx, y: y + dy, zoom }));
    };

    const zoomAt = (factor: number, cx: number, cy: number) => {
      const view = currentView.current;
      const zoom = clamp(view.zoom * factor, still ? MIN_PREVIEW_ZOOM : MIN_ZOOM, MAX_ZOOM);
      if (zoom === view.zoom) return;
      const ratio = zoom / view.zoom;
      moved = true;
      apply(clampPan({ x: cx - (cx - view.x) * ratio, y: cy - (cy - view.y) * ratio, zoom }));
    };

    const fitScale = (w: number, h: number) => Math.min((w - 2 * INSET) / width, (h - 2 * INSET) / height);
    const fit = () => {
      const w = area.clientWidth;
      const h = area.clientHeight;
      if (!w || !h) return;
      const zoom = clamp(fitScale(w, h), still ? MIN_PREVIEW_ZOOM : MIN_ZOOM, 1);
      if (!still) moved = true;
      apply({ x: (w - width * zoom) / 2, y: (h - height * zoom) / 2, zoom });
    };

    const open = () => {
      const w = area.clientWidth;
      const h = area.clientHeight;
      if (!w || !h) return;
      const scale = fitScale(w, h);
      // Wide graphs open at a readable scale, with selection or a node that needs attention in view.
      const zoom = scale < 0.65 ? 0.75 : clamp(scale, 0.5, 1);
      const focusId = selectedId ?? (scale < 0.65 ? attentionId : undefined);
      const view = focusId
        ? centeredOn(focusId, zoom, w, h)
        : { x: INSET - origin[0] * zoom, y: INSET - origin[1] * zoom, zoom };
      apply(clampPan(view, w, h));
    };

    const focusNode = (id: string) => {
      const w = area.clientWidth;
      const h = area.clientHeight;
      if (!w || !h) return;
      stopFocusAnimation.current?.();
      if (!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) {
        pane.style.transition = `transform 200ms ${EASE}`;
        const clear = () => {
          window.clearTimeout(timer);
          area.removeEventListener("pointerdown", clear, true);
          area.removeEventListener("wheel", clear, true);
          pane.style.transition = "";
          stopFocusAnimation.current = null;
        };
        const timer = window.setTimeout(clear, 240);
        area.addEventListener("pointerdown", clear, { once: true, capture: true });
        area.addEventListener("wheel", clear, { once: true, capture: true });
        stopFocusAnimation.current = clear;
      }
      moved = true;
      apply(clampPan(centeredOn(id, currentView.current.zoom, w, h), w, h));
    };

    const revealNode = (id: string) => {
      const w = area.clientWidth;
      const h = area.clientHeight;
      if (!w || !h) return;
      const view = currentView.current;
      const { zoom } = view;
      const [x, y] = at(id);
      const sx = view.x + x * zoom;
      const sy = view.y + y * zoom;
      // The fold control lies beyond the node and counters the layer's zoom.
      const reach = (foldGap * zoom / 2 + 24) * Math.max(1, 1 / zoom);
      const right = w - 12 - (down ? 0 : reach) - NODE_W * zoom;
      const bottom = h - 12 - (down ? reach : 0) - NODE_H * zoom;
      const dx = sx < 12 ? 12 - sx : Math.min(0, right - sx);
      const dy = sy < 12 ? 12 - sy : Math.min(0, bottom - sy);
      // Keyboard focus may shift the view without opting out of automatic fitting.
      if (dx || dy) apply({ x: view.x + dx, y: view.y + dy, zoom });
    };

    const settle = () => {
      if (still) fit();
      else if (moved) apply(clampPan(currentView.current));
      else open();
    };
    controls.current = {
      panBy, zoomAt, fit, focusNode, revealNode,
      zoom: (factor) => zoomAt(factor, area.clientWidth / 2, area.clientHeight / 2),
    };
    settle();
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(settle);
    observer?.observe(area);
    return () => {
      observer?.disconnect();
      controls.current = null;
    };
  }, [layout, selectedId, attentionId, still, full, readCamera]);

  const focusNode = useCallback((id: string) => controls.current?.focusNode(id), []);
  const revealNode = useCallback((id: string) => controls.current?.revealNode(id), []);
  return { stage, layer, controls, focusNode, revealNode };
}
