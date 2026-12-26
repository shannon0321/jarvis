// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { getState, reset } from "../../lib/store";
import type { Interaction, Machine } from "../../lib/types";
import { PermissionCard, peripheralScreenTarget } from "./PermissionCard";

const resolve = vi.hoisted(() => vi.fn(async (_ix: Interaction, _body: Record<string, unknown>) => true));
vi.mock("./interaction-actions", () => ({ resolve }));
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({
    matches: false, media: query, onchange: null,
    addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const devbox: Machine = { id: "m-dev", name: "devbox", online: true };
const macReady: Machine = {
  id: "m-mac", name: "mac-mini", online: true,
  computer: { enabled: true, screen_sharing: true, desktop: "active", accessibility: "granted", screen_recording: "granted", ready: true },
  browser: { enabled: true, screen_sharing: true, ready: true },
};
const macLocked: Machine = {
  id: "m-mac", name: "mac-mini", online: true,
  computer: { enabled: true, screen_sharing: true, desktop: "locked", accessibility: "missing", screen_recording: "granted", ready: false },
};
const macMissingPerms: Machine = {
  id: "m-mac", name: "mac-mini", online: true,
  computer: { enabled: true, screen_sharing: true, desktop: "active", accessibility: "missing", screen_recording: "missing", ready: false },
};
const macBrowserOnly: Machine = {
  id: "m-mac", name: "mac-mini", online: true,
  browser: { enabled: true, screen_sharing: true, ready: true },
};

const card = (patch: Partial<Interaction>): Interaction => ({
  id: "ix_screen", machine_id: "m-dev", session_id: "s1", kind: "permission",
  tool_name: "computer_run", summary: "Run desktop steps on mac-mini",
  tool_input: { machine: "m-mac", steps: [{ action: "click", x: 100, y: 200 }] },
  ...patch,
}) as Interaction;

async function withCard(ix: Interaction, use: (ctx: {
  host: HTMLElement;
  link: () => HTMLAnchorElement | null;
  fact: () => HTMLElement | null;
  button: (key: string) => HTMLButtonElement | undefined;
  hint: () => string | null | undefined;
  pressEnterOn: (el: HTMLElement) => Promise<void>;
}) => Promise<void> | void) {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => root.render(<PermissionCard ix={ix} />));
    const rootCard = host.querySelector<HTMLElement>("[data-card-keys]")!;
    await act(async () => rootCard.focus());
    await use({
      host,
      link: () => host.querySelector<HTMLAnchorElement>("a[data-permission-view-screen]"),
      fact: () => host.querySelector<HTMLElement>("[data-permission-screen-fact]"),
      button: (key) => Array.from(host.querySelectorAll("button")).find((b) => b.textContent?.replace("Enter", "") === t(key)),
      hint: () => host.querySelector("kbd")?.textContent,
      pressEnterOn: async (el) => {
        await act(async () => {
          el.focus();
          el.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
        });
      },
    });
  } finally {
    act(() => root.unmount());
    host.remove();
  }
}

beforeEach(() => {
  reset();
  resolve.mockClear();
});

afterEach(() => {
  reset();
});

describe("peripheralScreenTarget", () => {
  it("matches desktop, browser and mobile peripheral tools and rejects ordinary tools", () => {
    const machines = [devbox, macLocked];
    const check = (patch: Partial<Interaction>) => peripheralScreenTarget(card({ machine_id: "m-mac", tool_input: {}, ...patch }), machines);

    for (const tool_name of [
      "computer_run", "computer_state", "browser_run", "browser_look",
      "mcp__persona__computer_run", "mcp__persona__browser_run",
      "android_mobile_click_on_screen_at_coordinates",
      "mcp__playwright__browser_click", "mcp__chrome-devtools__click", "mcp__mobile__mobile_take_screenshot",
    ]) {
      expect(check({ tool_name })?.mid, tool_name).toBe("m-mac");
    }

    expect(check({ tool_name: "click", mcp_server_name: "playwright" })?.mid).toBe("m-mac");
    expect(check({
      machine_id: "m-dev",
      tool_name: "mcp__persona__persona_call",
      tool_input: { name: "computer_run", arguments: { machine: "Mac-Mini" } },
    })?.href).toBe("/screen/m-mac");
    expect(check({
      machine_id: "m-dev",
      tool_name: "persona_call",
      tool_input: { name: "browser_run", arguments: JSON.stringify({ machine: "m-mac", script: "return 1" }) },
    })?.href).toBe("/screen/m-mac");

    for (const tool_name of [
      "Bash", "Read", "Edit", "machine_exec", "persona_call",
      "mcp__github__get_issue", "mcp__linear__create_issue", "launcher_approval", "",
    ]) {
      expect(check({ tool_name, tool_input: { machine: "m-mac" } }), tool_name).toBeNull();
    }
    expect(check({
      tool_name: "persona_call",
      tool_input: { name: "computer_run", describe: true },
    })).toBeNull();
  });

  it("resolves target machine safely and reports lock or missing permissions only when relevant", () => {
    const machines = [devbox, macLocked];
    expect(peripheralScreenTarget(card({ tool_input: { machine: "Mac-Mini" } }), machines)).toMatchObject({
      mid: "m-mac", name: "mac-mini", href: "/screen/m-mac", locked: true, missingPerms: ["辅助功能"],
    });
    expect(peripheralScreenTarget(card({ tool_input: { machine_id: "m-mac" } }), machines)?.mid).toBe("m-mac");
    expect(peripheralScreenTarget(card({ machine_id: "m-dev", tool_input: {} }), machines)).toBeNull();
    expect(peripheralScreenTarget(card({ machine_id: "m-mac", tool_input: { machine: "missing" } }), machines)).toBeNull();
    expect(peripheralScreenTarget(card({ tool_input: { machine: "mac-mini" } }), [macLocked, { ...macLocked, id: "m-mac-2" }])).toBeNull();
    expect(peripheralScreenTarget(card({}), [{ ...macLocked, online: false }])).toBeNull();
    expect(peripheralScreenTarget(card({}), [{ ...macLocked, computer: { ...macLocked.computer!, screen_sharing: false } }])).toBeNull();
    expect(peripheralScreenTarget(card({ tool_name: "browser_run" }), [devbox, macLocked])).toMatchObject({
      locked: true, missingPerms: [],
    });
    expect(peripheralScreenTarget(card({ tool_name: "browser_look" }), [devbox, macBrowserOnly])).toMatchObject({
      locked: false, missingPerms: [],
    });
  });
});

