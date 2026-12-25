import { describe, expect, it } from "vitest";
import { agentId, agentLetter, agentName, isMarked, markId, resumeProgram, sessionAgent, sessionAgentName } from "./agent-kind";

describe("agentId", () => {
  it("reads nothing as Claude Code and folds the other names of a program into one", () => {
    expect(["", undefined, null, "claude", "Claude-Code", " claudecode "].map(agentId)).toEqual(Array(6).fill("claude"));
    expect(["codex", "Codex-CLI"].map(agentId)).toEqual(["codex", "codex"]);
  });

  it("folds a name written with spaces or underscores, as a provider's label may be (#8142)", () => {
    expect(["Codex CLI", "codexcli", "codex_cli", "Claude Code"].map(agentId)).toEqual(["codex", "codex", "codex", "claude"]);
  });

  it("keeps any other agent as it is, including ones older nodes reported", () => {
    expect(["agy", "amp", "pi", "omp", "opencode", "cursor-agent", "gemini-cli"].map(agentId))
      .toEqual(["agy", "amp", "pi", "omp", "opencode", "cursor-agent", "gemini-cli"]);
    expect(["amp", "pi", "omp", "opencode", "cursor", "gemini", "grok", "dsh", "kimi", "copilot"].some(isMarked)).toBe(false);
  });
});

describe("agentName", () => {
  it("names the known agents by their product", () => {
    expect(["claude", "codex", "agy"].map((a) => agentName(a))).toEqual(["Claude Code", "Codex", "Antigravity CLI"]);
    expect(agentName("")).toBe("Claude Code");
  });

  it("calls an agent the app does not know by its runtime's label, else as reported", () => {
    expect(agentName("dsh", "DSH")).toBe("DSH");
    expect(agentName("amp")).toBe("amp");
    // rows of agents the app no longer knows keep what they reported
    expect(["pi", "omp", "opencode", "cursor"].map((a) => agentName(a))).toEqual(["pi", "omp", "opencode", "cursor"]);
    expect(agentName("omp", "Oh My Pi")).toBe("Oh My Pi");
  });
});

describe("sessionAgent", () => {
  it("is Codex for a thread read off the app-server or its history, whatever it reports", () => {
    expect(sessionAgent({ source_kind: "codex_app_server" }).agent).toBe("codex");
    expect(sessionAgent({ agent: "claude", source_kind: "codex_history" }).agent).toBe("codex");
    expect(sessionAgent({ agent: "amp", agent_label: "x" })).toEqual({ agent: "amp", label: "x", surface: undefined });
    expect(sessionAgent({ agent: "claude", agent_surface: "cli" }).surface).toBe("cli");
    expect(sessionAgent({ agent: "codex", agent_surface: "desktop" }).surface).toBe("desktop");
    expect(sessionAgent({ agent: "codex", agent_surface: "sdk" }).surface).toBeUndefined();
  });

  it("keeps a runtime's own agent as it reports it", () => {
    expect(sessionAgent({ source_kind: "runtime", agent: "dsh", agent_label: "DSH" }).agent).toBe("dsh");
  });

  it("names a session's agent by its product, else its runtime's label", () => {
    expect(sessionAgentName({ source_kind: "runtime", agent: "grok", agent_label: "Grok" })).toBe("Grok");
    expect(sessionAgentName({ source_kind: "runtime", agent: "kimi" })).toBe("kimi");
    expect(sessionAgentName({ source_kind: "runtime", agent: "claude", agent_label: "My Claude" })).toBe("Claude Code");
  });
});

describe("markId", () => {
  it("draws the mark a name says when the agent has none of its own (#8142)", () => {
    expect(["Claude Code", "Codex", "Antigravity"].map((l) => markId("acme", l))).toEqual(["claude", "codex", "agy"]);
    expect(markId("acme", "Claude Code · Official")).toBe("claude");
    expect(["Google Antigravity", "antigravity-cli"].map((name) => markId(name))).toEqual(["agy", "agy"]);
    expect(["Cursor", "OpenCode", "Pi", "Oh My Pi", "Gemini", "Grok"].map((l) => markId("acme", l))).toEqual(Array(6).fill("acme"));
    expect(markId("acme", "  ")).toBe("acme");
    expect(markId("acme", "· Official")).toBe("acme");
    expect(markId("acme")).toBe("acme");
    // an agent with a mark of its own keeps it, whatever its label says
    expect(markId("codex", "Antigravity")).toBe("codex");
    expect(markId("dsh", "DSH")).toBe("dsh");
  });
});

describe("agentLetter", () => {
  it("is the first letter or digit, upper case", () => {
    expect(["dsh", "  amp", "-x", "3d", "小车"].map(agentLetter)).toEqual(["D", "A", "X", "3", "小"]);
    expect(agentLetter("")).toBe("?");
  });
});

// What every client calls each agent (spec/fixtures/agent-names, #10042): the iPhone checks the same file.
describe("agent names", () => {
  it("are the shared fixture's, the product's own spelling", async () => {
    const { readFileSync } = await import("node:fs");
    const fixture = JSON.parse(readFileSync(new URL("../../../spec/fixtures/agent-names/names.json", import.meta.url), "utf8")) as { names: Record<string, string> };
    for (const [id, name] of Object.entries(fixture.names)) expect([id, agentName(id)]).toEqual([id, name]);
  });
});

describe("resumeProgram", () => {
  it("names the CLI's own resume command, and none for an agent without one", () => {
    expect(["", "claude", "claude-code"].map((agent) => resumeProgram({ agent }))).toEqual(Array(3).fill("claude --resume"));
    expect(["codex", "Codex-CLI"].map((agent) => resumeProgram({ agent }))).toEqual(Array(2).fill("codex resume"));
    expect(resumeProgram({ agent: "claude", source_kind: "codex_history" })).toBe("codex resume");
    expect(["agy", "antigravity", "something-else"].map((agent) => resumeProgram({ agent }))).toEqual(["", "", ""]);
  });
});
