import { APP_SCHEMES } from "./compatibility";
// The assistant's cards in a reply's text: where the ```persona-view blocks are (assistant-fences.ts) and what each
// one's key is, by the same rules as the hub (sdk/go/wire/assistantblocks.go).
// Also: the plain checks a card must pass before it is drawn (CheckAssistantView's client side), the open targets an
// action may name (CheckAssistantOpen), and the strict <persona-action> tag the hub ends a card's reply with.

import { assistantBlocks, type AssistantBlock } from "./assistant-fences";
import { KNOWN_ITEMS } from "./extension-ui";

export { assistantBlocks, type AssistantBlock };

/** At most this many bytes of a card (AssistantViewMost). */
const CARD_MOST = 64 << 10;
/** At most this many named pages (AssistantPagesMost). */
const PAGES_MOST = 8;
/** The most characters of a fallback, a reply or an HTML bridge text. */
export const TEXT_MOST = 2000;

/** A text block's key: `<item id>/<n>` (AssistantBlockKey). Opaque past here: never split on / or #. */
export const blockKey = (itemId: string, index: number) => `${itemId}/${index}`;

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

/** The same JSON, whatever its spacing: how a rendered block is told apart from the others of its text. */
function sameJSON(a: string, b: string): boolean {
  try {
    return JSON.stringify(JSON.parse(a)) === JSON.stringify(JSON.parse(b));
  } catch {
    return false;
  }
}

/**
 * Which numbered block of `text` a drawn code block is: the one with the same JSON. Undefined when none or more than
 * one is (a block nested in a list, two identical cards): it is drawn, but no answer is kept for it.
 */
export function blockOf(text: string, code: string): AssistantBlock | undefined {
  const found = assistantBlocks(text).filter((b) => b.language === "persona-view" && sameJSON(b.raw, code));
  return found.length === 1 ? found[0] : undefined;
}

/** A card's plain-text fallback, when there is one under the exact field name (never HTML or raw JSON). */
export function cardFallback(raw: unknown): string {
  if (!isObject(raw) || typeof raw.fallback !== "string") return "";
  return raw.fallback.trim().slice(0, TEXT_MOST);
}

/** The JSON a card is, read and held to the hub's rules, or why it is not one (it then shows its fallback). */
export function checkCard(code: string): { raw: Record<string, unknown> } | { problem: string; fallback: string } {
  if (new TextEncoder().encode(code).length > CARD_MOST) return { problem: "too_large", fallback: "" };
  let raw: unknown;
  try {
    raw = JSON.parse(code);
  } catch {
    return { problem: "json", fallback: "" };
  }
  const fallback = cardFallback(raw);
  if (!isObject(raw)) return { problem: "object", fallback };
  if (!fallback) return { problem: "fallback", fallback };
  if (typeof raw.type === "string") {
    const { fallback: fb, ...item } = raw;
    raw = { fallback: fb, sections: [{ items: [item] }] };
  }
  const view = raw as Record<string, unknown>;
  if (!Array.isArray(view.sections)) return { problem: "sections", fallback };
  const pages = isObject(view.pages) ? view.pages : {};
  if (Object.keys(pages).length > PAGES_MOST) return { problem: "pages", fallback };
  const ids = new Set<string>();
  const check = (page: unknown, root: boolean): string => {
    if (!isObject(page)) return "page";
    if (!root && page.pages !== undefined) return "nested_pages";
    for (const s of Array.isArray(page.sections) ? page.sections : []) {
      for (const it of isObject(s) && Array.isArray(s.items) ? s.items : []) {
        if (!isObject(it)) continue;
        if (it.type === "field" && it.kind === "secret") return "secret";
        for (const a of [it.action, isObject(it.button) ? it.button.action : undefined]) {
          if (!isObject(a)) continue;
          if (typeof a.id !== "string" || !a.id || ids.has(a.id)) return "action_id";
          ids.add(a.id);
          const p = actionProblem(a, pages);
          if (p) return p;
        }
      }
    }
    return "";
  };
  const problem = check(view, true) || Object.values(pages).map((p) => check(p, false)).find(Boolean) || (cardKnown(view) ? "" : "component");
  return problem ? { problem, fallback } : { raw: view };
}

