import type { KeyboardEvent } from "react";

/** Arrow keys move a radio group's choice to the next or previous of `count` (around the ends; from none, the first or
 *  the last), and focus follows (`attr` holds each option's index). */
export function arrowKeys(count: number, at: number, attr: string, pick: (i: number) => void) {
  return (e: KeyboardEvent<HTMLElement>) => {
    const step = e.key === "ArrowDown" || e.key === "ArrowRight" ? 1 : e.key === "ArrowUp" || e.key === "ArrowLeft" ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    const i = at < 0 ? (step > 0 ? 0 : count - 1) : (at + step + count) % count;
    pick(i);
    e.currentTarget.querySelector<HTMLElement>(`[${attr}="${i}"]`)?.focus();
  };
}
