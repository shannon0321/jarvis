// @vitest-environment jsdom
// The welcome page: when it opens by itself, and what starting saves. Through the real store and router, on a made-up hub.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const hub = vi.hoisted(() => ({
  calls: [] as { method: string; path: string; json?: Record<string, unknown> }[],
  owner: undefined as Record<string, unknown> | undefined,
  name: "Friday",
  unnamed: false,
  rosterError: undefined as Error | undefined,
  rosterPending: undefined as Promise<void> | undefined,
}));
vi.mock("../../lib/api", async (original) => ({
  ...(await original<typeof import("../../lib/api")>()),
  api: async (path: string, init?: { method?: string; json?: Record<string, unknown> }) => {
    const method = init?.method ?? "GET";
    hub.calls.push({ method, path, json: init?.json });
    if (path === "/assistant") return { manager: "assistant", machine_id: "box", conversations: [], ...(hub.owner && { owner: { ...hub.owner } }) };
    if (path === "/assistant/owner") {
      Object.assign(hub.owner!, init!.json, { chosen: true });
      return { ...hub.owner };
    }
    if (path === "/managers") {
      await hub.rosterPending;
      if (hub.rosterError) throw hub.rosterError;
      return { default: "assistant", managers: [{ id: "assistant", name: hub.name, online: true, default: true, ...(hub.unnamed && { unnamed: true }) }] };
    }
    if (path === "/managers/assistant") {
      hub.name = String(init!.json!.name);
      hub.unnamed = false;
      return { manager: { id: "assistant", name: hub.name, online: true } };
    }
    if (path === "/looks") return { looks: [{ id: "persona", source: "builtin", name: "Butler", app_icon: "persona" }], current: { id: null, effective: "persona" } };
    return {};
  },
}));

import { ApiError } from "../../lib/api";
import { t } from "../../i18n";
import { loadPages } from "../../lib/lazy-page";
import { resetManagerChoice } from "../../lib/manager-choice";
import { loadRoster, resetRoster } from "../../lib/managers";
import { useWelcome } from "../../lib/owner";
import { navigate, useRoute } from "../../lib/router";
import { getState, refreshAssistant, reset } from "../../lib/store";
import { photoFrom } from "./photo";
import { Welcome } from "./Welcome";

vi.mock("./photo", () => ({ photoFrom: vi.fn() }));

let host: HTMLDivElement;
let root: Root;
const flush = async () => { for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve(); }); };
/** The shell, as far as this goes: the welcome decision on whatever page is showing. */
function Shell() {
  const route = useRoute();
  useWelcome(route);
  return route.name === "welcome" ? <Welcome /> : <p data-route={route.name} />;
}
async function load(path: string) {
  history.replaceState(null, "", path);
  root = createRoot(host);
  await act(async () => root.render(<Shell />));
}
const answered = async () => {
  await act(async () => { await refreshAssistant(); await loadRoster(); });
  await act(async () => loadPages());
  await flush();
};
const at = () => location.pathname + location.search;
const start = () => host.querySelector<HTMLButtonElement>('[data-testid="welcome-start"]')!;
const field = (which: "you" | "assistant") => host.querySelector<HTMLInputElement>(`input[data-name="${which}"]`)!;
async function type(which: "you" | "assistant", text: string) {
  const input = field(which);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, text);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
async function startFromMain() {
  const back = new Promise((done) => addEventListener("popstate", done, { once: true }));
  await act(async () => start().click());
  await act(async () => { await back; });
  await flush();
}
const writes = () => hub.calls.filter((c) => c.method !== "GET").map((c) => [c.method, c.path, c.json]);

/** The page closed and opened again: nothing read is kept but what the browser stored. */
async function reopen(path: string) {
  act(() => root.unmount());
  reset();
  resetRoster();
  await load(path);
}

