// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { ApiError } from "../../lib/api";
import { changeKnowledgeRule, readKnowledgeRules } from "../../lib/knowledge-store";
import { prefillPersona } from "../../lib/outbox";
import { toast } from "../../lib/toast";
import type { KnowledgeRule, KnowledgeRules as Rules } from "../../lib/types";
import { KnowledgeRules } from "./KnowledgeRules";

vi.mock("../../lib/knowledge-store", () => ({ readKnowledgeRules: vi.fn(), changeKnowledgeRule: vi.fn() }));
vi.mock("../../lib/outbox", () => ({ prefillPersona: vi.fn(async () => {}) }));
vi.mock("../../lib/toast", async (orig) => ({ ...(await orig<typeof import("../../lib/toast")>()), toast: vi.fn() }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
// jsdom has no ResizeObserver, which the sliding row of scopes watches itself with
vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });

const rule = (page: string, text: string, scope: string, extra: Partial<KnowledgeRule> = {}): KnowledgeRule => ({
  page, rule: text, applies_to: scope, since: "2026-01-02", quotes: [`odc_1234567890ab: ${text} yes`], ...extra,
});
/** `n` rules of one scope, "<name> rule 1." and on. */
const many = (n: number, scope: string, name: string) => Array.from({ length: n }, (_, i) => rule(`${name}-${i + 1}.md`, `${name} rule ${i + 1}.`, scope));
const rules: Rules = {
  rules: [rule("a.md", "Delete before you add.", "global"), rule("b.md", "Ask before you send.", "global"), rule("c.md", "Group the sidebar.", "repo:persona")],
  ended: [rule("d.md", "An old way.", "global")],
};

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  vi.mocked(readKnowledgeRules).mockResolvedValue(rules);
  vi.mocked(changeKnowledgeRule).mockResolvedValue({ rules: [], ended: [] });
  vi.mocked(prefillPersona).mockClear();
  vi.mocked(toast).mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const mount = async (data: Rules = rules) => {
  vi.mocked(readKnowledgeRules).mockResolvedValue(data);
  await act(async () => root.render(<KnowledgeRules />));
};
const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent === text)!;
/** The line of the rule that says `text`. */
const line = (text: string) => [...host.querySelectorAll<HTMLButtonElement>("li > button")].find((b) => [...b.querySelectorAll("span")].some((s) => s.textContent === text))!;
const lines = (group: string) => [...host.querySelectorAll(`[data-settings-group="${group}"] li`)];
const pills = () => [...host.querySelectorAll(`[role="group"][aria-label="${t("knowledge-settings.scope_filter")}"] button`)].map((b) => b.textContent);
const search = () => host.querySelector<HTMLInputElement>("input");
const type = async (value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(search(), value);
    search()!.dispatchEvent(new Event("input", { bubbles: true }));
  });
};
const pages = () => [...host.querySelectorAll("[data-pages] > span")].map((s) => s.textContent);
const status = (page: number, of: number, count: number) => t("knowledge-settings.page_status", { page, pages: of, count });
const summary = () => host.querySelector("[data-rule-summary]")?.textContent;

