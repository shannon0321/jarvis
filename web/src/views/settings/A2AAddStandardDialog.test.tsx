// @vitest-environment jsdom
// Add a Standard A2A Agent (A2AAddStandardDialog), against a made-up manager: the card is read with no credential and
// reviewed (a key in the URL query is a strong warning), the peer is added pinned to the reviewed card's hash and each
// credential is stored write-only through password fields whose values never show as text; a card that changed since
// the review is read again and reviewed again with the typed secrets dropped; a token URL on another site needs the
// owner's yes; then the connection is tested.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { A2ADiscovery } from "../../lib/types";
import { pressEscape, pressOutside } from "../../test-support/stray-close";

type Call = { path: string; method?: string; json?: Record<string, unknown> };
const hub = vi.hoisted(() => ({
  calls: [] as Call[],
  discoveries: [] as unknown[],
  failPeerOnce: null as null | { status: number; body: Record<string, unknown> },
  failCredentialOnce: null as null | { status: number; body: Record<string, unknown> },
}));
vi.mock("../../lib/api", async (original) => {
  const real = await original<typeof import("../../lib/api")>();
  return {
    ...real,
    api: vi.fn(async (path: string, init: { method?: string; json?: Record<string, unknown> } = {}) => {
      hub.calls.push({ path, ...init });
      if (path === "/a2a/discover") return hub.discoveries.shift();
      if (path === "/a2a/peers" && init.method === "POST") {
        if (hub.failPeerOnce) {
          const { status, body } = hub.failPeerOnce;
          hub.failPeerOnce = null;
          throw new real.ApiError(status, "refused", body);
        }
        return { id: init.json!.id, name: init.json!.name, binding: "standard-a2a-v1", enabled: true, endpoint_url: "", capabilities: [], has_auth_token: false, created_at: "", updated_at: "" };
      }
      const cred = path.match(/^\/a2a\/peers\/([^/]+)\/credentials\/([^/]+)$/);
      if (cred && init.method === "PUT") {
        if (hub.failCredentialOnce) {
          const { status, body } = hub.failCredentialOnce;
          hub.failCredentialOnce = null;
          throw new real.ApiError(status, "confirm the token URL", body);
        }
        return { scheme_id: decodeURIComponent(cred[2]), kind: init.json!.kind, has_credential: true, interface_origin: "https://research.example.com", fingerprint: "9f8e7d6c5b4a" };
      }
      if (path.endsWith("/test")) return { ok: true, card: "ok", auth: "ok" };
      throw new real.ApiError(404, "not found", {});
    }),
  };
});

import { A2AAddStandardDialog } from "./A2AAddStandardDialog";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const BEARER = "example-bearer-value-123";
const PASSWORD = "example-password-456";
const API_KEY = "example-api-key-789";

function discovery(over: Partial<A2ADiscovery> = {}): A2ADiscovery {
  return {
    card_url: "https://research.example.com/.well-known/agent-card.json", card_sha256: "sha-1", security_sha256: "sec-1",
    suggested_id: "research-desk", name: "Research desk", description: "Summarizes papers.", version: "2.1.0", provider: "Example Labs",
    interfaces: [
      { url: "https://research.example.com/a2a", protocol_binding: "JSONRPC", protocol_version: "1.0", supported: true },
      { url: "https://research.example.com/grpc", protocol_binding: "GRPC", protocol_version: "1.0", supported: false },
    ],
    skills: [{ id: "summarize", name: "Summarize papers", description: "Reads and summarizes", tags: ["research"] }],
    security_schemes: [
      { id: "bearer", kind: "httpAuth", detail: "bearer", supported: true },
      { id: "basic", kind: "httpAuth", detail: "basic", supported: true },
      { id: "key", kind: "apiKey", detail: "query api_key", supported: true, warning: "api_key_in_query" },
      { id: "oidc", kind: "openIdConnect", detail: "https://login.example.org/.well-known/openid-configuration", supported: false, warning: "unsupported_scheme:openIdConnect" },
    ],
    jws: { mode: "verify_if_present", status: "verified", kid: "key-1", thumbprint: "thumb-abc" },
    streaming: true, warnings: ["api_key_in_query", "card_from_the_future"], ...over,
  };
}

let host: HTMLDivElement;
let root: Root;
const onClose = vi.fn();
const onSaved = vi.fn();

beforeEach(() => {
  hub.calls = [];
  hub.discoveries = [];
  hub.failPeerOnce = null;
  hub.failCredentialOnce = null;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.clearAllMocks();
});

