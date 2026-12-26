// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { resetState, set } from "../../lib/store-state";
import { toast } from "../../lib/toast";
import type { MachineAndroid, WiringAndroidStatus } from "../../lib/types";
import {
  ANDROID_SOURCE_ID,
  readWiring,
  readWiringAndroidStatus,
  setWiringSourceMachine,
  WIRING_ANDROID_STATUS_FEATURE,
  WIRING_SOURCE_MACHINES_FEATURE,
} from "../../lib/wiring";
import { AndroidSection } from "./AndroidSection";

vi.mock("../../lib/wiring", () => ({
  WIRING_SOURCE_MACHINES_FEATURE: "wiring_source_machines_v1",
  WIRING_ANDROID_STATUS_FEATURE: "wiring_android_status_v1",
  ANDROID_SOURCE_ID: "s_YW5kcm9pZA",
  readWiring: vi.fn(),
  readWiringAndroidStatus: vi.fn(),
  setWiringSourceMachine: vi.fn(),
}));
vi.mock("../../lib/toast", async (orig) => ({ ...(await orig<typeof import("../../lib/toast")>()), toast: vi.fn() }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

const $ = <E extends Element = HTMLElement>(css: string) => host.querySelector<E>(css);
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => (el as HTMLElement).click());
};
const flush = async () => {
  for (let i = 0; i < 4; i++) await act(async () => { await Promise.resolve(); });
};

