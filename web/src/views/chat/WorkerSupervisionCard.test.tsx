// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";
import { getCockpit, setOpenNeed } from "../../lib/cockpit";
import { endInteraction, getState, reset } from "../../lib/store";
import { receiveInteraction } from "../../lib/store-interactions";
import type { Todo } from "../../lib/todos";
import type { Interaction, Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "../cockpit/mission-context";
import { WorkerSupervisionCard } from "./WorkerSupervisionCard";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-12-01T00:00:00Z";
const next = "2026-12-02T00:00:00Z";
const session: Session = {
  machine_id: "box", session_id: "worker", title: "Check the build", cwd: "",
  status: "idle", state: "idle", todo: { id: "task", title: "Check the build" },
};
const todo: Todo = {
  id: "task", title: session.title, created_at: at, updated_at: at,
  agents: [{ machine_id: "box", session_id: "worker", linked_at: at }],
};
const direct = { supervisor: "main", auto_supervisor: false, next_check_at: next };

it.each([
  { name: "an external wait", supervision: { ...direct, control_phase: "waiting_external" } },
  { name: "a wait for the owner", supervision: { ...direct, control_phase: "waiting_human" } },
  { name: "who supervises it and when they look next", supervision: { supervisor: "box/lead", next_check_at: next } },
  { name: "reported done with an old wait", supervision: { ...direct, control_phase: "waiting_external",
    progress: { kind: "done" as const, text: "Build verified", at: "2026-12-01T02:00:00Z" } } },
  { name: "ready for Main review", supervision: { ...direct, control_phase: "ready_for_review" } },
])("leaves $name to the task beside the conversation", ({ supervision }) => {
  reset();
  getState().todos = [{ ...todo, supervision }];
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    act(() => root.render(<WorkerSupervisionCard session={session} />));
    expect(host.textContent).toBe("");
  } finally {
    act(() => root.unmount());
    reset();
  }
});

it.each([
  { name: "Main working on a completed task", phase: "ready_for_review", mainWorking: true },
  { name: "Main handling an input card during a wait", phase: "waiting_external", mainWorking: false },
  { name: "Main handling an input card during work", phase: "running", mainWorking: false },
])("shows $name on the Worker card", ({ phase, mainWorking }) => {
  reset();
  const state = getState();
  state.assistant = { machine_id: "box", main: "main", conversations: [] };
  state.todos = [{ ...todo, supervision: { ...direct, control_phase: phase },
    view: mainWorking ? { phase: "working", section: "working", reason: "persona_working", rank: 0 } : undefined }];
  if (!mainWorking) {
    state.interactions = [{ id: "pending", machine_id: "box", session_id: "worker", kind: "question",
      created_at: at, supervisor_pending: true }];
  }
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    act(() => root.render(<WorkerSupervisionCard session={session} />));
    expect(host.querySelector('[data-worker-supervision="main"]')?.textContent).toContain("Persona 正在处理 · 不用你处理");
    // whole on a phone, over two lines in English: its second half is what calms
    expect(host.querySelector("[data-turn-phase-label]")?.classList.contains("truncate")).toBe(false);
    expect(host.textContent).not.toContain("待验收");
  } finally {
    act(() => root.unmount());
    reset();
  }
});

it("stops saying a supervisor has it when a terminal dialog comes back after its answer did not take", () => {
  reset();
  const dialog = { id: "dialog", machine_id: "box", session_id: "worker", kind: "screen", created_at: at, screen: "Continue?" } as Interaction;
  const state = getState();
  state.assistant = { machine_id: "box", main: "main", conversations: [] };
  state.todos = [{ ...todo, supervision: { supervisor: "box/lead", run_started_at: at } }];
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    act(() => { receiveInteraction(dialog); root.render(<WorkerSupervisionCard session={session} />); });
    expect(host.querySelector("[data-worker-supervision]")).toBeNull();
    act(() => endInteraction("dialog", { ix: dialog, resolution: { keys: ["1"] } as never }));
    expect(host.querySelector('[data-worker-supervision="processing"]')).not.toBeNull();
    act(() => receiveInteraction({ ...dialog, created_at: "2026-12-01T00:00:06Z" }));
    expect(host.querySelector("[data-worker-supervision]")).toBeNull();
  } finally {
    act(() => root.unmount());
    reset();
  }
});

it("leads the owner to the question Main asks about the task, in the tray", async () => {
  reset();
  Object.assign(getState(), { conn: "online", loaded: true, todosLoaded: true, assistant: { machine_id: "box", main: "main", conversations: [] },
    todos: [{ ...todo, supervision: direct, view: { ...todoView("agent_asks"), asks: [{ id: "a", interaction: "ask" }] } }],
    interactions: [{ id: "ask", machine_id: "box", session_id: "main", kind: "question", created_at: at, questions: [{ question: "Ship it?" }] }] });
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  try {
    await act(async () => root.render(<MissionProvider><WorkerSupervisionCard session={session} /></MissionProvider>));
    await act(async () => host.querySelector<HTMLElement>("[data-worker-supervision=owner]")!.click());
    expect(getCockpit().openNeed).toContain("ask");
  } finally {
    act(() => root.unmount());
    setOpenNeed(undefined);
    host.remove();
    reset();
  }
});
