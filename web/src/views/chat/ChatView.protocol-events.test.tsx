// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { harnessCapabilities } from "../../lib/harness-capabilities";
import { navigate, routeAt } from "../../lib/router";
import { applyCompleteSessions, reset } from "../../lib/store";
import type { Item, Session } from "../../lib/types";
import { BackgroundPanel } from "./BackgroundPanel";
import { ChatView } from "./ChatView";
import fixture from "../../../../spec/fixtures/turn-model/diagnostics.json";

const { dialogLoaded, transcript } = vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  globalThis.IntersectionObserver ??= class { observe() {} unobserve() {} disconnect() {} takeRecords() { return []; } } as unknown as typeof IntersectionObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;
  return {
    dialogLoaded: vi.fn(),
    transcript: { items: [] as Item[], error: "", expandFold: vi.fn(), reload: vi.fn() },
  };
});

vi.mock("../../lib/store", async (load) => ({
  ...(await load<typeof import("../../lib/store")>()),
  listenSession: () => () => {},
}));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));
vi.mock("./useTranscript", () => ({ useTranscript: () => transcript }));
vi.mock("./UnhandledEventsDialog", async (load) => {
  dialogLoaded();
  return load<typeof import("./UnhandledEventsDialog")>();
});
vi.mock("../session/TerminalPanel", () => ({
  TerminalPanel: ({ sid }: { sid: string }) => <div data-test-terminal-pane={sid} />,
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const facets = fixture.cases[0].sample satisfies NonNullable<Session["facets"]>;
const session: Session = {
  machine_id: "example", session_id: "s1", title: "Example", cwd: "/work", agent: "codex", status: "working",
  source_kind: "runtime", pane_id: "w1:p9", capabilities: {
    read: true, send: true, interrupt: true, approve: false, terminal: false, attach: false, modes: false,
    harness: { send_while_busy: "native_queue", model_switch_policy: "live", supports_terminal_view: false },
  },
  facets,
};

let host: HTMLDivElement;
let root: Root;
const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === text);

beforeEach(() => {
  localStorage.clear();
  transcript.items = [];
  navigate({ name: "session", mid: session.machine_id, sid: session.session_id, view: "chat" }, true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { headers: { "Content-Type": "application/json" } })));
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
  vi.unstubAllGlobals();
});

async function renderChat(row = session) {
  await act(async () => {
    applyCompleteSessions([row]);
    root.render(<ChatView mid={row.machine_id} sid={row.session_id} inPage />);
  });
  await act(async () => { await vi.dynamicImportSettled(); });
}

it("keeps low-risk protocol notices inside the folded work group while keeping diagnostics inspectable", async () => {
  const d = facets.diagnostics;
  const sample = d.recent[0];
  transcript.items = [{
    id: "notice-1", seq: 1, kind: "notice", role: "system", ts: sample.at,
    facets: { notice: { code: "unknown_event", severity: "warning", args: {
      harness: sample.harness, event: sample.event_kind, reason: sample.reason,
    } } },
  }];
  await renderChat();
  expect(host.querySelector('[data-items="notice-1"]')).toBeNull();

  const pill = button(t("chat-eventdiag.count", { count: "1" }));
  expect(pill).toBeDefined();
  expect(dialogLoaded).not.toHaveBeenCalled();
  expect(document.querySelector('[role="dialog"]')).toBeNull();

  await act(async () => {
    pill!.click();
    await import("./UnhandledEventsDialog");
  });
  const dialog = document.querySelector('[role="dialog"]');
  const event = t("chat-eventdiag.event", { harness: sample.harness, event: sample.event_kind });
  expect(dialogLoaded).toHaveBeenCalled();
  expect(dialog?.textContent).toContain(d.log_path);
  expect(dialog?.textContent).toContain(event);
  expect(dialog?.textContent).toContain(sample.reason);
  expect(dialog?.querySelector("time")?.dateTime).toBe(sample.at);
  expect(dialog?.querySelector("pre")?.textContent).toBe(sample.excerpt);

  const workToggle = host.querySelector<HTMLButtonElement>('[data-work-group] button[aria-expanded="false"]');
  expect(workToggle).not.toBeNull();
  await act(async () => {
    workToggle!.click();
    await vi.dynamicImportSettled();
  });
  const notice = host.querySelector('[data-items="notice-1"]');
  expect(notice?.textContent).toContain(event);
  expect(notice?.textContent).toContain(sample.reason);
  expect(notice?.querySelector(".text-attention")).toBeNull();
});

