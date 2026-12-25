// @vitest-environment jsdom
// The assistant composer offers bound repositories and machine workspaces through the same @ menu.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { HostWorkspace as Workspace } from "../../lib/workspace-catalog";
import { t } from "../../i18n";
import { loadPages } from "../../lib/lazy-page";
import { getContexts, removeContext } from "../../lib/links";
import { Composer, type Outgoing } from "./Composer";
import type { MentionSource } from "./ComposerPanel";

const WORKSPACES: Workspace[] = [
  { id: "w1", machine_id: "laptop", source: "herdr", source_id: "1", title: "weather", cwd: "/home/me/code/weather", branch: "main", online: true, available: true },
  { id: "w2", machine_id: "laptop", source: "session", source_id: "2", title: "notes", cwd: "/home/me/notes", online: true, available: true },
  // the same folder seen again through a session: listed once
  { id: "w3", machine_id: "laptop", source: "session", source_id: "3", title: "weather", cwd: "/home/me/code/weather/", online: true, available: true },
  // a host space without a folder can't be worked in
  { id: "w4", machine_id: "desk", source: "herdr", source_id: "4", title: "scratch", cwd: "", online: true, available: true },
];

const REPOSITORIES = [
  {
    id: "repo-1",
    provider: "github",
    instance_url: "https://github.com",
    path: "newco/persona",
    canonical_url: "https://github.com/example/persona",
    name: "Persona",
    aliases: ["hub", "main-repo"],
    purpose: "Main monorepo",
    verified_at: "2026-11-20T00:00:00Z",
  },
  {
    id: "repo-2",
    provider: "gitlab",
    instance_url: "https://gitlab.example.com",
    path: "team/billing-api",
    canonical_url: "https://gitlab.example.com/team/billing-api",
    aliases: ["invoice"],
    purpose: "Handles subscription billing",
    verified_at: "2026-11-20T00:00:00Z",
  },
  {
    id: "repo-3",
    provider: "github",
    instance_url: "https://github.com",
    path: "newco/persona-mobile",
    canonical_url: "https://github.com/newco/persona-mobile",
    name: "Mobile App",
    purpose: "iOS and Android clients",
    verified_at: "2026-11-20T00:00:00Z",
  },
  {
    id: "repo-4",
    provider: "ext:corp/forge",
    instance_url: "https://forge.example.com",
    path: "infra/deploy-kit",
    canonical_url: "https://forge.example.com/infra/deploy-kit",
    name: "Deploy Kit",
    aliases: ["release-bot"],
    purpose: "Cluster rollout tooling",
    provider_name: "Corp Forge",
    verified_at: "2026-11-20T00:00:00Z",
  },
];

