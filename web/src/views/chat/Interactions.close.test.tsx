// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { CloseBlockedAgent } from "./CloseBlockedAgent";
import { InteractionCard } from "./Interactions";
import { appArchiveDeps } from "../../lib/agent-archives";
import { getState, rememberSessionRow, reset, useStore } from "../../lib/store";
import { api } from "../../lib/api";
import { sessionRefreshed } from "../../lib/sessions-delta";
import { t } from "../../i18n";
import type { Interaction, Session } from "../../lib/types";
import { SESSIONS_LOOKUP_FEATURE } from "../../lib/runtime-list";
import { isolateBlock } from "../../test-support/shared-suite";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
vi.hoisted(() => { window.matchMedia ??= ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as typeof window.matchMedia; });
const calls = vi.hoisted(() => [] as string[]);
vi.mock("../../lib/api", async (importOriginal) => swapped.mock("../../lib/api", await importOriginal<object>(), ["api"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("close", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async (original) => ({ ...await original<typeof import("../../lib/api")>(), api: vi.fn(async (path: string) => { calls.push(path); return { ok: true, close: { closed: true, outcome: "closed" } }; }) }))(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  let host: HTMLDivElement;

  let root: Root;

  const ix: Interaction = { id: "terminal-card", machine_id: "m", session_id: "s", kind: "screen", screen: "An unrecognized permission confirmation" };

  const render = () => act(() => root.render(<CloseBlockedAgent ix={ix} disabled={false} />));

  const button = (label: string) => [...host.querySelectorAll("button")].find(b => b.textContent?.trim() === label);

  const click = async (b: HTMLButtonElement | undefined) => { expect(b).toBeTruthy(); await act(async () => b!.click()); };

  beforeEach(() => {
   calls.length=0;
   vi.spyOn(appArchiveDeps,"refresh").mockResolvedValue(undefined);
   vi.spyOn(appArchiveDeps,"drop").mockImplementation(() => {});
   vi.spyOn(appArchiveDeps,"notify").mockImplementation(() => {});
   Object.assign(getState(), { sessions: { m: [{ machine_id:"m",session_id:"s",agent:"claude",status:"blocked",state:"needs_you" } as Session] }, interactions:[ix], answered:{} });
   host=document.createElement("div"); document.body.append(host);root=createRoot(host);
  });

  afterEach(() => { act(() => root.unmount());host.remove();vi.restoreAllMocks(); });

  it("offers a confirmed close when a permission card mounts the close control", async () => {
   render();
   await click(button(t("chat-interactions.close_agent")));
   expect(calls).toEqual([]);
   await click(button(t("chat-interactions.close_agent_confirm")));
   expect(calls).toContain("/sessions/m/s/archive?force=1");
   expect(calls.some(p => p.includes("/answer"))).toBe(false);
  });

  it("cancelling close sends nothing", async () => {
   render();await click(button(t("chat-interactions.close_agent")));await click(button(t("chat-interactions.close_agent_cancel")));
   expect(calls).toEqual([]);
  });

  it("does not offer close for a working Agent", () => {
   getState().sessions.m[0].status="working";getState().sessions.m[0].state="working";
   render();expect(button(t("chat-interactions.close_agent"))).toBeUndefined();
  });

  it("a read-only source cannot close from its terminal card", async () => {
   Object.assign(getState().sessions.m[0], { source_kind:"runtime",capabilities:{read:true,approve:false,close:false} });
   await act(async () => root.render(<InteractionCard ix={ix} />));
   const close = button(t("chat-interactions.close_agent"));
   expect(!close || close.disabled || close.closest("fieldset[disabled]")).toBeTruthy();
   expect(calls).toEqual([]);
  });

  function SessionRows() {
   const rows = useStore(st => st.sessions.m ?? []);
   return <ul data-session-rows>{rows.map(s => <li key={s.session_id}>{s.title}</li>)}</ul>;
  }

  it("restores the optimistically removed row immediately when forced close fails on a delta hub", async () => {
   vi.mocked(appArchiveDeps.drop).mockRestore();
   const snapshot = { ...getState().sessions.m[0], title:"Waiting for confirmation" };
   getState().sessions.m = [snapshot];
   let reject!: (error: Error) => void;
   vi.mocked(api).mockImplementationOnce(() => new Promise((_, fail) => { reject = fail; }));
   let finishRefresh!: () => void;
   vi.mocked(appArchiveDeps.refresh).mockImplementationOnce(() => {
    // A connected delta hub retains pushed rows. REST cannot put this deleted row back.
    getState().sessions.m = sessionRefreshed([snapshot], getState().sessions.m, true);
    return new Promise<void>(resolve => { finishRefresh = resolve; });
   });
   act(() => root.render(<><SessionRows /><CloseBlockedAgent ix={ix} disabled={false} /></>));
   expect(host.querySelector("[data-session-rows]")?.textContent).toBe("Waiting for confirmation");
   await click(button(t("chat-interactions.close_agent")));
   await click(button(t("chat-interactions.close_agent_confirm")));
   expect(getState().sessions.m).toEqual([]);
   expect(host.querySelector("[data-session-rows]")?.textContent).toBe("");
   await act(async () => reject(new Error("close failed")));
   expect(getState().sessions.m).toEqual([snapshot]);
   expect(host.querySelector("[data-session-rows]")?.textContent).toBe("Waiting for confirmation");
   expect(getState().interactions).toEqual([ix]);
   await act(async () => finishRefresh());
   expect(getState().sessions.m).toEqual([snapshot]);
   expect(calls.some(p => p.includes("/answer"))).toBe(false);
  });

  it("keeps the row removed after a successful confirmed close", async () => {
   vi.mocked(appArchiveDeps.drop).mockRestore();
   getState().sessions.m[0].title="Waiting for confirmation";
   act(() => root.render(<><SessionRows /><CloseBlockedAgent ix={ix} disabled={false} /></>));
   expect(host.querySelector("[data-session-rows]")?.textContent).toBe("Waiting for confirmation");
   await click(button(t("chat-interactions.close_agent")));
   await click(button(t("chat-interactions.close_agent_confirm")));
   expect(getState().sessions.m).toEqual([]);
   expect(host.querySelector("[data-session-rows]")?.textContent).toBe("");
   expect(calls).toContain("/sessions/m/s/archive?force=1");
   expect(calls.some(p => p.includes("/answer"))).toBe(false);
  });
});

describe("close lookup", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/api", await (async original => ({
      ...await original<typeof import("../../lib/api")>(),
      api: vi.fn(async () => ({ ok: true, close: { closed: true, outcome: "closed" } })),
    }))(<T,>() => vi.importActual<T>("../../lib/api")));
  });

  // The shared close control resolves sessions from the lookup results used by permission cards.
  const ix: Interaction = {
    id: "terminal-card", machine_id: "m", session_id: "s", kind: "screen",
    screen: "Waiting for permission confirmation",
  };

  let host: HTMLDivElement;

  let root: Root;

  const button = (key: Parameters<typeof t>[0]) => [...host.querySelectorAll("button")].find(b => b.textContent?.trim() === t(key));

  const click = async (key: Parameters<typeof t>[0]) => {
    const target = button(key);
    expect(target, `Missing button: ${key}`).toBeDefined();
    await act(async () => target!.click());
  };

  beforeEach(() => {
    reset();
    vi.mocked(api).mockClear();
    Object.assign(getState(), { features: [SESSIONS_LOOKUP_FEATURE], interactions: [ix] });
    vi.spyOn(appArchiveDeps, "refresh").mockResolvedValue(undefined);
    vi.spyOn(appArchiveDeps, "notify").mockImplementation(() => {});
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.restoreAllMocks();
  });

  describe.each(["sessionSummaries", "rowHints"] as const)("terminal close from %s only", source => {
    function render(overrides: Partial<Session> = {}) {
      const session = {
        machine_id: "m", session_id: "s", agent: "claude", status: "blocked", state: "needs_you", waiting: true,
        ...overrides,
      } as Session;
      if (source === "sessionSummaries") getState().sessionSummaries = [session];
      else rememberSessionRow(session);
      expect(getState().sessions).toEqual({});
      expect(getState().sessionSummaries).toEqual(source === "sessionSummaries" ? [session] : []);
      expect(getState().assistant).toBeNull();
      act(() => root.render(<CloseBlockedAgent ix={ix} disabled={overrides.capabilities?.approve === false} />));
    }

    it("shows Close Agent and sends exactly one force archive after confirmation", async () => {
      render();
      await click("chat-interactions.close_agent");
      expect(api).not.toHaveBeenCalled();
      await click("chat-interactions.close_agent_confirm");
      expect(vi.mocked(api).mock.calls).toEqual([["/sessions/m/s/archive?force=1", { method: "POST", json: {} }]]);
      expect(getState().sessions).toEqual({});
    });

    it("sends nothing when confirmation is cancelled", async () => {
      render();
      await click("chat-interactions.close_agent");
      await click("chat-interactions.close_agent_cancel");
      expect(button("chat-interactions.close_agent")).toBeDefined();
      expect(api).not.toHaveBeenCalled();
    });

    it("does not offer close for a working Agent", () => {
      render({ status: "working", state: "working" });
      expect(button("chat-interactions.close_agent")).toBeUndefined();
      expect(api).not.toHaveBeenCalled();
    });

    it("does not offer close for an assistant conversation", () => {
      render({ assistant: true });
      expect(button("chat-interactions.close_agent")).toBeUndefined();
      expect(api).not.toHaveBeenCalled();
    });

    it("prevents a read-only source from sending a close", async () => {
      render({ source_kind: "runtime", capabilities: { read: true, approve: false, close: false } });
      const close = button("chat-interactions.close_agent");
      expect(!close || close.disabled || !!close.closest("fieldset[disabled]")).toBe(true);
      if (close) await act(async () => close.click());
      expect(api).not.toHaveBeenCalled();
    });
  });
});
