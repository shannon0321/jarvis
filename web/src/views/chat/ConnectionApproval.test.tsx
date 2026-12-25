// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, expect, it, vi } from "vitest";
import { answerCard } from "../../lib/card-answer";
import { planClick, NOTE_MESSAGE } from "../../lib/notification-answer";
import { getState, reset, upsertSession } from "../../lib/store";
import type { Interaction, Session } from "../../lib/types";
import { decideConnection } from "../../lib/connection-approval";
import { InteractionCard } from "./InteractionCard";
import { api, ApiError } from "../../lib/api";
import { loadPages } from "../../lib/lazy-page";

vi.mock("../../lib/api", async (original) => ({ ...await original<typeof import("../../lib/api")>(), api: vi.fn() }));
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const card = (): Interaction => ({
  id: "pair", machine_id: "m", session_id: "s", kind: "permission", tool_name: "connection_approval",
  expires_at: new Date(Date.now() + 600000).toISOString(),
  connection: { operation: "op", digest: "a".repeat(64), issuer: "local", manager: "assistant",
    action: "register", name: "Docs", peer: "docs", open: 0, binding: "reverse-pull-lease", credential: "new", trust: "external" },
});
let root: Root;
let host: HTMLDivElement;
const grant = () => ({ id: "new", token: crypto.randomUUID(), role: "scoped", scopes: ["a2a.lease:docs"] });

beforeAll(async () => { await loadPages(); });

beforeEach(() => {
  vi.useFakeTimers();
  upsertSession({ machine_id: "m", session_id: "s", state: "needs_you" } as Session);
  Object.assign(getState(), { conn: "online", features: ["connection_approval_v1", "scoped_device_mint_v1"] });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => {
    window.dispatchEvent(new Event("pagehide"));
    root.unmount();
  });
  host.remove();
  reset();
  vi.resetAllMocks();
  vi.useRealTimers();
});

it("rejects ordinary answers, overview and notification shortcuts", async () => {
  const ix = card();
  for (const action of ["allow", "deny"]) {
    expect(planClick({ type: NOTE_MESSAGE, ix: ix.id, until: Date.now() + 50, action }, [ix], Date.now())).toBeUndefined();
  }
  expect((await answerCard(ix, { allow: true, action: ix.connection!.digest })).ok).toBe(false);
  expect(api).not.toHaveBeenCalled();
});

it.each(["timeout", "pagehide"])("keeps the one-time handoff out of chat and clears on %s", async (event) => {
  const ix = card();
  const issued = grant();
  vi.mocked(api).mockResolvedValueOnce({ ok: true }).mockResolvedValueOnce(issued).mockResolvedValueOnce({ ok: true });
  await act(async () => root.render(<InteractionCard ix={ix} />));
  const confirm = host.querySelector<HTMLButtonElement>('[data-testid="connection-confirm"]')!;
  await act(async () => { confirm.click(); });
  expect(api).toHaveBeenCalledTimes(3);
  expect(vi.mocked(api).mock.calls[2]?.[1]?.json).toEqual({ credential_id: issued.id });
  expect(document.querySelector("[data-connection-result=handoff]")).toBeTruthy();
  expect(JSON.stringify([document.body.innerHTML, getState().answered, localStorage, sessionStorage, history.state, vi.mocked(api).mock.calls])).not.toContain(issued.token);
  act(() => { if (event === "timeout") vi.advanceTimersByTime(61000); else window.dispatchEvent(new Event("pagehide")); });
  expect(document.querySelector("[data-connection-result]")).toBeNull();
});

it("never mints after a replay or a lost approval response", async () => {
  const ix = card();
  vi.mocked(api).mockResolvedValueOnce({ already: true }).mockRejectedValueOnce(new Error());
  for (let i = 0; i < 2; i++) await expect(decideConnection(ix, true, ix.connection!.digest, new AbortController().signal)).rejects.toThrow();
  expect(vi.mocked(api).mock.calls.map(([path]) => path)).toEqual(["/interactions/pair/resolve", "/interactions/pair/resolve"]);
});

it.each([
  ["decided elsewhere", () => vi.mocked(api).mockResolvedValueOnce({ ok: true, already: true })],
  ["over", () => vi.mocked(api).mockRejectedValueOnce(new ApiError(410, "over", {}))],
])("takes the card away once the hub says it was %s, and goes no further", async (_, reply) => {
  const ix = card();
  getState().interactions = [ix];
  reply();
  await expect(decideConnection(ix, true, ix.connection!.digest, new AbortController().signal)).rejects.toThrow();
  expect(getState().interactions).toEqual([]);
  expect(api).toHaveBeenCalledTimes(1);
});

it("keeps the card when nobody can say what became of the answer", async () => {
  const ix = card();
  getState().interactions = [ix];
  vi.mocked(api).mockRejectedValueOnce(new Error("connection lost"));
  await expect(decideConnection(ix, true, ix.connection!.digest, new AbortController().signal)).rejects.toThrow();
  expect(getState().interactions).toEqual([ix]);
});

it("compensates a failed handoff and never forwards a broader grant", async () => {
  const ix = card();
  const issued = grant();
  issued.scopes.push("a2a.lease:other");
  vi.mocked(api).mockResolvedValueOnce({ ok: true }).mockResolvedValueOnce(issued).mockResolvedValueOnce({});
  await expect(decideConnection(ix, true, ix.connection!.digest, new AbortController().signal)).rejects.toThrow();
  expect(vi.mocked(api).mock.calls[2]?.[0]).toBe("/auth/tokens/new");
});
