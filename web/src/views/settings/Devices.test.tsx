// @vitest-environment jsdom
// Settings › Devices: one line each at any number, a press opens one and signs it out, the signed-out ones are folded.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";

interface Token {
  id: string; name: string; kind: string; role: string; scopes?: string[];
  created_at?: string; last_seen?: string; revoked_at?: string;
}
const hub = vi.hoisted(() => ({ tokens: [] as Token[], calls: [] as string[] }));
vi.mock("../../lib/api", async (original) => ({
  ...(await original<typeof import("../../lib/api")>()),
  api: async (path: string, init?: { method?: string }) => {
    hub.calls.push(`${init?.method ?? "GET"} ${path}`);
    if (init?.method === "DELETE") {
      const id = decodeURIComponent(path.split("/").pop()!);
      hub.tokens = hub.tokens.map((token) => (token.id === id ? { ...token, revoked_at: new Date().toISOString() } : token));
      return { ok: true };
    }
    return { tokens: hub.tokens.map((token) => ({ ...token })), current: "dev-0" };
  },
}));
vi.mock("../../ui/atoms", async (original) => ({ ...(await original<typeof import("../../ui/atoms")>()), toast: vi.fn() }));

import { Devices } from "./Devices";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const DAY = 86_400_000;
const before = (days: number, extra = 0) => new Date(Date.now() - days * DAY - extra).toISOString();
/** Listed in index order: this browser first, then by last use, each a minute older than the one before. */
const device = (n: number, over: Partial<Token> = {}): Token =>
  ({ id: `dev-${n}`, name: `Device ${n}`, kind: "web", role: "full", created_at: before(40), last_seen: before(0, n * 60_000), ...over });
const many = (count: number) => Array.from({ length: count }, (_, n) => device(n));

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  hub.calls = [];
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const mount = (tokens: Token[]) => {
  hub.tokens = tokens;
  return act(async () => root.render(<Devices />));
};
const rows = (within: ParentNode = host) => [...within.querySelectorAll("[data-device]")];
const ids = () => rows(host.querySelector('[data-settings-group="devices"]')!).map((row) => row.getAttribute("data-device"));
const row = (id: string) => host.querySelector(`[data-device="${id}"]`)!;
const toggle = (id: string) => row(id).querySelector<HTMLButtonElement>("button[aria-expanded]")!;
const buttons = (text: string, within: ParentNode = host) => [...within.querySelectorAll("button")].filter((b) => b.textContent === text);
const press = (el: HTMLElement) => act(async () => el.click());
const pager = () => host.querySelector('[data-settings-group="devices"] [data-pages] > span')?.textContent;
const status = (page: number, pages: number, count: number) => t("settings.devices_page_status", { page, pages, count });
const type = (value: string) => act(async () => {
  const input = host.querySelector("input")!;
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
});

