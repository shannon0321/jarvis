import { describe, expect, it } from "vitest";
import type { LauncherModels } from "./launcher-models";
import { knownModelNames, levelInId, offeredModels, plainModel } from "./plain-model";

const claude: LauncherModels = { agent: "claude", models: [
  { id: "default", name: "Default (recommended)", resolved: "claude-opus-5-6[1m]", default: true },
  { id: "opus", name: "Claude Opus", resolved: "claude-opus-5-6" },
  { id: "sonnet", name: "Claude Sonnet", resolved: "claude-sonnet-5-5-20261001" },
  { id: "claude-opus-4-8", name: "Opus 4.8", secondary: true },
  { id: "my-own", name: "my-own", custom: true },
] };
const codex: LauncherModels = { agent: "codex", models: [{ id: "gpt-6.2-sol", name: "GPT-6.2-Sol", default: true }, { id: "gpt-6.1-terra", name: "GPT-6.1 Terra" }] };
const agy: LauncherModels = { agent: "agy", models: [{ id: "gemini-4-neon-high", name: "Gemini 4 Neon (High)", default: true }, { id: "gemini-4-flash", name: "Gemini 4 Flash" }] };
const known = knownModelNames([claude, codex, agy]);

describe("a model by the name a person knows", () => {
  it("is what its maker calls it, whatever its id says besides", () => {
    expect(known).toEqual(["Opus 5.6", "Sonnet 5.5", "Opus 4.8", "GPT-6.2 Sol", "GPT-6.1 Terra", "Gemini 4 Neon", "Gemini 4 Flash"]);
    expect(["claude-opus-5-6", "claude-opus-5-6[1m]", "claude-sonnet-5-5-20261001", "gpt-6.2-astra", "gemini-4-neon-xhigh"].map((id) => plainModel(id))).toEqual(["Opus 5.6", "Opus 5.6", "Sonnet 5.5", "GPT-6.2 Astra", "Gemini 4 Neon"]);
    expect([plainModel("opus", claude), plainModel("default", claude), plainModel("gemini-4-neon-xhigh", agy)]).toEqual(["Opus 5.6", "Opus 5.6", "Gemini 4 Neon"]);
  });

  it("is read out of a gateway's own id with the makers' names, and never taken for another version", () => {
    expect(["relay-gpt-6-2-sol-max", "relay-gpt-6.2-sol-mini", "team/claude-opus-5-6", "relay-gemini-4-flash-20261105"].map((id) => plainModel(id, null, known))).toEqual(["GPT-6.2 Sol", "GPT-6.2 Sol Mini", "Opus 5.6", "Gemini 4 Flash"]);
    expect(plainModel("relay-gemini-4-flash-2-low", null, known)).toBe("Relay Gemini 4 Flash 2");
  });

  it("is the name somebody gave it, else its id's words", () => {
    expect(plainModel("deepseek-v4-1-flash")).toBe("Deepseek V4.1 Flash");
    expect(plainModel("deepseek-v4-1-flash", { agent: "claude", models: [{ id: "deepseek-v4-1-flash", name: "DeepSeek V4.1 Flash" }] })).toBe("DeepSeek V4.1 Flash");
    expect([plainModel("Gemini 4 Neon (High)"), plainModel(""), plainModel("default"), plainModel("glm-5-2")]).toEqual(["Gemini 4 Neon", "", "", "GLM 5.2"]);
  });

  it("stands once in what a launcher offers, without its default entry, what it keeps back and typed ids", () => {
    expect(offeredModels(claude, known)).toEqual(["Opus 5.6", "Sonnet 5.5"]);
    expect(offeredModels({ agent: "claude", models: [{ id: "opus", name: "Opus", resolved: "relay-gpt-6-2-sol" }, { id: "haiku", name: "Haiku", resolved: "relay-gpt-6-2-sol-low" }] }, known)).toEqual(["GPT-6.2 Sol"]);
    expect(offeredModels(null)).toEqual([]);
  });

  it("knows the level that an id carries", () => {
    expect(["gemini-4-neon-xhigh", "gpt-6.2-sol", "claude-opus-5-6-20261101", "relay-gpt-6-2-sol-max"].map(levelInId)).toEqual(["xhigh", "", "", "max"]);
  });
});
