// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { Menu, useNow, type MenuItem } from "./atoms";

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("selects a loaded submenu row with the keyboard and keeps focus on the trigger", async () => {
  const trigger = document.createElement("button");
  host.before(trigger);
  try {
    trigger.focus();
    const select = vi.fn();
    const close = vi.fn();
    let finishLoading!: (items: MenuItem[]) => void;
    const loaded = new Promise<MenuItem[]>((resolve) => {
      finishLoading = resolve;
    });
    const items: MenuItem[] = [{
      key: "files",
      label: "Files",
      children: () => loaded,
      onSelect: vi.fn(),
    }];
    act(() => root.render(<Menu items={items} anchor={trigger} onClose={close} focusScoped />));

    const key = (key: string) => act(() => {
      trigger.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true }));
    });
    key("ArrowDown");
    key("ArrowRight");
    expect(document.querySelectorAll('[role="menu"]')).toHaveLength(2);
    expect(document.querySelectorAll('[role="menu"]')[1].textContent).toBe(t("ui-atoms.menu_loading"));

    await act(async () => finishLoading([{ key: "readme", label: "README", onSelect: select }]));
    expect(document.querySelectorAll('[role="menu"]')[1].textContent).toBe("README");
    key("Enter");
    expect(select).toHaveBeenCalledTimes(1);
    expect(items[0].onSelect).not.toHaveBeenCalled();
    expect(close).toHaveBeenCalledTimes(1);
    expect(document.activeElement).toBe(trigger);
  } finally {
    trigger.remove();
  }
});

it("keeps the last clock tick while paused and resumes on the configured interval", () => {
  vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
  vi.setSystemTime(0);
  function Clock({ running }: { running: boolean }) {
    return <output>{useNow(250, running)}</output>;
  }

  act(() => root.render(<Clock running />));
  expect(host.textContent).toBe("0");
  act(() => void vi.advanceTimersByTime(250));
  expect(host.textContent).toBe("250");
  act(() => root.render(<Clock running={false} />));
  act(() => void vi.advanceTimersByTime(500));
  expect(host.textContent).toBe("250");
  act(() => root.render(<Clock running />));
  act(() => void vi.advanceTimersByTime(250));
  expect(host.textContent).toBe("1000");
});
