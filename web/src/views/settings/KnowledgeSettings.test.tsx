// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { ApiError } from "../../lib/api";
import { getState, reset } from "../../lib/store";
import { readKnowledgeRules, readKnowledgeStore } from "../../lib/knowledge-store";
import { prefillPersona } from "../../lib/outbox";
import type { KnowledgeStoreStatus } from "../../lib/types";
import { KnowledgeSettings } from "./KnowledgeSettings";

vi.mock("../../lib/knowledge-store", () => ({ readKnowledgeStore: vi.fn(), readKnowledgeRules: vi.fn() }));
vi.mock("../../lib/outbox", () => ({ prefillPersona: vi.fn(async () => {}) }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const status: KnowledgeStoreStatus = { mode: "local", mounted: true, git_repo: true, branch: "knowledge", sync: "up_to_date", documents: 12, chunks: 31, revision: "store-revision" };
const rules = { rules: [{ page: "a.md", rule: "One.", applies_to: "global" }, { page: "b.md", rule: "Two.", applies_to: "global", disputed: ["No."] }], ended: [] };
const open = vi.fn();

let host: HTMLDivElement;
let root: ReturnType<typeof createRoot>;
beforeEach(() => {
  vi.mocked(readKnowledgeStore).mockResolvedValue(status);
  vi.mocked(readKnowledgeRules).mockReset().mockResolvedValue(rules);
  open.mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});
const mount = () => act(async () => root.render(<KnowledgeSettings onOpenRules={open} />));
const row = (anchor: string) => host.querySelector<HTMLElement>(`[data-settings-row="${anchor}"]`);

describe("knowledge settings", () => {
  it("says the store in one line, without its branch, sections or revision, and asks Persona to change it", async () => {
    await mount();
    expect(row("knowledge-state")!.textContent).toBe(`${t("knowledge-settings.local")} · ${t("knowledge-settings.up_to_date")} · ${t("knowledge-settings.documents_count", { count: 12 })}${t("knowledge-settings.ask")}`);
    expect(host.textContent).not.toContain("31");
    expect(host.textContent).not.toContain(status.branch);
    expect(host.textContent).not.toContain(status.revision);
    // nothing to edit here: no form, no field
    expect(host.querySelector("form, input, select")).toBeNull();
    const ask = [...host.querySelectorAll("button")].find((b) => b.textContent === t("knowledge-settings.ask"))!;
    await act(async () => ask.click());
    expect(prefillPersona).toHaveBeenCalledWith("请帮我修改知识库的设置，现在是：本地 · knowledge。");
  });

  it("marks a store that is out of step", async () => {
    vi.mocked(readKnowledgeStore).mockResolvedValue({ ...status, mode: "remote", sync: "diverged" });
    await mount();
    const word = [...row("knowledge-state")!.querySelectorAll("span")].find((s) => s.textContent === t("knowledge-settings.diverged"))!;
    expect(word.className).toBe("text-attention");
  });

  it("leads to the rules, saying how many are in force and how many are disputed", async () => {
    await mount();
    expect(row("rules")!.textContent).toBe(`${t("knowledge-settings.rules")}${t("knowledge-settings.active_count", { count: 2 })} · ${t("knowledge-settings.review_count", { count: 1 })}`);
    await act(async () => row("rules")!.click());
    expect(open).toHaveBeenCalledOnce();
  });

  it("keeps the way to the rules while they cannot be read, and drops it on a hub without them", async () => {
    vi.mocked(readKnowledgeRules).mockRejectedValue(new ApiError(503, "unavailable", {}));
    await mount();
    expect(row("rules")!.textContent).toBe(t("knowledge-settings.rules"));
    act(() => root.unmount());
    root = createRoot(host);
    vi.mocked(readKnowledgeRules).mockRejectedValue(new ApiError(404, "not found", {}));
    await mount();
    expect(row("rules")).toBeNull();
  });

  it("has no rules row while no store is mounted", async () => {
    vi.mocked(readKnowledgeStore).mockResolvedValue({ ...status, mounted: false, mode: "" });
    await mount();
    expect(row("knowledge-state")!.textContent).toContain(t("knowledge-settings.unmounted"));
    expect(row("rules")).toBeNull();
    expect(readKnowledgeRules).not.toHaveBeenCalled();
  });
});

it("opens the Main instruction sync history once per report, including after a cold Settings load", async () => {
  const report = { kind: "notice", conversation: "sync-main", at: "2026-10-02T03:00:00Z", body: { text: "Both edits kept." } };
  const items = [
    { ...report, id: "instruction-conflict-a" },
    { ...report, id: "instruction-conflict-b", at: "2026-10-02T04:00:00Z" },
    { ...report, id: "instruction-conflict-c", body: { text: "Check the local instructions." } },
    { ...report, id: "recovery", body: { text: "Schedule resumed." } },
  ];
  Object.assign(getState(), { assistant: { machine_id: "box", main: "sync-main", conversations: [] } });
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ items, next_cursor: "" })));
  try {
    await mount();
    const group = host.querySelector<HTMLElement>('[data-settings-group="instruction-sync"]')!;
    expect(group.textContent).toContain(t("knowledge-settings.sync_notices", { count: 2 }));
    expect(group.textContent).not.toContain("Both edits kept.");
    await act(async () => group.querySelector("button")!.click());
    expect(group.textContent?.match(/Both edits kept/g)).toHaveLength(1);
    expect(group.textContent).toContain("Check the local instructions.");
    expect(group.textContent).toContain(t("knowledge-settings.sync_notices", { count: 2 }));
    expect(group.textContent).not.toContain("Schedule resumed.");
  } finally {
    vi.unstubAllGlobals();
    act(() => reset());
  }
});
