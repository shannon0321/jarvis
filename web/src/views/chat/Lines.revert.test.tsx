// @vitest-environment jsdom
// A turn error a working setup fixes (a wrong key, a model the chat can't run, a launcher not signed in) keeps its own
// "Fix it" and, while the hub has a last working setup for the launcher that failed, offers going back to it.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.mock("../../lib/toast", async (actual) => ({ ...(await actual<typeof import("../../lib/toast")>()), toast: vi.fn() }));
import { parseAPIError } from "../../lib/api-errors";
import { resetMainRecovery } from "../../lib/main-recovery";
import { turnErrorFix } from "../../lib/readiness";
import { toast } from "../../lib/toast";
import type { ChatLine } from "../../lib/timeline-types";
import type { Item } from "../../lib/types";
import { ErrorBanner } from "./Lines";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const current = { launcher: "team-relay", model: "example-model", effort: "", machine_id: "m1" };
const recovery = (can_revert: boolean) => ({ current, last_known_good: { ...current, model: "older-model", at: "2026-12-16T08:00:00Z" }, probation: null, can_revert });

type ErrorLine = Extract<ChatLine, { kind: "apiError" }>;
const text = "Invalid API key · Fix external API key";
const line: ErrorLine = { kind: "apiError", id: "err-e1", item: { id: "e1", seq: 1, role: "assistant", kind: "text", text } as Item, info: parseAPIError(text)!, count: 1 };

let host: HTMLDivElement;
let root: Root;
let answer: () => Response;
let requests: { path: string; method: string }[];

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  requests = [];
  answer = () => json(recovery(true));
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input);
    requests.push({ path, method: init?.method ?? "GET" });
    if (path === "/api/v1/assistant/recovery/revert") return json({ reverted: true, recovery: recovery(false) });
    return answer();
  }));
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
  resetMainRecovery();
});

const show = async (code: string, launcher?: string) => {
  await act(async () => root.render(<ErrorBanner line={line} onDismiss={() => {}} isMain fix={turnErrorFix(code, launcher)} />));
};
const button = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent === label);

describe("going back to the last working setup from a turn error", () => {
  it.each([["auth_failed"], ["model_route"], ["not_logged_in"]])("is offered beside Fix it for %s", async (code) => {
    await show(code, "team-relay");
    expect(button("去修")).toBeDefined();
    expect(button("恢复到上次可用")).toBeDefined();
    expect(requests).toEqual([{ path: "/api/v1/assistant/recovery", method: "GET" }]);
  });

  it("reverts, says so, and stops offering it once there is nothing left to go back to", async () => {
    await show("auth_failed", "team-relay");
    await act(async () => button("恢复到上次可用")!.click());
    await vi.waitFor(() => expect(toast).toHaveBeenCalledWith("Persona 已恢复到上次可用的配置。", "ok"));
    expect(requests).toContainEqual({ path: "/api/v1/assistant/recovery/revert", method: "POST" });
    await vi.waitFor(() => expect(button("恢复到上次可用")).toBeUndefined());
    expect(button("去修")).toBeDefined();
  });

  it("is not offered when the launcher that failed is not the one the main chat runs now", async () => {
    await show("auth_failed", "other-launcher");
    expect(button("去修")).toBeDefined();
    expect(button("恢复到上次可用")).toBeUndefined();
  });

  it("is not offered without a setup to go back to, nor by a manager without the route", async () => {
    answer = () => json(recovery(false));
    await show("model_route", "team-relay");
    expect(button("恢复到上次可用")).toBeUndefined();
    act(() => root.unmount());
    resetMainRecovery();
    root = createRoot(host);
    answer = () => json({ error: "not found", code: "not_found" }, 404);
    await show("model_route", "team-relay");
    expect(button("恢复到上次可用")).toBeUndefined();
    expect(button("换个模型") ?? button("去修")).toBeDefined();
  });

  it("asks nothing for an error a setup does not fix", async () => {
    await show("tool_search_unsupported");
    expect(requests).toEqual([]);
  });
});
