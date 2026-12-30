/// <reference types="vitest/config" />
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";
import { brotliDecompressSync } from "node:zlib";
import { init, parse, ImportType } from "es-module-lexer";
import { fileURLToPath } from "node:url";
import { defineConfig, type Logger, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { brotliCopies, gzipBytes, idleImports, localeDirs, preloadScript, startupBudgets, startupGaps } from "./src/startup-preload";
import { classicWorkerProblem } from "./src/sw-entry-check";
import { catalogId, clientKeys, i18nCatalogs, startupEntries } from "./i18n-catalogs";
import { thirdPartyLicenses } from "./third-party-licenses";
import { compatBootstrap } from "./compat-bootstrap";
import { testWorkerLimit } from "./test-scheduling";

// `npm run dev` talks to a hub through Vite's proxy: PERSONA_HUB_URL (eval "$(python3 ../scripts/persona_config.py env)").
const environment = (globalThis as { process?: { env: Record<string, string | undefined> } }).process?.env ?? {};
const hub = environment.PERSONA_HUB_URL || "http://127.0.0.1:18660";

// The hub admin UI is its own page, admin/index.html. Its code goes under admin/assets/, which the hub
// serves only to sources inside admin.access; the client's bundle never references it.
// The admin UI's strings (src/i18n/locales/<lang>/admin.ts and its admin-*.json) are admin code too.
const adminStrings = /\/src\/i18n\/locales\/[^/]+\/(?:admin-[\w-]+\.json|_meta\.json\?catalog=admin)$/;
const adminOnly = (ids: string[]) =>
  ids.length > 0 && ids.every((id) => id.includes("/src/admin/") || id.endsWith("/admin/index.html") || (adminStrings.test(id) || id.startsWith("\0i18n-catalog:admin:")));

// Dev only: /admin and its client-side routes get admin/index.html (Vite's own fallback is the root index.html).
const adminFallback: Plugin = {
  name: "admin-fallback",
  apply: "serve",
  configureServer(server) {
    server.middlewares.use((req, _res, next) => {
      const r = req as unknown as { url?: string };
      const [path, query] = (r.url ?? "").split(/\?(.*)/s);
      if ((path === "/admin" || path.startsWith("/admin/")) && !path.split("/").pop()!.includes(".")) {
        r.url = "/admin/index.html" + (query ? `?${query}` : "");
      }
      next();
    });
  },
};

// Dev only: the component showcase's pictures (showcase.html, #829). The hub serves an extension's own picture (a ref) at
// /api/v1/extensions/<id>/-/image/<token>; the showcase's fake hub writes "dev-showcase.<ref>" as the token (a real one
// never starts so), and this serves the file of that name from src/showcase/images (anything else goes on to the hub).
const showcaseImages: Plugin = {
  name: "showcase-images",
  apply: "serve",
  configureServer(server) {
    const dir = fileURLToPath(new URL("./src/showcase/images/", import.meta.url));
    server.middlewares.use(async (req, res, next) => {
      const m = /^\/api\/v1\/extensions\/showcase\/-\/image\/dev-showcase\.([A-Za-z0-9_.-]+)(?:\?|$)/.exec(req.url ?? "");
      if (!m || m[1].includes("..")) return next();
      const { readFile } = await import("node:fs/promises");
      try {
        const body = await readFile(dir + m[1] + ".png");
        res.setHeader("Content-Type", "image/png");
        res.setHeader("X-Content-Type-Options", "nosniff");
        res.end(body);
      } catch {
        res.statusCode = 404;
        res.end();
      }
    });
  },
};

const sha256 = (data: Buffer) => createHash("sha256").update(data).digest("hex");

function cachedBrotli(path: string, data: Buffer) {
  if (!existsSync(path)) return;
  const compressed = readFileSync(path);
  try {
    if (brotliDecompressSync(compressed).equals(data)) return compressed;
  } catch {
    // A damaged copy is a miss. The release encoder replaces it below.
  }
}

// The encoder (including its quality and size hint) lives in startup-preload.
// The publisher checks both sides of each compressed representation.
async function compressStartup(dir: string, files: string[]) {
  const recipe = sha256(readFileSync(new URL("./src/startup-preload.ts", import.meta.url)));
  const cache = join("node_modules/.cache/brotli", process.versions.brotli!, recipe);
  mkdirSync(cache, { recursive: true });
  const sizes = new Map<string, number>();
  const missing = new Map<string, string>();
  const copies: Record<string, string[]> = {};
  for (const file of files) {
    const data = readFileSync(join(dir, file));
    const key = sha256(data);
    const compressed = cachedBrotli(join(cache, key), data);
    if (compressed) {
      writeFileSync(join(dir, file + ".br"), compressed);
      sizes.set(file, compressed.length);
      copies[file] = [key, sha256(compressed)];
    } else {
      missing.set(file, key);
    }
  }
  for (const [file, size] of await brotliCopies(dir, [...missing.keys()])) {
    sizes.set(file, size);
    const copy = join(dir, file + ".br");
    if (!existsSync(copy)) continue;
    const key = missing.get(file)!;
    copyFileSync(copy, join(cache, key));
    copies[file] = [key, sha256(readFileSync(copy))];
  }
  writeFileSync(join(dir, ".vite/brotli.json"), JSON.stringify(copies) + "\n");
  return sizes;
}

// Build only: main.tsx loads the language catalog, then React, then App, each a dynamic import that starts only when
// the one before is in, so a cold first load waits for them one after another. This lets the client page's <head>
// start fetching all of them at once (modulepreload fetches and parses, it does not run them: App still runs after
// the catalog is set). The catalog is the preferred language's, picked like i18n/index.ts preferredLanguage (the
// script is src/startup-preload.ts, tested against it); the live screen (/screen/<machine>, screen/screen.ts) never
// loads App, so it gets only the catalog.
//
// The catalog is the first screen's part of it (client-startup, web/i18n-catalogs.ts): the rest loads once the page
// has started (i18n/index.ts startI18n), and holdLazyImports makes every other module wait for it. So the first
// screen's chunks, all that can run before it, must read only that part: the build fails, naming the keys (or the
// namespaces) to add to src/i18n/startup-namespaces.json, if they name another.
//
// The same files, with main and everything it imports statically and the rest of the catalog, are what a cold first
// screen fetches: in the release build (`npm run build`, mode "release") each of 1 KB or more gets a brotli copy beside
// it once they are written (name.br, src/startup-preload.ts brotliCopies), and those exact sizes are checked against
// the per-language budget. The idle tier counts only the additional assets loaded by lazyPage with idle enabled. Other
// modes (build:development, a bare `vite build`) skip the copies and the budgets; every mode still checks the startup
// catalog above.
function startupPreload(): Plugin {
  let release = false;
  let startup: string[] | undefined; // the first screen's files, set by transformIndexHtml for the client page
  let screens: [string, string[]][] = []; // each language's first screen of the App (not the live screen)
  const idle = new Set<string>(); // the modules lazyPage loads at idle, found by transform
  let idleFiles: string[] = []; // their files beyond the first screen's, set by transformIndexHtml
  let logger: Logger | undefined;
  return {
    name: "startup-preload",
    apply: "build",
    configResolved(config) {
      release = config.mode === "release";
      logger = config.logger;
    },
    async transform(code, id) {
      if (!id.includes("/src/") || !code.includes("lazyPage(")) return;
      let specs: string[];
      try {
        specs = idleImports(code);
      } catch (e) {
        this.error(`startup-preload: ${(e as Error).message}`); // Rollup names the file
      }
      for (const spec of specs) {
        const target = await this.resolve(spec, id);
        if (!target) this.error(`startup-preload: ${id} loads ${spec} at idle, which does not resolve`);
        idle.add(target.id);
      }
    },
    async writeBundle({ dir }) {
      if (!startup) this.error("startup-preload: index.html was not transformed, so the first screen's files are unknown");
      if (!release) return;
      const sizes = await compressStartup(dir!, startup);
      const idleBytes = await gzipBytes(dir!, idleFiles);
      for (const { level, line } of startupBudgets(screens, sizes, idleBytes)) {
        if (level === "error") this.error(line);
        else logger?.[level](line);
      }
    },
    transformIndexHtml: {
      order: "post",
      handler(html, ctx) {
        if (!ctx.bundle || ctx.chunk?.name !== "main") return html; // not admin/index.html
        const chunks = Object.values(ctx.bundle).filter((c) => c.type === "chunk");
        // Count the entry facade as well as its dependencies when the module lives in a shared chunk.
        const byModule = (path: string) => chunks.find(c => c.facadeModuleId?.endsWith(path)) ?? chunks.find((c) => c.moduleIds.some((id) => id.endsWith(path)));
        const find = (path: string) => {
          const chunk = byModule(path);
          if (!chunk) throw new Error(`startup-preload: no chunk holds ${path}`);
          return chunk;
        };
        // Each group: the chunks of its roots and everything they import statically, the JS and the CSS, minus the
        // files the page already loads (main and its static imports have their tags; a page group skips the shared one).
        const group = (roots: (typeof chunks)[number][], loaded: Set<string>) => {
          const files: string[] = [];
          const visit = (chunk: (typeof chunks)[number]) => {
            if (loaded.has(chunk.fileName)) return;
            loaded.add(chunk.fileName);
            files.push(chunk.fileName, ...(chunk.viteMetadata?.importedCss ?? []));
            for (const name of chunk.imports) visit(chunks.find((c) => c.fileName === name)!);
          };
          roots.forEach(visit);
          return files;
        };
        const langs = localeDirs(fileURLToPath(new URL("./src/i18n/locales", import.meta.url)));
        const meta = (lang: string) => fileURLToPath(new URL(`./src/i18n/locales/${lang}/_meta.json`, import.meta.url));
        const catalogs = (kind: "client-startup" | "client-rest") =>
          Object.fromEntries(Object.keys(langs).map((lang) => [lang, find(catalogId(kind, meta(lang))).fileName]));
        const main = new Set<string>();
        // main, what it imports statically and their CSS: the page's own tags (Vite preloads the whole static closure)
        const entry = group([ctx.chunk], main);
        const shared = group(startupRoots.shared.map(find), main);
        const page = (roots: string[]) => group(roots.map(find), new Set([...main, ...shared]));
        const files = {
          shared,
          app: page(startupRoots.app),
          screen: page(startupRoots.screen),
          catalogs: catalogs("client-startup"),
          matches: Object.fromEntries(Object.entries(langs).flatMap(([lang, ms]) => ms.map((m) => [m.toLowerCase(), lang]))),
        };
        const script = preloadScript(files);
        // What runs before the rest of the catalog is in: the static closure of each startup root.
        const first = new Set([...entry, ...shared, ...files.app, ...files.screen]);
        const gaps = startupGaps(chunks.filter((c) => first.has(c.fileName)).map((c) => c.code), clientKeys(meta("en")), startupEntries(meta("en")));
        if (gaps.length) {
          throw new Error(`startup-preload: the first screen's code names ${gaps.join(", ")}, which the page reads before the rest of the catalog is in: add them to src/i18n/startup-namespaces.json (a key there takes every key that begins with it, a namespace all of it; list a namespace whole only when the first screen reads most of it)`);
        }
        startup = [...new Set([...entry, ...shared, ...files.app, ...files.screen, ...Object.values(files.catalogs), ...Object.values(catalogs("client-rest"))])];
        if (!idle.size) throw new Error("startup-preload: no lazyPage(…, { idle: true }) was found, so the idle tier's budget would check nothing");
        idleFiles = group([...idle].map(find), new Set([...first, ...startup]));
        screens = Object.entries(files.catalogs).map(([lang, catalog]) => [lang, [...new Set([...entry, ...shared, ...files.app, catalog])]]);
        return { html, tags: [{ tag: "script", children: script, injectTo: "head" }] };
      },
    },
  };
}

// Build only: when this build was made, in .build.json beside index.html (SOURCE_DATE_EPOCH when set, for a
// reproducible build). Only unmanaged installs compare it with the embedded build. A dot file, never served.
const buildStamp: Plugin = {
  name: "build-stamp",
  apply: "build",
  generateBundle() {
    const epoch = Number(process.env.SOURCE_DATE_EPOCH);
    const at = Number.isFinite(epoch) && epoch > 0 ? new Date(epoch * 1000) : new Date();
    this.emitFile({ type: "asset", fileName: ".build.json", source: JSON.stringify({ built_at: at.toISOString() }) + "\n" });
  },
};

// Build only: sw.js must not import anything (src/sw-entry-check.ts); the build fails, saying why and how to fix it.
const entryBoundaries: Plugin = {
  name: "entry-boundaries",
  apply: "build",
  generateBundle(_, bundle) {
    for (const chunk of Object.values(bundle)) {
      if (chunk.type !== "chunk" || chunk.fileName.startsWith("admin/")) continue;
      if (chunk.moduleIds.some(id => id.includes("/src/admin/")) ||
          [...chunk.imports, ...chunk.dynamicImports].some(name => name.startsWith("admin/"))) {
        this.error(`Client chunk ${chunk.fileName} exposes admin code`);
      }
    }
    const sw = bundle["sw.js"];
    if (sw?.type !== "chunk") this.error("Missing classic worker sw.js");
    const problem = classicWorkerProblem(sw.code, [...sw.imports, ...sw.dynamicImports]);
    if (problem) this.error(problem);
  },
};

// KaTeX's CSS (src/ui/stream/math.ts) lists each font as woff2, woff and ttf. Every browser the build targets (es2022)
// takes woff2, so the other two are only bytes in every personad: drop them from @font-face, and Rollup no longer
// emits those 40 files. The build fails if a KaTeX update writes its fonts some other way.
const katexFonts: Plugin = {
  name: "katex-fonts",
  enforce: "pre",
  transform(code, id) {
    if (!/\/katex\/dist\/katex(?:\.min)?\.css$/.test(id.split("?")[0])) return;
    const css = code.replace(/,\s*url\([^)]*\)\s*format\(["'](?:woff|truetype)["']\)/g, "");
    if (/\.(?:woff|ttf)\b/.test(css) || !css.includes(".woff2")) this.error(`katex-fonts: ${id} still lists woff or ttf fonts, or no woff2`);
    return { code: css, map: null };
  },
};

// Build only: the page waits for just the first screen's part of the client catalog (src/i18n/index.ts startI18n), so
// every lazy import of the client's code waits for the rest before it runs: `import(x)` becomes one that starts once
// i18nRest() resolves. The download itself does not wait: Vite preloads a lazy chunk (and what it imports) before
// calling the import. Left alone: main.tsx's own imports, which are the first screen (startupPreload checks they read
// only its part); the catalogs' loads; and the admin UI, which waits for the whole catalog.
const holdLazyImports: Plugin = {
  name: "hold-lazy-imports",
  apply: "build",
  async renderChunk(code, chunk) {
    if (!chunk.dynamicImports.length || chunk.moduleIds.some(id =>
      id.endsWith("/src/main.tsx") || id.endsWith("/src/i18n/index.ts") || id.includes("/src/admin/"))) return;
    await init;
    const [imports] = parse(code);
    const parts: string[] = [];
    let start = 0;
    for (const { t, ss, se } of imports) {
      if (t !== ImportType.Dynamic) continue;
      parts.push(code.slice(start, ss), "Promise.resolve(globalThis.__personaI18nRest?.()).then(()=>", code.slice(ss, se), ")");
      start = se;
    }
    return { code: parts.join("") + code.slice(start), map: null };
  },
};

// This module only exports functions. Its re-export from the dock has no startup
// consumer. Let the bundler drop that edge and keep the functions on the card.
const pureCard = /\/src\/views\/chat\/interaction-attribution\.ts$/;

const startupRoots = {
  main: ["/src/main.tsx"],
  shared: ["/node_modules/react/index.js", "/react-dom/client.js", "/src/lib/pwa.ts", "/src/lib/back-close.ts"],
  app: ["/src/app-root.ts", "/src/lib/error-reports-start.ts"],
  screen: ["/src/screen/ScreenView.tsx"],
  admin: ["/src/admin/main.tsx"],
};

// A lazy import starts a separate traversal. Once a module belongs to startup,
// another use on a deferred page cannot split that startup chunk.
function startupChunks(): Plugin {
  const groups = new Map<string, string>();
  return {
    name: "startup-chunks",
    apply: "build",
    buildEnd() {
      groups.clear();
      const ids = [...this.getModuleIds()].sort();
      const consumers = new Map<string, Set<string>>();
      const visit = (id: string, root: string) => {
        const roots = consumers.get(id) ?? new Set<string>();
        if (roots.has(root) || groups.has(id)) return;
        roots.add(root);
        consumers.set(id, roots);
        for (const dependency of this.getModuleInfo(id)!.importedIds) visit(dependency, root);
      };
      for (const [root, entries] of Object.entries(startupRoots)) {
        for (const id of ids) if (entries.some(entry => id.endsWith(entry))) visit(id, root);
      }
      for (const [id, roots] of consumers) {
        if (!pureCard.test(id)) groups.set(id, [...roots].join("-"));
      }

      consumers.clear();
      const lazy = ids.filter(id => this.getModuleInfo(id)!.dynamicImporters.length);
      for (const id of lazy) visit(id, relative(process.cwd(), id));
      for (const [id, roots] of consumers) {
        if (roots.size > 1) groups.set(id, "lazy-" + createHash("sha256").update([...roots].join("\n")).digest("hex").slice(0, 12));
        else if (roots.has("src/admin/App.tsx")) groups.set(id, "admin-app");
      }
      // Keep facades and entry-only modules with their entries. In particular,
      // Vite inlines a JS entry containing only imports into the page itself.
      for (const id of lazy) groups.delete(id);
    },
    outputOptions(options) {
      options.codeSplitting = {
        includeDependenciesRecursively: false,
        groups: [{
          debugName: "consumers",
          name(id) {
            const group = groups.get(id);
            return group === "main" || group === "admin" ? null : group;
          },
        }],
      };
      return options;
    },
  };
}

export default defineConfig({
  plugins: [testWorkerLimit(), katexFonts, i18nCatalogs, react(), tailwindcss(), adminFallback, showcaseImages, startupChunks(), startupPreload(), holdLazyImports, entryBoundaries, buildStamp, thirdPartyLicenses,
    compatBootstrap(fileURLToPath(new URL("./public/compatibility-bootstrap.js", import.meta.url)))],
  server: {
    host: "127.0.0.1",
    proxy: { "/api": { target: hub, changeOrigin: true, ws: true } },
  },
  // The bundle's files are relative to the page's <base>, which the hub points at the sub-path a reverse proxy serves
  // it under; at the root that is "/", as before.
  base: "./",
  // The terminal loads xterm only when opened: pre-bundle it, or the first open in dev re-optimizes and reloads the page.
  // QuickJS too (the html card worker, #4215): found on the first card instead, it reloads the page mid-session.
  optimizeDeps: { include: ["quickjs-emscripten-core", "@jitl/quickjs-wasmfile-release-sync/ffi", "@jitl/quickjs-wasmfile-release-sync/emscripten-module", "@xterm/xterm", "@xterm/addon-fit", "@xterm/addon-clipboard", "@xterm/addon-web-links", "@xterm/addon-search", "@xterm/addon-webgl"] },
  // Tests run in zh-Hans, the source language, so their expectations read like the interface (src/test-support/setup.ts).
  // Node 25+ has its own localStorage, undefined without --localstorage-file, and it hides jsdom's: turn it off.
  // A node_modules that isn't what package-lock.json pins stops the run before any test (scripts/installed-deps.mjs, #4776).
  // Twenty seconds for a test, not five: on a machine that runs other suites the first one of a file that opens the whole app
  // ran out of time, and what it left behind failed the twenty after it.
  test: { globalSetup: ["scripts/installed-deps.mjs"], setupFiles: ["src/test-support/setup.ts"], execArgv: ["--no-experimental-webstorage"], testTimeout: 20_000, hookTimeout: 30_000 },
  build: {
    manifest: true,
    reportCompressedSize: false,
    target: "es2022",
    sourcemap: false,
    chunkSizeWarningLimit: 900,
    rolldownOptions: {
      preserveEntrySignatures: "allow-extension",
      treeshake: { moduleSideEffects: [{ test: pureCard, sideEffects: false }] },
      // The service worker (src/sw.ts) is its own entry at a fixed /sw.js: its scope is the folder it's served from.
      input: { main: "index.html", admin: "admin/index.html", sw: "src/sw.ts" },
      output: {
        entryFileNames: (chunk) => (chunk.name === "sw" ? "sw.js" : chunk.name === "admin" ? "admin/assets/[name]-[hash].js" : "assets/[name]-[hash].js"),
        chunkFileNames: (chunk) => (chunk.name === "admin-app" || adminOnly(chunk.moduleIds) ? "admin/assets/[name]-[hash].js" : "assets/[name]-[hash].js"),
        assetFileNames: (asset) => ((asset.names ?? []).some((n) => n.startsWith("admin")) ? "admin/assets/[name]-[hash][extname]" : "assets/[name]-[hash][extname]"),
      },
    },
  },
});
