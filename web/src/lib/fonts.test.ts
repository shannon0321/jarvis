/// <reference types="node" />
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { hanLang, SANS, SERIF, withFallback } from "./fonts";

it("keeps Chinese shaping around quoted text, separate lines and emoticons", () => {
  for (const text of ["Plan 123 骨直令返", "复盘「東京タワー」", "请检查“한글”内容", "中文「ㄅㄆㄇ」", "骨の形\n字形", "¯\\_(ツ)_/¯ 继续"]) {
    expect(hanLang(text), text).toBe("zh-Hans");
  }
});

it("leaves other scripts and Han used with kana, Hangul or Bopomofo in the inherited language", () => {
  for (const text of ["Plan 123", "Résumé", "سلام", "東京タワー", "骨の形", "最新ニュース：表示を確認", "한국 漢字", "骨 ㄍㄨˇ"]) {
    expect(hanLang(text)).toBeUndefined();
  }
});

describe("withFallback", () => {
  it("puts the system sans after fonts this machine may lack", () => {
    expect(withFallback("Calibri")).toBe(`Calibri,${SANS}`);
    expect(withFallback('"等线", "Microsoft YaHei"')).toBe(`"等线", "Microsoft YaHei",${SANS}`);
  });
  it("keeps serif for fonts that are serif", () => {
    expect(withFallback("'Times New Roman'")).toBe(`'Times New Roman',${SERIF}`);
    expect(withFallback("宋体")).toBe(`宋体,${SERIF}`);
    expect(withFallback("SimSun")).toBe(`SimSun,${SERIF}`);
  });
  it("leaves lists that already end in a generic family", () => {
    expect(withFallback("Arial, sans-serif")).toBe("Arial, sans-serif");
    expect(withFallback("")).toBe("");
  });
  it("puts Chinese sans fonts before the generic one", () => {
    expect(SANS.indexOf("PingFang SC")).toBeLessThan(SANS.indexOf("sans-serif"));
    expect(SANS).toContain("Noto Sans CJK SC");
  });
});

it("uses the same Simplified Chinese faces after the Latin faces in prose and code", () => {
  const css = readFileSync(new URL("../styles.css", import.meta.url), "utf8");
  const stacks = Object.fromEntries([...css.matchAll(/(--font-[\w-]+): ([^;]+);/g)].map(([, key, value]) => [key, value]));
  for (const role of ["sans", "serif", "mono", "inline-code"]) {
    const stack = stacks[`--font-${role}`]?.replace(/var\((--font-[\w-]+)\)/g, (_, name) => stacks[name]);
    expect(stack, role).toMatch(/.+, "PingFang SC", .*"Noto Sans CJK SC", .*"Microsoft YaHei", .*(serif|monospace)$/);
  }
});
