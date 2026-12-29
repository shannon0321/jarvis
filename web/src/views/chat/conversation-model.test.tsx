// @vitest-environment jsdom
// What an Agent runs on and how hard it thinks, the first two values under its box (#5032): what they say, what waits for the next
// message, the levels the second opens, and the panel the first one opens: the providers and state it hands over, a pick applied model first then effort (a typed
// model ID too, #1644), busy and locked, Codex's effort and Fast, `/model` opening it, and the lists shown at once and read
// again behind them. The panel itself has its own tests (ui/model-panel); here it is a stand-in that keeps the props it was given.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { PanelProvider } from "../../lib/model-panel";
import { requestModelPicker } from "../../lib/model-switch";
import { readModels, sessionSwitches } from "../../lib/session-models";
import { setToken } from "../../lib/api";
import { resetManagerChoice, setRosterDefault } from "../../lib/manager-choice";
import { getSession, getState, upsertSession } from "../../lib/store";
import type { Session } from "../../lib/types";
import { levelIn, modelIn, setupIn, waitingIn } from "../../test-support/bar-values";
import type { ModelPanelProps } from "../../ui/model-panel/ModelPanel";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});
const panel = vi.hoisted(() => ({ props: null as ModelPanelProps | null }));
vi.mock("../../ui/model-panel/ModelPanel", () => ({
  ModelPanel: (p: ModelPanelProps) => {
    panel.props = p;
    return <div data-testid="panel">{p.header}{p.currentSpeed?.(() => {})}{p.currentExtra}</div>;
  },
}));
const toast = vi.hoisted(() => vi.fn());
vi.mock("../../ui/atoms", async (orig) => ({ ...(await orig<typeof import("../../ui/atoms")>()), toast }));

const { AgentModelPill } = await import("./ModelPill");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const flush = () => act(async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); });
const ALL = ["low", "medium", "high", "xhigh", "max"];
const claudeList = () => ({ agent: "claude", models: [
  { id: "default", name: "Default", default: true, resolved: "claude-opus-5-5", efforts: ALL },
  { id: "opus", name: "Opus 5.5", resolved: "claude-opus-5-5", efforts: ALL },
  { id: "haiku", name: "Haiku 5.5", resolved: "claude-haiku-5-5", efforts: ["low", "high"] },
  { id: "vendor/model-x", name: "vendor/model-x", custom: true },
] });
let host: HTMLDivElement;
let root: Root;
let calls: { method: string; url: string; body?: unknown }[];
let listAnswer: (url: string) => Response;
let modesAnswer: (body: unknown) => Response;
let forgetAnswer: () => Response;
let quotaAnswer: () => Response;
// lists answer once this settles (a test that wants to see what shows while one is read holds it)
let hold: Promise<unknown>;
let machine = 0;
let namedLauncher = false;

const agent = (x: Partial<Session> = {}): Session =>
  ({ machine_id: `mac-${machine}`, session_id: "s1", title: "整理发布说明", cwd: "/code", status: "idle", state: "idle", agent: "claude", launcher: "gateway", model: "claude-opus-5-5", effort: "high", pane_id: "p1", ...x }) as Session;

beforeEach(() => {
  resetManagerChoice();
  machine++;
  namedLauncher = false;
  panel.props = null;
  toast.mockClear();
  Object.assign(getState(), { features: [], sessions: {}, launches: {} });
  calls = [];
  listAnswer = (url) => (url.includes("/cx/") ? json({ agent: "codex", models: [{ id: "gpt-5.5", name: "gpt-5.5", efforts: ["low", "high"] }] }) : json(claudeList()));
  modesAnswer = () => json({ ok: true });
  forgetAnswer = () => json({ ok: true });
  quotaAnswer = () => json({ unsupported: true });
  hold = Promise.resolve();
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ method: init?.method ?? "GET", url, body });
    if (url.includes("/models/custom")) return forgetAnswer();
    if (url.includes("/quota")) return quotaAnswer();
    if (url.includes("/models")) return hold.then(() => listAnswer(url));
    if (/\/launchers(\?|$)/.test(url)) return json({ launchers: [
      { name: "claude" }, { name: "gateway" }, { name: "cx", agent: "codex" },
      ...(namedLauncher ? [{ name: "team-relay", display_name: "Team Relay" }] : []),
    ] });
    if (url.endsWith("/modes")) return modesAnswer(body);
    return json({});
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  resetManagerChoice();
  setToken("");
});