/** A component this web draws in a card (html shows its fallback); any other, the whole card shows its fallback, like the hub refuses it. */
const cardItem = (it: Record<string, unknown>) => typeof it.type === "string" && (it.type === "html" || KNOWN_ITEMS.includes(it.type));

/** Whether every component of a card (its pages too) is one this web draws: a live card from a newer hub may not be. */
export function cardKnown(raw: Record<string, unknown>): boolean {
  const pages = isObject(raw.pages) ? Object.values(raw.pages) : [];
  return [raw, ...pages].every((page) => {
    if (!isObject(page)) return true;
    if (typeof page.type === "string") return cardItem(page);
    const sections = Array.isArray(page.sections) ? page.sections : [];
    return sections.every((s) => !isObject(s) || !Array.isArray(s.items) || s.items.every((it) => !isObject(it) || cardItem(it)));
  });
}

/** checkAssistantAction: exactly one of reply, open, push (a root page) or pop; submit only with reply. */
function actionProblem(a: Record<string, unknown>, pages: Record<string, unknown>): string {
  const push = isObject(a.push) ? a.push : undefined;
  const kinds = [typeof a.reply === "string" && a.reply !== "", typeof a.open === "string" && a.open !== "", !!push, a.pop === true].filter(Boolean).length;
  if (kinds !== 1) return "action_kind";
  if (a.submit === true && !a.reply) return "action_submit";
  if (typeof a.reply === "string" && a.reply && !a.reply.trim()) return "action_reply";
  if (typeof a.open === "string" && a.open && openProblem(a.open)) return "action_open";
  if (push && (typeof push.page !== "string" || !push.page || push.ui || push.state || !(push.page in pages))) return "action_push";
  return "";
}

// ── open targets (CheckAssistantOpen) ──

export type OpenTarget =
  | { kind: "web"; url: string }
  | { kind: "session"; mid: string; sid: string }
  | { kind: "task"; id: string }
  | { kind: "file"; mid: string; path: string };

// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f-\u009f]/;

/** Why `target` may not be opened ("" it may). */
function openProblem(target: string): string {
  return openTarget(target) ? "" : "open";
}

/** What an open action opens, or undefined when it is not one the apps open (never handed to the system). */
export function openTarget(target: string): OpenTarget | undefined {
  if (CONTROL.test(target) || target.includes("\\")) return undefined;
  const scheme = /^([a-z][a-z0-9+.-]*):/i.exec(target)?.[1]?.toLowerCase();
  if (scheme === "https") {
    let u: URL;
    try {
      u = new URL(target);
    } catch {
      return undefined;
    }
    return u.username || u.password || !u.hostname ? undefined : { kind: "web", url: u.href };
  }
  if (!scheme || !APP_SCHEMES.has(scheme)) return undefined;
  const m = /^[a-z]+:\/\/([^/?#]*)(\/[^?#]*)?$/i.exec(target);
  if (!m || /[@:]/.test(m[1])) return undefined;
  const host = m[1].toLowerCase();
  const parts = (m[2] ?? "").replace(/^\//, "").split("/");
  const decoded: string[] = [];
  for (const p of parts) {
    let v: string;
    try {
      v = decodeURIComponent(p);
    } catch {
      return undefined;
    }
    if (!v || CONTROL.test(v) || v.includes("\\")) return undefined;
    if (host !== "file" && v.includes("/")) return undefined;
    decoded.push(v);
  }
  switch (host) {
    case "session":
      return decoded.length === 2 ? { kind: "session", mid: decoded[0], sid: decoded[1] } : undefined;
    case "task":
      return decoded.length === 1 ? { kind: "task", id: decoded[0] } : undefined;
    case "file":
      return decoded.length === 2 && !decoded[0].includes("/") && decoded[1].startsWith("/") ? { kind: "file", mid: decoded[0], path: decoded[1] } : undefined;
  }
  return undefined;
}

export { cardReply, type CardReply } from "./card-reply";
