import { afterEach, describe, expect, it, vi } from "vitest";
import { initI18n, t } from "../i18n";
import { api, apiBlob, ApiError, errorText, isTransient } from "./api";
import { isOfflineError } from "./feedback";
import { sessionLoadError } from "./session-link";
import { BUILD_HEADER, onServedBuild } from "./served-build";

afterEach(() => vi.unstubAllGlobals());

describe("readable hub errors", () => {
  it.each([
    [503, "assistant_offline", "lib-api.manager_offline"],
  ] as const)("keeps %s %s distinct from a hub outage", async (status, code, key) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
      code, error: "Request failed", detail: "private diagnostic",
    }), { status, headers: { "X-Request-Id": "request-1" } })));
    const error = await api("/assistant", { token: "test-token" }).catch((e: unknown) => e);
    expect(errorText(error)).toBe(t(key));
    expect(isOfflineError(errorText(error))).toBe(false);
    expect(errorText(error)).not.toContain("private diagnostic");
    expect((error as ApiError).requestId).toBe("request-1");
    expect((error as ApiError).body.detail).toBe("private diagnostic");
  });

  it.each([
    new ApiError(404, "entry missing", {}),
    new ApiError(400, "entry missing", { code: "not_found" }),
  ])("explains missing content or an unsupported endpoint: %s", (error) => {
    expect(errorText(error)).toBe(t("lib-api.with_reason", { text: t("lib-api.not_found"), reason: "entry missing" }));
  });

  it.each([
    [new ApiError(404, "not found", {}), "lib-api.not_found"],
    [new ApiError(400, "not_found", {}), "lib-api.not_found"],
    [new ApiError(400, "Not Found\n", {}), "lib-api.not_found"],
    [new ApiError(503, "unavailable", {}), "lib-api.hub_unavailable"],
    [new ApiError(500, "storage.write_failed", {}), "lib-api.server_error"],
  ] as const)("takes no code for a reason: %s", (error, key) => {
    expect(errorText(error)).toBe(t(key));
  });

  it.each([500, 501, 505, 599])("says HTTP %s in plain words with the hub's reason, the status left on the error", (status) => {
    const error = new ApiError(status, "storage failed", {});
    expect(errorText(error)).toBe(`${t("lib-api.server_error")}（storage failed）`);
    expect(errorText(error)).not.toMatch(/HTTP|hub/);
    expect(error.status).toBe(status);
  });

  it.each([502, 503, 504])("explains HTTP %s without claiming the hub is unreachable", (status) => {
    const text = errorText(new ApiError(status, "upstream unavailable", {}));
    expect(text).toBe(`${t("lib-api.hub_unavailable")}（upstream unavailable）`);
    expect(isOfflineError(text)).toBe(false);
  });

  it("shows a decision accept failure's reason without exposing its diagnostic detail", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
      code: "accept_not_taken", error: "every agent on this task has stopped", detail: "private diagnostic",
    }), { status: 502 })));
    const error = await api("/todos/todo_v1/accept", { method: "POST", token: "test-token" }).catch((e: unknown) => e);
    expect(errorText(error)).toBe(`${t("lib-api.hub_unavailable")}（every agent on this task has stopped）`);
    expect(errorText(error)).not.toContain("private diagnostic");
  });

  it.each(["rpc error: code = DeadlineExceeded desc = context deadline exceeded", "the manager answered HTTP status 502", "Post \"http://127.0.0.1:7001/x\": dial tcp 127.0.0.1:7001: connect: connection refused"])("leaves what one program says to another on the error: %s", (reason) => {
    const error = new ApiError(502, reason, {});
    expect(errorText(error)).toBe(t("lib-api.hub_unavailable"));
    expect(error.message).toBe(reason);
  });

  it("keeps authentication and other client errors intact", () => {
    for (const [status, message] of [[401, "invalid token"], [403, "forbidden"], [409, "already exists"], [429, "slow down"], [400, "file not found in upload"]] as const) {
      expect(errorText(new ApiError(status, message, {}))).toBe(message);
    }
  });

  it("maps direct_owner_input_required and API error (attempt N) 503 into plain copy", () => {
    expect(errorText(new ApiError(403, "direct_owner_input_required", { code: "direct_owner_input_required" }))).toBe(
      "这一步必须你本人确认，Persona 不能代点",
    );
    expect(errorText(new ApiError(400, "failed: direct_owner_input_required", {}))).toBe(
      "这一步必须你本人确认，Persona 不能代点",
    );
    expect(errorText(new Error("direct_owner_input_required"))).toBe("这一步必须你本人确认，Persona 不能代点");
    expect(errorText(new Error("API error (attempt 3): upstream overloaded HTTP 503"))).toBe(
      "模型暂时没容量，正在自动重试（第 3 次）",
    );
  });

  it("preserves non-API errors and the existing network explanation", () => {
    expect(errorText(new TypeError("Failed to fetch"))).toBe(t("lib-api.cant_reach_hub"));
    expect(errorText(new Error("invalid token"))).toBe("invalid token");
    expect(errorText("not found")).toBe("not found");
    expect(errorText(null)).toBe("null");
  });

  it("leaves the original error available to callers and session-specific explanations", () => {
    const message = "transcript for session deadbeef not found";
    const error = new ApiError(404, message, { code: "not_found" }, true, "request-1");
    expect(sessionLoadError(error)).toBe("找不到这个会话：可能已经删除，或链接里的 id 不完整");
    expect(error.message).toBe(message);
    expect(error.code).toBe("not_found");
    expect(error.requestId).toBe("request-1");
  });

  it.each([
    [404, '{"error":"not found"}', "lib-api.not_found"],
    [500, "", "lib-api.server_error"],
    [502, "Bad Gateway", "lib-api.hub_unavailable"],
  ] as const)("words a failed HTTP %s response through the REST client", async (status, body, key) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(body, { status })));
    const error = await api("/missing", { token: "test-token" }).catch((e: unknown) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect(errorText(error)).toContain(t(key));
    expect(errorText(error)).not.toContain("HTTP");
  });
});

