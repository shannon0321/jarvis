// Pointer, touch-scroll, wheel, and keyboard input forwarding for the live preview canvas.
import { useEffect, useRef } from "react";
import { buttonName, editCommand, keyMessage, modsOf, toPage } from "../../../lib/preview";

export function usePreviewInput({
  canvas,
  focusKeys,
  pageSize,
  open,
  picking,
  send,
  onCancelPick,
}: {
  canvas: React.RefObject<HTMLCanvasElement | null>;
  focusKeys: () => void;
  pageSize: React.RefObject<{ w: number; h: number }>;
  open: boolean;
  picking: boolean;
  send: (m: Record<string, unknown>) => void;
  onCancelPick: () => void;
}) {
  const pointer = useRef<{ id: number; x: number; y: number; scrolled: boolean; touch: boolean } | null>(null);
  const moved = useRef<{ x: number; y: number; buttons: number; mods: number } | null>(null);
  const frame = useRef(0);
  const where = (e: { clientX: number; clientY: number }) => toPage(e.clientX, e.clientY, canvas.current!.getBoundingClientRect(), pageSize.current);
  const flushMove = () => {
    frame.current = 0;
    const m = moved.current;
    moved.current = null;
    if (m) send({ t: "mouse", type: "move", x: m.x, y: m.y, buttons: m.buttons, mods: m.mods, button: m.buttons & 1 ? "left" : "none" });
  };
  // The keys field is a real editable: focusing it raises a phone's keyboard, which shrinks the panel and so the page.
  // On a touch screen only a tap that lands on the page focuses it (onPointerUp); a scroll, a pick or Go does not.

  useEffect(() => {
    const el = canvas.current;
    if (!el) return;
    const wheel = (e: WheelEvent) => {
      e.preventDefault();
      const scale = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? el.clientHeight : 1;
      const p = where(e);
      send({ t: "wheel", ...p, dx: e.deltaX * scale, dy: e.deltaY * scale, mods: modsOf(e) });
    };
    el.addEventListener("wheel", wheel, { passive: false });
    return () => el.removeEventListener("wheel", wheel);
  });

  const onPointerDown = (e: React.PointerEvent<HTMLCanvasElement>) => {
    if (!open) return;
    e.preventDefault();
    const touch = e.pointerType === "touch";
    if (!touch) focusKeys();
    e.currentTarget.setPointerCapture(e.pointerId);
    pointer.current = { id: e.pointerId, x: e.clientX, y: e.clientY, scrolled: false, touch };
    // a finger may be starting to scroll: its press is sent when it lifts without having moved
    if (!touch) send({ t: "mouse", type: "down", ...where(e), button: buttonName(e.button), buttons: e.buttons, clicks: e.detail || 1, mods: modsOf(e) });
  };

  const onPointerMove = (e: React.PointerEvent<HTMLCanvasElement>) => {
    if (!open) return;
    const p = pointer.current;
    if (p?.touch && p.id === e.pointerId) {
      const dx = p.x - e.clientX;
      const dy = p.y - e.clientY;
      if (p.scrolled || Math.hypot(dx, dy) > 8) {
        p.scrolled = true;
        p.x = e.clientX;
        p.y = e.clientY;
        const r = canvas.current!.getBoundingClientRect();
        send({ t: "wheel", ...where(e), dx: (dx * pageSize.current.w) / r.width, dy: (dy * pageSize.current.h) / r.height, mods: 0 });
      }
      return;
    }
    moved.current = { ...where(e), buttons: e.buttons, mods: modsOf(e) };
    if (!frame.current) frame.current = requestAnimationFrame(flushMove);
  };

  const onPointerUp = (e: React.PointerEvent<HTMLCanvasElement>) => {
    const p = pointer.current;
    pointer.current = null;
    if (!open) return;
    if (frame.current) {
      cancelAnimationFrame(frame.current);
      flushMove();
    }
    const pos = where(e);
    if (p?.touch) {
      if (!p.scrolled) {
        send({ t: "mouse", type: "move", ...pos });
        send({ t: "mouse", type: "down", ...pos, button: "left", buttons: 1, clicks: 1, mods: 0 });
        send({ t: "mouse", type: "up", ...pos, button: "left", clicks: 1, mods: 0 });
        // a tap may have landed in a field of the page (a pick types nothing)
        if (!picking) focusKeys();
      }
      return;
    }
    send({ t: "mouse", type: "up", ...pos, button: buttonName(e.button), buttons: e.buttons, clicks: e.detail || 1, mods: modsOf(e) });
  };

  const onPointerCancel = () => {
    pointer.current = null;
  };

  const onKey = (e: React.KeyboardEvent<HTMLTextAreaElement>, type: "down" | "up") => {
    if (!open) return;
    if (type === "down" && e.key === "Escape" && picking) {
      e.preventDefault();
      e.stopPropagation();
      onCancelPick();
      return;
    }
    if (type === "down") {
      const cmd = editCommand(e);
      if (cmd) {
        e.preventDefault();
        send({ t: "cmd", name: cmd });
        return;
      }
      // ⌘V / Ctrl+V: the paste event brings the text
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "v") return;
    }
    const m = keyMessage(e.nativeEvent, type);
    if (!m) return;
    // the page has the keys, Esc and Tab too (not the side panel's Esc, nor the page's focus order)
    e.preventDefault();
    e.stopPropagation();
    send(m);
  };

  return { onPointerDown, onPointerMove, onPointerUp, onPointerCancel, onKey };
}
