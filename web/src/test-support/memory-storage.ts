// Browser storage for a node-environment test whose code under test keeps things in localStorage: it spares the file a
// jsdom boot. Defined on globalThis itself, so vi.unstubAllGlobals() leaves it.
function memoryStorage(): Storage {
  const kept = new Map<string, string>();
  return {
    get length() {
      return kept.size;
    },
    key: (index) => [...kept.keys()][index] ?? null,
    getItem: (key) => kept.get(key) ?? null,
    setItem: (key, value) => void kept.set(key, String(value)),
    removeItem: (key) => void kept.delete(key),
    clear: () => kept.clear(),
  };
}

/** To be called from vi.hoisted, so that modules reading storage as they load find it. */
export function installMemoryStorage(): void {
  for (const name of ["localStorage", "sessionStorage"]) {
    Object.defineProperty(globalThis, name, { value: memoryStorage(), writable: true, configurable: true, enumerable: true });
  }
}
