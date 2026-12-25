export function chatContent(scroller: HTMLElement): Element {
  return scroller.querySelector(":scope > [data-chat-content]") ?? scroller;
}

export const escapeChatLine = (id: string) => (typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(id) : id.replace(/["\\]/g, "\\$&"));

function mountedChatElements(content: Element, selector: string): HTMLElement[] {
  const virtual = content.querySelector(':scope > [data-transcript-window="lines"]');
  return [...(virtual ?? content).querySelectorAll<HTMLElement>(selector)]
    .filter((line) => virtual || !line.closest("[data-engine-stretch]"));
}

export function mountedChatLines(content: Element): HTMLElement[] {
  return mountedChatElements(content, "[data-line]");
}

export function chatLineBody(line: Element | null | undefined): HTMLElement | null {
  const body = line?.firstElementChild;
  return body instanceof HTMLElement ? body : null;
}

export function mountedChatRow(scroller: HTMLElement, lineId: string): HTMLElement | null {
  return chatLineBody(mountedChatElements(chatContent(scroller), `[data-line="${escapeChatLine(lineId)}"]`)[0]);
}

export function mountedChatItem(scroller: HTMLElement, itemId: string): HTMLElement | null {
  return mountedChatElements(chatContent(scroller), `[data-items~="${escapeChatLine(itemId)}"]`)[0] ?? null;
}

/** What stays clear over the first line of a message gone to. */
const ROOM_ABOVE = 20;

/** Puts `el` in the middle of the chat, or, where its first line would be over the top there, right under the top. */
export function bringIntoView(scroller: HTMLElement, el: HTMLElement) {
  el.scrollIntoView({ block: "center", behavior: "auto" });
  const over = scroller.getBoundingClientRect().top + ROOM_ABOVE - el.getBoundingClientRect().top;
  if (over > 0) scroller.scrollTop -= over;
}

export const GIVE_UP_MS = 2000;
export const nextFrame = () => new Promise<void>((r) => requestAnimationFrame(() => r()));
