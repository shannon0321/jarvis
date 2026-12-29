import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("./store", () => {
  const state = { launches: {} as Record<string, import("./new-agent").AgentLaunch> };
  return { getState: () => state, putLaunch: (launch: import("./new-agent").AgentLaunch) => { state.launches[launch.id] = launch; }, upsertSession: vi.fn(), isOpen: () => true, onHubEvent: () => () => {} };
});
vi.mock("./router", () => ({ href: (r: { mid: string; sid: string }) => `/s/${r.mid}/${r.sid}`, navigate: vi.fn() }));
import { deliverLaunch, launchAgent } from "./new-agent";
import { getState, upsertSession } from "./store";

const session = { session_id: "native-session", title: "Sample", cwd: "C:\\Projects\\Sample", status: "idle", agent: "codex", agent_surface: "desktop", space_kind: "codex_app" };
const input = { machineId: "desktop", cwd: session.cwd, launcher: "codex-app", text: "Check this project", attachments: [] };
const response = (body: unknown, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(body) });

// Module loading is asynchronous even when fake time has not advanced.
async function advanceDelivery(ms: number) {
  await vi.advanceTimersByTimeAsync(0);
  await vi.dynamicImportSettled();
  await vi.advanceTimersByTimeAsync(ms);
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("localStorage", { getItem: () => "test" });
  vi.stubGlobal("location", { pathname: "/other" });
  getState().launches = {};
  vi.clearAllMocks();
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

describe("Codex App creation and recovery", () => {
  it("lets the manager select synchronous import", async () => {
    const fetcher = vi.fn().mockResolvedValueOnce(response({ session: { ...session, machine_id: "desktop" } }));
    vi.stubGlobal("fetch", fetcher);
    launchAgent({ ...input, text: "" });
    await advanceDelivery(0);
    expect(JSON.parse(fetcher.mock.calls[0][1].body)).toMatchObject({ launcher: "codex-app", async: true });
  });

  it("retains supported start choices and handoff state", async () => {
    const fetcher = vi.fn().mockResolvedValueOnce(response({ session: { ...session, machine_id: "desktop" } })).mockResolvedValueOnce(response({}));
    vi.stubGlobal("fetch", fetcher);
    const id = launchAgent({ ...input, model: "selected-model", effort: "high", permissionMode: "plan", nameHint: "Review project" });
    await advanceDelivery(0);
    expect(JSON.parse(fetcher.mock.calls[0][1].body)).toMatchObject({ launcher: "codex-app", async: true, model: "selected-model", effort: "high", permission_mode: "plan", name_hint: "Review project" });
    expect(getState().launches[id]).toMatchObject({ phase: "ready" });
    expect(getState().launches[id].handoffAt).toEqual(expect.any(Number));
    expect(fetcher.mock.calls[1][0]).toBe("/api/v1/sessions/desktop/native-session/messages");
  });

  it("forwards create_dir only when explicitly requested on launch", async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(response({ session: { ...session, machine_id: "desktop" } }))
      .mockResolvedValueOnce(response({ session: { ...session, machine_id: "desktop" } }));
    vi.stubGlobal("fetch", fetcher);
    launchAgent({ machineId: "desktop", cwd: "/Users/me/code/new-app", createDir: true, launcher: "claude", text: "", attachments: [] });
    await advanceDelivery(0);
    expect(JSON.parse(fetcher.mock.calls[0][1].body)).toMatchObject({ cwd: "/Users/me/code/new-app", create_dir: true });

    launchAgent({ machineId: "desktop", cwd: "/Users/me/code/existing", launcher: "claude", text: "", attachments: [] });
    await advanceDelivery(0);
    expect(JSON.parse(fetcher.mock.calls[1][1].body)).not.toHaveProperty("create_dir");
  });

  it("preserves an explicit native project on Codex's prompt creation", async () => {
    const fetcher = vi.fn().mockResolvedValueOnce(response({ session: { ...session, machine_id: "desktop" } }));
    vi.stubGlobal("fetch", fetcher);
    launchAgent({ ...input, inlinePrompt: true, desktopProjectId: "codex-project:home:second" });
    await advanceDelivery(0);
    expect(JSON.parse(fetcher.mock.calls[0][1].body)).toMatchObject({ desktop_project_id: "codex-project:home:second", prompt: input.text });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it.each(["none", "unknown"])("retains a created session when first-message delivery is %s and never creates again", async (delivery) => {
    const fetcher = vi.fn().mockResolvedValueOnce(response({ code: "desktop_start_incomplete", error: "Desktop import did not complete", delivered: "unknown", created: true, session_id: session.session_id, session, first_message_delivered: delivery }, 409))
      .mockResolvedValueOnce(response({}));
    vi.stubGlobal("fetch", fetcher);
    const id = launchAgent({ ...input, model: "selected-model", effort: "high", permissionMode: "plan" });
    await advanceDelivery(0);
    vi.stubGlobal("confirm", vi.fn(() => true));
    const recovered = { ...session, machine_id: "desktop" };
    expect(getState().launches[id]).toMatchObject({ phase: "failed", session: recovered, uncertain: delivery === "unknown" });
    expect(upsertSession).toHaveBeenCalledWith(recovered);
    expect(fetcher).toHaveBeenCalledTimes(1);
    await deliverLaunch(id);
    expect(fetcher.mock.calls.filter((c) => c[0] === "/api/v1/sessions")).toHaveLength(1);
    expect(fetcher.mock.calls[1][0]).toBe("/api/v1/sessions/desktop/native-session/messages");
    expect(getState().launches[id].phase).toBe("ready");
  });
});
