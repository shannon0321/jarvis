// @vitest-environment jsdom
// A computer's alerts as buttons on its card (MachineAlertChips.tsx): a press opens the sheet on that alert, and each is
// 24 px tall with a 44 px target under a finger (`touch-hit`).
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { alertSpoken, type MachineAlert } from "../../lib/machine-alerts";
import { AlertChips } from "./MachineAlertChips";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const alerts: MachineAlert[] = [{ kind: "offline", severity: "critical" }, { kind: "disk", severity: "warning", value: 92 }];

let root: Root;
let host: HTMLDivElement;
beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("alert chips", () => {
  it("opens the sheet on the pressed alert, each a button a finger can hit", () => {
    const open = vi.fn();
    act(() => root.render(<AlertChips alerts={alerts} onOpen={open} />));
    const chips = [...host.querySelectorAll<HTMLButtonElement>("button[data-alert]")];
    expect(chips.map((c) => c.getAttribute("aria-label"))).toEqual(alerts.map((a) => alertSpoken(a, true)));
    expect(chips.map((c) => c.classList.contains("touch-hit"))).toEqual([true, true]);
    act(() => chips[1].click());
    expect(open).toHaveBeenCalledExactlyOnceWith("disk");
  });
});
