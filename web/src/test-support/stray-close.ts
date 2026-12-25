// What closes a dialog without meaning to: a press on the page behind it, and Escape.
import { act } from "react";

export const pressOutside = () => act(() => {
  document.querySelector('[role="dialog"]')!.parentElement!.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true }));
});

export const pressEscape = () => act(() => {
  document.body.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }));
});

export const pressClose = (label: string) => act(() => {
  document.querySelector<HTMLButtonElement>(`[role="dialog"] button[aria-label="${label}"]`)!.click();
});
