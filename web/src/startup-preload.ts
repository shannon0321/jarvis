// The inline <head> script vite.config.ts's startup-preload plugin writes into index.html, the brotli copies it
// writes of the files that script and the page load, and its checks of the startup namespaces and the first screen's
// size. It lives here, with no imports of the client code, so the config
// can load it and a test can check it against src/i18n/index.ts: the languages it has catalogs for (LANGS) and how it
// picks one (preferredLanguage) must stay the same as the client's.
import { readdirSync, readFileSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { promisify } from "node:util";
import { brotliCompress, constants, gzip as gzipCompress } from "node:zlib";
import { startupMatcher } from "./i18n/startup-keys";

/** The languages under `dir` (src/i18n/locales): code → the language subtags its _meta.json matches. Build time only. */
export function localeDirs(dir: string): Record<string, string[]> {
  const out: Record<string, string[]> = {};
  for (const d of readdirSync(dir, { withFileTypes: true })) {
    if (!d.isDirectory()) continue;
    try {
      out[d.name] = (JSON.parse(readFileSync(join(dir, d.name, "_meta.json"), "utf8")) as { matches: string[] }).matches;
    } catch {
      // not a language directory
    }
  }
  return out;
}

export interface PreloadFiles {
  shared: string[];
  app: string[];
  screen: string[];
  catalogs: Record<string, string>;
  /** language subtag → language code (each _meta.json's matches) */
  matches: Record<string, string>;
}

/** The script: it adds a modulepreload (or style preload) link for the preferred language's catalog and the page's files. */
export function preloadScript(files: PreloadFiles): string {
  return `(function () {
  var files = ${JSON.stringify(files)};
  function add(href) {
    var l = document.createElement("link");
    if (/\\.css$/.test(href)) {
      l.rel = "preload";
      l.as = "style";
    } else l.rel = "modulepreload";
    l.crossOrigin = "";
    l.href = "./" + href;
    document.head.appendChild(l);
  }
  var lang = null;
  try { lang = localStorage.getItem("persona.language"); } catch (e) {}
  if (!Object.prototype.hasOwnProperty.call(files.catalogs, lang)) {
    var tag = (navigator.languages && navigator.languages[0]) || navigator.language || "";
    var primary = tag.trim().replace(/_/g, "-").split("-")[0].toLowerCase();
    lang = Object.prototype.hasOwnProperty.call(files.matches, primary) ? files.matches[primary] : "en";
  }
  var base = new URL(document.baseURI).pathname;
  var path = location.pathname.indexOf(base) === 0 ? location.pathname.slice(base.length - 1) : location.pathname;
  var screen = /^\\/screen\\/[^/]/.test(path);
  [files.catalogs[lang]].concat(files.shared, screen ? files.screen : files.app).forEach(add);
})();`;
}

/** The smallest file worth a brotli copy: server/internal/webasset MinSize, below which the hub compresses nothing. */
export const BROTLI_MIN_SIZE = 1024;
/** Bounded worker pool for release precompression so concurrent builds do not fan out threads and encoder memory. */
export const BROTLI_CONCURRENCY = 4;

const brotliCompressAsync = promisify(brotliCompress);
// Quality 11 with the input's size as hint, so the same bytes always give the same copy.
const brotli = (data: Buffer) =>
  brotliCompressAsync(data, { params: { [constants.BROTLI_PARAM_QUALITY]: 11, [constants.BROTLI_PARAM_SIZE_HINT]: data.length } });

async function runPool<T>(items: readonly T[], concurrency: number, work: (item: T) => Promise<void>): Promise<void> {
  if (!items.length) return;
  const limit = Math.max(1, Math.min(Math.floor(concurrency), items.length));
  let next = 0;
  await Promise.all(Array.from({ length: limit }, async () => {
    while (next < items.length) {
      const index = next++;
      await work(items[index]);
    }
  }));
}

/** Write the Brotli copies and record the size the hub will serve for each file. */
export async function brotliCopies(dir: string, files: string[], concurrency = BROTLI_CONCURRENCY): Promise<Map<string, number>> {
  const sizes = new Map<string, number>();
  await runPool(files, concurrency, async (file) => {
    const data = await readFile(join(dir, file));
    const br = data.length >= BROTLI_MIN_SIZE ? await brotli(data) : undefined;
    if (br && br.length < data.length) {
      await writeFile(join(dir, `${file}.br`), br);
      sizes.set(file, br.length);
    } else {
      sizes.set(file, data.length);
    }
  });
  return sizes;
}

export const FIRST_SCREEN_BUDGET = 640_000;
export const IDLE_TIER_BUDGET = 128_000;

function budget(label: string, bytes: number, warnAt: number, limit: number) {
  const level = bytes > limit ? "error" : bytes >= warnAt ? "warn" : "info";
  const advice = level === "info" ? "" : ". Check for eager imports of heavy libraries and optional pages.";
  const line = `startup-preload: ${label} ${bytes} B of ${limit} B${advice}`;
  return { level, line } as const;
}

/** Each locale pays for the shared files and its own catalog. Idle files are counted once, beyond startup. */
export function startupBudgets(screens: [string, string[]][], sizes: ReadonlyMap<string, number>, idleBytes: number) {
  const reports = screens.map(([lang, files]) => {
    const bytes = files.reduce((sum, file) => {
      const size = sizes.get(file);
      if (size === undefined) throw new Error(`startup-preload: missing size for ${file}`);
      return sum + size;
    }, 0);
    return budget(`first screen ${lang} (Brotli)`, bytes, 615_000, FIRST_SCREEN_BUDGET);
  });
  reports.push(budget("idle tier (gzip)", idleBytes, 96_000, IDLE_TIER_BUDGET));
  return reports;
}

const gzip = promisify(gzipCompress);

/** What the built-in hub sends for `files` (paths below `dir`, none with a brotli copy) once the release precompressed
 *  them (server/internal/webasset): each one gzipped at the best level, or the file itself under BROTLI_MIN_SIZE. Build
 *  time only. */
export async function gzipBytes(dir: string, files: string[], concurrency = BROTLI_CONCURRENCY): Promise<number> {
  let total = 0;
  await runPool(files, concurrency, async (file) => {
    const data = await readFile(join(dir, file));
    const size = data.length < BROTLI_MIN_SIZE ? data.length : (await gzip(data, { level: 9 })).length;
    total += size;
  });
  return total;
}

// The arguments of the call whose "(" ends just before `from` in `code`, as written and split at its top-level commas;
// null when it never closes (not a call).
function callArgs(code: string, from: number): string[] | null {
  const args: string[] = [];
  let depth = 0;
  let start = from;
  for (let i = from; i < code.length; i++) {
    const c = code[i];
    if (c === '"' || c === "'" || c === "`") {
      for (i++; i < code.length && code[i] !== c; i++) if (code[i] === "\\") i++;
    } else if ("([{".includes(c)) depth++;
    else if (")]}".includes(c) && depth-- === 0) return [...args, code.slice(start, i)].filter((a) => a.trim());
    else if (c === "," && !depth) {
      args.push(code.slice(start, i));
      start = i + 1;
    }
  }
  return null;
}

/**
 * The modules a source file (`code`) loads at idle: the "x" of each `lazyPage(() => import("x")…, { idle: true })`, as
 * written, wherever `idle` stands among its options. Throws on a lazyPage marked idle whose loader is written another
 * way, and on one whose options are not an object literal: either would load at idle without counting against
 * IDLE_TIER_BUDGET. Build time only.
 */
export function idleImports(code: string): string[] {
  const specs: string[] = [];
  for (const m of code.matchAll(/(?<!function\s*)\blazyPage\(/g)) { // each call, not lazyPage's own definition
    const [load, opts] = callArgs(code, m.index + m[0].length) ?? [];
    if (opts === undefined) continue;
    const call = `lazyPage(${load.trim().slice(0, 60)}…)`;
    if (!opts.trim().startsWith("{")) throw new Error(`${call}: write its options as an object literal, so the idle tier's budget sees whether it is idle`);
    if (!/\bidle\b(?!\s*:\s*false\b)/.test(opts)) continue;
    const spec = /^\(\s*\)\s*=>\s*import\(\s*(["'])([^"'`]+)\1\s*\)/.exec(load.trim())?.[2];
    if (!spec) throw new Error(`${call} is idle, but its loader is not \`() => import("…")\`, so the idle tier's budget cannot count it`);
    specs.push(spec);
  }
  return specs;
}

/**
 * What the first screen's chunks (`code`) read of the client catalog (`keys`, each `namespace.name`) that `startup`
 * (src/i18n/startup-namespaces.json, src/i18n/startup-keys.ts) leaves to the rest, as the entries to add, sorted. A
 * key literal ("ns.name", 'ns.name' or `ns.name…) may be completed by a template or a wrapper's suffix, so it reads
 * every key that begins with it: it asks for `ns.name` when any of those is left out, and for the whole namespace
 * when it holds no name ("ns." + x). Those keys could be read before the rest of the catalog is in
 * (src/i18n/index.ts startI18n), so the build fails on any. Build time only.
 */
export function startupGaps(code: string[], keys: Iterable<string>, startup: readonly string[]): string[] {
  const inStartup = startupMatcher(startup);
  const byNamespace = new Map<string, string[]>();
  for (const key of keys) {
    const ns = key.slice(0, key.indexOf("."));
    const list = byNamespace.get(ns);
    if (list) list.push(key);
    else byNamespace.set(ns, [key]);
  }
  const gaps = new Set<string>();
  for (const c of code) {
    for (const [, ns, name] of c.matchAll(/["'`]([a-z0-9][a-z0-9-]*)\.(\w*)/g)) {
      const start = `${ns}.${name}`;
      if (byNamespace.get(ns)?.some((key) => key.startsWith(start) && !inStartup(key))) gaps.add(name ? start : ns);
    }
  }
  // An entry another one already takes ("ns" over "ns.a", "ns.a" over "ns.ab") is left out.
  const covers = (wider: string, entry: string) => wider !== entry && (wider.includes(".") ? entry.startsWith(wider) : entry.startsWith(`${wider}.`));
  return [...gaps].filter((entry) => ![...gaps].some((wider) => covers(wider, entry))).sort();
}
