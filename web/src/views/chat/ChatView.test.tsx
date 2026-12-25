import { renderToReadableStream, renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Outgoing } from "./Composer";
import type { MentionSource } from "./ComposerPanel";
import type { Item, Session } from "../../lib/types";
import { outboxKey, type OutboxEntry } from "../../lib/outbox";
import { toast } from "../../lib/toast";
import { t } from "../../i18n";
import { ChatView } from "./ChatView";

const captured = vi.hoisted(() => ({
  onSend: undefined as ((out: Outgoing) => Promise<boolean>) | undefined,
  mention: undefined as MentionSource | undefined,
  session: { machine_id: "hub", session_id: "c1", title: "Conversation", cwd: "/code", status: "idle" } as Session,
  items: [] as Item[],
  /** The chat's outbox (lib/outbox.ts), by outboxKey. */
  outbox: {} as Record<string, OutboxEntry[]>,
  /** The hub names the chat as Persona's main conversation. */
  main: false,
  error: "",
  loading: false,
  /** Set: the hub could not say what this chat is (useRuntimeSession's notice, no row). */
  noDetails: "",
  /** Set: the hub has no such conversation, and this browser has nothing of it. */
  gone: false,
  /** The manager a link tapped in the chat opens what it opens as (useLinkManager under ChatView). */
  linkManager: undefined as string | undefined,
}));

vi.mock("./Composer", async (importOriginal) => {
  const { useLinkManager } = await import("../../lib/manager-choice");
  return {
    ...await importOriginal<typeof import("./Composer")>(),
    Composer: ({ onSend, mention }: { onSend: (out: Outgoing) => Promise<boolean>; mention?: MentionSource }) => {
      captured.onSend = onSend;
      captured.mention = mention;
      captured.linkManager = useLinkManager();
      return <div data-testid="composer" />;
    },
  };
});
vi.mock("./useTranscript", () => ({
  useTranscript: () => ({ items: captured.items, loading: captured.loading, error: captured.error, hasMore: false, preview: null }),
}));
vi.mock("../../lib/store", async (importOriginal) => {
  const store = await importOriginal<typeof import("../../lib/store")>();
  return {
    ...store,
    getSession: () => captured.session,
    useStore: <T,>(select: (s: ReturnType<typeof store.getState>) => T) => select({ ...store.getState(), sessions: { hub: [captured.session] }, outbox: captured.outbox, assistant: captured.main ? { machine_id: "hub", main: "c1", conversations: [] } as unknown as ReturnType<typeof store.getState>["assistant"] : null }),
  };
});
vi.mock("../../lib/runtime-session", async (importOriginal) => {
  const real = await importOriginal<typeof import("../../lib/runtime-session")>();
  return {
    ...real,
    useRuntimeSession: (...args: Parameters<typeof real.useRuntimeSession>) => {
      const found = real.useRuntimeSession(...args);
      if (captured.gone) return { session: undefined, detail: { loading: false, error: "gone", missing: true, legacy: false }, retry: () => {}, known: false, recovering: false };
      return captured.noDetails ? { session: undefined, detail: { loading: false, error: captured.noDetails, missing: false, legacy: true }, retry: () => {} } : found;
    },
  };
});
vi.mock("../../lib/panel", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../lib/panel")>(),
  usePanel: () => null,
}));
vi.mock("../../lib/toast", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../lib/toast")>(),
  toast: vi.fn(),
}));
vi.mock("../../lib/router", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../lib/router")>(),
  useRoute: () => ({ name: "session", mid: "hub", id: "c1" }),
}));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Persona" }) }));
// a reply's Forward and Use as context drawn in the page: they are in its menus (the bar's ⋯ since #5314), which open
// on a click, so the chat's actions are read here as those menus read them
vi.mock("./MessageActions", async (importOriginal) => {
  const real = await importOriginal<typeof import("./MessageActions")>();
  const { useChatActions } = await import("./chat-actions");
  function MessageActions(p: Parameters<typeof real.MessageActions>[0]) {
    const chat = useChatActions();
    const pick = p.itemId ? { itemId: p.itemId, text: p.text, isUser: false } : undefined;
    return <>{p.children}{real.messageContextActions(p.text, chat, pick).map((a) => <button key={a.key} type="button" aria-label={a.label} />)}{p.bar && <div data-reply-bar="" />}</>;
  }
  return { ...real, MessageActions };
});
vi.mock("../assistant/AssistantChat", () => ({
  AssistantFace: () => null,
  CompactionStrip: () => null,
  useMainActions: () => ({ items: [], info: () => "", dialogs: null }),
}));
vi.mock("../assistant/Tasks", () => ({
  DayLine: () => null,
  FeedLineView: () => null,
  RouteChip: () => null,
  AssistantActionBar: () => null,
  TaskDock: () => null,
  TaskQuestions: () => null,
}));

