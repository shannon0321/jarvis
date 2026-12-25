// @vitest-environment jsdom
// New agent's recent setups (#2134) against the rules in spec/fixtures/recents: every case of record, presets and a
// machine's model, then this browser's list.
import { beforeEach, describe, expect, it } from "vitest";
import fixture from "../../../spec/fixtures/recents/recent_setups.json";
import {
  loadRecentSetups, machineModel, MAX_RECENT_PRESETS, MAX_RECENT_SETUPS, presetHolds, presetKey, recentPresets, recentSetupsKey, recordSetup,
  rememberSetup, type RecentSetup,
} from "./recent-setups";

type Case = { name: string; operation: string; input: Record<string, unknown>; expected: Record<string, unknown> };
const cases = fixture.cases as Case[];
const of = (operation: string) => cases.filter((c) => c.operation === operation);

describe("recent setups (spec/fixtures/recents)", () => {
  it("has the fixture's limits", () => {
    expect(MAX_RECENT_SETUPS).toBe(fixture.max_entries);
    expect(MAX_RECENT_PRESETS).toBe(fixture.max_presets);
  });

  it("knows every operation the fixture has", () => {
    expect(new Set(cases.map((c) => c.operation))).toEqual(new Set(["record", "presets", "model"]));
  });

  describe("record", () => {
    for (const c of of("record")) {
      it(c.name, () => expect(recordSetup(c.input.before as RecentSetup[], c.input.setup as RecentSetup)).toEqual(c.expected.after));
    }
  });

  describe("presets", () => {
    for (const c of of("presets")) {
      it(c.name, () => {
        const entries = c.input.entries as RecentSetup[];
        expect(recentPresets(entries, c.input.machine as string)).toEqual((c.expected.presets as number[]).map((i) => entries[i]));
      });
    }
  });

  describe("a machine's model", () => {
    for (const c of of("model")) {
      it(c.name, () => expect(machineModel(c.input.entries as RecentSetup[], c.input.machine as string, c.input.launcher as string)).toBe(c.expected.model));
    }
  });
});

const SETUP: RecentSetup = { machine: "mac-a", cwd: "/code/persona", launcher: "", model: "opus", agent_type: "claude", mode: "plan", effort: "high", at: "2026-11-09T03:00:00Z" };
const CODEX: RecentSetup = { machine: "home-c", cwd: "/code/data-pipeline", launcher: "codex", model: "gpt-5.5", agent_type: "codex", mode: "", effort: "", at: "2026-11-09T01:00:00Z" };

describe("this browser's list", () => {
  beforeEach(() => localStorage.clear());

  it("remembers the latest first, the same setup once", () => {
    rememberSetup(CODEX);
    rememberSetup(SETUP);
    expect(loadRecentSetups()).toEqual([SETUP, CODEX]);
    rememberSetup({ ...CODEX, at: "2026-11-09T06:00:00Z" });
    expect(loadRecentSetups()).toEqual([{ ...CODEX, at: "2026-11-09T06:00:00Z" }, SETUP]);
  });

  it("keeps only well-formed setups and only their fields", () => {
    localStorage.setItem(recentSetupsKey(), JSON.stringify([{ ...SETUP, prompt: "never kept" }, { machine: "x" }, "junk", null]));
    expect(loadRecentSetups()).toEqual([SETUP]);
    localStorage.setItem(recentSetupsKey(), "{not json");
    expect(loadRecentSetups()).toEqual([]);
  });

  it("keeps one list per hub sub-path", () => {
    expect(recentSetupsKey("")).toBe("persona.recentSetups");
    expect(recentSetupsKey("/hub-b")).toBe("persona.recentSetups./hub-b");
  });
});

describe("recentPresets", () => {
  it("leaves out what the computer can't run before it counts three", () => {
    const entries = ["gone-a", "gone-b", "gone-c", "claude", "codex"].map((launcher, i) => ({ ...SETUP, launcher, model: `m${i}` }));
    expect(recentPresets(entries, "mac-a", (s) => !s.launcher.startsWith("gone")).map((s) => s.launcher)).toEqual(["claude", "codex"]);
  });
});

describe("presetHolds", () => {
  const form = { launcher: "", model: "opus", mode: "plan", effort: "high" };
  it("is what the preset put in, whatever the folder", () => {
    expect(presetHolds(SETUP, form)).toBe(true);
    expect(presetHolds(SETUP, { ...form, model: "" })).toBe(false);
    expect(presetHolds(SETUP, { ...form, effort: "" })).toBe(false);
    expect(presetHolds(SETUP, { ...form, mode: "default" })).toBe(false);
  });
  it("leaves mode and effort out for an agent that has none", () => {
    expect(presetHolds(CODEX, { launcher: "codex", model: "gpt-5.5", mode: "plan", effort: "" })).toBe(true);
  });
  it("names a preset by what it puts back, not by its folder or time", () => {
    expect(presetKey(SETUP)).toBe(presetKey({ ...SETUP, cwd: "/code/other", at: "2026-11-10T00:00:00Z" }));
    expect(presetKey(SETUP)).not.toBe(presetKey({ ...SETUP, model: "sonnet" }));
  });
});
