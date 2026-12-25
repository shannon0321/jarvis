// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { readKnowledgeStore } from "../../lib/knowledge-store";
import { prefillPersona } from "../../lib/outbox";
import { KnowledgeSettings } from "./KnowledgeSettings";

vi.mock("../../lib/knowledge-store", () => ({ readKnowledgeStore: vi.fn(), readKnowledgeRules: vi.fn(async () => ({ rules: [], ended: [] })) }));
vi.mock("../../lib/outbox", () => ({ prefillPersona: vi.fn(async () => {}) }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("knowledge settings", () => {
  it("shows the store's redacted state and asks Persona to change it, with the store as it is now", async () => {
    const status = { mode: "local" as const, mounted: true, git_repo: true, branch: "knowledge", sync: "up_to_date", documents: 12, chunks: 31, revision: "store-revision" };
    vi.mocked(readKnowledgeStore).mockResolvedValue(status);
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    try {
      await act(async () => root.render(<KnowledgeSettings />));
      expect(host.textContent).toContain("31");
      expect(host.textContent).toContain(t("knowledge-settings.up_to_date"));
      expect(host.textContent).not.toContain(status.revision);
      // nothing to edit here: no form, no field
      expect(host.querySelector("form, input, select")).toBeNull();
      const ask = [...host.querySelectorAll("button")].find((b) => b.textContent === t("knowledge-settings.ask"))!;
      await act(async () => ask.click());
      expect(prefillPersona).toHaveBeenCalledWith("请帮我修改知识库的设置，现在是：本地 · knowledge。");
    } finally {
      act(() => root.unmount());
      host.remove();
    }
  });
});