function sender(main = true) {
  captured.main = main;
  renderToStaticMarkup(<ChatView mid="hub" sid="c1" />);
  expect(captured.onSend).toBeTypeOf("function");
  return captured.onSend!;
}

const image = { mime: "image/png", data: "aW1hZ2U=" };
let fetcher: ReturnType<typeof vi.fn>;
beforeEach(() => {
  captured.onSend = undefined;
  captured.mention = undefined;
  delete captured.session.manager;
  delete captured.session.agent;
  captured.items = [];
  captured.outbox = {};
  captured.main = false;
  captured.error = "";
  captured.loading = false;
  delete captured.session.source_kind;
  delete captured.session.capabilities;
  vi.mocked(toast).mockClear();
  vi.stubGlobal("localStorage", { getItem: () => "", setItem: vi.fn(), removeItem: vi.fn() });
  fetcher = vi.fn().mockResolvedValue({ ok: true, status: 200, text: async () => "{}" });
  vi.stubGlobal("fetch", fetcher);
});
afterEach(() => {
  vi.unstubAllGlobals();
});

describe("ChatView composer task routing", () => {
  it("wires ordinary Agent catalogs to the session's manager and preserves the selected ref in its send", async () => {
    captured.session.manager = "helper-agent";
    captured.session.agent = "codex";
    const text = '<persona-context kind="skill" ref="opaque-session-skill">review</persona-context>\nReview this';
    expect(await sender(false)({ text, images: [] })).toBe(true);
    expect(captured.mention?.skills).toMatchObject({ agent: true, manager: "helper-agent", session: "c1" });
    expect(JSON.parse(fetcher.mock.calls[0][1].body).text).toContain('ref="opaque-session-skill"');
    expect(JSON.parse(fetcher.mock.calls[0][1].body).text).toContain("Review this");
  });
  it.each([true, false])("delivers an image to its conversation (main=%j)", async (main) => {
    expect(await sender(main)({ text: "Look at this", images: [image] })).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(1);
    const [url, init] = fetcher.mock.calls[0];
    expect(url).toBe("/api/v1/sessions/hub/c1/messages");
    expect(JSON.parse(init.body)).toMatchObject({ text: "Look at this", images: [image] });
  });

  // a terminal Claude held on a question at the computer reads it only once that is answered (#5890)
  it.each([[true, 1], [false, 0]])("says when the message waits on the computer (waits_on_computer=%j)", async (waits, toasts) => {
    fetcher.mockResolvedValueOnce({ ok: true, status: 200, text: async () => JSON.stringify(waits ? { ok: true, waits_on_computer: true } : { ok: true }) });
    expect(await sender(false)({ text: "One more thing", images: [] })).toBe(true);
    expect(vi.mocked(toast).mock.calls.filter(([text]) => text === t("lib-outbox.waits_on_computer"))).toEqual(toasts ? [[t("lib-outbox.waits_on_computer"), "info"]] : []);
  });

  // your own message to a Claude with Persona's plugin went through its inbox instead of as your input
  it.each([
    [{ delivered_as: "relayed", relay_reason: "busy" }, "lib-outbox.relayed_busy"],
    [{ delivered_as: "relayed", relay_reason: "plugin_unavailable" }, "lib-outbox.relayed_plugin"],
    [{ delivered_as: "user_input" }, undefined],
    [{ delivered_as: "relayed", relay_reason: "no_plugin" }, undefined],
  ])("says when the message may not count as your approval (%j)", async (reply, key) => {
    fetcher.mockResolvedValueOnce({ ok: true, status: 200, text: async () => JSON.stringify({ ok: true, ...reply }) });
    expect(await sender(false)({ text: "Go ahead and merge", images: [] })).toBe(true);
    const relayed = [t("lib-outbox.relayed_busy"), t("lib-outbox.relayed_plugin")];
    expect(vi.mocked(toast).mock.calls.filter(([text]) => relayed.includes(String(text)))).toEqual(key ? [[t(key), "info"]] : []);
  });
});

