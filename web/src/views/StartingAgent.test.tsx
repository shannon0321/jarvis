// @vitest-environment jsdom
// The page of an agent being started names its launcher by the provider's display name, the startup ID in the line's
// tooltip (#5029); an rc alias reads as before. The field to change it on a failed start keeps the startup ID.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { setToken } from "../lib/api";
import { getState } from "../lib/store";
import { deliverLaunch, type AgentLaunch } from "../lib/new-agent";

vi.mock("../lib/store", async (original) => ({
  ...(await original<typeof import("../lib/store")>()),
  useStore: (select: (s: { machines: { id: string; name: string }[] }) => unknown) => select({ machines: [{ id: "mac", name: "Mac" }] }),
}));
vi.mock("../lib/current-assistant", async (original) => ({ ...(await original<object>()), useScopedCounts: () => ({ badge: 0, quietCounted: 0 }) }));

import { forgetProviderNames } from "../lib/provider-names";
import { StartingAgent } from "./StartingAgent";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const launch = (o: Partial<AgentLaunch>): AgentLaunch => ({
  id: "l1", machineId: "mac", cwd: "/code/app", launcher: "", text: "", attachments: [], phase: "failed", error: "busy", uploaded: {},
  startOpId: "o1", startPromptOpId: "o2", messageId: "m1", ...o,
});
let host: HTMLDivElement;
let root: Root;
const flush = async () => { for (let i = 0; i < 6; i++) await act(async () => { await Promise.resolve(); }); };
const line = () => host.querySelector<HTMLElement>("header p")!;

beforeEach(() => {
  forgetProviderNames();
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ providers: [{ id: "launcher.relay-example-com", name: "我的中转 站", kind: "launcher" }] }), { status: 200 })));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  vi.useRealTimers();
  getState().launches = {};
});

describe("starting an agent", () => {
  it("names a provider by its display name, its ID in the tooltip; the field keeps the ID", async () => {
    act(() => root.render(<StartingAgent launch={launch({ launcher: "relay-example-com", model: "glm-5" })} />));
    await flush();
    expect(line().textContent).toBe("Mac · /code/app · 我的中转 站 · glm-5");
    expect(line().title).toBe("Mac · /code/app · 我的中转 站 (relay-example-com) · glm-5");
    expect(host.querySelector("input")!.value).toBe("relay-example-com");
  });

  it("names an rc alias by its ID, with no tooltip", async () => {
    act(() => root.render(<StartingAgent launch={launch({ launcher: "cc_glm" })} />));
    await flush();
    expect(line().textContent).toBe("Mac · /code/app · cc_glm");
    expect(line().hasAttribute("title")).toBe(false);
  });
});

async function retryFixture(overrides: Partial<AgentLaunch> = {}, lostReply = false) {
  setToken("synthetic-retry-owner");
  const item = launch({ launcher: "work", text: "Original task", agentType: "agy", inlinePrompt: true, ...overrides });
  getState().launches[item.id] = item;
  let attempts = 0;
  const fetcher = vi.fn(async (url: string, _init: RequestInit = {}) => {
    if (url.endsWith("/sessions")) {
      if (lostReply && attempts++ === 0) throw new TypeError("Synthetic lost reply");
      return new Response(JSON.stringify({ session: { machine_id: "mac", session_id: "synthetic-started", agent: item.agentType, status: "idle" } }), { status: 200 });
    }
    return new Response(JSON.stringify({ providers: [] }), { status: 200 });
  });
  vi.stubGlobal("fetch", fetcher);
  act(() => root.render(<StartingAgent launch={item} />));
  await flush();
  return { item, fetcher, starts: () => fetcher.mock.calls.filter(([url]) => url.endsWith("/sessions")) };
}
const retry = async () => {
  const button = [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.trim() === t("startingagent.retry"))!;
  act(() => button.click());
  // the start's transport is a chunk loaded on the first delivery (lib/new-agent.ts), not settled by microtasks alone
  await act(async () => vi.dynamicImportSettled());
  await flush();
};

