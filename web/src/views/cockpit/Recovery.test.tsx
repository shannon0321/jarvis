// @vitest-environment jsdom
// A task that stopped, or never began, is started again once: its button stays busy until the list takes the card away.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const lib = vi.hoisted(() => ({ resumeAgent: vi.fn(), retryTodo: vi.fn(), queueToSession: vi.fn(), retryOutboxEntry: vi.fn() }));
vi.mock("../../lib/agent-resume", async (orig) => ({ ...(await orig<typeof import("../../lib/agent-resume")>()), resumeAgent: lib.resumeAgent }));
vi.mock("../../lib/todo-actions", async (orig) => ({ ...(await orig<typeof import("../../lib/todo-actions")>()), retryTodo: lib.retryTodo }));
vi.mock("../../lib/store", async (orig) => ({ ...(await orig<typeof import("../../lib/store")>()), refreshTodos: vi.fn(async () => {}) }));
vi.mock("../../lib/outbox", async (orig) => ({ ...(await orig<typeof import("../../lib/outbox")>()), queueToSession: lib.queueToSession, retryOutboxEntry: lib.retryOutboxEntry,
  outboxEntry: (_mid: string, _sid: string, id: string) => id ? { error: "The computer is away" } : undefined }));

import { t } from "../../i18n";
import { applyCompleteSessions } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { Recovery } from "./Recovery";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const at = "2026-12-01T00:00:00Z";
const todo: Todo = { id: "t", title: "Move the archive", created_at: at, updated_at: at, agents: [{ machine_id: "m", session_id: "s", linked_at: at }] };
let host: HTMLDivElement;
let root: Root;
const told = [["m", "s", { text: t("chat-chatview.continue_text") }]];
const listed = (patch: Partial<Session>) => act(() => applyCompleteSessions([{ machine_id: "m", session_id: "s", title: "Worker", agent: "claude", status: "idle", state: "idle", cwd: "/w", turn_error: "API Error: 500", ...patch } as Session]));
const go = () => host.querySelector<HTMLButtonElement>('[data-testid="recovery-go"]')!;
const press = () => act(async () => go().click());

beforeEach(() => {
  lib.resumeAgent.mockReset().mockResolvedValue(true);
  lib.retryTodo.mockReset().mockResolvedValue(todo);
  lib.queueToSession.mockReset().mockReturnValue({ id: "c", sent: Promise.resolve(true) });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

it.each([{ interrupted: true, call: lib.queueToSession }, { interrupted: false, call: lib.retryTodo }])("goes on once, however often it is pressed (interrupted: $interrupted)", async ({ interrupted, call }) => {
  act(() => root.render(<Recovery todo={todo} interrupted={interrupted} />));
  await press();
  expect(go().disabled).toBe(true);
  await press();
  expect(call).toHaveBeenCalledOnce();
});

it("can be pressed again when it did not go through", async () => {
  lib.queueToSession.mockReturnValue({ id: "c", sent: Promise.resolve(false) });
  lib.retryTodo.mockRejectedValue(new Error("The computer is away"));
  act(() => root.render(<Recovery todo={todo} interrupted />));
  await press();
  expect(go().disabled).toBe(false);
  expect(host.querySelector("[role=alert]")?.textContent).toContain("The computer is away");
  // the word that did not arrive goes again: a second one could reach an Agent that has the first
  lib.retryOutboxEntry.mockReturnValue({ id: "c", sent: Promise.resolve(true) });
  await press();
  expect(lib.queueToSession).toHaveBeenCalledOnce();
  expect(lib.retryOutboxEntry).toHaveBeenCalledWith("m", "s", "c");
  expect([go().disabled, host.querySelector("[role=alert]")]).toEqual([true, null]);
  act(() => root.render(<Recovery key="start" todo={todo} interrupted={false} />));
  await press();
  expect(go().disabled).toBe(false);
  expect(host.querySelector("[role=alert]")?.textContent).toContain("The computer is away");
});

it("tells an Agent at its prompt to go on, and opens a stopped one first", async () => {
  listed({});
  act(() => root.render(<Recovery todo={todo} interrupted />));
  await press();
  expect(lib.resumeAgent).not.toHaveBeenCalled(); // it runs: opening it again would do nothing
  expect(lib.queueToSession.mock.calls).toEqual(told);
  listed({ status: "interrupted", capabilities: { read: true, terminal: true } } as Partial<Session>);
  act(() => root.render(<Recovery key="stopped" todo={todo} interrupted />));
  await press();
  expect(lib.resumeAgent).toHaveBeenCalledWith("m", "s");
  expect(lib.queueToSession.mock.calls).toEqual([...told, ...told]);
});