describe("ChatView message context availability", () => {
  // Forward (#3899) goes from any chat, Persona's included, even one that can't send here
  it.each([
    [false, true, true, true],
    [true, true, true, true],
    [false, false, true, false],
  ])("uses the chat's actual send capability (main=%s, send=%s)", (main, send, forward, context) => {
    captured.main = main;
    captured.items = [{ id: "reply#0", seq: 1, kind: "text", role: "assistant", text: "A reply" }];
    if (!send) {
      captured.session.source_kind = "codex_history";
      captured.session.capabilities = { read: true };
    }
    const html = renderToStaticMarkup(<ChatView mid="hub" sid="c1" />);
    expect(html.includes('aria-label="转发"')).toBe(forward);
    expect(html.includes('aria-label="交给 Persona"')).toBe(false);
    expect(html.includes('aria-label="作为上下文"')).toBe(context);
  });
});

// #5314: a message of yours on its way draws the turn it answers finished for a moment (the live line steps aside):
// its last words get no reply bar until the chat's work is over, so the bar does not come and go.
describe("the reply bar while a message is sent", () => {
  it("is held back on the last exchange while the chat is at work, and there once it is idle", () => {
    captured.items = [
      { id: "u1#0", seq: 1, kind: "text", role: "user", text: "Look at it" },
      { id: "a2#0", seq: 2, kind: "text", role: "assistant", text: "It is fine." },
    ];
    expect(renderToStaticMarkup(<ChatView mid="hub" sid="c1" />)).toContain("data-reply-bar");
    captured.outbox = { [outboxKey("hub", "c1")]: [{ id: "m1", text: "And the tests?", images: [], at: Date.now(), state: "sending" }] };
    const html = renderToStaticMarkup(<ChatView mid="hub" sid="c1" />);
    expect(html).toContain("It is fine.");
    expect(html).not.toContain("data-reply-bar");
  });
});

describe("Agent context usage", () => {
  it("renders nothing below the composer (no folder, context usage meter, or CLI/runtime label)", async () => {
    async function render() {
      const stream = await renderToReadableStream(<ChatView mid="hub" sid="c1" />);
      await stream.allReady;
      return new Response(stream).text();
    }
    const was = captured.session;
    try {
      captured.session = { ...was, agent: "claude", context_tokens: 78000, context_window: 200000 };
      const html = await render();
      const header = html.slice(html.indexOf("<header"), html.indexOf("</header>"));
      expect(header).not.toContain("上下文 39%");
      expect(html).not.toContain("data-composer-usage");
      expect(html).not.toContain("data-composer-source");
      expect(html).not.toContain('aria-valuenow="39"');
    } finally {
      captured.session = was;
    }
  });

  it("omits the status line below the composer in the main conversation as well", async () => {
    captured.main = true;
    async function renderAssistant() {
      const stream = await renderToReadableStream(<ChatView mid="hub" sid="c1" />);
      await stream.allReady;
      return new Response(stream).text();
    }
    const wasSession = captured.session;
    const wasItems = captured.items;
    try {
      captured.session = { ...wasSession, assistant: true, context_tokens: 50_000, context_window: 200_000 };
      captured.items = [{ id: "a1", seq: 1, role: "assistant", kind: "text", usage: [{ in: 2000, out: 1000 }] }];
      const html = await renderAssistant();
      expect(html).not.toContain("data-composer-usage");
      expect(html).not.toContain("data-composer-source");
    } finally {
      captured.session = wasSession;
      captured.items = wasItems;
    }
  });
});

