// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import type { ChatLine } from "../../lib/timeline-types";
import { ChatLineView } from "./Lines";
import { createLiveTextSource, type LiveTextSource } from "./live-preview";

const calls = vi.hoisted(() => ({ mount: vi.fn(), unmount: vi.fn(), draw: vi.fn() }));
vi.mock("./SegmentView", async () => {
  const { useEffect } = await import("react");
  return {
    SegmentView({ streaming }: { streaming?: string }) {
      calls.draw(streaming);
      useEffect(() => {
        calls.mount();
        return () => { calls.unmount(); };
      }, []);
      return <p>{streaming ?? "Persisted words"}</p>;
    },
  };
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const line: ChatLine = {
  id: "reply", kind: "segment", live: true,
  seg: { id: "reply", steps: [], folds: [], tools: 0, thoughts: 0, replies: 0 },
};
const expandFold = async () => true;

function watched(text: string) {
  const feed = createLiveTextSource(text);
  const unsubscribe = vi.fn();
  const subscribe = vi.fn((listener: () => void) => {
    const off = feed.subscribe(listener);
    return () => { unsubscribe(); off(); };
  });
  return { ...feed, subscribe, unsubscribe };
}

it("updates the mounted line with one subscription and preserves its identity at handoff", () => {
  vi.clearAllMocks();
  const host = document.createElement("div");
  const root = createRoot(host);
  const original = watched("First");
  const replacement = watched("Next reply");
  const parent = vi.fn();
  function Chat({ source, visible = true }: { source?: LiveTextSource | null; visible?: boolean }) {
    parent();
    return visible ? <ChatLineView line={line} isMain={false} mid="fixture" sid="chat" preview={source} expandFold={expandFold} /> : null;
  }

  try {
    act(() => root.render(<Chat source={original} />));
    const row = host.querySelector("[data-line=reply]");
    expect(row).not.toBeNull();
    expect(original.subscribe).toHaveBeenCalledOnce();
    for (let n = 1; n <= 6; n++) {
      const text = "First" + " word".repeat(n);
      act(() => original.publish(text));
      expect(host.textContent).toBe(text);
    }
    expect(original.subscribe).toHaveBeenCalledOnce();
    expect(parent).toHaveBeenCalledOnce();
    expect(calls.draw).toHaveBeenCalledTimes(7);

    act(() => root.render(<Chat source={null} />));
    expect(original.unsubscribe).toHaveBeenCalledOnce();
    expect(host.textContent).toBe("Persisted words");
    expect(host.querySelector("[data-line=reply]")).toBe(row);
    expect(calls.mount).toHaveBeenCalledOnce();

    act(() => root.render(<Chat source={replacement} />));
    act(() => original.publish("Retired preview"));
    expect(host.textContent).toBe("Next reply");
    expect(host.querySelector("[data-line=reply]")).toBe(row);
    expect(replacement.subscribe).toHaveBeenCalledOnce();
    expect(calls.mount).toHaveBeenCalledOnce();

    act(() => root.render(<Chat source={replacement} visible={false} />));
    expect(replacement.unsubscribe).toHaveBeenCalledOnce();
    expect(calls.unmount).toHaveBeenCalledOnce();
    const draws = calls.draw.mock.calls.length;
    act(() => replacement.publish("Text while the row is off screen"));
    expect(calls.draw).toHaveBeenCalledTimes(draws);
    act(() => root.render(<Chat source={replacement} />));
    expect(host.textContent).toBe("Text while the row is off screen");
    expect(replacement.subscribe).toHaveBeenCalledTimes(2);
  } finally {
    act(() => root.unmount());
  }
});