beforeEach(() => {
  localStorage.clear();
  reset();
  resetRoster();
  resetManagerChoice();
  Object.assign(hub, { calls: [], rosterError: undefined, rosterPending: undefined, owner: { name: "Alice", hue: "orange", chosen: false }, name: "Friday", unnamed: false });
  host = document.createElement("div");
  document.body.append(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("the welcome page", () => {
  it("waits for the roster, keeps the draft and remembers Welcome only after a successful start", async () => {
    hub.unnamed = true;
    let release!: () => void;
    hub.rosterPending = new Promise((resolve) => { release = resolve; });
    await load("/");
    expect(at()).toBe("/");
    await act(async () => { await refreshAssistant(); });
    await act(async () => loadPages());
    await flush();
    expect(at()).toBe("/welcome");
    expect(field("assistant").disabled).toBe(true);
    expect(start().disabled).toBe(true);
    await type("you", "Alex");
    await act(async () => start().click());
    expect(writes()).toEqual([]);
    await act(async () => { release(); await loadRoster(); });
    expect(field("you").value).toBe("Alex");
    expect(field("assistant").disabled).toBe(false);
    await reopen("/");
    await answered();
    expect(at()).toBe("/welcome");
    expect(start().disabled).toBe(true);
    await type("assistant", "Friday");
    await startFromMain();
    hub.owner!.chosen = false;
    await reopen("/");
    await answered();
    expect(at()).toBe("/");
  });

  it("allows owner-only setup only after an unsupported roster, never a transient or coded error", async () => {
    hub.rosterError = new ApiError(503, "busy", {});
    await load("/");
    await answered();
    await type("you", "Alex");
    expect(start().disabled).toBe(true);
    hub.rosterError = new ApiError(404, "missing", { code: "no_manager" });
    await answered();
    expect(start().disabled).toBe(true);
    hub.rosterError = new ApiError(404, "missing", {});
    await act(async () => host.querySelector<HTMLButtonElement>('[role="alert"] button')!.click());
    expect(field("you").value).toBe("Alex");
    expect(field("assistant").disabled).toBe(true);
    expect(start().disabled).toBe(false);
    await startFromMain();
    expect(writes()).toEqual([["PUT", "/assistant/owner", { name: "Alex" }]]);
  });

  it("offers retry when roster reads stop and keeps the draft through recovery", async () => {
    vi.useFakeTimers();
    try {
      hub.rosterError = new ApiError(503, "busy", {});
      await load("/");
      await answered();
      await type("you", "Alex");
      await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
      expect(hub.calls.filter((c) => c.path === "/managers")).toHaveLength(4);
      expect(start().disabled).toBe(true);
      const retry = host.querySelector<HTMLButtonElement>('[role="alert"] button');
      expect(retry?.textContent).toBe(t("sidebar.retry"));
      hub.rosterError = undefined;
      await act(async () => retry!.click());
      expect(field("you").value).toBe("Alex");
      expect(field("assistant").value).toBe("Friday");
      expect(start().disabled).toBe(false);
      expect(writes()).toEqual([]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("opens for an assistant that has no name of its own, though the owner's is chosen", async () => {
    hub.owner = { name: "Alice", hue: "orange", chosen: true };
    hub.name = "助手";
    hub.unnamed = true;
    await load("/");
    await answered();
    expect(at()).toBe("/welcome");
    expect(field("assistant").value).toBe("");
  });

  it("stays away when both have a name, and from a manager that keeps no owner", async () => {
    hub.owner = { name: "Alice", hue: "orange", chosen: true };
    await load("/");
    await answered();
    expect(at()).toBe("/");
    hub.owner = undefined;
    await reopen("/");
    await answered();
    expect(at()).toBe("/");
  });

  it("never covers a link that was opened, on Main chat later either", async () => {
    await load("/settings");
    await answered();
    expect(at()).toBe("/settings");
    act(() => navigate({ name: "persona" }));
    await answered();
    expect(at()).toBe("/");
  });

  it("leaves alone whoever went elsewhere before the answer came", async () => {
    await load("/");
    act(() => navigate({ name: "settings" }));
    await answered();
    expect(at()).toBe("/settings");
    act(() => navigate({ name: "persona" }));
    await flush();
    expect(at()).toBe("/");
  });

  it("goes by the manager's fresh answer, not by what was painted from before", async () => {
    Object.assign(getState(), { assistant: { manager: "assistant", machine_id: "box", conversations: [], owner: { name: "Alice", hue: "orange", chosen: false } }, assistantSnapshotManager: "assistant" });
    hub.owner = { name: "Alice", hue: "orange", chosen: true };
    await load("/");
    await flush();
    expect(at()).toBe("/");
    await answered();
    expect(at()).toBe("/");
  });

  it("waits for the assistant photo and includes it with the first name", async () => {
    hub.owner!.assistant_photo = "";
    await load("/welcome");
    await answered();
    let finish!: (photo: string) => void;
    vi.mocked(photoFrom).mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    const file = host.querySelector<HTMLInputElement>('[data-column="assistant"] [data-photo-file]')!;
    Object.defineProperty(file, "files", { value: [new File(["picture"], "avatar.jpg")] });
    await act(async () => { file.dispatchEvent(new Event("change", { bubbles: true })); });
    expect(start().disabled).toBe(true);
    const photo = "data:image/jpeg;base64,AQ==";
    await act(async () => finish(photo));
    expect(host.querySelector("[data-as-seen] [data-assistant-photo]")?.getAttribute("src")).toBe(photo);
    await act(async () => start().click());
    expect(writes()).toEqual([["PUT", "/assistant/owner", { name: "Alice", assistant_photo: photo }]]);
  });

  it("saves the owner's name as it stands and the assistant's, and goes to Main chat", async () => {
    hub.name = "助手";
    hub.unnamed = true;
    await load("/");
    await answered();
    expect(start().disabled).toBe(true);
    expect(start().textContent).toBe(t("names.start"));
    await type("assistant", "Friday");
    expect(start().textContent).toBe(t("names.start_with", { assistant: "Friday" }));
    expect(start().disabled).toBe(false);
    await startFromMain();
    expect(writes()).toEqual([["PUT", "/assistant/owner", { name: "Alice" }], ["PATCH", "/managers/assistant", { name: "Friday" }]]);
    expect(at()).toBe("/");
  });
});
