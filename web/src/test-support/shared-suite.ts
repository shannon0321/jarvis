// For a test file that holds what were several: one module now serves every block, so what a file of its own got for
// free has to be asked for. Each former file is one describe() that calls isolateBlock() first; the rest is only for
// files whose blocks need different stubs or mocks.
import { afterAll, beforeAll, vi } from "vitest";

/**
 * Gives a describe() block what a test file of its own would have: no mock calls, browser storage or DOM left by the
 * blocks before it, real timers after it. `swapped` drops the previous block's module mocks; `language` puts the
 * catalog back to the one tests start in, for files in which some block switches it.
 */
export function isolateBlock({ swapped, language = false }: { swapped?: SwappedModules; language?: boolean } = {}): void {
  beforeAll(async () => {
    vi.clearAllMocks();
    swapped?.current.clear();
    globalThis.localStorage?.clear?.();
    globalThis.sessionStorage?.clear?.();
    if (language) {
      const [{ initI18n }, { adminCatalog }] = await Promise.all([import("../i18n"), import("../admin/catalog")]);
      await initI18n("zh-Hans", adminCatalog);
    }
  });
  afterAll(() => {
    vi.useRealTimers();
    globalThis.document?.body?.replaceChildren();
  });
}

type Answers = (query: string) => unknown;

/**
 * Installs one matchMedia for the file, to be called from vi.hoisted. lib/viewport keeps one list per query for the
 * module's life, so every list reads through to the running block's answers (`use`), or to a stand-in a test has put
 * in matchMedia's place.
 */
export function installMediaStub() {
  const none: Answers = (query) => ({
    matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {},
    addListener() {}, removeListener() {}, dispatchEvent: () => false,
  });
  const stub = { none, use: none };
  let asking = false;
  const current = (query: string): MediaQueryList => {
    const installed = globalThis.matchMedia;
    if (installed !== delegate && installed && !asking) return installed(query);
    return (stub.use === delegate ? none : stub.use)(query) as MediaQueryList;
  };
  const delegate = (query: string): MediaQueryList => ({
    media: query,
    onchange: null,
    get matches() {
      // `asking` stops a test's stand-in that falls back on this one from asking itself for ever.
      if (asking) return current(query).matches;
      asking = true;
      try {
        return current(query).matches;
      } finally {
        asking = false;
      }
    },
    addEventListener: (...args: Parameters<MediaQueryList["addEventListener"]>) => current(query).addEventListener?.(...args),
    removeEventListener: (...args: Parameters<MediaQueryList["removeEventListener"]>) => current(query).removeEventListener?.(...args),
    addListener: (listener) => current(query).addListener?.(listener),
    removeListener: (listener) => current(query).removeListener?.(listener),
    dispatchEvent: (event) => current(query).dispatchEvent?.(event) ?? false,
  });
  globalThis.matchMedia = delegate;
  return stub;
}

export type SwappedModules = ReturnType<typeof swappedModules>;

/**
 * For modules the former files mock differently, to be called from vi.hoisted: `mock` is the vi.mock factory's answer,
 * and each block puts its own mock into `current` before its tests. An export the block does not mock is `base`'s.
 */
export function swappedModules() {
  const current = new Map<string, object>();
  const mock = (module: string, base: object, keys: string[]): object => {
    const out = {};
    for (const key of new Set([...Object.keys(base), ...keys])) {
      const value = (): unknown => {
        const now = current.get(module);
        return Reflect.get(now && key in now ? now : base, key);
      };
      // A function export is one stable stand-in that forwards to the running block's: a name read earlier
      // (`const api = vi.mocked(x)` while the tests are collected, a lazy page's cached component) follows the block.
      const forward = new Proxy(function () {}, {
        apply: (_, self, args) => Reflect.apply(value() as () => unknown, self, args),
        construct: (_, args) => Reflect.construct(value() as new () => object, args),
        get: (_, property) => Reflect.get(value() as object, property),
        // expect(fn).toHaveBeenCalled() asks `"_isMockFunction" in fn`
        has: (_, property) => property === "prototype" || Reflect.has(value() as object, property),
      });
      const overridden = keys.includes(key);
      Object.defineProperty(out, key, {
        enumerable: true,
        get: () => (overridden && ["function", "undefined"].includes(typeof value()) ? forward : value()),
      });
    }
    return out;
  };
  return { current, mock };
}

/** Applies one block's patch of a global or a prototype; returns the undo, which beforeAll runs after the block. */
export function patched(target: object, key: string, apply: () => void): () => void {
  const had = Object.getOwnPropertyDescriptor(target, key);
  apply();
  return () => {
    if (had) Object.defineProperty(target, key, had);
    else Reflect.deleteProperty(target, key);
  };
}
