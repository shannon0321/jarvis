import { recoverWebShell } from "./chunk-recovery";

export function isChunkError(error: unknown): boolean {
  const message = typeof error === "string" ? error : error instanceof Error ? `${error.name} ${error.message}` : "";
  return /dynamically imported module|Importing a module script failed|error loading dynamically|ChunkLoadError|Unable to preload CSS for/i.test(message);
}

let recovering = false;

export function recoverChunk(error: unknown) {
  if (!isChunkError(error) || recovering) return;
  recovering = true;
  void recoverWebShell()
    .catch(() => {}).finally(() => { recovering = false; });
}

export function onPreloadError(event: Event) {
  recoverChunk((event as Event & { payload?: unknown }).payload);
}
