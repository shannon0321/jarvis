import { beforeAll, expect, it } from "vitest";
import { initI18n } from "../i18n";
import type { ModelTier } from "./model-config";
import { agentSetups, kindTitle } from "./model-uses";

beforeAll(() => initI18n("zh-Hans"));

const tier = (name: string, launcher: string, model: string, title?: string, description?: string): ModelTier => ({ name, launcher, model, effort: "max", title, description });
const read = (launcher: string, model: string, effort: string) => ({ engine: launcher.split("-")[0], model: model.toUpperCase(), effort, account: launcher.split("-")[0] });

it("has one line for each setup, with the kinds of work on it, a supervisor only where it runs on something else", () => {
  const tiers = [
    tier("backend", "claude-max", "opus", "后端"), tier("frontend", "claude", "opus", undefined, "前端（页面和图标）"), tier("simple", "claude-max", "opus", "简单任务"), tier("work_ops", "agy", "neon"),
    tier("supervisor-backend", "claude-max", "opus"), tier("supervisor-work_ops", "claude-max", "opus"),
  ];
  const got = agentSetups(tiers, { provider: "launcher.claude", model: "opus", effort: "max" }, read);
  expect(got.map((s) => [s.model, s.kinds, s.isDefault])).toEqual([["OPUS", ["后端", "前端", "简单任务", "work ops督办"], true], ["NEON", ["work ops"], false]]);
});

it("gives what a new Agent starts on otherwise a line of its own where nothing else runs on it, and needs no tiers", () => {
  expect(agentSetups([tier("backend", "claude-max", "opus", "后端")], { provider: "launcher.codex", model: "sol" }, read).map((s) => [s.model, s.kinds, s.isDefault])).toEqual([["OPUS", ["后端"], false], ["SOL", [], true]]);
  expect(agentSetups([], { provider: "launcher.claude", model: "opus" }, read)).toHaveLength(1);
  expect(agentSetups([], undefined, read)).toEqual([]);
});

it("calls a kind of work by its title, else by what is written of it", () => {
  expect([kindTitle(tier("a", "", "", " 后端 ")), kindTitle(tier("a", "", "", undefined, "公司开发：开发机上")), kindTitle(tier("mac-automation", "", ""))]).toEqual(["后端", "公司开发", "mac automation"]);
});