describe("PermissionCard live screen link and W2-A guardrails", () => {
  it("shows a restrained View screen link beside raw input for computer/browser cards and omits it for ordinary tools", async () => {
    Object.assign(getState(), { machines: [devbox, macReady] });

    await withCard(card({}), async ({ host, link, fact, button, pressEnterOn }) => {
      const a = link()!;
      expect(a).not.toBeNull();
      expect(a.textContent).toBe(t("machines-machinedetail.screen"));
      expect(a.getAttribute("href")).toBe("/screen/m-mac");
      expect(a.getAttribute("title")).toBe(t("machines-machinedetail.screen_hint"));
      expect(a.target).toBe("_blank");
      expect(a.rel).toBe("noopener noreferrer");
      expect(a.className).toContain("text-accent-ink");
      expect(a.className).toContain("touch-hit");
      expect(fact()).toBeNull();
      expect(button("chat-interactions.show_input")).toBeDefined();
      expect(document.activeElement).toBe(host.querySelector("[data-card-keys]"));

      // Pressing Enter while focused on View screen never triggers Allow.
      await pressEnterOn(a);
      expect(resolve).not.toHaveBeenCalled();
    });

    await withCard(card({ machine_id: "m-mac", tool_name: "Bash", tool_input: { command: "git status" } }), ({ link, fact }) => {
      expect(link()).toBeNull();
      expect(fact()).toBeNull();
    });
  });

  it("surfaces locked-screen and missing-permission facts inline when the target Mac cannot act", async () => {
    Object.assign(getState(), { machines: [devbox, macLocked] });
    await withCard(card({}), ({ link, fact }) => {
      expect(link()?.getAttribute("href")).toBe("/screen/m-mac");
      expect(fact()?.textContent).toBe("mac-mini 已锁屏");
    });

    Object.assign(getState(), { machines: [devbox, macMissingPerms] });
    await withCard(card({ tool_name: "computer_state" }), ({ link, fact }) => {
      expect(link()?.getAttribute("href")).toBe("/screen/m-mac");
      expect(fact()?.textContent).toBe("mac-mini 还没有辅助功能、屏幕录制权限");
    });

    // Peripheral card with no summary or parsed detail still renders View screen above the raw input.
    Object.assign(getState(), { machines: [devbox, macReady] });
    await withCard(card({ summary: "", tool_name: "computer_state", tool_input: { machine: "m-mac" } }), ({ host, link, button }) => {
      expect(button("chat-interactions.show_input")).toBeUndefined();
      expect(button("chat-interactions.hide_input")).toBeUndefined();
      expect(link()?.getAttribute("href")).toBe("/screen/m-mac");
      expect(host.querySelector("pre")?.textContent).toContain('"machine": "m-mac"');
    });

    // Browser tools do not need macOS computer-control permissions.
    await withCard(card({ tool_name: "browser_run", tool_input: { machine: "m-mac", script: "return 1" } }), ({ link, fact }) => {
      expect(link()?.getAttribute("href")).toBe("/screen/m-mac");
      expect(fact()).toBeNull();
    });
  });

  it("preserves all W2-A ask_owner guardrails alongside the View screen link", async () => {
    Object.assign(getState(), { machines: [devbox, macLocked] });
    const why = "This turn includes input from an untrusted source.";
    const gated = card({
      id: "ix_gate_cua",
      hook_route: "ask_owner",
      always_honored: false,
      summary: why,
      tool_name: "computer_run",
      tool_input: { machine: "m-mac", steps: [{ action: "click", x: 100, y: 200 }] },
    });

    await withCard(gated, async ({ host, link, fact, button, hint, pressEnterOn }) => {
      expect(link()?.getAttribute("href")).toBe("/screen/m-mac");
      expect(fact()?.textContent).toBe("mac-mini 已锁屏");
      expect(hint()).toBeUndefined();
      expect(button("chat-interactions.hand_back")).toBeUndefined();
      expect(button("chat-interactions.always_allow")).toBeUndefined();
      expect(button("chat-interactions.hide_input")).toBeDefined();
      expect(host.querySelector("pre")?.textContent).toContain('"machine": "m-mac"');

      await pressEnterOn(host.querySelector<HTMLElement>("[data-card-keys]")!);
      expect(resolve).not.toHaveBeenCalled();

      await act(async () => button("chat-interactions.allow")!.click());
      expect(resolve.mock.calls).toEqual([[gated, { allow: true }]]);
    });
  });
});