beforeEach(() => {
  resetState();
  set({ features: [WIRING_SOURCE_MACHINES_FEATURE, WIRING_ANDROID_STATUS_FEATURE] });
  for (const fn of [readWiring, readWiringAndroidStatus, setWiringSourceMachine, toast]) vi.mocked(fn).mockClear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("AndroidSection", () => {
  it("shows one quiet zero-pollution explanation when off, toggles on to probe once, and toggles off with zero extra probes", async () => {
    vi.mocked(readWiringAndroidStatus).mockResolvedValueOnce({
      source_id: ANDROID_SOURCE_ID,
      machines: [],
      statuses: {},
    });
    vi.mocked(setWiringSourceMachine)
      .mockResolvedValueOnce({ target: "source_machine", id: ANDROID_SOURCE_ID, paused: false, all_hooks_paused: false, machines: ["mac"] })
      .mockResolvedValueOnce({ target: "source_machine", id: ANDROID_SOURCE_ID, paused: false, all_hooks_paused: false, machines: [] });
    vi.mocked(readWiringAndroidStatus).mockResolvedValueOnce({
      source_id: ANDROID_SOURCE_ID,
      machines: ["mac"],
      statuses: {
        mac: { enabled: true, ready: true, state: "ready", model: "Pixel 9", connection: "usb" },
      },
    });

    await act(async () => root.render(<AndroidSection mid="mac" online os="macos" />));
    await flush();

    expect(readWiringAndroidStatus).toHaveBeenCalledTimes(1);
    expect(readWiringAndroidStatus).toHaveBeenCalledWith("mac", expect.anything());
    expect(host.textContent).toContain(t("machines-androidsection.title"));
    expect(host.textContent).toContain(t("machines-androidsection.allow_detail"));
    const sw = $<HTMLButtonElement>('[role="switch"]')!;
    expect(sw.getAttribute("aria-checked")).toBe("false");
    expect($("[data-android-state]")).toBeNull();

    // Turn on -> calls setWiringSourceMachine, probes live status once, displays green dot + model + USB
    await click(sw);
    await flush();
    expect(setWiringSourceMachine).toHaveBeenNthCalledWith(1, ANDROID_SOURCE_ID, "mac", true);
    expect(readWiringAndroidStatus).toHaveBeenCalledTimes(2);
    expect(sw.getAttribute("aria-checked")).toBe("true");
    expect($("[data-android-state]")!.getAttribute("data-android-state")).toBe("ready");
    expect($("[data-here]")).toBeTruthy();
    expect(host.textContent).toContain("Pixel 9");
    expect(host.textContent).toContain("USB");

    // Turn off -> clears status with 0 extra probe calls
    await click(sw);
    await flush();
    expect(setWiringSourceMachine).toHaveBeenNthCalledWith(2, ANDROID_SOURCE_ID, "mac", false);
    expect(readWiringAndroidStatus).toHaveBeenCalledTimes(2);
    expect(sw.getAttribute("aria-checked")).toBe("false");
    expect($("[data-android-state]")).toBeNull();
  });

  it.each<{
    name: string;
    os: string;
    status: MachineAndroid;
    wantText: string;
    wantCommand?: string;
    wantTone: "ready" | "attention" | "muted";
  }>([
    {
      name: "ready over Wi-Fi",
      os: "macos",
      status: { enabled: true, ready: true, state: "ready", model: "Pixel 9", connection: "wifi" },
      wantText: t("machines-androidsection.ready_device", { device: t("machines-androidsection.device_conn", { model: "Pixel 9", connection: t("machines-androidsection.conn_wifi") }) }),
      wantTone: "ready",
    },
    {
      name: "locked with backend note",
      os: "macos",
      status: { enabled: true, ready: false, state: "locked", model: "Example Phone", locked: true, authorized: true, note: "Unlock the phone first." },
      wantText: "Unlock the phone first.",
      wantTone: "attention",
    },
    {
      name: "unauthorized",
      os: "macos",
      status: { enabled: true, ready: false, state: "unauthorized", connection: "usb", authorized: false },
      wantText: t("machines-androidsection.unauthorized_hint"),
      wantTone: "attention",
    },
    {
      name: "unplugged",
      os: "linux",
      status: { enabled: true, ready: false, state: "unplugged" },
      wantText: t("machines-androidsection.unplugged_hint"),
      wantTone: "muted",
    },
    {
      name: "missing_adb on macOS",
      os: "macos",
      status: { enabled: true, ready: false, state: "missing_adb", note: "Install Android SDK Platform-Tools." },
      wantText: "Install Android SDK Platform-Tools.",
      wantCommand: "brew install android-platform-tools",
      wantTone: "attention",
    },
    {
      name: "missing_adb on Linux",
      os: "linux",
      status: { enabled: true, ready: false, state: "missing_adb" },
      wantText: t("machines-androidsection.missing_adb_hint"),
      wantCommand: "sudo apt install adb",
      wantTone: "attention",
    },
    {
      name: "missing_runtime on Linux",
      os: "linux",
      status: { enabled: true, ready: false, state: "missing_runtime" },
      wantText: t("machines-androidsection.missing_runtime_hint"),
      wantCommand: "sudo apt install nodejs npm",
      wantTone: "attention",
    },
  ])("renders $name with accurate status marks, zero non-status orange, and recheck button", async ({ os, status, wantText, wantCommand, wantTone }) => {
    vi.mocked(readWiringAndroidStatus).mockResolvedValue({
      source_id: ANDROID_SOURCE_ID,
      machines: ["mac"],
      statuses: { mac: status },
    } as WiringAndroidStatus);

    await act(async () => root.render(<AndroidSection mid="mac" online os={os} />));
    await flush();

    expect(host.textContent).toContain(wantText);
    if (wantCommand) {
      expect($("[data-android-command]")!.textContent).toBe(wantCommand);
    } else {
      expect($("[data-android-command]")).toBeNull();
    }
    if (wantTone === "ready") expect($("[data-here]")).toBeTruthy();
    if (wantTone === "attention") expect($('[data-state="needs_you"]')).toBeTruthy();
    if (wantTone === "muted") expect($("[data-away]")).toBeTruthy();

    // Design rule: never use non-status --orange / bg-orange-tint on static status indicators
    expect(host.innerHTML).not.toContain("bg-orange-tint");
    expect(host.innerHTML).not.toContain("text-orange");

    // Clicking recheck invokes readWiringAndroidStatus again
    const recheck = [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === t("machines-androidsection.recheck"))!;
    expect(recheck).toBeTruthy();
    await click(recheck);
    await flush();
    expect(readWiringAndroidStatus).toHaveBeenCalledTimes(2);
  });

  it("hides itself and makes zero requests on a work computer", async () => {
    await act(async () => root.render(<AndroidSection mid="work" online work os="macos" />));
    await flush();
    expect(host.innerHTML).toBe("");
    expect(readWiringAndroidStatus).not.toHaveBeenCalled();
  });

  it("toasts an error when toggling fails and allows turning off while offline", async () => {
    vi.mocked(readWiringAndroidStatus).mockResolvedValue({
      source_id: ANDROID_SOURCE_ID,
      machines: ["mac"],
      statuses: {},
    });
    vi.mocked(setWiringSourceMachine).mockRejectedValueOnce(new Error("boom"));

    await act(async () => root.render(<AndroidSection mid="mac" online={false} os="macos" />));
    await flush();

    const sw = $<HTMLButtonElement>('[role="switch"]')!;
    expect(sw.getAttribute("aria-checked")).toBe("true");
    expect(sw.disabled).toBe(false);
    expect(host.textContent).toContain(t("machines-androidsection.offline"));

    await click(sw);
    await flush();
    expect(toast).toHaveBeenCalledWith(t("machines-androidsection.turn_off_failed", { error: "boom" }), "error");
    expect(sw.getAttribute("aria-checked")).toBe("true");
  });
});
