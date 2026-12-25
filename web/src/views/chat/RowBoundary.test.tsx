// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { PageBoundary } from "../PageBoundary";
import { TranscriptWindow } from "./transcript-window";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it("isolates a throw in the row renderer and recovers when its item is replaced", () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  const host = document.createElement("div");
  const root = createRoot(host);
  const draw = (row: { id: string; text: string | null }) => <p>{row.text!.trim()}</p>;
  const show = (text: string | null) => act(() => root.render(
    <PageBoundary page="chat">
      <TranscriptWindow scope="test" rows={[{ id: "bad", text }, { id: "neighbor", text: "still here" }]}
        estimate={() => 20} idOf={(row) => row.id} draw={draw} gap={0} kind="lines" />
    </PageBoundary>,
  ));
  try {
    show(null);
    expect(host.textContent).toContain("这条消息或操作暂时无法显示");
    expect(host.textContent).toContain("still here");
    expect(host.textContent).not.toContain("这一页出错了");
    show("corrected");
    expect(host.textContent).toContain("corrected");
    expect(host.textContent).not.toContain("这条消息或操作暂时无法显示");
  } finally {
    act(() => root.unmount());
    vi.restoreAllMocks();
  }
});
