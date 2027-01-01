import { useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { t } from "../i18n";
import { useLightLayer } from "../lib/back-close";
import type { MessageReactions } from "../lib/reactions";
import { keyboardFrame, NARROW, useMedia } from "../lib/viewport";
import { cx } from "./atoms";
import { placeMenu, useEscapeClose, useModalFocus } from "./overlay";

const choices = ["👍", "✅", "❤️", "😂", "👀", "🔥"];

type ChoicesProps = { value: MessageReactions; onClose: () => void };

export function ReactionChoices({ value, onClose }: ChoicesProps) {
  return choices.map((emoji) => {
    const mine = value.mine(emoji);
    return (
      <button type="button" key={emoji} aria-pressed={mine} onClick={() => { onClose(); value.toggle(emoji); }}
        className={cx("flex size-11 items-center justify-center rounded-control font-emoji text-title leading-none transition-[scale,background-color] duration-(--dur-touch) ease-out-strong motion-safe:hover:scale-110 motion-safe:active:scale-90",
          mine ? "border border-accent/50 bg-accent-tint" : "hover:bg-hover")}>{emoji}</button>
    );
  });
}

export function ReactionPicker({ anchor, value, onClose }: ChoicesProps & { anchor: HTMLElement }) {
  const panel = useRef<HTMLDivElement>(null);
  useLightLayer(true, onClose, useMedia(NARROW));
  useEscapeClose(true, onClose);
  useModalFocus(panel);
  useLayoutEffect(() => {
    const el = panel.current!;
    const viewport = window.visualViewport;
    let frame = 0;
    const place = () => {
      if (!anchor.isConnected) return;
      const rect = anchor.getBoundingClientRect();
      const at = placeMenu(rect, el.offsetHeight, {
        width: el.offsetWidth, side: "bottom", align: rect.left > innerWidth / 2 ? "right" : "left",
        screenW: innerWidth, screenH: innerHeight, view: keyboardFrame(innerHeight, viewport),
      });
      el.style.left = `${at.left}px`;
      el.style.top = `${at.top}px`;
    };
    const reposition = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(place);
    };
    const outside = (e: PointerEvent) => {
      if (!(e.target instanceof Node) || el.contains(e.target)) return;
      // The trigger handles its own click. A message used as an anchor is outside the picker.
      if (anchor instanceof HTMLButtonElement && anchor.contains(e.target)) return;
      onClose();
    };
    place();
    document.addEventListener("pointerdown", outside, true);
    window.addEventListener("scroll", reposition, true);
    window.addEventListener("resize", reposition);
    viewport?.addEventListener("scroll", reposition);
    viewport?.addEventListener("resize", reposition);
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("pointerdown", outside, true);
      window.removeEventListener("scroll", reposition, true);
      window.removeEventListener("resize", reposition);
      viewport?.removeEventListener("scroll", reposition);
      viewport?.removeEventListener("resize", reposition);
    };
  }, [anchor, onClose]);
  return createPortal(
    <div ref={panel} role="dialog" tabIndex={-1} data-reaction-picker aria-label={t("chat-messageactions.react")}
      className="focus-ring fixed z-50 flex max-w-[calc(100vw-1rem)] flex-wrap rounded-card bg-surface p-1.5 shadow-overlay motion-arrive">
      <ReactionChoices value={value} onClose={onClose} />
    </div>, document.body,
  );
}
