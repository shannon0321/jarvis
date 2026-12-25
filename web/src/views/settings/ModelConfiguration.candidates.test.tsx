// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { formatDate, initI18n, t } from "../../i18n";
import type { ModelBinding, ModelProvider, ModelPurpose } from "../../lib/model-config";
import { MANAGER_HEADER } from "../../lib/manager-choice";
import { ModelConfiguration, useModelConfiguration } from "./ModelConfiguration";
import { effortTitle } from "../../lib/session-actions";
import { isolateBlock } from "../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
const candidatesStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  candidatesStubs.matchMedia = ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} }));
});
const childPurposesStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  childPurposesStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
vi.mock("../../lib/store", () => ({ useStore: (select: (s: { machines: []; features: [] }) => unknown) => select({ machines: [], features: [] }) }));
vi.mock("../../ui/atoms", async (original) => ({ ...(await original<typeof import("../../ui/atoms")>()), toast: vi.fn() }));
vi.mock("../../lib/outbox", () => ({ prefillPersona: vi.fn(async () => {}) }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("candidates", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("./ConfigurationManager", await (() => ({ ConfigurationManager: ({ children }: { children: (id: string) => unknown }) => children("manager-b") }))());
  });

  beforeAll(() => {
    mediaStub.use = candidatesStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const providers: ModelProvider[] = [
    { id: "launcher.primary", name: "North", kind: "api", has_key: true, model: "default-a" },
    { id: "launcher.messages", name: "South", kind: "launcher", api: "messages", has_key: true },
    { id: "launcher.cli", name: "On this computer", kind: "launcher", api: "responses", has_key: true },
    { id: "legacy.ai", name: "Legacy", kind: "api", has_key: true },
    { id: "launcher.no-key", name: "No key", kind: "api" },
    { id: "launcher.hidden", name: "Hidden", kind: "api", has_key: true, hidden: true },
    { id: "launcher.other", name: "Another purpose", kind: "api", has_key: true },
  ];

  const last = "2026-09-14T12:30:00Z";

  let current: ModelPurpose, root: Root, host: HTMLDivElement;

  let writes: { body: Record<string, unknown>; manager: string | null }[];

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

  const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]')!;

  const tr = (key: string, index = 1) => t(`settings-modelconfiguration.candidate_${key}`, { index });

  const control = <T extends HTMLElement,>(label: string): T => Array.from(dialog().querySelectorAll<T>("[aria-label]")).find((e) => e.getAttribute("aria-label") === label)!;

  const mode = () => control<HTMLSelectElement>(tr("title"));

  const provider = (i: number) => control<HTMLSelectElement>(tr("provider", i));

  const model = (i: number) => control<HTMLInputElement>(tr("model", i));

  const action = (name: string) => [...dialog().querySelectorAll("button")].find((b) => b.textContent === name || b.getAttribute("aria-label") === name)!;

  const click = async (node: HTMLElement) => act(async () => node.click());

  const choose = async (el: HTMLSelectElement, value: string) => act(async () => { el.value = value; el.dispatchEvent(new Event("change", { bubbles: true })); });

  const type = async (el: HTMLInputElement, value: string) => act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });

  const render = async () => {
    function Harness() {
      const [open, setOpen] = useState<string | null>(current.id);
      const config = useModelConfiguration("manager-b");
      return <ModelConfiguration manager="manager-b" config={config} open={open} onOpen={setOpen} />;
    }
    await act(async () => root.render(<Harness />));
  };

  beforeEach(async () => {
    await initI18n("en");
    current = { id: "extension.library", name: "Library", group: "Extensions", kind: "api", category_id: "kb", parent: "kb",
      revision: 7, fields: ["provider", "model"], override: {}, effective: { provider: "launcher.primary", model: "default-a" }, provider_ids: providers.slice(0, -1).map((p) => p.id),
      candidates: { mode: "extension", modes: ["extension", "off", "custom"], most: 2, custom: [], direct_provider_ids: ["launcher.primary", "launcher.messages", "launcher.other"],
        requested: [{ last_used: last, models: [{ model: "first", provider: "launcher.primary", provider_name: "North", available: true }, { model: "missing", available: false, problem: "No configured provider offers this model" }] }] } };
    writes = [];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0];
      if (path.endsWith("/model-config")) return json({ purposes: [current], providers });
      if (path.endsWith(`/purposes/${current.id}`)) {
        if (init?.method === "PATCH") {
          const body = JSON.parse(String(init.body)); writes.push({ body, manager: new Headers(init.headers).get(MANAGER_HEADER) });
          if (body.revision !== current.revision) return json({ error: "revision conflict" }, 409);
        }
        return json({ purpose: current, providers });
      }
      throw Error(`Unexpected request: ${path}`);
    }));
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });

  afterEach(async () => { act(() => root.unmount()); host.remove(); vi.unstubAllGlobals(); await initI18n("en"); });

  describe("extension candidate settings", () => {
    it.each(["en", "zh-Hans"])("shows ordered requests, resolution, problems and last use in %s", async (lang) => {
      await initI18n(lang); await render();
      expect(mode().value).toBe("extension");
      expect([...mode().options].map((o) => o.text)).toEqual([tr("extension"), tr("off"), tr("custom")]);
      const history = dialog().querySelector("details")!;
      expect(history.open).toBe(false); await click(history.querySelector("summary")!);
      expect([...history.querySelectorAll("li")].map((li) => li.textContent)).toEqual(["firstNorth", `missing${tr("unavailable")} · No configured provider offers this model`]);
      expect(history.querySelector("time")?.textContent).toContain(formatDate(last, { dateStyle: "medium", timeStyle: "short" }));
      expect(writes).toEqual([]);
    });

    it("edits, caps, reorders and removes pairs, including a provider default, in one sparse revisioned write", async () => {
      await render(); await choose(mode(), "custom");
      expect(action(t("common.save")).disabled).toBe(true);
      expect([...provider(1).options].map((o) => o.value)).toEqual(["", "launcher.primary", "launcher.messages"]);
      await choose(provider(1), "launcher.primary"); await type(model(1), "manual/model"); await click(action(tr("add")));
      await choose(provider(2), "launcher.primary"); await type(model(2), " manual/model ");
      expect(action(tr("add")).disabled).toBe(true); expect(action(t("common.save")).disabled).toBe(true);
      expect(dialog().textContent).toContain(tr("duplicate"));
      await choose(provider(2), "launcher.messages"); expect(model(2).value).toBe("");
      await click(action(tr("up", 2))); expect(provider(1).value).toBe("launcher.messages");
      await click(action(tr("down", 1))); await click(action(tr("remove", 1))); expect(provider(1).value).toBe("launcher.messages");
      await click(action(tr("add"))); await choose(provider(2), "launcher.primary"); await type(model(2), " model-b ");
      await click(action(t("common.save")));
      expect(writes).toEqual([{ manager: "manager-b", body: { revision: 7, candidates: { mode: "custom", custom: [{ provider: "launcher.messages", model: "" }, { provider: "launcher.primary", model: "model-b" }] } } }]);
    });

    it("preserves a saved provider default and leaves candidates out of an ordinary binding edit", async () => {
      current.candidates!.mode = "custom";
      current.candidates!.custom = [{ provider: "launcher.primary", model: "default-a", configured_model: "", available: true }];
      await render(); expect(model(1).value).toBe("");
      await type(control<HTMLInputElement>(t("settings-modelconfiguration.specific_model")), "binding-only");
      await click(action(t("common.save"))); expect(writes[0].body).toMatchObject({ revision: 7, model: "binding-only" });
      expect(writes[0].body).not.toHaveProperty("candidates");
    });

    it("retains a deleted connection for repair and keeps empty configured_model when reordering", async () => {
      current.candidates!.mode = "custom";
      current.candidates!.custom = [
        { provider: "launcher.retired", provider_name: "Retired", model: "old-model", available: false, problem: "Connection removed" },
        { provider: "launcher.primary", model: "default-a", configured_model: "", available: true },
      ];
      await render(); expect(provider(1).selectedOptions[0].text).toBe("Retired");
      expect(dialog().textContent).toContain("Connection removed"); expect(model(2).value).toBe("");
      await click(action(tr("up", 2))); expect(action(t("common.save")).disabled).toBe(true);
      expect(action(t("settings-modelconfiguration.restore")).disabled).toBe(true);
      await choose(provider(2), "launcher.messages"); await type(model(2), "replacement");
      await click(action(t("common.save")));
      expect(writes[0].body).toEqual({ revision: 7, candidates: { mode: "custom", custom: [
        { provider: "launcher.primary", model: "" }, { provider: "launcher.messages", model: "replacement" },
      ] } });
    });

    it("uses the manager's authoritative list even when old provider metadata is missing", async () => {
      current.candidates!.modes = ["off", "custom"]; current.candidates!.mode = "off";
      current.candidates!.direct_provider_ids = ["launcher.no-key", "launcher.other"];
      await render(); expect([...mode().options].map((option) => option.value)).toEqual(["off", "custom"]);
      await choose(mode(), "custom");
      expect(provider(1).value).toBe("launcher.no-key");
      expect([...provider(1).options].map((option) => option.value)).toEqual(["", "launcher.no-key"]);
      await click(action(t("common.save")));
      expect(writes[0].body).toEqual({ revision: 7, candidates: { mode: "custom", custom: [{ provider: "launcher.no-key", model: "" }] } });
    });

    it("keeps unsaved rows on a 409 and requires explicit reload before using the newer revision", async () => {
      await render(); await choose(mode(), "custom"); await choose(provider(1), "launcher.primary"); await type(model(1), "my-pending");
      current = { ...current, revision: 8, candidates: { ...current.candidates!, mode: "off" } };
      await click(action(t("common.save")));
      expect(model(1).value).toBe("my-pending"); expect(action(t("common.save")).disabled).toBe(true);
      await click(action(t("common.save"))); expect(writes).toHaveLength(1);
      await click(action(t("settings-modelconfiguration.reload_discard"))); expect(mode().value).toBe("off");
      await choose(mode(), "extension"); await click(action(t("common.save")));
      expect(writes[1].body).toEqual({ revision: 8, candidates: { mode: "extension" } });
    });

    it("saves off and a changed ordinary binding atomically", async () => {
      await render(); await choose(mode(), "off"); await type(control<HTMLInputElement>(t("settings-modelconfiguration.specific_model")), "shared-draft");
      await click(action(t("common.save")));
      expect(writes).toHaveLength(1); expect(writes[0].body).toMatchObject({ revision: 7, model: "shared-draft", candidates: { mode: "off" } });
    });

    it("respects an empty direct list even when keyed providers exist", async () => {
      current.candidates!.direct_provider_ids = []; current.candidates!.requested = [];
      await render(); expect(dialog().textContent).toContain(tr("no_requests")); await choose(mode(), "custom");
      expect(action(tr("add")).disabled).toBe(true); expect(action(t("common.save")).disabled).toBe(true); expect(dialog().textContent).toContain(tr("no_providers"));
      await choose(mode(), "off"); await click(action(t("common.save"))); expect(writes[0].body).toEqual({ revision: 7, candidates: { mode: "off" } });
    });

    it("filters older hub providers conservatively, preserving its original model spelling", async () => {
      delete current.candidates!.direct_provider_ids; current.candidates!.mode = "custom";
      current.candidates!.custom = [{ model: "old/choice", provider: "launcher.primary", available: true }]; await render();
      expect([...provider(1).options].map((o) => o.value)).toEqual(["", "launcher.primary", "launcher.messages"]); expect(model(1).value).toBe("old/choice");
      await type(model(1), "bad model"); expect(action(t("common.save")).disabled).toBe(true);
      await type(model(1), "old/choice"); await click(action(t("common.save"))); expect(writes[0].body).not.toHaveProperty("candidates");
    });

    it("keeps the ordinary editor for an older extension without candidates", async () => {
      delete current.candidates;
      await render(); expect(mode()).toBeUndefined(); expect(action(t("common.save"))).toBeDefined();
    });
  });
});

