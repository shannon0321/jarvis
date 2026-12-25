import { describe, expect, it } from "vitest";
import { PERSONA_SERVERS } from "./compatibility";
import { canonicalizeMcpToolName, toolKindFor } from "./tool-registry";
import { toolDisplayName } from "./turn-labels";

describe("canonicalizeMcpToolName", () => {
  it("spells Persona's own tools in the double-underscore form", () => {
    for (const server of PERSONA_SERVERS) {
      for (const name of [`mcp_${server}_notify_user`, `mcp_${server}_0c671287_notify_user`]) {
        expect(canonicalizeMcpToolName(name)).toBe("mcp__persona__notify_user");
      }
    }
  });

  it("reads Antigravity's spelling of a Persona tool, with or without its digest", () => {
    expect(canonicalizeMcpToolName("mcp_persona_task_plan")).toBe("mcp__persona__task_plan");
    expect(canonicalizeMcpToolName("mcp_persona_a1b2c3d4_agent_read")).toBe("mcp__persona__agent_read");
  });

  it("keeps another server's tool as written", () => {
    for (const name of ["mcp_github_get_pr", "mcp_github_0c671287_get_pr", "mcp_personal_notes_read", "mcp__github__get_pr"]) {
      expect(canonicalizeMcpToolName(name)).toBe(name);
      expect(toolKindFor(name)).toBe("mcp");
    }
    expect(toolDisplayName("mcp_github_get_pr")).toBe("mcp_github_get_pr");
  });
});
