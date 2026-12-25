// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { changeKnowledgeRule, readKnowledgeRules } from "../../lib/knowledge-store";
import { toast } from "../../lib/toast";
import type { KnowledgeRules as Rules } from "../../lib/types";
import { KnowledgeRules } from "./KnowledgeRules";

vi.mock("../../lib/knowledge-store", () => ({ readKnowledgeRules: vi.fn(), changeKnowledgeRule: vi.fn() }));
vi.mock("../../lib/toast", async (orig) => ({ ...(await orig<typeof import("../../lib/toast")>()), toast: vi.fn() }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const rule = (page: string, text: string, scope: string) => ({
  page, rule: text, applies_to: scope, since: "2026-01-02", quotes: [`odc_1234567890ab: ${text} yes`],
});
const rules: Rules = {
  rules: [rule("a.md", "Delete before you add.", "global"), rule("b.md", "Ask before you send.", "global"), rule("c.md", "Group the sidebar.", "repo:persona")],
  ended: [rule("d.md", "An old way.", "global")],
};

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  vi.mocked(readKnowledgeRules).mockResolvedValue(rules);
  vi.mocked(changeKnowledgeRule).mockResolvedValue({ rules: [], ended: [] });
  vi.mocked(toast).mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent === text)!;

describe("the owner's rules in Settings", () => {
  it("lists one line per rule under its scope, and shows what a rule rests on once it is opened", async () => {
    await act(async () => root.render(<KnowledgeRules />));
    const scopes = [...host.querySelectorAll("[data-rule-scope]")].map((s) => [s.querySelector("h3")!.textContent, s.querySelectorAll("li").length]);
    expect(scopes).toEqual([[t("knowledge-settings.all_work"), 2], ["persona", 1]]);
    expect(host.textContent).not.toContain("odc_1234567890ab");
    expect(host.textContent).not.toContain("a.md");
    await act(async () => button("Delete before you add.").click());
    expect(host.textContent).toContain(t("knowledge-settings.card_answer", { text: "Delete before you add. yes" }));
    expect(host.textContent).not.toContain("odc_1234567890ab");
  });

  it("ends a rule with an undo, and restores one that was ended", async () => {
    await act(async () => root.render(<KnowledgeRules />));
    await act(async () => button("Group the sidebar.").click());
    await act(async () => button(t("knowledge-settings.end")).click());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({ op: "end", page: "c.md" });
    const [message, , action] = vi.mocked(toast).mock.lastCall!;
    expect(message).toBe(t("knowledge-settings.ended_toast"));
    vi.mocked(changeKnowledgeRule).mockResolvedValue(rules);
    await act(async () => action!.run());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({ op: "restore", page: "c.md" });

    await act(async () => button(t("knowledge-settings.ended", { count: 1 })).click());
    await act(async () => button("An old way.").click());
    await act(async () => button(t("knowledge-settings.restore")).click());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({ op: "restore", page: "d.md" });
  });

  it("says how to make a rule while there is none", async () => {
    vi.mocked(readKnowledgeRules).mockResolvedValue({ rules: [], ended: [] });
    await act(async () => root.render(<KnowledgeRules />));
    expect(host.textContent).toContain(t("knowledge-settings.rules_empty"));
    expect(host.querySelector("li")).toBeNull();
  });
});
