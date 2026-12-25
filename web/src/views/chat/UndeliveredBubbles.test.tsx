// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { deleteUndelivered } from "../../lib/undelivered-actions";
import { UndeliveredBubble } from "./UndeliveredBubbles";

vi.mock("../../lib/undelivered-actions", () => ({ deleteUndelivered: vi.fn(), retryUndelivered: vi.fn() }));
vi.mock("./SegmentView", () => ({ UserBubble: ({ sendState }: { sendState: string }) => <div data-send-state={sendState} /> }));

it("shows an interaction wait with Cancel and preserves real failures", async () => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  await initI18n("zh-Hans");
  const host = document.createElement("div");
  const root = createRoot(host);
  const m = { id: "first", text: "Example", at: "2026-11-19T08:00:00Z", computer: "Laptop", state: "waiting" as const, held_for_interaction: true };
  try {
    await act(async () => root.render(<UndeliveredBubble mid="m" sid="s" m={m} />));
    expect(host.querySelector('[role="status"]')?.textContent).toContain("等待当前操作完成后自动发送");
    expect(host.querySelector('[role="alert"], [data-send-state="failed"]')).toBeNull();
    expect(host.querySelectorAll("button")).toHaveLength(1);
    const cancel = host.querySelector("button")!;
    expect(cancel.textContent).toBe("取消发送");
    await act(async () => cancel.click());
    expect(deleteUndelivered).toHaveBeenCalledExactlyOnceWith("m", "s", m);
    await act(async () => root.render(<UndeliveredBubble mid="m" sid="s" m={{ ...m, state: "failed", error: "refused" }} />));
    expect(host.querySelector('[role="alert"]')?.textContent).toContain("refused");
    expect(host.querySelectorAll("button")).toHaveLength(2);
  } finally {
    await act(async () => root.unmount());
    vi.unstubAllGlobals();
  }
});
