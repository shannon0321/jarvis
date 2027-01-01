// @vitest-environment jsdom
import { act, type ComponentProps } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { loadPages } from "../../lib/lazy-page";
import { onModelPicker } from "../../lib/model-switch";
import { onPermissionPicker } from "../../lib/permissions-command";
import { Composer, type Outgoing } from "./Composer";
import { t } from "../../i18n";
import { getState, markConversationDeleted, reset } from "../../lib/store";
import { getQuotes, sendDraft, setQuotes, storeDraft } from "../../lib/drafts";
import { addContext, getContexts, newContext } from "../../lib/links";
import { keepFailed, keepOutgoing } from "../../lib/outbox";
import { HISTORY_PREFIX, readHistory, recordSent } from "../../lib/send-history";
import { skillDraft } from "../../lib/skill-mentions";
import { beginMessageSend } from "../../lib/message-send";
import { setToken } from "../../lib/api";
import { isolateBlock } from "../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const deletionStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => { (globalThis as unknown as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;
deletionStubs.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} }); });
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Keyboard sending must not depend on a browser's sometimes-wrong precise-pointer media query (#8249).
describe("keyboard", () => {
  isolateBlock();

  afterEach(() => { mediaStub.use = mediaStub.none; });

  let fine = false;

  let phone = false;

  let host: HTMLDivElement;

  let root: Root;

  const cleanups: (() => void)[] = [];

  beforeAll(async () => {
    Element.prototype.scrollIntoView ??= () => {};
    await loadPages();
  });

  beforeEach(() => {
    fine = phone = false;
    localStorage.clear();
    (mediaStub.use = (query: string) => ({
      media: query,
      get matches() { return query.includes("max-width: 767px") ? phone : query.includes("fine") && fine; },
      addEventListener() {},
      removeEventListener() {},
    }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    cleanups.splice(0).forEach((off) => off());
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  const mount = (props: Partial<ComponentProps<typeof Composer>> = {}) =>
    act(() => root.render(<Composer draftKey="keyboard" placeholder="" onSend={async () => true} {...props} />));

  const box = () => host.querySelector<HTMLTextAreaElement>("textarea")!;

  const valueSetter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!;

  const setValue = (el: HTMLTextAreaElement, value: string) => {
    valueSetter.call(el, value);
    el.setSelectionRange(value.length, value.length);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  };

  const type = (value: string) => act(async () => setValue(box(), value));

  const press = async (extra: KeyboardEventInit = {}) => {
    const event = new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true, ...extra });
    await act(async () => {
      box().dispatchEvent(event);
    });
    return event;
  };

  const plainEnter = async () => {
    const el = box();
    const allowed = await press();
    if (!allowed.defaultPrevented) {
      // jsdom has no native textarea default action; carry out the newline the browser would insert.
      const start = el.selectionStart, end = el.selectionEnd;
      await act(async () => {
        setValue(el, `${el.value.slice(0, start)}\n${el.value.slice(end)}`);
        el.setSelectionRange(start + 1, start + 1);
      });
    }
    return allowed;
  };

  const rowReady = async (selector: string) => {
    await act(async () => vi.dynamicImportSettled());
    expect(host.querySelector(selector)).not.toBeNull();
  };

  it("one chat in two tabs has one draft: what the other tab types or sends shows here, and keys not yet saved stay", async () => {
    vi.useFakeTimers();
    cleanups.push(() => vi.useRealTimers());
    const key = "draft:keyboard";
    const other = (value: string | null) => act(async () => {
      if (value === null) localStorage.removeItem(key); else localStorage.setItem(key, value);
      window.dispatchEvent(new StorageEvent("storage", { key, newValue: value, storageArea: localStorage }));
    });
    mount();
    await other("half a thought");
    expect(box().value).toBe("half a thought");
    // sent there: it is emptied, then removed
    await other("");
    await other(null);
    expect(box().value).toBe("");
    // dropped there to make room: these words stay
    await type("mine");
    await act(async () => { await vi.advanceTimersByTimeAsync(300); });
    await other(null);
    expect(box().value).toBe("mine");
    await type("mine, and more");
    await other("theirs");
    expect(box().value).toBe("mine, and more");
  });

  const pickers = () => {
    const model = vi.fn(), permissions = vi.fn();
    cleanups.push(onModelPicker("keyboard", model), onPermissionPicker("keyboard", permissions));
    return { model, permissions };
  };

  describe("composer keyboard sending", () => {
    it("sends on the first Ctrl+Enter with a selectable slash row open", async () => {
      const onSend = vi.fn(async (_m: Outgoing) => true);
      mount({ commands: [{ word: "/compact", desc: "Compact", text: "/compact" }], onSend });
      await type("/compact");
      await rowReady("[data-slash-palette] [role=option]");
      expect((await press({ ctrlKey: true })).defaultPrevented).toBe(true);
      expect(onSend.mock.calls.map(([message]) => message.text)).toEqual(["/compact"]);
      expect(box().value).toBe("");
    });

    it("sends on the first Cmd+Enter with a selectable mention row open", async () => {
      const onSend = vi.fn(async (_m: Outgoing) => true);
      mount({ mention: { files: () => ["/code/app/lib/links.ts"] }, onSend });
      act(() => box().focus());
      await type("see @links");
      await rowReady('[data-composer-panel="at"] [role=option]');
      expect((await press({ metaKey: true })).defaultPrevented).toBe(true);
      expect(onSend.mock.calls.map(([message]) => message.text)).toEqual(["see @links"]);
      expect(box().value).toBe("");
    });

    it("gives the existing blocked nudge on Mod+Enter, once per fresh press", async () => {
      const onNudge = vi.fn(), onSend = vi.fn(async (_m: Outgoing) => true);
      mount({ blocked: { label: "Finish setup", onNudge }, onSend });
      await type("keep me");
      expect((await press({ ctrlKey: true })).defaultPrevented).toBe(true);
      expect(host.querySelector('[data-testid="composer-nudge"]')).not.toBeNull();
      expect(box().value).toBe("keep me");
      await press({ ctrlKey: true, repeat: true });
      expect(onNudge).toHaveBeenCalledTimes(1);
      expect(onSend).not.toHaveBeenCalled();
    });

    it("sends nothing during IME composition, including keyCode 229", async () => {
      const onSend = vi.fn(async (_m: Outgoing) => true);
      mount({ onSend });
      await type("ime draft");
      for (const extra of [
        { ctrlKey: true, isComposing: true },
        { metaKey: true, keyCode: 229 },
        { isComposing: true },
        { keyCode: 229 },
      ]) {
        expect((await press(extra)).defaultPrevented).toBe(false);
      }
      expect(box().value).toBe("ime draft");
      expect(onSend).not.toHaveBeenCalled();
    });

    it("does not swallow Mod+Alt+Enter or Mod+Shift+Enter before the window shortcut dispatcher, even with a slash palette", async () => {
      const onSend = vi.fn(async (_m: Outgoing) => true);
      mount({ commands: [{ word: "/compact", desc: "Compact", text: "/compact" }], onSend });
      const seen: KeyboardEvent[] = [];
      const listener = (event: KeyboardEvent) => seen.push(event);
      window.addEventListener("keydown", listener);
      try {
        await type("draft");
        expect((await press({ ctrlKey: true, altKey: true })).defaultPrevented).toBe(false);
        expect((await press({ metaKey: true, shiftKey: true })).defaultPrevented).toBe(false);
        await type("/compact");
        await rowReady("[data-slash-palette] [role=option]");
        expect((await press({ metaKey: true, altKey: true })).defaultPrevented).toBe(false);
        expect((await press({ ctrlKey: true, shiftKey: true })).defaultPrevented).toBe(false);
      } finally {
        window.removeEventListener("keydown", listener);
      }
      expect(seen).toHaveLength(4);
      expect(box().value).toBe("/compact");
      expect(onSend).not.toHaveBeenCalled();
    });

    it("sends once on a desktop as the agent starts work and waits for a card", async () => {
      fine = true;
      const onSend = vi.fn(async (_m: Outgoing) => true);
      mount({ onSend });
      await type("first");
      await press();
      mount({ working: true, onSend });
      await type("second");
      await press({ ctrlKey: true });
      mount({ needsYou: true, onSend });
      await type("third");
      await press({ metaKey: true });
      expect(onSend.mock.calls.map(([message]) => message)).toEqual([
        { text: "first", images: [] }, { text: "second", images: [] }, { text: "third", images: [] },
      ]);
    });

    it("leaves a refused follow-up available in the composer", async () => {
      mount({ working: true, onSend: async () => false });
      await type("follow-up");
      await press({ ctrlKey: true });
      expect(box().value).toBe("follow-up");
    });
  });

  describe("picker commands from the send button", () => {
    const send = () => act(async () => host.querySelector<HTMLButtonElement>('[data-testid="composer-send"]')!.click());

    it("opens the picker for a completed command and sends a command with arguments", async () => {
      fine = true;
      const onSend = vi.fn(async (_m: Outgoing) => true);
      const { model, permissions } = pickers();
      mount({ onSend });
      await type("/model ");
      await send();
      expect(model).toHaveBeenCalledTimes(1);
      expect(permissions).not.toHaveBeenCalled();
      expect(onSend).not.toHaveBeenCalled();
      expect(box().value).toBe("");

      await type("/model opus");
      await send();
      expect(model).toHaveBeenCalledTimes(1);
      expect(onSend.mock.calls.map(([m]) => m.text)).toEqual(["/model opus"]);
    });

    it("opens permissions on touch even though the return key inserts a newline", async () => {
      const onSend = vi.fn(async () => true);
      const { model, permissions } = pickers();
      mount({ onSend });
      await type("/permissions");
      await send();
      expect(permissions).toHaveBeenCalledTimes(1);
      expect(model).not.toHaveBeenCalled();
      expect(onSend).not.toHaveBeenCalled();
      expect(box().value).toBe("");
    });

    it("sends the words as typed when the chat has no pickers", async () => {
      const onSend = vi.fn(async (_m: Outgoing) => true);
      mount({ onSend });
      await type("/model");
      await send();
      await type("/permissions");
      await send();
      expect(onSend.mock.calls.map(([m]) => m.text)).toEqual(["/model", "/permissions"]);
    });

    it("opens the model picker from the phone editor and closes the editor", async () => {
      phone = true;
      vi.spyOn(HTMLTextAreaElement.prototype, "scrollHeight", "get").mockReturnValue(9 * 24);
      const editor = () => document.querySelector<HTMLElement>('[data-testid="composer-expanded"]');
      const onSend = vi.fn(async () => true);
      const { model } = pickers();
      mount({ onSend });
      await type("step 步骤\n".repeat(9));
      await act(async () => host.querySelector<HTMLButtonElement>('[data-testid="composer-expand"]')!.click());
      expect(editor()).not.toBeNull();
      expect(editor()!.querySelector("textarea")!.lang).toBe("zh-Hans");
      act(() => setValue(editor()!.querySelector("textarea")!, "/model"));
      expect(editor()!.querySelector("textarea")!.lang).toBe("");
      await act(async () => editor()!.querySelector<HTMLButtonElement>('[data-testid="composer-expanded-send"]')!.click());
      expect(model).toHaveBeenCalledTimes(1);
      expect(onSend).not.toHaveBeenCalled();
      expect(editor()).toBeNull();
      expect(box().value).toBe("");
    });
  });

  it("keeps plain Enter as a newline, sends Ctrl/Cmd+Enter and the command pickers, then promotes Enter after a mouse", async () => {
    const onSend = vi.fn(async (_m: Outgoing) => true);
    mount({ onSend });
    await type("first");
    await plainEnter();
    expect(box().value).toBe("first\n");
    expect(onSend).not.toHaveBeenCalled();

    await type("from ctrl");
    expect((await press({ ctrlKey: true })).defaultPrevented).toBe(true);
    await type("from cmd");
    expect((await press({ metaKey: true })).defaultPrevented).toBe(true);

    const { model, permissions } = pickers();
    await type("/model");
    await press({ ctrlKey: true });
    expect(model).toHaveBeenCalledTimes(1);
    expect(onSend).toHaveBeenCalledTimes(2);
    await type("/permissions");
    await press({ metaKey: true });
    expect(permissions).toHaveBeenCalledTimes(1);
    expect(onSend).toHaveBeenCalledTimes(2);

    act(() => window.dispatchEvent(new PointerEvent("pointermove", { pointerType: "mouse", bubbles: true })));
    await type("after mouse");
    expect((await plainEnter()).defaultPrevented).toBe(true);
    expect(onSend.mock.calls.map(([message]) => message.text)).toEqual(["from ctrl", "from cmd", "after mouse"]);
  });
});

describe("deletion", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = deletionStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  let root: Root, host: HTMLDivElement;

  const key = "delete-draft-hub/chat";

  const typed = (text: string) => act(() => {
    const el = host.querySelector("textarea")!;
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, text);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });

  const mount = (onSend: () => Promise<boolean> = async () => true) => act(() => root.render(<Composer draftKey={key} placeholder="" onSend={onSend} />));

  const empty = () => {
    expect(localStorage.getItem(`draft:${key}`)).toBeNull();
    expect(localStorage.getItem(`quote:${key}`)).toBeNull();
    expect(getQuotes(key).list).toEqual([]);
    expect(getContexts(key)).toEqual([]);
    expect(getState().outbox[key]).toBeUndefined();
    expect(Object.keys(localStorage).some((k) => k.startsWith(`outbox-msg:${key}/`))).toBe(false);
  };

  beforeEach(() => {
    reset(); localStorage.clear(); setToken("deletion-test-owner");
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  });

  afterEach(() => { act(() => root.unmount()); host.remove(); reset(); vi.useRealTimers(); });

  it("does not persist pending typing or selected skills after deletion, unmount and the draft debounce", async () => {
    mount(); typed("Private unsaved words");
    act(() => { setQuotes(key, [{ id: "quote-private", text: "Private quote" }]); addContext(key, newContext("context", "Private context", "", "Private context text")); addContext(key, { ...newContext("skill", "Private selected skill", "", "Private skill metadata"), attrs: { ref: "opaque-private-skill" } }); });
    act(() => markConversationDeleted("delete-draft-hub", "chat"));
    act(() => root.render(null));
    await act(async () => vi.advanceTimersByTimeAsync(300));
    empty();
  });

  it("does not restore text, quotes, selected skills, contexts or outbox after a late send failure", async () => {
    let finish!: (ok: boolean) => void;
    mount(() => new Promise<boolean>((resolve) => { finish = resolve; }));
    typed("Private failed send");
    act(() => { setQuotes(key, [{ id: "quote-private", text: "Private quote" }]); addContext(key, newContext("context", "Private context", "", "Private context text")); addContext(key, { ...newContext("skill", "Private selected skill", "", "Private skill metadata"), attrs: { ref: "opaque-private-skill" } }); });
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    act(() => markConversationDeleted("delete-draft-hub", "chat"));
    act(() => root.render(null));
    await act(async () => finish(false));
    keepFailed("delete-draft-hub", "chat", { id: "late", text: "Private failed send", images: [], at: 1 }, new Error("late failure"));
    keepOutgoing(key, { id: "late2", text: "Private late save", images: [], at: 2 });
    storeDraft(key, "late draft"); setQuotes(key, [{ id: "quote-late", text: "late quote" }]); sendDraft(key, { type: "unsent", text: "late event" });
    await act(async () => vi.advanceTimersByTimeAsync(300));
    empty();
  });

  it.each(["reset", "credential"])("fences pending draft saves from a previous %s scope and allows new drafts", async (kind) => {
    mount(); typed("Old account words");
    act(() => { if (kind === "reset") reset(); else setToken("replacement-owner"); });
    act(() => root.render(null));
    await act(async () => vi.advanceTimersByTimeAsync(300));
    expect(localStorage.getItem(`draft:${key}`)).toBeNull();
    mount(); typed("New account draft"); act(() => root.render(null));
    expect(localStorage.getItem(`draft:${key}`)).toBe("New account draft");
  });

  it("does not restore a rejected send into a replacement account", async () => {
    let finish!: (ok: boolean) => void;
    mount(() => new Promise<boolean>((resolve) => { finish = resolve; })); typed("Old account send");
    act(() => addContext(key, { ...newContext("skill", "Private skill", "", "Private metadata"), attrs: { ref: "opaque-private-skill" } }));
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    act(() => { reset(); setToken("replacement-owner"); root.render(null); });
    await act(async () => finish(false));
    await act(async () => vi.advanceTimersByTimeAsync(300));
    expect(localStorage.getItem(`draft:${key}`)).toBeNull();
    expect(getContexts(key)).toEqual([]);
  });

  it("retires an outstanding message request before its late HTTP response", () => {
    const request = beginMessageSend("delete-draft-hub", "chat", "pending-send", "Private request");
    expect(request.current()).toBe(true);
    markConversationDeleted("delete-draft-hub", "chat");
    expect(request.current()).toBe(false);
    request.finish("failed");
    empty();
  });

  it("removes sent history and selected skill references and rejects late history writes", () => {
    const text = skillDraft([{ ...newContext("skill", "Private skill", "", "Private metadata"), attrs: { ref: "opaque-private-skill" } }], "Private sent message");
    recordSent(key, text);
    expect(readHistory(key)).toHaveLength(1);
    markConversationDeleted("delete-draft-hub", "chat");
    expect(localStorage.getItem(HISTORY_PREFIX + key)).toBeNull();
    expect(readHistory(key)).toEqual([]);
    recordSent(key, text);
    expect(localStorage.getItem(HISTORY_PREFIX + key)).toBeNull();
    expect(readHistory(key)).toEqual([]);
  });

  it("does not record a late successful skill send after deletion", async () => {
    let finish!: (ok: boolean) => void;
    mount(() => new Promise<boolean>((resolve) => { finish = resolve; })); typed("Private sent message");
    act(() => addContext(key, { ...newContext("skill", "Private skill", "", "Private metadata"), attrs: { ref: "opaque-private-skill" } }));
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    act(() => { markConversationDeleted("delete-draft-hub", "chat"); root.render(null); });
    await act(async () => finish(true));
    expect(readHistory(key)).toEqual([]);
    expect(localStorage.getItem(HISTORY_PREFIX + key)).toBeNull();
  });
});
