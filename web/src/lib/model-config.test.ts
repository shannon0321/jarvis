import { afterEach, describe, expect, it, vi } from "vitest";
import {
  modelPurpose, modelSummary, runtimeFallbackText,
  type ModelProvider, type ModelPurpose,
} from "./model-config";
import {
  agentsOverride, chooseProvider, draftFor, effortOffered, executionForm, modelConfiguration, modelPatch, overridden,
  ownRecord, parentCategory, permissionModesForProvider, providersFor, purposeDescription, purposeGroups, resetPatch, saveModelPurpose, setApartFrom, withPurposeAfter,
  withUsesAfterCategories,
} from "./model-config-execution";

const purpose: ModelPurpose = {
  id: "lark.agent", name: "飞书 /agent", group: "对话", kind: "launcher", revision: 3,
  override: { provider: "strong", model: "main", effort: "high" },
  effective: { provider: "strong", model: "main", effort: "high" }, fields: ["provider", "model", "effort"],
};
const providers: ModelProvider[] = [
  { id: "strong", name: "常用启动器", kind: "launcher", hidden: true },
  { id: "other", name: "其他启动器", kind: "launcher" },
  { id: "hidden", name: "隐藏启动器", kind: "launcher", hidden: true },
  { id: "api", name: "直接 API", kind: "api" },
];

afterEach(() => vi.unstubAllGlobals());

describe("用途配置", () => {
  it("uses overrides for editing, never silently fixes a missing provider", () => {
    expect(draftFor(purpose)).toEqual({ provider: "strong", model: "main", effort: "high" });
    expect(draftFor({ ...purpose, override: { provider: "gone" } })).toEqual({ provider: "gone", model: "", effort: "" });
    expect(draftFor({ ...purpose, override: {} })).toEqual({ provider: "", model: "", effort: "" });
  });
  it("clears model and effort when the provider changes", () => {
    const draft = draftFor(purpose);
    expect(chooseProvider(draft, "api")).toEqual({ provider: "api", model: "", effort: "" });
    expect(chooseProvider(draft, "strong")).toBe(draft);
  });
  it("sends revision and explicit null to restore supported fields", () => {
    expect(modelPatch(purpose, { provider: " other ", model: "", effort: " low " })).toEqual({ revision: 3, provider: "other", model: null, effort: "low" });
    expect(modelPatch({ ...purpose, fields: ["model"] }, { provider: "ignored", model: "", effort: "high" })).toEqual({ revision: 3, model: null });
    expect(modelPatch({ ...purpose, fields: [] }, draftFor(purpose))).toEqual({ revision: 3 });
  });
  it("handles permission_mode on launcher purposes only and clears it when switching providers", () => {
    const withPerm: ModelPurpose = {
      ...purpose,
      override: { provider: "strong", permission_mode: "acceptEdits" },
      fields: ["provider", "model", "effort", "permission_mode"],
    };
    const draft = draftFor(withPerm);
    expect(draft.permission_mode).toBe("acceptEdits");
    expect(chooseProvider(draft, "other").permission_mode).toBe("");
    expect(modelPatch(withPerm, draft)).toMatchObject({ revision: 3, permission_mode: "acceptEdits" });
    expect(resetPatch(withPerm)).toMatchObject({ revision: 3, permission_mode: null });
    expect(permissionModesForProvider(withPerm, { id: "launcher.claude", name: "Claude", kind: "launcher", agent: "claude" }).length).toBeGreaterThan(0);
    expect(permissionModesForProvider(withPerm, { id: "launcher.solo", name: "One mode", kind: "launcher", agent: "acme", permission_modes: ["default"] })).toEqual([]);
    expect(permissionModesForProvider({ ...withPerm, kind: "api" }, { id: "api", name: "API", kind: "api" })).toEqual([]);
  });
  it("uses server capability candidates and keeps a referenced hidden provider", () => {
    expect(providersFor(purpose, providers).map((p) => p.id)).toEqual(["strong", "other"]);
    expect(providersFor({ ...purpose, provider_ids: ["api"] }, providers).map((p) => p.id)).toEqual(["api"]);
    expect(providersFor({ ...purpose, provider_ids: [] }, providers)).toEqual([]);
  });
  it("groups real purposes without generating skills", () => {
    const triage: ModelPurpose = { ...purpose, id: "inbox.triage", name: "分拣", group: "收件箱", kind: "api" };
    expect(purposeGroups([purpose, triage])).toEqual([["Persona 对话 · 后台进程", [purpose]], ["后台处理 · 直接 API", [triage]]]);
    expect(modelSummary(purpose, providers)).toBe("常用启动器 · main · 思考 high");
  });
  it("sets apart only the uses of Agents the hub gives fields of their own", () => {
    for (const id of ["lark.agent"]) {
      expect(agentsOverride({ ...purpose, id, parent: "agent.new" })).toBe(true);
      expect(agentsOverride({ ...purpose, id, parent: "agent.new", fields: [] })).toBe(false); // an older hub: read-only
      expect(agentsOverride({ ...purpose, id, parent: "agent.new", fields: undefined })).toBe(false);
    }
    expect(agentsOverride({ ...purpose, id: "agent.new" })).toBe(false); // the category itself
    expect(agentsOverride({ ...purpose, id: "inbox.judge", parent: "inbox.triage" })).toBe(false);
  });
});

