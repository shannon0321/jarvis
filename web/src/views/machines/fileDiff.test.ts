import { describe, expect, it } from "vitest";
import {
  classifySensitivePathClient,
  computeLineDiff,
  detectLineEnding,
  normalizeToLF,
  restoreLineEnding,
} from "./fileDiff";

describe("fileDiff helpers", () => {
  it("computes unified line diff, preserves CRLF/CR line endings, and classifies sensitive paths", () => {
    const diff = computeLineDiff("a\nb\nc\n", "a\nb-edited\nc\nd\n");
    expect(diff.changed).toBe(true);
    expect(diff.added).toBe(2);
    expect(diff.removed).toBe(1);
    expect(diff.hunks.length).toBe(1);

    // CRLF line ending detection, normalization, restoration, and minimal diff
    const crlfOriginal = "alpha\r\nbeta\r\ngamma\r\n";
    expect(detectLineEnding(crlfOriginal)).toBe("crlf");
    expect(detectLineEnding("a\rb\r")).toBe("cr");
    expect(detectLineEnding("a\nb\n")).toBe("lf");
    expect(detectLineEnding("alpha\r\nbeta\ngamma\n")).toBe("mixed");
    expect(detectLineEnding("a\rb\nc\n")).toBe("mixed");
    expect(detectLineEnding("a\r\nb\rc\r")).toBe("mixed");
    const lfDraft = normalizeToLF(crlfOriginal).replace("beta", "beta-2");
    const crlfRestored = restoreLineEnding(lfDraft, "crlf");
    expect(crlfRestored).toBe("alpha\r\nbeta-2\r\ngamma\r\n");
    const crlfDiff = computeLineDiff(crlfOriginal, crlfRestored);
    expect(crlfDiff.changed).toBe(true);
    expect(crlfDiff.added).toBe(1);
    expect(crlfDiff.removed).toBe(1);
    expect(crlfDiff.hunks[0]?.lines.map((l) => `${l.type}:${l.text}`)).toEqual([
      "context:alpha",
      "del:beta",
      "add:beta-2",
      "context:gamma",
    ]);

    // Line-ending-only changes are shown explicitly instead of hidden as identical lines.
    const eolOnlyDiff = computeLineDiff("a\r\nb\n", "a\nb\n");
    expect(eolOnlyDiff.changed).toBe(true);
    expect(eolOnlyDiff.hunks[0]?.lines.map((l) => `${l.type}:${l.text}`)).toEqual([
      "del:a\\r",
      "add:a",
      "context:b",
    ]);

    expect(classifySensitivePathClient(".env")).toEqual({ sensitive: true, reason: "env" });
    expect(classifySensitivePathClient(".env.example").sensitive).toBe(false);
    expect(classifySensitivePathClient("hub.json")).toEqual({ sensitive: true, reason: "hub_config" });
    expect(classifySensitivePathClient("id_rsa")).toEqual({ sensitive: true, reason: "private_key" });
    expect(classifySensitivePathClient("/home/dev/.aws/config")).toEqual({ sensitive: true, reason: "credentials" });
    expect(classifySensitivePathClient("/home/dev/.ssh/config")).toEqual({ sensitive: true, reason: "private_key" });
  });
});
