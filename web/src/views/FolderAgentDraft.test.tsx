// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Machine } from "../lib/types";
import { described } from "../test-support/launcher-fixture";

const state = vi.hoisted(() => ({
  loaded: true,
  features: [] as string[],
  machines: [] as Machine[],
  sessions: {} as Record<string, unknown[]>, seen: {}, launches: {},
}));

vi.mock("../lib/current-assistant", async () => {
  const store = (await import("../lib/store")) as unknown as { useStore: <T>(select: (s: { machines: unknown[] }) => T) => T };
  return { useScopedMachines: () => store.useStore((s) => s.machines), useScopedCounts: () => ({ badge: 0, quietCounted: 0 }) };
});

vi.mock("../lib/store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/store")>();
  return {
    ...actual,
    getState: () => state,
    useStore: (selector: (value: typeof state) => unknown) => selector(state),
    hubHas: (features: string[], feature: string, unknown = false) => (features.length ? features.includes(feature) : unknown),
  };
});

vi.mock("react-dom", async (original) => ({ ...(await original<typeof import("react-dom")>()), createPortal: (children: React.ReactNode) => children }));

import { FolderAgentDraft } from "./FolderAgentDraft";
import { t } from "../i18n";
import { credentialOwner } from "../lib/api";
import * as agentStart from "../lib/new-agent";
import { defaultManager } from "../lib/manager-choice";
import { resetModelListsForTests } from "../lib/session-models";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const flush = () =>
  act(async () => {
    for (let i = 0; i < 8; i++) await Promise.resolve();
  });

