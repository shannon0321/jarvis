// @vitest-environment jsdom
// Session info leaves out counts nobody gives (#8261): a runtime's session with no transcript on its computer says so
// (`usage_unknown`, its zeros only standing in for older apps), and shows no "0 tokens" or "0" turns. A session that
// lists its own permission modes runs in one of them: no mode reported is "Launcher default". The chat's header draws
// it from SessionDialogs, which loads it on its first open (its own chunk, off the first screen).
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import { setToken } from "../../lib/api";
import { LAUNCHER_DEFAULT, modeTitle } from "../../lib/session-actions";
import { set } from "../../lib/store-state";
import type { AssistantInfo, Session } from "../../lib/types";
import { SessionInfoDialog as LazySessionInfo } from "./SessionDialogs";
import { SessionInfoDialog } from "./SessionInfoDialog";

const openExportDialog = vi.hoisted(() => vi.fn());
vi.mock("./ExportDialog", () => ({ openExportDialog }));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let info: Record<string, unknown>;
let host: HTMLDivElement;
let root: Root;
const grok = { machine_id: "m", session_id: "runtime-g1", title: "Fix the build", agent: "grok", agent_label: "Grok", source_kind: "runtime", status: "idle",
  capabilities: { read: true, send: true, modes: false, permission_modes: ["default", "bypassPermissions"] } } as unknown as Session;
const claude = { machine_id: "m", session_id: "c1", title: "Fix the build", agent: "claude", status: "idle" } as unknown as Session;

const rowsOf = () => Object.fromEntries([...document.querySelectorAll<HTMLElement>("[role=dialog] section div > div")].map((r) => {
  const [k, v] = r.querySelectorAll("span");
  return [k?.textContent ?? "", v?.textContent ?? ""];
}));

const onClose = vi.fn();
async function show(session: Session) {
  await act(async () => root.render(<SessionInfoDialog session={session} title={session.title} machineName="Mac" open onClose={onClose} />));
  await act(async () => {});
}

beforeEach(async () => {
  await initI18n("en");
  setToken("synthetic-owner-a");
  vi.stubGlobal("matchMedia", (q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} }));
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(info), { status: 200, headers: { "Content-Type": "application/json" } })));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

describe("Session info", () => {
  it("shows the same location once with the transcript from session details", async () => {
    info = { cwd: "/home/me/app/web", git_branch: "fix/notes", transcript_path: "/tmp/history" };
    await show(claude);
    const rows = document.querySelectorAll("[role=dialog] [data-session-location] dd");
    expect([...rows].map((row) => row.textContent)).toEqual(["Mac", info.cwd, info.git_branch, info.transcript_path]);
  });

  it("leaves out counts nobody gives, and names a listed session's own approval", async () => {
    info = { session_id: "runtime-g1", model: "grok-5", context_tokens: 0, output_tokens: 0, compactions: 0, turns: 0, usage_unknown: true, last_activity: new Date().toISOString() };
    await show(grok);
    const rows = rowsOf();
    expect(rows.Model).toBe("grok-5");
    expect(rows["Permission mode"]).toBe(LAUNCHER_DEFAULT.title);
    expect(Object.keys(rows)).not.toContain("Context");
    expect(Object.keys(rows)).not.toContain("Turns");
    expect(Object.keys(rows)).not.toContain("Output");
    expect(document.querySelector("[role=dialog]")!.textContent).not.toContain("0 tokens");
  });

  it.each([
    ["zh-Hans", "上下文", "55% · 440K / 800K，满了会自动切换会话", "已用满，这一轮结束就自动切换会话", "40% · 340K / 850K", "已用满，马上自动压缩"],
    ["en", "Context", "55% · 440K / 800K, then a fresh session", "Full. A fresh session starts when this turn ends", "40% · 340K / 850K", "Full. It compacts next"],
  ] as const)("measures a context against where it is full, never against the model's window (%s)", async (lang, name, half, full, agent, agentFull) => {
    await initI18n(lang);
    // the point the Manager names (800,000 for Main) is below what the model could take
    const row = async (session: Session, context_tokens: number, limit_tokens?: number, compact_threshold_tokens?: number) => {
      info = { session_id: session.session_id, context_tokens };
      await show({ ...session, facets: { context_telemetry: { context_window: 1_048_576, limit_tokens, compact_threshold_tokens } } } as Session);
      const said = rowsOf()[name];
      await act(async () => root.render(null));
      return said;
    };
    const main = { ...claude, session_id: "main-chat", agent: "agy", assistant: true } as Session;
    set({ assistant: { main: "main-chat", machine_id: "m", conversations: [] } as unknown as AssistantInfo });
    try {
      expect(await row(main, 440_000, 800_000)).toBe(half);
      expect(await row(main, 845_026, 800_000)).toBe(full);
      expect(await row(claude, 340_000, 850_000)).toBe(agent);
      expect(await row(claude, 851_000, 850_000, 850_000)).toBe(agentFull);
      expect(await row(main, 247_500)).toBe("248K tokens"); // a Manager from before the limit: no guess
    } finally {
      set({ assistant: null });
    }
  });

  it("shows the counts a transcript gives, zeros too", async () => {
    info = { session_id: "c1", model: "claude-opus-5-5", permission_mode: "plan", context_tokens: 1200, output_tokens: 0, compactions: 0, turns: 0 };
    await show(claude);
    const rows = rowsOf();
    expect(rows.Context).toBe("1.2K tokens");
    expect(rows.Output).toBe("0 tokens");
    expect(rows.Turns).toBe("0");
    expect(rows["Permission mode"]).toBe(modeTitle("plan"));
  });

  // Millions read as millions, not "1235K" (#9205); a context of 0 (no reply yet, or just compacted: #9207) is not known.
  it("writes big counts in millions and leaves an unknown context out", async () => {
    info = { session_id: "c1", model: "claude-opus-5-5", context_tokens: 0, output_tokens: 1_234_567, compactions: 1, turns: 3 };
    await show(claude);
    const rows = rowsOf();
    expect(rows.Output).toBe("1.23M tokens");
    expect(Object.keys(rows)).not.toContain("Context");
  });

  it("gives way to the dialog that exports the conversation, under its name", async () => {
    info = { session_id: "c1" };
    await show(claude);
    await act(async () => [...document.querySelectorAll<HTMLButtonElement>("[role=dialog] button")].find((b) => b.textContent === t("chat-chatview.export"))!.click());
    expect(onClose).toHaveBeenCalledOnce();
    await vi.waitFor(() => expect(openExportDialog).toHaveBeenCalledExactlyOnceWith({ session: claude, title: claude.title, machineName: "Mac", assistant: false }));
  });

  it("is nothing until its first open, then the same dialog from its own chunk", async () => {
    info = { session_id: "c1", model: "claude-opus-5-5", context_tokens: 1200 };
    await act(async () => root.render(<LazySessionInfo session={claude} title={claude.title} machineName="Mac" open={false} onClose={() => {}} />));
    expect(document.querySelector("[role=dialog]")).toBeNull();
    expect(fetch).not.toHaveBeenCalled();
    await act(async () => root.render(<LazySessionInfo session={claude} title={claude.title} machineName="Mac" open onClose={() => {}} />));
    for (let i = 0; i < 20 && !rowsOf().Context; i++) await act(async () => new Promise((r) => setTimeout(r, 10)));
    expect(rowsOf().Context).toBe("1.2K tokens");
  });
});