describe("执行形态", () => {
  it("orders by kind and launch, with extension API purposes kept under Extensions", () => {
    const chat: ModelPurpose = { ...purpose, id: "assistant", launch: "headless" };
    const lark: ModelPurpose = { ...purpose, parent: "agent.new", launch: "headless" };
    const agents: ModelPurpose = { ...purpose, id: "agent.new", launch: "engine" };
    const api: ModelPurpose = { ...purpose, id: "kb", kind: "api" };
    const extension: ModelPurpose = { ...api, id: "extension.example", parent: "kb" };
    const voice: ModelPurpose = { ...purpose, id: "plugin.voice", kind: "plugin" };
    expect(purposeGroups([extension, api, agents, voice, chat, lark])).toEqual([
      ["Persona 对话 · 后台进程", [chat, lark]], ["Agents · 交互式", [agents]],
      ["后台处理 · 直接 API", [api]], ["扩展", [extension, voice]],
    ]);
    // An older hub's catalog still renders, without trusting its inheritance-group labels.
    expect(purposeGroups([{ ...chat, launch: undefined }])[0][0]).toBe("Persona 对话 · 后台进程");
    expect(purposeGroups([{ ...lark, launch: undefined }])[0][0]).toBe("Persona 对话 · 后台进程");
  });

  it("keeps form fixed while the provider, runtime, protocol and machine change its backend", () => {
    const chat: ModelPurpose = { ...purpose, id: "assistant", launch: "headless" };
    expect(executionForm(chat, providers)).toEqual({ label: "后台进程", backend: "claude -p" });
    expect(executionForm({ ...chat, effective: { provider: "launcher.codex" } }, providers).backend).toBe("codex app-server");
    const agent: ModelPurpose = { ...chat, id: "agent.new", launch: "engine" };
    expect(executionForm(agent, providers)).toEqual({ label: "交互式", backend: "按机器 · claude" });
    const machine = { id: "box", name: "Computer", online: true };
    expect(executionForm({ ...agent, machine_id: "box" }, providers, [machine]).backend).toBe("herdr · claude");
    expect(executionForm(agent, providers, [machine]).backend).toBe("按机器 · claude");
    for (const [protocol, backend] of [["messages", "Messages"], ["responses", "Responses"], ["chat", "Chat"]] as const) {
      const direct: ModelPurpose = { ...chat, id: "kb", kind: "api", launch: undefined, effective: { provider: "direct" } };
      expect(executionForm(direct, [{ id: "direct", name: "Direct", kind: "api", api: protocol }]))
        .toEqual({ label: "直接 API", backend });
    }
    // A launcher picked for an API purpose runs its CLI (claude -p, codex exec, agy -p), unless it is a managed one
    // speaking Messages (#5823, #12027).
    const kb: ModelPurpose = { ...chat, id: "kb", kind: "api", launch: undefined, effective: { provider: "launcher.x" } };
    expect(executionForm(kb, [{ id: "launcher.x", name: "Claude Code", kind: "launcher", agent: "claude" }]).backend).toBe("claude -p");
    expect(executionForm(kb, [{ id: "launcher.x", name: "Codex", kind: "launcher", agent: "codex" }]).backend).toBe("codex exec");
    expect(executionForm(kb, [{ id: "launcher.x", name: "Codex Managed", kind: "launcher", agent: "codex", api: "responses", has_key: true }]).backend).toBe("codex exec");
    expect(executionForm({ ...kb, effective: { provider: "launcher.codex" } }, [{ id: "launcher.codex", name: "Codex", kind: "launcher" }]).backend).toBe("codex exec");
    expect(executionForm(kb, [{ id: "launcher.x", name: "Antigravity", kind: "launcher", agent: "agy" }]).backend).toBe("agy -p");
    expect(executionForm({ ...kb, effective: { provider: "launcher.agy" } }, [{ id: "launcher.agy", name: "Antigravity", kind: "launcher" }]).backend).toBe("agy -p");
    expect(executionForm(kb, [{ id: "launcher.x", name: "Gateway", kind: "launcher", has_key: true }]).backend).toBe("Messages");
    expect(executionForm(kb, [{ id: "launcher.x", name: "Other", kind: "launcher", api: "chat", has_key: true }]).backend).toBe("claude -p");
  });
});

