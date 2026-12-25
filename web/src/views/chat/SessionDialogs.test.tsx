// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../../i18n";
import { setToken } from "../../lib/api";
import { appArchiveDeps } from "../../lib/agent-archives";
import { getState, reset, upsertSession } from "../../lib/store";
import type { Session } from "../../lib/types";
import { CloseAgentDialog } from "./CloseAgentDialog";
import { RenameDialog, RenameSpaceDialog } from "./SessionMenuDialogs";
import { afterBack, onOverlayEntry } from "../../lib/back-close";
import { RenameAssistantDialog } from "../assistant/RenameAssistantDialog";
import { isolateBlock } from "../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("close", () => {
  isolateBlock({ language: true });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  const session: Session = {
    machine_id: "m", session_id: "runtime-session", title: "Example", cwd: "", status: "idle",
    source_kind: "runtime", agent: "agy", capabilities: { read: true, terminal: false, close: true },
  };

  let host: HTMLDivElement;

  let root: Root;

  const closed = vi.fn();

  const completed = vi.fn();

  const fetcher = vi.fn();

  beforeEach(async () => {
    await initI18n("en");
    setToken("synthetic-close-owner");
    reset();
    upsertSession(session);
    closed.mockClear();
    completed.mockClear();
    fetcher.mockReset().mockResolvedValue(new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetcher);
    (mediaStub.use = (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () => root.render(<CloseAgentDialog session={session} machineName="Example computer" open onClose={closed} onClosed={completed} />));
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  async function confirm() {
    const button = [...document.querySelectorAll<HTMLButtonElement>("[role=dialog] button")].find((element) => element.textContent === "Close agent");
    expect(button).toBeDefined();
    await act(async () => button!.click());
  }

  it("closes a runtime with the close capability through the existing confirmation", async () => {
    expect(document.querySelector("[role=dialog]")?.textContent).toContain("The conversation history stays available.");
    expect(document.querySelector("[role=dialog]")?.textContent).not.toContain("This quits");
    await confirm();
    expect(fetcher).toHaveBeenCalledWith(expect.stringContaining("/sessions/m/runtime-session/close"), expect.objectContaining({ method: "POST" }));
    expect(completed).toHaveBeenCalledOnce();
  });

  it("dismisses the confirmation if the runtime went offline meanwhile", async () => {
    act(() => upsertSession({ ...session, status: "offline" }));
    await confirm();
    expect(fetcher).not.toHaveBeenCalled();
    expect(closed).toHaveBeenCalledOnce();
    expect(completed).not.toHaveBeenCalled();
  });

  it("asks the host an agent ran in about its own worktree, and has that host remove it", async () => {
    const agent: Session = { ...session, session_id: "agent-1", host: "herdr", cwd: "/w/trees/fix", agent: "claude" };
    const reply = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
    fetcher.mockReset().mockImplementation(async (url: string) => String(url).endsWith("/worktree/status")
      ? reply({ worktree: true, ours: true, path: "/w/trees/fix", branch: "persona/fix", dirty: 0, unmerged: 0 })
      : String(url).endsWith("/worktree/remove") ? reply({ removed: true, branch_deleted: false }) : reply({}));
    act(() => upsertSession(agent));
    await act(async () => root.render(<CloseAgentDialog session={agent} machineName="Example computer" open onClose={closed} onClosed={completed} />));
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
    const body = (path: string) => JSON.parse(fetcher.mock.calls.find(([url]) => String(url).endsWith(path))![1].body);
    expect(body("/worktree/status")).toEqual({ cwd: "/w/trees/fix", kind: "herdr" });
    const remove = [...document.querySelectorAll<HTMLButtonElement>("[role=radio]")].find((b) => b.textContent === "Remove it");
    await act(async () => remove!.click());
    await confirm();
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
    expect(body("/worktree/remove")).toEqual({ path: "/w/trees/fix", kind: "herdr" });
  });

  // "Close…" (#7125): one dialog for an agent the hub can archive and close (it does so when the agent is idle) and for a
  // busy one (it says what closing interrupts, and closes it through POST …/close).
  describe("Close…", () => {
    const claude: Session = { machine_id: "m", session_id: "claude-1", title: "Fix the build", cwd: "", status: "idle", state: "idle", agent: "claude", pane_id: "w1:p1" };
    const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
    const dialog = () => document.querySelector("[role=dialog]")!;
    const buttonNamed = (label: string) => [...document.querySelectorAll<HTMLButtonElement>("[role=dialog] button")].find((b) => b.textContent === label);
    const posted = () => fetcher.mock.calls.filter(([, init]) => init?.method === "POST").map(([url]) => String(url).replace(/^.*\/api\/v1/, ""));
    async function open(s: Session) {
      act(() => upsertSession(s));
      await act(async () => root.render(<CloseAgentDialog key={s.status} session={s} machineName="Example computer" open onClose={closed} />));
    }
    beforeEach(() => {
      Object.assign(getState(), { features: ["agent_session_archives", "agent_session_archive_close"] });
      vi.spyOn(appArchiveDeps, "refresh").mockResolvedValue(undefined);
      vi.spyOn(appArchiveDeps, "notify").mockImplementation(() => {});
      fetcher.mockReset().mockImplementation(async () => json({ ok: true, close: { closed: true, outcome: "closed" } }));
    });

    it("archives and closes an agent that is not busy", async () => {
      await open(claude);
      expect(dialog().textContent).toContain(t("close-agent.archive_close_detail", { title: "Fix the build", machine: "Example computer" }));
      expect(dialog().querySelector("[data-close-busy]")).toBeNull();
      await act(async () => buttonNamed(t("close-agent.archive_close"))!.click());
      expect(posted()).toEqual(["/sessions/m/claude-1/archive?close=1"]);
      expect(closed).toHaveBeenCalledOnce();
    });

    it("says what archiving and closing does to an Antigravity CLI conversation: no tab or terminal page (#14520)", async () => {
      const vars = { title: "Release notes", machine: "Example computer" };
      const pane: Session = { machine_id: "m", session_id: "agy-w1-p1", title: "Release notes", cwd: "", status: "idle", state: "idle", agent: "agy",
        pane_id: "w1:p1", capabilities: { read: true, send: true, terminal: true } };
      const conversation: Session = { machine_id: "m", session_id: "agy-11111111-2222-4333-8444-555555555555", title: "Release notes", cwd: "",
        status: "done", state: "idle", agent: "agy", source_kind: "runtime", capabilities: { read: true, send: true, terminal: false, close: true } };
      for (const [row, said] of [[pane, "close-agent.archive_close_agy_pane_detail"], [conversation, "close-agent.archive_close_agy_detail"]] as const) {
        fetcher.mockClear();
        await open(row);
        expect(dialog().textContent).toContain(t(said, vars));
        expect(dialog().textContent).not.toContain(t("close-agent.archive_close_detail", vars));
        expect(dialog().textContent).not.toMatch(/terminal page|its tab/);
        await act(async () => buttonNamed(t("close-agent.archive_close"))!.click());
        expect(posted()).toEqual([`/sessions/m/${row.session_id}/archive?close=1`]);
      }
    });

    it("says what closing a busy agent interrupts, and closes it anyway without archiving", async () => {
      await open({ ...claude, status: "working", state: "working", space_name: "task-todo-3b6a20ef2c364344", slot_name: "2" });
      // it is told by its name, whichever kind of Agent it is and whatever its workspace is called
      expect(dialog().textContent).toContain("This quits “Fix the build” on Example computer and closes its tab.");
      expect(dialog().querySelector("[data-close-busy]")?.textContent).toBe(t("close-agent.busy_working"));
      expect(buttonNamed(t("close-agent.archive_close"))).toBeUndefined();
      await act(async () => buttonNamed(t("close-agent.close_anyway"))!.click());
      expect(posted()).toEqual(["/sessions/m/claude-1/close"]);
      expect(closed).toHaveBeenCalledOnce();
    });

    it.each([
      ["waiting", { status: "blocked", state: "needs_you" }],
      ["working", { queued: ["next"] }],
      ["loop", { loop: { prompt: "check CI", interval: "5m" } }],
      ["server", { ports: [{ port: 3000 }] }],
    ] as const)("names what it would interrupt: %s", async (why, over) => {
      await open({ ...claude, ...over } as Session);
      expect(dialog().querySelector("[data-close-busy]")?.getAttribute("data-close-busy")).toBe(why);
      expect(buttonNamed(t("close-agent.close_anyway"))).toBeDefined();
    });

    it("follows the agent: one that starts working while it is open asks to close anyway", async () => {
      await open(claude);
      act(() => upsertSession({ ...claude, status: "working", state: "working" }));
      expect(buttonNamed(t("close-agent.close_anyway"))).toBeDefined();
      await act(async () => buttonNamed(t("close-agent.close_anyway"))!.click());
      expect(posted()).toEqual(["/sessions/m/claude-1/close"]);
    });

    it("stays open when the hub refuses the archive as busy, and then offers to close anyway", async () => {
      fetcher.mockReset().mockImplementation(async (url: string) => String(url).includes("/archive") ? json({ error: "busy", code: "agent_busy" }, 409) : json({ ok: true }));
      await open(claude);
      await act(async () => buttonNamed(t("close-agent.archive_close"))!.click());
      expect(closed).not.toHaveBeenCalled();
      expect(dialog().querySelector("[data-close-busy]")?.textContent).toBe(t("close-agent.busy_working"));
      await act(async () => buttonNamed(t("close-agent.close_anyway"))!.click());
      expect(posted()).toEqual(["/sessions/m/claude-1/archive?close=1", "/sessions/m/claude-1/close"]);
      expect(closed).toHaveBeenCalledOnce();
    });

    it("only closes an archived chat's agent that is still open", async () => {
      // the chat's ⋯ marks its snapshot archived; the listed row may not say so
      act(() => upsertSession(claude));
      await act(async () => root.render(<CloseAgentDialog session={{ ...claude, archived: true }} machineName="Example computer" open onClose={closed} />));
      expect(dialog().textContent).not.toContain(t("close-agent.archive_close_detail", { title: "Fix the build", machine: "Example computer" }));
      await act(async () => buttonNamed(t("close-agent.close_agent"))!.click());
      expect(posted()).toEqual(["/sessions/m/claude-1/close"]);
    });
  });
});

// Rename and Rename space submit on Enter: a fast second Enter while the first request is out must not send it again
// (a session rename reaches the agent's pane as a typed /rename prompt, so a second POST types it twice).
describe("rename", () => {
  isolateBlock({ language: true });

  afterEach(() => { mediaStub.use = mediaStub.none; });

  type Request = { url: string; init: RequestInit; resolve: (value: Response) => void };

  let requests: Request[];

  let host: HTMLDivElement;

  let root: Root;

  const closed = vi.fn();

  const session = { machine_id: "m", session_id: "s", title: "Old name", space_id: "sp", space_name: "Old space", status: "idle" } as Session;

  const posts = (path: string) => requests.filter((r) => r.init.method === "POST" && r.url.endsWith(path));

  const reply = (r: Request, status: number, value: unknown) => act(async () => {
    r.resolve(new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } }));
  });

  const type = (value: string) => act(() => {
    const input = document.querySelector<HTMLInputElement>("[role=dialog] input")!;
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });

  // Enter in a field submits its form; each press is its own browser task, so each gets its own act
  const enter = () => act(() => document.querySelector<HTMLFormElement>("[role=dialog] form")!.requestSubmit());

  beforeEach(async () => {
    await initI18n("en");
    setToken("synthetic-owner-a");
    closed.mockClear();
    requests = [];
    (mediaStub.use = (q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} }));
    vi.stubGlobal("fetch", vi.fn((url: string, init: RequestInit) => new Promise<Response>((resolve) => requests.push({ url, init, resolve }))));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
  });

  describe("RenameDialog", () => {
    it("sends one rename for a fast double Enter", async () => {
      await act(async () => root.render(<RenameDialog session={session} open onClose={closed} />));
      await type("New name");
      await enter();
      await enter();
      expect(posts("/sessions/m/s/rename")).toHaveLength(1);
      expect(JSON.parse(String(posts("/sessions/m/s/rename")[0].init.body))).toEqual({ title: "New name" });
      await reply(posts("/sessions/m/s/rename")[0], 200, {});
      expect(closed).toHaveBeenCalledTimes(1);
    });

    it("renames a runtime's session by its title alone, without the herdr / Claude hint (#6294)", async () => {
      const runtime = { ...session, source_kind: "runtime", agent: "claude", capabilities: { read: true, send: true, rename: true } } as Session;
      await act(async () => root.render(<RenameDialog session={runtime} open onClose={closed} />));
      expect(document.querySelectorAll("[role=dialog] input")).toHaveLength(1);
      expect(document.querySelector("[role=dialog]")!.textContent).not.toContain("herdr");
      await type("New name");
      await enter();
      expect(JSON.parse(String(posts("/sessions/m/s/rename")[0].init.body))).toEqual({ title: "New name" });
    });

    it("keeps the hint for an Agent in a terminal", async () => {
      await act(async () => root.render(<RenameDialog session={session} open onClose={closed} />));
      expect(document.querySelector("[role=dialog]")!.textContent).toContain("herdr");
    });

    it("stays open over a changed name on Escape, and closes over the old one", async () => {
      const esc = () => act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })); });
      await act(async () => root.render(<RenameDialog session={session} open onClose={closed} />));
      await type("New name");
      await esc();
      expect(closed).not.toHaveBeenCalled();
      await type(session.title!);
      await esc();
      expect(closed).toHaveBeenCalledTimes(1);
    });

    it("sends again once a failed rename has come back", async () => {
      await act(async () => root.render(<RenameDialog session={session} open onClose={closed} />));
      await type("New name");
      await enter();
      await reply(posts("/sessions/m/s/rename")[0], 500, { error: "offline" });
      await enter();
      expect(posts("/sessions/m/s/rename")).toHaveLength(2);
      expect(closed).not.toHaveBeenCalled();
    });
  });

  it.each([
    ["the space", session.space_name!, () => <RenameSpaceDialog session={session} open onClose={closed} />],
    ["the assistant", "Atlas", () => <RenameAssistantDialog manager={{ id: "m-1", name: "Atlas", online: true }} currentName="Atlas" open onClose={closed} />],
  ] as const)("keeps a new name of %s on Escape", async (_of, old, dialog) => {
    const leave = () => act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true })); });
    await act(async () => root.render(dialog()));
    await type("New name");
    await leave();
    expect(closed).not.toHaveBeenCalled();
    expect(document.querySelector<HTMLInputElement>("[role=dialog] input")!.value).toBe("New name");
    await type(old);
    await leave();
    expect(closed).toHaveBeenCalledTimes(1);
  });

  it("keeps a new name on Back", async () => {
    const back = () => act(async () => {
      const popped = new Promise((r) => addEventListener("popstate", r, { once: true }));
      history.back();
      await popped;
    });
    // the last test's dialog takes its history entry off a moment after it
    if (onOverlayEntry()) await act(() => new Promise<void>((done) => afterBack(() => done())));
    await act(async () => root.render(<RenameDialog session={session} open onClose={closed} />));
    await type("New name");
    await back();
    expect(closed).not.toHaveBeenCalled();
    await type(session.title!);
    await back();
    expect(closed).toHaveBeenCalledTimes(1);
  });

  describe("RenameSpaceDialog", () => {
    it("sends one rename for a fast double Enter", async () => {
      await act(async () => root.render(<RenameSpaceDialog session={session} open onClose={closed} />));
      await type("New space");
      await enter();
      await enter();
      expect(posts("/machines/m/spaces/sp/rename")).toHaveLength(1);
      expect(JSON.parse(String(posts("/machines/m/spaces/sp/rename")[0].init.body))).toEqual({ name: "New space" });
      await reply(posts("/machines/m/spaces/sp/rename")[0], 200, {});
      expect(closed).toHaveBeenCalledTimes(1);
    });
  });
});
