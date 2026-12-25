// The external collaboration view's logic (lib/peer-a2a.ts): the one timeline of delegated tasks and supervised to-dos,
// the names and tones of bindings and states, warning and error codes in words, artifact parts as the page draws them,
// credential drafts, and the routes it calls.
import { afterEach, describe, expect, it, vi } from "vitest";
import type { A2ASecurityScheme } from "./types";

const hub = vi.hoisted(() => ({ calls: [] as { path: string; method?: string; json?: unknown }[], reply: undefined as unknown, fail: null as unknown }));
vi.mock("./api", async (original) => {
  const real = await original<typeof import("./api")>();
  return {
    ...real,
    api: vi.fn(async (path: string, init: { method?: string; json?: unknown } = {}) => {
      hub.calls.push({ path, ...init });
      if (hub.fail) throw hub.fail;
      return hub.reply;
    }),
  };
});

import { ApiError } from "./api";
import {
  a2aArtifactViews, a2aBindingKey, a2aChangedKey, a2aErrorCode, a2aErrorText, a2aPartView, a2aStrongWarning,
  a2aTokenHost, a2aV1StateKey, a2aV1Tone, a2aWarning,
  a2aWarningText, approveA2ACard, clipText, createA2APeer, credentialInput, credentialKindFor, discoverA2A, draftState,
  leaseEndpoints, leaseScope, peerBinding, putA2ACredential, safeHref, testA2APeer,
} from "./peer-a2a";

afterEach(() => {
  hub.calls = [];
  hub.reply = undefined;
  hub.fail = null;
});

describe("names and tones", () => {
  it("reads a peer without a binding as a legacy push one", () => {
    expect(peerBinding({})).toBe("persona-push-v1");
    expect(a2aBindingKey(undefined)).toBe("push");
    expect(a2aBindingKey("standard-a2a-v1")).toBe("standard");
    expect(a2aBindingKey("reverse-pull-lease")).toBe("lease");
    expect(a2aBindingKey("grpc-v2")).toBe("");
  });

  it("names A2A v1.0 states and gives them a tone", () => {
    expect(a2aV1StateKey("TASK_STATE_INPUT_REQUIRED")).toBe("input_required");
    expect(a2aV1StateKey("TASK_STATE_FUTURE")).toBe("");
    expect(a2aV1Tone("TASK_STATE_WORKING")).toBe("wait");
    expect(a2aV1Tone("TASK_STATE_AUTH_REQUIRED")).toBe("attention");
    expect(a2aV1Tone("TASK_STATE_REJECTED")).toBe("bad");
    expect(a2aV1Tone("TASK_STATE_COMPLETED")).toBe("ok");
    expect(a2aV1Tone("TASK_STATE_CANCELED")).toBe("plain");
    expect(a2aChangedKey("securitySchemes")).toBe("security_schemes");
    expect(a2aChangedKey("somethingElse")).toBe("");
  });
});

describe("warning and error codes", () => {
  it("maps known warning codes to words, the strong ones marked", () => {
    expect(a2aWarning("api_key_in_query")).toMatchObject({ key: "outbox.a2a_warn_api_key_in_query", strong: true });
    expect(a2aWarning("no_supported_binding")?.strong).toBe(true);
    expect(a2aWarning("deprecated_oauth_flow:implicit")).toEqual({ key: "outbox.a2a_warn_deprecated_oauth_flow", vars: { flow: "implicit" }, strong: false });
    expect(a2aWarning("unsupported_scheme:openIdConnect")?.vars).toEqual({ scheme: "openIdConnect" });
    expect(a2aStrongWarning("api_key_in_query")).toBe(true);
    expect(a2aStrongWarning("unsupported_scheme:mtls")).toBe(false);
    expect(a2aWarningText("deprecated_oauth_flow:implicit")).toContain("implicit");
    expect(a2aWarningText("api_key_in_query")).toContain("查询参数");
  });

  it("shows an unknown warning code as it came", () => {
    expect(a2aWarning("card_from_the_future")).toBeNull();
    expect(a2aWarningText("card_from_the_future")).toBe("card_from_the_future");
  });

  it("branches on the manager's stable error codes and says them in words", () => {
    const changed = new ApiError(409, "card changed", { code: "a2a_card_changed" });
    expect(a2aErrorCode(changed)).toBe("a2a_card_changed");
    expect(a2aErrorText(changed)).toContain("重新读取");
    expect(a2aErrorCode(new ApiError(409, "x", { code: "conflict" }))).toBe("");
    expect(a2aErrorCode(new Error("x"))).toBe("");
    expect(a2aErrorText(new ApiError(400, "bad url", { code: "invalid" }))).toBe("bad url");
  });
});