const dialog = () => document.querySelector('[role="dialog"]')!;
const testId = (id: string) => document.querySelector(`[data-testid="${id}"]`) as HTMLButtonElement;
const click = (el: HTMLElement) => act(async () => el.click());
function type(input: HTMLInputElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const secret = (scheme: string, field: string) => dialog().querySelector(`[data-a2a-credential-form="${scheme}"] [data-a2a-secret="${field}"]`) as HTMLInputElement;
const plain = (scheme: string, field: string) => dialog().querySelector(`[data-a2a-credential-form="${scheme}"] [data-a2a-field="${field}"]`) as HTMLInputElement;
const posts = (path: string) => hub.calls.filter((c) => c.path === path && c.method === "POST");

async function readCard(url = "https://research.example.com") {
  await act(async () => root.render(<A2AAddStandardDialog open onClose={onClose} onSaved={onSaved} />));
  type(dialog().querySelector('input[type="url"]') as HTMLInputElement, url);
  await click(testId("a2a-read-card"));
}

describe("adding a Standard A2A Agent", () => {
  it("keeps the address and the typed credentials through a press outside and Escape, until it is added", async () => {
    const stray = () => { onClose.mockClear(); pressOutside(); pressEscape(); return onClose.mock.calls.length; };
    hub.discoveries = [discovery()];
    await act(async () => root.render(<A2AAddStandardDialog open onClose={onClose} onSaved={onSaved} />));
    expect(stray()).toBe(2);
    type(dialog().querySelector('input[type="url"]') as HTMLInputElement, "https://research.example.com");
    expect(stray()).toBe(0);
    await click(testId("a2a-read-card"));
    await click(testId("a2a-continue"));
    type(secret("bearer", "token"), BEARER);
    expect(stray()).toBe(0);
    expect(secret("bearer", "token").value).toBe(BEARER);
    await click(testId("a2a-save"));
    expect(dialog().querySelector('[data-a2a-step="done"]')).not.toBeNull();
    expect(stray()).toBe(2);
  });

  it("reviews the card, saves the peer pinned to its hash, stores each credential write-only and tests the connection", async () => {
    hub.discoveries = [discovery()];
    await readCard();
    expect(hub.calls[0]).toEqual({ path: "/a2a/discover", method: "POST", json: { url: "https://research.example.com", egress_policy: "public_only", jws_mode: "verify_if_present" } });
    expect(dialog().getAttribute("aria-labelledby")).toBeTruthy();
    const review = dialog().querySelector("[data-a2a-discovery]")!;
    expect(review.textContent).toContain("Research desk");
    expect(review.textContent).toContain("版本 2.1.0");
    expect(review.textContent).toContain("提供方：Example Labs");
    expect(review.querySelectorAll('[data-a2a-interface="supported"]')).toHaveLength(1);
    expect(review.querySelectorAll('[data-a2a-interface="unsupported"]')).toHaveLength(1);
    expect(review.querySelector('[data-a2a-skill="summarize"]')?.textContent).toContain("Summarize papers");
    expect(review.querySelector("[data-a2a-jws]")?.textContent).toBe("签名已验证 · key-1");
    expect(review.textContent).toContain("支持流式进度");
    // the query API key is a strong warning, drawn as a notice; an unknown code is shown as it came
    const strong = review.querySelector(':scope > [data-a2a-warning="api_key_in_query"]')!;
    expect(strong.getAttribute("data-notice-tone")).toBe("attention");
    expect(strong.textContent).toContain("查询参数");
    expect(review.textContent).toContain("card_from_the_future");
    expect(review.querySelector('[data-a2a-scheme="oidc"]')?.textContent).toContain("Persona 暂不支持用 openIdConnect 登录");

    await click(testId("a2a-continue"));
    expect((dialog().querySelector("input.font-mono") as HTMLInputElement).value).toBe("research-desk");
    const secrets = [...dialog().querySelectorAll<HTMLInputElement>("[data-a2a-secret]")];
    expect(secrets.map((s) => s.dataset.a2aSecret)).toEqual(["token", "password", "key"]);
    for (const s of secrets) {
      expect(s.type).toBe("password");
      expect(s.getAttribute("autocomplete")).toBe("new-password");
      expect(s.getAttribute("data-1p-ignore")).not.toBeNull();
    }
    expect(dialog().querySelector('[data-a2a-skipped="oidc"]')).not.toBeNull();
    type(secret("bearer", "token"), BEARER);
    type(plain("basic", "username"), "ops");
    expect(testId("a2a-save").disabled).toBe(true); // basic half filled
    expect(dialog().textContent).toContain("请填完");
    type(secret("basic", "password"), PASSWORD);
    type(secret("key", "key"), API_KEY);
    expect(testId("a2a-save").disabled).toBe(false);
    for (const value of [BEARER, PASSWORD, API_KEY]) expect(document.body.textContent).not.toContain(value);

    await click(testId("a2a-save"));
    expect(posts("/a2a/peers")).toEqual([{ path: "/a2a/peers", method: "POST", json: {
      id: "research-desk", name: "Research desk", binding: "standard-a2a-v1", card_url: "https://research.example.com/.well-known/agent-card.json",
      trust_zone: "external", egress_policy: "public_only", jws_mode: "verify_if_present", approved_sha256: "sha-1",
    } }]);
    expect(hub.calls.filter((c) => c.method === "PUT")).toEqual([
      { path: "/a2a/peers/research-desk/credentials/bearer", method: "PUT", json: { kind: "bearer", token: BEARER } },
      { path: "/a2a/peers/research-desk/credentials/basic", method: "PUT", json: { kind: "basic", username: "ops", password: PASSWORD } },
      { path: "/a2a/peers/research-desk/credentials/key", method: "PUT", json: { kind: "api_key", key: API_KEY } },
    ]);
    expect(dialog().querySelector("[data-a2a-step]")?.getAttribute("data-a2a-step")).toBe("done");
    expect(dialog().textContent).toContain("已添加 Research desk（research-desk）。");
    expect(dialog().querySelector('[data-a2a-saved="bearer"]')?.textContent).toContain("已设置 · 9f8e7d6c");
    expect(dialog().querySelectorAll("input")).toHaveLength(0);
    for (const value of [BEARER, PASSWORD, API_KEY]) expect(document.body.innerHTML).not.toContain(value);
    expect(onSaved).toHaveBeenCalled();

    await click(testId("a2a-test"));
    expect(posts("/a2a/peers/research-desk/test")).toHaveLength(1);
    expect(dialog().querySelector('[data-a2a-test="ok"]')?.textContent).toContain("连接正常。");
    expect(dialog().querySelector("[data-a2a-test-auth]")?.textContent).toBe("登录：已通过");
  });

  it("reads a card that changed since the review again, drops what was typed for it, and pins the new hash", async () => {
    hub.discoveries = [discovery(), discovery({ card_sha256: "sha-2", interfaces: [{ url: "https://research.example.net/a2a", protocol_binding: "JSONRPC", protocol_version: "1.0", supported: true }] })];
    hub.failPeerOnce = { status: 409, body: { code: "a2a_card_changed", error: "card changed" } };
    await readCard();
    await click(testId("a2a-continue"));
    type(secret("bearer", "token"), BEARER);
    await click(testId("a2a-save"));
    expect(dialog().textContent).toContain("助手名片在你核对后发生了变化");
    expect(hub.calls.some((c) => c.method === "PUT")).toBe(false);

    await click(testId("a2a-read-again"));
    expect(posts("/a2a/discover")).toHaveLength(2);
    expect(dialog().querySelector("[data-a2a-discovery]")?.getAttribute("data-a2a-discovery")).toBe("sha-2");
    expect(dialog().textContent).toContain("名片在你上次读取后发生了变化");
    expect(dialog().textContent).toContain("https://research.example.net/a2a");
    await click(testId("a2a-continue"));
    expect(secret("bearer", "token").value).toBe("");
    type(secret("bearer", "token"), BEARER);
    await click(testId("a2a-save"));
    expect(posts("/a2a/peers").map((c) => c.json!.approved_sha256)).toEqual(["sha-1", "sha-2"]);
    expect(hub.calls.filter((c) => c.method === "PUT").map((c) => c.path)).toEqual(["/a2a/peers/research-desk/credentials/bearer"]);
  });

  it("asks before a client secret goes to a token URL on another site", async () => {
    hub.discoveries = [discovery({
      security_schemes: [{ id: "oauth", kind: "oauth2", detail: "https://login.example.org/oauth/token", supported: true }], warnings: [],
    })];
    hub.failCredentialOnce = { status: 409, body: { code: "a2a_token_url_unconfirmed", token_url: "https://login.example.org/oauth/token" } };
    await readCard();
    await click(testId("a2a-continue"));
    type(plain("oauth", "client_id"), "persona-client");
    type(secret("oauth", "client_secret"), "example-client-secret");
    type(plain("oauth", "scopes"), "tasks.read tasks.write");
    await click(testId("a2a-save"));
    const confirm = dialog().querySelector('[data-a2a-token-url="login.example.org"]')!;
    expect(confirm.textContent).toContain("将客户端密钥发送到 login.example.org");
    expect(testId("a2a-save").disabled).toBe(true);
    await click(confirm.querySelector('input[type="checkbox"]') as HTMLInputElement);
    await click(testId("a2a-save"));
    expect(posts("/a2a/peers")).toHaveLength(1); // the peer was added once
    expect(hub.calls.filter((c) => c.method === "PUT").map((c) => c.json)).toEqual([
      { kind: "oauth2_client_credentials", client_id: "persona-client", client_secret: "example-client-secret", scopes: ["tasks.read", "tasks.write"] },
      { kind: "oauth2_client_credentials", client_id: "persona-client", client_secret: "example-client-secret", scopes: ["tasks.read", "tasks.write"], confirm_token_url: true },
    ]);
    expect(dialog().querySelector("[data-a2a-step]")?.getAttribute("data-a2a-step")).toBe("done");
  });

  it("refuses a card whose signature failed", async () => {
    hub.discoveries = [discovery({ jws: { mode: "required", status: "failed", error: "no trusted key" } })];
    await readCard();
    expect(dialog().textContent).toContain("名片签名校验未通过，无法添加这个助手。");
    expect(dialog().textContent).toContain("签名校验：no trusted key");
    expect(testId("a2a-continue").disabled).toBe(true);
  });
});
