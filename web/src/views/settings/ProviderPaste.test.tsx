// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { type EditDraft, noteText, type PasteDraft, type PasteResult } from "../../lib/provider-paste";
import { importBrings, importLeftOut } from "../../lib/providers";
import { resetReadiness } from "../../lib/readiness";
import { getState } from "../../lib/store";
import { ProviderWizard } from "./ProviderWizard";
import { isolateBlock } from "../../test-support/shared-suite";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// "Paste a configuration" in Settings › Model providers › Add (#5193) through the wizard and its real HTTP client: the
// text is read by itself once it stops changing and at once on a paste, an answer for an older text is dropped, a draft
// fills in the gateway's steps (nothing saved before Save), several are chosen among, a draft on a stored address opens
// that provider with its models or its key, the notes are said in words, and an older hub or a failure keeps the text.
describe("basics", () => {
  isolateBlock();

  type Call = { method: string; path: string; body?: Record<string, unknown> };

  const GW: PasteDraft = {
    label: "kimi, kimi_fast",
    aliases: ["kimi", "kimi_fast"],
    provider: {
      kind: "launcher", agent: "claude", api: "messages", name: "kimi", base_url: "https://gw.example.com", auth: "bearer", api_key: "sk-example-gw",
      model: "example-5", models: [{ id: "example-5" }, { id: "example-5-air" }], opus_model: "example-5", env: "DISABLE_TELEMETRY=1", headers: "X-Team: blue",
    },
    env_names: ["DISABLE_TELEMETRY"],
    skipped_env: [{ name: "RELAY_TOKEN", reason: "credential" }],
    skipped_headers: [{ name: "anthropic-version", reason: "protocol" }],
  };

  const RELAY: PasteDraft = { provider: { kind: "api", api: "responses", base_url: "https://relay.example.org/v1", api_key: "sk-example-relay", model: "example-r" } };

  const answer = (drafts: PasteDraft[], notes: PasteResult["notes"] = [], format: PasteResult["format"] = "shell"): PasteResult => ({ format, drafts, notes });

  let calls: Call[];

  let parse: (text: string) => Response | Promise<Response>;

  let edits: [string, EditDraft][];

  let host: HTMLDivElement;

  let root: Root;

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };

  const advance = async (ms: number) => { await act(async () => { await vi.advanceTimersByTimeAsync(ms); }); await flush(); };

  const text = () => document.body.textContent ?? "";

  const buttons = () => [...document.body.querySelectorAll("button")];

  const button = (label: string) => {
    const found = buttons().find((b) => b.textContent?.trim() === label);
    expect(found, label).toBeDefined();
    return found!;
  };

  const pasteRow = () => buttons().find((b) => b.textContent?.startsWith(t("settings-providerwizard.paste_title")));

  const box = () => document.body.querySelector<HTMLTextAreaElement>("textarea")!;

  const parses = () => calls.filter((c) => c.path.endsWith("/launchers/import/parse"));

  const saves = () => calls.filter((c) => (c.method === "POST" && c.path.endsWith("/api/v1/launchers")) || c.method === "PUT");

  const continueButton = () => button(t("settings-providerwizard.paste_continue"));

  /** Types into the box (`paste`: the edit is a paste). */
  function enter(value: string, paste = false) {
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), value);
      box().dispatchEvent(paste ? new InputEvent("input", { bubbles: true, inputType: "insertFromPaste" }) : new Event("input", { bubbles: true }));
    });
  }

  const click = async (el: Element) => { act(() => (el as HTMLElement).click()); await flush(); };

  async function openPaste(features = ["builtin_presets", "launcher_auto_name", "launcher_import_parse"]) {
    Object.assign(getState(), { features });
    act(() => root.render(<ProviderWizard existing="new" onClose={() => {}} onSaved={() => {}} onEditWith={(name, d) => edits.push([name, d])} />));
    await flush();
    if (features.includes("launcher_import_parse")) await click(pasteRow()!);
  }

  /** Pastes `value` and lets the answer come in. */
  async function pasteText(value: string) {
    enter(value, true);
    await flush();
  }

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    calls = [];
    edits = [];
    parse = () => json(answer([GW]));
    resetReadiness();
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL, init?: RequestInit) => {
      const call = { method: init?.method ?? "GET", path: String(url).split("?")[0]!, body: init?.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(call);
      if (call.path.endsWith("/assistant/readiness")) return Promise.resolve(json({ error: "not found" }, 404));
      if (call.path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (call.path.endsWith("/launchers/import/parse")) return Promise.resolve(parse(String(call.body?.text)));
      if (call.path.endsWith("/launchers/discover")) return Promise.resolve(json({ models: [] }));
      if (call.path.endsWith("/launchers/test")) return Promise.resolve(json({ ok: true, ms: 90, model: "example-5" }));
      if (call.path.endsWith("/launchers") && call.method === "POST") return Promise.resolve(json({ launcher: { name: "kimi" } }));
      return Promise.resolve(json({}));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("paste a configuration", () => {
    it("is offered only by a hub that reads pasted settings", async () => {
      await openPaste(["builtin_presets", "launcher_auto_name"]);
      expect(pasteRow()).toBeUndefined();
      act(() => root.unmount());
      root = createRoot(host);
      await openPaste();
      expect(box()).not.toBeNull();
      expect(button(t("settings-providerwizard.paste_continue")).disabled).toBe(true);
    });

    it("reads the text once it stops changing, and a paste at once", async () => {
      await openPaste();
      enter("export ANTHROPIC_BASE_URL=https://gw.example.com");
      await advance(500);
      enter("export ANTHROPIC_BASE_URL=https://gw.example.com\nexport ANTHROPIC_MODEL=example-5");
      await advance(500);
      expect(parses()).toHaveLength(0);
      await advance(200);
      expect(parses().map((c) => c.body)).toEqual([{ text: "export ANTHROPIC_BASE_URL=https://gw.example.com\nexport ANTHROPIC_MODEL=example-5" }]);
      expect(text()).toContain(t("settings-providerpaste.format_shell"));

      await pasteText("alias kimi='claude'");
      expect(parses()).toHaveLength(2);
      expect(parses()[1]!.body).toEqual({ text: "alias kimi='claude'" });
      // an empty box asks nothing
      enter("");
      await advance(700);
      expect(parses()).toHaveLength(2);
    });

    it("drops an answer for a text that changed since", async () => {
      let release!: () => void;
      parse = (value) => value === "first" ? new Promise((r) => (release = () => r(json(answer([RELAY]))))) : json(answer([GW]));
      await openPaste();
      await pasteText("first");
      await pasteText("second");
      release();
      await flush();
      expect(parses()).toHaveLength(2);
      expect(text()).toContain("kimi, kimi_fast");
      expect(text()).not.toContain("relay.example.org");
    });

    it("fills in the gateway's steps from one draft, and saves nothing before Save", async () => {
      await openPaste();
      await pasteText("alias kimi=…");
      const card = document.body.querySelector("[data-paste-draft]")!.textContent;
      expect(card).toContain("kimi, kimi_fast");
      expect(card).toContain("gw.example.com");
      expect(card).toContain(t("lib-providers.model_count", { count: 2 }));
      expect(card).toContain("Bearer");
      expect(card).toContain(importBrings(GW));
      for (const l of importLeftOut(GW)) expect(card).toContain(l);
      expect(card).toContain(t("lib-provider-paste.headers_kept", { names: "X-Team", count: 1 }));
      expect(card).toContain(t("lib-provider-paste.headers_left_protocol", { names: "anthropic-version", count: 1 }));

      await click(continueButton());
      expect(document.body.querySelector<HTMLInputElement>('input[inputmode="url"]')!.value).toBe("https://gw.example.com");
      expect(document.body.querySelector<HTMLInputElement>('input[type="password"]')!.value).toBe("sk-example-gw");
      expect(document.body.querySelector('[aria-current="step"]')!.textContent).toContain(t("settings-providerwizard.step_connect"));
      // the Connect step's own check runs on what was pasted
      await advance(700);
      expect(calls.some((c) => c.path.endsWith("/launchers/discover"))).toBe(true);
      await click(button(t("settings-providerwizard.next")));
      const rows = [...document.body.querySelectorAll("li[data-model]")].map((li) => [li.getAttribute("data-model"), li.querySelector('[role="checkbox"]')!.getAttribute("aria-checked")]);
      expect(rows).toEqual([["example-5", "true"], ["example-5-air", "true"]]);
      expect(saves()).toEqual([]);

      await click(button(t("common.save")));
      expect(saves()).toHaveLength(1);
      expect(saves()[0]!.body).toMatchObject({
        name: "kimi", base_url: "https://gw.example.com", auth: "bearer", api_key: "sk-example-gw", model: "example-5",
        models: [{ id: "example-5" }, { id: "example-5-air" }], opus_model: "example-5", small_model: "example-5-air", env: "DISABLE_TELEMETRY=1", headers: "X-Team: blue",
      });
    });

    it("waits for a choice among several drafts, by click or arrow keys", async () => {
      parse = () => json(answer([GW, RELAY]));
      await openPaste();
      await pasteText("two");
      expect(text()).toContain(t("settings-providerpaste.several", { count: 2 }));
      expect(continueButton().disabled).toBe(true);
      const group = document.body.querySelector(`[role="radiogroup"][aria-label="${t("settings-providerpaste.drafts_label")}"]`)!;
      const radio = (i: number) => group.querySelector<HTMLElement>(`[data-draft="${i}"]`)!;
      expect(radio(0).tabIndex).toBe(0);
      act(() => group.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true })));
      await flush();
      expect(radio(0).getAttribute("aria-checked")).toBe("true");
      act(() => group.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true })));
      await flush();
      expect(radio(1).getAttribute("aria-checked")).toBe("true");
      expect(document.activeElement).toBe(radio(1));
      // a direct API says so, and has no sign-in method to pick
      expect(radio(1).textContent).toContain(t("settings-providerwizard.direct_api"));
      expect(radio(1).textContent).not.toContain("Bearer");
      await click(radio(0));
      await click(radio(1));
      await click(continueButton());
      expect(document.body.querySelector<HTMLInputElement>('input[inputmode="url"]')!.value).toBe("https://relay.example.org/v1");
    });

    it("adds the models to a stored provider with the same key, in its edit wizard", async () => {
      parse = () => json(answer([{ ...GW, matches: [{ name: "gw_full", display_name: "Team gateway", same_key: true }] }]));
      await openPaste();
      await pasteText("same key");
      expect(text()).toContain(t("settings-providerpaste.matched", { count: 1 }));
      const merge = buttons().find((b) => b.getAttribute("data-choice") === "0")!;
      expect(merge.textContent).toContain(t("settings-providerpaste.merge", { name: "Team gateway" }));
      expect(merge.getAttribute("aria-checked")).toBe("true");
      await click(continueButton());
      expect(edits).toEqual([["gw_full", { step: "models", models: [{ id: "example-5" }, { id: "example-5-air" }] }]]);
      expect(saves()).toEqual([]);
    });

    it("replaces a stored provider's key when the key differs, if asked", async () => {
      parse = () => json(answer([{ ...GW, matches: [{ name: "gw_other", display_name: "Other gateway", same_key: false }] }]));
      await openPaste();
      await pasteText("other key");
      const option = (i: number) => buttons().find((b) => b.getAttribute("data-choice") === String(i))!;
      expect(option(0).textContent).toContain(t("settings-providerpaste.key", { name: "Other gateway" }));
      // another key: a new provider unless the user picks replacing
      expect(option(1).getAttribute("aria-checked")).toBe("true");
      await click(option(0));
      await click(continueButton());
      expect(edits).toEqual([["gw_other", { step: "connect", api_key: "sk-example-gw" }]]);
    });

    it("says in words why parts were not used, and when nothing can be added", async () => {
      const notes = [{ code: "line_unused", line: 3 }, { code: "not_claude", name: "ll" }];
      parse = () => json(answer([{ ...GW, notes: [{ code: "curl_option", name: "-u" }] }], notes));
      await openPaste();
      await pasteText("with notes");
      for (const n of notes) expect(text()).toContain(noteText(n));
      expect(document.body.querySelector("[data-paste-draft]")!.textContent).toContain(noteText({ code: "curl_option", name: "-u" }));

      parse = () => json(answer([], [{ code: "unrecognized" }], ""));
      await pasteText("hello");
      expect(text()).toContain(t("settings-providerpaste.nothing"));
      expect(text()).toContain(t("lib-provider-paste.unrecognized"));
      expect(continueButton().disabled).toBe(true);
    });

    it("says an older hub needs updating, and keeps what was pasted", async () => {
      parse = () => json({ error: "not found" }, 404);
      await openPaste();
      await pasteText("alias kimi=…");
      expect(document.body.querySelector('[role="alert"]')!.textContent).toBe(t("settings-providerpaste.hub_old"));
      expect(box().value).toBe("alias kimi=…");
      expect(buttons().some((b) => b.textContent === t("settings-providerwizard.retry"))).toBe(false);
    });

    it("keeps the text on a failure and reads it again on Retry", async () => {
      parse = () => json({ error: "boom" }, 500);
      await openPaste();
      await pasteText("alias kimi=…");
      expect(document.body.querySelector('[role="alert"]')!.textContent).toContain(t("settings-providerpaste.read_failed", { error: "boom" }).slice(0, 4));
      expect(box().value).toBe("alias kimi=…");
      parse = () => json(answer([GW]));
      await click(button(t("settings-providerwizard.retry")));
      expect(parses()).toHaveLength(2);
      expect(document.body.querySelector('[role="alert"]')).toBeNull();
      expect(continueButton().disabled).toBe(false);
    });

    it("goes back to the list with Back, and finds the paste as it was coming back, without reading it again", async () => {
      await openPaste();
      await pasteText("alias kimi=…");
      await click(button(t("settings-providerwizard.back")));
      expect(document.body.querySelector("textarea")).toBeNull();
      expect(text()).toContain(t("settings-providerwizard.custom"));
      await click(pasteRow()!);
      expect(box().value).toBe("alias kimi=…");
      await click(continueButton());
      // from "Connect", the first step is the paste again
      await click([...document.body.querySelectorAll("ol button")].find((b) => b.textContent?.includes(t("settings-providerwizard.step_pick")))!);
      expect(box().value).toBe("alias kimi=…");
      expect(document.body.querySelector("[data-paste-draft]")).not.toBeNull();
      await advance(700);
      expect(parses()).toHaveLength(1);
    });

    it("starts the custom gateway picked by hand from an empty form, and the paste's Continue fills it again", async () => {
      const url = () => document.body.querySelector<HTMLInputElement>('input[inputmode="url"]')!.value;
      const toPick = () => click([...document.body.querySelectorAll("ol button")].find((b) => b.textContent?.includes(t("settings-providerwizard.step_pick")))!);
      await openPaste();
      await pasteText("alias kimi=…");
      await click(continueButton());
      expect(url()).toBe("https://gw.example.com");
      await toPick();
      await click(button(t("settings-providerwizard.back")));
      await click(buttons().find((b) => b.textContent?.startsWith(t("settings-providerwizard.custom")))!);
      expect(url()).toBe("");
      expect(document.body.querySelector<HTMLInputElement>('input[type="password"]')!.value).toBe("");
      // typed by hand, it stays when the gateway is picked again
      const field = document.body.querySelector<HTMLInputElement>('input[inputmode="url"]')!;
      act(() => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "https://typed.example.com");
        field.dispatchEvent(new Event("input", { bubbles: true }));
      });
      await toPick();
      await click(buttons().find((b) => b.textContent?.startsWith(t("settings-providerwizard.custom")))!);
      expect(url()).toBe("https://typed.example.com");
      await toPick();
      await click(pasteRow()!);
      await click(continueButton());
      expect(url()).toBe("https://gw.example.com");
    });

    it("names how a draft signs in only when it says", async () => {
      parse = () => json(answer([{ ...GW, provider: { ...GW.provider, auth: undefined, api_key: undefined } }]));
      await openPaste();
      await pasteText("{\"kind\":\"custom\"}");
      const card = document.body.querySelector("[data-paste-draft]")!.textContent;
      expect(card).not.toContain("Bearer");
      expect(card).not.toContain("x-api-key");
    });
  });
});

