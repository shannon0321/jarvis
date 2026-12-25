import { describe, expect, it } from "vitest";
import type { ModelProvider } from "../../lib/model-config";
import { chatEffortState } from "./ChatEffortSelect";

const models = [
  { id: "raw-a", name: "Alias A", efforts: ["low", "high"] },
  { id: "raw-b", name: "raw-b", efforts: [] },
  { id: "raw-none", name: "raw-none", efforts: [], no_effort: true },
  { id: "raw-efforts-only", name: "raw-efforts-only", efforts: ["low"] },
  { id: "raw-minimal", name: "raw-minimal", efforts: ["low"], all_efforts: ["minimal"] },
  { id: "raw-direct", name: "raw-direct", efforts: ["low", "high", "max"], all_efforts: ["minimal", "none", "low", "high", "ultra"] },
  { id: "constructor", efforts: ["low"], all_efforts: ["none", "low"] },
  { id: "gw/sonnet", efforts: ["low"], all_efforts: ["none", "low"] },
];
const chat: ModelProvider = { id: "api.chat", name: "Chat gateway", kind: "api", api: "chat", models, model_aliases: { sonnet: "gw/sonnet" } };

describe("a Chat connection's efforts, by its stored model capabilities", () => {
  it.each([
    // an empty list is unknown, not unsupported: the standard levels
    ["raw-b", ["off", "low", "medium", "high", "xhigh", "max"], { unsupported: false, unavailable: false, reported: false }],
    ["unlisted-model", ["off", "low", "medium", "high", "xhigh", "max"], { unsupported: false, unavailable: false, reported: false }],
    // only no_effort rules the control out
    ["raw-none", [], { unsupported: true, unavailable: false, reported: false }],
    // the exact list, without the levels a use's Save rejects, None shown as Off
    ["raw-direct", ["off", "low", "high"], { unsupported: false, unavailable: false, reported: true }],
    // reported levels none of which can be saved
    ["raw-minimal", [], { unsupported: false, unavailable: true, reported: true }],
    // efforts-only metadata keeps Off as a separate control
    ["raw-efforts-only", ["off", "low"], { unsupported: false, unavailable: false, reported: true }],
    // a legacy tier alias resolves to the stored model it stands for
    ["Sonnet[1m]", ["off", "low"], { unsupported: false, unavailable: false, reported: true }],
    // an inherited object property is no alias
    ["constructor", ["off", "low"], { unsupported: false, unavailable: false, reported: true }],
  ])("%s", (model, efforts, state) => {
    expect(chatEffortState(chat, model)).toEqual({ efforts, ...state });
  });
});