async function show(s: Session) {
  upsertSession(s);
  act(() => root.render(<AgentModelPill session={s} />));
  await flush();
}
const now = () => setupIn(host);
/** Which of the two wait for the next message. */
const waits = () => waitingIn(host);
async function open(value = modelIn) {
  await act(async () => value(host).click());
  await act(async () => vi.dynamicImportSettled());
  await flush();
}
const modes = () => calls.filter((c) => c.url.endsWith("/modes")).map((c) => c.body);
const provider = (id: string) => panel.props!.providers.find((p: PanelProvider) => p.id === id)!;

describe("what an Agent runs on", () => {
  it("shows the catalog's versioned name while keeping the native alias as the picker ID", async () => {
    listAnswer = () => json({ agent: "claude", models: [
      { id: "default", name: "Default", default: true, resolved: "claude-opus-5-5", efforts: ALL },
      { id: "opus", name: "Opus 5.5", resolved: "claude-opus-5-5", efforts: ALL },
      { id: "fable", name: "Fable 5.2", resolved: "claude-fable-5-2", efforts: ALL },
    ] });
    await show(agent({ launcher: "claude", model: "opus" }));
    expect(now()).toContain("Opus 5.5");
    await open();
    expect(provider("claude").models).toEqual(expect.arrayContaining([
      expect.objectContaining({ id: "opus", name: "Opus 5.5", resolved: "claude-opus-5-5" }),
      expect.objectContaining({ id: "fable", name: "Fable 5.2", resolved: "claude-fable-5-2" }),
    ]));
  });

  it("says the launcher, the model and its effort", async () => {
    await show(agent());
    expect([now(), waits()]).toEqual(["gateway · Opus 5.5 · 高", []]);
    expect(modelIn(host).title).toBe("Claude Code · Opus 5.5 · gateway · 高");
    await open();
    expect(provider("gateway").name).toBe("gateway");
    expect(modes()).toEqual([]);
  });

  it("names a waiting switch by its launcher's display name, as the panel does", async () => {
    namedLauncher = true;
    await show(agent({ launcher: "gateway", pending_switch: { launcher: "team-relay", model: "haiku" } }));
    expect([now(), waits()]).toEqual(["Team Relay · Haiku 5.5 · 高", ["model"]]);
    // what runs until then is said on hover
    expect(modelIn(host).title).toBe(t("chat-modelpill.current_and_next", { current: "Claude Code · Opus 5.5 · gateway · 高", next: "Claude Code · Haiku 5.5 · Team Relay · 高" }));
    await open();
    expect(provider("team-relay").name).toBe("Team Relay");
    await show(agent({ pending_switch: { launcher: "cx", agent: "codex", model: "gpt-5.5" } }));
    expect(now()).toMatch(/^cx · /);
    expect(modes()).toEqual([]);
  });

  it("reloads when the default manager becomes known or the credential owner changes", async () => {
    await show(agent());
    expect(calls.filter((c) => c.url.includes("/models"))).toHaveLength(1);
    listAnswer = () => json({ agent: "claude", models: [{ id: "opus", resolved: "claude-opus-5-5", name: "Default manager model" }] });
    await act(async () => setRosterDefault("known-default"));
    await flush();
    expect(calls.filter((c) => c.url.includes("/models"))).toHaveLength(2);
    expect(now()).toContain("Default manager model");
    listAnswer = () => json({ agent: "claude", models: [{ id: "opus", resolved: "claude-opus-5-5", name: "Replacement owner model" }] });
    await act(async () => setToken("replacement-review-owner"));
    await flush();
    expect(calls.filter((c) => c.url.includes("/models"))).toHaveLength(3);
    expect(now()).toContain("Replacement owner model");
  });

  it("reads its own list once for the model's name, and opens the panel with the computer's launchers", async () => {
    await show(agent());
    expect(now()).toContain("Opus 5.5");
    expect(calls.filter((c) => c.url.includes("/models")).map((c) => c.url.split("/launchers/")[1])).toEqual(["gateway/models"]);
    await open();
    expect(host.querySelector('[data-testid="panel"]')).not.toBeNull();
    expect(panel.props!.scope).toBe("agent");
    expect(panel.props!.anchor).toBe(modelIn(host));
    expect(panel.props!.providers.map((p) => p.id)).toEqual(["claude", "gateway", "cx"]);
    expect(panel.props!.state).toMatchObject({ current: { provider: "gateway", model: "opus", effort: "high" }, recommended: ["gateway"] });
    expect(provider("cx").unavailable).toBe(t("chat-modelpanel.other_engine", { from: "Claude Code", to: "Codex" }));
    act(() => panel.props!.onClose());
    expect(host.querySelector('[data-testid="panel"]')).toBeNull();
  });

  it("opens an existing AGY companion session with the companion catalog alongside a local CLI", async () => {
    const session = agent({
      agent: "agy", launcher: "agy", model: "companion-model", pane_id: undefined,
      source_kind: "runtime", source_instance_id: "agy", capabilities: { read: true, send: true, model: true },
    });
    listAnswer = (url) => {
      const request = new URL(url, "http://localhost");
      if (!request.pathname.endsWith("/launchers/agy/models")) return json(claudeList());
      const models = request.searchParams.get("host") === "agy"
        ? [{ id: "companion-model", name: "Companion Model" }, { id: "companion-other", name: "Another Companion Model" }]
        : [{ id: "local-model", name: "Local Pane Model" }];
      return json({ agent: "agy", models });
    };
    await readModels(session.machine_id, "agy"); // New Agent has already read the default herdr catalog.
    calls.length = 0;

    await show(session);
    expect(now()).toContain("Companion Model");
    await open();
    expect(provider("agy").models?.map((m) => m.id)).toEqual(["companion-model", "companion-other"]);
    await act(async () => panel.props!.onReload!("agy"));
    await flush();
    expect(calls.filter((c) => c.url.includes("/launchers/agy/models")).map((c) => c.url.split("?")[1]))
      .toEqual(["host=agy", "host=agy", "refresh=1&host=agy"]);
  });

  it("reads each provider's cached quota for this computer, without forcing a refresh", async () => {
    quotaAnswer = () => json({ machine: `mac-${machine}`, checked_at: "2026-11-12T00:00:00Z", quota: { gateway: "example", pools: [{ name: "a", windows: [{ label: "每周", used_ratio: 0.77 }] }] } });
    await show(agent());
    await open();
    for (const name of ["claude", "gateway", "cx"]) {
      expect(calls.some((c) => c.url.includes(`/launchers/${name}/quota?machine=mac-${machine}`) && !c.url.includes("refresh="))).toBe(true);
      expect(panel.props!.quotas?.[name]?.quota?.pools?.[0]?.windows?.[0]).toMatchObject({ label: "每周", used_ratio: 0.77 });
    }
  });

  it("applies a pick the model first, then the effort, and stops at a failure", async () => {
    await show(agent());
    await open();
    expect(await act(() => panel.props!.onPick({ provider: "gateway", model: "haiku", effort: "low" }))).toBe(true);
    expect(modes()).toEqual([{ model: "haiku" }, { effort: "low", queue_effort: true }]);
    calls.length = 0;
    modesAnswer = () => json({ error: "dialog_open" }, 409);
    expect(await act(() => panel.props!.onPick({ provider: "gateway", model: "haiku", effort: "max" }))).toBe(false);
    expect(modes()).toEqual([{ model: "haiku" }]);
    expect(toast).toHaveBeenCalledWith(expect.stringContaining("dialog_open"), "error");
    // another launcher can't be applied here: nothing is sent
    calls.length = 0;
    expect(await act(() => panel.props!.onPick({ provider: "claude", model: "haiku" }))).toBe(false);
    expect(modes()).toEqual([]);
  });

  it("sends a model ID typed by hand as it is (#1644), and Forget puts a typed ID back with why when the hub says no", async () => {
    await show(agent());
    await open();
    expect(provider("gateway").typable).toBe(true);
    expect(await act(() => panel.props!.onPick({ provider: "gateway", model: "~vendor/model-latest" }))).toBe(true);
    expect(modes()).toEqual([{ model: "~vendor/model-latest" }]);
    forgetAnswer = () => json({ error: "只读设备不能改" }, 403);
    act(() => panel.props!.onForget!("gateway", "vendor/model-x"));
    expect(provider("gateway").models!.some((m) => m.id === "vendor/model-x")).toBe(false);
    await flush();
    expect(provider("gateway").models!.some((m) => m.id === "vendor/model-x")).toBe(true);
    expect(toast).toHaveBeenCalledWith(expect.stringMatching(/没能忘记「vendor\/model-x」：.*只读设备不能改/), "error");
  });

  it("is busy while the agent works, and says why a launcher that fixes its model can't take a pick", async () => {
    listAnswer = () => json({ ...claudeList(), locked: "--model" });
    await show(agent({ status: "working", state: "working" }));
    await open();
    expect(panel.props!.state.busy).toBe(t("composer.busy"));
    expect(provider("gateway").locked).toBe(t("composer.locked"));
    expect(provider("gateway").typable).toBeUndefined();
  });

  it("shows the list from before at once and reads it again behind it", async () => {
    await show(agent());
    await open();
    act(() => root.render(<></>));
    let release = () => {};
    hold = new Promise<void>((r) => (release = r));
    listAnswer = (url) => json(url.includes("/gateway/") ? { agent: "claude", models: [{ id: "opus", name: "Opus 5.5", resolved: "claude-opus-5-5" }, { id: "vendor/model-new", name: "vendor/model-new", custom: true }] } : claudeList());
    act(() => root.render(<AgentModelPill session={agent()} />));
    await act(async () => modelIn(host).click());
    await act(async () => vi.dynamicImportSettled());
    // at once: the last list
    expect(provider("gateway").models!.map((m) => m.id)).toContain("vendor/model-x");
    release();
    await flush();
    expect(calls.filter((c) => c.url.includes(`/machines/mac-${machine}/launchers/gateway/models`)).length).toBe(3); // the value's, then each opening
    expect(provider("gateway").models!.map((m) => m.id)).toEqual(["opus", "vendor/model-new"]);
  });

  it("`/model` Enter in the composer opens it where the agent switches models", async () => {
    await show(agent());
    let opened = false;
    act(() => void (opened = requestModelPicker(`mac-${machine}/s1`)));
    expect(opened).toBe(true);
    await act(async () => vi.dynamicImportSettled());
    await flush();
    expect(host.querySelector('[data-testid="panel"]')).not.toBeNull();
  });

  it("a Codex thread: its own rows say why, its effort and Fast apply through the flyout, the speed only after the push", async () => {
    const codex = agent({ agent: "codex", source_kind: "codex_app_server", launcher: "cx", capabilities: { send: true }, model: "gpt-5.5", effort: "medium", efforts: ["low", "medium", "high"], service_tier: "default", service_tiers: [{ id: "default", name: "Standard" }, { id: "priority", name: "Fast" }] });
    await show(codex);
    expect(requestModelPicker(`mac-${machine}/s1`)).toBe(false); // no model switch: `/model` goes as text
    await open();
    expect(provider("cx").unavailable).toBe(t("chat-modelpanel.model_fixed", { agent: "Codex" }));
    expect(panel.props!.state.recommended).toEqual([]);
    expect(provider("cx").models![0]).toMatchObject({ id: "gpt-5.5", efforts: ["low", "medium", "high"], fast: true });
    expect(host.querySelector('[data-panel-speed="fast"]')).not.toBeNull();
    await act(async () => host.querySelector<HTMLButtonElement>('[data-panel-speed="fast"]')!.click());
    expect(modes()).toEqual([{ service_tier: "priority" }]);
    expect(getSession(codex.machine_id, "s1")?.service_tier).toBe("default");
    await act(async () => host.querySelector<HTMLButtonElement>('[data-panel-speed="standard"]')!.click());
    expect(modes()).toEqual([{ service_tier: "priority" }, { service_tier: "default" }]);
    expect(await act(() => panel.props!.onApplyCurrent!({ effort: "low" }))).toBe(true);
    expect(modes()).toEqual([{ service_tier: "priority" }, { service_tier: "default" }, { effort: "low" }]);
    // Standard back from Fast, once the session's push says it runs Fast (the speed is sent only when it changes)
    const fast = { ...getSession(codex.machine_id, "s1")!, service_tier: "priority" };
    upsertSession(fast);
    act(() => root.render(<AgentModelPill session={fast} />));
    await flush();
    calls.length = 0;
    await act(async () => host.querySelector<HTMLButtonElement>('[data-panel-speed="standard"]')!.click());
    expect(modes()).toEqual([{ service_tier: "default" }]);
  });

  it("a Codex terminal Agent that switches neither model nor effort still opens the panel, which says why (#5497, #6962)", async () => {
    const codex = agent({ agent: "codex", launcher: "cx", model: "gpt-5.5", effort: undefined });
    expect(sessionSwitches(codex)).toEqual({ model: false, effort: false });
    await show(codex);
    // its maker's mark stands before the number
    expect(now()).toBe("cx · 5.5");
    expect(host.querySelector('[data-agent-mark="codex"]')).not.toBeNull();
    await open();
    expect(host.querySelector('[data-testid="panel"]')).not.toBeNull();
    expect(provider("cx").unavailable).toBeTruthy();
  });

  it("switches to another launcher with the next message on a hub that does it: pending at once, said, put back on a refusal (#5035)", async () => {
    Object.assign(getState(), { features: ["launcher_switch"] });
    const s = agent();
    await show(s);
    await open();
    expect(provider("claude").unavailable).toBeUndefined();
    expect(await act(() => panel.props!.onPick({ provider: "claude", model: "haiku", effort: "low" }))).toBe(true);
    expect(modes()).toEqual([{ launcher: "claude", from: "gateway", model: "haiku", effort: "low" }]);
    expect(getSession(s.machine_id, "s1")?.pending_switch).toMatchObject({ launcher: "claude", model: "haiku", effort: "low" });
    expect(toast).toHaveBeenCalledWith(t("chat-modelpanel.switch_scheduled", { target: "claude · Haiku 5.5" }), "ok");
    // the values show it waiting
    act(() => root.render(<AgentModelPill session={getSession(s.machine_id, "s1")!} />));
    await flush();
    expect([now(), waits()]).toEqual(["Haiku 5.5 · 低", ["model", "level"]]);
    // a refusal puts it back as it was, with the hub's words
    calls.length = 0;
    modesAnswer = () => json({ error: "这个启动器用的是另一个配置目录", code: "switch_config_dir" }, 409);
    expect(await act(() => panel.props!.onPick({ provider: "claude", model: "opus" }))).toBe(false);
    expect(getSession(s.machine_id, "s1")?.pending_switch).toMatchObject({ launcher: "claude", model: "haiku" });
    expect(toast).toHaveBeenLastCalledWith(expect.stringContaining("这个启动器用的是另一个配置目录"), "error");
  });

  it("a pending switch shows from the session, its note in the panel, and the session's own launcher drops it", async () => {
    Object.assign(getState(), { features: ["launcher_switch"] });
    const s = agent({ pending_switch: { launcher: "claude", model: "haiku", at: "2026-11-12T10:00:00Z" } });
    await show(s);
    expect(calls.some((c) => c.url.includes("/launchers/claude/models"))).toBe(true); // the target's list names its model
    expect(now()).toContain("Haiku 5.5");
    await open();
    expect(panel.props!.state.note).toBe(t("chat-modelpanel.pending_note", { provider: "claude" }));
    expect(panel.props!.state.pending).toMatchObject({ provider: "claude", model: "haiku" });
    expect(await act(() => panel.props!.onPick({ provider: "gateway", model: "opus", effort: "high" }))).toBe(true);
    expect(modes()).toEqual([{ launcher: "gateway", from: "gateway" }]);
    expect(getSession(s.machine_id, "s1")?.pending_switch).toBeUndefined();
  });

  it("keeps a launch-only advertised model display-only so picks and pending-switch cleanup still target the real session", async () => {
    Object.assign(getState(), { features: ["launcher_switch"] });
    const s = agent({ model: undefined, effort: "high", pending_switch: { launcher: "claude", model: "haiku", at: "2026-11-12T10:00:00Z" } });
    Object.assign(getState(), {
      launches: {
        "local-1": {
          id: "local-1",
          machineId: s.machine_id,
          cwd: s.cwd,
          launcher: "",
          displayLauncher: "gateway",
          displayEngine: "claude",
          displayModel: "opus",
          text: "",
          attachments: [],
          phase: "ready",
          session: s,
          uploaded: {},
          startOpId: "op-1",
          startPromptOpId: "op-2",
          messageId: "msg-1",
        },
      },
    });
    await show(s);
    await open();

    // Presentation reflects the advertised launch model while session.model is still unset.
    expect(panel.props!.state.current).toMatchObject({ provider: "gateway", model: "opus", effort: "high" });

    // Updating effort on the real session does not persist the display-only model into the store.
    expect(await act(() => panel.props!.onApplyCurrent!({ effort: "low" }))).toBe(true);
    expect(modes()).toEqual([{ effort: "low", queue_effort: true }]);
    expect(getSession(s.machine_id, "s1")?.model).toBeUndefined();

    // Selecting the advertised model before the session reports a real model still clears pending_switch and sends the model request.
    calls.length = 0;
    const updated = getSession(s.machine_id, "s1")!;
    act(() => root.render(<AgentModelPill session={updated} />));
    await flush();
    expect(await act(() => panel.props!.onPick({ provider: "gateway", model: "opus", effort: "low" }))).toBe(true);
    expect(modes()).toEqual([{ launcher: "gateway", from: "gateway" }, { model: "opus" }]);
    expect(getSession(s.machine_id, "s1")?.pending_switch).toBeUndefined();
    expect(getSession(s.machine_id, "s1")?.model).toBe("opus");
  });

  it("sends the model request when picking the launch-advertised model without a pending switch, and rolls back to undefined on failure", async () => {
    const s = agent({ model: undefined, effort: "high" });
    Object.assign(getState(), {
      launches: {
        "local-2": {
          id: "local-2",
          machineId: s.machine_id,
          cwd: s.cwd,
          launcher: "",
          displayLauncher: "gateway",
          displayEngine: "claude",
          displayModel: "opus",
          text: "",
          attachments: [],
          phase: "ready",
          session: s,
          uploaded: {},
          startOpId: "op-1",
          startPromptOpId: "op-2",
          messageId: "msg-1",
        },
      },
    });
    await show(s);
    expect(now()).toContain("Opus 5.5");
    await open();
    expect(panel.props!.state.current).toMatchObject({ provider: "gateway", model: "opus", effort: "high" });

    modesAnswer = () => json({ error: "busy" }, 409);
    expect(await act(() => panel.props!.onPick({ provider: "gateway", model: "opus", effort: "high" }))).toBe(false);
    expect(modes()).toEqual([{ model: "opus" }]);
    expect(getSession(s.machine_id, "s1")?.model).toBeUndefined();
  });

  it("queues effort while a Claude terminal session is working, shows that it waits, and supports cancel or retry", async () => {
    const busy = agent({ status: "working", state: "working", effort: "max" });
    modesAnswer = (body) => {
      const p = body as { effort?: string };
      return p.effort === "max" ? json({}) : json({ pending_effort: p.effort });
    };
    await show(busy);
    await open();
    expect(await act(() => panel.props!.onApplyCurrent!({ effort: "high" }))).toBe(true);
    expect(modes()).toEqual([{ effort: "high", queue_effort: true }]);
    expect(getSession(busy.machine_id, "s1")).toMatchObject({ effort: "max", pending_effort: "high" });
    expect(toast).toHaveBeenCalledWith(t("chat-modelpanel.effort_queued", { effort: "高" }), "ok");
    act(() => root.render(<AgentModelPill session={getSession(busy.machine_id, "s1")!} />));
    await flush();
    expect([now(), waits()]).toEqual(["gateway · Opus 5.5 · 高", ["level"]]);

    // Picking the confirmed effort clears the queued effort.
    calls.length = 0;
    expect(await act(() => panel.props!.onApplyCurrent!({ effort: "max" }))).toBe(true);
    expect(modes()).toEqual([{ effort: "max", queue_effort: true }]);
    expect(getSession(busy.machine_id, "s1")).toMatchObject({ effort: "max", pending_effort: undefined });

    // A failed queued effort can be retried with the same level.
    calls.length = 0;
    const failed = agent({ status: "idle", state: "idle", effort: "max", pending_effort: "high", effort_change_failed: true });
    await show(failed);
    expect(await act(() => panel.props!.onApplyCurrent!({ effort: "high" }))).toBe(true);
    expect(modes()).toEqual([{ effort: "high", queue_effort: true }]);
  });

  it("is only there to be read where nothing can be changed, and asks the hub nothing for it", async () => {
    const stopped = agent({ status: "offline", state: "offline" });
    for (const [s, away] of [[stopped, false], [agent({ archived: true }), false], [agent(), true]] as const) {
      act(() => root.render(<AgentModelPill key={String(away) + s.archived} session={s} away={away} />));
      await flush();
      expect(now()).toBe("gateway · Opus 5.5 · 高");
      expect(host.querySelector("button")).toBeNull();
      expect(requestModelPicker(`mac-${machine}/s1`)).toBe(false);
    }
    expect(calls).toEqual([]);
    // of one that never said what it ran there is nothing to read
    await show(agent({ status: "offline", state: "offline", model: undefined }));
    expect(now()).toBeUndefined();
  });

  it("says that the list is read, or could not be, while no model is known", async () => {
    let release = () => {};
    hold = new Promise<void>((r) => (release = r));
    await show(agent({ model: undefined, effort: undefined, efforts: ["low"], capabilities: { model: true } } as Partial<Session>));
    expect(now()).toContain(t("chat-modelpill.loading"));
    listAnswer = () => json({ error: "gone" }, 500);
    release();
    await flush();
    expect(now()).toContain(t("chat-modelpill.failed"));
  });
});