it("surfaces unhandled interactive requests outside the folded work group with warning guidance", async () => {
  transcript.items = [
    { id: "u1", seq: 1, kind: "text", role: "user", text: "Run tool" },
    { id: "t1", seq: 2, kind: "tool_use", role: "assistant", tool_use_id: "call-1", tool_name: "Bash", tool_input: { command: "echo ok" } },
    {
      id: "notice-interactive", seq: 3, kind: "notice", role: "system",
      facets: { notice: { code: "unknown_event", severity: "warning", args: {
        harness: "codex", event: "future/requestApproval", reason: "unknown_server_request",
      } } },
    },
  ];
  await renderChat();
  const notice = host.querySelector('[data-items="notice-interactive"]');
  expect(notice).not.toBeNull();
  expect(notice?.textContent).toContain(t("chat-eventdiag.interactive_event", { harness: "codex", event: "future/requestApproval" }));
  expect(notice?.textContent).toContain(t("chat-eventdiag.interactive_hint"));
  expect(notice?.textContent).toContain("unknown_server_request");
  expect(notice?.querySelector(".text-attention")).not.toBeNull();
});

it("opens the child pane from the runtime chat callout even when its harness disables the normal terminal", async () => {
  expect(harnessCapabilities(session).supports_terminal_view).toBe(true);
  await renderChat();
  expect(host.textContent).toContain(facets.interactive_terminal.title);
  expect(host.textContent).toContain(facets.interactive_terminal.prompt_hint);
  expect(host.querySelector("[data-test-terminal-pane]")).toBeNull();

  await act(async () => {
    button(t("chat-interactive-terminal.open"))!.click();
    await import("../session/TerminalPanel");
  });
  expect(host.querySelector('[data-test-terminal-pane="pane:w1:p2"]')).not.toBeNull();
  expect(host.querySelector('[data-test-terminal-pane="pane:w1:p9"]')).toBeNull();
  expect(routeAt(location.href)).toMatchObject({ name: "session", sid: "s1", view: "term" });
});

it("uses the advertised session pane when a runtime has terminal capability and no child pane", async () => {
  await renderChat({ ...session, facets: undefined, capabilities: { ...session.capabilities!, terminal: true } });
  act(() => host.querySelector<HTMLElement>("[data-chat-title]")!.click());
  const toggle = [...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find((row) => row.textContent?.startsWith(t("chat-title.terminal"))) ?? null;
  expect(button(t("chat-eventdiag.count", { count: "1" }))).toBeUndefined();
  expect(toggle).not.toBeNull();
  await act(async () => {
    toggle!.click();
    await import("../session/TerminalPanel");
  });
  expect(host.querySelector('[data-test-terminal-pane="pane:w1:p9"]')).not.toBeNull();
});

it("opens the same child pane directly from Background tasks", async () => {
  const terminal = { ...facets.interactive_terminal, title: "" };
  const row = { ...session, facets: { interactive_terminal: terminal } };
  await act(async () => {
    applyCompleteSessions([row]);
    root.render(<BackgroundPanel mid={row.machine_id} sid={row.session_id}
      opened={{ kind: "background", mid: row.machine_id, sid: row.session_id }} />);
  });
  await act(async () => { await vi.dynamicImportSettled(); });
  expect(host.textContent).toContain(terminal.command);
  expect(host.textContent).toContain(terminal.prompt_hint);
  act(() => button(t("chat-interactive-terminal.open"))!.click());
  expect(routeAt(location.href)).toMatchObject({ name: "session", sid: "s1", view: "term" });

  await renderChat(row);
  expect(host.querySelector('[data-test-terminal-pane="pane:w1:p2"]')).not.toBeNull();
});