describe("FolderAgentDraft New Session layout", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    localStorage.clear();
    resetModelListsForTests();
    state.machines = [
      { id: "box-1", name: "dev-box", online: true, home: "/workspace" } as Machine,
      { id: "box-2", name: "laptop", online: true, home: "/Users/dev" } as Machine,
    ];
    state.sessions = {
      "box-1": [
        { session_id: "s1", machine_id: "box-1", cwd: "/workspace/alpha", status: "idle" },
        { session_id: "s2", machine_id: "box-1", cwd: "/workspace/beta", status: "idle" },
      ],
    };
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query === "(min-width: 768px)" || query === "(any-pointer: fine)",
      media: query,
      addEventListener() {},
      removeEventListener() {},
    }));
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.includes("/workspaces")) {
          return new Response(JSON.stringify({ workspaces: [
            { id: "w1", machine_id: "box-1", source: "herdr", source_id: "sp1", cwd: "/workspace/alpha", workspace_kind: "git", branch: "main" },
            // where one Agent works each: no projects
            { id: "w2", machine_id: "box-1", source: "herdr", source_id: "sp2", cwd: "/home/dev/.herdr/worktrees/alpha/task-todo-3b6a20ef2c364344", branch: "task/todo" },
            { id: "w3", machine_id: "box-1", source: "herdr", source_id: "sp3", cwd: "/trees/one", workspace_kind: "worktree", branch: "one" },
          ] }));
        }
        if (url.includes("/dirs?")) return new Response(JSON.stringify({ path: "/workspace", entries: [{ name: "gamma", path: "/workspace/gamma" }] }));
        if (url.includes("/launchers/codex/models")) {
          return new Response(JSON.stringify({
            agent: "codex",
            supports_start_effort: true,
            models: [{ id: "gpt-6.2-sol", name: "6.2 Sol", default: true, default_effort: "low", efforts: ["low", "medium", "high", "xhigh"], speeds: ["standard", "fast", "ultrafast"] }],
          }));
        }
        if (/\/machines\/[^/]+\/launchers(\?|$)/.test(url)) {
          return new Response(JSON.stringify({
            launchers: [
              described({ name: "codex", display_name: "Codex", agent: "codex", source: "zshrc" }),
              described({ name: "agy-relay", display_name: "Antigravity Relay", agent: "agy", source: "zshrc" }),
            ],
            default: { provider: "codex", model: "gpt-6.2-sol" },
          }));
        }
        if (url.includes("/model-config/purposes/agent.new")) {
          return new Response(JSON.stringify({
            purpose: { effective: { provider: "launcher.codex", model: "gpt-6.2-sol" } },
            providers: [{ id: "launcher.codex", name: "Codex" }],
          }));
        }
        return new Response(JSON.stringify({}));
      }),
    );
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  const draw = async () => {
    await act(async () => {
      root.render(
        <FolderAgentDraft
          draft={{
            id: "draft-1",
            key: "draft-1",
            owner: credentialOwner(),
            manager: defaultManager(),
            machine: "box-1",
            cwd: "/workspace/alpha",
            label: "alpha",
            choice: { launcher: "codex", model: "gpt-6.2-sol", effort: "" },
            permissionMode: "bypassPermissions",
            attachments: { images: [] },
            submitting: false,
          }}
        />,
      );
    });
    await flush();
  };

  it("goes on with a store that is full: a folder and a computer can still be picked", async () => {
    await draw();
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new DOMException("The quota has been exceeded.", "QuotaExceededError"); });
    act(() => host.querySelectorAll<HTMLButtonElement>("[data-recent-folder]")[1].click());
    expect(host.querySelector("[data-recent-folder].font-medium")?.textContent).toBe("beta");
    act(() => host.querySelector<HTMLButtonElement>("[data-testid=card-choose-device]")!.click());
    act(() => [...document.querySelectorAll<HTMLButtonElement>("[role=menuitemradio]")].find((item) => item.textContent?.includes("laptop"))!.click());
    expect(host.querySelector("[data-testid=card-choose-device]")?.textContent).toBe("laptop");
    vi.restoreAllMocks();
  });

  it("switches computers and opens the folder picker from the unsent draft bar", async () => {
    state.machines[1] = { ...state.machines[1], os: "linux" };
    await draw();
    const place = () => host.querySelector<HTMLElement>("[data-composer-bar] [data-composer-place]")!;
    const folder = () => place().querySelector<HTMLButtonElement>("[data-place-part=directory]")!;
    const marks = () => [...place().querySelectorAll("svg")].map((mark) => mark.getAttribute("data-icon"));
    expect([place().textContent, folder().title, marks()]).toEqual(["dev-boxalpha", "dev-box\n/workspace/alpha", ["machine", "folder"]]);
    act(() => place().querySelector<HTMLButtonElement>("[data-place-part=computer]")!.click());
    act(() => [...document.querySelectorAll<HTMLButtonElement>("[role=menuitemradio]")].find((item) => item.textContent?.includes("laptop"))!.click());
    // a computer is drawn as what it is, in the card as under the box
    expect([place().textContent?.startsWith("laptop"), marks()[0], host.querySelector("[data-testid=card-choose-device] svg")!.getAttribute("data-icon")]).toEqual([true, "server", "server"]);
    act(() => folder().click());
    await flush();
    expect(document.querySelector("[role=dialog]")?.textContent).toContain(t("newagent.folder"));
    act(() => host.querySelector<HTMLElement>('[data-folder="/workspace/gamma"]')!.click());
    expect(folder().title).toBe("laptop\n/workspace/gamma");
    expect(host.querySelector("[role=dialog]")).toBeNull();
  });

  it("passes the speed selected in the model panel to the new Agent", async () => {
    const start = vi.spyOn(agentStart, "launchAgent").mockReturnValue("fixture-launch");
    try {
      await draw();
      await act(async () => host.querySelector<HTMLButtonElement>("[data-model-pill]")!.click());
      await act(async () => vi.dynamicImportSettled());
      await act(async () => host.querySelector<HTMLButtonElement>('[data-panel-speed="ultrafast"]')!.click());
      const area = host.querySelector<HTMLTextAreaElement>("[data-composer-input]")!;
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(area, "Review the sample.");
        area.dispatchEvent(new Event("input", { bubbles: true }));
      });
      await act(async () => host.querySelector<HTMLButtonElement>("[data-testid=composer-send]")!.click());
      expect(start).toHaveBeenCalledWith(expect.objectContaining({ launcher: "codex", displayModel: "gpt-6.2-sol", speed: "ultrafast" }), { replace: true });
    } finally {
      start.mockRestore();
    }
  });

  it("gives a finger 44 px on every choice in the card", async () => {
    await draw();
    const rows = [...host.querySelectorAll<HTMLButtonElement>("[data-testid=new-session-projects] button")];
    expect(rows.length).toBeGreaterThan(3);
    for (const row of rows) expect(row.className.split(/\s+/)).toContain("[@media(pointer:coarse)]:min-h-11");
  });

  it("says of two folders of one name which folder each is in", async () => {
    state.sessions["box-1"] = ["/workspace/alpha", "/code/client/web", "/code/admin/web"].map((cwd, i) => ({ session_id: `s${i}`, machine_id: "box-1", cwd, status: "idle" }));
    await draw();
    const names = [...host.querySelectorAll("[data-recent-folder]")].map((b) => b.textContent);
    expect(names).toEqual(expect.arrayContaining(["alpha", "webclient", "webadmin"]));
  });

  it("asks one question: what it is for in a line, the folder and the computer to choose once each and said under the box, and the model's choices", async () => {
    await draw();

    const box = host.querySelector("[data-composer-box]")!;
    expect(box.querySelector("[data-composer-plus]")).not.toBeNull();
    expect(box.querySelector("textarea[data-composer-input]")).not.toBeNull();
    expect(box.querySelector("[data-testid=composer-send]")).not.toBeNull();
    expect(box.querySelector("[data-model-pill]")).toBeNull();
    expect(box.querySelector("[data-testid=new-agent-mode]")).toBeNull();

    expect(host.querySelector("h1")?.textContent).toBe(t("newagent.title"));
    expect(host.querySelector("[data-testid=new-session-purpose] a")?.getAttribute("href")).toBe("/");
    const choices = host.querySelector("[data-composer-bar]")!;
    const card = host.querySelector("[data-testid=new-session-projects]")!, place = choices.querySelector("[data-composer-place]")!;
    for (const word of ["dev-box", "alpha"]) {
      // The project card and the draft pickers agree.
      expect([card.textContent!.split(word).length - 1, place.textContent!.split(word).length - 1, host.textContent!.split(word).length - 1]).toEqual([1, 1, 2]);
    }

    expect(choices.querySelector("[data-model-pill]")?.textContent).toContain("6.2 Sol");
    expect(choices.querySelector("[data-testid=new-agent-mode]")?.getAttribute("aria-label")).toContain("完全访问");

    const projects = host.querySelector("[data-testid=new-session-projects]")!;
    const recentButtons = [...projects.querySelectorAll<HTMLButtonElement>("[data-recent-folder]")];
    expect(recentButtons.map((b) => b.textContent)).toEqual(["alpha", "beta", "workspace"]);
    act(() => recentButtons[1].click());
    expect(projects.querySelector("[data-recent-folder].font-medium")?.textContent).toBe("beta");
    expect(place.textContent).toBe("dev-boxbeta");

    await act(async () => choices.querySelector<HTMLButtonElement>("[data-model-pill]")!.click());
    await act(async () => vi.dynamicImportSettled());
    await flush();

    const sideLabels = [...document.body.querySelectorAll<HTMLButtonElement>("[data-panel-side]")].map((b) => b.textContent);
    expect(sideLabels).toEqual(["最近与收藏", "Codex", "Antigravity Relay"]);
    expect(document.querySelector("[data-follow-row]")).toBeNull();
    const effortLevels = [...document.body.querySelectorAll<HTMLButtonElement>("[data-panel-level]")].map((b) => b.dataset.panelLevel);
    expect(effortLevels).toEqual(["low", "medium", "high", "xhigh"]);
  });
});
