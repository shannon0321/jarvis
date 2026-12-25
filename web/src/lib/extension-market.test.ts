import { afterEach, describe, expect, it, vi } from "vitest";
import {
  agreeLabel, canUninstall, isGitMarket, itemState, MARKET_SPEC_HINT, marketKind, marketLine, renameConsent,
  specLabel, wantsGitHubToken, type CatalogItem, type Market, type MarketPreview,
} from "./extension-market";

// The hub's features as the extension routes read them (lib/extension-api.ts): a hub with the new routes, unless a test
// says otherwise.
const hub = vi.hoisted(() => ({ features: ["extensions"] as string[] }));
vi.mock("./store", async (importOriginal) => {
  const m = await importOriginal<typeof import("./store")>();
  return { ...m, getState: () => ({ ...m.getState(), features: hub.features }) };
});

afterEach(() => {
  vi.unstubAllGlobals();
  hub.features = ["extensions"];
});

const item = (extra: Partial<CatalogItem> = {}): CatalogItem => ({ market: "m1", market_name: "Example 扩展", id: "example-cal", name: "Example 日历", version: "1.1.0", ...extra });

describe("市场的规矩", () => {
  it("says where a catalog extension stands", () => {
    expect(itemState(item())).toEqual({ kind: "install", label: "未安装", tone: "gray" });
    expect(itemState(item({ problem: "没有这台 hub 能用的包" }))).toMatchObject({ kind: "problem", label: "装不了" });
    expect(itemState(item({ installed: "1.0.0", installed_source: "installed", upgradable: true }))).toMatchObject({ kind: "upgrade", label: "可升级" });
    expect(itemState(item({ installed: "1.1.0", installed_source: "installed" }))).toMatchObject({ kind: "installed", label: "已装 1.1.0" });
    expect(itemState(item({ installed: "1.0.0", installed_source: "builtin" }))).toMatchObject({ kind: "elsewhere", label: "hub 自带" });
    expect(itemState(item({ installed: "1.0.0", installed_source: "hub.json" }))).toMatchObject({ kind: "elsewhere" });
    expect(itemState(item({ installed: "1.0.0", installed_source: "installed", upgradable: true, problem: "要更新的 hub" }))).toMatchObject({ kind: "problem" });
  });
  it("uninstalls only what this market installed", () => {
    expect(canUninstall(item({ installed: "1.0.0", from_this_market: true }))).toBe(true);
    expect(canUninstall(item({ installed: "1.0.0" }))).toBe(false);
    expect(canUninstall(item({ from_this_market: true }))).toBe(false);
  });
  it("leaves the address to the hub, and knows git markets (no token)", () => {
    expect(["git:git@example.com:team/extensions.git#main", "git@example.com:team/extensions.git", "git:ssh://git@example.com/team/extensions.git", "git:https://example.com/team/extensions.git"].map(isGitMarket)).toEqual([true, true, true, true]);
    expect(["https://example.com/extensions/", "github:example/x", "not even an address"].map(isGitMarket)).toEqual([false, false, false]);
    expect(["github:example/x", "git@example.com:a/b.git", "https://example.com/"].map(marketKind)).toEqual(["github", "git", "web"]);
    expect(specLabel("git:ssh://git@example.com/team/extensions.git")).toBe("ssh://git@example.com/team/extensions.git");
    for (const w of ["https", "github:owner/repo", "git:"]) expect(MARKET_SPEC_HINT).toContain(w);
  });
  it("wants a token for a GitHub market without one", () => {
    const base = { id: "m1", name: "x", extensions: 0 };
    expect(wantsGitHubToken({ ...base, spec: "github:example/x", has_token: false })).toBe(true);
    expect(wantsGitHubToken({ ...base, spec: "github:example/x", has_token: true })).toBe(false);
    expect(wantsGitHubToken({ ...base, spec: "https://example.com/persona-extensions.json", has_token: false })).toBe(false);
    expect(wantsGitHubToken({ ...base, spec: "git:git@example.com:team/extensions.git", has_token: false })).toBe(false);
  });
  it("words a market and a preview", () => {
    const m: Market = { id: "m1", spec: "github:example/x", name: "x", has_token: true, extensions: 3, fetched_at: "2026-11-04T06:00:00Z" };
    expect(marketLine(m, () => "1 小时前")).toBe("3 个扩展 · 1 小时前读过 · 有 token");
    expect(marketLine({ ...m, has_token: false, fetched_at: undefined }, () => "")).toBe("3 个扩展 · 还没读过");
    expect(marketLine({ ...m, signature: { state: "verified", key_id: "32ed46cdbe349656" } }, () => "1 小时前")).toBe("3 个扩展 · 1 小时前读过 · 有 token · 签名已验证");
    expect(marketLine({ ...m, signature: { state: "key_changed" } }, () => "1 小时前")).toContain("官方签名 key 不匹配，等待验签");
    expect(specLabel("github:example/x")).toBe("example/x");
    expect(specLabel("https://extensions.example.com/persona/persona-extensions.json")).toBe("extensions.example.com/persona/persona-extensions.json");
    expect(specLabel("https://example.com/")).toBe("example.com");
    const pv: MarketPreview = { preview_id: "p", manifest: { id: "x", name: "X", version: "1.1.0" }, permissions: [], permissions_digest: "d", expires_at: "" };
    expect(agreeLabel(pv)).toBe("同意并安装");
    expect(agreeLabel({ ...pv, upgrade: true })).toBe("升级");
    expect(agreeLabel({ ...pv, upgrade: true, more_permissions: true })).toBe("同意新权限并升级");
  });
});

describe("市场的接口", () => {
  it("requires identity consent when the extension is renamed", () => {
    const pv: MarketPreview = { preview_id: "rename-pv", manifest: { id: "new-name", name: "Example", version: "2.0.0" },
      upgrade: true, rename_from: "old-name", from: "1.0.0", permissions: [], permissions_digest: "confirmed-digest", expires_at: "" };
    expect(agreeLabel(pv)).toBe("确认更名");
    expect(renameConsent(pv)).toContain("old-name");
    expect(renameConsent(pv)).toContain("new-name");
    expect(renameConsent({ ...pv, rename_from: undefined })).toBe("");
  });
});

describe("GITHUB_TOKEN_URL", () => {
  it("opens GitHub's fine-grained token page filled in, within GitHub's limits", async () => {
    const { GITHUB_TOKEN_URL, isGitHubMarket } = await import("./extension-market");
    const u = new URL(GITHUB_TOKEN_URL);
    expect(u.origin + u.pathname).toBe("https://github.com/settings/personal-access-tokens/new");
    expect((u.searchParams.get("name") ?? "").length).toBeGreaterThan(0);
    expect((u.searchParams.get("name") ?? "").length).toBeLessThanOrEqual(40);
    expect(Number(u.searchParams.get("expires_in"))).toBeGreaterThanOrEqual(1);
    expect(Number(u.searchParams.get("expires_in"))).toBeLessThanOrEqual(366);
    expect([...u.searchParams.keys()].some((k) => k === "contents" || k.endsWith("_permissions"))).toBe(false); // no permission asked
    expect(isGitHubMarket({ spec: "github:example/extensions" })).toBe(true);
    expect(isGitHubMarket({ spec: "https://example.com/extensions/" })).toBe(false);
  });
});

