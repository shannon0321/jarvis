import { describe, expect, it } from "vitest";
import samples from "../../../spec/fixtures/wire/sessions.json";
import { sessionContextCompacting } from "./context-usage";
import { sessionOffersSlash } from "./harness-capabilities";
import { overviewContextReading } from "./session-overview-data";
import type { Session, SlashCommandCatalog } from "./types";

describe("standard CLI channel wire samples", () => {
  it("reads context, latest request usage and compaction without inspecting the CLI identity", () => {
    const wire = samples.find((sample) => sample.name === "session_turn_facets")!.input as { sessions: Session[] };
    const session = wire.sessions[0];
    for (const agent of ["claude", "codex", "agy", "future-adapter"]) {
      const row = { ...session, agent };
      const reading = overviewContextReading(row);
      expect(sessionOffersSlash(row)).toBe(true);
      expect(row.capabilities?.harness?.session_catalog).toBe(true);
      expect(reading.used_tokens).toBe(250);
      expect(reading.context_window).toBe(1000);
      expect(sessionContextCompacting(row)).toBe(true);
      expect(reading.input_tokens).toBe(210);
      expect(reading.output_tokens).toBe(12);
      expect(reading.cached_input_tokens).toBe(30);
    }
    expect(overviewContextReading({} as Session)).toMatchObject({
      input_tokens: undefined,
      output_tokens: undefined,
      cached_input_tokens: undefined,
    });
    expect(overviewContextReading({ facets: { context: { used: 0, source: "reported", output_tokens: 0 } } } as Session).output_tokens).toBe(0);
  });

  it("reads slash arguments and execution metadata from the advertised catalog", () => {
    const { commands } = samples.find((sample) => sample.name === "cli_slash_commands")!.input as SlashCommandCatalog;
    expect(commands).toEqual(expect.arrayContaining([
      expect.objectContaining({ name: "/compact", execution: "prompt" }),
      expect.objectContaining({ name: "/example-skill", argument_hint: "<path>", execution: "prompt" }),
    ]));
  });
});
