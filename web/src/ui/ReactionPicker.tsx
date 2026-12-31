import { useLayoutEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { t } from "../i18n";
import { useLightLayer } from "../lib/back-close";
import type { MessageReactions } from "../lib/reactions";
import { keyboardFrame, NARROW, useMedia } from "../lib/viewport";
import { cx } from "./atoms";
import { placeMenu, useEscapeClose, useModalFocus, useYieldToModal } from "./overlay";

const choices = ["👍", "✅", "❤️", "😂", "👀", "🔥"];

export function ReactionPicker({ anchor, value, onClose }: { anchor: HTMLElement; value: MessageReactions; onClose: () => void }) {
  const panel = useRef<HTMLDivElement>(null);
  useLightLayer(true, onClose, useMedia(NARROW));
  useEscapeClose(true, onClose);
  useYieldToModal(true, onClose);
  useModalFocus(panel);
  useLayoutEffect(() => {
    const el = panel.current!;
    const rect = anchor.getBoundingClientRect();
    const at = placeMenu(rect, el.offsetHeight, {
      width: el.offsetWidth, side: value.room ? "top" : "bottom", align: rect.left > innerWidth / 2 ? "right" : "left",
      screenW: innerWidth, screenH: innerHeight, view: keyboardFrame(innerHeight, window.visualViewport),
    });
    el.style.left = `${at.left}px`;
    el.style.top = `${at.top}px`;
    const outside = (e: PointerEvent) => {
      if (e.target instanceof Node && !el.contains(e.target) && !anchor.contains(e.target)) onClose();
    };
    document.addEventListener("pointerdown", outside, true);
    window.addEventListener("scroll", onClose, true);
    window.addEventListener("resize", onClose);
    return () => {
      document.removeEventListener("pointerdown", outside, true);
      window.removeEventListener("scroll", onClose, true);
      window.removeEventListener("resize", onClose);
    };
  }, [anchor, onClose, value.room]);
  return createPortal(
    <div ref={panel} role="dialog" tabIndex={-1} data-reaction-picker aria-label={t("chat-messageactions.react")}
      className="focus-ring fixed z-50 flex max-w-[calc(100vw-1rem)] flex-wrap rounded-card bg-surface p-1.5 shadow-overlay motion-arrive">
      {choices.map((emoji) => {
        const mine = value.mine(emoji);
        return (
          <button type="button" key={emoji} aria-pressed={mine} onClick={() => { onClose(); value.toggle(emoji); }}
            className={cx("flex size-11 items-center justify-center rounded-control font-emoji text-title leading-none transition-[scale,background-color] duration-(--dur-touch) ease-out-strong motion-safe:hover:scale-110 motion-safe:active:scale-90",
              mine ? "bg-accent-tint ring-1 ring-accent/50 ring-inset" : "hover:bg-hover")}>{emoji}</button>
        );
      })}
    </div>, document.body,
  );
}