describe("the owner's rules in Settings", () => {
  it("keeps a handful of rules plain: one line each, no search, filter or pages", async () => {
    await mount();
    expect(lines("rules")).toHaveLength(3);
    expect(search()).toBeNull();
    expect(pills()).toEqual([]);
    expect(pages()).toEqual([]);
    expect(summary()).toBe(`${t("knowledge-settings.active_count", { count: 3 })} · ${t("knowledge-settings.scope_count", { count: 2 })}`);
    // each line names its scope while rules of two stand together; all work comes first
    expect(line("Delete before you add.").textContent).toContain(t("knowledge-settings.all_work"));
    expect(line("Group the sidebar.").textContent).toContain("persona");
    expect(host.textContent).not.toContain("odc_1234567890ab");
    expect(host.textContent).not.toContain("a.md");
    await act(async () => line("Delete before you add.").click());
    expect(line("Delete before you add.").getAttribute("aria-expanded")).toBe("true");
    expect(host.textContent).toContain(t("knowledge-settings.card_answer", { text: "Delete before you add. yes" }));
    expect(host.textContent).not.toContain("odc_1234567890ab");
    // one line open at a time
    await act(async () => line("Group the sidebar.").click());
    expect([...host.querySelectorAll('li > button[aria-expanded="true"]')]).toEqual([line("Group the sidebar.")]);
  });

  it("names the rules about handing out work", async () => {
    await mount({ rules: many(3, "dispatch", "one"), ended: [] });
    expect(summary()).toBe(`${t("knowledge-settings.active_count", { count: 3 })} · ${t("knowledge-settings.dispatch_scope")}`);
  });

  it("names the one scope in its count and not on each line", async () => {
    await mount({ rules: many(3, "repo:persona", "one"), ended: [] });
    expect(summary()).toBe(`${t("knowledge-settings.active_count", { count: 3 })} · persona`);
    expect(line("one rule 1.").textContent).toBe("one rule 1.");
  });

  it("searches and filters by scope from eight rules, on one page up to twelve", async () => {
    await mount({ rules: [...many(5, "global", "all"), ...many(3, "repo:beta", "beta"), ...many(4, "repo:alpha", "alpha")], ended: [] });
    expect(lines("rules")).toHaveLength(12);
    expect(pages()).toEqual([]);
    expect(pills()).toEqual([`${t("knowledge-settings.scope_all")}12`, `${t("knowledge-settings.all_work")}5`, "alpha4", "beta3"]);
    await act(async () => button("alpha4").click());
    expect(button("alpha4").getAttribute("aria-pressed")).toBe("true");
    // R5: active scope filter chip is flat (rounded-chip bg-accent-tint font-medium text-ink, no shadow-btn)
    expect(button("alpha4").className).toContain("rounded-chip");
    expect(button("alpha4").className).toContain("bg-accent-tint");
    expect(button("alpha4").className).toContain("font-medium");
    expect(button("alpha4").className).toContain("text-ink");
    expect(button("alpha4").className).not.toContain("shadow-btn");
    expect(button("alpha4").className).not.toContain("rounded-control");
    expect(lines("rules")).toHaveLength(4);
    expect(line("alpha rule 1.").textContent).toBe("alpha rule 1."); // its scope is picked, so the line does not say it again
    await act(async () => button(`${t("knowledge-settings.scope_all")}12`).click());
    // the rule's words, the owner's words and the scope's name
    await type("RULE 2.");
    expect(lines("rules").map((li) => li.textContent)).toHaveLength(3);
    await type("beta rule 3. yes");
    expect(lines("rules")).toHaveLength(1);
    await type("Alpha");
    expect(lines("rules")).toHaveLength(4);
    await type("odc_1234"); // the card's id is not searched
    expect(lines("rules")).toHaveLength(0);
    expect(host.textContent).toContain(t("knowledge-settings.no_match"));
    await act(async () => button(t("settings.clear_search")).click());
    expect(search()!.value).toBe("");
    expect(lines("rules")).toHaveLength(12);
  });

  it("turns pages of ten past twelve rules, from the first page after a search", async () => {
    await mount({ rules: many(20, "global", "all"), ended: [] });
    expect(lines("rules")).toHaveLength(10);
    expect(pages()).toEqual([status(1, 2, 20)]);
    expect(button(t("settings.previous")).disabled).toBe(true);
    await act(async () => button(t("settings.next")).click());
    expect(pages()).toEqual([status(2, 2, 20)]);
    expect(line("all rule 11.")).toBeTruthy();
    expect(button(t("settings.next")).disabled).toBe(true);
    await type("all rule");
    expect(pages()).toEqual([status(1, 2, 20)]);
  });

  it("goes back a page when the last rule of the last page ends", async () => {
    const all = many(21, "global", "all");
    await mount({ rules: all, ended: [] });
    await act(async () => button(t("settings.next")).click());
    await act(async () => button(t("settings.next")).click());
    expect(lines("rules")).toHaveLength(1);
    vi.mocked(changeKnowledgeRule).mockResolvedValue({ rules: all.slice(0, 20), ended: [all[20]] });
    await act(async () => line("all rule 21.").click());
    await act(async () => button(t("knowledge-settings.end")).click());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({ op: "end", page: "all-21.md" });
    expect(pages()).toEqual([status(2, 2, 20)]);
    expect(lines("rules")).toHaveLength(10);
  });

  it("keeps a hundred rules to a page, with the scopes past the fourth in a menu", async () => {
    await mount({
      rules: [...many(30, "global", "all"), ...many(25, "repo:persona", "persona"), ...many(18, "repo:gateway", "gateway"),
        ...many(12, "repo:console", "console"), ...many(8, "repo:docs", "docs"), ...many(4, "repo:infra", "infra"), ...many(3, "repo:ops", "ops")],
      ended: many(14, "global", "old"),
    });
    expect(lines("rules")).toHaveLength(10);
    expect(pages()).toEqual([status(1, 10, 100)]);
    expect(pills()).toEqual([`${t("knowledge-settings.scope_all")}100`, `${t("knowledge-settings.all_work")}30`, "persona25", "gateway18", "console12",
      t("knowledge-settings.more_scopes", { count: 3 })]);
    await act(async () => host.querySelector<HTMLButtonElement>("[data-more-scopes]")!.click());
    const items = [...document.body.querySelectorAll<HTMLElement>('[role="menuitemradio"]')];
    expect(items.map((item) => item.textContent)).toEqual(["docs8", "infra4", "ops3"]);
    await act(async () => items[1].click());
    expect(host.querySelector("[data-more-scopes]")!.textContent).toBe("infra4");
    expect(host.querySelector("[data-more-scopes]")!.getAttribute("aria-pressed")).toBe("true");
    expect(lines("rules")).toHaveLength(4);
    expect(pages()).toEqual([]);
    // the ended ones are folded, and in pages of their own
    expect(lines("rules-ended")).toHaveLength(0);
    await act(async () => button(t("knowledge-settings.ended", { count: 14 })).click());
    expect(lines("rules-ended")).toHaveLength(10);
    expect(pages()).toEqual([status(1, 2, 14)]);
  });

  it("puts the disputed rules first and apart, each rule once", async () => {
    const all = [...many(12, "global", "all"), rule("x.md", "Ship on Fridays.", "global", { disputed: ["Fridays are for fixes."] }),
      rule("y.md", "Group the sidebar.", "repo:persona", { disputed: ["By time reads better."] })];
    await mount({ rules: all, ended: [] });
    expect(host.querySelector('[data-settings-group="rules-disputed"] h2')!.textContent).toBe(t("knowledge-settings.review", { count: 2 }));
    expect(lines("rules-disputed")).toHaveLength(2);
    expect(lines("rules")).toHaveLength(12);
    expect(host.querySelector('[data-settings-group="rules"] h2')!.textContent).toBe(t("knowledge-settings.others"));
    expect([...host.querySelectorAll("li")].filter((li) => li.textContent!.includes("Ship on Fridays."))).toHaveLength(1);
    expect(summary()).toContain(t("knowledge-settings.active_count", { count: 14 }));
    expect(summary()).toContain(t("knowledge-settings.review_count", { count: 2 }));
    expect(host.querySelectorAll('[data-settings-group="rules-disputed"] li [role="img"]')).toHaveLength(2);
    expect(host.querySelector('[data-settings-group="rules"] li [role="img"]')).toBeNull();
    await act(async () => line("Ship on Fridays.").click());
    const why = [...host.querySelectorAll("p")].find((p) => p.textContent === t("knowledge-settings.disputed", { text: "Fridays are for fixes." }))!;
    expect(why.className).toContain("text-attention");
    // a search covers both parts
    await type("sidebar");
    expect(lines("rules-disputed")).toHaveLength(1);
    expect(lines("rules")).toHaveLength(0);
  });

  it("clears a rule's dispute in one press with an undo toast, and hides keep on undisputed rules", async () => {
    const disputedRule = rule("x.md", "Ship on Fridays.", "global", { disputed: ["2026-12-25: Fridays are for fixes."] });
    const cleanRule = rule("a.md", "Delete before you add.", "global");
    const keptRule = rule("x.md", "Ship on Fridays.", "global");
    await mount({ rules: [cleanRule, disputedRule], ended: [] });

    // Undisputed rules never offer the keep button.
    await act(async () => line("Delete before you add.").click());
    expect(button(t("knowledge-settings.keep"))).toBeUndefined();

    // Disputed rule offers keep; clicking sends clear_dispute and moves the rule out of review with an Undo toast.
    await act(async () => line("Ship on Fridays.").click());
    const clearedFromServer = ["2026-12-25: Fridays are for fixes.", "2026-12-26: Added concurrently."];
    vi.mocked(changeKnowledgeRule).mockResolvedValue({
      rules: [cleanRule, keptRule],
      ended: [],
      cleared_disputed: clearedFromServer,
    });
    await act(async () => button(t("knowledge-settings.keep")).click());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({ op: "clear_dispute", page: "x.md" });
    expect(lines("rules-disputed")).toHaveLength(0);
    expect(lines("rules")).toHaveLength(2);
    const [message, tone, action] = vi.mocked(toast).mock.lastCall!;
    expect(message).toBe(t("knowledge-settings.kept_toast"));
    expect(tone).toBe("ok");
    expect(action?.label).toBe(t("knowledge-settings.undo"));

    // Undo restores the exact cleared_disputed returned by the server.
    vi.mocked(changeKnowledgeRule).mockResolvedValue({
      rules: [cleanRule, rule("x.md", "Ship on Fridays.", "global", { disputed: clearedFromServer })],
      ended: [],
    });
    await act(async () => action!.run());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({
      op: "restore_dispute",
      page: "x.md",
      disputed: clearedFromServer,
    });
    expect(lines("rules-disputed")).toHaveLength(1);
    expect(vi.mocked(toast).mock.lastCall![0]).toBe(t("knowledge-settings.dispute_restored_toast"));

    // Falls back to the rule's local disputed list if an older server omits cleared_disputed, and surfaces errors.
    await act(async () => line("Ship on Fridays.").click());
    vi.mocked(changeKnowledgeRule).mockResolvedValue({ rules: [cleanRule, keptRule], ended: [] });
    await act(async () => button(t("knowledge-settings.keep")).click());
    const [, , fallbackUndo] = vi.mocked(toast).mock.lastCall!;
    vi.mocked(changeKnowledgeRule).mockRejectedValueOnce(new Error("rule changed"));
    await act(async () => fallbackUndo!.run());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({
      op: "restore_dispute",
      page: "x.md",
      disputed: clearedFromServer,
    });
    expect(vi.mocked(toast).mock.lastCall!.slice(0, 2)).toEqual(["rule changed", "error"]);
  });

  it("says a new rule and a change to one in the main conversation, naming no page", async () => {
    await mount();
    await act(async () => button(t("knowledge-settings.new_rule")).click());
    expect(prefillPersona).toHaveBeenLastCalledWith(t("knowledge-settings.new_rule_text"));
    await act(async () => line("Group the sidebar.").click());
    await act(async () => button(t("knowledge-settings.edit_in_chat")).click());
    expect(prefillPersona).toHaveBeenLastCalledWith(t("knowledge-settings.edit_text", { scope: "persona", rule: "Group the sidebar." }));
    expect(vi.mocked(prefillPersona).mock.lastCall![0]).not.toContain("c.md");
  });

  it("ends a rule with an undo, and restores one that was ended", async () => {
    await mount();
    await act(async () => line("Group the sidebar.").click());
    await act(async () => button(t("knowledge-settings.end")).click());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({ op: "end", page: "c.md" });
    const [message, , action] = vi.mocked(toast).mock.lastCall!;
    expect(message).toBe(t("knowledge-settings.ended_toast"));
    vi.mocked(changeKnowledgeRule).mockResolvedValue(rules);
    await act(async () => action!.run());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({ op: "restore", page: "c.md" });

    await act(async () => button(t("knowledge-settings.ended", { count: 1 })).click());
    await act(async () => line("An old way.").click());
    expect(button(t("knowledge-settings.edit_in_chat"))).toBeUndefined(); // an ended rule is restored, not changed
    await act(async () => button(t("knowledge-settings.restore")).click());
    expect(changeKnowledgeRule).toHaveBeenLastCalledWith({ op: "restore", page: "d.md" });
  });

  it("says how to make a rule while there is none, on a hub without rules too", async () => {
    await mount({ rules: [], ended: [] });
    expect(host.textContent).toContain(t("knowledge-settings.rules_empty"));
    expect(host.querySelector("li")).toBeNull();
    expect(summary()).toBeUndefined();
    act(() => root.unmount());
    root = createRoot(host);
    vi.mocked(readKnowledgeRules).mockRejectedValue(new ApiError(404, "not found", {}));
    await act(async () => root.render(<KnowledgeRules />));
    expect(host.textContent).toContain(t("knowledge-settings.rules_empty"));
  });

  it("says what could not be read, and reads again", async () => {
    vi.mocked(readKnowledgeRules).mockRejectedValue(new Error("broken"));
    await act(async () => root.render(<KnowledgeRules />));
    expect(host.textContent).toContain("broken");
    vi.mocked(readKnowledgeRules).mockResolvedValue(rules);
    await act(async () => button(t("knowledge-settings.reload")).click());
    expect(lines("rules")).toHaveLength(3);
  });
});