describe("an error page from a proxy in front of the hub", () => {
  it.each(["<!DOCTYPE html><html><title>502: Bad gateway</title></html>", "\n  <html><body>Bad Gateway</body></html>"])("says it failed, never the markup: %s", async (body) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(body, { status: 502 })));
    const text = errorText(await api("/missing", { token: "test-token" }).catch((e: unknown) => e));
    expect(text).toBe(t("lib-api.hub_unavailable"));
  });
});

// A meeting photo's image (#3862 phase 3): an <img> can't send the bearer token or the manager, so the page reads the
// bytes itself and shows them from an object URL.
describe("a hub route's bytes", () => {
  it("sends the credentials and headers api does and gives the body back as it came", async () => {
    const png = new Uint8Array([0x89, 0x50, 0x4e, 0x47]);
    const fetch = vi.fn().mockResolvedValue(new Response(png, { status: 200, headers: { "Content-Type": "image/png" } }));
    vi.stubGlobal("fetch", fetch);
    const blob = await apiBlob("/avatars/a1/image", { token: "test-token", headers: { "X-Persona-Manager": "m-1" } });
    expect(blob.type).toBe("image/png");
    expect(new Uint8Array(await blob.arrayBuffer())).toEqual(png);
    const headers = new Headers(fetch.mock.calls[0][1].headers);
    expect(fetch.mock.calls[0][0]).toBe("/api/v1/avatars/a1/image");
    expect(headers.get("Authorization")).toBe("Bearer test-token");
    expect(headers.get("X-Persona-Manager")).toBe("m-1");
  });

  it("fails with the hub's error as api does", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({ error: "no such photo", code: "photo_not_found" }), { status: 404 })));
    const err = await apiBlob("/avatars/a1/other", { token: "test-token" }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).code).toBe("photo_not_found");
  });

  // The visualization route's own answer is an HTML fragment (#10321): text/html on /api is legitimate only for
  // callers that explicitly say so, and the bytes come back untouched instead of an edge interception error.
  it("accepts a text/html answer only when the caller opts into it", async () => {
    const html = "<!doctype html><div>chart</div>";
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(html, { status: 200, headers: { "Content-Type": "text/html; charset=utf-8" } })));
    const blob = await apiBlob("/sessions/m/s/items/i1/visualization", { token: "test-token", allowHtmlResponse: true });
    expect(blob.type).toBe("text/html;charset=utf-8");
    expect(await blob.text()).toBe(html);
  });
});

