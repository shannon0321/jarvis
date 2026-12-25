/// <reference types="node" />
// A first-screen file that links to Settings needs only the URL: importing settingsHref
// from nav.ts put nav.ts and the words of every category (its TAB_INFO list, built at load) on every first screen.
import { describe, expect, it } from "vitest";
import startup from "../../i18n/startup-namespaces.json";
import { settingsHref } from "../../lib/settings-href";
import * as nav from "./nav";

describe("settingsHref", () => {
  it("keeps nav.ts and its category words off the first screen", () => {
    expect(startup.filter((key) => key === "settings-nav.hint_" || key.startsWith("settings-nav.tab_"))).toEqual([]);
  });

  it("builds URLs the Settings view can open", () => {
    expect(settingsHref("general", null, false)).toBe("/settings");
    expect(settingsHref("general", null, true)).toBe("/settings?tab=general");
    expect(settingsHref("models", "a b", false, "m1")).toBe("/settings?tab=models&purpose=a%20b&manager=m1");
    expect(settingsHref("models", "ignored", false, null, "providers")).toBe("/settings?tab=models&purpose=ignored#settings-providers");
    expect(nav.settingsAt("?tab=models&purpose=x")).toEqual({ tab: "models", sub: "x", section: null });
  });
});
