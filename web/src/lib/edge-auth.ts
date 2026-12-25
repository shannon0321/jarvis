// A sign-in layer in front of the hub (a gateway or proxy with its own login) that has expired answers the hub's own
// requests with a redirect or its login page. The service worker already hands such a page load to the browser
// (lib/sw-shell.ts); this is the running page's side: an /api call, or the probe after the socket fails, that sees one
// reloads the page once so the layer takes over and sends the browser to its sign-in. Never a retry loop: one reload per
// RELOAD_GUARD_MS, and a plain network failure (offline) is not an interception.
import { BASE } from "./base";
import type { ProbeOutcome } from "./connection";
import { restoreImportLink } from "./import-link";
import { hasDraft, hasOverlay } from "./web-shell";

export const RELOAD_GUARD_MS = 60_000;
const KEY = "persona.edge-reload";

/** True for what an intercepting layer answers with instead of the hub: a (manual-mode) redirect, a followed redirect,
 *  status 0, or an HTML page where the hub only speaks JSON. */
export function intercepted(r: Pick<Response, "type" | "redirected" | "status" | "headers">): boolean {
  if (r.type === "opaqueredirect" || r.redirected || r.status === 0 || (r.status >= 300 && r.status < 400)) return true;
  return [200, 401, 403, 407, 511].includes(r.status) && (r.headers?.get("Content-Type") ?? "").toLowerCase().startsWith("text/html");
}

/** Reloads the page once (within the guard window) so the layer in front can redirect to its sign-in; never over a draft
 *  or an open dialog, as the other automatic reloads: what failed says to reload instead. */
export function reloadForSignIn(now = Date.now(), storage: Pick<Storage, "getItem" | "setItem"> | undefined = safeStorage(), reload: () => void = () => location.reload()): boolean {
  const last = Number(storage?.getItem(KEY) ?? 0);
  if (last && now - last < RELOAD_GUARD_MS || hasDraft(document) || hasOverlay(document)) return false;
  try {
    storage?.setItem(KEY, String(now));
  } catch {
    return false; // no way to guard it: never risk a loop
  }
  // a provider import link not opened yet would be lost: the reloaded page opens it again (#5420)
  restoreImportLink();
  reload();
  return true;
}

function safeStorage(): Storage | undefined {
  try {
    return typeof sessionStorage === "undefined" ? undefined : sessionStorage;
  } catch {
    return undefined;
  }
}

/** How long the probe waits for an answer: a half-open network can hold a request for minutes. */
export const PROBE_TIMEOUT_MS = 6_000;

let probing = false;
/** After the live socket failed: one request to the hub that follows no redirect. An interception reloads the page;
 *  a network failure changes nothing. When the hub itself answered (anything below 500: a proxy's 502/503/504 for a
 *  hub that is down is not the hub), it refused the socket rather than being out of reach, and `answered` runs
 *  (store.ts asks whether this browser's credential still works); its promise is awaited. Then `seen` hears what the
 *  probe saw (lib/connection.ts linkCause); a probe already out hears nothing. */
export async function probeEdge(fetcher: typeof fetch = fetch, answered?: () => Promise<unknown>, seen?: (o: ProbeOutcome) => void): Promise<boolean> {
  if (probing) return false;
  probing = true;
  const abort = new AbortController();
  const timer = setTimeout(() => abort.abort(), PROBE_TIMEOUT_MS);
  try {
    const r = await fetcher(`${BASE}/api/v1/health`, { redirect: "manual", cache: "no-store", signal: abort.signal })
      .catch(() => (abort.signal.aborted ? "timeout" : "failed") as ProbeOutcome);
    clearTimeout(timer);
    if (typeof r !== "object") {
      seen?.(r);
      return false;
    }
    const edge = intercepted(r);
    // a credential the hub no longer takes signs the page out before anything is told; a reload refused inside the
    // guard window leaves the pill to say why
    if (!edge && r.status < 500) await answered?.();
    seen?.(edge ? "signin" : r.status);
    return edge && reloadForSignIn();
  } catch {
    return false;
  } finally {
    clearTimeout(timer);
    probing = false;
  }
}