describe("five devices", () => {
  it("is one line each, with no sign-out in sight and no search or pages", async () => {
    await mount(many(5));
    expect(rows()).toHaveLength(5);
    expect(host.querySelector("input")).toBeNull();
    expect(host.querySelector("[data-pages]")).toBeNull();
    expect(buttons(t("settings.revoke"))).toHaveLength(0);
    expect(host.textContent).not.toContain(t("settings.kind_web"));
  });

  it("opens one at a time, and signs a device out after one question", async () => {
    await mount(many(5));
    await press(toggle("dev-1"));
    expect(toggle("dev-1").getAttribute("aria-expanded")).toBe("true");
    expect(row("dev-1").textContent).toContain(t("settings.kind_web"));
    await press(toggle("dev-2"));
    expect(toggle("dev-1").getAttribute("aria-expanded")).toBe("false");

    await press(buttons(t("settings.revoke"), row("dev-2"))[0]);
    expect(row("dev-2").textContent).toContain(t("settings.sign_out_note"));
    expect(hub.calls.filter((call) => call.startsWith("DELETE"))).toEqual([]);
    await press(buttons(t("settings.confirm_revoke"), row("dev-2"))[0]);
    expect(hub.calls).toContain("DELETE /auth/tokens/dev-2");
    expect(ids()).toEqual(["dev-0", "dev-1", "dev-3", "dev-4"]);
    expect(host.textContent).toContain(t("settings.revoked_title", { count: 1 }));
  });

  it("offers this browser no sign-out", async () => {
    await mount(many(2));
    expect(row("dev-0").textContent).toContain(t("settings.this_browser"));
    await press(toggle("dev-0"));
    expect(buttons(t("settings.revoke"), row("dev-0"))).toHaveLength(0);
  });

  it("puts the sign-out on the row of a device unused for two weeks, and asks there", async () => {
    await mount([device(0), device(1, { last_seen: before(13) }), device(2, { last_seen: before(15) }),
      device(3, { last_seen: undefined, created_at: before(30) }), device(4, { last_seen: undefined, created_at: undefined })]);
    expect(rows().filter((r) => buttons(t("settings.revoke"), r).length > 0).map((r) => r.getAttribute("data-device"))).toEqual(["dev-2", "dev-3"]);
    await press(buttons(t("settings.revoke"), row("dev-2"))[0]);
    expect(row("dev-2").textContent).toContain(t("settings.sign_out_note"));
    expect(toggle("dev-2").getAttribute("aria-expanded")).toBe("false");
    await press(buttons(t("settings.confirm_revoke"), row("dev-2"))[0]);
    expect(hub.calls).toContain("DELETE /auth/tokens/dev-2");
  });

  it("takes the question back with Cancel", async () => {
    await mount([device(0), device(1, { last_seen: before(20) })]);
    await press(buttons(t("settings.revoke"), row("dev-1"))[0]);
    // the question takes a line of its own, and the keyboard goes to it and back
    expect(document.activeElement?.textContent).toBe(t("common.cancel"));
    await press(buttons(t("common.cancel"), row("dev-1"))[0]);
    expect(document.activeElement?.textContent).toBe(t("settings.revoke"));
    expect(row("dev-1").textContent).not.toContain(t("settings.sign_out_note"));
    expect(hub.calls.filter((call) => call.startsWith("DELETE"))).toEqual([]);
  });
});

describe("a limited key", () => {
  it("says what it may do in words, keeps ids for the opened row, and warns in amber when it is too broad", async () => {
    await mount([device(0),
      device(1, { name: "Ticket radar", kind: "other", role: "scoped", scopes: ["inbox.ingest", "decisions.write"] }),
      device(2, { name: "Lab runner", kind: "other", role: "scoped", scopes: ["a2a.lease:lab-runner"] }),
      device(3, { name: "Old callback", kind: "other", role: "scoped", scopes: ["a2a.callback"] }),
      device(4, { name: "Reader", kind: "other", role: "scoped", scopes: ["agents.read"] }),
      device(5, { name: "Watch", kind: "watch", role: "answer" })]);
    expect(row("dev-1").textContent).toContain(`${t("settings-scoped-device.scope_inbox")} · ${t("settings-scoped-device.scope_decisions")}`);
    expect(row("dev-2").textContent).not.toContain("lab-runner");
    expect(row("dev-3").querySelector(".text-attention")?.textContent).toBe(t("settings-scoped-device.scope_a2a_callback"));
    // a scope with no words is not spelled on the closed row
    expect(row("dev-4").textContent).toContain(t("settings.role_scoped"));
    expect(row("dev-4").textContent).not.toContain("agents.read");
    expect(row("dev-5").textContent).toContain(t("settings.role_answer"));
    expect(host.querySelector("[data-broad-scope]")).toBeNull();

    await press(toggle("dev-2"));
    expect(row("dev-2").textContent).toContain(`${t("settings-scoped-device.scope_a2a_lease")} · lab-runner`);
    // said once: the opened row's line, not the line and the detail both
    expect(row("dev-2").textContent!.split(t("settings-scoped-device.scope_a2a_lease"))).toHaveLength(2);
    await press(toggle("dev-3"));
    expect(row("dev-3").querySelector('[data-broad-scope="a2a.callback"]')?.textContent).toBe(t("settings-scoped-device.broad_callback"));
  });
});