describe("links in the chat", () => {
  it("open what they open as the chat's manager (docs/assistant/managers.md \"Grouping\")", () => {
    const was = captured.session;
    try {
      captured.session = { ...was, manager: "m-2" };
      renderToStaticMarkup(<ChatView mid="hub" sid="c1" />);
      expect(captured.linkManager).toBe("m-2");
      captured.session = { ...was, manager: undefined };
      captured.main = true;
      renderToStaticMarkup(<ChatView mid="hub" sid="c1" />);
      expect(captured.linkManager).toBeUndefined();
    } finally {
      captured.session = was;
    }
  });
});

it.each(["main conversation", "Agent chat"])("keeps a loaded %s on screen without a notice while its refresh fails", (kind) => {
  captured.main = kind === "main conversation";
  captured.items = [{ id: "kept", seq: 1, role: "assistant", kind: "text", text: "Kept reply" }];
  captured.error = "Unavailable";
  const html = renderToStaticMarkup(<ChatView mid="hub" sid="c1" mainCache={captured.main ? { scope: "test-scope" } : undefined} />);
  expect(html).toContain("Kept reply");
  expect(html).not.toContain("Unavailable");
  expect(html).not.toContain(t("chat-chatview.retry"));
});

it("says why nothing is loaded, with Retry", () => {
  captured.items = [];
  captured.error = "Unavailable";
  const html = renderToStaticMarkup(<ChatView mid="hub" sid="c1" />);
  expect(html).toContain("Unavailable");
  expect(html).toContain(t("chat-chatview.retry"));
});

describe("ChatView opening line over an empty chat (#2450)", () => {
  const opening = t("chat-chatview.started_in", { project: "code" });
  const markup = () => renderToStaticMarkup(<ChatView mid="hub" sid="c1" />);

  it("shows where the chat started once an empty first page has loaded", () => {
    expect(markup()).toContain(opening);
  });

  it("stays away while the first page is loading or failed to load", () => {
    captured.loading = true;
    expect(markup()).not.toContain(opening);
    captured.loading = false;
    captured.error = "boom";
    expect(markup()).not.toContain(opening);
  });

  it("stays away when the chat could not start", () => {
    captured.session.start_error = "no such folder";
    try {
      expect(markup()).not.toContain(opening);
    } finally {
      delete captured.session.start_error;
    }
  });

  it("stays away under the notice that the hub has no details for the chat, which says it alone", () => {
    captured.noDetails = t("runtime-session.metadata_unavailable");
    captured.error = "Not here either";
    try {
      const html = markup();
      expect(html).not.toContain("Not here either");
      expect(html.split(t("chat-chatview.retry"))).toHaveLength(2); // one Retry
      expect(html).toContain("role=\"alert\"");
      expect(html).not.toContain(t("chat-chatview.chat_start"));
      expect(html).not.toContain(opening);
    } finally {
      captured.noDetails = "";
    }
  });
});

describe("ChatView of a conversation that is not found", () => {
  it("draws no message box under it: the notice and its ways on are all there is", () => {
    captured.gone = true;
    try {
      const html = renderToStaticMarkup(<ChatView mid="hub" sid="c1" />);
      expect(html).toContain(t("chat-chatview.not_found_title"));
      expect(html).not.toContain('data-testid="composer"');
    } finally {
      captured.gone = false;
    }
    expect(renderToStaticMarkup(<ChatView mid="hub" sid="c1" />)).toContain('data-testid="composer"');
  });
});
