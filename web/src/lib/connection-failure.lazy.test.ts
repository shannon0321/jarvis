// Home is lazy-loaded and classifies offline computers via classifyConnection without pulling node-health.ts or its
// check and feature words onto the first screen (the module boundary is a rule of scripts/dependency-graph.mjs).
import { describe, expect, it } from "vitest";
import startup from "../i18n/startup-namespaces.json";
import { classifyConnection } from "./connection-failure";
import * as health from "./node-health";

describe("classifyConnection", () => {
  it("keeps node-health.ts's check and feature words off the first screen", () => {
    const healthKeys = startup.filter((key) => key.startsWith("node-health."));
    expect(healthKeys).toEqual([]);
  });

  it("is the function node-health.ts offers the machine pages", () => {
    expect(health.classifyConnection).toBe(classifyConnection);
  });
});
