// @vitest-environment jsdom
// The interface language as an account setting (lib/ui-language.ts): a browser following the account takes the hub's
// user language from the hello and the locale event, a language picked here waits for the hub to say it back, "this device
// only" keeps the browser's own, and every client_hello says which it is.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import samples from "../../../spec/fixtures/wire/ui_prefs.json";
import { languagePreference } from "../i18n";
import { connect, getState, reset } from "./store";
import { chooseAccountLanguage, helloLanguage, takeAccountLanguage } from "./ui-language";
import { setDeviceOnly, UI_LANGUAGE_FEATURE } from "./ui-prefs";

const FEATURES = [UI_LANGUAGE_FEATURE];

class FakeSocket {
  static OPEN = 1;
  static last: FakeSocket;
  readyState = 0;
  sent: Record<string, unknown>[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onclose: ((ev: { code: number }) => void) | null = null;
  constructor() {
    FakeSocket.last = this;
  }
  send(data: string) {
    this.sent.push(JSON.parse(data) as Record<string, unknown>);
  }
  close() {
    this.readyState = 3;
  }
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  push(msg: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }
}

beforeEach(() => {
  localStorage.clear();
  localStorage.setItem("persona.token", "test-token");
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
});

afterEach(() => {
  reset();
  vi.unstubAllGlobals();
});

describe("the account's language", () => {
  it("follows the hub's user language, from the hello and the locale event", () => {
    expect(takeAccountLanguage("en")).toBe("en");
    expect(languagePreference()).toBe("en"); // kept for the next page, which starts in it
    expect(takeAccountLanguage("en")).toBeNull(); // nothing more to do
    const pushed = samples.find((s) => s.name === "locale_event")!.input;
    localStorage.setItem("persona.language", "zh-Hans");
    expect(takeAccountLanguage(pushed.locale)).toBe("en");
    expect(takeAccountLanguage("fr")).toBeNull();
  });

  it("this device only: the browser's own choice wins, Match system included", () => {
    setDeviceOnly(true);
    expect(takeAccountLanguage("en")).toBeNull();
    expect(languagePreference()).toBe("system");
    expect(helloLanguage()).toEqual({ locale_scope: "device" });
    setDeviceOnly(false);
    expect(helloLanguage()).toEqual({ locale_scope: "account" });
    expect(takeAccountLanguage("en")).toBe("en");
  });

  it("a language picked here is the hello's choice until the hub says it back; an older hello's does not undo it", () => {
    localStorage.setItem("persona.language", "en");
    const sayHello = vi.fn();
    chooseAccountLanguage("zh-Hans", sayHello); // the page shows zh-Hans already (tests): no reload
    expect(sayHello).toHaveBeenCalledOnce();
    expect(helloLanguage()).toEqual({ locale_scope: "account", user_locale: "zh-Hans" });
    expect(takeAccountLanguage("en")).toBeNull(); // the hub's hello from before it heard
    expect(languagePreference()).toBe("zh-Hans");
    expect(takeAccountLanguage("zh-Hans")).toBeNull(); // the hub has it
    expect(helloLanguage()).toEqual({ locale_scope: "account" });
    expect(takeAccountLanguage("en")).toBe("en"); // a later change elsewhere is followed again
  });

  it("the store keeps the hello's and the locale event's language, and client_hello says the scope", () => {
    connect();
    const socket = FakeSocket.last;
    socket.open();
    expect(socket.sent[0]).toMatchObject({ type: "client_hello", locale_scope: "account" });
    expect(socket.sent[0]).not.toHaveProperty("user_locale");
    socket.push({ type: "hello", features: FEATURES, locale: "en", event_stream: "s1", event_seq: 1 });
    expect(getState().userLocale).toBe("en");
    socket.push(samples.find((s) => s.name === "locale_event")!.input);
    expect(getState().userLocale).toBe("en");
    socket.push({ type: "locale", locale: "zh-Hans", event_seq: 3 });
    expect(getState().userLocale).toBe("zh-Hans");
    socket.push({ type: "locale", locale: 5, event_seq: 4 });
    expect(getState().userLocale).toBe("zh-Hans");
  });
});