// The editors of the uses with a record of their own under a category that Settings keeps: the main chat's own use (the
// recovery card's way out, opened by its link) and an extension's own use (no persona_settings key, opened from its row).
describe("child purposes", () => {
  isolateBlock({ swapped, language: true });

  beforeAll(async () => {
    swapped.current.set("./ConfigurationManager", await (() => ({ ConfigurationManager: ({ children }: { children: (id: string) => unknown }) => children("assistant") }))());
  });

  beforeAll(() => {
    mediaStub.use = childPurposesStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const providers: ModelProvider[] = [
    { id: "launcher.claude", name: "Claude Code", kind: "launcher", agent: "claude" },
    { id: "launcher.codex", name: "Codex", kind: "launcher", agent: "codex" },
    { id: "api.messages", name: "Messages gateway", kind: "api", api: "messages", model: "api-default", has_key: true },
    { id: "api.chat", name: "Chat gateway", kind: "api", api: "chat", chat_effort: true, model: "chat-default", has_key: true },
  ];

  /** The catalog's names in the hub's language: the page's words take the category's name from there. */
  const NAMES: Record<string, Record<string, string>> = {
    en: { assistant: "Main chat", kb: "Information processing", room: "Conversation helper", minutes: "Summary helper" },
    "zh-Hans": { assistant: "主对话", kb: "信息处理", room: "对话助手", minutes: "摘要助手" },
  };

  const ROOM_DESCRIPTION = "Helps answer questions in conversations.";

  /** The main chat's own use, set apart from Main chat, and an extension's own use under Information processing. */
  const ROOM = "assistant.main";

  const MINUTES = "extension.processing";

  /** What the two categories run on: what each use follows while its record is empty. */
  const MAIN: ModelBinding = { provider: "launcher.claude", model: "claude-model" };

  const KB: ModelBinding = { provider: "api.messages", model: "kb-model" };

  const categoryBinding = (id: string) => id === ROOM ? MAIN : KB;

  /** Claude Code's /model list on the launcher (#943), with its own default. */
  const CLAUDE_MODELS = { agent: "claude", models: [
    { id: "default", name: "Default", default: true, resolved: "launcher-default-model", efforts: ["low", "medium", "high"] },
    { id: "claude-model", name: "Claude model", efforts: ["low", "medium", "high"] },
    { id: "claude-small", name: "Claude small", efforts: ["low"] },
  ] };

  let lang: string;

  const name = (key: string) => NAMES[lang][key];

  const fields = ["provider", "model", "effort"];

  const category = (id: string, kind: ModelPurpose["kind"], launch: ModelPurpose["launch"], effective: ModelBinding, extra: Partial<ModelPurpose> = {}): ModelPurpose => ({
    id, category_id: id, name: NAMES[lang][id] ?? id, group: "Default models", kind, launch, revision: 1, override: {}, effective,
    fields, uses: [{ name: "a use" }], provider_ids: providers.filter((p) => p.kind === kind || (kind === "launcher" && p.api === "messages")).map((p) => p.id), ...extra,
  });

  const catalog = (): ModelPurpose[] => {
    const main = category("assistant", "launcher", "headless", MAIN);
    const agents = category("agent.new", "launcher", "engine", { provider: "launcher.claude", model: "claude-model" }, { name: "Agents" });
    const kb = category("kb", "api", undefined, KB);
    const triage = category("inbox.triage", "api", undefined, { provider: "api.messages", model: "api-default" }, { name: "Information screening" });
    const use = (id: string, parent: ModelPurpose, extra: Partial<ModelPurpose>): ModelPurpose => ({
      ...parent, id, parent: parent.id, category_id: parent.id, uses: undefined, fields, revision: 0, inherited_from: parent.name, ...extra,
    });
    const lark = use("lark.agent", agents, { name: "Lark /agent", launch: "headless", inherited_from: "Agents" });
    const extension = use("extension.notes", kb, { name: "Notes extension", fields: ["provider", "model"], ...stored["extension.notes"] });
    const hubs = [main, agents, kb, triage, lark];
    if (showChildren) {
      hubs.push(
        use(ROOM, main, {
          name: name("room"), description: ROOM_DESCRIPTION, group: "Main chat's other uses", ...stored[ROOM], provider_ids: ["launcher.claude", "api.messages"],
        }),
        use(MINUTES, kb, { name: name("minutes"), description: "Summarizes text.", group: "Extensions", ...stored[MINUTES] }),
      );
    }
    return [...hubs, extension];
  };

  /** What the hub holds for each child purpose (and the extension's purpose, once set): its own record and revision. */
  let stored: Record<string, Pick<ModelPurpose, "override" | "effective" | "revision" | "inherited_from" | "fields">>;

  const follows = (id: string, effective: ModelBinding, revision = 0): void => {
    stored[id] = { override: {}, effective, revision, inherited_from: name(id === ROOM ? "assistant" : "kb"), fields };
  };

  /** What runs with a record of its own: a provider of its own with what it was given, else the category's with that. */
  const setApart = (id: string, override: ModelBinding, revision: number, own: string[] = fields): void => {
    stored[id] = { override, effective: override.provider ? override : { ...categoryBinding(id), ...override }, revision, inherited_from: undefined, fields: own };
  };

  let showChildren: boolean;

  let conflict: boolean;

  /** The hub lists Claude Code's models on its launcher; off, the editor has the plain field (a list it could not read). */
  let lists: boolean;

  /** The hub's catalog GET fails (the page's error), so the editor is reached only by its link. */
  let catalogFails: boolean;

  /** Held answers: the next catalog GET's (read when it was asked), and each save's. */
  let catalogGate: Promise<void> | undefined;

  let patchGate: Promise<void> | undefined;

  let parentFailures: number;

  let parentGated: boolean;

  let parentReleases: (() => void)[];

  let patches: { path: string; body: Record<string, unknown> }[];

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status });

  /** The paths the page asked the hub for, in order. */
  const requested = () => vi.mocked(fetch).mock.calls.map(([input]) => String(input).split("?")[0]);

  const hub = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const path = String(input).split("?")[0];
    const id = decodeURIComponent(path.split("/").pop() ?? "");
    if (init?.method === "PATCH") {
      const body = JSON.parse(String(init.body)) as Record<string, unknown>;
      patches.push({ path, body });
      if (patchGate) await patchGate;
      if (conflict || body.revision !== stored[id]?.revision) return json({ error: "revision conflict" }, 409);
      const override: ModelBinding = { ...stored[id].override };
      for (const field of ["provider", "model", "effort"] as const) {
        if (body[field] === null) delete override[field];
        else if (typeof body[field] === "string") override[field] = body[field];
      }
      if (Object.keys(override).length) setApart(id, override, stored[id].revision + 1);
      else follows(id, categoryBinding(id), stored[id].revision + 1);
      return json({ purpose: catalog().find((p) => p.id === id), providers });
    }
    if (path.endsWith("/model-config")) {
      if (catalogFails) return json({ error: "hub busy" }, 503);
      const body = { purposes: catalog(), providers };
      const gate = catalogGate;
      catalogGate = undefined;
      if (gate) await gate;
      return json(body);
    }
    const listed = catalog().find((p) => path.endsWith(`/purposes/${p.id}`));
    if (listed) {
      if (listed.id === "kb" && parentFailures > 0) {
        parentFailures--;
        return json({ error: "parent busy" }, 503);
      }
      const response = json({ purpose: listed, providers });
      if (listed.id === "kb" && parentGated) await new Promise<void>((resolve) => parentReleases.push(resolve));
      return response;
    }
    if (path.includes("/purposes/")) return json({ error: "not found" }, 404);
    if (path.endsWith("/models")) return lists && path.endsWith("/providers/launcher.claude/models") ? json(CLAUDE_MODELS) : json({ error: "unavailable" }, 404);
    throw new Error(`Unexpected request: ${path}`);
  };

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); }); };

  const rows = () => [...host.querySelectorAll<HTMLElement>("[data-model-purpose]")];

  const row = (id: string) => host.querySelector<HTMLElement>(`[data-model-purpose="${id}"]`)!;

  const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]')!;

  const button = (label: string, scope: ParentNode = document) => [...scope.querySelectorAll("button")].find((b) => b.textContent === label);

  const effort = () => dialog().querySelector<HTMLInputElement>('input[list="model-efforts"]');

  const effortSelect = () => [...dialog().querySelectorAll<HTMLSelectElement>("select")]
    .find((node) => node.closest("label")?.querySelector("span")?.textContent === t("settings-modelconfiguration.effort"));

  const modelField = () => dialog().querySelector<HTMLInputElement>(`input[aria-label="${t("settings-modelconfiguration.specific_model")}"]`);

  /** The launcher list's picker (its trigger), and one of its rows. */
  const picker = () => dialog().querySelector<HTMLButtonElement>("button[aria-expanded]");

  const option = (name: string) => [...dialog().querySelectorAll<HTMLButtonElement>('[role="option"]')].find((b) => b.textContent?.startsWith(name));

  /** The page, with the editor of `opened` open from the start (a link to it). */
  async function render(opened: string | null = null) {
    function Harness() {
      const [open, onOpen] = useState<string | null>(opened);
      const config = useModelConfiguration("assistant");
      return <ModelConfiguration manager="assistant" config={config} open={open} onOpen={onOpen} />;
    }
    await act(async () => root.render(<Harness />));
    await flush();
  }

  /** The editor of `id`, from its row. */
  async function open(id: string) {
    await act(async () => row(id).querySelector("button")!.click());
    await flush();
  }

  async function choose(value: string) {
    await act(async () => {
      const select = dialog().querySelector("select")!;
      select.value = value;
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flush();
  }

  function type(input: HTMLInputElement, value: string) {
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  async function useLanguage(next: string) {
    lang = next;
    await initI18n(next);
  }

  beforeEach(async () => {
    await useLanguage("en");
    showChildren = true;
    conflict = false;
    lists = false;
    catalogFails = false;
    catalogGate = undefined;
    patchGate = undefined;
    parentFailures = 0;
    parentGated = false;
    parentReleases = [];
    patches = [];
    providers.length = 4;
    Object.assign(KB, { provider: "api.messages", model: "kb-model" });
    delete KB.effort;
    providers[3].chat_effort = true;
    providers[3].models = undefined;
    providers[3].model_aliases = undefined;
    stored = {};
    follows(ROOM, MAIN);
    follows(MINUTES, KB);
    vi.stubGlobal("fetch", vi.fn(hub));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    await initI18n("zh-Hans");
  });

  describe("the editable child purposes' models ", () => {
    it("lists the main chat's own use after Main chat and an extension's own use under Extensions", async () => {
      await render();
      expect(rows().map((r) => r.dataset.modelPurpose)).toEqual([
        "assistant", ROOM, "lark.agent", "agent.new", "kb", "inbox.triage", MINUTES, "extension.notes",
      ]);
      expect(row(ROOM).closest("section")).toBe(row("assistant").closest("section"));
      expect(row(MINUTES).closest("section")).toBe(row("extension.notes").closest("section"));
      expect(row(ROOM).querySelector('[data-testid="purpose-description"]')?.textContent).toBe(ROOM_DESCRIPTION);
      expect(row(ROOM).textContent).toContain("Background process · claude -p");
      expect(row(MINUTES).textContent).toContain("Direct API · Messages");
      // nothing asked by their ids: the catalog has them
      expect(requested().filter((p) => p.includes("/purposes/"))).toEqual([]);
    });

    it.each([
      ["en", "Follows Main chat", "Follows Information processing", "Separately configured", "Custom", "Follow Main chat"],
      ["zh-Hans", "跟随 主对话", "跟随 信息处理", "单独设置", "自定义", "跟随 主对话"],
    ])("says what each follows by the category's name, or that it is set apart, in %s", async (language, room, minutes, separate, custom, reset) => {
      await useLanguage(language);
      follows(MINUTES, KB); // the hub names what it inherits from in its language
      await render();
      expect(row(ROOM).textContent).toContain(room);
      expect(row(MINUTES).textContent).toContain(minutes);
      expect(row(ROOM).textContent).not.toContain(separate);
      setApart(ROOM, { model: "claude-small" }, 3); // a model of its own is enough
      setApart(MINUTES, { effort: "low" }, 2);
      await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("settings-modelconfiguration.refresh")}"]`)!.click());
      await flush();
      expect(row(ROOM).textContent).toContain(separate);
      expect(row(ROOM).textContent).not.toContain(room);
      expect(row(MINUTES).textContent).toContain(custom);
      await open(ROOM);
      expect(dialog().textContent).toContain(separate);
      expect(button(reset, dialog())).toBeDefined();
    });

    it("the chat helper offers the providers and fields listed by the hub", async () => {
      await render();
      await open(ROOM);
      expect(dialog().textContent).toContain("Conversation helper");
      expect(dialog().textContent).toContain("Follows Main chat");
      const options = [...dialog().querySelectorAll<HTMLOptionElement>("select option")];
      expect(options.map((o) => o.value)).toEqual(["", "launcher.claude", "api.messages"]);
      expect(options[0].textContent).toBe("Follow Main chat");
      expect(dialog().querySelector('[role="radiogroup"]')).toBeNull();
      expect(effort()).not.toBeNull();
      await choose("api.messages");
      type(modelField()!, "api-model");
      type(effort()!, "high");
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: "/api/v1/model-config/purposes/assistant.main", body: { revision: 0, provider: "api.messages", model: "api-model", effort: "high" } }]);
      expect(row(ROOM).textContent).toContain("Separately configured");
      // its category is left as it was
      expect(row("assistant").textContent).toContain("claude-model");
    });

    it("the summary helper shows effort only where the provider takes one", async () => {
      await render();
      await open(MINUTES);
      expect([...dialog().querySelectorAll<HTMLOptionElement>("select option")][0].textContent).toBe("Use default");
      expect(effort()).not.toBeNull();
      await choose("api.chat");
      expect(effort()).toBeNull();
      expect(effortSelect()).toBeDefined();
      expect(dialog().textContent).not.toContain("Test connection");
      await choose("api.messages");
      expect(effort()).not.toBeNull();
      expect(effortSelect()).toBeUndefined();
    });

    it("uses the selected Chat model's exact capabilities and saves only a supported effort", async () => {
      providers[3].models = [
        { id: "chat-exact", efforts: ["low"], all_efforts: ["none", "low"] },
        { id: "chat-none", efforts: [], no_effort: true },
      ];
      setApart(MINUTES, { provider: "api.chat", model: "chat-exact" }, 4);
      await render();
      await open(MINUTES);
      expect([...effortSelect()!.options].map((option) => option.value)).toEqual(["", "off", "low"]);
      expect(effortSelect()!.disabled).toBe(false);
      type(modelField()!, "chat-none");
      await flush();
      expect(effortSelect()!.disabled).toBe(true);
      expect([...effortSelect()!.options].map((option) => option.value)).toEqual([""]);
      type(modelField()!, "chat-exact");
      await flush();
      await act(async () => {
        effortSelect()!.value = "low";
        effortSelect()!.dispatchEvent(new Event("change", { bubbles: true }));
      });
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: "/api/v1/model-config/purposes/extension.processing", body: { revision: 4, provider: "api.chat", model: "chat-exact", effort: "low" } }]);
    });

    it("uses the parent model and effort when an own record keeps the same Chat provider", async () => {
      Object.assign(KB, { provider: "api.chat", model: "parent-model", effort: "high" });
      providers[3].models = [
        { id: "parent-model", efforts: ["low"], all_efforts: ["none", "low"] },
        { id: "chat-default", efforts: ["high"], all_efforts: ["none", "high"] },
      ];
      stored[MINUTES] = {
        override: { provider: "api.chat", effort: "low" },
        effective: { provider: "api.chat", model: "parent-model", effort: "low" },
        revision: 4, fields,
      };
      await render();
      await open(MINUTES);
      expect([...effortSelect()!.options].map((option) => option.value)).toEqual(["", "off", "low"]);
      await act(async () => {
        effortSelect()!.value = "";
        effortSelect()!.dispatchEvent(new Event("change", { bubbles: true }));
      });
      expect(effortSelect()!.options[0].textContent).toBe(t("settings-modelconfiguration.api_effort_inherit", { effort: effortTitle("high") }));
    });

    it("uses effective inheritance for a same-provider Chat record when the catalog is unavailable", async () => {
      catalogFails = true;
      Object.assign(KB, { provider: "api.chat", model: "parent-model", effort: "high" });
      providers[3].models = [
        { id: "parent-model", efforts: ["low"], all_efforts: ["none", "low"] },
        { id: "chat-default", efforts: ["high"], all_efforts: ["none", "high"] },
      ];
      stored[MINUTES] = {
        override: { provider: "api.chat" },
        effective: { provider: "api.chat", model: "parent-model", effort: "high" },
        revision: 4, fields,
      };
      await render(MINUTES);
      expect([...effortSelect()!.options].map((option) => option.value)).toEqual(["", "off", "low"]);
      expect(effortSelect()!.options[0].textContent).toBe(t("settings-modelconfiguration.api_effort_inherit", { effort: effortTitle("high") }));
      await act(async () => {
        effortSelect()!.value = "low";
        effortSelect()!.dispatchEvent(new Event("change", { bubbles: true }));
      });
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: "/api/v1/model-config/purposes/extension.processing", body: { revision: 4, provider: "api.chat", model: null, effort: "low" } }]);
    });

    it("uses the linked parent after clearing a model override without the catalog", async () => {
      catalogFails = true;
      Object.assign(KB, { provider: "api.chat", model: "parent-model", effort: "high" });
      providers[3].models = [
        { id: "parent-model", efforts: ["low"], all_efforts: ["none", "low"] },
        { id: "child-model", efforts: ["high"], all_efforts: ["none", "high"] },
        { id: "chat-default", efforts: ["high"], all_efforts: ["none", "high"] },
      ];
      setApart(MINUTES, { model: "child-model" }, 4);
      await render(MINUTES);
      expect(requested()).toContain("/api/v1/model-config/purposes/kb");
      type(modelField()!, "");
      await flush();
      expect([...effortSelect()!.options].map((option) => option.value)).toEqual(["", "off", "low"]);
      await act(async () => {
        effortSelect()!.value = "low";
        effortSelect()!.dispatchEvent(new Event("change", { bubbles: true }));
      });
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: "/api/v1/model-config/purposes/extension.processing", body: { revision: 4, provider: null, model: null, effort: "low" } }]);
    });

    it("ignores an older retry after the newest linked parent loads", async () => {
      catalogFails = true;
      parentFailures = 1;
      parentGated = true;
      Object.assign(KB, { provider: "api.chat", model: "old-parent", effort: "high" });
      providers[3].models = [
        { id: "old-parent", efforts: ["low"], all_efforts: ["none", "low"] },
        { id: "new-parent", efforts: ["medium"], all_efforts: ["none", "medium"] },
        { id: "child-model", efforts: ["high"], all_efforts: ["none", "high"] },
        { id: "chat-default", efforts: ["high"], all_efforts: ["none", "high"] },
      ];
      setApart(MINUTES, { model: "child-model" }, 4);
      await render(MINUTES);
      expect(button("Retry", dialog())).toBeDefined();
      await act(async () => button("Retry", dialog())!.click());
      await flush();
      expect(parentReleases).toHaveLength(1);
      KB.model = "new-parent";
      await act(async () => button("Retry", dialog())!.click());
      await flush();
      expect(parentReleases).toHaveLength(2);
      await act(async () => parentReleases[1]());
      await flush();
      await act(async () => parentReleases[0]());
      await flush();
      type(modelField()!, "");
      await flush();
      expect([...effortSelect()!.options].map((option) => option.value)).toEqual(["", "off", "medium"]);
      await act(async () => {
        effortSelect()!.value = "medium";
        effortSelect()!.dispatchEvent(new Event("change", { bubbles: true }));
      });
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: "/api/v1/model-config/purposes/extension.processing", body: { revision: 4, provider: null, model: null, effort: "medium" } }]);
    });

    it("keeps Chat effort when an older hub's explicit Chat binding switches to another Chat provider", async () => {
      delete providers[3].chat_effort;
      providers.push({ id: "api.chat-b", name: "Chat B", kind: "api", api: "chat", model: "chat-b-default", has_key: true });
      setApart(MINUTES, { provider: "api.chat", model: "chat-a", effort: "low" }, 4);
      await render();
      await open(MINUTES);
      await choose("api.chat-b");
      expect(effortSelect()).toBeDefined();
    });

    it("restores Messages effort from another provider's current-hub mark when the effective provider is missing", async () => {
      stored[MINUTES] = {
        override: {}, effective: { provider: "api.missing" }, revision: 4, fields: ["provider", "model"],
      };
      await render();
      await open(MINUTES);
      await choose("api.messages");
      expect(effort()).not.toBeNull();
    });

    it("the minutes' editor hides and omits Chat effort after a Messages switch on an older hub", async () => {
      delete providers[3].chat_effort;
      setApart(MINUTES, { provider: "api.messages", model: "api-model" }, 4);
      await render();
      await open(MINUTES);
      expect(effort()).not.toBeNull();
      await choose("api.chat");
      expect(effort()).toBeNull();
      type(modelField()!, "chat-model");
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: "/api/v1/model-config/purposes/extension.processing", body: { revision: 4, provider: "api.chat", model: "chat-model" } }]);
    });

    it.each([
      [ROOM, "Follow Main chat", "Follows Main chat"],
      [MINUTES, "Inherit", "Follows Information processing"],
    ])("%s goes back to following with explicit nulls and its own revision", async (id, reset, following) => {
      // on a Chat Completions connection the extension's use takes no effort, and the reset still clears one
      setApart(id, { provider: id === ROOM ? "launcher.claude" : "api.chat", model: "own-model" }, 5, id === ROOM ? fields : ["provider", "model"]);
      await render();
      await open(id);
      // the main chat's reset is longer than "Inherit": a line of its own above Cancel and Save where the three do not
      // fit; here, that Cancel and Save move together
      const footer = dialog().querySelector<HTMLElement>("[data-editor-footer]");
      if (id === ROOM) {
        expect(button(reset, footer!)!.parentElement).toBe(footer);
        expect(button("Cancel", footer!)!.parentElement).toBe(button("Save", footer!)!.parentElement);
      } else {
        expect(footer).toBeNull();
      }
      await act(async () => button(reset, dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: `/api/v1/model-config/purposes/${id}`, body: { revision: 5, provider: null, model: null, effort: null } }]);
      expect(stored[id].override).toEqual({});
      expect(row(id).textContent).toContain(following);
      expect(document.querySelector('[role="dialog"]')).toBeNull();
    });

    it("keeps the draft and blocks saving and the reset after a conflict, until reloaded", async () => {
      await render();
      await open(ROOM);
      const model = () => modelField()!;
      type(model(), "draft-model");
      setApart(ROOM, { model: "elsewhere" }, 1); // saved on another device meanwhile
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches.map((p) => p.body.revision)).toEqual([0]);
      expect(model().value).toBe("draft-model");
      expect(dialog().textContent).toContain(t("settings-modelconfiguration.conflict"));
      expect(button("Save", dialog())!.disabled).toBe(true);
      expect(button("Follow Main chat", dialog())!.disabled).toBe(true);
      await act(async () => button(t("settings-modelconfiguration.reload_discard"), dialog())!.click());
      await flush();
      expect(model().value).toBe("elsewhere");
      await act(async () => button("Follow Main chat", dialog())!.click());
      await flush();
      expect(patches.map((p) => p.body)).toEqual([
        { revision: 0, provider: null, model: "draft-model", effort: null },
        { revision: 1, provider: null, model: null, effort: null },
      ]);
    });

    it("the room, set back to following, previews Main chat's launcher and its list, with Main chat's model as Default", async () => {
      lists = true;
      setApart(ROOM, { provider: "api.messages", model: "api-model" }, 2);
      await render();
      await open(ROOM);
      // on its own Messages connection: the plain field, and no launcher's list asked for
      expect(picker()).toBeNull();
      expect(modelField()!.value).toBe("api-model");
      expect(requested().filter((p) => p.endsWith("/models"))).toEqual([]);
      await choose("");
      // what it runs on once saved: Main chat's launcher, not the connection it is leaving
      expect(requested().filter((p) => p.endsWith("/models"))).toEqual(["/api/v1/model-config/providers/launcher.claude/models"]);
      expect(dialog().querySelector("[data-execution-preview]")!.textContent).toBe("Background process · claude -p");
      expect(picker()!.textContent).toContain("claude-model");
      expect(picker()!.textContent).not.toContain("launcher-default-model");
    });

    it("the room with a model of its own: the list's Default is Main chat's model, and picking it follows Main chat", async () => {
      lists = true;
      setApart(ROOM, { model: "claude-small" }, 2);
      await render();
      await open(ROOM);
      expect(picker()!.textContent).toContain("Claude small");
      await act(async () => picker()!.click());
      await flush();
      // not the launcher's own default: with nothing of its own it runs Main chat's model
      expect(option("Default")!.textContent).toBe("Defaultclaude-model");
      await act(async () => option("Default")!.click());
      await flush();
      expect(picker()!.textContent).toContain("claude-model");
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches.map((p) => p.body)).toEqual([{ revision: 2, provider: null, model: null, effort: null }]);
      expect(row(ROOM).textContent).toContain("Follows Main chat");
    });

    it("the minutes on an older hub's Chat Completions connection offer effort again once the draft runs on one that takes it", async () => {
      // an older hub lists no effort while they run on a Chat Completions connection
      delete providers[3].chat_effort;
      setApart(MINUTES, { provider: "api.chat", model: "chat-model" }, 4, ["provider", "model"]);
      await render();
      await open(MINUTES);
      expect(effort()).toBeNull();
      expect(dialog().querySelector("[data-execution-preview]")!.textContent).toBe("Direct API · Chat");
      // following Information processing again: its Messages connection, which takes one
      await choose("");
      expect(dialog().querySelector("[data-execution-preview]")!.textContent).toBe("Direct API · Messages");
      expect(effort()).not.toBeNull();
      expect(modelField()!.placeholder).toBe("kb-model"); // its model, not the connection's default (api-default)
      await choose("api.chat");
      expect(effort()).toBeNull();
      await choose("api.messages");
      type(effort()!, "high");
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches.map((p) => p.body)).toEqual([{ revision: 4, provider: "api.messages", model: null, effort: "high" }]);
    });

    it("resets all three by the purpose's own data, also when the page's catalog did not load", async () => {
      catalogFails = true;
      setApart(MINUTES, { model: "own-model", effort: "low" }, 3, ["provider", "model"]);
      await render(MINUTES); // opened by its link
      expect(host.querySelector('[role="alert"]')?.textContent).toContain("hub busy");
      // without the catalog the editor cannot name the category: the plain reset, which still clears the effort
      await act(async () => button(t("settings-modelconfiguration.restore"), dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: "/api/v1/model-config/purposes/extension.processing", body: { revision: 3, provider: null, model: null, effort: null } }]);
      expect(stored[MINUTES].override).toEqual({});
    });

    it("an extension's purpose resets all three too", async () => {
      setApart("extension.notes", { effort: "low" }, 2, ["provider", "model"]);
      await render();
      await open("extension.notes");
      await act(async () => button(t("settings-modelconfiguration.restore"), dialog())!.click());
      await flush();
      expect(patches).toEqual([{ path: "/api/v1/model-config/purposes/extension.notes", body: { revision: 2, provider: null, model: null, effort: null } }]);
    });

    it("holds the launcher's list still while a save is on its way", async () => {
      lists = true;
      let release!: () => void;
      patchGate = new Promise((done) => { release = done; });
      await render();
      await open(ROOM);
      expect(picker()!.parentElement!.hasAttribute("inert")).toBe(false);
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(patches).toHaveLength(1);
      expect(picker()!.parentElement!.hasAttribute("inert")).toBe(true);
      release();
      await flush();
      expect(document.querySelector('[role="dialog"]')).toBeNull();
    });

    it("an older catalog answer does not put back what a save's reload replaced", async () => {
      let release!: () => void;
      catalogGate = new Promise((done) => { release = done; }); // the page's first GET answers late
      await render(ROOM);
      expect(rows()).toEqual([]);
      type(modelField()!, "own-model");
      await act(async () => button("Save", dialog())!.click());
      await flush();
      expect(row(ROOM).textContent).toContain("Separately configured");
      release(); // the GET from before the save, at last
      await flush();
      expect(row(ROOM).textContent).toContain("Separately configured");
      expect(row(ROOM).textContent).not.toContain("Follows Main chat");
    });

    it("preserves Lark /agent and the extension's purpose as they were", async () => {
      await render();
      expect(row("lark.agent").textContent).toContain(t("settings-modelconfiguration.lark_headless_inheritance"));
      expect(row("extension.notes").textContent).toContain("Follows Information processing");
    });

    it("against a hub without these child purposes: no rows, no requests by their ids, the rest as before", async () => {
      showChildren = false;
      await render();
      expect(rows().map((r) => r.dataset.modelPurpose)).toEqual(["assistant", "lark.agent", "agent.new", "kb", "inbox.triage", "extension.notes"]);
      expect(dialog()).toBeNull();
      expect(requested().filter((p) => p.includes(ROOM) || p.includes(MINUTES))).toEqual([]);
      expect(requested()).toEqual(["/api/v1/model-config"]);
      expect(host.querySelector('[role="alert"]')).toBeNull();
    });
  });
});
