import { useLayoutEffect, useRef } from "react";

const media = "img, audio, video, iframe";
const listBlocks = "p, ul, ol, blockquote, pre, table, div, hr, h1, h2, h3, h4, h5, h6, figure";

function containable(node: HTMLElement): boolean {
  if (node.matches("p")) return !node.querySelector(media);
  // Tight native lists are also emitted by the document parser when a heading shares their chunk.
  return node.matches("ul, ol") && !node.querySelector(`${listBlocks}, ${media}`);
}

/** Contain completed blocks after layout has supplied their real footprint, including blocks received in a burst. */
export function useStreamContainment(active: boolean) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const root = ref.current;
    if (!active || !root || typeof CSS === "undefined" ||
      !CSS.supports("content-visibility", "auto") || !CSS.supports("contain-intrinsic-block-size", "auto 1px")) return;

    let tail = root.lastElementChild;
    const measured = new ResizeObserver((entries) => {
      for (const { target, contentRect } of entries) {
        measured.unobserve(target);
        if (!(target instanceof HTMLElement) || target.parentElement !== root || target === root.lastElementChild) continue;
        // Keep the measured size local to the block so its descendants retain their computed styles.
        target.style.containIntrinsicBlockSize = `auto ${contentRect.height}px`;
        target.setAttribute("data-stream-block-ready", "");
      }
    });
    const track = (node: Node | null) => {
      if (node instanceof HTMLElement && node.parentElement === root && node !== tail &&
        !node.hasAttribute("data-stream-block-ready") && containable(node)) measured.observe(node);
    };
    for (const child of root.children) track(child);

    const children = new MutationObserver((records) => {
      const previous = tail;
      tail = root.lastElementChild;
      if (previous !== tail) track(previous);
      for (const record of records) {
        for (const node of record.removedNodes) if (node instanceof Element) measured.unobserve(node);
        for (const node of record.addedNodes) track(node);
      }
    });
    children.observe(root, { childList: true });
    return () => {
      children.disconnect();
      measured.disconnect();
      for (const child of root.children) {
        if (!(child instanceof HTMLElement) || !child.hasAttribute("data-stream-block-ready")) continue;
        child.removeAttribute("data-stream-block-ready");
        child.style.containIntrinsicBlockSize = "";
      }
    };
  }, [active]);
  return ref;
}