// Settings › Model providers › Add opened from a provider import link (#5420): the wizard starts on the paste view with
// the link in it, never shown; it is read at once, in one request whose body is the link alone; a draft goes on like a
// paste's; a refused link says so in link words; "Paste something else" leaves it for an empty box; and a hub that
// can't read links says so instead of being asked.
describe("link", () => {
  isolateBlock();

  const LINK = "https://persona.example.invalid/settings?tab=models#import=eyJraW5kIjoiY3VzdG9tIn0";

  const FEATURES = ["builtin_presets", "launcher_auto_name", "launcher_import_parse", "launcher_auth_auto", "launcher_import_link"];

  const GW: PasteDraft = {
    label: "Example Gateway",
    provider: { kind: "launcher", agent: "claude", api: "messages", display_name: "Example Gateway", base_url: "https://gateway.example.invalid", model: "example-sonnet", models: [{ id: "example-sonnet" }] },
  };

  const answer = (drafts: PasteDraft[], notes: PasteResult["notes"] = []): PasteResult => ({ format: "link", drafts, notes });

  type Call = { method: string; path: string; body?: Record<string, unknown> };

  let calls: Call[];

  let parse: () => Response | Promise<Response>;

  let host: HTMLDivElement;

  let root: Root;

  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };

  const text = () => document.body.textContent ?? "";

  const button = (label: string) => {
    const found = [...document.body.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
    expect(found, label).toBeDefined();
    return found!;
  };

  const parses = () => calls.filter((c) => c.path.endsWith("/launchers/import/parse"));

  const click = async (el: Element) => { act(() => (el as HTMLElement).click()); await flush(); };

  async function open(features = FEATURES, link: string | null = LINK) {
    Object.assign(getState(), { features });
    act(() => root.render(<ProviderWizard existing="new" link={link} onClose={() => {}} onSaved={() => {}} />));
    await flush();
  }

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    calls = [];
    parse = () => json(answer([GW]));
    resetReadiness();
    vi.stubGlobal("fetch", vi.fn((url: RequestInfo | URL, init?: RequestInit) => {
      const call = { method: init?.method ?? "GET", path: String(url).split("?")[0]!, body: init?.body ? JSON.parse(String(init.body)) : undefined };
      calls.push(call);
      if (call.path.endsWith("/assistant/readiness")) return Promise.resolve(json({ error: "not found" }, 404));
      if (call.path.endsWith("/launchers/presets")) return Promise.resolve(json({ presets: [] }));
      if (call.path.endsWith("/launchers/import/parse")) return Promise.resolve(parse());
      if (call.path.endsWith("/launchers/discover")) return Promise.resolve(json({ models: [] }));
      if (call.path.endsWith("/launchers/test")) return Promise.resolve(json({ ok: true, ms: 90, model: "example-sonnet" }));
      return Promise.resolve(json({}));
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.unstubAllGlobals();
    vi.useRealTimers();
    Object.assign(getState(), { features: [] });
  });

  describe("Add opened from an import link", () => {
    it("starts on the paste view, says where it came from, and never shows the link", async () => {
      await open();
      expect(document.body.querySelector("textarea")).toBeNull();
      expect(document.body.querySelector("[data-paste-link]")).not.toBeNull();
      expect(text()).toContain(t("settings-providerpaste.link_title"));
      expect(text()).toContain(t("settings-providerpaste.link_hint"));
      expect(document.body.innerHTML).not.toContain("eyJr");
      expect(document.body.innerHTML).not.toContain("persona.example.invalid");
    });

    it("reads it at once, in one request whose body is the link alone", async () => {
      await open();
      expect(parses()).toEqual([{ method: "POST", path: "/api/v1/launchers/import/parse", body: { text: LINK } }]);
      // the link's line says what it is: no "read as" line under it
      expect(text()).not.toContain(t("settings-providerpaste.format_link"));
      expect(text()).toContain("Example Gateway");
      // the draft goes on like a paste's: the gateway's form, nothing saved
      await click(button(t("settings-providerwizard.paste_continue")));
      expect((document.body.querySelector("input[placeholder]") as HTMLInputElement | null)?.value ?? "").not.toContain("eyJr");
      expect(calls.filter((c) => c.method === "POST" && c.path.endsWith("/api/v1/launchers"))).toHaveLength(0);
    });

    it("says the link is being read while it is", async () => {
      let release!: () => void;
      parse = () => new Promise((r) => (release = () => r(json(answer([GW])))));
      await open();
      expect(text()).toContain(t("settings-providerpaste.link_reading"));
      await act(async () => release());
      await flush();
      expect(text()).not.toContain(t("settings-providerpaste.link_reading"));
      expect(text()).toContain("Example Gateway");
    });

    it("says in link words when nothing in it can be added, and why", async () => {
      parse = () => json(answer([], [{ code: "link_field", name: "endpoints[0].extra" }]));
      await open();
      expect(text()).toContain(t("settings-providerpaste.link_nothing"));
      expect(text()).not.toContain(t("settings-providerpaste.nothing"));
      expect(text()).toContain(noteText({ code: "link_field", name: "endpoints[0].extra" }));
      expect(button(t("settings-providerwizard.paste_continue")).disabled).toBe(true);
    });

    it("leaves the link for an empty box with Paste something else", async () => {
      await open();
      await click(button(t("settings-providerpaste.link_paste_instead")));
      const box = document.body.querySelector("textarea");
      expect(box).not.toBeNull();
      expect(box!.value).toBe("");
      expect(document.body.querySelector("[data-paste-link]")).toBeNull();
      expect(text()).not.toContain("Example Gateway");
      await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
      expect(parses()).toHaveLength(1);
    });

    it("asks a hub that can't read links nothing, and says to update it", async () => {
      await open(FEATURES.filter((f) => f !== "launcher_import_link"));
      expect(parses()).toHaveLength(0);
      expect(text()).toContain(t("settings-providerpaste.link_hub_old"));
      expect(document.body.querySelector("textarea")).toBeNull();
    });

    it("says the same when an older hub has no parse route at all", async () => {
      parse = () => json({ error: "not found" }, 404);
      // the hub's features are not known yet: it is asked
      await open([]);
      expect(parses()).toHaveLength(1);
      expect(text()).toContain(t("settings-providerpaste.link_hub_old"));
    });

    it("drops what an unknown hub answered once its hello says it can't read links", async () => {
      await open([]);
      expect(text()).toContain("Example Gateway");
      Object.assign(getState(), { features: FEATURES.filter((f) => f !== "launcher_import_link") });
      act(() => root.render(<ProviderWizard existing="new" link={LINK} onClose={() => {}} onSaved={() => {}} />));
      await flush();
      expect(text()).not.toContain("Example Gateway");
      expect(text()).toContain(t("settings-providerpaste.link_hub_old"));
    });

    it("starts again on another link opened while it is open", async () => {
      await open();
      await click(button(t("settings-providerwizard.paste_continue")));
      const other = `${LINK}&v=1`;
      act(() => root.render(<ProviderWizard existing="new" link={other} onClose={() => {}} onSaved={() => {}} />));
      await flush();
      expect(document.body.querySelector("[data-paste-link]")).not.toBeNull();
      expect(parses().map((c) => c.body)).toEqual([{ text: LINK }, { text: other }]);
    });

    it("opens on the usual list without a link", async () => {
      await open(FEATURES, null);
      expect(document.body.querySelector("[data-paste-link]")).toBeNull();
      expect(parses()).toHaveLength(0);
      expect(text()).toContain(t("settings-providerwizard.paste_title"));
    });
  });

  describe("what a refused link says", () => {
    it("names where it is damaged, its version and its unknown field, and says when it is too long", () => {
      expect(noteText({ code: "link_invalid", name: "endpoints[0].baseUrl" })).toBe(t("lib-provider-paste.link_invalid_at", { name: "endpoints[0].baseUrl" }));
      expect(noteText({ code: "link_invalid" })).toBe(t("lib-provider-paste.link_invalid"));
      expect(noteText({ code: "link_version", name: "2" })).toBe(t("lib-provider-paste.link_version", { name: "2" }));
      expect(noteText({ code: "link_version" })).toBe(t("lib-provider-paste.link_version_unknown"));
      expect(noteText({ code: "link_too_long" })).toBe(t("lib-provider-paste.link_too_long"));
      expect(noteText({ code: "link_field", name: "extra" })).toBe(t("lib-provider-paste.link_field", { name: "extra" }));
      expect(noteText({ code: "link_field" })).toBe(t("lib-provider-paste.link_field_unknown"));
      for (const code of ["link_invalid", "link_version", "link_too_long", "link_field"]) expect(noteText({ code })).not.toBe(t("lib-provider-paste.other"));
    });

    it("says a cindy endpoint's own request path can't be set here", () => {
      expect(noteText({ code: "cindy_request_path" })).toBe(t("lib-provider-paste.cindy_request_path"));
      expect(noteText({ code: "cindy_request_path" })).not.toBe(t("lib-provider-paste.other"));
    });
  });
});
