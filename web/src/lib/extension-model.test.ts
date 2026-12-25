import { describe, expect, it } from "vitest";
import { initI18n } from "../i18n";
import { dependencyText, previewBlocked, previewConsent } from "./extension-model";

describe("extension model consent", () => {
  const pv = { preview_id: "main", permissions_digest: "main-digest", expires_at: "2026-11-05T12:00:00Z" };
  const b = { ...pv, preview_id: "member", permissions_digest: "member-digest" };
  it("confirms every bundled preview, in order, without extra manifest fields", () => {
    expect(previewConsent(pv)).toEqual({ preview_id: "main", permissions_digest: "main-digest" });
    expect(previewConsent({ ...pv, bundle: [b] })).toEqual({ preview_id: "main", permissions_digest: "main-digest", bundle: [{ preview_id: "member", permissions_digest: "member-digest" }] });
  });
  it("blocks missing dependencies and any expired or malformed preview", () => {
    const now = Date.parse("2026-11-05T11:00:00Z");
    expect(previewBlocked(pv, now)).toBe(false);
    for (const p of [{ ...pv, unresolved: ["missing"] }, { ...pv, expires_at: "" }, { ...pv, bundle: [{ ...b, expires_at: "2026-11-05T10:00:00Z" }] }]) expect(previewBlocked(p, now)).toBe(true);
  });
  it("does not label an unready or unknown dependency as satisfied", async () => {
    await initI18n("zh-Hans");
    expect(dependencyText({ id: "base", state: "not_ready", installed: "1.0.0" })).toBe("依赖未就绪");
    expect(dependencyText({ id: "base", state: "future_state" })).toBe("状态待确认");
    expect(dependencyText({ id: "base", state: "ok", installed: "1.0.0" })).toBe("已满足 · 1.0.0");
  });
  it("translates the new dependency states in every supported language", async () => {
    for (const [lang, notReady, unknown] of [
      ["en", "Dependency not ready", "Status not confirmed"],
    ] as const) {
      await initI18n(lang);
      expect(dependencyText({ id: "base", state: "not_ready" })).toBe(notReady);
      expect(dependencyText({ id: "base", state: "future_state" })).toBe(unknown);
    }
    await initI18n("zh-Hans");
  });
  it("names the version a dependency needs", () => {
    expect(dependencyText({ id: "notes", state: "old", version: ">=2.0.0", installed: "1.0.0" })).toContain(">=2.0.0");
  });
});