// What the hub answers when the computer did not (server/internal/apierr Body and Call): the summary may already be in the
// page's language, the raw text in detail; the code is what the page goes by (#5031).
describe("a computer that did not answer", () => {
  const offline = new ApiError(503, "这台电脑未连接，请连接后重试。", { code: "node_unreachable", retryable: true, delivered: "none", detail: "MacBook: machine is offline" });
  const dropped = new ApiError(502, "rpc: connection closed", { code: "node_unreachable" });
  const timedOut = new ApiError(502, "send: context deadline exceeded", { code: "timeout" });

  it.each([
    ["offline", offline, "lib-api.computer_offline"],
    ["cut off mid-call", dropped, "lib-api.computer_dropped"],
    ["too slow", timedOut, "lib-api.computer_timeout"],
  ] as const)("says what became of a computer that is %s and what to do next", (_, error, key) => {
    const text = errorText(error);
    expect(text).toBe(t(key));
    expect(text).not.toContain(error.message);
    expect(text).not.toContain("HTTP 50");
    // the hub itself answered: not folded into "can't reach the hub" while the page's own connection is down
    expect(isOfflineError(text)).toBe(false);
  });

  it("calls it offline only when nothing went out", () => {
    for (const delivered of [undefined, "unknown", "yes"]) {
      expect(errorText(new ApiError(503, "machine is offline", { code: "node_unreachable", delivered }))).toBe(t("lib-api.computer_dropped"));
    }
  });

  it("leaves other gateway failures as they were", () => {
    expect(errorText(new ApiError(503, "upstream unavailable", {}))).toBe(`${t("lib-api.hub_unavailable")}（upstream unavailable）`);
    const internal = new ApiError(503, "private internal exception", { code: "internal", detail: "private diagnostic" });
    expect(errorText(internal)).toBe(t("lib-api.hub_unavailable"));
    expect(internal.message).toBe("private internal exception");
  });
});

// The hub answered that nothing it can call directly is set up for the request (an Inbox draft): where to set one up,
// not a bare "HTTP 503" that reads as an outage.
describe("no model set up", () => {
  it("says where to set one up", () => {
    const noModel = new ApiError(503, "No model can be called directly to draft a reply", { code: "direct_model_unconfigured" });
    const text = errorText(noModel);
    expect(text).toBe(t("lib-api.model_unavailable"));
    expect(text).not.toContain("HTTP 50");
    expect(isOfflineError(text)).toBe(false);
  });

  it.each(["launcher_model_unavailable", "work_model_unavailable", "model_unavailable"])("shows a launcher selection refusal for %s", (code) => {
    const named = errorText(new ApiError(409, "Model unavailable", { code, model: "gemini-4-neon" }));
    expect(named).toBe(t("lib-api.launcher_model_unavailable_named", { model: "gemini-4-neon" }));
    expect(named).not.toContain(t("lib-api.model_unavailable"));
    expect(errorText(new ApiError(409, "Model unavailable", { code }))).toBe(t("lib-api.launcher_model_unavailable"));
  });
});

