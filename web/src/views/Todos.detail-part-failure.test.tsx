// @vitest-environment jsdom
// A lazy part of a to-do's page whose chunk does not load (here the way on for an Agent that was paused) says so in its place
// with Retry; the title, the notes and every other section stay. The data is made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Todo } from "../lib/todos";

vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    matches: false, media: query, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

vi.mock("./assistant/ExecutionPause", () => {
  throw new Error("the pause's chunk is gone");
});
vi.mock("../lib/api", async (orig) => ({
  ...(await orig<typeof import("../lib/api")>()),
  api: async (path: string) => path.endsWith("/decisions?all=1") ? { decisions: [] }
    : path.endsWith("/repositories") ? { schema_version: 1, manager: "assistant", todo_id: "errand", revision: 0, repositories: [] } : {},
}));

const { t } = await import("../i18n");
const { getState } = await import("../lib/store");
const { TaskDetails, unfoldDetails } = await import("../test-support/task-details");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const errand = { id: "errand", title: "Plan the dinner", notes: "Buy basil.", created_at: "2026-11-28T08:00:00Z", updated_at: "2026-11-28T09:00:00Z",
  supervision: { execution_pauses: [{ machine_id: "mac", session_id: "worker", at: "2026-11-28T09:00:00Z", count: 8, limit: 8 }] } } as Todo;
const seed = (patch: Record<string, unknown>) => Object.assign(getState() as unknown as Record<string, unknown>, patch);
const before = { ...getState() };
let host: HTMLDivElement;
let root: Root;
const settle = async () => {
  for (let i = 0; i < 4; i++) await act(async () => { await vi.dynamicImportSettled(); });
};

beforeEach(() => {
  seed({ todos: [errand], todosLoaded: true, machines: [], sessions: {}, interactions: [] });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  seed(before);
});

it("keeps a part whose chunk failed to itself, with Retry, and draws the rest of the column", async () => {
  vi.spyOn(console, "error").mockImplementation(() => {});
  await act(async () => root.render(<TaskDetails selectedId="errand" />));
  await settle();
  const failed = host.querySelector("[data-testid=todo-detail] [data-testid=todo-part-failed]")!;
  expect(failed.textContent).toContain(t("todos.part_failed"));
  expect([...failed.querySelectorAll("button")].map((b) => b.textContent)).toEqual([t("todos.retry")]);
  expect(host.querySelector("[data-task-heading] h2")?.textContent).toBe("Plan the dinner");
  await unfoldDetails();
  expect(host.querySelector("[data-testid=todo-notes]")?.textContent).toContain("Buy basil.");
});
