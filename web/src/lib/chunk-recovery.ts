import { fetchWebShell, hasDraft, shellFingerprint } from "./web-shell";

const STORAGE_KEY = "persona.chunkRecovery";
const MAX_ATTEMPTS = 12;
// Capture the shell before Vite injects links for lazy chunks.
const running = typeof document === "undefined" ? "" : shellFingerprint(document.head.innerHTML);

/** Reserve a reload only when its receipt can survive navigation. Keep earlier receipts for a cached or rolled-back shell. */
export function reserveChunkReload(storage: Pick<Storage, "getItem" | "setItem">, build: string): boolean {
  if (!build) return false;
  try {
    const raw = storage.getItem(STORAGE_KEY);
    const seen: unknown = raw === null ? [] : JSON.parse(raw);
    if (!Array.isArray(seen) || seen.length >= MAX_ATTEMPTS || seen.includes(build)) return false;
    const next = JSON.stringify([...seen, build]);
    storage.setItem(STORAGE_KEY, next);
    return storage.getItem(STORAGE_KEY) === next;
  } catch {
    return false;
  }
}

/** Page recovery and the update watcher share the same automatic reload allowance. */
export function reserveWebReload(): boolean {
  try {
    return reserveChunkReload(window.sessionStorage, running);
  } catch {
    return false;
  }
}

/** Only a newer shell can fix a stale chunk automatically. */
export async function recoverWebShell() {
  if (!running || !navigator.onLine || hasDraft(document)) return;
  const served = shellFingerprint(await fetchWebShell());
  if (served && served !== running && !hasDraft(document) && reserveWebReload()) location.reload();
}
