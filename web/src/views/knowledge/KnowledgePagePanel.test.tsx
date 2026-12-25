// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readKnowledgePage } from "../../lib/knowledge-store";
import { KnowledgePagePanel } from "./KnowledgePagePanel";

vi.mock("../../lib/knowledge-store", () => ({
  readKnowledgePage: vi.fn(),
}));
vi.mock("../../ui/PageHead", () => ({
  BackButton: () => <button type="button" aria-label="Back" />,
}));
vi.mock("../../ui/Markdown", () => ({
  Markdown: ({ text }: { text: string }) => <article data-md>{text}</article>,
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.mocked(readKnowledgePage).mockReset();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("KnowledgePagePanel", () => {
  it("loads a knowledge page by logical ref and renders its title, category, and body", async () => {
    vi.mocked(readKnowledgePage).mockResolvedValue({
      ref: "runbook:browser-check",
      title: "Browser automation",
      category: "流程手册",
      last_confirmed: "2026-12-25",
      text: "# Browser automation\n\nUse headless mode.",
    });

    await act(async () => root.render(<KnowledgePagePanel pageRef="runbook:browser-check" title="Fallback" />));

    expect(readKnowledgePage).toHaveBeenCalledWith("runbook:browser-check", expect.any(AbortSignal));
    expect(host.textContent).toContain("Browser automation");
    expect(host.textContent).toContain("流程手册");
    expect(host.querySelector("[data-md]")?.textContent).toContain("Use headless mode.");
    expect(host.querySelector("[data-md]")?.textContent).not.toContain("# Browser automation");
  });

  it("shows a retry action when reading the page fails", async () => {
    vi.mocked(readKnowledgePage).mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce({
      ref: "qa:pref",
      title: "Preference",
      text: "Recovered.",
    });

    await act(async () => root.render(<KnowledgePagePanel pageRef="qa:pref" />));
    const retry = [...host.querySelectorAll("button")].find((b) => b.getAttribute("aria-label") !== "Back")!;
    await act(async () => retry.click());
    expect(readKnowledgePage).toHaveBeenCalledTimes(2);
    expect(host.querySelector("[data-md]")?.textContent).toBe("Recovered.");
  });
});
