// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, onTestFinished, vi } from "vitest";
import { FileOpsNotice, useFileOpsNotice } from "./FileOpsNotice";

it("goes after its time, however often the panel draws meanwhile", () => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  vi.useFakeTimers();
  onTestFinished(() => { vi.useRealTimers(); });
  type Notices = ReturnType<typeof useFileOpsNotice>;
  const workspace = {} as Parameters<typeof useFileOpsNotice>[0];
  const current = () => true;
  let say!: Notices["say"];
  const Panel = () => {
    const ops = useFileOpsNotice(workspace, current);
    say = ops.say;
    return <FileOpsNotice notice={ops.notice} onDone={ops.dismiss} />;
  };
  const host = document.createElement("div");
  const root = createRoot(host);
  onTestFinished(() => act(() => root.unmount()));
  act(() => root.render(<Panel />));
  act(() => say(workspace, "Moved to trash", "ok"));
  for (let i = 0; i < 7; i++) {
    expect(host.textContent).toBe(i < 6 ? "Moved to trash" : "");
    act(() => { vi.advanceTimersByTime(500); root.render(<Panel />); });
  }
});
