// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { api } from "../../lib/api";
import type { Todo } from "../../lib/todos";
import { TaskExecutionPause } from "./ExecutionPause";

vi.mock("../../lib/api", () => ({ api: vi.fn() }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it("sends fenced Continue and Raise decisions from the task card", async () => {
  await initI18n("en");
  vi.mocked(api).mockResolvedValue(undefined);
  const pause = { machine_id: "box", session_id: "worker", at: "2026-01-02T03:04:05Z", count: 8, limit: 8 };
  const todo = { id: "task/a", title: "Preview", supervision: { execution_pauses: [pause] } } as Todo;
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    await act(async () => root.render(<TaskExecutionPause todo={todo} />));
    expect(host.textContent).toContain("Paused after 8 unchanged observations");
    const [resume, raise] = host.querySelectorAll("button");
    await act(async () => resume!.click());
    await act(async () => raise!.click());
    for (const [index, raised] of [false, true].entries()) {
      expect(api).toHaveBeenNthCalledWith(index + 1, "/todos/task%2Fa/execution/resume", expect.objectContaining({
        method: "POST",
        json: { machine_id: "box", session_id: "worker", at: pause.at, raise: raised },
      }));
    }
    await act(async () => root.render(<TaskExecutionPause todo={{ ...todo, done_at: pause.at }} />));
    expect(host.querySelector("button")).toBeNull();
  } finally {
    await act(async () => root.unmount());
    vi.clearAllMocks();
    await initI18n("zh-Hans");
  }
});