describe("twenty devices", () => {
  const twenty = () => {
    const tokens = many(20);
    tokens[3] = { ...tokens[3], name: "Pocket", kind: "phone" };
    tokens[17] = { ...tokens[17], name: "Feed", kind: "other", role: "scoped", scopes: ["inbox.ingest"] };
    return tokens;
  };

  it("goes in pages of ten", async () => {
    await mount(twenty());
    expect(ids()).toHaveLength(10);
    expect(pager()).toBe(status(1, 2, 20));
    expect(buttons(t("settings.previous"))[0].disabled).toBe(true);
    await press(buttons(t("settings.next"))[0]);
    expect(ids()).toHaveLength(10);
    expect(ids()[0]).toBe("dev-10");
    expect(buttons(t("settings.next"))[0].disabled).toBe(true);
  });

  it("is searched by name, kind and what a key may do, from page one", async () => {
    await mount(twenty());
    await press(buttons(t("settings.next"))[0]);
    await type("pock");
    expect(ids()).toEqual(["dev-3"]);
    await type(t("settings.kind_phone"));
    expect(ids()).toEqual(["dev-3"]);
    await type(t("settings-scoped-device.scope_inbox"));
    expect(ids()).toEqual(["dev-17"]);
    await type("inbox.ingest");
    expect(ids()).toEqual(["dev-17"]);
    await type("no such device");
    expect(host.textContent).toContain(t("settings.no_device_match"));
    await press(buttons(t("settings.clear_search"))[0]);
    expect(pager()).toBe(status(1, 2, 20));
  });

  it("keeps room for a sign-out only on a page that shows one, so no row has an empty column beside it", async () => {
    const tokens = many(20);
    tokens[15] = { ...tokens[15], last_seen: before(30) };
    await mount(tokens);
    const beside = (id: string) => toggle(id).nextElementSibling;
    expect(beside("dev-1")).toBeNull();
    await press(buttons(t("settings.next"))[0]);
    expect(beside("dev-15")?.textContent).toBe(t("settings.revoke"));
    expect(beside("dev-11")?.textContent).toBe("");
  });

  it("searches from eight devices on", async () => {
    await mount(many(8));
    expect(host.querySelector("input")).not.toBeNull();
  });

  it("stays on one page up to twelve", async () => {
    await mount(many(12));
    expect(ids()).toHaveLength(12);
    expect(host.querySelector("[data-pages]")).toBeNull();
  });
});

describe("a hundred devices", () => {
  it("shows ten, and folds the signed-out ones behind one line with their own pages", async () => {
    const gone = Array.from({ length: 30 }, (_, n) => device(200 + n, { revoked_at: before(1, n * 60_000) }));
    await mount([...many(100), ...gone]);
    expect(rows()).toHaveLength(10);
    expect(pager()).toBe(status(1, 10, 100));
    const fold = buttons(t("settings.revoked_title", { count: 30 }))[0];
    expect(fold.getAttribute("aria-expanded")).toBe("false");
    await press(fold);
    const signedOut = host.querySelector('[data-settings-group="devices-signed-out"]')!;
    expect(rows(signedOut)).toHaveLength(10);
    expect(signedOut.querySelector("[data-pages] > span")?.textContent).toBe(status(1, 3, 30));
    await press(toggle("dev-200"));
    expect(buttons(t("settings.revoke"), row("dev-200"))).toHaveLength(0);
  });

  it("keeps a page that still has rows when the last one of the last page is signed out", async () => {
    await mount(many(21));
    await press(buttons(t("settings.next"))[0]);
    await press(buttons(t("settings.next"))[0]);
    expect(ids()).toEqual(["dev-20"]);
    await press(toggle("dev-20"));
    await press(buttons(t("settings.revoke"), row("dev-20"))[0]);
    await press(buttons(t("settings.confirm_revoke"), row("dev-20"))[0]);
    expect(ids()).toHaveLength(10);
    expect(pager()).toBe(status(2, 2, 20));
  });
});
