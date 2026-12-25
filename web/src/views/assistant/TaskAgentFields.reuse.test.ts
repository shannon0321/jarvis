import { describe, expect, it } from "vitest";
import type { Session } from "../../lib/types";
import { isReusableAgent } from "./TaskAgentFields";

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
});
