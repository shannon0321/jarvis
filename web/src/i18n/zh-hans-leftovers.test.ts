// Simplified Chinese screens that still read English: the Agents filter's "Harness", the rename dialog's "标签名（herdr
// tab）", and the command palette's "Workspace · …" headings, which node-palette.ts wrote by hand. (herdr is an engine's name, kept as is; Claude's "(Recommended)" suffix is lib/answered.ts's.)
import { describe, expect, it } from "vitest";
import { t } from "./index";

describe("zh-Hans words that were English", () => {
  it("names an Agent's kind in Chinese where it is a filter", () => {
    expect(t("lib-agent-filter.filter_harness")).toBe("Agent 类型");
  });

  it("names the rename dialog's tab field in Chinese, herdr kept as the engine's name", () => {
    expect(t("chat-sessiondialogs.tab_name")).toBe("herdr 标签名");
  });

  it("heads the palette's node commands in the menus' words", () => {
    expect(t("lib-node-palette.section_pane", { name: "整理发布说明" })).toBe("窗格 · 整理发布说明");
    expect(t("lib-node-palette.section_tab", { name: "zsh" })).toBe("标签页 · zsh");
    expect(t("lib-node-palette.section_space", { name: "weather" })).toBe("空间 · weather");
  });
});
