// @vitest-environment jsdom
// Settings › General: "This device only" appears where the hub keeps the preferences for the account and tells the hub at
// once; while the browser follows the account the language is the account's (no Match system), and its own again after.
import { selectOptions } from "../../test-support/select";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LANG_NAMES, t } from "../../i18n";

const hub = vi.hoisted(() => ({ features: [] as string[], sayHello: vi.fn() }));
vi.mock("../../lib/store", () => ({
  useStore: <T,>(select: (s: { features: string[] }) => T) => select({ features: hub.features }),
  sayHello: hub.sayHello,
}));
const { DeviceOnlyRow } = await import("./DeviceOnlyRow");
const { LanguageRow } = await import("./LanguageRow");
const { deviceOnly } = await import("../../lib/ui-prefs");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  localStorage.clear();
  hub.features = [];
  hub.sayHello.mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const render = () =>
  act(() =>
    root.render(
      <>
        <LanguageRow />
        <DeviceOnlyRow />
      </>,
    ),
  );
const options = () => selectOptions(host.querySelector<HTMLButtonElement>("[role=combobox]")!).map((o) => o.value);

describe("this device only", () => {
  it("offers device-only preferences before hello", () => {
    render();
    expect(host.textContent).toContain(t("ui-prefs.device_only"));
    expect(options()).toEqual(Object.keys(LANG_NAMES));
  });

  it("switches between the account's language and this browser's own, telling the hub", () => {
    hub.features = ["ui_language_v1"];
    render();
    expect(host.textContent).toContain(t("ui-prefs.device_only"));
    expect(host.textContent).toContain(t("ui-prefs.language_hint"));
    expect(options()).not.toContain("system");
    const toggle = host.querySelector<HTMLButtonElement>('[role="switch"]')!;
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    act(() => toggle.click());
    expect(deviceOnly()).toBe(true);
    expect(hub.sayHello).toHaveBeenCalledOnce();
    expect(options()).toContain("system");
    expect(host.textContent).toContain(t("language.hint"));
    act(() => toggle.click());
    expect(deviceOnly()).toBe(false);
    expect(options()).not.toContain("system");
  });
});