describe("主对话的运行方式", () => {
  const assistant: ModelPurpose = { ...purpose, id: "assistant", name: "主对话", override: { provider: "strong" }, effective: { provider: "strong" } };
  it("says nothing of the runtime in the summary", () => {
    expect(modelSummary({ ...assistant, effective: { provider: "strong" } }, providers)).toBe("常用启动器");
  });
});

describe("统一 API 契约", () => {
  it("loads catalog/detail and saves a single purpose, without exposing keys", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "mock" });
    const fetcher = vi.fn().mockImplementation(async (_url: string, init: RequestInit) => ({
      ok: true, status: 200,
      text: async () => JSON.stringify(init.method === "PATCH" ? { purpose, providers } : { purpose, purposes: [purpose], providers }),
    }));
    vi.stubGlobal("fetch", fetcher);
    expect((await modelConfiguration()).purposes).toEqual([purpose]);
    expect((await modelPurpose(purpose.id)).purpose).toEqual(purpose);
    expect((await saveModelPurpose(purpose, resetPatch(purpose))).purpose).toEqual(purpose);
    expect(fetcher.mock.calls.map((c) => c[0])).toEqual([
      "/api/v1/model-config", "/api/v1/model-config/purposes/lark.agent", "/api/v1/model-config/purposes/lark.agent",
    ]);
    expect(JSON.parse(fetcher.mock.calls[2][1].body)).toEqual({ revision: 3, provider: null, model: null, effort: null });
  });
  it("returns conflicts instead of retrying and overwriting newer settings", async () => {
    vi.stubGlobal("localStorage", { getItem: () => "mock" });
    const fetcher = vi.fn().mockResolvedValue({ ok: false, status: 409, text: async () => JSON.stringify({ error: "revision conflict" }) });
    vi.stubGlobal("fetch", fetcher);
    const draft = draftFor(purpose);
    await expect(saveModelPurpose(purpose, modelPatch(purpose, draft))).rejects.toMatchObject({ status: 409 });
    expect(draft).toEqual({ provider: "strong", model: "main", effort: "high" });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });
});

describe("model purpose presentation", () => {
  it("places the Main chat purpose next to its category without changing the catalog", () => {
    const main = { ...purpose, id: "assistant" };
    const chat = { ...purpose, id: "assistant.main" };
    const catalog = { purposes: [main, purpose, chat], providers };
    const ordered = withPurposeAfter(catalog, chat.id, main.id);
    expect(ordered.purposes).toEqual([main, chat, purpose]);
    expect(withPurposeAfter(ordered, chat.id, main.id)).toBe(ordered);
    expect(catalog.purposes).toEqual([main, purpose, chat]);
  });
  it("uses the hub's description when provided", () => {
    expect(purposeDescription({ description: "  Model description  " })).toBe("Model description");
    expect(purposeDescription({})).toBe("");
  });
});

