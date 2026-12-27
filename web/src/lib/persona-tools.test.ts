// Persona's own tools in the chat's words, held to the tools the server really offers: its goldens list each one with
// its input (server/internal/assistant/testdata/prompts/mcp_language.*.golden).
import { readdirSync, readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import en from "../i18n/locales/en/lib-turns.json";
import zh from "../i18n/locales/zh-Hans/lib-turns.json";
import { personaCall, personaCallTarget, personaSubject, personaTool } from "./turn-labels";
import type { Item } from "./types";

interface Offered { name: string; input_schema: { properties?: Record<string, unknown> } }
const GOLDENS = new URL("../../../server/internal/assistant/testdata/prompts/", import.meta.url);
const offered = new Map(readdirSync(GOLDENS).filter((file) => /^mcp_language\..+\.golden$/.test(file))
  .flatMap((file) => JSON.parse(readFileSync(new URL(file, GOLDENS), "utf8")) as Offered[]).map((tool) => [tool.name, tool]));
const call = (tool_name: string, tool_input: Record<string, unknown>, rest: Partial<Item> = {}): Item =>
  ({ id: "c", seq: 1, role: "assistant", kind: "tool_use", tool_use_id: "c", tool_name, tool_input, ...rest });

describe("Persona's own tools", () => {
  it("has words for every tool the server offers", () => {
    expect(offered.size).toBeGreaterThan(30);
    expect([...offered.keys()].filter((name) => !personaTool(`mcp__persona__${name}`))).toEqual([]);
  });

  it("takes what a call was about from an input the tool has", () => {
    const missing = [...offered.values()].filter(({ name, input_schema }) => {
      const about = personaTool(`mcp__persona__${name}`)?.about;
      return about && !(about in (input_schema.properties ?? {}));
    });
    expect(missing.map(({ name }) => name)).toEqual([]);
  });

  it("says two different acts in two different ways", () => {
    const verbs = (words: Record<string, string>, ...names: string[]) => new Set(names.map((name) => words[personaTool(`mcp__persona__${name}`)!.verb])).size;
    for (const words of [en, zh] as Record<string, string>[]) {
      expect(verbs(words, "decision_get", "decision_complete", "decision_request")).toBe(3);
      expect(verbs(words, "inbox_list", "inbox_mark")).toBe(2);
      expect(verbs(words, "watch_register", "watch_list", "watch_cancel")).toBe(3);
      expect(verbs(words, "lease_acquire", "lease_release", "lease_list")).toBe(3);
      expect(verbs(words, "persona_call", "tool_info")).toBe(2);
    }
  });

  it("names an Agent or a task by its title, and says nothing where that is not known: never the id", () => {
    const read = personaCall(call("mcp__persona__agent_read", { session_id: "0123abcd-0000-4000-8000-000000000000", turns: 2 }))!;
    expect(personaCallTarget(read)).toEqual({ of: "session", id: "0123abcd-0000-4000-8000-000000000000" });
    expect(personaSubject(read, "Export fix")).toBe("Export fix");
    expect(personaSubject(read)).toBe("");
    const review = personaCall(call("mcp__persona__persona_call", { name: "task_review", arguments: JSON.stringify({ todo_id: "todo_1", accept: "ok" }) }))!;
    expect(personaCallTarget(review)).toEqual({ of: "todo", id: "todo_1" });
    // by an id or an enum no row ever leads with
    expect(personaSubject(personaCall(call("mcp__persona__agents_list", { state: "working" }))!)).toBe("");
    expect(personaSubject(personaCall(call("mcp__persona__decision_get", { id: "odc_1" }))!)).toBe("");
    // nor by a tool or a resource it only loads or holds
    expect(personaSubject(personaCall(call("mcp__persona__persona_call", { query: "todo_get" }))!)).toBe("");
    expect(personaSubject(personaCall(call("mcp__persona__tool_info", { name: "task_plan" }))!)).toBe("");
    expect(personaSubject(personaCall(call("mcp__persona__lease_acquire", { key: "deploy" }))!)).toBe("");
  });

  it("says a page by its name, a report by its first line", () => {
    const about = (name: string, input: Record<string, unknown>) => personaSubject(personaCall(call(`mcp__persona__${name}`, input))!);
    expect(about("knowledge_read", { ref: "knowledge/entities/runbooks/collector_retry.md@f16b1e5b", section: "Retry" })).toBe("collector retry");
    expect(about("knowledge_create", { markdown: "# Collector retry\n\nAt most three." })).toBe("Collector retry");
    expect(about("report_to_supervisor", { kind: "progress", text: "The cause is found.\nTests next." })).toBe("The cause is found.");
    expect(about("knowledge_search", { query: "collector retry" })).toBe("collector retry");
  });

  it("knows its own tools by a bare name only where no kind says that it is another CLI's", () => {
    expect(personaCall(call("todo_get", { id: "todo_1" }))?.tool.did).toBe("tasks");
    expect(personaCall(call("todo_get", { id: "1" }, { facets: { tool: { kind: "plan", name: "todo_get" } } } as Partial<Item>))).toBeUndefined();
    expect(personaCall(call("mcp__github__todo_get", { id: "1" }))).toBeUndefined();
  });
});
