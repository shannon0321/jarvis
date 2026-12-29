// @vitest-environment jsdom
import { selectOptions } from "../../test-support/select";
import { act, createElement } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { stateName } from "../../lib/state-labels";
import { getState, set } from "../../lib/store-state";
import type { Session } from "../../lib/types";
import { isReusableAgent, TaskAgentFields } from "./TaskAgentFields";

const stopped = (resume_by?: string[]): Session => ({ machine_id: "box", session_id: "s", title: "s", cwd: "/demo",
  status: "offline", state: "offline", capabilities: { read: true, send: true, interrupt: false, approve: false, terminal: true, attach: false, resume_by } });

describe("Agents a task can be handed to", () => {
  it("leaves out a stopped Agent only the owner can resume, as the hub says", () => {
    expect(isReusableAgent(stopped(["owner"]))).toBe(false);
    expect(isReusableAgent(stopped([]))).toBe(false);
    expect(isReusableAgent(stopped(["owner", "assistant"]))).toBe(true);
    // an older node says nothing: as before
    expect(isReusableAgent(stopped())).toBe(true);
    expect(isReusableAgent({ ...stopped(), status: "idle", state: "idle", capabilities: undefined })).toBe(true);
  });

  it("lists an unread idle stop with reusable Agents and labels true stops", () => {
    const { sessionSummaries } = getState();
    const base = stopped(["owner", "assistant"]);
    const host = document.createElement("div");
    const root = createRoot(host);
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    onTestFinished(() => {
      act(() => root.unmount());
      set({ sessionSummaries });
      vi.unstubAllGlobals();
    });
    set({ sessionSummaries: [
      { ...base, session_id: "running", title: "Running Agent", status: "working", state: "working", updated_at: "2026-01-01T12:00:00Z" },
      { ...base, session_id: "idle-stop", title: "Unread Agent", state: "unread", updated_at: "2026-01-01T13:00:00Z" },
      { ...base, session_id: "stopped", title: "Stopped Agent", updated_at: "2026-01-01T14:00:00Z" },
    ] });
    const action = vi.fn();
    act(() => root.render(createElement(TaskAgentFields, {
      draft: { id: "task", title: "Example", prompt: "", repeat: "once", enabled: true,
        agent_target: { machine_id: "box", mode: "reuse_agent" } },
      disabled: false, busyFresh: false, onChange: action, onStartOver: action, onOpenAgent: action,
    })));
    expect([...host.querySelectorAll<HTMLButtonElement>("[role=combobox]")].flatMap(selectOptions).filter((option) => option.value && option.value !== "box")
      .map((option) => [option.value, option.textContent])).toEqual([
      ["idle-stop", "Unread Agent"],
      ["running", `Running Agent · ${stateName("working")}`],
      ["stopped", `Stopped Agent · ${stateName("offline")}`],
    ]);
  });
});
