// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { A2APeer } from "../../lib/types";
const a2a = vi.hoisted(() => ({ peers: vi.fn(), approve: vi.fn(), update: vi.fn() }));
vi.mock("../../lib/peer-a2a", async (original) => ({
  ...(await original<typeof import("../../lib/peer-a2a")>()),
  listPeers: a2a.peers, approveA2ACard: a2a.approve, updateA2APeer: a2a.update,
}));
import { Connections } from "./Connections";
vi.mock("../../ui/atoms", async (importActual) => ({ ...(await importActual<typeof import("../../ui/atoms")>()), toast: vi.fn() }));
vi.mock("../../lib/outbox", async (importActual) => ({ ...(await importActual<typeof import("../../lib/outbox")>()), prefillPersona: vi.fn(async () => {}) }));

import { prefillPersona } from "../../lib/outbox";
import { t } from "../../i18n";
import { toast } from "../../ui/atoms";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const SECRET = "example-secret-never-shown";
const base = { endpoint_url: "", capabilities: [], has_auth_token: false, enabled: true, created_at: "", updated_at: "" };
const scheme = { id: "bearer", kind: "httpAuth", detail: "bearer", supported: true };
const approved: A2APeer = {
  ...base, id: "research", name: "Research desk", binding: "standard-a2a-v1", trust_zone: "external", egress_policy: "public_only",
  interface_url: "https://research.example.com/a2a", protocol_binding: "JSONRPC",
  skills: [{ id: "summarize", name: "Summarize papers", description: "Reads and summarizes" }],
  security_schemes: [scheme, { id: "key", kind: "apiKey", detail: "query api_key", supported: true, warning: "api_key_in_query" }],
  credentials: [{ scheme_id: "bearer", kind: "bearer", has_credential: true, interface_origin: "https://research.example.com", fingerprint: "1a2b3c4d9999", expires_at: "2027-01-01T00:00:00Z" }],
  jws: { mode: "verify_if_present", status: "verified", kid: "key-1" }, card_sha256: "aaa", approved_sha256: "aaa", review: { state: "approved" },
};
const pending: A2APeer = {
  ...approved, id: "translator", name: "Translator", card_sha256: "bbbbbbbbbbbbbbbb", approved_sha256: "ccc",
  card_url: "https://translate.example.org/.well-known/agent-card.json",
  review: { state: "pending_review", changed: ["interfaces", "securitySchemes"], detected_at: "2026-12-10T08:00:00Z" },
  credentials: [], skills: [],
};
const lease: A2APeer = { ...base, id: "lab-runner", name: "Lab runner", binding: "reverse-pull-lease", trust_zone: "paired",
  lease: { scope: "a2a.lease:lab-runner", active_leases: 2, last_pull_at: "2026-12-10T09:00:00Z" } };
const legacy: A2APeer = { ...base, id: "helper", name: "团队助手", capabilities: ["send_message"], has_auth_token: true, endpoint_url: "https://peer.example.com/a2a" };

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  a2a.peers.mockResolvedValue({ peers: [approved, pending, lease, legacy] });
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.clearAllMocks();
});

const render = (focus: string | null = null) => act(async () => root.render(<Connections focus={focus} />));
const peerCard = (id: string) => host.querySelector(`[data-a2a-peer="${id}"]`)!;
const button = (scope: ParentNode, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent?.trim() === text) as HTMLButtonElement;
const line = (id: string) => peerCard(id).querySelector<HTMLButtonElement>("button[aria-expanded]")!;
const press = (el: HTMLElement) => act(async () => el.click());
const open = (id: string) => press(line(id));
const group = (anchor: string) => host.querySelector(`[data-settings-group="${anchor}"]`)!;
const shownIn = (anchor: string) => [...(group(anchor)?.querySelectorAll("[data-a2a-peer]") ?? [])].map((row) => row.getAttribute("data-a2a-peer"));