describe("artifact parts", () => {
  it("clips text and JSON, pretty-prints data, and counts bytes", () => {
    const long = "字".repeat(5000);
    expect(clipText(long)).toEqual({ text: "字".repeat(4000), clipped: true });
    expect(a2aPartView({ kind: "text", text: "ok" })).toEqual({ kind: "text", text: "ok", clipped: false });
    expect(a2aPartView({ kind: "data", data: { a: 1 } }).text).toBe('{\n  "a": 1\n}');
    expect(a2aPartView({ kind: "data", text: '{"b":[1,2]}' }).text).toBe('{\n  "b": [\n    1,\n    2\n  ]\n}');
    expect(a2aPartView({ kind: "data", data: { big: "x".repeat(5000) } }).clipped).toBe(true);
    expect(a2aPartView({ kind: "raw", bytes: 2048, media_type: "image/png" })).toMatchObject({ kind: "raw", bytes: 2048, mediaType: "image/png" });
  });

  it("links only web addresses", () => {
    expect(a2aPartView({ kind: "url", url: "https://files.example.com/report.pdf" }).href).toBe("https://files.example.com/report.pdf");
    expect(a2aPartView({ kind: "url", url: "javascript:alert(1)" }).href).toBeUndefined();
    expect(safeHref("data:text/html,x")).toBe("");
    expect(safeHref("not a url")).toBe("");
  });

  it("reads a delegated task's artifacts", () => {
    expect(a2aArtifactViews([{ artifact_id: "a1", name: "Report", parts: [{ kind: "text", text: "done" }], updated_at: "" }]))
      .toEqual([{ id: "a1", name: "Report", description: undefined, parts: [{ kind: "text", text: "done", clipped: false }] }]);
    expect(a2aArtifactViews(undefined)).toEqual([]);
  });
});

describe("credentials", () => {
  const scheme = (kind: string, detail = "", supported = true): A2ASecurityScheme => ({ id: kind, kind, detail, supported });

  it("picks the credential a supported scheme takes", () => {
    expect(credentialKindFor(scheme("httpAuth", "bearer"))).toBe("bearer");
    expect(credentialKindFor(scheme("httpAuth", "Basic"))).toBe("basic");
    expect(credentialKindFor(scheme("apiKey", "header X-API-Key"))).toBe("api_key");
    expect(credentialKindFor(scheme("oauth2", "https://auth.example.org/token"))).toBe("oauth2_client_credentials");
    expect(credentialKindFor(scheme("openIdConnect"))).toBeNull();
    expect(credentialKindFor(scheme("apiKey", "", false))).toBeNull();
  });

  it("sends a draft only when it is complete", () => {
    expect(draftState("basic", undefined)).toBe("empty");
    expect(draftState("basic", { username: "ops" })).toBe("partial");
    expect(draftState("basic", { username: "ops", password: " " })).toBe("partial");
    expect(credentialInput("basic", { username: "ops" })).toBeNull();
    expect(credentialInput("basic", { username: " ops ", password: "pw" })).toEqual({ kind: "basic", username: "ops", password: "pw" });
    expect(credentialInput("bearer", { token: "tok" })).toEqual({ kind: "bearer", token: "tok" });
    expect(credentialInput("api_key", { key: "k" })).toEqual({ kind: "api_key", key: "k" });
    expect(credentialInput("oauth2_client_credentials", { client_id: "id", client_secret: "s", scopes: "read, write  tasks" }, true)).toEqual({
      kind: "oauth2_client_credentials", client_id: "id", client_secret: "s", scopes: ["read", "write", "tasks"], confirm_token_url: true,
    });
    expect(credentialInput("oauth2_client_credentials", { client_id: "id", client_secret: "s" })).toEqual({ kind: "oauth2_client_credentials", client_id: "id", client_secret: "s" });
  });

  it("finds the host of a cross-site token URL to confirm", () => {
    expect(a2aTokenHost(new ApiError(409, "x", { code: "a2a_token_url_unconfirmed", token_url: "https://login.example.org/oauth/token" }))).toBe("login.example.org");
    expect(a2aTokenHost(new ApiError(409, "x", { token_host: "login.example.org" }))).toBe("login.example.org");
    expect(a2aTokenHost(new ApiError(409, "x", {}), scheme("oauth2", "https://auth.example.net/token"))).toBe("auth.example.net");
    expect(a2aTokenHost(new ApiError(409, "x", {}))).toBe("");
  });
});

describe("routes", () => {
  it("calls the manager's A2A routes with the contract's bodies", async () => {
    hub.reply = { card_url: "https://agent.example.com/.well-known/agent-card.json" };
    const found = await discoverA2A({ url: "https://agent.example.com", egress_policy: "public_only", jws_mode: "required" });
    expect(found).toMatchObject({ interfaces: [], skills: [], security_schemes: [], warnings: [] });
    hub.reply = {};
    await createA2APeer({ id: "lease-bot", name: "Lease bot", binding: "reverse-pull-lease", trust_zone: "paired" });
    await putA2ACredential("helper", "bearer auth", { kind: "bearer", token: "t" });
    await approveA2ACard("helper", "abc");
    await testA2APeer("helper");
    expect(hub.calls).toEqual([
      { path: "/a2a/discover", method: "POST", json: { url: "https://agent.example.com", egress_policy: "public_only", jws_mode: "required" } },
      { path: "/a2a/peers", method: "POST", json: { id: "lease-bot", name: "Lease bot", binding: "reverse-pull-lease", trust_zone: "paired" } },
      { path: "/a2a/peers/helper/credentials/bearer%20auth", method: "PUT", json: { kind: "bearer", token: "t" } },
      { path: "/a2a/peers/helper/approve-card", method: "POST", json: { card_sha256: "abc" } },
      { path: "/a2a/peers/helper/test", method: "POST", json: {} },
    ]);
  });

  it("gives a pull-lease peer its scope and its three endpoints on this hub", () => {
    expect(leaseScope("lab-runner")).toBe("a2a.lease:lab-runner");
    expect(leaseEndpoints("lab runner", "https://hub.example.com")).toEqual({
      pull: "https://hub.example.com/api/v1/a2a/lease/lab%20runner/pull",
      renew: "https://hub.example.com/api/v1/a2a/lease/tasks/{task_id}/renew",
      report: "https://hub.example.com/api/v1/a2a/lease/tasks/{task_id}/report",
    });
  });
});
