import { t } from "../i18n";
import { toast } from "./toast";

/** How long a button that has copied shows the tick. */
const TICK_MS = 1500;
const ticks = new WeakMap<Element, number>();

/** Whether a copy got there is said where it was asked for: the button that was pressed turns its copy mark (ui/icons/IconTurn.tsx
 *  `CopyMark`) into a tick for a moment. A toast says it where no such button stays in sight, as in a menu, and what has words of its
 *  own (`done`, `failed`). Called in the press itself: only then is the pressed button known. */
export function copyAnswer(words: { done?: string; failed?: string } = {}): (ok: boolean) => boolean {
  const pressed = globalThis.event?.target as Element | null | undefined;
  const mark = words.done ? null : pressed?.closest?.("button")?.querySelector('[data-turn="copy-check"]');
  return (ok) => {
    if (!ok) toast(words.failed ?? t("ui-atoms.copy_failed"), "error");
    else if (mark?.isConnected) {
      mark.setAttribute("data-on", "");
      clearTimeout(ticks.get(mark));
      ticks.set(mark, window.setTimeout(() => mark.removeAttribute("data-on"), TICK_MS));
      toast(t("ui-atoms.copied"), "ok", undefined, true);
    } else toast(words.done ?? t("ui-atoms.copied"), "ok");
    return ok;
  };
}

/** Puts text on the clipboard and says so (copyAnswer); whether it got there. */
export async function copyText(text: string, words?: { done?: string; failed?: string }): Promise<boolean> {
  const answer = copyAnswer(words);
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    return answer(legacyCopy(text));
  }
  return answer(true);
}

/** Copies without a toast where something else shows it; without the async clipboard, copyText's way, which says it. */
export async function copyQuietly(text: string): Promise<boolean> {
  const done = await navigator.clipboard?.writeText(text).then(() => true, () => false);
  return done || copyText(text);
}

/** Pictures have no way round a page without HTTPS: a button that copies one is not drawn there. */
export const canCopyImage = () => typeof window !== "undefined" && window.isSecureContext && "ClipboardItem" in window && Boolean(navigator.clipboard?.write);

/** http (not a secure context) has no async clipboard: a hidden field and the copy command, with `html` as the rich form. */
export function legacyCopy(text: string, html?: string): boolean {
  const back = document.activeElement as HTMLElement | null;
  const ta = document.createElement("textarea");
  ta.value = text;
  ta.readOnly = true;
  ta.tabIndex = -1;
  ta.ariaHidden = "true";
  ta.style.cssText = "position:fixed;top:0;left:0;width:1px;height:1px;opacity:0;pointer-events:none";
  document.body.appendChild(ta);
  const rich = (e: ClipboardEvent) => {
    if (!e.clipboardData || html === undefined) return;
    e.preventDefault();
    e.clipboardData.setData("text/plain", text);
    e.clipboardData.setData("text/html", html);
  };
  if (html !== undefined) document.addEventListener("copy", rich);
  try {
    ta.select();
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    if (html !== undefined) document.removeEventListener("copy", rich);
    ta.remove();
    // select() moves the focus to the field: a dialog would lose the keyboard, a chat its place
    back?.focus?.({ preventScroll: true });
  }
}