let repoReply: () => Promise<unknown>;
const api = vi.fn(async (path: string, _init?: unknown): Promise<unknown> => {
  if (path === "/workspaces") return { workspaces: WORKSPACES };
  if (path === "/assistant/repositories") return repoReply();
  if (path === "/saved-prompts") return { prompts: [] };
  if (path.startsWith("/machines/")) throw new Error("404");
  throw new Error(`unexpected ${path}`);
});
const repoCalls = () => api.mock.calls.filter(([path]) => path === "/assistant/repositories");
vi.mock("../../lib/api", async (orig) => ({
  ...(await orig<typeof import("../../lib/api")>()),
  api: (path: string, init?: unknown) => api(path, init),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeAll(() => loadPages());

beforeEach(() => {
  Element.prototype.scrollIntoView ??= () => {};
  repoReply = async () => ({ manager: "assistant", catalog_revision: 1, repositories: REPOSITORIES });
  api.mockClear();
  localStorage.clear();
  getContexts("persona-new").forEach((c) => removeContext("persona-new", c.id));
  getContexts("m/s").forEach((c) => removeContext("m/s", c.id));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const render = (
  mention: MentionSource,
  onSend: (m: Outgoing) => Promise<boolean> = async () => true,
  draftKey = "persona-new",
  machineId?: string,
) => act(() => root.render(<Composer draftKey={draftKey} placeholder="" machineId={machineId} mention={mention} onSend={onSend} />));

const box = () => host.querySelector("textarea")!;

async function type(text: string, caret = text.length) {
  const el = box();
  await act(async () => {
    el.focus();
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, text);
    el.setSelectionRange(caret, caret);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

const key = (k: string) => act(() => void box().dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true })));
const options = () => [...host.querySelectorAll<HTMLButtonElement>('[role="option"]:not([data-panel-action])')];
const optionTexts = () => options().map((o) => o.textContent ?? "");

describe("@ assistant-bound repositories (#12531)", () => {
  it("opens a capped catalog for this manager and sends the selected repository without a local path", async () => {
    const onSend = vi.fn(async (_m: Outgoing) => true);
    render({ self: "persona-new", files: () => [], repositories: "assistant" }, onSend);
    expect(repoCalls()).toHaveLength(0);

    await type("@");
    expect(repoCalls()).toHaveLength(1);
    expect(repoCalls()[0]).toEqual([
      "/assistant/repositories",
      expect.objectContaining({ headers: { "X-Persona-Manager": "assistant" } }),
    ]);
    expect(host.textContent).toContain(t("chat-composerpanel.repositories"));
    const rows = optionTexts();
    expect(rows).toHaveLength(3);
    expect(rows[0]).toContain("Persona");
    expect(rows[0]).toContain("newco/persona · GitHub · Main monorepo");
    expect(rows[1]).toContain("team/billing-api");
    expect(rows[1]).toContain("GitLab · Handles subscription billing");
    expect(rows[2]).toContain("Mobile App");

    // Move past "Add images…" action row to the first repository row ("Persona")
    key("ArrowDown");
    key("Enter");
    expect(options()).toHaveLength(0);
    expect(box().value).toBe("@Persona ");
    expect(host.querySelector(`button[aria-label="${t("link-contextchips.remove_label")}"]`)).toBeNull();

    await type(box().value + "Check open issues");
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());

    expect(onSend).toHaveBeenCalledOnce();
    const text = onSend.mock.calls[0][0].text;
    expect(text).toMatch(
      /^<persona-context kind="repository" title="Persona" url="https:\/\/github\.com\/[^"]+" repo_id="repo-1" provider="github" path="newco\/persona" inline_label="@Persona" inline_start="0">\n/,
    );
    expect(text).toContain("newco/persona");
    expect(text).toContain("https://github.com/example/persona");
    expect(text).not.toContain('cwd="');
    expect(text).not.toContain('machine="');
    expect(text.endsWith("</persona-context>\n\n@Persona Check open issues")).toBe(true);
  });

  it("filters across name, alias, full path (even with cwd set), URL, and purpose without refetching", async () => {
    render({ cwd: "/home/me/.persona/assistant", self: "persona-new", files: () => [], repositories: "assistant" }, async () => true, "persona-new", "box");

    // 4th repository beyond empty cap found by alias
    await type("@release-bot");
    expect(options()).toHaveLength(1);
    expect(optionTexts()[0]).toContain("Deploy Kit");
    expect(optionTexts()[0]).toContain("infra/deploy-kit · Corp Forge · Cluster rollout tooling");

    // Full path containing a slash still matches repositories when cwd is set
    await type("@newco/persona-mobile");
    expect(options()).toHaveLength(1);
    expect(optionTexts()[0]).toContain("Mobile App");

    // Purpose match
    await type("@subscription");
    expect(options()).toHaveLength(1);
    expect(optionTexts()[0]).toContain("team/billing-api");

    // URL match
    await type("@forge.example.com");
    expect(options()).toHaveLength(1);
    expect(optionTexts()[0]).toContain("Deploy Kit");

    // Only fetched repositories once while panel remained open
    expect(repoCalls()).toHaveLength(1);
  });

  it("supports Tab and pointer picks, text removal, and Escape dismissal", async () => {
    const onSend = vi.fn(async (_m: Outgoing) => true);
    render({ self: "persona-new", files: () => [], repositories: "assistant" }, onSend);

    // Tab picks filtered repository
    await type("@invoice");
    expect(options()).toHaveLength(1);
    key("Tab");
    expect(box().value).toBe("@team/billing-api ");
    expect(getContexts("persona-new")).toHaveLength(1);
    expect(getContexts("persona-new")[0]).toMatchObject({
      kind: "repository",
      title: "team/billing-api",
      url: "https://gitlab.example.com/team/billing-api",
    });

    // Click picks a second repository
    await type(box().value + "and @release-bot");
    expect(options()).toHaveLength(1);
    await act(async () => options()[0].click());
    expect(getContexts("persona-new")).toHaveLength(2);

    // Delete the first visible mention. Its hidden repository must leave with it.
    await type(box().value.replace("@team/billing-api ", ""), 0);
    expect(getContexts("persona-new")).toHaveLength(1);
    expect(getContexts("persona-new")[0].title).toBe("Deploy Kit");
    expect(getContexts("persona-new")[0].attrs?.inline_start).toBe("4");

    // Escape closes the menu without selecting
    await type("@persona");
    expect(options()).toHaveLength(2);
    key("Escape");
    expect(options()).toHaveLength(0);
  });

  it("keeps both assistant catalogs out of agent composers", async () => {
    render({ self: "m/s", files: () => [] }, async () => true, "m/s");
    await type("@persona");
    expect(options()).toHaveLength(0);
    await type("@wea");
    expect(repoCalls()).toHaveLength(0);
    expect(api.mock.calls.map(([path]) => path)).not.toContain("/workspaces");
    expect(optionTexts().some((o) => o.includes("工作区"))).toBe(false);
    expect(host.textContent).not.toContain(t("chat-composerpanel.repositories"));
    expect(options()).toHaveLength(0);
  });

  it("degrades cleanly on empty lists, endpoint failures, and mismatched managers", async () => {
    // 1. Endpoint error
    repoReply = async () => {
      throw new Error("503 unavailable");
    };
    const onSend = vi.fn(async (_m: Outgoing) => true);
    render({ self: "persona-new", files: () => [], repositories: "assistant" }, onSend);
    await type("@");
    expect(repoCalls()).toHaveLength(1);
    expect(options()).toHaveLength(0);
    expect(host.textContent).not.toContain(t("chat-composerpanel.repositories"));
    await type("Ordinary message still works");
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    expect(onSend).toHaveBeenCalledWith({ text: "Ordinary message still works", images: [] });

    // 2. Empty repository list
    repoReply = async () => ({ manager: "assistant", catalog_revision: 0, repositories: [] });
    await type("@");
    expect(repoCalls()).toHaveLength(2);
    expect(options()).toHaveLength(0);

    // 3. Manager mismatch ignored
    repoReply = async () => ({ manager: "other-manager", catalog_revision: 1, repositories: REPOSITORIES });
    key("Escape");
    await type("x");
    await type("@");
    expect(repoCalls()).toHaveLength(3);
    expect(options()).toHaveLength(0);
  });
});

describe("@ workspaces", () => {
  it("filters unique usable folders before sending a keyboard-picked workspace inline", async () => {
    const onSend = vi.fn(async (_m: Outgoing) => true);
    render({ self: "persona-new", files: () => [], workspaces: true }, onSend);
    await type("@");
    expect(api).toHaveBeenCalledWith("/workspaces", expect.anything());
    const rows = optionTexts();
    expect(rows).toHaveLength(2);
    expect(rows[0]).toContain("weather");
    expect(rows[0]).toContain("laptop · ~/code/weather · main");
    expect(rows[1]).toContain("notes");

    await type("@note");
    expect(options()).toHaveLength(1);
    expect(optionTexts()[0]).toContain("notes");

    await type("@wea");
    key("Enter");
    expect(options()).toHaveLength(0); // the menu closed
    expect(box().value).toBe("@weather ");
    await type("@weather Add a dark mode");
    await act(async () => host.querySelector<HTMLButtonElement>('button[aria-label="发送"]')!.click());
    expect(onSend).toHaveBeenCalledOnce();
    const text = onSend.mock.calls[0][0].text;
    expect(text).toMatch(/^<persona-context kind="workspace" title="weather" url="" machine="laptop" cwd="\/home\/me\/code\/weather" branch="main" inline_label="@weather" inline_start="0">\n/);
    expect(text).toContain("工作区：weather");
    expect(text.endsWith("</persona-context>\n\n@weather Add a dark mode")).toBe(true);
  });

  it("leaves the group out when the hub can't list workspaces", async () => {
    api.mockImplementationOnce(async () => {
      throw new Error("404");
    });
    render({ self: "persona-new", files: () => [], workspaces: true });
    await type("@");
    expect(api).toHaveBeenCalledWith("/workspaces", expect.anything());
    expect(options()).toHaveLength(0);
  });
});
