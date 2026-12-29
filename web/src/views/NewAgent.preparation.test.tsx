// @vitest-environment jsdom
// Exercise the real component, launchAgent/deliverLaunch and the REST client with synthetic HTTP: Start is admitted once
// and at once (nothing is prepared before it any more), and the launch it makes owns the text, attachments and settings
// it took, whatever the sheet holds afterwards.
import { act, useEffect, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { applyMachine, getState } from "../lib/store";
import { credentialOwner, setToken } from "../lib/api";
import { onOpenNewAgent, openNewAgent, type NewAgentPreset, type WorkspaceTarget } from "../lib/new-agent";
import { resetManagerChoice, setRosterDefault } from "../lib/manager-choice";
import { NewAgent } from "./NewAgent";
import { resetModelListsForTests } from "../lib/session-models";
import type { LauncherModels } from "../lib/launcher-models";
import { Toasts } from "../ui/atoms";
import { t } from "../i18n";
import { described } from "../test-support/launcher-fixture";

// no decoder in jsdom: a picture within the limits goes as it is, as lib/image-scale.ts sends one (#12973)
vi.mock("../lib/image-scale", () => ({ fitPicture: async (b: Blob) => ({ mime: b.type, data: "AQID" }) }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const before = { ...getState() };
const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
type Call = { url: string; body?: Record<string, unknown> };
let calls: Call[];
let root: Root;
let host: HTMLDivElement;
let closes: number;
let configured: boolean;
let configuredProvider: string;
let launcherRows: import("../lib/types").Launcher[];
let launcherModels: Record<string, Omit<LauncherModels, "agent">>;
let modelsStatus: number;
// the hub's workspace catalog (#7259); empty unless a test lists some
let catalogRows: Record<string, unknown>[] = [];
const flush = () => act(async () => { for (let i = 0; i < 12; i++) await Promise.resolve(); });
const tick = (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(0); await vi.dynamicImportSettled(); await vi.advanceTimersByTimeAsync(ms); });
const button = (text: string) => [...document.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === text)!;
const textarea = () => document.querySelector<HTMLTextAreaElement>("textarea")!;
// a computer's tile in the first step
const tile = (id: string) => document.querySelector<HTMLButtonElement>(`[data-testid="new-agent-computers"] button[data-computer="${id}"]`)!;
const starts = () => calls.filter((c) => c.url.endsWith("/sessions"));
const messages = () => calls.filter((c) => c.url.endsWith("/messages"));
// nothing is made or checked for a worktree before a start any more
const worktreeCalls = () => calls.filter((c) => c.url.includes("/worktree/"));
async function input(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
  await act(async () => {
    const prototype = el.tagName === "TEXTAREA" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const type = (text: string) => input(textarea(), text);
const click = (text: string) => act(async () => button(text).click());
function Harness() {
  const [open, setOpen] = useState(true);
  const [preset, setPreset] = useState<NewAgentPreset>();
  useEffect(() => onOpenNewAgent((next) => { setPreset(next); setOpen(true); }), []);
  return <><button onClick={() => setOpen(true)}>Reopen start</button><button onClick={() => setOpen(false)}>Close externally</button>
    <NewAgent open={open} preset={preset} onClose={() => { closes++; setOpen(false); }} /><Toasts /></>;
}
const workspace = (overrides: Partial<WorkspaceTarget> = {}): WorkspaceTarget => ({
  machineId: "computer", workspaceId: "nested-empty", host: "herdr", cwd: "/projects/demo",
  label: "Empty nested workspace", owner: credentialOwner(), manager: "assistant", ...overrides,
});
async function target(next: WorkspaceTarget) {
  await act(async () => openNewAgent({ workspace: next }));
  await flush();
}
async function attach(name: string, image = false) {
  const el = document.querySelector<HTMLInputElement>('input[type="file"]')!;
  await act(async () => {
    const file = new File(["Synthetic attachment"], name, { type: image ? "image/png" : "text/plain" });
    Object.defineProperty(file, "arrayBuffer", { value: async () => new TextEncoder().encode("Synthetic attachment").buffer });
    Object.defineProperty(el, "files", { configurable: true, value: [file] });
    el.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

beforeEach(async () => {
  resetModelListsForTests();
  vi.useFakeTimers();
  vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
  calls = []; closes = 0; configured = false; configuredProvider = "claude"; launcherRows = [{ name: "claude", agent: "claude" }]; catalogRows = [];
  launcherModels = {};
  modelsStatus = 200;
  let preview = 0;
  vi.stubGlobal("URL", class extends URL {
    static createObjectURL = vi.fn(() => `blob:synthetic-preview-${++preview}`);
    static revokeObjectURL = vi.fn();
  });
  localStorage.clear();
  resetManagerChoice();
  setToken("synthetic-credential-a");
  localStorage.setItem("new.machine", "computer");
  localStorage.setItem("new.cwd.computer", "/projects/demo");
  localStorage.setItem("new.cwd.second", "/projects/other");
  Object.assign(getState(), { loaded: true, machines: [
    { id: "computer", name: "Synthetic computer", online: true },
    { id: "second", name: "Second computer", online: true },
  ], sessions: {}, seen: {}, launches: {}, features: [], interactions: [], answered: {} });
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const url = String(input);
    const call: Call = { url, body: typeof init.body === "string" ? JSON.parse(init.body) : undefined };
    calls.push(call);
    if (url.includes("/model-config/purposes/")) return configured
      ? json({ purpose: { id: "agent.new", name: "New agent", effective: { provider: `launcher.${configuredProvider}`, model: "synthetic-model", effort: "high" } }, providers: [] })
      : json({ error: "not found" }, 404);
    if (url.includes("/launchers/") && url.includes("/models")) {
      const launcher = launcherRows.find((l) => url.includes(`/launchers/${l.name}/`));
      if (modelsStatus !== 200) return json({ error: "Synthetic model list unavailable" }, modelsStatus);
      const catalog = launcherModels[launcher?.name ?? ""] ?? { models: [{ id: "synthetic-model", name: "Synthetic model", efforts: ["low", "high"] }] };
      return json({ agent: launcher?.agent_type || launcher?.agent || "claude", ...catalog });
    }
    if (url.endsWith("/launchers")) return json({ launchers: launcherRows.map(described) });
    if (url.includes("/dirs?")) return json({ path: "/projects", entries: [] });
    if (url.endsWith("/sessions")) return json({ session: { machine_id: call.body!.machine_id, session_id: "synthetic-started", title: "Synthetic started", status: "idle" } });
    if (url.includes("/files?")) return json({ path: "/uploads/submitted.txt" });
    if (url.endsWith("/workspaces")) return json({ workspaces: catalogRows });
    return json({});
  }));
  host = document.createElement("div"); document.body.append(host);
  root = createRoot(host);
  await act(async () => root.render(<Harness />));
  await flush();
  await type("Submitted task");
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  Object.assign(getState(), before);
  resetManagerChoice();
  localStorage.clear();
  vi.unstubAllGlobals(); vi.useRealTimers();
  history.replaceState({}, "", "/");
});

describe("New Agent start admission and ownership", () => {
  it("admits only one Start across repeated click and shortcut events", async () => {
    const start = button(t("newagent.start"));
    const box = textarea();
    await act(async () => {
      start.click();
      // the sheet closes once this batch is done: the same Start and box hear the repeats
      expect(start.isConnected && box.isConnected).toBe(true);
      box.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
      start.click();
    });
    expect(closes).toBe(1);
    expect(Object.keys(getState().launches)).toHaveLength(1);
    await tick();
    expect(starts()).toHaveLength(1); expect(messages()).toHaveLength(1);
  });

  it("rejects Start after Cancel in the same batch and retains the editable draft", async () => {
    await act(async () => openNewAgent({
      forwards: [{ id: "forwarded", kind: "context", title: "Forwarded item", url: "", text: "Forwarded body" }],
    }));
    await attach("retained.txt");
    expect(document.querySelector("[data-new-agent-forward]")).not.toBeNull();
    const box = textarea();
    await act(async () => {
      button(t("common.cancel")).click();
      expect(box.isConnected).toBe(true);
      box.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    });
    expect(closes).toBe(1);
    expect(Object.keys(getState().launches)).toHaveLength(0);

    await act(async () => openNewAgent());
    expect(textarea().value).toBe("Submitted task");
    expect(document.body.textContent).toContain("retained.txt");
    expect(document.querySelector("[data-new-agent-forward]")).toBeNull();
  });

  it.each(["different text", "edit away and back"])("submits its snapshot and keeps %s plus later attachments", async (edit) => {
    await attach("submitted.txt");
    await click(t("newagent.start"));
    expect(closes).toBe(1);
    // opened again before the admitted start is delivered: a draft of its own
    await click("Reopen start");
    expect(textarea().value).toBe("");
    expect(document.body.textContent).not.toContain("submitted.txt");
    await type("Later task");
    if (edit === "edit away and back") await type("Submitted task");
    await attach("later.txt");
    expect(starts()).toHaveLength(0);
    await tick();
    expect(starts()).toHaveLength(1);
    expect(starts()[0].body).toMatchObject({ machine_id: "computer", cwd: "/projects/demo", async: true });
    expect(messages()[0].body!.text).toBe("Submitted task\n/uploads/submitted.txt");
    const expected = edit === "different text" ? "Later task" : "Submitted task";
    expect(localStorage.getItem("draft:new-agent")).toBe(expected);
    expect(textarea().value).toBe(expected);
    expect(document.body.textContent).toContain("later.txt");
    expect(document.body.textContent).not.toContain("submitted.txt");
    expect(calls.filter((c) => c.url.includes("/files?"))).toHaveLength(1);
  });

  it("keeps admitted image content after the draft lets it go and gives launch previews their own lifetime", async () => {
    await attach("submitted.png", true);
    const original = document.querySelector<HTMLImageElement>('img[alt="submitted.png"]')!.src;
    await click(t("newagent.start"));
    // the sheet's draft let its preview go; the launch made its own from the same file
    expect(URL.revokeObjectURL).toHaveBeenCalledWith(original);
    const launch = Object.values(getState().launches)[0];
    expect(launch.attachments[0].name).toBe("submitted.png");
    expect(launch.attachments[0].url).not.toBe(original);
    expect(URL.revokeObjectURL).not.toHaveBeenCalledWith(launch.attachments[0].url);
    await click("Reopen start");
    await attach("later.png", true);
    expect(starts()).toHaveLength(0);
    await tick();
    // the scaler (lib/image-scale.ts) is a lazy chunk that loads in real time
    await act(async () => void (await vi.waitFor(() => expect(messages().length).toBeGreaterThan(0))));
    expect(messages()[0].body).toMatchObject({ text: "Submitted task", images: [{ mime: "image/png" }] });
    expect(document.querySelector('img[alt="later.png"]')).not.toBeNull();
    expect(document.querySelector('img[alt="submitted.png"]')).toBeNull();
  });

  it("keeps the admitted model settings while later choices remain editable", async () => {
    configured = true;
    await click(t("common.cancel")); await click("Reopen start"); await flush();
    await click(t("newagent.start"));
    expect(closes).toBe(2);
    // a model picked in the panel after admission changes the form, not the start on its way
    await click("Reopen start"); await flush();
    await act(async () => document.querySelector<HTMLButtonElement>("[data-testid=new-agent-model] [data-model-pill]")!.click());
    await act(async () => vi.dynamicImportSettled());
    await flush();
    await act(async () => [...document.querySelectorAll<HTMLElement>("[data-panel-row]")].find((r) => r.dataset.panelRow === "model:claude\nsynthetic-model")!.click());
    await flush();
    expect(document.querySelector("[data-model-panel]")).toBeNull();
    expect(starts()).toHaveLength(0);
    await tick();
    expect(starts()).toHaveLength(1);
    expect(starts()[0].body).toMatchObject({ cwd: "/projects/demo" });
    expect(starts()[0].body).not.toHaveProperty("host");
    // Following the shared purpose leaves model/effort resolution to the hub.
    expect(starts()[0].body!.launcher).toBeUndefined();
    expect(starts()[0].body!.model).toBeUndefined();
    expect(starts()[0].body!.effort).toBeUndefined();
    expect(messages()).toHaveLength(1);
    // the later choice is the form's: the next start takes it
    await click(t("newagent.start")); await tick();
    expect(starts()).toHaveLength(2);
    expect(starts()[1].body).toMatchObject({ launcher: "claude", model: "synthetic-model" });
  });

  it("starts directly through the existing launch flow and clears only the submitted content", async () => {
    await attach("submitted.txt");
    await click(t("newagent.start"));
    expect(closes).toBe(1);
    expect(document.querySelector('[role="dialog"]')).toBeNull();
    await tick();
    expect(worktreeCalls()).toHaveLength(0);
    expect(starts()).toHaveLength(1); expect(starts()[0].body).toMatchObject({ cwd: "/projects/demo", launcher: "claude", async: true });
    expect(messages()[0].body!.text).toBe("Submitted task\n/uploads/submitted.txt");
    expect(localStorage.getItem("draft:new-agent")).toBeNull();
  });
});

describe("New Agent exact workspace destinations", () => {
  it("starts in the exact workspace it was given, naming no terminal host", async () => {
    const selected = workspace();
    await target(selected);
    const card = document.querySelector('[data-testid="new-agent-workspace"]')!;
    expect(card.textContent).toContain(selected.label);
    expect(card.textContent).toContain(selected.cwd);
    expect(card.textContent).not.toContain(selected.workspaceId);
    expect(card.textContent).not.toContain(selected.owner);
    // the workspace stands in for the folder step, and only its computer can be chosen
    expect(document.querySelector('input[placeholder="' + t("newagent.folder_placeholder") + '"]')).toBeNull();
    expect(tile("computer").getAttribute("aria-pressed")).toBe("true");
    expect(tile("second").disabled).toBe(true);
    await tick(401);
    expect(worktreeCalls()).toHaveLength(0);
    await click(t("newagent.start")); await tick();
    expect(starts()).toHaveLength(1);
    expect(starts()[0].body).toMatchObject({ machine_id: "computer", cwd: selected.cwd, workspace_id: selected.workspaceId, launcher: "claude", async: true });
    expect(starts()[0].body).not.toHaveProperty("host");
    expect(worktreeCalls()).toHaveLength(0);
    expect(messages()[0].body!.text).toBe("Submitted task");
  });

  it("replaces the exact workspace identity when two workspaces share a directory", async () => {
    await target(workspace({ workspaceId: "parent", label: "Parent workspace" }));
    await target(workspace({ workspaceId: "nested-empty", label: "Empty nested workspace" }));
    expect(document.querySelector('[data-testid="new-agent-workspace"]')!.textContent).not.toContain("Parent workspace");
    await click(t("newagent.start")); await tick();
    expect(starts()).toHaveLength(1);
    expect(starts()[0].body).toMatchObject({ workspace_id: "nested-empty", cwd: "/projects/demo" });
  });

  it("uses the workspace's machine and directory over legacy preset fields", async () => {
    const selected = workspace({ machineId: "second", cwd: "/projects/child" });
    await act(async () => openNewAgent({ machineId: "computer", cwd: "/ignored", workspace: selected }));
    await flush();
    await click(t("newagent.start")); await tick();
    expect(starts()[0].body).toMatchObject({ machine_id: "second", cwd: selected.cwd, workspace_id: selected.workspaceId });
  });

  it("goes back to choosing a folder from the exact workspace and starts there without the workspace's identity", async () => {
    await target(workspace());
    await click(t("newagent-workspace.choose_folder"));
    expect(document.querySelector('[data-testid="new-agent-workspace"]')).toBeNull();
    expect(tile("second").disabled).toBe(false);
    expect(document.querySelector<HTMLInputElement>('[data-testid="new-agent-folder-path"]')!.value).toBe("/projects/demo");
    await click(t("newagent.start")); await tick();
    expect(starts()).toHaveLength(1);
    expect(starts()[0].body).toMatchObject({ machine_id: "computer", cwd: "/projects/demo" });
    expect(starts()[0].body).not.toHaveProperty("workspace_id");
    expect(starts()[0].body).not.toHaveProperty("host");
  });

  it.each(["owner", "manager", "credential change", "machine manager change", "default manager change"])("blocks a stale %s while retaining the draft", async (change) => {
    await target(workspace(change === "owner" ? { owner: "retired-owner" } : change === "manager" ? { manager: "retired-manager" } : {}));
    if (change === "credential change") await act(async () => setToken("synthetic-credential-b"));
    if (change === "machine manager change") await act(async () => applyMachine({ id: "computer", name: "Synthetic computer", online: true, manager: "other-manager" }));
    if (change === "default manager change") await act(async () => setRosterDefault("other-manager"));
    await flush();
    expect(button(t("newagent.start")).disabled).toBe(true);
    expect(document.querySelector('[role="alert"]')!.textContent).toBe(t("newagent-workspace.owner_changed"));
    await act(async () => textarea().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true })));
    await tick();
    expect(starts()).toHaveLength(0);
    expect(textarea().value).toBe("Submitted task");
  });

  it("keeps an offline destination selected instead of substituting another machine", async () => {
    await target(workspace({ machineId: "second" }));
    await act(async () => applyMachine({ id: "second", name: "Second computer", online: false }));
    await flush();
    expect(button(t("newagent.start")).disabled).toBe(true);
    expect(document.querySelector('[data-testid="new-agent-workspace"]')!.textContent).toContain("Empty nested workspace");
    expect(tile("second").getAttribute("aria-pressed")).toBe("true");
    expect(tile("computer").getAttribute("aria-pressed")).toBe("false");
    expect(document.querySelector('[data-testid="new-agent-summary"]')!.textContent).toContain("Second computer");
    expect(starts()).toHaveLength(0);
  });

  it.each(["credential", "manager"])("checks a changed %s synchronously before keyboard admission", async (change) => {
    await target(workspace());
    await act(async () => {
      if (change === "credential") setToken("synthetic-credential-b");
      else setRosterDefault("other-manager");
      textarea().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", ctrlKey: true, bubbles: true }));
    });
    await tick();
    expect(starts()).toHaveLength(0);
    expect(localStorage.getItem("draft:new-agent")).toBe("Submitted task");
  });
});

describe("inline-first-prompt text starts (#1842)", () => {
  it.each([false, true])("starts a text-only compatible alias inline (follow default: %s)", async (followDefault) => {
    await click("Close externally");
    launcherRows = [{ name: "work", agent_type: "agy" }];
    configured = followDefault;
    configuredProvider = "work";
    resetModelListsForTests();
    await click("Reopen start");
    await flush();
    await type("Inspect the project");
    await click(t("newagent.start")); await tick();
    expect(starts()).toHaveLength(1);
    expect(starts()[0].body).toMatchObject({ launcher: "work", agent_type: "agy", prompt: "Inspect the project" });
    expect(starts()[0].body).toHaveProperty("async", true);
    expect(messages()).toHaveLength(0);
  });
});

it.each([
  { kind: "claude", attachment: false, source: undefined },
  { kind: undefined, attachment: false, source: undefined },
])("preserves existing negotiation for $kind/attachment=$attachment/source=$source", async ({ kind, attachment, source }) => {
  await click("Close externally");
  launcherRows = [{ name: "work", agent_type: kind, source }];
  resetModelListsForTests();
  await click("Reopen start"); await flush();
  await type("Preserved task");
  if (attachment) await attach("retained.txt");
  await tick();
  await click(t("newagent.start")); await tick();
  // The existing start and message paths remain intact.
  expect(starts()).toHaveLength(1);
  expect(starts()[0].body).toMatchObject({ async: true, name_hint: "Preserved task" });
  expect(starts()[0].body).not.toHaveProperty("agent_type");
  expect(starts()[0].body).not.toHaveProperty("prompt");
  expect(messages()).toHaveLength(1);
  if (attachment) expect(messages()[0].body!.text).toContain("/uploads/submitted.txt");
});

it("preserves Codex inline creation with its advertised optional empty prompt", async () => {
  await click("Close externally");
  launcherRows = [{ name: "work", agent_type: "codex", prompt_optional: true }];
  resetModelListsForTests();
  await click("Reopen start"); await flush();
  await type(""); await tick();
  await click(t("newagent.start")); await tick();
  expect(starts()).toHaveLength(1);
  expect(starts()[0].body).toMatchObject({ agent_type: "codex" });
  expect(starts()[0].body).toHaveProperty("async", true);
  expect(starts()[0].body).not.toHaveProperty("prompt");
  expect(messages()).toHaveLength(0);
});

it("requires first input where the launcher says it needs one", async () => {
  await click("Close externally");
  launcherRows = [{ name: "work", agent_type: "agy", prompt_optional: false }];
  resetModelListsForTests();
  await click("Reopen start"); await flush();
  await type(" "); await tick();
  expect(button(t("newagent.start")).disabled).toBe(true);
  await click(t("newagent.start")); await tick();
  expect(starts()).toHaveLength(0);
  expect(messages()).toHaveLength(0);
});

it.each([false, true])("creates an inline session with its first attachment (image: %s)", async (image) => {
  await click("Close externally");
  launcherRows = [{ name: "work", agent_type: "agy", source: "zshrc" }];
  resetModelListsForTests();
  await click("Reopen start"); await flush();
  await type(image ? "" : "Inspect the attachment");
  await attach(image ? "figure.png" : "report.txt", image);
  await tick();
  expect(button(t("newagent.start")).disabled).toBe(false);
  await click(t("newagent.start")); await tick();
  expect(starts()).toHaveLength(1);
  expect(starts()[0].body).toMatchObject({ launcher: "work", agent_type: "agy" });
  expect(starts()[0].body).not.toHaveProperty("host");
  expect(starts()[0].body).toHaveProperty("async", true);
  if (image) {
    expect(starts()[0].body?.images).toEqual([{ mime: "image/png", data: "AQID" }]);
    expect(starts()[0].body).not.toHaveProperty("prompt");
  } else {
    expect(starts()[0].body?.prompt).toBe("Inspect the attachment\n/uploads/submitted.txt");
    expect(starts()[0].body).not.toHaveProperty("name_hint");
    expect(calls.findIndex((c) => c.url.includes("/files?"))).toBeLessThan(calls.indexOf(starts()[0]));
  }
  expect(messages()).toHaveLength(0);
});
