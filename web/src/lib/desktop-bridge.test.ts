import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DesktopBridge } from "./desktop-types";
import { closeNotification, postNotification } from "./notify";

describe("desktop notifications", () => {
  const notify = vi.fn();
  const close = vi.fn();
  const browser = vi.fn(function () { return { close: vi.fn() }; });
  const bridge = {
    notificationPermission: () => "granted",
    desktopPresence: () => ({ active: true, notifies: true }),
    notify,
    closeNotification: close,
  } satisfies Partial<DesktopBridge>;

  beforeEach(() => {
    vi.stubGlobal("window", { personaDesktop: bridge });
    vi.stubGlobal("localStorage", { getItem: (key: string) => key === "persona.systemNotify" ? "1" : null });
    vi.stubGlobal("Notification", Object.assign(browser, { permission: "granted" }));
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.clearAllMocks();
  });

  it("delivers and closes a native notification without a browser duplicate", () => {
    notify.mockReturnValue(true);
    postNotification({ title: "Fix login", body: "Allow?", tag: "m/a#needs", url: "/persona/s/m/a", silent: true }, () => {});
    expect(notify).toHaveBeenCalledExactlyOnceWith({ title: "Fix login", body: "Allow?", tag: "m/a#needs", route: "/persona/s/m/a", silent: true, ix: undefined });
    expect(browser).not.toHaveBeenCalled();
    closeNotification("m/a#needs");
    expect(close).toHaveBeenCalledExactlyOnceWith("m/a#needs");
  });

  it("uses the browser once when native display is rejected", () => {
    notify.mockReturnValue(false);
    postNotification({ title: "Done", body: "Finished", tag: "m/a#finished", url: "/persona/s/m/a" }, () => {});
    expect(notify).toHaveBeenCalledOnce();
    expect(browser).toHaveBeenCalledExactlyOnceWith("Done", expect.objectContaining({ body: "Finished", tag: "m/a#finished" }));
    closeNotification("m/a#finished");
  });
});