it("retries the same valid snapshot inline without an ordinary first message", async () => {
  const fixture = await retryFixture();
  await retry();
  expect(fixture.starts()).toHaveLength(1);
  const body = JSON.parse(fixture.starts()[0][1]!.body as string);
  expect(body).toMatchObject({ launcher: "work", agent_type: "agy", prompt: "Original task" });
  expect(body).not.toHaveProperty("host");
  expect(body).toHaveProperty("async", true);
  expect(fixture.fetcher.mock.calls.filter(([url]) => url.endsWith("/messages"))).toHaveLength(0);
});

it("preserves Codex's optional empty inline retry", async () => {
  const fixture = await retryFixture({ agentType: "codex", text: "" });
  await retry();
  const body = JSON.parse(fixture.starts()[0][1]!.body as string);
  expect(body).toMatchObject({ agent_type: "codex" });
  expect(body).toHaveProperty("async", true);
  expect(body).not.toHaveProperty("prompt");
});

it("keeps a repeat-only inline target locked", async () => {
  const fixture = await retryFixture({ repeatOnly: true });
  expect(host.querySelector("input")).toBeNull();
  expect(host.querySelector("textarea")).toBeNull();
  await retry();
  const body = JSON.parse(fixture.starts()[0][1]!.body as string);
  expect(body).toMatchObject({ launcher: "work", agent_type: "agy", prompt: "Original task" });
});

it("keeps an uncertain target without dispatch when confirmation is declined", async () => {
  vi.stubGlobal("confirm", vi.fn(() => false));
  const fixture = await retryFixture({ uncertain: true });
  expect(host.querySelector("input")).toBeNull();
  await retry();
  expect(fixture.starts()).toHaveLength(0);
  expect(getState().launches[fixture.item.id].agentType).toBe("agy");
});

it("replays an inline attempt with the same operation and payload after a gap", async () => {
  vi.useFakeTimers();
  const fixture = await retryFixture({ startPromptOpId: "00000000-1111-4000-8000-000000000002" }, true);
  await retry();
  await act(async () => vi.advanceTimersByTimeAsync(500));
  const starts = fixture.starts();
  expect(starts).toHaveLength(2);
  expect(starts[0][1]!.body).toBe(starts[1][1]!.body);
  expect(new Headers(starts[0][1]!.headers).get("X-Persona-Op-Id")).toBe("00000000-1111-4000-8000-000000000002");
  expect(new Headers(starts[1][1]!.headers).get("X-Persona-Op-Id")).toBe("00000000-1111-4000-8000-000000000002");
  expect(fixture.fetcher.mock.calls.filter(([url]) => url.endsWith("/messages"))).toHaveLength(0);
});

it("starts an edited terminal target normally after two blank legacy prompt refusals", async () => {
  setToken("synthetic-retry-owner");
  const item = launch({ launcher: "old", phase: "creating" });
  getState().launches[item.id] = item;
  const starts: Record<string, unknown>[] = [];
  const inputs: { url: string; text: string }[] = [];
  const session = { machine_id: "mac", session_id: "early-id", starting: true, status: "idle" };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit = {}) => {
    if (url.endsWith("/sessions")) {
      starts.push(JSON.parse(String(init.body)));
      if (starts.length <= 2) return Response.json({ code: "codex_needs_prompt", delivered: "none", error: "prompt" }, { status: 409 });
      return Response.json({ session });
    }
    if (url.endsWith("/messages")) {
      expect(getState().launches[item.id].session).toMatchObject(session);
      inputs.push({ url, text: JSON.parse(String(init.body)).text });
    }
    return Response.json({ providers: [] });
  });
  await deliverLaunch(item.id);
  const failed = getState().launches[item.id];
  expect(failed.phase).toBe("failed");
  expect(starts).toHaveLength(2);
  act(() => root.render(<StartingAgent launch={failed} />));
  await flush();
  function edit(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
    const prototype = el.tagName === "TEXTAREA" ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  }
  act(() => {
    edit(host.querySelector("input")!, "claude");
    edit(host.querySelector("textarea")!, "Inspect this project");
  });
  await retry();
  expect(starts).toHaveLength(3);
  expect(starts[2]).toMatchObject({ launcher: "claude", async: true });
  expect(starts[2]).not.toHaveProperty("prompt");
  expect(inputs).toEqual([{ url: "/api/v1/sessions/mac/early-id/messages", text: "Inspect this project" }]);
  expect(getState().launches[item.id].phase).toBe("ready");
});