// A decision's accept the Agent's terminal refused, a dialog being open there (#7343): the hub answers 409 dialog_open,
// and the toast says to close the dialog in the terminal, not "try again later (HTTP 502)".
describe("a dialog open in the terminal", () => {
  it("says to close it there first", () => {
    const refused = new ApiError(409, "终端正在等待选择，请先到终端处理。", { code: "dialog_open", delivered: "none", retryable: false }); // i18n-ignore
    const text = errorText(refused);
    expect(text).toBe(t("lib-api.dialog_open"));
    expect(text).toContain("先关掉终端里的对话框"); // i18n-ignore
    expect(text).not.toContain("HTTP");
    expect(isTransient(refused)).toBe(false);
  });
});

describe("error language", { timeout: 30_000 }, () => {
  afterEach(() => initI18n("zh-Hans"), 30_000);

  it.each([
    ["zh-Hans", "找不到", "服务暂时出错", "服务没能完成这次请求"],
    ["en", "This isn't here", "The service ran into a problem", "The service couldn't complete this request"],
  ] as const)("uses the current %s catalog and keeps the reason, without a status or advice about the hub", async (lang, missing, server, gateway) => {
    await initI18n(lang);
    for (const [status, explanation] of [[404, missing], [500, server], [503, gateway]] as const) {
      const text = errorText(new ApiError(status, "original error", {}));
      expect(text).toContain(explanation);
      expect(text).toContain("original error");
      expect(text).not.toMatch(/HTTP|hub/i);
    }
  });

  it.each([
    ["zh-Hans", "不在线", "连接断了", "请求超时"],
    ["en", "is offline", "connection to this computer dropped", "timed out"],
  ] as const)("says what became of the computer in %s", async (lang, offline, dropped, timedOut) => {
    await initI18n(lang);
    expect(errorText(new ApiError(503, "MacBook: machine is offline", { code: "node_unreachable", delivered: "none" }))).toContain(offline);
    expect(errorText(new ApiError(502, "rpc: connection closed", { code: "node_unreachable" }))).toContain(dropped);
    expect(errorText(new ApiError(502, "send: context deadline exceeded", { code: "timeout" }))).toContain(timedOut);
  });
});

// Every hub answer names the web build the hub serves (lib/served-build.ts): the page hears of a deploy from its next
// request, an error answer too, and a hub that sends no header (older, or serving no web shell) is simply not heard.
describe("the web build an answer names", () => {
  async function heard(response: () => Response | object, path = "/health") {
    const builds: string[] = [];
    const stop = onServedBuild((b) => builds.push(b));
    vi.stubGlobal("fetch", vi.fn(async () => response()));
    try {
      await api(path, { token: "test-token" }).catch(() => {});
    } finally {
      stop();
    }
    return builds;
  }

  it("goes to the listener from a successful answer and from an error", async () => {
    expect(await heard(() => new Response("{}", { headers: { [BUILD_HEADER]: "/assets/index-NEW.js" } }))).toEqual(["/assets/index-NEW.js"]);
    expect(await heard(() => new Response(JSON.stringify({ error: "nope" }), { status: 500, headers: { [BUILD_HEADER]: " /assets/index-NEW.js " } }))).toEqual(["/assets/index-NEW.js"]);
  });

  it("is nothing without the header, with an empty one, or from a stand-in answer without headers", async () => {
    expect(await heard(() => new Response("{}"))).toEqual([]);
    expect(await heard(() => new Response("{}", { headers: { [BUILD_HEADER]: "" } }))).toEqual([]);
    expect(await heard(() => ({ ok: true, status: 200, text: async () => "{}" }))).toEqual([]);
  });

  it("reaches no one once the listener stops", async () => {
    const builds: string[] = [];
    onServedBuild((b) => builds.push(b))();
    vi.stubGlobal("fetch", vi.fn(async () => new Response("{}", { headers: { [BUILD_HEADER]: "/assets/index-NEW.js" } })));
    await api("/health", { token: "test-token" });
    expect(builds).toEqual([]);
  });
});
