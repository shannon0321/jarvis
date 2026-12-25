// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { type FeedItem } from "../../lib/feed";
import { refresh } from "../../lib/store";
import { FeedLineView } from "./Tasks";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const HANDOFF = "把后台同步的内存降下来。\n\n完成标准：\n- 峰值内存降一半以上";
const now = Date.now();
const iso = (ms: number) => new Date(now + ms).toISOString();
const TODO = { id: "todo-1", title: "降低内存占用", created_at: iso(-60_000), updated_at: iso(-60_000) };
const FEED: FeedItem[] = [
  { id: "f-card", conversation: "c1", at: iso(-60_000), kind: "task", ref: TODO.id },
  { id: "f-handoff", conversation: "c1", at: iso(-59_990), kind: "routed", ref: TODO.id, body: { text: HANDOFF, from: "assistant" } },
  { id: "f-rework", conversation: "c1", at: iso(-10_000), kind: "routed", ref: TODO.id, body: { text: "（督办：返工）\n补截图", from: "assistant", interrupted: true } },
];

let host: HTMLDivElement;
let root: Root;

beforeEach(async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) =>
      Promise.resolve(
        new Response(JSON.stringify(String(url).includes("/todos") ? { todos: [TODO] } : String(url).includes("/feed") ? { items: FEED } : {}), {
          headers: { "Content-Type": "application/json" },
        }),
      ),
    ),
  );
  await refresh();
  history.pushState(null, "", "/");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  history.pushState(null, "", "/");
  vi.unstubAllGlobals();
});


it("omits Persona's routed receipt and preserves the owner's message", async () => {
  await act(async () => root.render(<FeedLineView item={FEED[2]} />));
  expect(host.childElementCount).toBe(0);

  await act(async () => root.render(<FeedLineView item={{
    ...FEED[1], body: { text: "顺便看看日志", new_agent: "worker-next", new_agent_machine: "box" },
  }} />));
  expect(host.textContent).toContain("对「");
  expect(host.textContent).toContain("顺便看看日志");
  await act(async () => { await vi.dynamicImportSettled(); });
  expect(host.querySelector("[data-handoff-card]")).toBeNull();
});
