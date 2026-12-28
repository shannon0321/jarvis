import { describe, expect, it } from "vitest";
import { t } from "../../i18n";
import { ASSISTANT_TABS, redirectLegacySettings, settingsAt, TAB_GROUPS, TAB_INFO, TABS } from "./nav";
import { settingsHref } from "../../lib/settings-href";

describe("settings location", () => {
  it("names no category on plain /settings: the phone's list (通用 on a wide screen)", () => {
    expect(settingsAt("")).toEqual({ tab: null, sub: null, section: null });
    expect(settingsAt("?tab=nope")).toEqual({ tab: null, sub: null, section: null });
  });
  it("opens the root for a link to a category that was removed", () => {
    for (const tab of ["persona", "agents", "hub", "channels", "connectors", "extensions", "plugins", "knowledge", "labs", "prompts", "shortcuts", "sources", "managers", "avatar", "claude", "translate", "assistant", "sent"]) {
      expect(settingsAt(`?tab=${tab}`), tab).toEqual({ tab: null, sub: null, section: null });
      expect(redirectLegacySettings(`?tab=${tab}`, ""), tab).toBeNull();
    }
  });
  it("reads the category and the purpose its page has open", () => {
    expect(settingsAt("?tab=models&purpose=agent.triage", "#settings-model-config")).toEqual({ tab: "models", sub: "agent.triage", section: "model-config" });
    expect(settingsAt("?tab=devices&purpose=x")).toEqual({ tab: "devices", sub: null, section: null });
  });
  it("names 通用 on a phone, where /settings is the list, and keeps /settings for it on a wide screen", () => {
    expect(settingsHref("general", null, false)).toBe("/settings");
    expect(settingsHref("general", null, true)).toBe("/settings?tab=general");
    expect(settingsHref("models", "agent.new", false)).toBe("/settings?tab=models&purpose=agent.new");
    expect(settingsHref("devices", "ignored", true)).toBe("/settings?tab=devices");
  });
  it("preserves an explicit assistant owner in configuration links", () => {
    expect(settingsHref("models", "agent.new", false, "work", "model-config")).toBe("/settings?tab=models&purpose=agent.new&manager=work#settings-model-config");
  });
  it("round-trips every category through its URL", () => {
    for (const t of TABS) expect(settingsAt(settingsHref(t, null, true).split("?")[1] ?? "").tab).toBe(t);
  });
  it("redirects the old model configuration category to its section and preserves its destination", () => {
    expect(redirectLegacySettings("?tab=model-config&purpose=agent.triage&manager=work", "")).toBe("/settings?tab=models&purpose=agent.triage&manager=work#settings-model-config");
    expect(redirectLegacySettings("?tab=models&launcher=example&add=1", "")).toBeNull();
  });
  it("takes the old links to the rules on General to their own page, keeping the rest of the address", () => {
    expect(redirectLegacySettings("", "#settings-rules")).toBe("/settings?tab=rules");
    expect(redirectLegacySettings("?tab=general", "#settings-rules")).toBe("/settings?tab=rules");
    expect(redirectLegacySettings("?manager=work&tab=general", "#settings-rules")).toBe("/settings?manager=work&tab=rules");
    expect(redirectLegacySettings("?tab=rules", "#settings-rules")).toBeNull();
    expect(redirectLegacySettings("?tab=models", "#settings-rules")).toBeNull();
    expect(settingsAt("?tab=rules", "#settings-rules")).toEqual({ tab: "rules", sub: null, section: null });
    expect(settingsHref("rules", null, false)).toBe("/settings?tab=rules");
  });
  it("shows every category once, in two groups", () => {
    expect(TAB_GROUPS.flatMap((group) => group.tabs)).toEqual([...TABS]);
    expect(TAB_GROUPS.map((group) => [group.label, group.tabs.length])).toEqual([[t("settings-nav.group_basic"), 4], [t("settings-nav.group_yours"), 4]]);
    expect(TAB_GROUPS[1].tabs[0]).toBe("names");
    expect(TAB_INFO.rules.icon).toBe("bookmark");
    expect(TAB_INFO.wiring.icon).toBe("sliders");
  });
  it("scopes names, model, capability and connection settings to the selected assistant", () => {
    expect([...ASSISTANT_TABS]).toEqual(["names", "models", "wiring", "connections"]);
    expect(settingsAt("?tab=wiring&section=hooks")).toEqual({ tab: "wiring", sub: null, section: null });
    expect(settingsHref("wiring", null, false)).toBe("/settings?tab=wiring");
    expect(settingsAt("?tab=connections&connection=lab")).toMatchObject({ tab: "connections", sub: "lab" });
    expect(settingsHref("connections", "lab", false)).toBe("/settings?tab=connections&connection=lab");
  });
  it("gives every category a one-line hint and a mark of its own", () => {
    for (const k of TABS) expect(TAB_INFO[k].hint.trim()).not.toBe("");
    expect(new Set(TABS.map((k) => TAB_INFO[k].icon)).size).toBe(TABS.length);
    expect(TAB_INFO.models.label).toBe(t("settings-nav.tab_models"));
  });
});
