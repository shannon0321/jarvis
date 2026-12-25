// The main chat's recovery as the views read it: decoded once, nothing from a manager without the route, the current
// assistant's manager named on its requests, and a refused revert told apart from a failed one.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import { decodeMainRecovery, mainRecovery, nothingToRevert, resetMainRecovery, revertMainModel } from "./main-recovery";
import { MANAGER_HEADER } from "./manager-choice";

await vi.hoisted(async () => (await import("../test-support/memory-storage")).installMemoryStorage());

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
const wire = {
  current: { launcher: "team-relay", model: "example-model", effort: "high", machine_id: "m1" },
  last_known_good: { launcher: "claude", model: "", effort: "", machine_id: "m1", at: "2026-12-16T08:00:00Z", extra: 1 },
  probation: { key: "assistant.main", since: "2026-12-17T07:55:00Z" },
  can_revert: true,
  newer_field: "ignored",
};

let fetcher: ReturnType<typeof vi.fn>;
beforeEach(() => {
  fetcher = vi.fn(async () => json(wire));
  vi.stubGlobal("fetch", fetcher);
});
afterEach(() => {
  vi.unstubAllGlobals();
  resetMainRecovery();
});

describe("the recovery", () => {
  it("is decoded with the fields the contract names, unknown ones left out", () => {
    expect(decodeMainRecovery(wire)).toEqual({
      current: wire.current,
      last_known_good: { launcher: "claude", model: "", effort: "", machine_id: "m1", at: "2026-12-16T08:00:00Z" },
      probation: { key: "assistant.main", since: "2026-12-17T07:55:00Z" },
      can_revert: true,
    });
    expect(decodeMainRecovery({ ...wire, last_known_good: null, probation: null, can_revert: "yes" })).toMatchObject({ last_known_good: null, probation: null, can_revert: false });
    expect(decodeMainRecovery({ can_revert: true })).toBeNull();
    expect(decodeMainRecovery(null)).toBeNull();
  });

  it("names the settings page's manager, and leaves the current assistant's to the request itself", async () => {
    await mainRecovery("m-2");
    await mainRecovery();
    const [[url, init], [, plain]] = fetcher.mock.calls as [string, RequestInit][];
    expect(url).toBe("/api/v1/assistant/recovery");
    expect(new Headers(init.headers).get(MANAGER_HEADER)).toBe("m-2");
    expect(new Headers(plain.headers).has(MANAGER_HEADER)).toBe(false);
  });

  it("is nothing from a manager without the route, and an error otherwise", async () => {
    fetcher.mockResolvedValueOnce(json({ error: "not found", code: "not_found" }, 404));
    await expect(mainRecovery()).resolves.toBeNull();
    fetcher.mockResolvedValueOnce(json({ error: "boom", code: "internal" }, 500));
    await expect(mainRecovery()).rejects.toBeInstanceOf(ApiError);
  });
});

describe("the revert", () => {
  it("posts an empty body and gives the recovery after it", async () => {
    fetcher.mockResolvedValueOnce(json({ reverted: true, recovery: { ...wire, can_revert: false } }));
    await expect(revertMainModel("m-2")).resolves.toMatchObject({ can_revert: false, current: wire.current });
    const [url, init] = fetcher.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("/api/v1/assistant/recovery/revert");
    expect(init.method).toBe("POST");
    expect(JSON.parse(String(init.body))).toEqual({});
  });

  it("tells nothing to revert apart from a failure", async () => {
    fetcher.mockResolvedValueOnce(json({ error: "nothing to revert", code: "nothing_to_revert" }, 409));
    const refused = await revertMainModel().catch((e: unknown) => e);
    expect(nothingToRevert(refused)).toBe(true);
    fetcher.mockResolvedValueOnce(json({ error: "conflict", code: "revision_conflict" }, 409));
    expect(nothingToRevert(await revertMainModel().catch((e: unknown) => e))).toBe(false);
    expect(nothingToRevert(new Error("nothing_to_revert"))).toBe(false);
  });
});
