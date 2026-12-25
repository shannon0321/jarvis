// The web build the hub serves, as its API answers name it. Every /api answer carries X-Persona-Build: the entry script
// of the shell the hub serves right now (lib/web-shell.ts shellEntry), absent when it serves none or is older than the
// header. lib/api.ts hands each answer's headers here and lib/new-version.ts listens, so an open page learns of a deploy
// from its next request instead of its next shell check. The module imports nothing: the transport stays free of the
// checker and of what the checker loads, and the first screen grows by these few lines only.
export const BUILD_HEADER = "X-Persona-Build";

const listeners = new Set<(build: string) => void>();

/** From lib/api.ts, for each answer: the build it names goes to the listeners, after the current job, so a listener's
 *  reload or toast never runs inside (or fails) the request that brought it. Nothing without a listener or a header. */
export function noteServedBuild(headers: Headers | undefined) {
  if (!listeners.size) return;
  const build = headers?.get?.(BUILD_HEADER)?.trim();
  if (!build) return;
  for (const fn of listeners) queueMicrotask(() => fn(build));
}

/** Listens for the build each answer names; returns the way to stop. */
export function onServedBuild(fn: (build: string) => void): () => void {
  listeners.add(fn);
  return () => void listeners.delete(fn);
}