describe("the two meeting uses (#7980)", () => {
  const fields = ["provider", "model", "effort"];
  const category = (id: string, name: string, kind: ModelPurpose["kind"], launch?: ModelPurpose["launch"]): ModelPurpose => ({
    ...purpose, id, name, kind, launch, category_id: id, override: {}, uses: [{ name: "a use" }],
  });
  const main = category("assistant", "主对话", "launcher", "headless");
  const agents = category("agent.new", "Agents", "launcher", "engine");
  const kb = category("kb", "信息处理", "api");
  const triage = category("inbox.triage", "信息筛选", "api");
  const delegate = category("agent.delegate", "提问代答", "api");
  const use = (id: string, parent: ModelPurpose, extra: Partial<ModelPurpose> = {}): ModelPurpose => ({
    ...purpose, id, name: id, kind: parent.kind, launch: parent.launch, parent: parent.id, category_id: parent.id, override: {}, fields, ...extra,
  });
  const lark = use("lark.agent", agents, { launch: "headless" });
  const room = use("synthetic.chat", main, { inherited_from: "主对话", provider_ids: ["strong", "api"] });
  const minutes = use("synthetic.processing", kb, { inherited_from: "信息处理" });
  const extension = use("extension.notes", kb);
  // The hub lists the categories, Lark /agent, then the other uses.
  const hub = { purposes: [main, agents, kb, triage, delegate, lark, room, minutes, extension], providers };
  const ids = (catalog: { purposes: ModelPurpose[] }) => catalog.purposes.map((p) => p.id);
  const all = hub.purposes;

  it("tells a use set apart from its category by the data, not by its id", () => {
    expect(setApartFrom(room, all)).toBe(main);
    expect(setApartFrom(minutes, all)).toBe(kb);
    // the same data under another id is the same kind of row
    expect(setApartFrom({ ...minutes, id: "meeting.later" }, all)).toBe(kb);
    // a category, a read-only use, one with uses, one whose parent is no category, one with no such parent
    expect(setApartFrom(main, all)).toBeUndefined();
    expect(setApartFrom({ ...minutes, fields: [] }, all)).toBeUndefined();
    expect(setApartFrom({ ...minutes, fields: undefined }, all)).toBeUndefined();
    expect(setApartFrom({ ...minutes, uses: [{ name: "x" }] }, all)).toBeUndefined();
    expect(setApartFrom({ ...minutes, category_id: "synthetic.processing" }, all)).toBeUndefined();
    expect(setApartFrom(minutes, [main, { ...kb, category_id: "assistant" }])).toBeUndefined();
    expect(setApartFrom(room, [agents, kb])).toBeUndefined();
    // the uses of Agents run in another group than Agents, an extension's purpose is under Extensions: theirs stay as they were
    expect(setApartFrom(lark, all)).toBeUndefined();
    expect(setApartFrom(extension, all)).toBeUndefined();
  });

  it("detects explicit execution overrides", () => {
    expect(overridden({})).toBe(false);
    expect(overridden({ effort: "low" })).toBe(true);
  });

  it("puts each right after its category", () => {
    const placed = withUsesAfterCategories(hub);
    expect(ids(placed)).toEqual([
      "assistant", "synthetic.chat", "agent.new", "kb", "synthetic.processing", "inbox.triage", "agent.delegate",
      "lark.agent", "extension.notes",
    ]);
    expect(placed.purposes[1]).toBe(room);
    expect(hub.purposes[6]).toBe(room);
    expect(purposeGroups(placed.purposes).map(([group, rows]) => [group, rows.map((p) => p.id)])).toEqual([
      ["Persona 对话 · 后台进程", ["assistant", "synthetic.chat", "lark.agent"]],
      ["Agents · 交互式", ["agent.new"]],
      ["后台处理 · 直接 API", ["kb", "synthetic.processing", "inbox.triage", "agent.delegate"]],
      ["扩展", ["extension.notes"]],
    ]);
    expect(ids(withUsesAfterCategories({ purposes: [main, kb, room, minutes], providers }))).toEqual(["assistant", "synthetic.chat", "kb", "synthetic.processing"]);
    expect(ids(withUsesAfterCategories({ purposes: [main, agents, room], providers })))
      .toEqual(["assistant", "synthetic.chat", "agent.new"]);
    // in place already: the catalog itself
    expect(withUsesAfterCategories(placed)).toBe(placed);
  });

  it("changes nothing against a hub without these child purposes", () => {
    const older = { purposes: [main, agents, kb, triage, delegate, lark, extension], providers };
    expect(withUsesAfterCategories(older)).toBe(older);
  });

  it("goes back to following with explicit nulls and the revision, even for a field the provider in effect doesn't take", () => {
    expect(resetPatch({ ...minutes, revision: 4, fields: ["provider", "model"] })).toEqual({ revision: 4, provider: null, model: null, effort: null });
    // told by the purpose's own data, whatever group it is listed in: an extension's purpose and the uses of Agents too
    expect(resetPatch({ ...extension, revision: 2, fields: ["provider", "model"] })).toEqual({ revision: 2, provider: null, model: null, effort: null });
    expect([room, minutes, lark, extension].every(ownRecord)).toBe(true);
    // a category resets the fields it takes
    expect(ownRecord(kb) || ownRecord({ ...minutes, fields: [] })).toBe(false);
    expect(resetPatch({ ...kb, revision: 9, fields: ["provider", "model"] })).toEqual({ revision: 9, provider: null, model: null });
    // its editor's save sends only what the hub offers
    expect(modelPatch(room, { provider: "strong", model: "", effort: "high" })).toEqual({ revision: 3, provider: "strong", model: null, effort: "high" });
    expect(providersFor(room, providers).map((p) => p.id)).toEqual(["strong", "api"]);
  });

  it("follows the category's binding from the catalog once its own is cleared", () => {
    expect(parentCategory(room, all)).toBe(main);
    expect(parentCategory(minutes, all)).toBe(kb);
    expect(parentCategory(extension, all)).toBe(kb);
    expect(parentCategory(kb, all)).toBeUndefined(); // a category follows nothing
    expect(parentCategory({ ...minutes, fields: [] }, all)).toBeUndefined(); // a read-only use
    expect(parentCategory(minutes, [main])).toBeUndefined(); // not in the catalog
  });

  it("offers effort by the provider the draft runs on, also where the hub left it out for a Chat Completions one", () => {
    const chat: ModelProvider = { id: "chat", name: "Chat", kind: "api", api: "chat" };
    const messages: ModelProvider = { id: "messages", name: "Messages", kind: "api", api: "messages" };
    const responses: ModelProvider = { id: "responses", name: "Responses", kind: "api", api: "responses" };
    const onChat = { ...minutes, fields: ["provider", "model"] }; // the hub's fields while it runs on a Chat Completions connection
    expect(effortOffered(onChat, chat, chat)).toBe(false);
    expect(effortOffered(onChat, messages, chat)).toBe(true);
    expect(effortOffered(onChat, responses, chat)).toBe(true);
    const currentChat: ModelProvider = { ...chat, chat_effort: true };
    expect(effortOffered(minutes, chat, chat)).toBe(true); // #8779 hub: the effective Chat fields already admit effort
    expect(effortOffered(minutes, currentChat, messages)).toBe(true); // a current hub explicitly marks Chat effort
    expect(effortOffered(onChat, currentChat, undefined)).toBe(true); // the previous effective provider may be gone
    expect(effortOffered(minutes, chat, messages)).toBe(false); // the same DTO on an older hub, after Messages → Chat
    expect(effortOffered(minutes, { ...chat, id: "chat-b" }, chat)).toBe(true); // Chat A's explicit field also covers Chat B
    expect(effortOffered(onChat, responses, undefined)).toBe(false);
    expect(effortOffered(onChat, responses, undefined, true)).toBe(true);
    expect(effortOffered(onChat, messages, undefined, true)).toBe(true);
    expect(effortOffered(onChat, chat, undefined, true)).toBe(false); // an unmarked Chat stays hidden
    expect(effortOffered(minutes, messages, messages)).toBe(true);
    // the hub leaves effort out on a connection that takes one: it takes none here (an older hub), whatever is picked
    expect(effortOffered({ ...minutes, fields: ["provider", "model"] }, messages, messages)).toBe(false);
    // no provider to pick, or no fields sent at all: as the hub says
    expect(effortOffered({ ...minutes, fields: ["model"] }, messages, chat)).toBe(false);
    expect(effortOffered({ ...minutes, fields: undefined }, messages, chat)).toBe(false);
    // a launcher purpose: its fields
    expect(effortOffered(room, undefined, undefined)).toBe(true);
    expect(effortOffered({ ...room, fields: ["provider", "model"] }, undefined, chat)).toBe(false);
    // Save sends effort when the editor offers it, and not otherwise
    const draft = { provider: "messages", model: "", effort: "high" };
    expect(modelPatch(onChat, draft)).toEqual({ revision: 3, provider: "messages", model: null });
    expect(modelPatch(onChat, draft, true)).toEqual({ revision: 3, provider: "messages", model: null, effort: "high" });
  });

});

describe("退回 CLI", () => {
  it("says why", () => expect(runtimeFallbackText(" 没有 Node.js 22+ ")).toBe("已退回 CLI：没有 Node.js 22+"));
});
