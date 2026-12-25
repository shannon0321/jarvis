import { BASE } from "./base";

/** The entry script a shell loads (its `<script type="module" src="./assets/…">`), null when it has none: not the
 *  app's shell (a sign-in page of a layer in front of the hub) or a dev server. */
export function shellEntry(html: string): string | null {
  for (const m of html.matchAll(/<script\b[^>]*>/gi)) {
    const tag = m[0];
    if (!/\btype=["']?module\b/i.test(tag)) continue;
    const src = /\bsrc=["']?\.?(\/assets\/[^"'\s?#>]+)/i.exec(tag);
    if (src) return src[1];
  }
  return null;
}

/** All the build's files a shell names up front (its entry script, stylesheets and preloads), sorted: a build that
 *  changed only its global stylesheet keeps the entry's name but not this. "" for a page that is not the app's. The list
 *  in the head script counts too (startup-preload.ts): in a running page that script has added its files as links. */
export function shellFingerprint(html: string): string {
  if (!shellEntry(html)) return "";
  const out = new Set<string>();
  for (const m of html.matchAll(/["'=](?:\.?\/)?(assets\/[^"'\s?#>]+)/g)) out.add(`/${m[1]}`);
  return [...out].sort().join(" ");
}

/** The entry script this page runs. */
export function runningEntry(doc: Document): string | null {
  for (const s of doc.querySelectorAll<HTMLScriptElement>('script[type="module"][src]')) {
    const src = /\.?(\/assets\/[^"'\s?#]+)/.exec(s.getAttribute("src") ?? "");
    if (src) return src[1];
  }
  return null;
}

export async function fetchWebShell() {
  const response = await fetch(`${BASE}/`, { cache: "no-store", credentials: "same-origin", headers: { Accept: "text/html" } });
  if (!response.ok || response.redirected) throw new Error(String(response.status));
  return response.text();
}

const EDITABLE = 'textarea, input:not([type]), input[type="text"], input[type="search"], input[type="url"], input[type="email"], input[type="number"], [contenteditable=""], [contenteditable="true"]';
const OVERLAY = '[role="dialog"], [role="alertdialog"], [role="menu"], [aria-modal="true"], dialog[open]';

/** Whether `doc` has a draft: a text field with something in it (an empty one with the focus, such as the composer
 *  a chat focuses by itself, is none; typing keeps the page from being quiet anyway), or what a reload would end: files
 *  picked or on their way, a voice call (`data-unsaved`). */
export function hasDraft(doc: Document): boolean {
  if (doc.querySelector("[data-unsaved]")) return true;
  for (const el of doc.querySelectorAll<HTMLElement>(EDITABLE)) {
    if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement) {
      if (!el.disabled && !el.readOnly && el.value.trim() !== "") return true;
    } else if ((el.textContent ?? "").trim() !== "") return true;
  }
  return false;
}

export function hasOverlay(doc: Document): boolean {
  return doc.querySelector(OVERLAY) !== null;
}