describe("the external Agents", () => {
  it("shows how each peer is reached and what is stored for it once it is opened, never a secret", async () => {
    await render();
    await open("research");
    const research = peerCard("research");
    expect(research.querySelector("[data-a2a-binding]")?.textContent).toBe("直接连接");
    expect(research.querySelector("[data-a2a-zone]")?.textContent).toBe("第三方提供");
    expect(research.querySelector("[data-a2a-jws]")?.textContent).toBe("签名已验证 · key-1");
    expect(research.querySelector("[data-a2a-egress]")?.textContent).toBe("访问范围：仅公网");
    expect(research.querySelector('[data-a2a-skill="summarize"]')?.textContent).toBe("Summarize papers");
    const bearer = research.querySelector('[data-a2a-scheme="bearer"]')!;
    expect(bearer.querySelector('[data-a2a-credential="set"]')?.textContent).toBe("已设置 · 1a2b3c4d");
    expect(bearer.textContent).toContain("仅发送给 https://research.example.com");
    const key = research.querySelector('[data-a2a-scheme="key"]')!;
    expect(key.querySelector('[data-a2a-credential="missing"]')).not.toBeNull();
    expect(key.querySelector('[data-a2a-warning="api_key_in_query"]')?.textContent).toContain("查询参数");
    expect(research.querySelector("[data-a2a-review]")).toBeNull();
    expect(host.textContent).not.toContain(SECRET);
    await open("lab-runner");
    expect(peerCard("lab-runner").querySelector("[data-a2a-binding]")?.textContent).toBe("对方主动连接");
    expect(peerCard("lab-runner").textContent).toContain("2 项委托进行中");
    expect(peerCard("lab-runner").textContent).not.toContain("a2a.lease:lab-runner");
    await open("helper");
    expect(peerCard("helper").querySelector("[data-a2a-binding]")?.textContent).toBe("兼容连接");
    expect(host.textContent).not.toContain("peer:");
  });

  it("warns about a card whose security-critical parts changed, and approves it by the hash shown or disables the peer", async () => {
    a2a.approve.mockResolvedValue({ ...pending, review: { state: "approved" }, approved_sha256: pending.card_sha256 });
    a2a.update.mockResolvedValue({ ...pending, enabled: false });
    await render();
    const warning = peerCard("translator").querySelector('[data-a2a-review="pending_review"]')!;
    expect(warning.getAttribute("data-notice-tone")).toBe("attention");
    expect(peerCard("translator").textContent).toContain("待复核");
    expect(peerCard("translator").textContent).not.toContain("已启用");
    expect(warning.getAttribute("aria-label")).toBe(t("outbox.a2a_review_title"));
    // why they are paused is said once, for all of them
    expect(group("connections-review").textContent).toContain(t("outbox.a2a_review_group_note"));
    expect(warning.textContent).not.toContain(t("outbox.a2a_review_body"));
    expect(warning.textContent).toContain("变更内容：接口（地址）和登录方式");
    expect(warning.textContent).toContain("新名片 bbbbbbbbbbbb");
    const open = warning.querySelector("a")!;
    expect(open.getAttribute("href")).toBe("https://translate.example.org/.well-known/agent-card.json");
    expect(open.getAttribute("rel")).toBe("noopener noreferrer");
    await act(async () => button(warning, "批准新名片").click());
    expect(a2a.approve).toHaveBeenCalledWith("translator", "bbbbbbbbbbbbbbbb");
    expect(toast).toHaveBeenCalledWith("已批准新名片", "ok");
    expect(peerCard("translator").querySelector("[data-a2a-review]")).toBeNull();
  });

  it("disables a paused peer from the warning card", async () => {
    a2a.update.mockResolvedValue({ ...pending, enabled: false });
    await render();
    await press(button(peerCard("translator"), "停用"));
    expect(a2a.update).toHaveBeenCalledWith("translator", { enabled: false });
    await press(button(host, t("outbox.a2a_off", { count: 1 })));
    expect(peerCard("translator").textContent).toContain("已停用");
    expect(button(peerCard("translator"), "停用")).toBeUndefined();
  });
  it("disables from an opened row, and Undo enables it again", async () => {
    a2a.update.mockImplementation(async (_: string, patch: { enabled: boolean }) => ({ ...approved, enabled: patch.enabled }));
    await render();
    await open("research");
    await press(button(peerCard("research"), "停用"));
    const [message, tone, undo] = vi.mocked(toast).mock.calls[0];
    expect([message, tone, undo?.label]).toEqual([t("outbox.a2a_peer_disabled_done"), "ok", t("outbox.a2a_undo")]);
    expect(shownIn("connections")).not.toContain("research");
    await act(async () => void undo!.run());
    expect(a2a.update).toHaveBeenLastCalledWith("research", { enabled: true });
    expect(shownIn("connections")).toContain("research");
  });
  it("says why in full inside a disabled peer that still waits for review", async () => {
    a2a.peers.mockResolvedValue({ peers: [{ ...pending, enabled: false }] });
    await render("translator");
    const warning = peerCard("translator").querySelector('[data-a2a-review="pending_review"]')!;
    expect(warning.textContent).toContain(t("outbox.a2a_review_body"));
    expect(button(warning, "批准新名片")).toBeDefined();
    expect(button(warning, "停用")).toBeUndefined();
  });
  it("locates a connection without issuing a token or changing it", async () => {
    await render("lab-runner");
    expect(peerCard("lab-runner").className).toContain("shadow-[inset_0_0_0_1px_var(--accent)]");
    expect(line("lab-runner").getAttribute("aria-expanded")).toBe("true");
    expect(a2a.update).not.toHaveBeenCalled();
    expect(a2a.approve).not.toHaveBeenCalled();
    expect(host.querySelector("dialog, [data-a2a-task]")).toBeNull();
  });

  it("starts with a conversation and keeps manual setup behind the menu", async () => {
    a2a.peers.mockResolvedValue({ peers: [] });
    await render();
    expect(host.textContent).toContain("还没有连接外部助手");
    expect(button(host, "在主对话中连接")).toBeDefined();
    await act(async () => button(host, "在主对话中连接").click());
    // the main chat opens with the request written in its box, for the owner to send
    expect(prefillPersona).toHaveBeenCalledWith("我想连接一个外部助手，请帮我设置好。");
    await press(host.querySelector<HTMLButtonElement>(`[aria-label="${t("outbox.a2a_more")}"]`)!);
    const items = [...document.body.querySelectorAll('[role="menuitem"]')].map((item) => item.textContent);
    expect(items).toEqual([t("outbox.a2a_add_standard"), t("outbox.a2a_add_lease"), t("outbox.refresh"), t("todos.delegations")]);
  });

  it("keeps each closed row to names and words: no id, address, signature or header", async () => {
    await render();
    for (const raw of ["https://", "key-1", "lab-runner", "JSONRPC", "api_key", "Authorization"]) {
      expect(host.textContent).not.toContain(raw);
    }
    expect(host.querySelector("[data-a2a-jws], [data-a2a-schemes], [data-a2a-scheme]")).toBeNull();
    // what is under way says more than the description
    expect(peerCard("lab-runner").textContent).toContain("2 项委托进行中");
  });

  it("puts the one that needs review first and apart, and counts it once", async () => {
    await render();
    expect(shownIn("connections-review")).toEqual(["translator"]);
    expect(shownIn("connections")).toEqual(["research", "lab-runner", "helper"]);
    expect(host.querySelectorAll('[data-a2a-peer="translator"]')).toHaveLength(1);
    expect(host.querySelector("[data-a2a-summary]")?.textContent).toBe(
      `${t("outbox.a2a_enabled_count", { count: 3 })} · ${t("outbox.a2a_review_count", { count: 1 })}`);
    expect(group("connections-review").querySelector("h2")?.textContent).toBe(t("outbox.a2a_review_group", { count: 1 }));
    expect(group("connections").querySelector("h2")?.textContent).toBe(t("outbox.a2a_others"));
  });
});

