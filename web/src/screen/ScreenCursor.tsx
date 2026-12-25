import { useEffect, useLayoutEffect, useRef } from "react";
import type { Point, ScreenRFB, SentPointer, Shape } from "./rfb-cursor";
import { SystemCursorFrames, systemPointOnFramebuffer, type SystemPoint } from "./system-cursor";

/** In CSS pixels relative to the overlay, including letterboxing and display crops. */
export function cursorPlacement(point: Point, canvas: HTMLCanvasElement, host: HTMLElement) {
  if (point.x < 0 || point.y < 0 || point.x >= canvas.width || point.y >= canvas.height) return null;
  const picture = canvas.getBoundingClientRect(), layer = host.getBoundingClientRect();
  const sx = picture.width / canvas.width, sy = picture.height / canvas.height;
  if (!(sx > 0 && sy > 0)) return null;
  return { x: picture.left - layer.left + point.x * sx, y: picture.top - layer.top + point.y * sy, sx, sy };
}

const ACTIVE_BUTTONS = 0b111 | 0x7f80; // Wheel bits are scrolls, including noVNC's touch swipes.
const FEEDBACK_MS = 400;

/** Draw the reported hotspot and briefly mark the exact point sent on a press, drag or touch tap. */
export function ScreenCursor({ rfb, canvas, control, video, display, source }: {
  rfb: ScreenRFB; canvas: HTMLCanvasElement; control: boolean; video: boolean; display: string | undefined; source?: string;
}) {
  const host = useRef<HTMLDivElement>(null);
  const remote = useRef<HTMLDivElement>(null);
  const picture = useRef<HTMLCanvasElement>(null);
  const feedback = useRef<HTMLSpanElement>(null);
  const system = useRef<SystemPoint | null>(null);
  const redraw = useRef<(() => void) | null>(null);
  useEffect(() => {
    if (!source) return;
    let socket: WebSocket;
    let retry: ReturnType<typeof setTimeout> | undefined;
    const update = (sample: SystemPoint | null) => {
      system.current = sample;
      redraw.current?.();
    };
    const connect = (attempt: number) => {
      socket = new WebSocket(source);
      socket.binaryType = "arraybuffer";
      const frames = new SystemCursorFrames();
      socket.onmessage = (event: MessageEvent<unknown>) => {
        if (!(event.data instanceof ArrayBuffer)) return;
        const sample = frames.push(event.data);
        if (sample !== undefined) update(sample);
      };
      socket.onclose = (event) => {
        update(null);
        // noVNC can finish the handshake before the node's parallel observer does.
        if (attempt < 2 && event.code === 4403 && event.reason === "not_signed_in") {
          retry = setTimeout(() => connect(attempt + 1), 250);
        }
      };
    };
    connect(0);
    return () => {
      clearTimeout(retry);
      socket.onmessage = socket.onclose = null;
      socket.close();
      update(null);
    };
  }, [source]);

  useLayoutEffect(() => {
    const layer = host.current!, marker = remote.current!, sprite = picture.current!, hit = feedback.current!;
    let shape: Shape | null | undefined;
    let local = false;
    let pressed = false;
    let lastHit: Point | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const place = (el: HTMLElement, point: Point | null) => {
      const p = point && cursorPlacement(point, canvas, layer);
      el.hidden = !p;
      if (p) el.style.transform = `translate(${p.x}px, ${p.y}px)`;
      return p;
    };
    const draw = () => {
      const consolePoint = systemPointOnFramebuffer(system.current, canvas.width, canvas.height);
      const fromConsole = consolePoint && (video || !rfb.remotePoint);
      const p = place(marker, local || lastHit ? null : fromConsole ? consolePoint : rfb.remotePoint);
      place(hit, lastHit);
      const current = rfb.remoteShape;
      if (shape !== current) {
        shape = current;
        if (shape) {
          sprite.width = shape.width;
          sprite.height = shape.height;
          sprite.getContext("2d")?.putImageData(new ImageData(new Uint8ClampedArray(shape.rgba), shape.width, shape.height), 0, 0);
        }
        marker.dataset.shape = shape ? "rich" : "arrow";
      }
      if (p && shape) {
        sprite.style.width = `${shape.width * p.sx}px`;
        sprite.style.height = `${shape.height * p.sy}px`;
        sprite.style.transform = `translate(${-shape.hotX * p.sx}px, ${-shape.hotY * p.sy}px)`;
      }
    };
    const enter = (e: PointerEvent) => {
      if (control && !local && e.pointerType !== "touch") {
        local = true;
        draw();
      }
    };
    const leave = () => {
      local = false;
      draw();
    };
    const input = (event: Event) => {
      if (!control) return;
      const point = (event as CustomEvent<SentPointer>).detail;
      const down = Boolean(point.mask & ACTIVE_BUTTONS);
      if (!down && !pressed) return;
      pressed = down;
      lastHit = point;
      clearTimeout(timer);
      if (!down) timer = setTimeout(() => {
        lastHit = null;
        draw();
      }, FEEDBACK_MS);
      draw();
    };
    rfb.addEventListener("screencursor", draw);
    rfb.addEventListener("screenpointerinput", input);
    canvas.addEventListener("pointerenter", enter);
    canvas.addEventListener("pointermove", enter);
    canvas.addEventListener("pointerleave", leave);
    const resize = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(draw);
    resize?.observe(canvas);
    resize?.observe(layer);
    redraw.current = draw;
    draw();
    return () => {
      redraw.current = null;
      clearTimeout(timer);
      resize?.disconnect();
      canvas.removeEventListener("pointerenter", enter);
      canvas.removeEventListener("pointermove", enter);
      canvas.removeEventListener("pointerleave", leave);
      rfb.removeEventListener("screencursor", draw);
      rfb.removeEventListener("screenpointerinput", input);
    };
  }, [rfb, canvas, control, video, display]);

  return (
    <div ref={host} aria-hidden="true" className="pointer-events-none absolute inset-0 z-1 overflow-hidden">
      <div ref={remote} className="group absolute top-0 left-0" data-testid="screen-remote-cursor" hidden>
        <canvas ref={picture} className="absolute top-0 left-0 hidden group-data-[shape=rich]:block" />
        <svg width="18" height="24" viewBox="0 0 18 24" className="absolute top-0 left-0 hidden group-data-[shape=arrow]:block">
          <path fill="black" d="M0 0v19l5-4 4 8 4-2-4-8h8z" />
          <path fill="white" d="M1.7 3.7v11.8l3.8-3 4.3 8.4 1-.5L7 11.3h5.8z" />
        </svg>
      </div>
      <span ref={feedback} className="absolute top-0 left-0" data-testid="screen-pointer-feedback" hidden>
        <span className="absolute top-0 left-0 size-5 -translate-1/2 rounded-full border-2 border-white ring-1 ring-black" />
      </span>
    </div>
  );
}
