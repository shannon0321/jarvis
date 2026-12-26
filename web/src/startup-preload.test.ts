// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { brotliDecompressSync, gzipSync } from "node:zlib";
import { LANG_MATCHES, LANGS, preferredLanguage } from "./i18n";
import { shellFingerprint } from "./lib/web-shell";
import {
  BROTLI_CONCURRENCY, brotliCopies, BROTLI_MIN_SIZE, gzipBytes, idleImports, localeDirs, preloadScript, startupBudgets, startupGaps,
} from "./startup-preload";

const langs = localeDirs(join(__dirname, "i18n/locales"));

const files = {
  shared: ["assets/react.js"],
  app: ["assets/App.js", "assets/App.css"],
  screen: ["assets/ScreenView.js"],
  catalogs: Object.fromEntries(Object.keys(langs).map((lang) => [lang, `assets/${lang}.js`])),
  matches: Object.fromEntries(Object.entries(langs).flatMap(([lang, ms]) => ms.map((m) => [m.toLowerCase(), lang]))),
};

// Runs the inline script on a <head> holding only the page's <base> (index.html always has one, set by the hub) and
// returns the hrefs it added, in order.
function run(base = "/"): string[] {
  document.head.innerHTML = `<base href="${base}" />`;
  new Function(preloadScript(files))();
  return [...document.head.querySelectorAll("link")].map((l) => l.getAttribute("href")!.replace(/^\.\//, ""));
}

afterEach(() => {
  localStorage.clear();
  vi.restoreAllMocks();
  document.head.innerHTML = "";
});

describe("startup preload script", () => {
  it("has a catalog for every client language", () => {
    expect(Object.keys(langs).sort()).toEqual([...LANGS].sort());
    expect(files.matches).toEqual(LANG_MATCHES);
  });

  it.each([
    [null, ["zh-TW"]],
    [null, ["zh_CN"]],
    [null, ["fr-FR", "zh-CN"]],
    [null, []],
    ["zh-Hans", ["en-US"]],
    ["en", ["zh-CN"]],
    ["klingon", ["zh-CN"]],
  ])("picks the catalog preferredLanguage picks (stored %s, system %j)", (stored, languages) => {
    if (stored) localStorage.setItem("persona.language", stored);
    vi.spyOn(navigator, "languages", "get").mockReturnValue(languages);
    vi.spyOn(navigator, "language", "get").mockReturnValue(languages[0] ?? "");
    expect(run()[0]).toBe(files.catalogs[preferredLanguage()]);
  });

  it("preloads App on client pages and only the screen view on the live screen", () => {
    expect(run()).toEqual([files.catalogs[preferredLanguage()], ...files.shared, ...files.app]);
    window.history.pushState(null, "", "/screen/mac");
    try {
      expect(run()).toEqual([files.catalogs[preferredLanguage()], ...files.shared, ...files.screen]);
      window.history.pushState(null, "", "/persona/screen/mac");
      expect(run("/persona/")).toEqual([files.catalogs[preferredLanguage()], ...files.shared, ...files.screen]);
      window.history.pushState(null, "", "/persona/");
      expect(run("/persona/")).toEqual([files.catalogs[preferredLanguage()], ...files.shared, ...files.app]);
    } finally {
      window.history.pushState(null, "", "/");
    }
  });

  it("leaves a running page with the fingerprint of the shell it came from, so only another build reloads it", () => {
    const head = (app: string) => `<base href="/"><script type="module" src="./assets/main.js"></script><script>${preloadScript({ ...files, app: [app] })}</script>`;
    document.head.innerHTML = head("assets/App.js");
    new Function(preloadScript({ ...files, app: ["assets/App.js"] }))();
    expect(document.head.querySelectorAll("link").length).toBeGreaterThan(0);
    expect(shellFingerprint(document.head.innerHTML)).toBe(shellFingerprint(head("assets/App.js")));
    expect(shellFingerprint(document.head.innerHTML)).not.toBe(shellFingerprint(head("assets/App2.js")));
  });
});

describe("brotli copies", () => {
  it("writes name.br beside each file of 1 KB or more, decoding to it, the same bytes every time", async () => {
    const dir = mkdtempSync(join(tmpdir(), "startup-br-"));
    mkdirSync(join(dir, "assets"));
    const big = "export const greeting = \"hello\";\n".repeat(100);
    writeFileSync(join(dir, "assets/App-1.js"), big);
    writeFileSync(join(dir, "assets/small-2.js"), "x".repeat(BROTLI_MIN_SIZE - 1));
    const sizes = await brotliCopies(dir, ["assets/App-1.js", "assets/small-2.js"]);
    const br = readFileSync(join(dir, "assets/App-1.js.br"));
    expect(sizes.get("assets/App-1.js")).toBe(br.length);
    expect(sizes.get("assets/small-2.js")).toBe(BROTLI_MIN_SIZE - 1);
    expect(brotliDecompressSync(br).toString()).toBe(big);
    expect(existsSync(join(dir, "assets/small-2.js.br"))).toBe(false);
    await brotliCopies(dir, ["assets/App-1.js"]);
    expect(readFileSync(join(dir, "assets/App-1.js.br")).equals(br)).toBe(true);
    rmSync(dir, { recursive: true });
  });

  it("caps worker concurrency at 4 and emits byte-identical .br copies across many files", async () => {
    expect(BROTLI_CONCURRENCY).toBe(4);
    const dir = mkdtempSync(join(tmpdir(), "startup-br-pool-"));
    mkdirSync(join(dir, "assets"));
    const names = Array.from({ length: 10 }, (_, i) => `assets/chunk-${i}.js`);
    for (const [i, name] of names.entries()) {
      writeFileSync(join(dir, name), `export const chunk${i} = "${"abcdefghij".repeat(20)}";\n`.repeat(15 + i));
    }
    const pooled = await brotliCopies(dir, names);
    const pooledBytes = new Map(names.map((name) => [name, readFileSync(join(dir, `${name}.br`))]));
    const serial = await brotliCopies(dir, names, 1);
    for (const name of names) {
      expect(pooled.get(name)).toBe(serial.get(name));
      expect(readFileSync(join(dir, `${name}.br`)).equals(pooledBytes.get(name)!)).toBe(true);
    }
    rmSync(dir, { recursive: true });
  });
});

describe("startup budgets", () => {
  const screens: [string, string[]][] = [["en", ["app", "en"]], ["zh-Hans", ["app", "zh"]]];
  const reports = (app: number, idle: number) =>
    startupBudgets(screens, new Map([["app", app], ["en", 1000], ["zh", 1001]]), idle);

  it("warns on substantial growth and identifies the affected language or tier", () => {
    const [en, zh, idle] = reports(613_999, 95_999);
    expect(en.level).toBe("info");
    expect(zh.level).toBe("warn");
    expect(zh.line).toContain("zh-Hans (Brotli) 615000 B");
    expect(idle.level).toBe("info");
    expect(reports(613_999, 96_000)[2].level).toBe("warn");
  });

  it("allows the limits and rejects only the tiers that exceed them", () => {
    expect(reports(639_000, 128_000).map((r) => r.level)).toEqual(["warn", "error", "warn"]);
    expect(reports(638_999, 128_001).map((r) => r.level)).toEqual(["warn", "warn", "error"]);
  });

  it("rejects an unmeasured asset", () => {
    expect(() => startupBudgets(screens, new Map(), 0)).toThrow("missing size for app");
  });
});

describe("idle tier", () => {
  it("finds the modules lazyPage loads at idle, not those it loads on intent or when shown", () => {
    const code = [
      'const Palette = lazyPage(() => import("./views/Palette").then((m) => m.Palette), { idle: true });',
      'const Settings = lazyPage(() => import("./views/Settings").then((m) => m.Settings), { routes: ["settings"] });',
      "const Chart = lazyPage(() => import('./Chart').then((m) => m.Chart), {\n  idle: true,\n});",
      'const Diff = lazyPage(() => import("./DiffView").then((m) => m.DiffView));',
      'const idle = { idle: true };',
      'const Inbox = lazyPage(() => import("./views/Inbox").then((m) => m.Inbox), { idle: true, routes: ["inbox"] });',
      'const Kb = lazyPage(() => import("./views/Kb").then((m) => m.Kb), { routes: ["kb"], idle: true });',
      'const Todos = lazyPage(() => import("./views/Todos").then((m) => m.Todos), { idle: false, routes: ["todos"] });',
      "export function lazyPage(load, opts = {}) {}",
    ].join("\n");
    expect(idleImports(code)).toEqual(["./views/Palette", "./Chart", "./views/Inbox", "./views/Kb"]);
  });

  it.each([
    ['lazyPage(() => codeViews().then((m) => m.Header), { idle: true })', "its loader is not"],
    ['lazyPage(() => import("./Header"), opts)', "object literal"],
  ])("refuses an idle page it cannot count: %s", (code, why) => {
    expect(() => idleImports(code)).toThrow(why);
  });

  it("counts each file gzipped at the best level, or as it is under 1 KB", async () => {
    const dir = mkdtempSync(join(tmpdir(), "idle-gz-"));
    mkdirSync(join(dir, "assets"));
    const big = "export const greeting = \"hello\";\n".repeat(100);
    writeFileSync(join(dir, "assets/Palette-1.js"), big);
    writeFileSync(join(dir, "assets/small-2.js"), "x".repeat(BROTLI_MIN_SIZE - 1));
    expect(await gzipBytes(dir, ["assets/Palette-1.js", "assets/small-2.js"])).toBe(gzipSync(big, { level: 9 }).length + BROTLI_MIN_SIZE - 1);
    rmSync(dir, { recursive: true });
  });
});

describe("startup catalog check", () => {
  const keys = ["common.ok", "common.cancel", "page.title", "page.title_one", "page.title_other", "page.step_a", "page.step_b", "menu.open", "menu.close", "settings.avatar", "unread.x"];

  it("names each key the first screen's code reads that the startup list leaves to the rest", () => {
    const code = ['t("common.ok");t("page.title",{count:n});x(`page.step_${n}`);y("settings.json");z("other.key")', "w('menu.open')"];
    expect(startupGaps(code, keys, ["common"])).toEqual(["menu.open", "page.step_", "page.title"]);
    expect(startupGaps(code, keys, ["common", "menu.open", "page.step_", "page.title"])).toEqual([]);
    expect(startupGaps(code, keys, ["common", "menu", "page"])).toEqual([]);
  });

  it("asks for the whole namespace when the code names none of the key, and only for it", () => {
    expect(startupGaps(['t("page."+k)'], keys, ["page.title"])).toEqual(["page"]);
    expect(startupGaps(['t("page."+k);t("page.title");t("page.step_a")'], keys, [])).toEqual(["page"]);
  });

  it("takes a listed key's plural forms and the suffixes a wrapper adds", () => {
    expect(startupGaps(['t("page.title",{count:2});say("page.step")'], keys, ["page.title", "page.step"])).toEqual([]);
    expect(startupGaps(['say("page.step")'], keys, ["page.step_a"])).toEqual(["page.step"]);
  });

  it("passes a string that only looks like a key", () => {
    expect(startupGaps(['y("settings.json");z("unread.")'], keys, ["unread"])).toEqual([]);
  });
});
