// @vitest-environment jsdom
// The main conversation's header: its name, which opens its menu, and the way to fold the rail beside it.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
const viewport = vi.hoisted(() => ({ narrow: false, wide: true }));
vi.mock("../../lib/viewport", async (orig) => ({ ...(await orig<typeof import("../../lib/viewport")>()), useMedia: (q: string) => q === "(max-width: 1023px)" ? viewport.narrow : q === "(min-width: 1280px)" && viewport.wide }));
vi.mock("../assistant/Persona", () => ({ usePersona: () => ({ name: "Chosen look", mochi: true }), PersonaDot: () => <span data-test-face /> }));
vi.mock("../../lib/api", async (orig) => ({ ...(await orig<typeof import("../../lib/api")>()), api: () => Promise.resolve({}) }));
import { Header } from "./ChatHeader";
import { useAssistantTitle } from "../ManagerParts";
import { setRoster, resetRoster } from "../../lib/managers";
import { chooseManager, resetManagerChoice } from "../../lib/manager-choice";
import { type Bar, PageBar } from "../../ui/PageHead";
import { RailContext } from "../cockpit/rail-context";
import { t } from "../../i18n";
import type { Session } from "../../lib/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const session: Session = { machine_id: "demo", session_id: "main", title: "Persona", cwd: "/", status: "idle", state: "idle", assistant: true };
let root: Root;
let host: HTMLDivElement;
function ChatHeader() {
  return <Header session={session} title={useAssistantTitle()} machineName="Example computer" main />;
}
const rail = { shown: true, stands: true, floating: false, toggle: vi.fn(), show: () => {}, openTerminal: () => {} };
const draw = (controls = rail) => act(() => root.render(<RailContext.Provider value={controls}><ChatHeader /></RailContext.Provider>));
beforeEach(() => {
  viewport.narrow = false; viewport.wide = true;
  resetManagerChoice();
  setRoster({ default: "assistant", managers: [{ id: "assistant", name: "Example assistant", online: true }] });
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount()); host.remove(); resetRoster(); resetManagerChoice();
});
describe("the main conversation's header", () => {
  it.each([false, true])("opens its menu from its name, with no second menu button (narrow: %s)", async (narrow) => {
    viewport.narrow = narrow;
    draw();
    const name = host.querySelector<HTMLButtonElement>("h1 [data-chat-title]")!;
    expect(name.textContent).toBe(t("sidebar.main_chat"));
    expect(name.getAttribute("aria-haspopup")).toBe("menu");
    expect(host.querySelectorAll("header [aria-haspopup=menu]")).toHaveLength(1);
    await act(async () => name.click());
    expect(name.getAttribute("aria-expanded")).toBe("true");
    expect(document.querySelector('[role="menu"]')?.textContent).toContain(t("chat-title.details"));
  });

  it("says whose conversation it is once there are several assistants: a phone hides the sidebar that names it", () => {
    viewport.narrow = true; viewport.wide = false;
    draw();
    const name = () => host.querySelector("h1 [data-chat-title]")!.textContent;
    expect(name()).toBe(t("sidebar.main_chat"));
    act(() => setRoster({ default: "assistant", managers: [{ id: "assistant", name: "Example assistant", online: true }, { id: "m-2", name: "Finance", online: true }] }));
    expect(name()).toBe("Example assistant");
    act(() => chooseManager("m-2"));
    expect(name()).toBe("Finance");
  });

  it("folds the rail beside it, or opens it, from the end of the header", () => {
    draw();
    const toggle = () => host.querySelector<HTMLButtonElement>("header [data-rail-toggle]")!;
    expect(toggle().getAttribute("aria-expanded")).toBe("true");
    expect(toggle().getAttribute("aria-label")).toBe(t("cockpit.rail_fold"));
    act(() => toggle().click());
    expect(rail.toggle).toHaveBeenCalledOnce();
    expect(host.querySelector("[data-rail-strip]")).toBeNull();
    draw({ ...rail, stands: false });
    expect(toggle().getAttribute("aria-label")).toBe(t("cockpit.rail_unfold"));
    // folded with no work, nothing stands under the header; what the strip says with some is AppCockpit.test.tsx
    expect(host.querySelector("[data-rail-strip]")).toBeNull();
    // a page with no rail beside it offers none
    draw({ ...rail, shown: false });
    expect(host.querySelector("[data-rail-toggle], [data-rail-strip]")).toBeNull();
  });
});

describe("an Agent's header", () => {
  const home = vi.fn();
  const show = (page: Bar | null) => act(() => root.render(<PageBar.Provider value={page}><RailContext.Provider value={rail}>
    <Header session={{ ...session, session_id: "a", assistant: false }} title="Release worker" machineName="Example computer" main={false} />
  </RailContext.Provider></PageBar.Provider>));
  const has = (selector: string) => host.querySelector(selector) !== null;

  it("ends with the column's button; on a phone it is Back, the name and the way to Main", async () => {
    show(null);
    expect([has("[data-page-back]"), has("[data-rail-toggle]")]).toEqual([false, true]);
    show({ name: "Release worker", under: "Ship the release", phone: { home } });
    expect(host.querySelector("[data-page-back]")?.textContent).toBe("Ship the release");
    expect(has("[data-rail-toggle]")).toBe(false);
    act(() => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("cockpit.back_to_task", { title: t("sidebar.main_chat") })}"]`)!.click());
    expect(home).toHaveBeenCalledOnce();
    await act(async () => host.querySelector<HTMLButtonElement>("button[data-chat-title]")!.click());
    await act(async () => [...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find((row) => row.textContent === t("chat-title.details"))!.click());
    await act(async () => vi.dynamicImportSettled());
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(t("chat-sessioninfo.copy_session_id"));
  });
});