describe("how hard it thinks", () => {
  const levels = () => [...document.querySelectorAll<HTMLButtonElement>('[role="menu"] [role="menuitemradio"]')];
  const words = () => levels().map((row) => `${row.getAttribute("aria-checked") === "true" ? "✓" : ""}${row.textContent}`);
  const choose = (level: string) => act(async () => levels().find((row) => row.textContent?.startsWith(level))!.click());
  const note = () => document.querySelector("[data-menu-note]")?.textContent;
  const again = async () => {
    act(() => root.render(<AgentModelPill session={getSession(`mac-${machine}`, "s1")!} />));
    await flush();
  };

  it("opens the levels its model takes, and the next press sends one; no other launcher is read for it", async () => {
    await show(agent());
    calls.length = 0;
    await open(levelIn);
    expect(levelIn(host).getAttribute("aria-expanded")).toBe("true");
    expect(words()).toEqual(["低", "中", "✓高", "极高", "最高"]);
    expect(calls.map((c) => c.url.replace(/^.*\/api\/v1/, ""))).toEqual([`/machines/mac-${machine}/launchers/gateway/models`]);
    await choose("最高");
    await flush();
    expect(modes()).toEqual([{ effort: "max", queue_effort: true }]);
    expect(document.querySelector('[role="menu"]')).toBeNull();
    await again();
    expect([now(), waits()]).toEqual(["gateway · Opus 5.5 · 最高", []]);
    // pressed again, it closes without a choice
    await open(levelIn);
    await act(async () => levelIn(host).click());
    expect(document.querySelector('[role="menu"]')).toBeNull();
    expect(modes()).toHaveLength(1);
  });

  it("at work a level waits for the next turn, which the list says", async () => {
    modesAnswer = (body) => json({ pending_effort: (body as { effort: string }).effort });
    await show(agent({ status: "working", state: "working" }));
    await open(levelIn);
    expect(note()).toBe(t("chat-modelpanel.effort_next_turn"));
    await choose("低");
    await flush();
    await again();
    expect([now(), waits()]).toEqual(["gateway · Opus 5.5 · 低", ["level"]]);
  });

  it("is chosen for the setup that waits, where one does, and picks that one anew", async () => {
    Object.assign(getState(), { features: ["launcher_switch", "engine_switch"] });
    await show(agent({ pending_switch: { launcher: "cx", agent: "codex", model: "gpt-5.5", effort: "low" } }));
    await open(levelIn);
    expect(words()).toEqual(["✓低", "高"]);
    await choose("高");
    await flush();
    expect(modes()).toEqual([{ launcher: "cx", from: "gateway", model: "gpt-5.5", effort: "high" }]);
  });

  it("keeps in sight a level that is set though its model does not list it", async () => {
    await show(agent({ model: "claude-haiku-5-5", effort: "max" }));
    await open(levelIn);
    expect(words()).toEqual(["低", "高", "✓最高"]);
  });

  it("is only there to be read where its model has nothing to choose from, and not there where there is no level", async () => {
    listAnswer = () => json({ agent: "claude", models: [{ id: "opus", name: "Opus 5.5", resolved: "claude-opus-5-5", efforts: [] }] });
    await show(agent());
    expect(now()).toBe("gateway · Opus 5.5 · 高");
    expect(levelIn(host).tagName).toBe("SPAN");
    await show(agent({ effort: undefined }));
    expect(levelIn(host)).toBeNull();
    expect(modelIn(host).tagName).toBe("BUTTON");
  });

  it("is asked for by its name while no level is known", async () => {
    await show(agent({ effort: undefined }));
    expect(levelIn(host).textContent).toBe(t("chat-modelpill.effort"));
    await open(levelIn);
    expect(words()).toEqual(["低", "中", "高", "极高", "最高"]);
  });
});
