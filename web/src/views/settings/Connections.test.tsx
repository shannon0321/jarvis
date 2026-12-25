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

const render = () => act(async () => root.render(<Connections focus={null} />));
const peerCard = (id: string) => host.querySelector(`[data-a2a-peer="${id}"]`)!;
const button = (scope: ParentNode, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent?.trim() === text) as HTMLButtonElement;

describe("the external Agents", () => {
  it("shows how each peer is reached and what is stored for it, never a secret", async () => {
    await render();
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
    expect(peerCard("lab-runner").querySelector("[data-a2a-binding]")?.textContent).toBe("对方主动连接");
    expect(peerCard("lab-runner").textContent).toContain("2 项委托进行中");
    expect(peerCard("lab-runner").textContent).not.toContain("a2a.lease:lab-runner");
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
    expect(warning.textContent).toContain("名片已变更");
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
    await act(async () => button(peerCard("translator"), "停用").click());
    expect(a2a.update).toHaveBeenCalledWith("translator", { enabled: false });
    expect(peerCard("translator").textContent).toContain("已停用");
    expect(button(peerCard("translator"), "停用")).toBeUndefined();
  });
  it("locates a connection without issuing a token or changing it", async () => {
    await act(async () => root.render(<Connections focus="lab-runner" />));
    expect(peerCard("lab-runner").className).toContain("shadow-[0_0_0_1px_var(--accent)]");
    expect(a2a.update).not.toHaveBeenCalled();
    expect(a2a.approve).not.toHaveBeenCalled();
    expect(host.querySelector("dialog, [data-a2a-task]")).toBeNull();
  });

  it("starts with a conversation and keeps manual setup available", async () => {
    a2a.peers.mockResolvedValue({ peers: [] });
    await render();
    expect(host.textContent).toContain("还没有连接外部助手");
    expect(button(host, "在主对话中连接")).toBeDefined();
    await act(async () => button(host, "在主对话中连接").click());
    // the main chat opens with the request written in its box, for the owner to send
    expect(prefillPersona).toHaveBeenCalledWith("我想连接一个外部助手，请帮我设置好。");
    await act(async () => button(host, "手动添加").click());
    expect(host.querySelector("[data-testid=a2a-add-lease]")).not.toBeNull();
    expect(host.querySelector("[data-testid=a2a-add-standard]")).not.toBeNull();
  });
});

it("keeps issuer and direct-write shortcuts off managed connections", async () => {
  a2a.peers.mockResolvedValue({ peers: [{ ...lease, managed: true }, { ...pending, managed: true }] });
  await render();
  expect(host.querySelector("[data-a2a-lease]")).toBeTruthy();
  expect(host.querySelector("[data-a2a-lease] button, [data-a2a-review] button")).toBeNull();
});
