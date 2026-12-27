import { readFileSync } from "node:fs";
import ts from "typescript";
import { expect, test } from "vitest";
import type { HarnessCapabilities } from "./harness-caps-wire";
import { harnessCapabilities } from "./harness-capabilities";
import { startPicks } from "./launcher-models";
import { canSwitchModel } from "./model-switch";
import { canShowTerminal } from "./session-view";
import type { Session } from "./types";

const modules = [
  ...["agent-archives", "agent-resume", "assistant-chat", "header-mode", "launcher-models", "model-config-execution",
    "model-panel", "model-switch", "new-agent", "new-agent-delivery", "new-agent-panel",
    "session-actions", "session-models", "session-panel", "session-view", "turn-upcast"].map((name) => `src/lib/${name}.ts`),
  // Views that read harness behavior and launcher identity through lib/harness-capabilities.ts and lib/agent-kind.ts.
  "src/views/Settings.tsx", "src/views/chat/SessionDialogs.tsx",
];
const cliNames = new Set(["agy", "codex"]);

test("harness behavior modules do not dispatch on CLI names", () => {
  const matches: string[] = [];
  for (const path of modules) {
    const source = ts.createSourceFile(path, readFileSync(path, "utf8"), ts.ScriptTarget.Latest, true);
    function visit(node: ts.Node): void {
      if (ts.isStringLiteralLike(node) && !ts.isLiteralTypeNode(node.parent) && cliNames.has(node.text)) {
        const { line } = source.getLineAndCharacterOfPosition(node.getStart(source));
        matches.push(`${path}:${line + 1} ${node.text}`);
      }
      ts.forEachChild(node, visit);
    }
    visit(source);
  }
  expect(matches).toEqual([]);
});

test("an unfamiliar harness can advertise model, terminal and assistant support", () => {
  const harness: HarnessCapabilities = {
    send_while_busy: "native_queue",
    model_switch_policy: "next_turn",
    supports_terminal_view: true,
    assistant_backend: true,
  };
  const session = {
    machine_id: "machine", session_id: "session", title: "", cwd: "/workspace", status: "idle", agent: "custom-harness",
    source_kind: "runtime", capabilities: { send: true, model: false, terminal: false, harness },
  } satisfies Session;
  expect(harnessCapabilities(session)).toBe(harness);
  expect(canSwitchModel(session)).toBe(true);
  expect(canShowTerminal(session)).toBe(true);
  const legacy = { ...session, capabilities: { send: true, model: false, terminal: false } };
  expect(canSwitchModel(legacy)).toBe(false);
  expect(canShowTerminal(legacy)).toBe(false);
});

test("a launcher advertises the efforts it accepts at start", () => {
  const options = {
    agent: "custom-harness", model: "", list: undefined,
    launcher: { harness: { send_while_busy: "reject", model_switch_policy: "live", supported_efforts: ["high"] } },
  };
  expect(startPicks({ ...options, effort: "high" })).toEqual({ effort: "high" });
  expect(startPicks({ ...options, effort: "low" })).toEqual({});
});

test("a launcher advertises whether it accepts a manually entered model ID", () => {
  expect(startPicks({ agent: "custom-harness", model: "vendor/model-1", effort: "", list: { agent: "custom-harness", models: [], allow_typed_model: true } }))
    .toEqual({ model: "vendor/model-1" });
  expect(startPicks({ agent: "custom-harness", model: "vendor/model-1", effort: "", list: { agent: "custom-harness", models: [], allow_typed_model: false } }))
    .toEqual({});
});
