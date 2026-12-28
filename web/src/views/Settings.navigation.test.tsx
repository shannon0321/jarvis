// @vitest-environment jsdom
// Settings category navigation: the categories in their two groups, their URLs, and the phone's list and history.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

const viewport = vi.hoisted(() => ({ phone: false }));
vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({ get matches() { return /min-width/.test(query) ? !viewport.phone : viewport.phone; }, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
const answered = vi.hoisted(() => ({ assistant: null as unknown }));
vi.mock("../lib/store", async (original) => ({
  ...(await original<typeof import("../lib/store")>()),
  useStore: (select: (state: { features: string[]; machines: unknown[]; conn: string; link: { networkUp: boolean; restarting: boolean }; hubName: string; mesh: unknown[]; assistant: unknown }) => unknown) => select({ features: [], machines: [], conn: "online", link: { networkUp: true, restarting: false }, hubName: "", mesh: [], assistant: answered.assistant }),
}));
vi.mock("./names/NamesSettings", () => ({ NamesSettings: () => <div data-page="names" /> }));
vi.mock("./settings/NotificationSettings", () => ({ NotificationSettings: () => <div data-page="notifications" /> }));
vi.mock("./settings/KnowledgeRules", () => ({ KnowledgeRules: () => <div data-page="rules" /> }));
vi.mock("./settings/KnowledgeSettings", () => ({
  KnowledgeSettings: ({ onOpenRules }: { onOpenRules: () => void }) => <button type="button" data-rules-row onClick={onOpenRules} />,
}));
vi.mock("./settings/ModelConfiguration", () => ({
  useModelConfiguration: () => ({ data: { purposes: [], providers: [] }, error: "", load: async () => {} }),
  ModelConfiguration: ({ open, onOpen }: { open: string | null; onOpen: (id: string | null) => void }) => (
    <div data-page="model-config" data-open={open}>
      <button type="button" data-purpose="open" onClick={() => onOpen("agent.triage")} />
      <button type="button" data-purpose="close" onClick={() => onOpen(null)} />
    </div>
  ),
}));
vi.mock("../lib/pwa", async (original) => ({ ...(await original<typeof import("../lib/pwa")>()), useInstall: () => "installed" }));
vi.mock("../lib/api", async (original) => ({ ...(await original<typeof import("../lib/api")>()), api: () => Promise.resolve({ launchers: [], tokens: [] }) }));

import { t } from "../i18n";
import { loadPages } from "../lib/lazy-page";
import { Settings } from "./Settings";
import { underEntry } from "../lib/entry";
import { navigate } from "../lib/router";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement;
let root: Root;

// Settings' categories are chunks of their own, whose dialogs register theirs as they load: two rounds bring all.
beforeAll(async () => { await loadPages(); await loadPages(); });
beforeEach(() => {
  viewport.phone = false;
  answered.assistant = null;
  localStorage.clear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
});
const mount = async (url: string) => {
  history.replaceState(null, "", url);
  await act(async () => root.render(<Settings />));
};
const nav = () => host.querySelector("nav")!;
const category = (label: string) => [...nav().querySelectorAll("button")].find((button) => button.textContent?.startsWith(label))!;

describe("Settings category navigation", () => {
  it("lists the categories beside the page, General first", async () => {
    await mount("/settings");
    const labels = [...nav().querySelectorAll("button")].map((b) => b.textContent);
    expect(labels).toEqual([t("settings-nav.tab_general"), t("settings-nav.tab_notifications"), t("settings-nav.tab_models"), t("settings-nav.tab_devices"), t("settings-nav.tab_rules"), t("settings-nav.tab_connections")]);
    expect([...nav().querySelectorAll('[role="group"]')].map((g) => g.getAttribute("aria-label"))).toEqual([t("settings-nav.group_basic"), t("settings-nav.group_yours")]);
    expect(host.querySelector('[data-settings-group="appearance"]')).toBeTruthy();
    expect(host.querySelector('[data-settings-group="this-browser"]')).toBeTruthy();
  });

  it("lists Names first of yours once the manager keeps the owner's name, and opens it", async () => {
    answered.assistant = { conversations: [], owner: { name: "Alice", hue: "orange", chosen: true } };
    await mount("/settings");
    const yours = nav().querySelector(`[role="group"][aria-label="${t("settings-nav.group_yours")}"]`)!;
    expect(yours.querySelector("button")!.textContent).toBe(t("settings-nav.tab_names"));
    await act(async () => category(t("settings-nav.tab_names")).click());
    expect(host.querySelector('[data-page="names"]')).toBeTruthy();
    expect(location.search).toBe("?tab=names");
  });

  it("opens General for an address naming Names under a manager that keeps no owner", async () => {
    answered.assistant = { conversations: [] };
    await mount("/settings?tab=names");
    expect(host.querySelector('[data-page="names"]')).toBeNull();
    expect(nav().querySelector('[aria-current="page"]')?.textContent).toBe(t("settings-nav.tab_general"));
  });

  it("opens the root for a category that no longer exists", async () => {
    for (const tab of ["persona", "hub", "agents", "extensions", "nope"]) {
      await mount(`/settings?tab=${tab}`);
      expect(nav().querySelector('[aria-current="page"]')?.textContent).toBe(t("settings-nav.tab_general"));
      expect(host.querySelector('[data-settings-group="appearance"]')).toBeTruthy();
    }
  });

  it("switches category in place and keeps the address in step", async () => {
    await mount("/settings");
    await act(async () => category(t("settings-nav.tab_notifications")).click());
    expect(host.querySelector('[data-page="notifications"]')).toBeTruthy();
    expect(location.search).toBe("?tab=notifications");
  });

  it("opens a model purpose over Models, under Advanced, and closes it again", async () => {
    await mount("/settings?tab=model-config&purpose=agent.triage");
    expect(location.search).toContain("tab=models");
    expect(host.querySelector('[data-page="model-config"]')?.getAttribute("data-open")).toBe("agent.triage");
    await act(async () => host.querySelector<HTMLButtonElement>('[data-purpose="close"]')!.click());
    expect(host.querySelector('[data-page="model-config"]')?.getAttribute("data-open")).toBeNull();
    expect(location.search).not.toContain("purpose");
  });

  it("follows the app's own navigation while it is open, as ⌘K's rows go to a category", async () => {
    await mount("/settings");
    await act(async () => navigate("/settings?tab=notifications"));
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(host.querySelector('[data-page="notifications"]')).toBeTruthy();
    expect(nav().querySelector('[aria-current="page"]')?.textContent).toBe(t("settings-nav.tab_notifications"));
    await act(async () => navigate({ name: "settings" }));
    expect(nav().querySelector('[aria-current="page"]')?.textContent).toBe(t("settings-nav.tab_general"));
  });

  it("shows the list on a phone and pushes a category over it, and Back is the list again", async () => {
    viewport.phone = true;
    await mount("/settings");
    const rows = [...nav().querySelectorAll("button")].map((b) => b.textContent ?? "");
    expect(rows).toHaveLength(6);
    expect(rows.some((row) => row.startsWith(t("settings-nav.tab_connections")))).toBe(true);
    expect([...nav().querySelectorAll("h2")].map((h) => h.textContent)).toEqual([t("settings-nav.group_basic"), t("settings-nav.group_yours")]);
    const entries = history.length;
    await act(async () => [...nav().querySelectorAll("button")].find((b) => b.textContent?.startsWith(t("settings-nav.tab_devices")))!.click());
    expect([history.length, location.search, underEntry()?.path]).toEqual([entries + 1, "?tab=devices", "/settings"]);
    expect(host.querySelector("h1")?.textContent).toBe(t("settings-nav.tab_devices"));
    await act(async () => { const back = new Promise((r) => addEventListener("popstate", r, { once: true })); history.back(); await back; });
    expect(host.querySelector("h1")?.textContent).toBe(t("settings.title"));
    expect(nav().querySelectorAll("button")).toHaveLength(6);
  });

  it("opens the rules page for an old link to the rules on General", async () => {
    await mount("/settings#settings-rules");
    expect(location.search).toBe("?tab=rules");
    expect(location.hash).toBe("");
    await act(async () => { await vi.dynamicImportSettled(); });
    expect(host.querySelector('[data-page="rules"]')).toBeTruthy();
    expect(nav().querySelector('[aria-current="page"]')?.textContent).toBe(t("settings-nav.tab_rules"));
  });

  it("goes from General's rules row down into the rules page on a phone, and Back is General", async () => {
    viewport.phone = true;
    await mount("/settings?tab=general");
    await act(async () => { await vi.dynamicImportSettled(); });
    await act(async () => host.querySelector<HTMLButtonElement>("[data-rules-row]")!.click());
    expect([location.search, underEntry()?.path]).toEqual(["?tab=rules", "/settings?tab=general"]);
    expect(host.querySelector("h1")?.textContent).toBe(t("settings-nav.tab_rules"));
    await act(async () => { const back = new Promise((r) => addEventListener("popstate", r, { once: true })); history.back(); await back; });
    expect(location.search).toBe("?tab=general");
    expect(host.querySelector("h1")?.textContent).toBe(t("settings-nav.tab_general"));
  });

  it("switches to the rules page from General's row beside the list on a wide screen", async () => {
    await mount("/settings");
    await act(async () => { await vi.dynamicImportSettled(); });
    const entries = history.length;
    await act(async () => host.querySelector<HTMLButtonElement>("[data-rules-row]")!.click());
    expect([history.length, location.search]).toEqual([entries, "?tab=rules"]);
    expect(nav().querySelector('[aria-current="page"]')?.textContent).toBe(t("settings-nav.tab_rules"));
  });

  it("uses canvas with a hairline on the desktop rail, token classes on nav rows, and no inline 320ms page animation", async () => {
    await mount("/settings");
    const aside = host.querySelector("aside")!;
    expect(aside.className).toContain("bg-canvas");
    expect(aside.className).toContain("border-r");
    expect(aside.className).toContain("border-line");
    expect(aside.className).not.toContain("bg-inset");

    const current = nav().querySelector<HTMLButtonElement>('[aria-current="page"]')!;
    expect(current.className).toContain("rounded-control");
    expect(current.className).toContain("text-meta");
    expect(current.className).toContain("focus-visible:z-10");
    expect(current.className).not.toContain("rounded-[7px]");
    expect(current.className).not.toContain("text-[13px]");

    const regionBody = host.querySelector('[role="region"] > div')!;
    expect(regionBody.getAttribute("style")).toBeNull();

    const footer = host.querySelector('[data-settings-group="this-browser"] > p')!;
    expect(footer.className).toContain("text-label");
    expect(footer.className).not.toContain("text-submeta");

    const hint = host.querySelector('[data-settings-row="install-app"] .mt-0\\.5')!;
    expect(hint.className).toContain("text-label");
    expect(hint.className).not.toContain("text-[11.5px]");
  });
});