describe("twenty external Agents", () => {
  const peer = (n: number, over: Partial<A2APeer> = {}): A2APeer => ({ ...approved, id: `peer-${n}`, name: `Peer ${n}`, description: `Desk number ${n}`, skills: [], ...over });
  const twenty = Array.from({ length: 20 }, (_, n) => peer(n, n === 17 ? { skills: [{ id: "translate", name: "Translate contracts" }] } : {}));
  const off = Array.from({ length: 5 }, (_, n) => peer(100 + n, { enabled: false }));
  const type = (value: string) => act(async () => {
    const input = host.querySelector("input")!;
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const pageStatus = () => group("connections").querySelector("[data-pages] > span")?.textContent;

  beforeEach(() => a2a.peers.mockResolvedValue({ peers: [...twenty, ...off] }));

  it("shows ten and folds the disabled ones behind one line", async () => {
    await render();
    expect(shownIn("connections")).toHaveLength(10);
    expect(pageStatus()).toBe(t("outbox.a2a_page_status", { page: 1, pages: 2, count: 20 }));
    const fold = button(host, t("outbox.a2a_off", { count: 5 }));
    expect(fold.getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector('[data-a2a-peer="peer-100"]')).toBeNull();
    await press(fold);
    expect(shownIn("connections-off")).toHaveLength(5);
  });

  it("is searched by name, description and skill, from page one, and says when nothing matches", async () => {
    await render();
    await press(button(group("connections"), t("settings.next")));
    await type("contracts");
    expect(shownIn("connections")).toEqual(["peer-17"]);
    await type("number 3");
    expect(shownIn("connections")).toEqual(["peer-3"]);
    await type("nobody");
    expect(host.textContent).toContain(t("outbox.a2a_no_match"));
    expect(shownIn("connections")).toEqual([]);
    await press(button(host, t("settings.clear_search")));
    expect(pageStatus()).toBe(t("outbox.a2a_page_status", { page: 1, pages: 2, count: 20 }));
  });

  it("has no search box for seven of them", async () => {
    a2a.peers.mockResolvedValue({ peers: twenty.slice(0, 7) });
    await render();
    expect(host.querySelector("input")).toBeNull();
    expect(host.querySelector("[data-pages]")).toBeNull();
  });

  it("opens the page and the row a link names", async () => {
    await render("peer-15");
    expect(shownIn("connections")).toContain("peer-15");
    expect(line("peer-15").getAttribute("aria-expanded")).toBe("true");
    expect(pageStatus()).toBe(t("outbox.a2a_page_status", { page: 2, pages: 2, count: 20 }));
  });

  it("opens the fold that holds a linked disabled one", async () => {
    await render("peer-103");
    expect(line("peer-103").getAttribute("aria-expanded")).toBe("true");
  });
});

it("keeps issuer and direct-write shortcuts off managed connections", async () => {
  a2a.peers.mockResolvedValue({ peers: [{ ...lease, managed: true }, { ...pending, managed: true }, { ...approved, managed: true }] });
  await render();
  await open("lab-runner");
  expect(host.querySelector("[data-a2a-lease]")).toBeTruthy();
  expect(host.querySelector("[data-a2a-lease] button, [data-a2a-review] button")).toBeNull();
  await open("research");
  expect(button(peerCard("research"), "停用")).toBeUndefined();
});
